package javasrc

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// lombokBuilder is a builder of @Builder or @SuperBuilder.
type lombokBuilder struct {
	c        *Class // the class with the annotation, or whose member has it
	b        *Class // the builder class
	explicit bool   // b is written in the source
	// self and built are the type parameters B and C of a @SuperBuilder
	// builder: its own type, and that of what it builds.
	self, built string
}

// builders adds the builders of c, and the methods that make them.
func (a *lombok) builders(c *Class, v *lombokView) {
	if c.Kind == KindInterface || c.Kind == KindAnnotation {
		return
	}
	isStatic := static(c)
	abstract := c.Flags&classfile.AccAbstract != 0 || c.Sealed
	if an := a.find(c, c.Annotations, "lombok.Builder"); an != nil {
		if (c.Kind == KindClass || c.Kind == KindRecord) && isStatic && !abstract {
			a.builder(c, v, an, nil, false)
		}
	} else if an := a.find(c, c.Annotations, "lombok.experimental.SuperBuilder"); an != nil && c.Kind == KindClass && isStatic {
		a.builder(c, v, an, nil, true)
	}
	for _, m := range v.methods {
		if an := a.find(c, m.Annotations, "lombok.Builder"); an != nil && (m.Ret != nil || isStatic && !abstract) {
			a.builder(c, v, an, m, false)
		}
	}
}

