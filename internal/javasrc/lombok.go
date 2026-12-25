package javasrc

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// Lombok is the configuration of kotlinc's lombok plugin, which shows
// Kotlin code the members that Lombok's annotations add to the module's
// Java classes: javac, run after it with Lombok, writes them.
type Lombok struct {
	config map[string][]string // by lower-case key
}

var lombokLine = regexp.MustCompile(`^(?:clear\s+([^=]+)|(\S*?)\s*([-+]?=)\s*(.*?))$`)

// NewLombok returns the plugin's configuration for the text of a
// lombok.config file, "" for none. As kotlinc's, it reads no other file
// that one imports, and leaves out what it doesn't understand.
func NewLombok(config string) *Lombok {
	l := &Lombok{config: map[string][]string{}}
	for _, line := range strings.Split(config, "\n") {
		m := lombokLine.FindStringSubmatch(strings.TrimSuffix(line, "\r"))
		if m == nil {
			continue
		}
		key, value := strings.ToLower(m[2]), m[4]
		switch m[3] {
		case "":
			delete(l.config, strings.ToLower(m[1]))
		case "=":
			l.config[key] = []string{value}
		case "+=":
			l.config[key] = append(slices.Clone(l.config[key]), value)
		case "-=":
			if old, ok := l.config[key]; !ok {
				l.config[key] = []string{value} // as kotlinc's merge does
			} else if i := slices.Index(old, value); i >= 0 {
				l.config[key] = slices.Delete(slices.Clone(old), i, i+1)
			}
		}
	}
	return l
}

// str returns the value of a configuration key, or def.
func (l *Lombok) str(key, def string) string {
	if v := l.config[strings.ToLower(key)]; len(v) > 0 {
		return v[0]
	}
	return def
}

func (l *Lombok) bool(key string, def bool) bool {
	if v := l.config[strings.ToLower(key)]; len(v) > 0 {
		return strings.EqualFold(v[0], "true")
	}
	return def
}

// Apply adds to the classes of files the members Lombok gives them.
func (l *Lombok) Apply(files []*File) {
	a := &lombok{l, files, map[*Class]*lombokBuilder{}, map[*Class]bool{}}
	var all []*Class
	var walk func(cs []*Class)
	walk = func(cs []*Class) {
		for _, c := range cs {
			all = append(all, c)
			walk(c.Nested)
		}
	}
	for _, f := range files {
		walk(f.Classes)
	}
	// The builders first: a subclass's extends its superclass's. What
	// they add to is read from the members as written.
	views := make([]lombokView, len(all))
	for i, c := range all {
		views[i] = lombokView{fields: lombokFields(c), methods: slices.Clone(c.Methods), nested: slices.Clone(c.Nested)}
	}
	for i, c := range all {
		if c.Kind == KindClass || c.Kind == KindEnum || c.Kind == KindRecord || c.Kind == KindInterface {
			a.members(c, &views[i])
		}
	}
	for i, c := range all {
		a.builders(c, &views[i])
	}
	// A builder's superclass is known once every builder is.
	for _, b := range a.super {
		a.superBuilder(b)
	}
	private := l.bool("lombok.fieldDefaults.defaultPrivate", false)
	for _, c := range all {
		value := a.has(c, c.Annotations, "lombok.Value")
		if value {
			c.Flags |= classfile.AccFinal
		}
		if (value || private) && c.Kind != KindInterface && c.Kind != KindAnnotation {
			for _, f := range c.Fields {
				if f.Flags&(classfile.AccPublic|classfile.AccProtected|classfile.AccPrivate) == 0 {
					f.Flags |= classfile.AccPrivate
				}
			}
		}
	}
}

// lombok is a run of Lombok.Apply.
type lombok struct {
	*Lombok
	files []*File
	super map[*Class]*lombokBuilder // the @SuperBuilder builders, by the class they build
	done  map[*Class]bool
}

// lombokView is a class's members as written.
type lombokView struct {
	fields  []*Field
	methods []*Method
	nested  []*Class
}

// lombokFields returns a class's fields, a record's components first.
func lombokFields(c *Class) []*Field {
	var out []*Field
	for _, p := range c.Components {
		out = append(out, &Field{Modifiers: Modifiers{Flags: classfile.AccPrivate | classfile.AccFinal, Annotations: p.Annotations}, Type: p.Type, Name: p.Name})
	}
	if c.Kind == KindInterface {
		return nil // constants
	}
	return append(out, c.Fields...)
}

