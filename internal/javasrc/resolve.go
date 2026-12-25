package javasrc

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// Set is the classes of a module's Java sources, which name each other,
// the class path's classes and the module's Kotlin classes.
type Set struct {
	classes map[string]*Class // by internal name
	// modules are the module-info.java files of the named Java modules
	// the classes are in, by the classes' internal names (see Module).
	modules map[string]*File
	// Outside are the classes the sources name that aren't theirs: the
	// class path's and the module's Kotlin classes. It is set before Info
	// is called.
	Outside Classes
}

// Classes looks up classes by internal name.
type Classes interface {
	// Has reports whether a class exists.
	Has(name string) bool
	// Supers returns a class's superclass and interfaces, and reports
	// whether it is an interface. A class it doesn't know has none.
	Supers(name string) (supers []string, iface bool)
	// Constant returns the ConstantValue of a class's field and its
	// descriptor, or "" if the class has no such field.
	Constant(class, field string) (value any, desc string)
}

// GenericClasses is implemented by Classes that know the generic
// supertypes and the inner classes of some of their classes: the module's
// Kotlin classes, whose inner classes a Java source names as javac does,
// with the type arguments their outer class has in its supertypes.
type GenericClasses interface {
	// SuperSigs returns the names of a class's type parameters and the
	// generic signatures of its supertypes, Lp/A<Ljava/lang/String;>;,
	// or false if it doesn't know them all.
	SuperSigs(name string) (tparams, sigs []string, ok bool)
	// InnerOf returns the class an inner class is in, or "" if the class
	// isn't inner.
	InnerOf(name string) string
}

// NewSet indexes the classes of files, nested ones too.
func NewSet(files []*File) *Set {
	s := &Set{classes: map[string]*Class{}}
	var moduleInfos []*File
	for _, f := range files {
		if f.Module != nil {
			moduleInfos = append(moduleInfos, f)
		}
	}
	var module *File
	var add func(prefix string, c *Class)
	add = func(prefix string, c *Class) {
		name := prefix + c.Name
		if _, dup := s.classes[name]; !dup {
			s.classes[name] = c
			if module != nil {
				if s.modules == nil {
					s.modules = map[string]*File{}
				}
				s.modules[name] = module
			}
		}
		for _, n := range c.Nested {
			add(name+"$", n)
		}
	}
	for _, f := range files {
		module = moduleOf(f, moduleInfos)
		prefix := ""
		if f.Package != "" {
			prefix = strings.ReplaceAll(f.Package, ".", "/") + "/"
		}
		for _, c := range f.Classes {
			add(prefix, c)
		}
		if len(f.PackageAnnotations) > 0 {
			// The package's annotations, as javac writes them: a
			// synthetic interface package-info, which Kotlin code can't
			// name. The checker reads JSR-305's defaults of the package
			// from it, as Spring's @NonNullApi.
			add(prefix, &Class{Name: packageInfo, Kind: KindInterface, Modifiers: Modifiers{Annotations: f.PackageAnnotations}, file: f})
		}
	}
	return s
}

// moduleOf returns the module-info.java among moduleInfos of the module
// whose sources f is among, or nil: the nearest in f's directory or a
// directory it is in, as a source root with a module-info.java is the
// module's, as kotlinc reads -Xjava-source-roots.
func moduleOf(f *File, moduleInfos []*File) *File {
	var best *File
	dir := filepath.Dir(f.Path)
	for _, m := range moduleInfos {
		md := filepath.Dir(m.Path)
		if rel, err := filepath.Rel(md, dir); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if best == nil || len(md) > len(filepath.Dir(best.Path)) {
			best = m
		}
	}
	return best
}

// Module returns the module-info.java of the named Java module class
// name is in, or nil if the sources declare none it is in.
func (s *Set) Module(name string) *File {
	return s.modules[name]
}

// ModuleInfo returns the module-info of the module declaration of f, a
// module-info.java, as its class file would hold it: its annotations.
func (s *Set) ModuleInfo(f *File) (*classfile.Info, error) {
	if f.Module == nil {
		return nil, fmt.Errorf("%s declares no module", f.Path)
	}
	c := &Class{Name: moduleInfo, Kind: KindInterface, Modifiers: Modifiers{Annotations: f.Module.Annotations}, file: f}
	r := &resolver{s: s, c: c}
	info := &classfile.Info{Name: moduleInfo, StabilityInferred: -1}
	r.classAnnotations(info, c.Annotations)
	info.NullMarked = r.ownNullMarked(c.Annotations)
	return info, nil
}

// moduleInfo is the name of the class that holds a module's
// declaration.
const moduleInfo = "module-info"

// packageInfo is the name of the class that holds a package's
// annotations.
const packageInfo = "package-info"