// builder adds the builder of annotation an, on c or its method or
// constructor m.
func (a *lombok) builder(c *Class, v *lombokView, an *lombokAnnotation, m *Method, super bool) {
	access, ok := an.access("access", classfile.AccPublic)
	if !ok {
		return
	}
	// The builder's name.
	name, given := an.str("builderClassName")
	if !given {
		of := c.Name
		if m != nil && m.Ret != nil {
			switch t := m.Ret; {
			case t.Dims > 0:
				return
			case t.Prim != "":
				of = capitalize(t.Prim)
			default:
				of = t.Segs[len(t.Segs)-1].Name
			}
		}
		name = strings.ReplaceAll(a.str("lombok.builder.className", "*Builder"), "*", of)
	}
	if name == "" {
		return
	}
	buildName, builderName := "build", "builder"
	if s, ok := an.str("buildMethodName"); ok {
		buildName = s
	}
	if s, ok := an.str("builderMethodName"); ok {
		builderName = s
	}
	toBuilder, _ := an.flag("toBuilder")
	prefix, _ := an.str("setterPrefix")

	tps, instance := c.TypeParams, false // of what is built, and in the instance of c
	var ret *Type
	var items []*Field
	switch {
	case m == nil:
		ret = selfType(c)
		for _, f := range v.fields {
			if f.Flags&classfile.AccStatic == 0 {
				items = append(items, f)
			}
			if c.Kind == KindRecord && len(items) == len(c.Components) {
				break
			}
		}
	default:
		ret = m.Ret
		if ret == nil {
			ret = selfType(c)
			tps = append(slices.Clone(c.TypeParams), m.TypeParams...)
		} else {
			tps, instance = m.TypeParams, m.Flags&classfile.AccStatic == 0
		}
		for _, p := range m.Params {
			items = append(items, &Field{Modifiers: Modifiers{Annotations: p.Annotations}, Type: p.Type, Name: p.Name})
		}
	}

	b := &lombokBuilder{c: c}
	for _, n := range v.nested {
		if n.Name == name {
			b.b, b.explicit = n, true
		}
	}
	if b.b == nil {
		// Two methods with the builder's name share the first's.
		for _, n := range c.Nested {
			if n.Name == name {
				b.b = n
			}
		}
	}
	if b.b == nil {
		b.b = &Class{Modifiers: Modifiers{Flags: access}, Name: name, TypeParams: tps, Outer: c, file: c.file}
		if !instance {
			b.b.Flags |= classfile.AccStatic
		}
		b.b.Methods = []*Method{{Name: "<init>"}}
		if super {
			b.b.Flags |= classfile.AccAbstract
			// Not names that the builder uses for classes.
			used := map[string]bool{}
			for _, tp := range tps {
				used[tp.Name] = true
			}
			for k := c; k != nil; k = k.Outer {
				used[k.Name] = true
			}
			for _, t := range c.Extends {
				t.names(used)
			}
			for _, f := range items {
				f.Type.names(used)
			}
			b.built, b.self = freeName("C", used), freeName("B", used)
			self := namedType(name, append(typeVars(tps), typeVars([]*TypeParam{{Name: b.built}, {Name: b.self}})...)...)
			b.b.TypeParams = append(slices.Clone(tps), &TypeParam{Name: b.built, Bounds: []*Type{selfType(c)}}, &TypeParam{Name: b.self, Bounds: []*Type{self}})
		}
		c.Nested = append(c.Nested, b.b)
	} else if super && len(b.b.TypeParams) >= 2 {
		n := len(b.b.TypeParams)
		b.built, b.self = b.b.TypeParams[n-2].Name, b.b.TypeParams[n-1].Name
	}

	// A builder that is written may name its type parameters otherwise.
	rename := map[string]string{}
	for i, tp := range tps {
		if i < len(b.b.TypeParams) && b.b.TypeParams[i].Name != tp.Name {
			rename[tp.Name] = b.b.TypeParams[i].Name
		}
	}
	var methods, fields = map[string]bool{}, map[string]bool{}
	for _, m := range b.b.Methods {
		methods[m.Name] = true
	}
	for _, f := range b.b.Fields {
		fields[f.Name] = true
	}
	add := func(m *Method) {
		if !methods[m.Name] {
			methods[m.Name] = true
			b.b.Methods = append(b.b.Methods, m)
		}
	}
	inside := access
	if inside == classfile.AccProtected {
		inside = classfile.AccPublic
	}
	self := selfType(b.b)
	switch {
	case super && b.self == "":
		// Lombok rejects a builder that is written without them.
	case super:
		self = namedType(b.self)
		add(&Method{Modifiers: Modifiers{Flags: classfile.AccProtected | classfile.AccAbstract}, Ret: self, Name: "self"})
		add(&Method{Modifiers: Modifiers{Flags: classfile.AccPublic | classfile.AccAbstract}, Ret: namedType(b.built), Name: buildName})
		a.super[c] = b
	default:
		add(&Method{Modifiers: Modifiers{Flags: inside}, Ret: ret.renamed(rename), Name: buildName})
	}
	named := func(n string) string {
		if strings.TrimSpace(prefix) == "" {
			return n
		}
		return prefix + capitalize(n)
	}
	for _, f := range items {
		t := f.Type.renamed(rename)
		if !fields[f.Name] {
			fields[f.Name] = true
			b.b.Fields = append(b.b.Fields, &Field{Modifiers: Modifiers{Flags: classfile.AccPrivate}, Type: t, Name: f.Name})
		}
		if super && b.self == "" {
			continue
		}
		setter := func(name string, ps ...*Param) {
			add(&Method{Modifiers: Modifiers{Flags: inside}, Ret: self, Name: name, Params: ps})
		}
		singular := a.find(c, f.Annotations, "lombok.Singular")
		if singular == nil {
			setter(named(f.Name), &Param{Type: t, Name: f.Name, Annotations: a.typeUseNulls(c, f.Annotations)})
			continue
		}
		one, _ := singular.str("value")
		if one == "" && a.bool("lombok.singular.auto", true) {
			one = singularize(f.Name)
		}
		all, names := a.singularType(c.file, t)
		if one == "" || all == "" {
			continue
		}
		var ps []*Param
		var args []*TypeArg
		for i, n := range names {
			e := namedType("java.lang.Object")
			if as := t.Segs[len(t.Segs)-1].Args; len(as) > 0 {
				if i >= len(as) {
					ps = nil
					break
				}
				if as[i].Wild == 0 || as[i].Wild == '+' {
					e = as[i].Type
				}
			}
			if n == "" {
				n = one
			}
			ps = append(ps, &Param{Type: e, Name: n})
			args = append(args, &TypeArg{Wild: '+', Type: e})
		}
		if ps == nil {
			continue
		}
		setter(named(one), ps...)
		null := "Lorg/jetbrains/annotations/NotNull;"
		if v, _ := singular.flag("ignoreNullCollections"); v {
			null = "Lorg/jetbrains/annotations/Nullable;"
		}
		setter(named(f.Name), &Param{Type: namedType(all, args...), Name: f.Name, Annotations: []*Annotation{{desc: null}}})
		setter("clear" + capitalize(f.Name))
	}

	// builder() and toBuilder().
	extra := 0
	if super {
		extra = 2
	}
	if len(b.b.TypeParams) != len(tps)+extra {
		return // a builder that is written with others, which kotlinc has no type for
	}
	of := func(tps []*TypeParam) *Type {
		args := typeVars(tps)
		for range extra {
			args = append(args, &TypeArg{Wild: '*'})
		}
		return namedType(name, args...)
	}
	declared := func(n string) bool {
		return slices.ContainsFunc(v.methods, func(m *Method) bool { return m.Name == n })
	}
	made := func(n string) bool {
		return slices.ContainsFunc(c.Methods, func(m *Method) bool { return m.Name == n && len(m.Params) == 0 })
	}
	if builderName != "" && !declared(builderName) && !made(builderName) {
		bm := &Method{Modifiers: Modifiers{Flags: access}, TypeParams: tps, Ret: of(tps), Name: builderName}
		if !instance {
			bm.Flags |= classfile.AccStatic
		}
		c.Methods = append(c.Methods, bm)
	}
	if toBuilder && !declared("toBuilder") && !made("toBuilder") && len(c.TypeParams) == len(tps) {
		c.Methods = append(c.Methods, &Method{Modifiers: Modifiers{Flags: access}, Ret: of(c.TypeParams), Name: "toBuilder"})
	}
}