// is reports whether annotation an in class c is that of the qualified
// name, by the file's imports.
func (a *lombok) is(c *Class, an *Annotation, name string) bool {
	if an.Name == name {
		return true
	}
	i := strings.LastIndexByte(name, '.')
	if first, rest, ok := strings.Cut(an.Name, "."); ok {
		// Builder.Default, of an imported Builder.
		if !strings.HasSuffix(name, "."+an.Name) {
			return false
		}
		return a.imported(c.file, first, strings.TrimSuffix(name, "."+rest))
	}
	return an.Name == name[i+1:] && a.imported(c.file, an.Name, name)
}

// imported reports whether file f's imports give the simple name the
// class of the qualified name.
func (a *lombok) imported(f *File, simple, name string) bool {
	pkg := strings.TrimSuffix(name, "."+simple)
	star := f.Package == pkg
	for _, im := range f.Imports {
		if !im.Star && im.Name[strings.LastIndexByte(im.Name, '.')+1:] == simple && (!im.Static || im.Name == name) {
			return im.Name == name
		}
		star = star || im.Star && im.Name == pkg
	}
	return star
}

func (a *lombok) find(c *Class, as []*Annotation, name string) *lombokAnnotation {
	for _, an := range as {
		if a.is(c, an, name) {
			return &lombokAnnotation{a, c, an.arguments()}
		}
	}
	return nil
}

func (a *lombok) has(c *Class, as []*Annotation, name string) bool { return a.find(c, as, name) != nil }

// arguments returns the tokens of each argument of the annotation, by
// name: value for the one without.
func (an *Annotation) arguments() map[string][]token {
	args := map[string][]token{}
	depth, start := 0, 0
	end := func(i int) {
		ts := an.toks[start:i]
		switch {
		case len(ts) == 0:
		case len(ts) > 1 && ts[0].kind == tIdent && ts[1].kind == tPunct && ts[1].text == "=":
			args[ts[0].text] = ts[2:]
		default:
			args["value"] = ts
		}
		start = i + 1
	}
	for i, t := range an.toks {
		if t.kind != tPunct {
			continue
		}
		switch t.text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
		case ",":
			if depth == 0 {
				end(i)
			}
		}
	}
	if start < len(an.toks) {
		end(len(an.toks))
	}
	return args
}

// lombokAnnotation is one of Lombok's annotations on a member of class c.
type lombokAnnotation struct {
	a    *lombok
	c    *Class
	args map[string][]token
}

// str returns the constant string that the argument name is, if it is
// given one.
func (an *lombokAnnotation) str(name string) (string, bool) {
	ts := an.args[name]
	if len(ts) == 0 {
		return "", false
	}
	if len(ts) == 1 && ts[0].kind == tString {
		return ts[0].text, true
	}
	s := &Set{classes: map[string]*Class{}}
	for n, c := range NewSet(an.a.files).classes {
		s.classes[n] = c
	}
	f := &Field{Modifiers: Modifiers{Flags: classfile.AccStatic | classfile.AccFinal}, Type: &Type{Segs: []Seg{{Name: "java"}, {Name: "lang"}, {Name: "String"}}}, Name: name, Init: ts}
	v, _ := s.constant(an.c, f, nil)
	str, ok := v.(string)
	return str, ok
}

// name returns a string argument that names a member, trimmed, or "".
func (an *lombokAnnotation) name(arg string) string {
	s, _ := an.str(arg)
	return strings.TrimSpace(s)
}

// flag returns the boolean argument name, and whether it is given.
func (an *lombokAnnotation) flag(name string) (value, ok bool) {
	ts := an.args[name]
	return len(ts) == 1 && ts[0].text == "true", len(ts) == 1
}

// access returns the access flags for the AccessLevel argument name, def
// if it isn't given, and false for NONE.
func (an *lombokAnnotation) access(name string, def uint16) (uint16, bool) {
	ts := an.args[name]
	if len(ts) == 0 {
		return def, true
	}
	switch ts[len(ts)-1].text {
	case "PUBLIC":
		return classfile.AccPublic, true
	case "PROTECTED":
		return classfile.AccProtected, true
	case "PACKAGE", "MODULE":
		return 0, true
	case "PRIVATE":
		return classfile.AccPrivate, true
	case "NONE":
		return 0, false
	}
	return def, true
}