// classAnnotations records in info the descriptors of a class's
// annotations as, as a class file's Visible has them: those that resolve,
// but the annotations of annotation classes that Info records otherwise.
// It records what JSR-305's meta-annotations make an annotation class:
// its own @Nonnull's when element and its @TypeQualifierDefault's element
// types (see classfile.Info.NonnullWhen).
func (r *resolver) classAnnotations(info *classfile.Info, as []*Annotation) {
	for _, a := range as {
		ds := r.annotations([]*Annotation{a})
		if len(ds) == 0 {
			continue
		}
		switch d := ds[0].Type; d {
		case "Ljava/lang/annotation/Retention;", "Ljava/lang/annotation/Target;", "Ljava/lang/annotation/Repeatable;",
			"Lkotlin/annotation/Target;", "Lkotlin/Metadata;":
		case classfile.JSR305Nonnull:
			info.Visible = append(info.Visible, d)
			info.NonnullWhen = r.nonnullWhen([]*Annotation{a})
		case "Lkotlin/annotations/jvm/UnderMigration;":
			info.Visible = append(info.Visible, d)
			for _, arg := range a.Args {
				if arg == "IGNORE" || arg == "WARN" || arg == "STRICT" {
					info.MigrationStatus = arg
				}
			}
		case "Ljavax/annotation/meta/TypeQualifierDefault;":
			info.Visible = append(info.Visible, d)
			info.QualifierDefault = []string{}
			for _, arg := range a.Args {
				if arg != "ElementType" && arg != "value" && strings.ToUpper(arg) == arg {
					info.QualifierDefault = append(info.QualifierDefault, arg)
				}
			}
		default:
			info.Visible = append(info.Visible, d)
			if len(a.toks) > 0 {
				info.AnnotationValues = append(info.AnnotationValues, classfile.Annotation{Type: d, Values: r.s.annotationValues(r.c, a)})
			}
		}
	}
}