// names adds the simple names that t is written with to used.
func (t *Type) names(used map[string]bool) {
	for _, s := range t.Segs {
		used[s.Name] = true
		for _, a := range s.Args {
			if a.Type != nil {
				a.Type.names(used)
			}
		}
	}
}

// freeName returns name, with a number if it is used.
func freeName(name string, used map[string]bool) string {
	for n := 1; ; n++ {
		s := name
		if n > 1 {
			s += strconv.Itoa(n)
		}
		if !used[s] {
			return s
		}
	}
}

// superBuilder makes b, a @SuperBuilder builder that isn't written,
// extend that of its class's superclass.
func (a *lombok) superBuilder(b *lombokBuilder) {
	if a.done[b.c] || b.explicit || len(b.c.Extends) == 0 {
		return
	}
	a.done[b.c] = true
	t := b.c.Extends[0]
	s := NewSet(a.files)
	n, _ := superResolver(s, b.c).classType(t)
	parent := a.super[s.classes[n]]
	if parent == nil || parent.explicit {
		return
	}
	if s.cyclic(b.c) {
		return
	}
	args := slices.Clone(t.Segs[len(t.Segs)-1].Args)
	if len(args) != len(parent.c.TypeParams) {
		return // a raw superclass
	}
	args = append(args, typeVars([]*TypeParam{{Name: b.built}, {Name: b.self}})...)
	b.b.Extends = []*Type{namedType(strings.ReplaceAll(strings.ReplaceAll(internalName(parent.b), "/", "."), "$", "."), args...)}
}