// selfType returns class c with its own type parameters as arguments.
func selfType(c *Class) *Type { return namedType(c.Name, typeVars(c.TypeParams)...) }

func namedType(name string, args ...*TypeArg) *Type {
	t := &Type{}
	for _, s := range strings.Split(name, ".") {
		t.Segs = append(t.Segs, Seg{Name: s})
	}
	t.Segs[len(t.Segs)-1].Args = args
	return t
}

func typeVars(tps []*TypeParam) []*TypeArg {
	var out []*TypeArg
	for _, tp := range tps {
		out = append(out, &TypeArg{Type: namedType(tp.Name)})
	}
	return out
}

func (t *Type) isBoolean() bool { return t.Prim == "boolean" && t.Dims == 0 }

func capitalize(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

// prefixed reports whether s is prefix and then a capital.
func prefixed(s, prefix string) bool {
	if len(s) <= len(prefix) || !strings.HasPrefix(s, prefix) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s[len(prefix):])
	return unicode.IsUpper(r)
}

// accessorSuffix is the name of a field after get, set or with: that of a
// boolean isX without its is.
func accessorSuffix(name string, boolean bool) string {
	if boolean && prefixed(name, "is") {
		name = name[2:]
	}
	return capitalize(name)
}

// typeUseNulls are the nullability annotations for types among as, those
// of a field, which its accessors' types have too. One for a declaration
// is the field's alone, whose accessors have a platform type.
func (a *lombok) typeUseNulls(c *Class, as []*Annotation) []*Annotation {
	var out []*Annotation
	for _, an := range as {
		for _, n := range []string{"lombok.NonNull", "org.jspecify.annotations.NonNull", "org.jspecify.annotations.Nullable",
			"org.checkerframework.checker.nullness.qual.NonNull", "org.checkerframework.checker.nullness.qual.Nullable"} {
			if a.is(c, an, n) {
				out = append(out, &Annotation{Name: n})
			}
		}
	}
	return out
}

func (a *lombok) param(c *Class, f *Field) *Param {
	return &Param{Type: f.Type, Name: f.Name, Annotations: a.typeUseNulls(c, f.Annotations)}
}

// declares reports whether methods has one of the name with n parameters.
func declares(methods []*Method, name string, n int) bool {
	return slices.ContainsFunc(methods, func(m *Method) bool { return m.Name == name && len(m.Params) == n })
}