// Names returns the internal names of the classes, sorted.
func (s *Set) Names() []string {
	names := make([]string, 0, len(s.classes))
	for n := range s.classes {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Has reports whether a class is one of the Java sources', by internal
// name.
func (s *Set) Has(name string) bool { return s.classes[name] != nil }

func (s *Set) isInterface(name string) bool {
	if c := s.classes[name]; c != nil {
		return c.Kind == KindInterface || c.Kind == KindAnnotation
	}
	if s.Outside == nil {
		return false
	}
	_, iface := s.Outside.Supers(name)
	return iface
}

func (s *Set) known(name string) bool {
	return s.classes[name] != nil || s.Outside != nil && s.Outside.Has(name)
}

// internalName returns a class's internal name.
func internalName(c *Class) string {
	if c.Outer != nil {
		return internalName(c.Outer) + "$" + c.Name
	}
	if c.file.Package == "" {
		return c.Name
	}
	return strings.ReplaceAll(c.file.Package, ".", "/") + "/" + c.Name
}

// static reports whether a nested class has no outer instance: declared
// static, or an interface, enum, record or annotation, or a member of an
// interface.
func static(c *Class) bool {
	return c.Outer == nil || c.Flags&classfile.AccStatic != 0 || c.Kind != KindClass ||
		c.Outer.Kind == KindInterface || c.Outer.Kind == KindAnnotation
}

// resolver resolves the names of the types used in a class, or in one of
// its methods, with the method's type parameters.
type resolver struct {
	s       *Set
	c       *Class
	mparams []*TypeParam
	// noInherit is set while resolving a top-level class's supertypes,
	// which the member types it inherits from them can't name.
	noInherit bool
}

// classLiteral returns the class of the class literal that annotation
// arguments args, as Annotation has them, give the argument name: S of
// with = S.class or with = a.b.S.class.
func (r *resolver) classLiteral(args []string, name string) string {
	i := slices.Index(args, name)
	if i < 0 {
		return ""
	}
	end := slices.Index(args[i+1:], "class")
	if end < 1 {
		return ""
	}
	parts := args[i+1 : i+1+end]
	if len(parts) == 1 {
		n, _ := r.lookup(parts[0])
		return n
	}
	return r.s.qualified(strings.Join(parts, "."))
}

// annotationNames returns the descriptors of annotations as, La/b/C;, as
// a class file's member has them; an annotation whose name doesn't
// resolve keeps the name it is written with.
func (r *resolver) annotationNames(as []*Annotation) []string {
	var out []string
	for _, a := range as {
		name := strings.ReplaceAll(a.Name, ".", "/")
		if !strings.Contains(a.Name, ".") {
			if n, _ := r.lookup(a.Name); n != "" {
				name = n
			}
		}
		out = append(out, "L"+name+";")
	}
	return out
}

// withOthers returns out, a field's or a parameter's nullability
// annotations, with the descriptors of its other annotations as, as its
// class file lists them all: one may be a nickname of JSR-305's
// qualifier, such as @MyNonnull, which the checker resolves.
func (r *resolver) withOthers(out []string, as []*Annotation) []string {
	for _, a := range as {
		if nullabilityNames[a.Name[strings.LastIndexByte(a.Name, '.')+1:]] {
			continue // nullability's
		}
		for _, c := range r.annotations([]*Annotation{a}) {
			if !slices.Contains(out, c.Type) {
				out = append(out, c.Type)
			}
		}
	}
	return out
}

// lookup resolves a simple type name to a class's internal name, or to a
// type variable.
func (r *resolver) lookup(name string) (string, *TypeParam) {
	for _, tp := range r.mparams {
		if tp.Name == name {
			return "", tp
		}
	}
	for k := r.c; k != nil; k = k.Outer {
		// A class's own type parameter comes before its nested classes,
		// as in kotlinc's Java resolution (KT-88935): in class x<T> with
		// a nested class T, a bare T is the type parameter.
		for _, tp := range k.TypeParams {
			if tp.Name == name {
				return "", tp
			}
		}
		if k.Name == name {
			return internalName(k), nil
		}
		for _, n := range k.Nested {
			if n.Name == name {
				return internalName(n), nil
			}
		}
		if !r.noInherit {
			if n := r.inherited(k, name, 0); n == ambiguous {
				return r.missing(name), nil
			} else if n != "" {
				return n, nil
			}
		}
	}
	f := r.c.file
	for _, imp := range f.Imports {
		if !imp.Static && !imp.Star && (imp.Name == name || strings.HasSuffix(imp.Name, "."+name)) {
			return r.s.qualified(imp.Name), nil
		}
	}
	pkg := ""
	if f.Package != "" {
		pkg = strings.ReplaceAll(f.Package, ".", "/") + "/"
	}
	if r.s.known(pkg + name) {
		return pkg + name, nil
	}
	// Classes that star imports name: two of them make the name
	// ambiguous, which kotlinc leaves unresolved.
	found := ""
	for _, imp := range f.Imports {
		if !imp.Star {
			continue
		}
		// import a.b.* names a package's classes, and import a.b.C.* and
		// import static a.b.C.* the nested classes of C.
		n := ""
		if p := strings.ReplaceAll(imp.Name, ".", "/") + "/" + name; !imp.Static && r.s.known(p) {
			n = p
		} else {
			n = r.s.memberType(r.s.qualified(imp.Name), name, 0)
		}
		switch {
		case n == "" || n == found:
		case found != "" || n == ambiguous:
			return r.missing(name), nil
		default:
			found = n
		}
	}
	if found != "" {
		return found, nil
	}
	for _, imp := range f.Imports {
		if imp.Static && !imp.Star && strings.HasSuffix(imp.Name, "."+name) {
			if n := r.s.qualified(imp.Name); r.s.known(n) {
				return n, nil
			}
		}
	}
	if r.s.known("java/lang/" + name) {
		return "java/lang/" + name, nil
	}
	return "", nil
}

// ambiguous is what inherited and memberType return for a member type
// that a class inherits from more than one supertype, different classes
// of the same name, which kotlinc leaves unresolved.
const ambiguous = "?"

// missing returns the name a type that doesn't resolve has: a class of
// the package that doesn't exist, as javac would complain.
func (r *resolver) missing(name string) string {
	if r.c.file.Package == "" {
		return name
	}
	return strings.ReplaceAll(r.c.file.Package, ".", "/") + "/" + name
}

// inherited returns the internal name of a member type that class k
// inherits from its supertypes, "", or ambiguous.
func (r *resolver) inherited(k *Class, name string, depth int) string {
	if depth > 16 {
		return ""
	}
	sr := superResolver(r.s, k)
	var supers []string
	for _, t := range append(append([]*Type{}, k.Extends...), k.Implements...) {
		if super, _ := sr.classType(t); super != "" {
			supers = append(supers, super)
		}
	}
	return r.s.inheritedFrom(supers, name, depth)
}

// inheritedFrom returns the member type of the given name of a class with
// supertypes supers: the one they have, "", or ambiguous if they have
// different ones.
func (s *Set) inheritedFrom(supers []string, name string, depth int) string {
	found := ""
	for _, super := range supers {
		switch n := s.memberType(super, name, depth+1); {
		case n == "" || n == found:
		case n == ambiguous || found != "":
			return ambiguous
		default:
			found = n
		}
	}
	return found
}

// memberType returns the internal name of a member type of a class,
// declared or inherited, "", or ambiguous.
func (s *Set) memberType(class, name string, depth int) string {
	if depth > 16 {
		return ""
	}
	if n := class + "$" + name; s.known(n) {
		return n
	}
	if c := s.classes[class]; c != nil {
		return (&resolver{s: s, c: c}).inherited(c, name, depth)
	}
	if s.Outside == nil {
		return ""
	}
	supers, _ := s.Outside.Supers(class)
	return s.inheritedFrom(supers, name, depth)
}

// typeQualified returns the internal name of the class a qualified type
// names, as Java reads it from the left: the first prefix that is a class,
// with the rest its nested classes, so class a.b's nested c hides package
// a.b's class c. Else, or if those nested classes don't exist, as
// qualified, which an import's name is resolved by: kotlinc reads import
// a.b.c as package a.b's class c.
func (s *Set) typeQualified(name string) string {
	segs := strings.Split(name, ".")
	for k := 1; k < len(segs)-1; k++ {
		if s.known(strings.Join(segs[:k+1], "/")) {
			if n := strings.Join(segs[:k], "/") + "/" + strings.Join(segs[k:], "$"); s.known(n) {
				return n
			}
		}
	}
	return s.qualified(name)
}

// qualified returns the internal name of a class by its dotted name: the
// longest package prefix a class exists in, or, if none does, the
// segments after the first capitalized one are nested classes.
func (s *Set) qualified(name string) string {
	segs := strings.Split(name, ".")
	join := func(k int) string {
		return strings.Join(append([]string{strings.Join(segs[:k], "/")}, strings.Join(segs[k:], "$")), "/")
	}
	for k := len(segs) - 1; k >= 1; k-- {
		if n := join(k); s.known(n) {
			return n
		}
	}
	if s.known(strings.Join(segs, "$")) {
		return strings.Join(segs, "$")
	}
	for k, seg := range segs {
		if r, _ := utf8First(seg); unicode.IsUpper(r) {
			if k == 0 {
				return strings.Join(segs, "$")
			}
			return join(k)
		}
	}
	return strings.Join(segs, "/")
}

func utf8First(s string) (rune, bool) {
	for _, r := range s {
		return r, true
	}
	return 0, false
}

// classType resolves a class type's name, or returns the type variable
// it names.
func (r *resolver) classType(t *Type) (string, *TypeParam) {
	n, tp := r.lookup(t.Segs[0].Name)
	if tp != nil {
		return "", tp
	}
	if n != "" {
		for _, seg := range t.Segs[1:] {
			if m := r.s.memberType(n, seg.Name, 0); m != "" && m != ambiguous {
				n = m
				continue
			}
			// a.b where a is a class without a member type b, but a
			// package's class: as K2, the package's, test.d's a.b with
			// a class test.a and a class a.b.
			names := make([]string, len(t.Segs))
			for i, seg := range t.Segs {
				names[i] = seg.Name
			}
			if q := r.s.qualified(strings.Join(names, ".")); r.s.known(q) {
				return q, nil
			}
			n += "$" + seg.Name
		}
		return n, nil
	}
	names := make([]string, len(t.Segs))
	for i, seg := range t.Segs {
		names[i] = seg.Name
	}
	if len(names) == 1 {
		// Unknown: in the same package, as javac would complain.
		pkg := ""
		if r.c.file.Package != "" {
			pkg = strings.ReplaceAll(r.c.file.Package, ".", "/") + "/"
		}
		return pkg + names[0], nil
	}
	return r.s.typeQualified(strings.Join(names, ".")), nil
}

var primDesc = map[string]string{
	"boolean": "Z", "byte": "B", "char": "C", "short": "S", "int": "I", "long": "J",
	"float": "F", "double": "D", "void": "V",
}

// desc returns a type's descriptor: a type variable's is its first bound's.
func (r *resolver) desc(t *Type) string {
	return strings.Repeat("[", t.Dims) + r.erasure(t, 0)
}

func (r *resolver) erasure(t *Type, depth int) string {
	if t.Prim != "" {
		return primDesc[t.Prim]
	}
	n, tp := r.classType(t)
	if tp != nil {
		if len(tp.Bounds) == 0 || depth > 8 {
			return "Ljava/lang/Object;"
		}
		b := tp.Bounds[0]
		return strings.Repeat("[", b.Dims) + r.erasure(b, depth+1)
	}
	return "L" + n + ";"
}

// generic reports whether a type needs a generic signature: it has type
// arguments or is a type variable.
func (r *resolver) generic(t *Type) bool {
	if t.Prim != "" {
		return false
	}
	for _, seg := range t.Segs {
		if len(seg.Args) > 0 {
			return true
		}
	}
	n, tp := r.classType(t)
	if tp != nil {
		return true
	}
	_, implied := r.impliedOuter(t, n)
	return implied
}

// sig returns a type's generic signature. A nested class's type whose
// outer class has type arguments is javac's Outer<A>.Inner<B>; otherwise
// only the last segment's type arguments are kept.
func (r *resolver) sig(t *Type) string {
	var b strings.Builder
	b.WriteString(strings.Repeat("[", t.Dims))
	if t.Prim != "" {
		b.WriteString(primDesc[t.Prim])
		return b.String()
	}
	n, tp := r.classType(t)
	if tp != nil {
		b.WriteString("T" + tp.Name + ";")
		return b.String()
	}
	if s, ok := r.impliedOuter(t, n); ok {
		b.WriteString(s)
		return b.String()
	}
	if s, ok := r.innerSig(t, n); ok {
		b.WriteString(s)
		return b.String()
	}
	b.WriteString("L" + n)
	r.argsSig(&b, t.Segs[len(t.Segs)-1].Args)
	b.WriteByte(';')
	return b.String()
}

// innerSig returns the signature of t, of class n, as Outer<A>.Inner<B>,
// if a segment before its last has type arguments.
func (r *resolver) innerSig(t *Type, n string) (string, bool) {
	first := slices.IndexFunc(t.Segs[:len(t.Segs)-1], func(s Seg) bool { return len(s.Args) > 0 })
	if first < 0 {
		return "", false
	}
	outer, _ := r.classType(&Type{Segs: t.Segs[:first+1]})
	if !strings.HasPrefix(n, outer+"$") {
		return "", false
	}
	var b strings.Builder
	b.WriteString("L" + outer)
	r.argsSig(&b, t.Segs[first].Args)
	prev := outer
	for i := first + 1; i < len(t.Segs); i++ {
		name := n
		if i < len(t.Segs)-1 {
			name, _ = r.classType(&Type{Segs: t.Segs[:i+1]})
		}
		if !strings.HasPrefix(name, prev+"$") {
			return "", false
		}
		b.WriteString("." + name[len(prev)+1:])
		r.argsSig(&b, t.Segs[i].Args)
		prev = name
	}
	b.WriteByte(';')
	return b.String(), true
}

// argsSig writes the signature of type arguments, if there are any.
func (r *resolver) argsSig(b *strings.Builder, args []*TypeArg) {
	if len(args) == 0 {
		return
	}
	b.WriteByte('<')
	for _, a := range args {
		switch a.Wild {
		case '*':
			b.WriteByte('*')
			continue
		case '+', '-':
			b.WriteByte(a.Wild)
		}
		b.WriteString(r.sig(a.Type))
	}
	b.WriteByte('>')
}

func (r *resolver) boundInterface(t *Type) bool {
	if t.Prim != "" || t.Dims > 0 {
		return false
	}
	n, tp := r.classType(t)
	return tp == nil && r.s.isInterface(n)
}

// boundAnnotations returns the descriptors of the nullability annotations
// on the bounds of type parameters tps, and on them, by type parameter, as a class
// file's type annotations give them (classfile.Info.BoundAnnotations),
// or nil if there are none.
func (r *resolver) boundAnnotations(tps []*TypeParam) [][]string {
	var out [][]string
	for i, tp := range tps {
		// The type parameter's own annotations, <@NotNull T>, are as its
		// bound's (javac's TargetTypeParam), but jSpecify's, which are
		// misplaced there and K2 ignores (see classfile's).
		var own []*Annotation
		for _, a := range tp.Annotations {
			if !r.jspecify(a, "Nullable") && !r.jspecify(a, "NonNull") && !r.jspecify(a, "NullnessUnspecified") {
				own = append(own, a)
			}
		}
		for _, b := range append([]*Type{{Annotations: own}}, tp.Bounds...) {
			if ds := r.nullability(b.Annotations); len(ds) > 0 {
				for len(out) <= i {
					out = append(out, nil)
				}
				out[i] = append(out[i], ds...)
			}
		}
	}
	return out
}

// boundTypeNulls appends to out the nullability annotations inside the
// bounds of type parameters tps, as a class file's type annotations with
// target have them: Collection<@NotNull Object> of K extends
// Collection<@NotNull Object>. Those at the top of a bound are
// boundAnnotations'.
func (r *resolver) boundTypeNulls(out []classfile.TypeNull, target byte, tps []*TypeParam) []classfile.TypeNull {
	for i, tp := range tps {
		// The interface bounds follow the class bound's place, which is
		// empty if the first bound is an interface, as in typeParamsSig.
		first := 0
		if len(tp.Bounds) > 0 && r.boundInterface(tp.Bounds[0]) {
			first = 1
		}
		for j, b := range tp.Bounds {
			k := first + j
			for _, n := range r.typeNulls(nil, target, i, b, nil) {
				if len(n.Path) > 0 {
					n.Bound = k
					out = append(out, n)
				}
			}
		}
	}
	return out
}

func (r *resolver) typeParamsSig(tps []*TypeParam) string {
	if len(tps) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('<')
	for _, tp := range tps {
		b.WriteString(tp.Name + ":")
		if len(tp.Bounds) == 0 {
			b.WriteString("Ljava/lang/Object;")
		}
		for i, bound := range tp.Bounds {
			// An interface bound follows the class bound's place.
			if i > 0 || i == 0 && r.boundInterface(bound) {
				b.WriteByte(':')
			}
			b.WriteString(r.sig(bound))
		}
	}
	b.WriteByte('>')
	return b.String()
}

// Info returns the class file view of a class, by internal name.
func (s *Set) Info(name string) (*classfile.Info, error) {
	c := s.classes[name]
	if c == nil {
		return nil, &missingError{name}
	}
	r := &resolver{s: s, c: c}
	info := &classfile.Info{Name: name, StabilityInferred: -1, Deprecated: r.deprecation(c.Annotations, c.DocDeprecated)}
	// A nested class's access is public if it is protected, and package
	// if it is private: the InnerClasses attribute has its own.
	flags := c.Flags & (classfile.AccPublic | classfile.AccFinal | classfile.AccAbstract)
	if c.Outer != nil && (c.Outer.Kind == KindInterface || c.Outer.Kind == KindAnnotation || c.Flags&classfile.AccProtected != 0) {
		flags |= classfile.AccPublic
	}
	var supers []*Type
	switch c.Kind {
	case KindClass:
		if name != "java/lang/Object" {
			info.Super = "java/lang/Object"
		}
		if len(c.Extends) > 0 && !s.cyclic(c) {
			info.Super, _ = r.superType(c.Extends[0])
			r.unresolved(info, c.Extends[0])
		}
		supers = c.Implements
	case KindInterface:
		flags |= classfile.AccInterface | classfile.AccAbstract
		info.Super = "java/lang/Object"
		// interface I implements J, which javac rejects, extends J for
		// K2's Java model, as kc reads it too.
		supers = append(slices.Clone(c.Extends), c.Implements...)
	case KindAnnotation:
		flags |= classfile.AccInterface | classfile.AccAbstract | classfile.AccAnnotation
		info.Super = "java/lang/Object"
		info.Interfaces = []string{"java/lang/annotation/Annotation"}
	case KindEnum:
		flags |= classfile.AccEnum | classfile.AccFinal
		info.Super = "java/lang/Enum"
		supers = c.Implements
	case KindRecord:
		flags |= classfile.AccFinal
		info.Super = "java/lang/Record"
		supers = c.Implements
		for _, p := range c.Components {
			info.RecordComponents = append(info.RecordComponents, p.Name)
		}
	}
	if c.Kind == KindEnum && c.ConstantBodies {
		flags &^= classfile.AccFinal
		for _, m := range c.Methods {
			if m.Flags&classfile.AccAbstract != 0 {
				flags |= classfile.AccAbstract
			}
		}
	}
	info.Access = flags | classfile.AccSuper
	if c.Kind == KindInterface || c.Kind == KindAnnotation {
		info.Access &^= classfile.AccSuper
	}
	for _, t := range supers {
		n, _ := r.superType(t)
		info.Interfaces = append(info.Interfaces, n)
		r.unresolved(info, t)
	}
	if !slices.ContainsFunc(info.Unresolved, func(n string) bool { return n != "" }) {
		info.Unresolved = nil
	}
	info.Sealed = c.Sealed
	for _, t := range c.Permits {
		if n, _ := r.superType(t); n != "" && n != "java/lang/Object" {
			info.Permitted = append(info.Permitted, n)
		}
	}
	if c.Sealed && len(c.Permits) == 0 {
		info.Permitted = s.sameFileSubclasses(c, name)
	}
	if c.Outer != nil {
		// As javac writes it: the class's own kind flags too.
		access := c.Flags | flags&(classfile.AccInterface|classfile.AccAbstract|classfile.AccAnnotation|classfile.AccEnum|classfile.AccFinal)
		if static(c) {
			access |= classfile.AccStatic
		}
		if c.Outer.Kind == KindInterface || c.Outer.Kind == KindAnnotation {
			access |= classfile.AccPublic
		}
		info.Inner = &classfile.InnerClass{Outer: internalName(c.Outer), Access: access}
	}

	// The class's signature, if it is generic or has generic supertypes,
	// as an enum's Enum<E> is.
	generic := len(c.TypeParams) > 0 || c.Kind == KindEnum
	for _, t := range append(append([]*Type{}, c.Extends...), c.Implements...) {
		generic = generic || r.generic(t)
	}
	if generic {
		var b strings.Builder
		b.WriteString(r.typeParamsSig(c.TypeParams))
		switch {
		case c.Kind == KindClass && len(c.Extends) > 0:
			b.WriteString(r.sig(c.Extends[0]))
		case c.Kind == KindEnum:
			b.WriteString("Ljava/lang/Enum<L" + name + ";>;")
		case c.Kind == KindRecord:
			b.WriteString("Ljava/lang/Record;")
		default:
			b.WriteString("Ljava/lang/Object;")
		}
		for _, t := range supers {
			b.WriteString(r.sig(t))
		}
		info.Sig = b.String()
	}
	info.BoundAnnotations = r.boundAnnotations(c.TypeParams)
	info.TypeNulls = r.boundTypeNulls(info.TypeNulls, classfile.TargetClassTypeParamBound, c.TypeParams)
	r.classAnnotations(info, c.Annotations)
	info.NullMarked = r.ownNullMarked(c.Annotations)
	if c.Kind == KindClass && len(c.Extends) > 0 {
		info.TypeNulls = r.typeNulls(info.TypeNulls, classfile.TargetSupertype, 65535, c.Extends[0], nil)
	}
	for i, t := range supers {
		info.TypeNulls = r.typeNulls(info.TypeNulls, classfile.TargetSupertype, i, t, nil)
	}

	for _, a := range c.Annotations {
		switch a.Name {
		case "Retention", "java.lang.annotation.Retention":
			for _, arg := range a.Args {
				if arg == "RUNTIME" || arg == "CLASS" || arg == "SOURCE" {
					info.Retention = arg
				}
			}
		case "Serializable", "kotlinx.serialization.Serializable":
			if n, _ := r.lookup("Serializable"); a.Name == "Serializable" && n != "kotlinx/serialization/Serializable" {
				continue
			}
			info.SerialWith = r.classLiteral(a.Args, "with")
		case "Repeatable", "java.lang.annotation.Repeatable":
			if n, _ := r.lookup("Repeatable"); a.Name == "Repeatable" && n != "java/lang/annotation/Repeatable" {
				continue
			}
			args := a.Args
			if len(args) == 0 || args[0] != "value" {
				args = append([]string{"value"}, args...)
			}
			info.Repeatable = r.classLiteral(args, "value")
		case "kotlin.annotation.Target":
			info.KotlinTargets = []string{} // allowedTargets = {} allows none
			for _, arg := range a.Args {
				if strings.ToUpper(arg) == arg {
					info.KotlinTargets = append(info.KotlinTargets, arg)
				}
			}
		case "Target", "java.lang.annotation.Target":
			if n, _ := r.lookup("Target"); a.Name == "Target" && n == "kotlin/annotation/Target" {
				info.KotlinTargets = []string{}
				for _, arg := range a.Args {
					if strings.ToUpper(arg) == arg {
						info.KotlinTargets = append(info.KotlinTargets, arg)
					}
				}
				continue
			}
			for _, arg := range a.Args {
				if arg != "ElementType" && strings.ToUpper(arg) == arg {
					info.JavaTargets = append(info.JavaTargets, arg)
				}
			}
		case "PurelyImplements", "kotlin.jvm.PurelyImplements":
			if n, _ := r.lookup("PurelyImplements"); a.Name == "PurelyImplements" && n != "kotlin/jvm/PurelyImplements" {
				continue
			}
			if len(a.Strings) == 1 {
				info.PurelyImplements = a.Strings[0]
			}
		case "SubclassOptInRequired", "kotlin.SubclassOptInRequired":
			if n, _ := r.lookup("SubclassOptInRequired"); a.Name == "SubclassOptInRequired" && n != "kotlin/SubclassOptInRequired" {
				continue
			}
			// Its markers' class literals: A.class, or {A.class, b.B.class}.
			var parts []string
			for _, arg := range a.Args {
				switch {
				case arg == "markerClass" && len(parts) == 0:
				case arg == "class":
					if len(parts) > 0 {
						if n := r.classLiteral(append(append([]string{"_"}, parts...), "class"), "_"); n != "" {
							info.SubclassOptIn = append(info.SubclassOptIn, n)
						}
					}
					parts = nil
				default:
					parts = append(parts, arg)
				}
			}
		}
	}

	iface := c.Kind == KindInterface || c.Kind == KindAnnotation
	for _, f := range c.Fields {
		access := f.Flags
		if iface {
			access |= classfile.AccPublic | classfile.AccStatic | classfile.AccFinal
		}
		m := classfile.Member{Access: access, Name: f.Name, Desc: r.desc(f.Type), Annotations: r.withOthers(r.nullability(f.Annotations), f.Annotations), When: r.nonnullWhen(f.Annotations), Deprecated: r.deprecation(f.Annotations, f.DocDeprecated),
			TypeNulls: r.typeNulls(nil, classfile.TargetField, 0, f.Type, nil)}
		if r.generic(f.Type) {
			m.Sig = r.sig(f.Type)
		}
		if access&classfile.AccStatic != 0 && access&classfile.AccFinal != 0 && f.Init != nil {
			m.Constant, m.KotlinReads = s.constant(c, f, nil)
			m.MaybeConstant = len(m.KotlinReads) > 0
		}
		info.Fields = append(info.Fields, m)
	}
	for i, k := range c.Constants {
		m := classfile.Member{Access: classfile.AccPublic | classfile.AccStatic | classfile.AccFinal | classfile.AccEnum,
			Name: k, Desc: "L" + name + ";"}
		if i < len(c.ConstantMods) {
			m.Deprecated = r.deprecation(c.ConstantMods[i].Annotations, c.ConstantMods[i].DocDeprecated)
		}
		info.Fields = append(info.Fields, m)
	}
	for _, p := range c.Components {
		m := classfile.Member{Access: classfile.AccPrivate | classfile.AccFinal, Name: p.Name, Desc: r.desc(p.Type)}
		if r.generic(p.Type) {
			m.Sig = r.sig(p.Type)
		}
		info.Fields = append(info.Fields, m)
	}

	hasCtor := false
	declared := map[string]bool{}
	for _, m := range c.Methods {
		mr := &resolver{s: s, c: c, mparams: m.TypeParams}
		access := m.Flags
		if m.Varargs {
			access |= classfile.AccVarargs
		}
		if iface && m.Ret != nil {
			if access&classfile.AccPrivate == 0 {
				access |= classfile.AccPublic
			}
			// Abstract unless default, static or private, as Kotlin's
			// Java model has it, a body or not: an interface method with
			// a body without default, which javac rejects, still makes
			// the interface a SAM type
			// (platformTypes/noAnnotationInClassPath.kt).
			if access&(classfile.AccStatic|classfile.AccPrivate) == 0 && !m.Default {
				access |= classfile.AccAbstract
			}
		}
		var params []*Type
		var outer *Type
		if m.Ret == nil {
			hasCtor = true
			if c.Kind == KindEnum {
				access = access&^(classfile.AccPublic|classfile.AccProtected) | classfile.AccPrivate
			}
			outer = outerParam(c)
		}
		for _, p := range m.Params {
			params = append(params, p.Type)
		}
		ret := m.Ret
		if ret == nil {
			ret = &Type{Prim: "void"}
		}
		desc, sig := mr.methodDesc(m.TypeParams, outer, params, ret, m.Throws)
		declared[m.Name+desc] = true
		mm := classfile.Member{Access: access, Name: m.Name, Desc: desc, Sig: sig, Annotations: mr.methodAnnotations(m.Annotations), When: mr.nonnullWhen(m.Annotations), Deprecated: mr.deprecation(m.Annotations, m.DocDeprecated)}
		mm.NullMarked = mr.ownNullMarked(m.Annotations)
		mm.TypeNulls = mr.typeNulls(nil, classfile.TargetReturn, 0, m.Ret, nil)
		mm.Hidden = mm.Deprecated != nil && mm.Deprecated.Level == "HIDDEN"
		mm.BoundAnnotations = mr.boundAnnotations(m.TypeParams)
		mm.TypeNulls = mr.boundTypeNulls(mm.TypeNulls, classfile.TargetTypeParamBound, m.TypeParams)
		if c.Kind == KindAnnotation && m.HasDefault {
			mm.Default = s.annotationDefault(c, m, desc)
		}
		for i, p := range m.Params {
			mm.ParamNames = append(mm.ParamNames, p.Name)
			mm.TypeNulls = mr.typeNulls(mm.TypeNulls, classfile.TargetParam, i, p.Type, nil)
			if as := mr.withOthers(mr.nullability(p.Annotations), p.Annotations); as != nil {
				if mm.ParamAnnotations == nil {
					mm.ParamAnnotations = make([][]string, len(m.Params))
				}
				mm.ParamAnnotations[i] = as
			}
			if w := mr.nonnullWhen(p.Annotations); w != "" {
				if mm.ParamWhen == nil {
					mm.ParamWhen = make([]string, len(m.Params))
				}
				mm.ParamWhen[i] = w
			}
		}
		info.Methods = append(info.Methods, mm)
	}
	var canonical []*Type // a record's canonical constructor's parameters
	for _, p := range c.Components {
		canonical = append(canonical, p.Type)
	}
	if desc, _ := r.methodDesc(nil, nil, canonical, &Type{Prim: "void"}, nil); c.Kind == KindRecord && declared["<init>"+desc] {
		hasCtor = true
	} else if c.Kind == KindRecord {
		hasCtor = false
	}
	if !hasCtor && (c.Kind == KindClass || c.Kind == KindRecord) {
		// The default constructor has the class's access.
		access := c.Flags & (classfile.AccPublic | classfile.AccProtected | classfile.AccPrivate)
		if c.Outer != nil && (c.Outer.Kind == KindInterface || c.Outer.Kind == KindAnnotation) {
			access = classfile.AccPublic
		}
		var params []*Type
		if c.Kind == KindRecord {
			access, params = classfile.AccPublic, canonical
		}
		desc, sig := r.methodDesc(nil, outerParam(c), params, &Type{Prim: "void"}, nil)
		info.Methods = append(info.Methods, classfile.Member{Access: access, Name: "<init>", Desc: desc, Sig: sig})
	}
	for _, p := range c.Components {
		desc, sig := r.methodDesc(nil, nil, nil, p.Type, nil)
		if !declared[p.Name+desc] {
			info.Methods = append(info.Methods, classfile.Member{Access: classfile.AccPublic, Name: p.Name, Desc: desc, Sig: sig})
		}
	}
	if c.Kind == KindRecord {
		for _, m := range []classfile.Member{
			{Name: "toString", Desc: "()Ljava/lang/String;"},
			{Name: "hashCode", Desc: "()I"},
			{Name: "equals", Desc: "(Ljava/lang/Object;)Z"},
		} {
			if !declared[m.Name+m.Desc] {
				m.Access = classfile.AccPublic | classfile.AccFinal
				info.Methods = append(info.Methods, m)
			}
		}
	}
	if c.Kind == KindEnum {
		info.Methods = append(info.Methods,
			classfile.Member{Access: classfile.AccPublic | classfile.AccStatic, Name: "values", Desc: "()[L" + name + ";"},
			classfile.Member{Access: classfile.AccPublic | classfile.AccStatic, Name: "valueOf", Desc: "(Ljava/lang/String;)L" + name + ";"})
	}
	return info, nil
}

// cyclic reports whether class c is its own superclass, by way of others:
// javac rejects it, and what looks through superclasses would not end.
func (s *Set) cyclic(c *Class) bool {
	k := c
	for range len(s.classes) {
		if len(k.Extends) == 0 || k.Kind != KindClass {
			return false
		}
		n, _ := superResolver(s, k).classType(k.Extends[0])
		if k = s.classes[n]; k == nil {
			return false
		}
		if k == c {
			return true
		}
	}
	return false
}

// superResolver resolves the names in class k's supertypes: in the scope
// of its outer class, or of its file, where the member types k inherits
// aren't.
func superResolver(s *Set, k *Class) *resolver {
	if k.Outer != nil {
		return &resolver{s: s, c: k.Outer}
	}
	return &resolver{s: s, c: k, noInherit: true}
}

// sameFileSubclasses returns the classes of sealed class c's file that
// extend it directly: as javac infers them, those it permits when it has
// no permits clause.
func (s *Set) sameFileSubclasses(c *Class, name string) []string {
	var out []string
	var walk func(k *Class)
	walk = func(k *Class) {
		if k != c {
			for _, t := range append(slices.Clone(k.Extends), k.Implements...) {
				if n, _ := superResolver(s, k).classType(t); n == name {
					out = append(out, internalName(k))
					break
				}
			}
		}
		for _, n := range k.Nested {
			walk(n)
		}
	}
	for _, k := range c.file.Classes {
		walk(k)
	}
	return out
}

// superType resolves a supertype's name.
func (r *resolver) superType(t *Type) (string, *TypeParam) {
	n, tp := superResolver(r.s, r.c).classType(t)
	if n == "" && tp == nil {
		return "java/lang/Object", nil
	}
	return n, tp
}

// unresolved adds written supertype t to info.Unresolved: its simple name
// if it doesn't resolve, else "".
func (r *resolver) unresolved(info *classfile.Info, t *Type) {
	name := ""
	if r.s.Outside != nil && len(t.Segs) > 0 {
		if n, tp := superResolver(r.s, r.c).classType(t); tp == nil && (n == "" || !r.s.known(n)) {
			name = t.Segs[len(t.Segs)-1].Name
		}
	}
	info.Unresolved = append(info.Unresolved, name)
}

// outerParam returns the type of the outer instance an inner class's
// constructors take first, or nil.
func outerParam(c *Class) *Type {
	if static(c) {
		return nil
	}
	return &Type{Segs: []Seg{{Name: c.Outer.Name}}}
}

// methodDesc returns a method's descriptor and its generic signature, or
// "" if it needs none. An inner class's constructor's outer instance is
// in the descriptor only.
func (r *resolver) methodDesc(tps []*TypeParam, outer *Type, params []*Type, ret *Type, throws []*Type) (string, string) {
	var d, s strings.Builder
	generic := len(tps) > 0
	d.WriteByte('(')
	if outer != nil {
		d.WriteString(r.desc(outer))
	}
	s.WriteString(r.typeParamsSig(tps))
	s.WriteByte('(')
	for _, p := range params {
		d.WriteString(r.desc(p))
		s.WriteString(r.sig(p))
		generic = generic || r.generic(p)
	}
	d.WriteByte(')')
	s.WriteByte(')')
	d.WriteString(r.desc(ret))
	s.WriteString(r.sig(ret))
	generic = generic || r.generic(ret)
	// The exceptions, if one is a type variable.
	for _, t := range throws {
		if _, tp := r.classType(t); tp != nil {
			generic = true
			for _, t := range throws {
				s.WriteString("^" + r.sig(t))
			}
			break
		}
	}
	if !generic {
		return d.String(), ""
	}
	return d.String(), s.String()
}

type missingError struct{ name string }

func (e *missingError) Error() string { return "class " + e.name + " not found" }
