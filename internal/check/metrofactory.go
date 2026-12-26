package check

import (
	"fmt"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The factories of generate-factories=true, an option of kc's: for each
// injected class, class with injected members and @Provides of a binding
// container, the class that Metro 1.6.0 writes for it, and Metro's
// metadata, which name them, so that a graph that kotlinc compiles with
// Metro in another module can use the module's declarations. kc's own
// graphs call the declarations directly, and don't use them. See
// docs/metro-factories.md.

const (
	metroPluginID   = "dev.zacsweers.metro.compiler"
	mFactory        = "dev.zacsweers.metro.internal.Factory"
	mProviderSrc    = "dev.zacsweers.metro.Provider"
	mMembersInjSrc  = "dev.zacsweers.metro.MembersInjector"
	mNeverCalled    = "throw kotlin.IllegalStateException(\"Never called\")"
	mFactoryName    = "MetroFactory"
	mInjectorName   = "MetroMembersInjector"
	mCallableMeta   = "dev.zacsweers.metro.internal.CallableMetadata"
	mDoubleCheckSrc = "dev.zacsweers.metro.internal.DoubleCheck"
)

// mFactories is what the factories of a module's classes keep in their
// metadata, by class: Metro's InjectedClassProto and the provider
// factories of its DependencyGraphProto.
type mFactories struct {
	classes   map[string]*mClassMeta
	order     []string
	container map[string]bool // the binding containers, whose metadata a DependencyGraphProto is
}

type mClassMeta struct {
	factory   bool     // has a MetroFactory
	injector  bool     // has a MetroMembersInjector
	injectFns []string // the injector's inject functions, sorted
	providers [][]byte // ProviderFactoryProtos
	// assistedImpl is set on an @AssistedFactory with an Impl: its
	// function's name.
	assistedImpl string
}

func (fs *mFactories) of(name string) *mClassMeta {
	if fs.classes == nil {
		fs.classes = map[string]*mClassMeta{}
		fs.container = map[string]bool{}
	}
	cm := fs.classes[name]
	if cm == nil {
		cm = &mClassMeta{}
		fs.classes[name] = cm
		fs.order = append(fs.order, name)
	}
	return cm
}

// encode returns the classes' MetroMetadata messages, by internal name.
func (fs *mFactories) encode() map[string][]byte {
	out := map[string][]byte{}
	for _, name := range fs.order {
		cm := fs.classes[name]
		var md pbuf
		md.int(1, 1) // version
		if fs.container[name] {
			var g pbuf
			for _, p := range cm.providers {
				g.msg(2, p)
			}
			md.msg(2, g)
		}
		if cm.factory || cm.injector {
			var ic pbuf
			if cm.factory {
				ic.str(1, mFactoryName)
			}
			if cm.injector {
				var mi pbuf
				mi.str(1, mInjectorName)
				for _, f := range cm.injectFns {
					mi.str(2, f)
				}
				ic.msg(2, mi)
			}
			md.msg(3, ic)
		}
		if cm.assistedImpl != "" {
			var af pbuf
			af.str(1, cm.assistedImpl)
			af.str(2, mImplName)
			md.msg(4, af)
		}
		out[name] = md
	}
	return out
}

// pbuf writes a protocol buffers message.
type pbuf []byte

func (b *pbuf) varint(v uint64) {
	for v >= 0x80 {
		*b = append(*b, byte(v)|0x80)
		v >>= 7
	}
	*b = append(*b, byte(v))
}

func (b *pbuf) int(field, v int) {
	if v == 0 {
		return
	}
	b.varint(uint64(field) << 3)
	b.varint(uint64(v))
}

func (b *pbuf) bool(field int, v bool) {
	if v {
		b.int(field, 1)
	}
}

func (b *pbuf) bytes(field int, v []byte) {
	b.varint(uint64(field)<<3 | 2)
	b.varint(uint64(len(v)))
	*b = append(*b, v...)
}

func (b *pbuf) str(field int, s string) { b.bytes(field, []byte(s)) }
func (b *pbuf) msg(field int, m pbuf)   { b.bytes(field, m) }

// mParam is a parameter of a factory: of an injected constructor or
// member, or of a @Provides.
type mParam struct {
	name  string // of the factory's field and its functions' parameter
	typ   string // the declared type
	field string // the field's type, a Provider
	value string // what passes the field's value as the declared type
	anns  string // the parameter's qualifier, as Kotlin
	wrap  byte   // how the declared type wraps the field's: 0, p, l or q (Provider<Lazy<T>>)
	// assisted is set on an assisted parameter of an assisted-injected
	// class: its @Assisted annotation, as Kotlin. Its value is the
	// factory's invoke's argument, and it has no field.
	assisted string
	// def is the parameter's default value, and site where it is: the
	// factory's functions copy it.
	def  syntax.Expr
	site mDefaultSite
}

// mDefaultSite is where a default value that a factory copies is
// declared, in the class that the factory is nested in: parameter idx of
// its primary constructor (kind p), of its secondary constructor number
// n (s), or of its function name with n parameters (f), which may be in
// a companion block.
type mDefaultSite struct {
	kind byte
	name string
	n    int
	idx  int
	ph   string // the placeholder that the default value replaces
	// of is the internal name of the class whose constructor, p or s,
	// declares the default value, if not the class that gets the members.
	of string
}

// factoryParam returns the factory parameter of a declared parameter
// named name of type t, or false if kc can't write it: Metro gives a
// Provider<T> for T, and for a Provider<T>, () -> T or Lazy<T>
// parameter, whose value its field converts to.
func (m *metroAnalysis) factoryParam(name string, t types.Type, as []*mAnn) (mParam, bool) {
	ts, ok := kotlinTypeSrc(t)
	if !ok {
		return mParam{}, false
	}
	p := mParam{name: name, typ: ts}
	if q := m.qualifierAnn(as); q != nil {
		src, err := m.kotlinAnnSrc(q)
		if err != nil {
			return mParam{}, false
		}
		p.anns = src + " "
	}
	if ob := m.findRole(as, rOptionalBinding); ob != nil {
		// Which Metro reads from the mirror with
		// optional-binding-behavior REQUIRE_OPTIONAL_BINDING.
		src, err := m.kotlinAnnSrc(ob)
		if err != nil {
			return mParam{}, false
		}
		p.anns += src + " "
	}
	x := backtick(name)
	w := m.wrapperOf(t)
	inner := t
	if w.k != 0 {
		inner = t.A.List[len(t.A.List)-1].T
		if iw := m.wrapperOf(inner); iw.k != 0 {
			// Only Provider<Lazy<T>>, which Metro converts to.
			if w.k != 'p' || w.cls.Name != mProvider || iw.k != 'l' || iw.cls.Name != "kotlin/Lazy" {
				return mParam{}, false
			}
			inner = inner.A.List[len(inner.A.List)-1].T
			if m.wrapperOf(inner).k != 0 {
				return mParam{}, false
			}
			w.k = 'q'
		}
	}
	is, ok := kotlinTypeSrc(inner)
	if !ok {
		return mParam{}, false
	}
	p.field = mProviderSrc + "<" + is + ">"
	switch {
	case w.k == 0:
		p.value = x + "()"
	case w.k == 'q':
		p.value = "dev.zacsweers.metro.internal.ProviderOfLazy.create(" + x + ")"
		p.wrap = 'q'
	case w.k == 'f', w.cls.Name == mProvider:
		p.value = x
		p.wrap = 'p'
	case w.cls.Name == "kotlin/Lazy":
		p.value = mDoubleCheckSrc + ".lazy(" + x + ")"
		p.wrap = 'l'
	default:
		return mParam{}, false // another framework's
	}
	return p, true
}

// valueFrom returns what passes the value of field, a Provider, as the
// parameter's declared type.
func (p mParam) valueFrom(field string) string {
	x := backtick(field)
	switch p.wrap {
	case 'q':
		return "dev.zacsweers.metro.internal.ProviderOfLazy.create(" + x + ")"
	case 'p':
		return x
	case 'l':
		return mDoubleCheckSrc + ".lazy(" + x + ")"
	}
	return x + "()"
}

// dedupeFields returns the fields of a factory whose parameters are ps,
// as Metro's dedupeParameters: one for each qualified type that its
// parameters' Providers have, but one for each parameter with a default
// value, and none for assisted ones. slot gives each parameter's field,
// or -1.
func dedupeFields(ps []mParam) (fields []mParam, slot []int) {
	seen := map[string]int{}
	for _, p := range ps {
		switch {
		case p.assisted != "":
			slot = append(slot, -1)
			continue
		case p.def == nil:
			k := p.anns + p.field
			if i, ok := seen[k]; ok {
				slot = append(slot, i)
				continue
			}
			seen[k] = len(fields)
		}
		slot = append(slot, len(fields))
		fields = append(fields, p)
	}
	return fields, slot
}

// uniqueNames renames parameters whose names repeat, as Metro's name
// allocator, with a number.
func uniqueNames(ps []mParam, taken ...string) {
	seen := map[string]bool{}
	for _, n := range taken {
		seen[n] = true
	}
	for i := range ps {
		n := ps[i].name
		for k := 2; seen[n]; k++ {
			n = fmt.Sprintf("%s%d", ps[i].name, k)
		}
		ps[i].name = n
		seen[n] = true
	}
}

// classTypeParams writes a class's type parameters as Kotlin, as
// "<T : B> ", and its type arguments, as "<T>".
func classTypeParams(cls *types.ClassSym) (decl, args string, ok bool) {
	decl, ok = typeParamsSrc(cls.TypeParams)
	if len(cls.TypeParams) > 0 {
		var as []string
		for _, tp := range cls.TypeParams {
			as = append(as, tp.Name)
		}
		args = "<" + strings.Join(as, ", ") + ">"
	}
	return decl, args, ok
}

func params(ps []mParam, f func(p mParam) string) string {
	var out []string
	for _, p := range ps {
		out = append(out, f(p))
	}
	return strings.Join(out, ", ")
}

// factories writes the factories of a class of the program, as Metro.
func (m *metroAnalysis) factories(c *Checker, d *syntax.ClassDecl) {
	cls := d.Sym
	if cls.Private || cls.Inner || cls.Outer != nil && cls.Outer.Local {
		return
	}
	if injected := m.membersInjector(c, d); injected != nil {
		m.injectedFactory(c, d, injected)
	} else if injected, ok := m.superInjections(c, d); ok {
		m.injectedFactory(c, d, injected)
	}
	m.providerFactories(d)
	m.contributedInterface(d)
	if m.findRole(m.annsOf(cls), rAssistedFactory) != nil {
		m.assistedFactories = append(m.assistedFactories, d)
	}
}

// contributedInterface writes, for each scope that an interface
// contributes to with @ContributesTo, the nested interface that extends
// it, which Metro's graphs extend: a graph in another module only gets
// the bindings of the interface's @Provides through it.
func (m *metroAnalysis) contributedInterface(d *syntax.ClassDecl) {
	cls := d.Sym
	as := m.annsOf(cls)
	if !cls.Interface || len(cls.TypeParams) > 0 || m.isContainer(cls) {
		return
	}
	for _, a := range as {
		if a.cls != mContributesTo {
			continue
		}
		sc := m.class(a.args["scope"].class)
		if sc == nil {
			continue
		}
		m.plan.members[cls.Name] = append(m.plan.members[cls.Name], fmt.Sprintf(
			"@dev.zacsweers.metro.internal.MetroContribution(scope = %s::class)\ninterface %s : %s", metroClassName(sc), contributionName(sc), metroClassName(cls)))
	}
}

// mInjected is a member that a members injector injects: its inject
// function's name, its parameters and how it sets them.
type mInjected struct {
	via    string // the injector class, as Kotlin, if not the class's own
	fn     string
	params []mParam
	set    func(x string, args []string) string
}

// membersInjector writes a class's MetroMembersInjector, if it has
// injected members, and returns them. kc writes none for a class whose
// superclasses have injected members.
func (m *metroAnalysis) membersInjector(c *Checker, d *syntax.ClassDecl) []mInjected {
	cls := d.Sym
	if cls.Interface || cls.Object {
		return nil
	}
	out, ok := m.injectedMembers(c, d)
	if !ok || len(out) == 0 {
		return nil
	}
	for s := cls.Super; s != nil && s.Name != "java/lang/Object"; s = s.Super {
		if m.hasInjectedMembers(s) {
			return nil
		}
	}
	return m.writeMembersInjector(cls, out)
}

// injectedMembers returns the members that a class of the program
// declares that are injected, or false if kc can't write a members
// injector for one.
func (m *metroAnalysis) injectedMembers(c *Checker, d *syntax.ClassDecl) ([]mInjected, bool) {
	cls := d.Sym
	var out []mInjected
	for _, md := range d.Members {
		var own []syntax.Annotation
		switch md := md.(type) {
		case *syntax.PropDecl:
			own = md.Annotations
		case *syntax.FunDecl:
			own = md.Annotations
		default:
			continue
		}
		own = slices.DeleteFunc(slices.Clone(own), func(a syntax.Annotation) bool { return a.Accessor })
		as := c.fromSource(own, cls)
		if m.findRole(as, rInject) == nil {
			continue
		}
		switch md := md.(type) {
		case *syntax.PropDecl:
			if md.Sym == nil {
				return nil, false
			}
			p, ok := m.factoryParam(md.Name, md.Sym.Type, as)
			if !ok {
				return nil, false
			}
			name := md.Name
			out = append(out, mInjected{fn: "inject" + capitalize(name), params: []mParam{p}, set: func(x string, args []string) string {
				return x + "." + backtick(name) + " = " + args[0]
			}})
		case *syntax.FunDecl:
			if md.Sym == nil || len(md.TypeParams) > 0 {
				return nil, false
			}
			var ps []mParam
			for i, v := range md.Sym.Params {
				p, ok := m.factoryParam(v.Name, v.Type, c.fromSource(md.Params[i].Annotations, cls))
				if !ok {
					return nil, false
				}
				ps = append(ps, p)
			}
			name := md.Name
			out = append(out, mInjected{fn: "inject" + capitalize(name), params: ps, set: func(x string, args []string) string {
				return x + "." + backtick(name) + "(" + strings.Join(args, ", ") + ")"
			}})
		}
	}
	return out, true
}

// writeMembersInjector writes the MetroMembersInjector of a class whose
// injected members are out, and returns them.
func (m *metroAnalysis) writeMembersInjector(cls *types.ClassSym, out []mInjected) []mInjected {
	tdecl, targs, ok := classTypeParams(cls)
	if !ok {
		return nil
	}
	self := metroClassName(cls) + targs
	var all []mParam
	for _, in := range out {
		all = append(all, in.params...)
	}
	uniqueNames(all)
	k := 0
	for i := range out {
		for j := range out[i].params {
			out[i].params[j].name = all[k].name
			k++
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "class %s%s private constructor(%s) : %s<%s> {\n", mInjectorName, tdecl,
		params(all, func(p mParam) string { return "private val " + backtick(p.name) + ": " + p.field }), mMembersInjSrc, self)
	b.WriteString("final override fun injectMembers(instance: " + self + ") {\n")
	for _, in := range out {
		args := []string{"instance"}
		for _, p := range in.params {
			args = append(args, p.value)
		}
		fmt.Fprintf(&b, "Companion.%s(%s)\n", in.fn, strings.Join(args, ", "))
	}
	b.WriteString("}\ncompanion object {\n")
	fmt.Fprintf(&b, "@kotlin.jvm.JvmStatic fun %s create(%s): %s<%s> = %s%s(%s)\n", tdecl,
		params(all, func(p mParam) string { return p.anns + backtick(p.name) + ": " + p.field }), mMembersInjSrc, self, mInjectorName, targs,
		params(all, func(p mParam) string { return backtick(p.name) }))
	var fns []string
	for _, in := range out {
		var args []string
		for _, p := range in.params {
			args = append(args, backtick(p.name))
		}
		fmt.Fprintf(&b, "@kotlin.jvm.JvmStatic fun %s %s(instance: %s, %s) { %s }\n", tdecl, in.fn, self,
			params(in.params, func(p mParam) string { return p.anns + backtick(p.name) + ": " + p.typ }), in.set("instance", args))
		fns = append(fns, in.fn)
	}
	b.WriteString("}\n}")
	m.plan.members[cls.Name] = append(m.plan.members[cls.Name], b.String())
	cm := m.facts.of(cls.Name)
	cm.injector = true
	slices.Sort(fns)
	cm.injectFns = fns
	return out
}

// hasInjectedMembers reports whether a class declares injected members.
func (m *metroAnalysis) hasInjectedMembers(s *types.ClassSym) bool {
	if !isSource(s) {
		cf := m.classfile(s.Name)
		if cf == nil {
			return false
		}
		for _, f := range cf.Fields {
			if m.findRole(convertAll(f.Annots), rInject) != nil {
				return true
			}
		}
		for _, mt := range cf.Methods {
			if m.findRole(convertAll(mt.Annots), rInject) != nil && mt.Name != "<init>" {
				return true
			}
		}
		return false
	}
	c := m.checkerOf[s]
	for _, md := range s.Decl.(*syntax.ClassDecl).Members {
		var own []syntax.Annotation
		switch md := md.(type) {
		case *syntax.PropDecl:
			own = md.Annotations
		case *syntax.FunDecl:
			own = md.Annotations
		default:
			continue
		}
		if m.findRole(c.fromSource(own, s), rInject) != nil {
			return true
		}
	}
	return false
}

// injectedFactory writes the MetroFactory of an injected class, which
// also injects its members. An assisted-injected class's factory is no
// Factory: its invoke takes the assisted parameters, which its
// @AssistedFactory's Impl passes (see assistedImpls).
func (m *metroAnalysis) injectedFactory(c *Checker, d *syntax.ClassDecl, injected []mInjected) {
	cls := d.Sym
	ctor, pa, _, assistedCtor := m.ctorOf(cls)
	if ctor == nil || cls.Abstract || cls.Interface || cls.Object || m.usesProviderPath(cls) {
		// A class behind contribution providers has none, as Metro's.
		return
	}
	var ps []mParam
	assisted := assistedCtor
	for i, v := range ctor.Params {
		var as []*mAnn
		if i < len(pa) {
			as = pa[i]
		}
		if a := m.findRole(as, rAssisted); a != nil {
			ts, ok := kotlinTypeSrc(v.Type)
			src, err := m.kotlinAnnSrc(a)
			if !ok || err != nil {
				return
			}
			ps = append(ps, mParam{name: v.Name, typ: ts, assisted: src})
			assisted = true
			continue
		}
		p, ok := m.factoryParam(v.Name, v.Type, as)
		if !ok {
			return
		}
		ps = append(ps, p)
	}
	tdecl, targs, ok := classTypeParams(cls)
	if !ok {
		return
	}
	if d.HasPrimary && ctor == cls.Ctor {
		var decls []*syntax.Param
		for _, cp := range d.CtorParams {
			decls = append(decls, &cp.Param)
		}
		m.withDefaults(cls.Name, ps, decls, mDefaultSite{kind: 'p'})
	} else {
		n := 0
		for _, md := range d.Members {
			if sc, ok := md.(*syntax.SecondaryCtor); ok {
				if sc.Sym == ctor {
					m.withDefaults(cls.Name, ps, sc.Params, mDefaultSite{kind: 's', n: n})
				}
				n++
			}
		}
	}
	if assisted && assistedDefaultUses(ps) {
		return
	}
	all := slices.Clone(ps)
	for _, in := range injected {
		all = append(all, in.params...)
	}
	fields, slot := dedupeFields(all)
	var assistedNames []string
	for _, p := range ps {
		if p.assisted != "" {
			assistedNames = append(assistedNames, p.name)
		}
	}
	uniqueNames(fields, assistedNames...)
	val := func(i int) string {
		if slot[i] < 0 {
			return backtick(all[i].name)
		}
		return all[i].valueFrom(fields[slot[i]].name)
	}
	self := metroClassName(cls) + targs
	ft := mFactoryName + targs
	var b strings.Builder
	ctorArgs := params(ps, func(p mParam) string { return backtick(p.name) })
	newInstance := fmt.Sprintf("@kotlin.jvm.JvmStatic fun %s newInstance(%s): %s = %s(%s)\n", tdecl,
		params(ps, func(p mParam) string { return p.anns + backtick(p.name) + ": " + p.typ + p.defaultSrc("") }), self, self, ctorArgs)
	mirror := fmt.Sprintf("fun %s declarationMirror(%s): %s = %s\n", tdecl,
		params(ps, func(p mParam) string {
			return p.assisted + strings.TrimSuffix(" "+p.anns, " ") + " " + backtick(p.name) + ": " + p.typ + p.mirrorDefault()
		}), self, mNeverCalled)
	head, supers := "final override fun invoke(): "+self, " : "+mFactory+"<"+self+">"
	if assisted {
		var aps []mParam
		for _, p := range ps {
			if p.assisted != "" {
				aps = append(aps, p)
			}
		}
		head = "operator fun invoke(" + params(aps, func(p mParam) string { return backtick(p.name) + ": " + p.typ }) + "): " + self
		supers = ""
	}
	var args []string
	for i := range ps {
		args = append(args, val(i))
	}
	invoke := head + " {\nval `$instance` = Companion.newInstance(" + strings.Join(args, ", ") + ")\n"
	if len(all) == 0 {
		invoke = head + " = newInstance()\n"
	} else {
		k := len(ps)
		for _, in := range injected {
			args := []string{"`$instance`"}
			for range in.params {
				args = append(args, val(k))
				k++
			}
			via := mInjectorName
			if in.via != "" {
				via = in.via
			}
			invoke += fmt.Sprintf("%s.Companion.%s(%s)\n", via, in.fn, strings.Join(args, ", "))
		}
		invoke += "return `$instance`\n}\n"
	}
	if assisted {
		b.WriteString("@dev.zacsweers.metro.internal.AssistedMarker\n")
	}
	if len(fields) == 0 && len(cls.TypeParams) == 0 {
		if len(all) > 0 {
			invoke = strings.Replace(invoke, "Companion.newInstance(", "newInstance(", 1)
		}
		fmt.Fprintf(&b, "object %s%s {\n%s@kotlin.jvm.JvmStatic fun create(): %s = this\n%s%s}", mFactoryName, supers, invoke, mFactoryName, newInstance, mirror)
	} else {
		fmt.Fprintf(&b, "class %s%s private constructor(%s)%s {\n%s%scompanion object {\n", mFactoryName, tdecl,
			params(fields, func(p mParam) string { return "private val " + backtick(p.name) + ": " + p.field }), supers, invoke, mirror)
		fmt.Fprintf(&b, "@kotlin.jvm.JvmStatic fun %s create(%s): %s = %s(%s)\n%s}\n}", tdecl,
			factoryCreateParams(fields, ""), ft, ft,
			params(fields, func(p mParam) string { return backtick(p.name) }), newInstance)
	}
	m.plan.members[cls.Name] = append(m.plan.members[cls.Name], b.String())
	m.facts.of(cls.Name).factory = true
	if assisted {
		m.assistedTargets[cls] = true
	}
}

// assistedDefaultUses reports whether the default value of a parameter
// that a factory's create takes, of an assisted-injected class, uses an
// assisted parameter, which create doesn't have: kc writes no factory.
func assistedDefaultUses(ps []mParam) bool {
	names := map[string]bool{}
	for _, p := range ps {
		if p.assisted != "" {
			names[p.name] = true
		}
	}
	found := false
	for _, p := range ps {
		if p.assisted != "" || p.def == nil {
			continue
		}
		syntax.Inspect(p.def, func(n any) bool {
			if id, ok := n.(*syntax.Ident); ok && names[id.Name] {
				found = true
			}
			return !found
		})
	}
	return found
}

// isFactoryContainer reports whether Metro reads the @Provides of a
// class from its metadata: a binding container's, or those of an
// interface that contributes to graphs.
func (m *metroAnalysis) isFactoryContainer(cls *types.ClassSym) bool {
	as := m.annsOf(cls)
	return m.isContainer(cls) || find(as, mContributesTo) != nil
}

// providerFactories writes the factories of the @Provides of a class,
// with the metadata that names them. A binding container, or its
// companion object, always gets the metadata; as Metro's
// BindingContainerTransformer, any other class that is not a graph gets
// it when it has providers, private ones included, so that graphs in
// other modules can call them.
func (m *metroAnalysis) providerFactories(d *syntax.ClassDecl) {
	cls := d.Sym
	owner := cls
	container := true
	if cls.CompanionOf != nil && m.isFactoryContainer(cls.CompanionOf) {
		owner = cls.CompanionOf
	} else if !m.isFactoryContainer(cls) {
		as := m.annsOf(cls)
		if m.findRole(as, rGraph) != nil || m.findRole(as, rGraphExtension) != nil {
			return
		}
		container = false
	}
	if len(owner.TypeParams) > 0 {
		return
	}
	mark := func() {
		m.facts.of(owner.Name)
		m.facts.container[owner.Name] = true
		if owner != cls {
			m.facts.of(cls.Name)
			m.facts.container[cls.Name] = true
		}
	}
	if container {
		mark()
	}
	for _, mm := range m.declared(cls) {
		if m.findRole(mm.anns, rProvides) == nil || mm.abstract || mm.recv != nil || len(mm.typeParams) > 0 || mm.suspend ||
			mm.name == "create" || mm.name == "invoke" || mm.name == "declarationMirror" {
			continue
		}
		entry, src, ok := m.providerFactory(cls, mm)
		if !ok {
			continue
		}
		if !container {
			container = true
			mark()
		}
		m.plan.members[cls.Name] = append(m.plan.members[cls.Name], src)
		m.facts.of(cls.Name).providers = append(m.facts.of(cls.Name).providers, entry)
		if owner != cls {
			m.facts.of(owner.Name).providers = append(m.facts.of(owner.Name).providers, entry)
		}
	}
}

// providerFactory writes the factory of @Provides mm of class k, and
// returns it with its ProviderFactoryProto.
func (m *metroAnalysis) providerFactory(k *types.ClassSym, mm *mMember) ([]byte, string, bool) {
	var ps []mParam
	for i, v := range mm.params {
		var as []*mAnn
		if i < len(mm.paramAnns) {
			as = mm.paramAnns[i]
		}
		p, ok := m.factoryParam(v.Name, v.Type, as)
		if !ok {
			return nil, "", false
		}
		ps = append(ps, p)
	}
	ret, ok := kotlinTypeSrc(mm.ret)
	if !ok {
		return nil, "", false
	}
	var anns []string
	for _, a := range mm.anns {
		meta := m.meta(a.cls)
		if !meta.qualifier && !meta.scope && !meta.mapKey && !m.roles[rIntoSet][a.cls] && !m.roles[rIntoMap][a.cls] && !m.roles[rElementsIntoSet][a.cls] {
			continue
		}
		src, err := m.kotlinAnnSrc(a)
		if err != nil {
			return nil, "", false
		}
		anns = append(anns, src)
	}
	static := k.Object || mm.static
	instance := !static
	name := capitalize(mm.name) + mFactoryName
	recv := metroClassName(k)
	if mm.static && k.CompanionOf != nil {
		recv = metroClassName(k.CompanionOf)
	}
	var taken []string
	if instance {
		taken = append(taken, "instance")
	}
	uniqueNames(ps, taken...)
	defRecv := ""
	switch {
	case instance:
		defRecv = "instance"
	case k.Object:
		defRecv = metroClassName(k)
	}
	if d, ok := k.Decl.(*syntax.ClassDecl); ok && len(mm.params) > 0 && !mm.prop {
		var found *syntax.FunDecl
		look := func(md syntax.Decl) {
			if f, ok := md.(*syntax.FunDecl); ok && f.Name == mm.name && len(f.Params) == len(mm.params) {
				if f.Sym != nil && len(f.Sym.Params) > 0 && f.Sym.Params[0] == mm.params[0] {
					found = f
				}
			}
		}
		for _, md := range d.Members {
			look(md)
		}
		for _, b := range companionBlocks(d) {
			blockMembers(b, look)
		}
		if found != nil {
			m.withDefaults(k.Name, ps, found.Params, mDefaultSite{kind: 'f', name: mm.name, n: len(mm.params)})
		}
	}
	all := ps
	if instance {
		all = append([]mParam{{name: "instance", typ: metroClassName(k), field: metroClassName(k), value: "instance"}}, ps...)
	}
	call := recv + "." + backtick(mm.name)
	if instance {
		call = "instance." + backtick(mm.name)
	}
	if !mm.prop {
		call += "(" + params(ps, func(p mParam) string { return backtick(p.name) }) + ")"
	}
	prop := ""
	if mm.prop {
		prop = mm.name
	}
	var b strings.Builder
	fmt.Fprintf(&b, "@%s(callableName = %q, propertyName = %q, startOffset = 0, endOffset = 0, newInstanceName = %q", mCallableMeta, mm.name, prop, mm.name)
	if mm.static {
		b.WriteString(", isCompanionBlockMember = true")
	}
	b.WriteString(")\n")
	helper := fmt.Sprintf("@kotlin.jvm.JvmStatic fun %s(%s): %s = %s\n", backtick(mm.name),
		params(all, func(p mParam) string { return p.anns + backtick(p.name) + ": " + p.typ + p.defaultSrc(defRecv) }), ret, call)
	mirror := fmt.Sprintf("%s fun declarationMirror(%s): %s = %s\n", strings.Join(anns, " "),
		params(ps, func(p mParam) string { return p.anns + backtick(p.name) + ": " + p.typ + p.mirrorDefault() }), ret, mNeverCalled)
	if pd, ok := mm.decl.(*syntax.PropDecl); ok && pd.Visibility == syntax.Private && m.privateProviderProps && len(ps) == 0 {
		// As Metro with enable-private-provider-properties: the mirror
		// of a private property is a property, whose getter carries the
		// qualifier.
		var get []string
		for _, a := range anns {
			get = append(get, strings.Replace(a, "@", "@get:", 1))
		}
		mirror = fmt.Sprintf("%s val declarationMirror: %s get() = %s\n", strings.Join(get, " "), ret, mNeverCalled)
	}
	invoke := fmt.Sprintf("final override fun invoke(): %s = %s(%s)\n", ret, backtick(mm.name), params(all, func(p mParam) string { return p.value }))
	object := len(all) == 0
	if object {
		fmt.Fprintf(&b, "object %s : %s<%s> {\n%s@kotlin.jvm.JvmStatic fun create(): %s = this\n%s%s}", name, mFactory, ret, invoke, name, helper, mirror)
	} else {
		fmt.Fprintf(&b, "class %s private constructor(%s) : %s<%s> {\n%s%scompanion object {\n", name,
			params(all, func(p mParam) string { return "private val " + backtick(p.name) + ": " + p.field }), mFactory, ret,
			strings.Replace(invoke, "= "+backtick(mm.name)+"(", "= Companion."+backtick(mm.name)+"(", 1), mirror)
		fmt.Fprintf(&b, "@kotlin.jvm.JvmStatic fun create(%s): %s = %s(%s)\n%s}\n}",
			factoryCreateParams(all, defRecv), name, name,
			params(all, func(p mParam) string { return backtick(p.name) }), helper)
	}
	var e pbuf
	e.str(1, metroClassID(k)+"."+name)
	e.bool(3, object)
	e.str(4, mm.name)
	if prop != "" {
		e.str(5, prop)
	}
	e.str(6, mm.name)
	e.bool(9, mm.static)
	return e, b.String(), true
}

// metroClassID writes a class's id as Metro's metadata does, as
// lib/Outer.Nested.
func metroClassID(cls *types.ClassSym) string {
	return strings.ReplaceAll(cls.Name, "$", ".")
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// withDefaults sets the default values of parameters ps, declared at
// sites, the parameters of a function or constructor that decls
// declare, and gives them placeholders for the class named owner.
func (m *metroAnalysis) withDefaults(owner string, ps []mParam, decls []*syntax.Param, site mDefaultSite) {
	for i := range ps {
		if i >= len(decls) || decls[i].Default == nil {
			continue
		}
		if m.optionalBehavior == "DISABLED" && ps[i].assisted == "" {
			// As Metro's factories, which then copy only assisted
			// parameters' default values.
			continue
		}
		ps[i].def = decls[i].Default
		ps[i].site = site
		ps[i].site.idx = i
		m.nDefaults++
		ps[i].site.ph = fmt.Sprintf("`$metroDefault%d$`", m.nDefaults)
		if m.plan.factoryDefaults == nil {
			m.plan.factoryDefaults = map[string][]mDefaultSite{}
		}
		m.plan.factoryDefaults[owner] = append(m.plan.factoryDefaults[owner], ps[i].site)
	}
}

// defaultSrc writes a parameter's default value, as the parameter of a
// function of a factory that takes values as declared: in scope recv,
// the instance or object whose member function declares it, if not "".
func (p mParam) defaultSrc(recv string) string {
	if p.def == nil {
		return ""
	}
	if recv != "" {
		return " = kotlin.with(" + recv + ") { " + p.site.ph + " }"
	}
	return " = kotlin.run { " + p.site.ph + " }"
}

// providerDefaultSrc writes a parameter's default value as the
// parameter of a factory's create function, a Provider, which gets the
// values of the parameters before it that the value uses from theirs.
func (p mParam) providerDefaultSrc(recv string, before []mParam) string {
	if p.def == nil {
		return ""
	}
	used := map[string]bool{}
	syntax.Inspect(p.def, func(n any) bool {
		if id, ok := n.(*syntax.Ident); ok {
			used[id.Name] = true
		}
		return true
	})
	var b strings.Builder
	inner := p.field[len(mProviderSrc)+1 : len(p.field)-1]
	fmt.Fprintf(&b, " = dev.zacsweers.metro.provider<%s> { ", inner)
	for _, q := range before {
		if used[q.name] {
			fmt.Fprintf(&b, "val %s = %s; ", backtick(q.name), q.value)
		}
	}
	x := strings.TrimPrefix(p.defaultSrc(recv), " = ")
	switch p.wrap {
	case 'p':
		x = "(" + x + ")()"
	case 'l':
		x = "(" + x + ").value"
	case 'q':
		x = "(" + x + ")().value"
	}
	b.WriteString(x + " }")
	return b.String()
}

// metroFactoryDefaults puts in the place of the placeholders of default
// values in a class's members, which its factories are, the default
// values that the class, cd, declares at sites.
func metroFactoryDefaults(cd *syntax.ClassDecl, members []syntax.Decl, sites []mDefaultSite, classes map[string]*syntax.ClassDecl) {
	var funs []*syntax.FunDecl
	collect := func(md syntax.Decl) {
		if md, ok := md.(*syntax.FunDecl); ok {
			funs = append(funs, md)
		}
	}
	if cd != nil {
		for _, md := range cd.Members {
			collect(md)
		}
		for _, b := range companionBlocks(cd) {
			blockMembers(b, collect)
		}
	}
	byPH := map[string]syntax.Expr{}
	for _, st := range sites {
		cd := cd
		if st.of != "" {
			cd = classes[st.of]
		}
		if cd == nil {
			continue
		}
		var ctors []*syntax.SecondaryCtor
		for _, md := range cd.Members {
			if sc, ok := md.(*syntax.SecondaryCtor); ok {
				ctors = append(ctors, sc)
			}
		}
		var ps []*syntax.Param
		switch st.kind {
		case 'p':
			if st.idx < len(cd.CtorParams) && cd.CtorParams[st.idx].Default != nil {
				byPH[st.ph] = cd.CtorParams[st.idx].Default
			}
			continue
		case 's':
			if st.n < len(ctors) {
				ps = ctors[st.n].Params
			}
		case 'f':
			for _, f := range funs {
				if f.Name == st.name && len(f.Params) == st.n {
					ps = f.Params
					break
				}
			}
		}
		if st.idx < len(ps) && ps[st.idx].Default != nil {
			byPH[st.ph] = ps[st.idx].Default
		}
	}
	fill := func(x syntax.Expr) {
		syntax.Inspect(x, func(n any) bool {
			if s, ok := n.(*syntax.ExprStmt); ok {
				if id, ok := s.X.(*syntax.Ident); ok {
					if d := byPH["`"+id.Name+"`"]; d != nil {
						s.X = cloneTree(d)
					}
				}
			}
			return true
		})
	}
	var visit func(ds []syntax.Decl)
	visit = func(ds []syntax.Decl) {
		for _, d := range ds {
			switch d := d.(type) {
			case *syntax.ClassDecl:
				for _, p := range d.CtorParams {
					fill(p.Default)
				}
				visit(d.Members)
			case *syntax.FunDecl:
				for _, p := range d.Params {
					fill(p.Default)
				}
			}
		}
	}
	visit(members)
}

// mirrorDefault writes a parameter's default value as a declaration
// mirror's, which Metro reads only the presence of.
func (p mParam) mirrorDefault() string {
	if p.def == nil {
		return ""
	}
	return " = " + mNeverCalled
}

// factoryCreateParams writes the parameters of a factory's create function,
// Providers, with default values; recv is as defaultSrc's.
func factoryCreateParams(ps []mParam, recv string) string {
	var out []string
	for i, p := range ps {
		out = append(out, p.anns+backtick(p.name)+": "+p.field+p.providerDefaultSrc(recv, ps[:i]))
	}
	return strings.Join(out, ", ")
}

// superInjections returns the members that the superclasses of a class
// without injected members of its own inject, which its factory injects
// with their members injectors, or false if kc can't: only one
// superclass, of the program, whose own superclasses inject none.
func (m *metroAnalysis) superInjections(c *Checker, d *syntax.ClassDecl) ([]mInjected, bool) {
	cls := d.Sym
	if own, ok := m.injectedMembers(c, d); !ok || len(own) > 0 {
		return nil, !ok
	}
	var with []*types.ClassSym
	for s := cls.Super; s != nil && s.Name != "java/lang/Object"; s = s.Super {
		if m.hasInjectedMembers(s) {
			with = append(with, s)
		}
	}
	if len(with) == 0 {
		return nil, true
	}
	s := with[0]
	sd, ok := s.Decl.(*syntax.ClassDecl)
	if len(with) > 1 || !isSource(s) || !ok || len(s.TypeParams) > 0 || m.checkerOf[s] == nil {
		return nil, false
	}
	out, ok := m.injectedMembers(m.checkerOf[s], sd)
	if !ok {
		return nil, false
	}
	for i := range out {
		out[i].via = metroClassName(s) + "." + mInjectorName
	}
	return out, true
}