// members adds the accessors, withers, constructors and logger of c.
func (a *lombok) members(c *Class, v *lombokView) {
	find := func(as []*Annotation, name string) *lombokAnnotation { return a.find(c, as, name) }
	data, value := find(c.Annotations, "lombok.Data"), find(c.Annotations, "lombok.Value")
	public := &lombokAnnotation{a, c, nil}

	// @Getter and @Setter.
	classGetter, classSetter := find(c.Annotations, "lombok.Getter"), find(c.Annotations, "lombok.Setter")
	if classGetter == nil && (data != nil || value != nil) {
		classGetter = public
	}
	if classSetter == nil && data != nil {
		classSetter = public
	}
	accessors := find(c.Annotations, "lombok.experimental.Accessors")
	accessed := false
	for _, f := range v.fields {
		static := f.Flags & classfile.AccStatic
		getter, setter := find(f.Annotations, "lombok.Getter"), find(f.Annotations, "lombok.Setter")
		if getter == nil && static == 0 {
			getter = classGetter
		}
		if setter == nil && static == 0 {
			setter = classSetter
		}
		if f.Flags&classfile.AccFinal != 0 || value != nil {
			setter = nil
		}
		if getter == nil && setter == nil {
			continue
		}
		accessed = true
		own := find(f.Annotations, "lombok.experimental.Accessors")
		flag := func(name string) bool {
			for _, an := range []*lombokAnnotation{own, accessors} {
				if an != nil {
					if v, ok := an.flag(name); ok {
						return v
					}
				}
			}
			return a.bool("lombok.accessors."+name, false)
		}
		prefixes := a.config["lombok.accessors.prefix"]
		if own != nil && own.args["prefix"] != nil {
			prefixes = own.strings("prefix")
		} else if accessors != nil && accessors.args["prefix"] != nil {
			prefixes = accessors.strings("prefix")
		}
		name, ok := stripPrefix(f.Name, prefixes)
		if !ok {
			continue
		}
		fluent, boolean := flag("fluent"), f.Type.isBoolean()
		if getter != nil {
			n := name
			if !fluent && boolean && !a.bool("lombok.getter.noIsPrefix", false) {
				n = "is" + accessorSuffix(name, true)
			} else if !fluent {
				n = "get" + accessorSuffix(name, boolean)
			}
			if access, ok := getter.access("value", classfile.AccPublic); ok && !declares(v.methods, n, 0) {
				c.Methods = append(c.Methods, &Method{Modifiers: Modifiers{Flags: access | static, Annotations: a.typeUseNulls(c, f.Annotations)}, Ret: f.Type, Name: n})
			}
		}
		if setter != nil {
			n := name
			if !fluent {
				n = "set" + accessorSuffix(name, boolean)
			}
			if access, ok := setter.access("value", classfile.AccPublic); ok && !declares(v.methods, n, 1) {
				ret := &Type{Prim: "void"}
				if fluent || flag("chain") {
					ret = selfType(c)
				}
				c.Methods = append(c.Methods, &Method{Modifiers: Modifiers{Flags: access | static}, Ret: ret, Name: n, Params: []*Param{a.param(c, f)}})
			}
		}
	}
	if data != nil && accessed && !declares(v.methods, "canEqual", 1) {
		c.Methods = append(c.Methods, &Method{Modifiers: Modifiers{Flags: classfile.AccProtected}, Ret: &Type{Prim: "boolean"}, Name: "canEqual",
			Params: []*Param{{Type: namedType("java.lang.Object"), Name: "other"}}})
	}

	// @With.
	classWith := find(c.Annotations, "lombok.With")
	withs := map[string]bool{}
	for _, f := range v.fields {
		with := find(f.Annotations, "lombok.With")
		if with == nil {
			with = classWith
		}
		if with == nil || f.Flags&classfile.AccStatic != 0 {
			continue
		}
		n := "with" + accessorSuffix(f.Name, f.Type.isBoolean())
		if access, ok := with.access("value", classfile.AccPublic); ok && !withs[n] && !declares(v.methods, n, 1) {
			withs[n] = true
			c.Methods = append(c.Methods, &Method{Modifiers: Modifiers{Flags: access}, Ret: selfType(c), Name: n, Params: []*Param{a.param(c, f)}})
		}
	}

	if c.Kind == KindClass || c.Kind == KindEnum {
		a.constructors(c, v, data, value)
	}

	// The loggers.
	if c.Kind == KindInterface {
		return
	}
	for _, l := range lombokLoggers {
		an := find(c.Annotations, l[0])
		if an == nil {
			continue
		}
		name := a.str("lombok.log.fieldName", "log")
		access, ok := an.access("access", classfile.AccPrivate)
		if ok && !slices.ContainsFunc(v.fields, func(f *Field) bool { return f.Name == name }) {
			if a.bool("lombok.log.fieldIsStatic", true) {
				access |= classfile.AccStatic
			}
			c.Fields = append(c.Fields, &Field{Modifiers: Modifiers{Flags: access | classfile.AccFinal}, Type: namedType(l[1]), Name: name})
		}
		break
	}
}

// lombokLoggers are the annotations that add a logger, and its type.
var lombokLoggers = [][2]string{
	{"lombok.extern.java.Log", "java.util.logging.Logger"},
	{"lombok.extern.slf4j.Slf4j", "org.slf4j.Logger"},
	{"lombok.extern.log4j.Log4j", "org.apache.log4j.Logger"},
	{"lombok.extern.apachecommons.CommonsLog", "org.apache.commons.logging.Log"},
	{"lombok.extern.flogger.Flogger", "com.google.common.flogger.FluentLogger"},
	{"lombok.extern.jbosslog.JBossLog", "org.jboss.logging.Logger"},
	{"lombok.extern.log4j.Log4j2", "org.apache.logging.log4j.Logger"},
	{"lombok.extern.slf4j.XSlf4j", "org.slf4j.ext.XLogger"},
}

// strings returns the strings of an array argument.
func (an *lombokAnnotation) strings(name string) []string {
	out := []string{}
	for _, t := range an.args[name] {
		if t.kind == tString {
			out = append(out, t.text)
		}
	}
	return out
}

// stripPrefix returns the property name of a field, without the first of
// the prefixes it has; ok is false if it has none of them.
func stripPrefix(name string, prefixes []string) (_ string, ok bool) {
	for _, p := range prefixes {
		if p == "" {
			return name, true
		}
		if prefixed(name, p) {
			r, n := utf8.DecodeRuneInString(name[len(p):])
			return string(unicode.ToLower(r)) + name[len(p)+n:], true
		}
	}
	return name, len(prefixes) == 0
}