// renamed returns t with its type variables renamed.
func (t *Type) renamed(names map[string]string) *Type {
	if len(names) == 0 || t.Prim != "" {
		return t
	}
	out := *t
	out.Segs = slices.Clone(t.Segs)
	if n, ok := names[t.Segs[0].Name]; ok && len(t.Segs) == 1 {
		out.Segs[0].Name = n
	}
	for i, s := range out.Segs {
		args := make([]*TypeArg, len(s.Args))
		for j, a := range s.Args {
			c := *a
			if c.Type != nil {
				c.Type = c.Type.renamed(names)
			}
			args[j] = &c
		}
		if s.Args != nil {
			out.Segs[i].Args = args
		}
	}
	return &out
}

// singularType returns the type that the method that adds several elements
// to a @Singular collection of type t takes, and the names of the
// parameters of the one that adds one, "" for the element's; or "" if
// Lombok has no such builder for t.
func (a *lombok) singularType(f *File, t *Type) (all string, names []string) {
	if t.Prim != "" || t.Dims > 0 {
		return "", nil
	}
	var segs []string
	for _, s := range t.Segs {
		segs = append(segs, s.Name)
	}
	name := strings.Join(segs, ".")
	is := func(pkg string, simple ...string) bool {
		return slices.ContainsFunc(simple, func(s string) bool {
			return name == pkg+"."+s || name == s && (pkg == "java.lang" || a.imported(f, s, pkg+"."+s))
		})
	}
	const guava = "com.google.common.collect"
	switch {
	case is(guava, "ImmutableCollection", "ImmutableList", "ImmutableSet", "ImmutableSortedSet"):
		return "java.lang.Iterable", []string{""}
	case is("java.lang", "Iterable"), is("java.util", "Collection", "List", "Set", "SortedSet", "NavigableSet"):
		if a.bool("lombok.singular.useGuava", false) {
			return "java.lang.Iterable", []string{""}
		}
		return "java.util.Collection", []string{""}
	case is("java.util", "Map", "SortedMap", "NavigableMap"), is(guava, "ImmutableMap", "ImmutableBiMap", "ImmutableSortedMap"):
		return "java.util.Map", []string{"key", "value"}
	case is(guava, "ImmutableTable"):
		return guava + ".Table", []string{"rowKey", "columnKey", "value"}
	}
	return "", nil
}

// singulars are Lombok's endings of plurals and those of their singulars,
// the first that fits a word: -x ends a longer word, X is a word of its
// own in it, and ! has no singular.
var singulars = strings.Fields(`quizzes quiz matrices matrix indices index vertices vertex statuses status
	aliases alias alias ! species ! Axes ! -axes axe sexes sex Testes testis movies movie octopodes octopus
	buses bus Mice mouse Lice louse News ! Men man Women woman minutiae minutia shoes shoe synopses synopsis
	prognoses prognosis theses thesis diagnoses diagnosis bases base analyses analysis Crises crisis
	children child moves move zombies zombie -quies quy -us ! -is ! series ! -ies y -oes o hives hive
	-tives tive -sses ss -ches ch -xes x -shes sh -lves lf -rves rf saves save Leaves leaf -ves ! -ss ! -us ! -s =`)

// singularize returns the singular of the last word of a name, or "".
func singularize(word string) string {
	for i := 0; i < len(singulars); i += 2 {
		end, one := singulars[i], singulars[i+1]
		whole := unicode.IsUpper(rune(end[0]))
		dash := 0
		if end[0] == '-' {
			dash = 1
		}
		at := len(word) - len(end)
		if at < 0 || !strings.EqualFold(word[at+dash:], end[dash:]) {
			continue
		}
		if r, _ := utf8.DecodeRuneInString(word[at:]); whole && at > 0 && !unicode.IsUpper(r) {
			continue
		}
		switch one {
		case "!":
			return ""
		case "=":
			one = ""
		default:
			if unicode.IsUpper(rune(word[at+dash])) {
				one = capitalize(one)
			}
		}
		return word[:at+dash] + one
	}
	return ""
}