// lombokNonNull are the annotations of a field that
// @RequiredArgsConstructor takes a parameter for.
var lombokNonNull = []string{
	"androidx.annotation.NonNull", "android.support.annotation.NonNull", "com.sun.istack.internal.NotNull",
	"edu.umd.cs.findbugs.annotations.NonNull", "javax.annotation.Nonnull", "lombok.NonNull",
	"org.checkerframework.checker.nullness.qual.NonNull", "org.eclipse.jdt.annotation.NonNull",
	"org.eclipse.jgit.annotations.NonNull", "org.jetbrains.annotations.NotNull", "org.jmlspecs.annotation.NonNull",
	"org.netbeans.api.annotations.common.NonNull", "org.springframework.lang.NonNull",
}

// constructors adds the constructors of c, or the static methods in their
// place that staticName asks for.
func (a *lombok) constructors(c *Class, v *lombokView, data, value *lombokAnnotation) {
	find := func(name string) *lombokAnnotation { return a.find(c, c.Annotations, name) }
	explicit := slices.ContainsFunc(v.methods, func(m *Method) bool { return m.Ret == nil })
	all, none, required := find("lombok.AllArgsConstructor"), find("lombok.NoArgsConstructor"), find("lombok.RequiredArgsConstructor")
	type part struct {
		access uint16
		static string
		fields []*Field
	}
	var parts []part
	add := func(an *lombokAnnotation, fields []*Field) {
		if access, ok := an.access("access", classfile.AccPublic); ok {
			parts = append(parts, part{access, an.name("staticName"), fields})
		}
	}
	var allFields, requiredFields []*Field
	for _, f := range v.fields {
		if f.Flags&classfile.AccStatic != 0 {
			continue
		}
		final := f.Flags&classfile.AccFinal != 0
		if f.Init == nil || all != nil && !final {
			allFields = append(allFields, f)
		}
		if f.Init == nil && (final || slices.ContainsFunc(lombokNonNull, func(n string) bool { return a.has(c, f.Annotations, n) })) {
			requiredFields = append(requiredFields, f)
		}
	}
	hidden := false // the default constructor, by a static method
	switch {
	case all != nil:
		add(all, allFields)
		hidden = all.name("staticName") != ""
	case explicit:
	case find("lombok.Builder") != nil:
		parts = append(parts, part{0, "", allFields})
	case value != nil:
		parts = append(parts, part{classfile.AccPublic, value.name("staticConstructor"), allFields})
	}
	if none != nil {
		add(none, nil)
		hidden = hidden || none.name("staticName") != ""
	}
	switch {
	case required != nil:
		add(required, requiredFields)
		hidden = hidden || required.name("staticName") != ""
	case data != nil && !explicit && all == nil && none == nil:
		parts = append(parts, part{classfile.AccPublic, data.name("staticConstructor"), requiredFields})
	}
	for _, an := range []*lombokAnnotation{data, value} {
		hidden = hidden || an != nil && an.name("staticConstructor") != ""
	}
	if len(parts) == 0 {
		return
	}
	// kotlinc keeps the default constructor of a class that declares
	// none, private if a static method takes its place.
	if !explicit && c.Kind == KindClass {
		access := c.Flags & (classfile.AccPublic | classfile.AccProtected | classfile.AccPrivate)
		if hidden {
			access = classfile.AccPrivate
		}
		c.Methods = append(c.Methods, &Method{Modifiers: Modifiers{Flags: access}, Name: "<init>"})
	}
	inner := !static(c)
	for _, p := range parts {
		m := &Method{Modifiers: Modifiers{Flags: p.access}, Name: "<init>"}
		if p.static != "" {
			if inner {
				continue
			}
			m.Flags |= classfile.AccStatic
			m.Name, m.TypeParams, m.Ret = p.static, c.TypeParams, selfType(c)
		}
		for _, f := range p.fields {
			m.Params = append(m.Params, a.param(c, f))
		}
		if !slices.ContainsFunc(c.Methods, func(o *Method) bool {
			return o.Name == m.Name && len(o.Params) == len(m.Params) && !o.Varargs
		}) {
			c.Methods = append(c.Methods, m)
		}
	}
}
