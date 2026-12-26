package check

import (
	"fmt"
	"hash/fnv"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Metro's annotations, by internal name.
const (
	mInject                = "dev/zacsweers/metro/Inject"
	mAssistedInject        = "dev/zacsweers/metro/AssistedInject"
	mAssisted              = "dev/zacsweers/metro/Assisted"
	mAssistedFactory       = "dev/zacsweers/metro/AssistedFactory"
	mProvides              = "dev/zacsweers/metro/Provides"
	mBinds                 = "dev/zacsweers/metro/Binds"
	mIncludes              = "dev/zacsweers/metro/Includes"
	mIntoSet               = "dev/zacsweers/metro/IntoSet"
	mIntoMap               = "dev/zacsweers/metro/IntoMap"
	mElementsIntoSet       = "dev/zacsweers/metro/ElementsIntoSet"
	mMultibinds            = "dev/zacsweers/metro/Multibinds"
	mBindingContainer      = "dev/zacsweers/metro/BindingContainer"
	mDependencyGraph       = "dev/zacsweers/metro/DependencyGraph"
	mGraphFactory          = "dev/zacsweers/metro/DependencyGraph$Factory"
	mGraphExtension        = "dev/zacsweers/metro/GraphExtension"
	mGraphExtensionFactory = "dev/zacsweers/metro/GraphExtension$Factory"
	mContributesTo         = "dev/zacsweers/metro/ContributesTo"
	mContributesBinding    = "dev/zacsweers/metro/ContributesBinding"
	mContributesIntoSet    = "dev/zacsweers/metro/ContributesIntoSet"
	mContributesIntoMap    = "dev/zacsweers/metro/ContributesIntoMap"
	mContribution          = "dev/zacsweers/metro/internal/MetroContribution"
	mQualifier             = "dev/zacsweers/metro/Qualifier"
	mScope                 = "dev/zacsweers/metro/Scope"
	mMapKey                = "dev/zacsweers/metro/MapKey"
	mSingleIn              = "dev/zacsweers/metro/SingleIn"
	mCloseableGraph        = "dev/zacsweers/metro/CloseableGraph"
	mSuspendCloseableGraph = "dev/zacsweers/metro/SuspendCloseableGraph"
	mOnGraphInit           = "dev/zacsweers/metro/OnGraphInit"
	mOnGraphClose          = "dev/zacsweers/metro/OnGraphClose"
	mLifecycleState        = "dev.zacsweers.metro.internal.GraphLifecycleState"
	mProvider              = "dev/zacsweers/metro/Provider"
	mMembersInjector       = "dev/zacsweers/metro/MembersInjector"
	mNothing               = "kotlin/Nothing"
)

// mRole is what an annotation, or a type, is to Metro: Metro's own, or
// another framework's that its interop options or custom-* options give
// the same role.
type mRole int

const (
	rInject mRole = iota
	rAssistedInject
	rAssisted
	rAssistedFactory
	rProvides
	rBinds
	rIntoSet
	rIntoMap
	rElementsIntoSet
	rMultibinds
	rBindingContainer
	rGraph
	rGraphFactory
	rGraphExtension
	rGraphExtensionFactory
	rQualifier
	rScope
	rMapKey
	// rOptionalBinding is Metro's @OptionalBinding: an accessor with a
	// default body, which applies if the graph has no binding.
	rOptionalBinding
	// rBindsOptionalOf is Dagger's @BindsOptionalOf, which Metro has no
	// annotation of its own for.
	rBindsOptionalOf
	// The contribution annotations, whose others annsOf reads as Metro's.
	rContributesTo
	rContributesBinding
	rContributesIntoSet
	// rOrigin is Metro's @Origin: a class that another generated, which
	// is replaced or excluded with it.
	rOrigin
	rProvider // a type
	rLazy     // a type
	nRoles
)

// metroRoleClass is Metro's own class of each role.
var metroRoleClass = [nRoles]string{
	rInject: mInject, rAssistedInject: mAssistedInject, rAssisted: mAssisted, rAssistedFactory: mAssistedFactory,
	rProvides: mProvides, rBinds: mBinds, rIntoSet: mIntoSet, rIntoMap: mIntoMap, rElementsIntoSet: mElementsIntoSet,
	rMultibinds: mMultibinds, rBindingContainer: mBindingContainer, rGraph: mDependencyGraph, rGraphFactory: mGraphFactory,
	rGraphExtension: mGraphExtension, rGraphExtensionFactory: mGraphExtensionFactory, rQualifier: mQualifier,
	rScope: mScope, rMapKey: mMapKey, rOptionalBinding: "dev/zacsweers/metro/OptionalBinding",
	rContributesTo: mContributesTo, rContributesBinding: mContributesBinding, rContributesIntoSet: mContributesIntoSet,
	rOrigin: "dev/zacsweers/metro/Origin", rProvider: mProvider, rLazy: "kotlin/Lazy",
}

// metroCustomOptions are Metro's custom-* options that kc implements,
// each of which adds classes to a role.
var metroCustomOptions = map[string]mRole{
	"custom-inject": rInject, "custom-assisted-inject": rAssistedInject, "custom-assisted": rAssisted,
	"custom-assisted-factory": rAssistedFactory, "custom-provides": rProvides, "custom-binds": rBinds,
	"custom-into-set": rIntoSet, "custom-into-map": rIntoMap, "custom-elements-into-set": rElementsIntoSet,
	"custom-multibinds": rMultibinds, "custom-binding-container": rBindingContainer,
	"custom-dependency-graph": rGraph, "custom-dependency-graph-factory": rGraphFactory,
	"custom-graph-extension": rGraphExtension, "custom-graph-extension-factory": rGraphExtensionFactory,
	"custom-qualifier": rQualifier, "custom-scope": rScope, "custom-map-key": rMapKey,
	"custom-provider": rProvider, "custom-lazy": rLazy, "custom-optional-binding": rOptionalBinding,
	"custom-contributes-to": rContributesTo, "custom-contributes-binding": rContributesBinding,
	"custom-contributes-into-set": rContributesIntoSet, "custom-origin": rOrigin,
}

// mRoles are the classes of each role, by internal name.
type mRoles [nRoles]map[string]bool

func newRoles() *mRoles {
	var rs mRoles
	for r, cls := range metroRoleClass {
		rs[r] = map[string]bool{cls: true}
	}
	return &rs
}

func (rs *mRoles) add(r mRole, classIDs ...string) {
	for _, id := range classIDs {
		rs[r][classIDToInternal(id)] = true
	}
}

// classIDToInternal converts a Kotlin ClassId, as Metro's options spell
// one, pkg/Outer.Inner, to an internal name, pkg/Outer$Inner.
func classIDToInternal(id string) string {
	pkg, rel := "", id
	if i := strings.LastIndexByte(id, '/'); i >= 0 {
		pkg, rel = id[:i+1], id[i+1:]
	}
	return pkg + strings.ReplaceAll(rel, ".", "$")
}

// javax adds javax.inject's or jakarta.inject's annotations and Provider,
// as Metro's includeJavaxAnnotations and includeJakartaAnnotations.
func (rs *mRoles) javax(pkg string) {
	rs.add(rProvider, pkg+"/Provider")
	rs.add(rInject, pkg+"/Inject")
	rs.add(rQualifier, pkg+"/Qualifier")
	rs.add(rScope, pkg+"/Scope")
}

// dagger adds Dagger's annotations and types, and javax.inject's and
// jakarta.inject's, as Metro's includeDaggerAnnotations.
// anvil adds Anvil's annotations, which Metro reads as its own: its
// contributions, @MergeComponent, and @MergeSubcomponent and
// @ContributesSubcomponent, which are graph extensions, with their
// factories; and Dagger's, as Metro's includeAnvilAnnotations. Metro
// reads no parentScope: a @ContributesSubcomponent is a graph extension of
// its scope that a parent graph exposes as any other, through an accessor
// of a contributed interface. Nor does it read Anvil's compat
// @MergeModules and @MergeInterfaces, which so merge nothing.
func (rs *mRoles) anvil() {
	const a = "com/squareup/anvil/annotations/"
	rs.add(rContributesTo, a+"ContributesTo")
	rs.add(rContributesBinding, a+"ContributesBinding")
	rs.add(rContributesIntoSet, a+"ContributesMultibinding")
	rs.add(rGraph, a+"MergeComponent")
	rs.add(rGraphFactory, a+"MergeComponent.Factory")
	rs.add(rGraphExtension, a+"MergeSubcomponent", a+"ContributesSubcomponent")
	rs.add(rGraphExtensionFactory, a+"MergeSubcomponent.Factory", a+"ContributesSubcomponent.Factory")
	rs.dagger()
}

func (rs *mRoles) dagger() {
	rs.add(rAssisted, "dagger/assisted/Assisted")
	rs.add(rAssistedFactory, "dagger/assisted/AssistedFactory")
	rs.add(rAssistedInject, "dagger/assisted/AssistedInject")
	rs.add(rElementsIntoSet, "dagger/multibindings/ElementsIntoSet")
	rs.add(rIntoMap, "dagger/multibindings/IntoMap")
	rs.add(rIntoSet, "dagger/multibindings/IntoSet")
	rs.add(rMultibinds, "dagger/multibindings/Multibinds")
	rs.add(rMapKey, "dagger/MapKey")
	rs.add(rBindsOptionalOf, "dagger/BindsOptionalOf")
	rs.add(rBindingContainer, "dagger/Module")
	rs.add(rBinds, "dagger/Binds")
	rs.add(rGraph, "dagger/Component")
	rs.add(rGraphExtension, "dagger/Subcomponent")
	rs.add(rGraphExtensionFactory, "dagger/Subcomponent.Factory")
	rs.add(rGraphFactory, "dagger/Component.Factory")
	rs.add(rLazy, "dagger/Lazy")
	rs.add(rProvider, "dagger/internal/Provider")
	rs.add(rProvides, "dagger/Provides", "dagger/BindsInstance")
	rs.javax("javax/inject")
	rs.javax("jakarta/inject")
}

// guice adds Guice's annotations and Provider, and jakarta.inject's, as
// Metro's includeGuiceAnnotations. Guice has no assisted factory: its
// assisted-injected classes are created with Metro's @AssistedFactory.
func (rs *mRoles) guice() {
	const g = "com/google/inject/"
	rs.add(rInject, g+"Inject")
	rs.add(rProvides, g+"Provides")
	rs.add(rProvider, g+"Provider")
	rs.add(rAssisted, g+"assistedinject/Assisted")
	rs.add(rAssistedInject, g+"assistedinject/AssistedInject")
	rs.add(rQualifier, g+"BindingAnnotation")
	rs.add(rScope, g+"ScopeAnnotation")
	rs.add(rMapKey, g+"multibindings/MapKey")
	rs.add(rIntoMap, g+"multibindings/ProvidesIntoMap")
	rs.add(rIntoSet, g+"multibindings/ProvidesIntoSet")
	rs.javax("jakarta/inject")
}

// kotlinInject adds kotlin-inject's annotations, as Metro's
// includeKotlinInjectAnnotations: its @Component is a graph.
func (rs *mRoles) kotlinInject() {
	const k = "me/tatarka/inject/annotations/"
	rs.add(rAssisted, k+"Assisted")
	rs.add(rAssistedFactory, k+"AssistedFactory")
	rs.add(rGraph, k+"Component")
	rs.add(rInject, k+"Inject")
	rs.add(rIntoMap, k+"IntoMap")
	rs.add(rIntoSet, k+"IntoSet")
	rs.add(rProvides, k+"Provides")
	rs.add(rQualifier, k+"Qualifier")
	rs.add(rScope, k+"Scope")
}

// kotlinInjectAnvil adds kotlin-inject-anvil's annotations, which Metro
// reads as its own, and kotlin-inject's, as Metro's
// includeKotlinInjectAnvilAnnotations: its contributions, whose
// @ContributesBinding with multibinding = true contributes into a set,
// @MergeComponent, a graph, @ContributesSubcomponent, a graph extension,
// with its factory, and its @Origin. Unlike Anvil's, a contribution's rank
// isn't its priority.
func (rs *mRoles) kotlinInjectAnvil() {
	const a = "software/amazon/lastmile/kotlin/inject/anvil/"
	rs.add(rContributesBinding, a+"ContributesBinding")
	rs.add(rContributesTo, a+"ContributesTo")
	rs.add(rGraph, a+"MergeComponent")
	rs.add(rGraphExtension, a+"ContributesSubcomponent")
	rs.add(rGraphExtensionFactory, a+"ContributesSubcomponent.Factory")
	rs.add(rOrigin, a+"internal/Origin")
	rs.kotlinInject()
}

// packages returns the packages, dotted, of the classes of all roles
// that aren't Metro's.
func (rs *mRoles) packages() []string {
	var out []string
	for r := range rs {
		for cls := range rs[r] {
			if cls == metroRoleClass[r] {
				continue
			}
			pkg := ""
			if i := strings.LastIndexByte(cls, '/'); i >= 0 {
				pkg = strings.ReplaceAll(cls[:i], "/", ".")
			}
			if !slices.Contains(out, pkg) {
				out = append(out, pkg)
			}
		}
	}
	slices.Sort(out)
	return out
}

// is reports whether class cls, by internal name, has role r.
func (m *metroAnalysis) is(cls string, r mRole) bool { return m.roles[r][cls] }

// findRole returns the first annotation among as that has role r, or nil.
func (m *metroAnalysis) findRole(as []*mAnn, r mRole) *mAnn {
	for _, a := range as {
		if m.roles[r][a.cls] {
			return a
		}
	}
	return nil
}

// metroAnalysis computes the plan of PlanMetro.
type metroAnalysis struct {
	u         *Universe
	checkers  []*Checker
	checkerOf map[*types.ClassSym]*Checker
	plan      *MetroPlan
	errs      []*syntax.Error

	// contributesAsInject and functionProviders are Metro's options of
	// those names.
	contributesAsInject, functionProviders bool
	// anvilInterop is Metro's enableDaggerAnvilInterop (see options).
	anvilInterop bool
	// guiceInterop is Metro's enableGuiceRuntimeInterop: Guice's modules
	// are binding containers.
	guiceInterop bool
	// derivedBindings is enable-derived-bindings: @Provides and @Binds
	// functions with type parameters bind the types they return for each
	// of their type arguments.
	derivedBindings bool
	// privateProviderProps is enable-private-provider-properties: @Provides
	// properties may be private.
	privateProviderProps bool
	// optionalBehavior is optional-binding-behavior: "" (DEFAULT),
	// DISABLED or REQUIRE_OPTIONAL_BINDING (see optionalDep).
	optionalBehavior string
	// kclassInterop is enable-kclass-to-class-interop: map multibindings
	// keyed by java.lang.Class are keyed by KClass, and converted where a
	// map keyed by Class is requested.
	kclassInterop bool
	// contributionProviders is generate-contribution-providers: a
	// contributed binding is a @Provides function of an object nested
	// in a class <Impl>Contributions, which constructs the class.
	contributionProviders bool
	// roles are the annotations and types of each role.
	roles *mRoles

	classfiles map[string]*classfile.Annotated
	classAnns  map[*types.ClassSym][]*mAnn
	metas      map[string]mMeta
	// dynamics are the dynamic graphs' classes written, by qualified name.
	dynamics map[string]bool
	// generateFactories is kc's option generate-factories, and facts the
	// metadata of the factories it writes (see metrofactory.go).
	generateFactories bool
	facts             mFactories
	// assistedTargets are the classes whose assisted MetroFactory kc
	// wrote, and assistedFactories the @AssistedFactory interfaces whose
	// Impl it writes for them (see metroassisted.go).
	assistedTargets   map[*types.ClassSym]bool
	assistedFactories []*syntax.ClassDecl
	nDefaults         int // the placeholders of default values written
}

// mMeta is what an annotation class is to Metro.
type mMeta struct {
	qualifier, scope, mapKey bool
	implicitClassKey         bool
}

func newMetroAnalysis(u *Universe, checkers []*Checker) *metroAnalysis {
	m := &metroAnalysis{u: u, checkers: checkers, checkerOf: map[*types.ClassSym]*Checker{},
		plan:                &MetroPlan{members: map[string][]string{}, supers: map[string][]string{}, calls: map[string]map[syntax.Pos]string{}},
		contributesAsInject: true, functionProviders: true, roles: newRoles(),
		classfiles: map[string]*classfile.Annotated{}, classAnns: map[*types.ClassSym][]*mAnn{}, metas: map[string]mMeta{}, dynamics: map[string]bool{},
		assistedTargets: map[*types.ClassSym]bool{}}
	for _, c := range checkers {
		for _, d := range c.classes {
			if d.Sym != nil {
				m.checkerOf[d.Sym] = c
			}
		}
	}
	return m
}

func (m *metroAnalysis) errorf(c *Checker, p syntax.Pos, name, format string, args ...any) {
	m.errs = append(m.errs, &syntax.Error{File: c.file.Path, Pos: p, Msg: fmt.Sprintf(format, args...), Name: name})
}

func (m *metroAnalysis) unsupported(c *Checker, p syntax.Pos, format string, args ...any) {
	m.errs = append(m.errs, &syntax.Error{File: c.file.Path, Pos: p, Msg: fmt.Sprintf(format, args...), Feature: "metro"})
}

func (m *metroAnalysis) run() {
	for _, c := range m.checkers {
		for _, d := range c.classes {
			if d.Sym == nil || d.Sym.Local || d.Sym.Anonymous {
				continue
			}
			m.contributions(c, d)
			m.memberInjectionSite(c, d)
			m.multibindingSite(c, d)
			m.optionalSites(c, d)
			m.derivedSite(c, d)
			if m.generateFactories {
				m.factories(c, d)
			}
		}
	}
	if m.generateFactories {
		m.assistedImpls()
	}
	for _, c := range m.checkers {
		for _, d := range c.classes {
			if d.Sym == nil || d.Sym.Local || d.Sym.Anonymous {
				continue
			}
			if a := m.findRole(m.annsOf(d.Sym), rGraph); a != nil {
				m.graph(c, d, a)
			}
		}
	}
	for _, c := range m.checkers {
		m.graphCalls(c)
	}
}

// class returns the class with an internal name, the program's or the
// class path's, or nil.
// isContainer reports whether class cls is a binding container:
// annotated as one or, with Guice's interop, a com.google.inject.Module,
// as Metro's isBindingContainer.
func (m *metroAnalysis) isContainer(cls *types.ClassSym) bool {
	if m.findRole(m.annsOf(cls), rBindingContainer) != nil {
		return true
	}
	if !m.guiceInterop {
		return false
	}
	seen := map[*types.ClassSym]bool{}
	var walk func(k *types.ClassSym) bool
	walk = func(k *types.ClassSym) bool {
		if k == nil || seen[k] {
			return false
		}
		seen[k] = true
		k = ensured(k) // the class path's, whose supertypes are read lazily
		if k.Name == "com/google/inject/Module" {
			return true
		}
		if walk(k.Super) {
			return true
		}
		return slices.ContainsFunc(k.Interfaces, walk)
	}
	return walk(cls)
}

func (m *metroAnalysis) class(name string) *types.ClassSym {
	if cls := m.u.sourceClass(name); cls != nil {
		return cls
	}
	return m.u.ext.class(name)
}

func isSource(cls *types.ClassSym) bool {
	_, ok := cls.Decl.(*syntax.ClassDecl)
	return ok && !cls.External
}

// usePrivate records that the plan's code uses declaration d of class
// owner, a class of the program, if d is private: bits 1 for a call or
// a read, 2 for a write (see MetroPlan.private). d is a function, a
// property, a secondary constructor, or owner's declaration for its
// primary constructor.
func (m *metroAnalysis) usePrivate(owner *types.ClassSym, d syntax.Decl, bits uint8) {
	var p syntax.Pos
	switch d := d.(type) {
	case *syntax.FunDecl:
		if d.Visibility != syntax.Private {
			return
		}
		p = d.P
	case *syntax.PropDecl:
		if d.Visibility != syntax.Private {
			return
		}
		p = d.P
	case *syntax.SecondaryCtor:
		if d.Visibility != syntax.Private {
			return
		}
		p = d.P
	case *syntax.ClassDecl:
		if d.CtorMods.Visibility != syntax.Private {
			return
		}
		p = d.P
	default:
		return
	}
	c := m.checkerOf[owner]
	if c == nil || c.file == nil {
		return
	}
	if m.plan.private == nil {
		m.plan.private = map[string]map[syntax.Pos]uint8{}
	}
	uses := m.plan.private[c.file.Path]
	if uses == nil {
		uses = map[syntax.Pos]uint8{}
		m.plan.private[c.file.Path] = uses
	}
	uses[p] |= bits
}

// classfile returns the annotations of a class file of the class path.
func (m *metroAnalysis) classfile(name string) *classfile.Annotated {
	if a, ok := m.classfiles[name]; ok {
		return a
	}
	var a *classfile.Annotated
	if cp := m.u.ext.cp; cp != nil && cp.Has(name) {
		if b, err := cp.Bytes(name); err == nil {
			a, _ = classfile.ParseAnnotated(b)
		}
	}
	m.classfiles[name] = a
	return a
}

// annsOf returns a class's annotations.
func (m *metroAnalysis) annsOf(cls *types.ClassSym) []*mAnn {
	if as, ok := m.classAnns[cls]; ok {
		return as
	}
	var as []*mAnn
	if d, ok := cls.Decl.(*syntax.ClassDecl); ok && !cls.External {
		if c := m.checkerOf[cls]; c != nil {
			as = c.fromSource(d.Annotations, cls)
		}
	} else if cf := m.classfile(cls.Name); cf != nil {
		for _, a := range cf.Class {
			as = append(as, fromClassfile(a))
		}
		as = expandContainers(as)
	}
	for i, a := range as {
		for _, r := range []mRole{rContributesTo, rContributesBinding, rContributesIntoSet} {
			if a.cls != metroRoleClass[r] && m.roles[r][a.cls] {
				cp := *a
				cp.cls = metroRoleClass[r]
				if r == rContributesIntoSet && m.mapKeyAnn(as) != nil {
					cp.cls = mContributesIntoMap // as Anvil's @ContributesMultibinding with a map key
				}
				if mb, ok := a.args["multibinding"]; ok && r == rContributesBinding && mb.num != 0 {
					// kotlin-inject-anvil's, into a set, with or
					// without a map key, as Metro's isKiaIntoMultibinding.
					cp.cls = mContributesIntoSet
				}
				as[i] = &cp
			}
		}
	}
	m.classAnns[cls] = as
	return as
}

func find(as []*mAnn, name string) *mAnn {
	for _, a := range as {
		if a.cls == name {
			return a
		}
	}
	return nil
}

// meta returns what an annotation class is to Metro.
func (m *metroAnalysis) meta(name string) mMeta {
	if v, ok := m.metas[name]; ok {
		return v
	}
	var v mMeta
	m.metas[name] = v
	if cls := m.class(name); cls != nil {
		for _, a := range m.annsOf(cls) {
			switch {
			case m.is(a.cls, rQualifier):
				v.qualifier = true
			case m.is(a.cls, rScope):
				v.scope = true
			case m.is(a.cls, rMapKey):
				v.mapKey = true
				if ik, ok := a.args["implicitClassKey"]; ok && ik.num != 0 {
					v.implicitClassKey = true
				}
				if uw, ok := a.args["unwrapValue"]; ok && uw.num == 0 {
					v.mapKey = false // a key that is the annotation itself
				}
			}
		}
	}
	m.metas[name] = v
	return v
}

// qualifier returns the key of the qualifier among annotations, or "".
func (m *metroAnalysis) qualifier(as []*mAnn) string {
	for _, a := range as {
		if m.meta(a.cls).qualifier {
			return a.key()
		}
	}
	return ""
}

func (m *metroAnalysis) qualifierAnn(as []*mAnn) *mAnn {
	for _, a := range as {
		if m.meta(a.cls).qualifier {
			return a
		}
	}
	return nil
}

// scopesOf returns the keys of the scope annotations among annotations.
func (m *metroAnalysis) scopesOf(as []*mAnn) []string {
	var out []string
	for _, a := range as {
		if m.meta(a.cls).scope {
			out = append(out, a.key())
		}
	}
	return out
}

func (m *metroAnalysis) mapKeyAnn(as []*mAnn) *mAnn {
	for _, a := range as {
		if m.meta(a.cls).mapKey {
			return a
		}
	}
	return nil
}

// singleIn returns the key of @SingleIn(scope::class).
func singleIn(scope string) string {
	return (&mAnn{cls: mSingleIn, args: map[string]mVal{"scope": {tag: 'c', class: scope}}}).key()
}

// mMember is a function or a property of a class, as Metro sees it.
type mMember struct {
	name      string
	owner     *types.ClassSym
	prop      bool
	mutable   bool
	ret       types.Type
	params    []*types.VarSym
	recv      *types.Type // an extension's receiver
	abstract  bool
	suspend   bool
	anns      []*mAnn
	paramAnns [][]*mAnn // the parameters' annotations
	recvAnns  []*mAnn
	defaults  []bool // which parameters declare default values
	// generic is set on a member of a generic supertype whose types
	// mention its type parameters, which are substituted.
	generic bool
	// static is set on a Java class's static method, which only a
	// binding container's @Provides is.
	static bool
	// typeParams are a function's own, which a derived binding's
	// typeArgs, Kotlin, give in its calls.
	typeParams []*types.TypeParamSym
	typeArgs   string
	// decl is the program's declaration of the member, if it is one.
	decl syntax.Decl
	// via is, for a private member of the class path, the static
	// function of its Metro factory that the graph calls instead, which
	// takes the member's owner first if viaInstance is set.
	via         string
	viaInstance bool
}

// subst returns mm with its types substituted by s.
func (mm *mMember) subst(s types.Subst) *mMember {
	if len(s) == 0 {
		return mm
	}
	cp := *mm
	cp.ret = s.ApplyExact(mm.ret)
	cp.params = make([]*types.VarSym, len(mm.params))
	for i, p := range mm.params {
		q := *p
		q.Type = s.ApplyExact(p.Type)
		cp.params[i] = &q
	}
	if mm.recv != nil {
		t := s.ApplyExact(*mm.recv)
		cp.recv = &t
	}
	cp.generic = mm.ret.HasParams() || mm.recv != nil && mm.recv.HasParams() ||
		slices.ContainsFunc(mm.params, func(p *types.VarSym) bool { return p.Type.HasParams() })
	return &cp
}

// memberSubst returns the substitution for the members of class owner
// seen through type view, a subtype of it.
func (m *metroAnalysis) memberSubst(view types.Type, owner *types.ClassSym) types.Subst {
	if len(owner.TypeParams) == 0 || len(m.checkers) == 0 || view.K != types.Class {
		return nil
	}
	c := m.checkers[0]
	if vc := m.checkerOf[view.C]; vc != nil {
		c = vc
	}
	return c.memberSubst(view, owner)
}

// same reports whether o declares the same member as mm, which it
// overrides or which overrides it. A parameter whose type is a type
// parameter matches any type.
func (mm *mMember) same(o *mMember) bool {
	if mm.name != o.name || mm.prop != o.prop || len(mm.params) != len(o.params) || (mm.recv == nil) != (o.recv == nil) {
		return false
	}
	for i, p := range mm.params {
		s, t := p.Type, o.params[i].Type
		if s.K == types.TypeParam || t.K == types.TypeParam {
			continue
		}
		if s.K != t.K || s.K == types.Class && s.C.Name != t.C.Name {
			return false
		}
	}
	return true
}

// declared returns the members a class declares.
func (m *metroAnalysis) declared(cls *types.ClassSym) []*mMember {
	if cls == nil {
		return nil
	}
	cls.Ensure()
	var out []*mMember
	if d, ok := cls.Decl.(*syntax.ClassDecl); ok && !cls.External {
		c := m.checkerOf[cls]
		if c == nil {
			return nil
		}
		// The members of companion blocks are static ones.
		members := slices.Clone(d.Members)
		for _, b := range companionBlocks(d) {
			blockMembers(b, func(md syntax.Decl) { members = append(members, md) })
		}
		for _, md := range members {
			switch md := md.(type) {
			case *syntax.FunDecl:
				f := md.Sym
				if f == nil || f.Static && !f.CompanionBlock {
					continue
				}
				mm := &mMember{name: f.Name, owner: cls, ret: f.Ret, params: f.Params, abstract: f.Abstract, suspend: f.Suspend, anns: c.fromSource(md.Annotations, cls), typeParams: f.TypeParams, static: f.CompanionBlock, decl: md}
				if md.Recv != nil && md.RecvSym != nil {
					t := md.RecvSym.Type
					mm.recv = &t
					mm.recvAnns = c.fromSource(md.RecvAnnotations, cls)
				}
				for _, p := range md.Params {
					mm.paramAnns = append(mm.paramAnns, c.fromSource(p.Annotations, cls))
					mm.defaults = append(mm.defaults, p.Default != nil)
				}
				out = append(out, mm)
			case *syntax.PropDecl:
				v := md.Sym
				if v == nil {
					continue
				}
				mm := &mMember{name: v.Name, owner: cls, prop: true, mutable: v.Mutable, ret: v.Type, abstract: v.Abstract, anns: c.fromSource(md.Annotations, cls), static: v.CompanionBlock, decl: md}
				if md.Getter != nil {
					mm.anns = append(mm.anns, c.fromSource(md.Getter.Annotations, cls)...)
				}
				if md.Recv != nil {
					t := c.metroResolve(md.Recv, cls)
					mm.recv = &t
					mm.recvAnns = c.fromSource(md.RecvAnnotations, cls)
				}
				out = append(out, mm)
			}
		}
		return out
	}
	cf := m.classfile(cls.Name)
	methodAnns := func(names ...string) (*classfile.AnnotatedMethod, []*mAnn) {
		var first *classfile.AnnotatedMethod
		var as []*mAnn
		for _, owner := range []*classfile.Annotated{cf, m.classfile(cls.Name + "$DefaultImpls")} {
			if owner == nil {
				continue
			}
			for i := range owner.Methods {
				am := &owner.Methods[i]
				for _, n := range names {
					if am.Name+am.Desc == n || strings.HasSuffix(n, "$annotations") && am.Name == n {
						if first == nil && !strings.HasSuffix(n, "$annotations") {
							first = am
						}
						for _, a := range am.Annots {
							as = append(as, fromClassfile(a))
						}
					}
				}
			}
		}
		return first, expandContainers(as)
	}
	methods := cls.Methods
	if cls.KotlinName == "" && len(cls.Statics) > 0 {
		// A Java class's static methods too, which a Dagger module's
		// @Provides may be.
		methods = maps.Clone(cls.Methods)
		for name, fs := range cls.Statics {
			methods[name] = append(slices.Clone(methods[name]), fs...)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(methods)) {
		for _, f := range methods[name] {
			if f.Static && cls.KotlinName != "" || f.Owner != cls {
				continue
			}
			am, as := methodAnns(f.JVM() + types.FunDesc(f))
			mm := &mMember{name: f.Name, owner: cls, ret: f.Ret, params: f.Params, abstract: f.Abstract, suspend: f.Suspend, anns: as, static: f.Static, typeParams: f.TypeParams}
			off := 0
			if f.Ext {
				t := f.Recv
				mm.recv = &t
				off = 1
				if am != nil && len(am.Params) > 0 {
					mm.recvAnns = convertAll(am.Params[0])
				}
			}
			for i, p := range f.Params {
				var pa []*mAnn
				if am != nil && i+off < len(am.Params) {
					pa = convertAll(am.Params[i+off])
				}
				mm.paramAnns = append(mm.paramAnns, pa)
				mm.defaults = append(mm.defaults, p.Default)
			}
			out = append(out, mm)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cls.KProps)) {
		kp := cls.KProps[name]
		g := kp.Getter
		if g == nil || g.Owner != cls {
			continue
		}
		_, as := methodAnns(g.JVM()+types.FunDesc(g), g.JVM()+"$annotations")
		mm := &mMember{name: name, owner: cls, prop: true, mutable: kp.Setter != nil, ret: g.Ret, abstract: g.Abstract, anns: as}
		if g.Ext {
			t := g.Recv
			mm.recv = &t
		}
		out = append(out, mm)
	}
	if cf != nil {
		out = append(out, m.privateProviders(cls, cf)...)
	}
	return out
}

// privateProviders returns the private @Provides functions of class cls
// of the class path, which kc doesn't read from its metadata, as the
// graph calls them: through the static function of the factory that
// Metro wrote for each, which declares the function's types, and takes
// the container first. A function without one, of a module that Metro
// didn't compile, is left out.
func (m *metroAnalysis) privateProviders(cls *types.ClassSym, cf *classfile.Annotated) []*mMember {
	var out []*mMember
	for i := range cf.Methods {
		am := &cf.Methods[i]
		if am.Access&classfile.AccPrivate == 0 || am.Access&(classfile.AccSynthetic|classfile.AccStatic) != 0 || am.Name == "<init>" {
			continue
		}
		as := convertAll(am.Annots)
		if m.findRole(as, rProvides) == nil {
			continue
		}
		fcls := m.class(cls.Name + "$" + capitalize(am.Name) + "MetroFactory")
		if fcls == nil {
			continue
		}
		via, f := m.factoryStatic(fcls, am.Name)
		// It takes the container first, but for an object's.
		instance := !cls.Object
		if f == nil || len(f.TypeParams) > 0 || instance && (len(f.Params) == 0 || f.Params[0].Type.C != cls) {
			continue
		}
		mm := &mMember{name: am.Name, owner: cls, ret: f.Ret, anns: as, via: via, viaInstance: instance}
		ps := f.Params
		if instance {
			ps = ps[1:]
		}
		for j, p := range ps {
			var pa []*mAnn
			if j < len(am.Params) {
				pa = convertAll(am.Params[j])
			}
			if j == 0 && p.Name == "<this>" {
				t := p.Type
				mm.recv, mm.recvAnns = &t, pa
				continue
			}
			mm.params = append(mm.params, p)
			mm.paramAnns = append(mm.paramAnns, pa)
			mm.defaults = append(mm.defaults, p.Default)
		}
		out = append(out, mm)
	}
	return append(out, m.privateProvidesProps(cls, cf)...)
}

// privateProvidesProps returns the private @Provides properties of class
// cls of the class path (enable-private-provider-properties), as
// privateProviders its functions: through the static function, named
// after the property, of the factory that Metro wrote for each. A private
// property's annotations are on its getter (@get:Provides) or on its
// synthetic get...$annotations method, in DefaultImpls for an interface's;
// a property with a default getter and a backing field has no getter.
func (m *metroAnalysis) privateProvidesProps(cls *types.ClassSym, cf *classfile.Annotated) []*mMember {
	anns := map[string][]*mAnn{}     // by getter name
	recvAnns := map[string][]*mAnn{} // an extension's receiver's, by getter name
	var order []string
	for _, owner := range []*classfile.Annotated{cf, m.classfile(cls.Name + "$DefaultImpls")} {
		if owner == nil {
			continue
		}
		for i := range owner.Methods {
			am := &owner.Methods[i]
			getter, ok := strings.CutSuffix(am.Name, "$annotations")
			if !ok {
				if am.Access&classfile.AccPrivate == 0 || am.Access&(classfile.AccSynthetic|classfile.AccStatic) != 0 || !strings.HasPrefix(am.Name, "get") && !strings.HasPrefix(am.Name, "is") {
					continue
				}
				getter = am.Name
				if len(am.Params) > 0 {
					recvAnns[getter] = convertAll(am.Params[0])
				}
			}
			as := convertAll(am.Annots)
			if len(as) == 0 {
				continue
			}
			if _, seen := anns[getter]; !seen {
				order = append(order, getter)
			}
			anns[getter] = append(anns[getter], as...)
		}
	}
	var out []*mMember
	for _, getter := range order {
		as := expandContainers(anns[getter])
		if m.findRole(as, rProvides) == nil {
			continue
		}
		base := getter
		if b, ok := strings.CutPrefix(getter, "get"); ok {
			base = b
		}
		fname := cls.Name + "$" + capitalize(base) + "MetroFactory"
		fcls := m.class(fname)
		if fcls == nil {
			continue
		}
		name := ""
		if fa := m.classfile(fname); fa != nil {
			for _, a := range convertAll(fa.Class) {
				if a.cls == "dev/zacsweers/metro/internal/CallableMetadata" {
					name = a.args["callableName"].str
				}
			}
		}
		if name == "" {
			continue
		}
		if _, public := cls.KProps[name]; public {
			continue // not private: declared reads it
		}
		via, f := m.factoryStatic(fcls, name)
		instance := !cls.Object
		if f == nil || len(f.TypeParams) > 0 || instance && (len(f.Params) == 0 || f.Params[0].Type.C != cls) {
			continue
		}
		mm := &mMember{name: name, owner: cls, prop: true, ret: f.Ret, anns: as, via: via, viaInstance: instance}
		ps := f.Params
		if instance {
			ps = ps[1:]
		}
		if len(ps) > 0 && ps[0].Name == "<this>" {
			t := ps[0].Type
			mm.recv, mm.recvAnns = &t, recvAnns[getter]
			ps = ps[1:]
		}
		if len(ps) > 0 {
			continue // a property takes nothing else
		}
		out = append(out, mm)
	}
	return out
}

// factoryStatic returns the function name of a Metro factory, or of
// injector, of the class path, as the graph's code calls it, and the
// function: a member of the class if it is an object, or of its
// companion object, which Metro's metadata doesn't name.
func (m *metroAnalysis) factoryStatic(fcls *types.ClassSym, name string) (string, *types.FunSym) {
	fcls.Ensure()
	target := metroClassName(fcls)
	if !fcls.Object {
		fcls = m.class(fcls.Name + "$Companion")
		if fcls == nil {
			return "", nil
		}
		fcls.Ensure()
		target += ".Companion"
	}
	fs := fcls.Methods[name]
	if len(fs) != 1 {
		return "", nil
	}
	return target + "." + backtick(name), fs[0]
}

// hiddenCall returns call x of a Metro factory, which Metro hides from
// Kotlin code, deprecated with level HIDDEN.
func hiddenCall(x string) string {
	return "kotlin.run { @Suppress(\"DEPRECATION_ERROR\") " + x + " }"
}

func convertAll(as []classfile.Annotation) []*mAnn {
	var out []*mAnn
	for _, a := range as {
		out = append(out, fromClassfile(a))
	}
	return expandContainers(out)
}

// metroResolve resolves a type in the scope of class cls.
func (c *Checker) metroResolve(ref *syntax.TypeRef, cls *types.ClassSym) types.Type {
	saved, savedParams := c.lookupCls, c.tparams
	c.lookupCls = cls
	if cls != nil {
		c.tparams = cls.TypeParams
	}
	defer func() { c.lookupCls, c.tparams = saved, savedParams }()
	return c.resolveType(ref)
}

// inherited returns the members of a class and its supertypes, the
// first of each name and kind; a member is abstract only if every one
// of that name is.
func (m *metroAnalysis) inherited(cls *types.ClassSym) []*mMember {
	return m.inheritedAs(cls.This())
}

// inheritedAs is inherited of the class of type view, with the types of
// the members of its generic supertypes, and of its own if view has type
// arguments, as view sees them: a T of Base<T> is a String in a class
// that implements Base<String>.
func (m *metroAnalysis) inheritedAs(view types.Type) []*mMember {
	var out []*mMember
	cls := view.C
	cls.Supertypes(func(s *types.ClassSym) bool {
		if s.Name == "java/lang/Object" || s.KotlinName == "kotlin/Any" {
			return true
		}
		sub := m.memberSubst(view, s)
		for _, mm := range m.declared(s) {
			if mm.static {
				continue
			}
			mm = mm.subst(sub)
			if i := slices.IndexFunc(out, mm.same); i >= 0 {
				prev := out[i]
				prev.abstract = prev.abstract && mm.abstract
				if len(prev.anns) == 0 {
					prev.anns = mm.anns
				}
				continue
			}
			cp := *mm
			out = append(out, &cp)
		}
		return true
	})
	return out
}

// ctorOf returns the constructor Metro injects of a class, its
// parameters' annotations and whether it is an assisted one, or nil if
// the class isn't injected.
func (m *metroAnalysis) ctorOf(cls *types.ClassSym) (*types.FunSym, [][]*mAnn, []bool, bool) {
	anns := m.annsOf(cls)
	classInject := m.findRole(anns, rInject) != nil
	assisted := m.findRole(anns, rAssistedInject) != nil
	implicit := m.contributesAsInject && (find(anns, mContributesBinding) != nil || find(anns, mContributesIntoSet) != nil || find(anns, mContributesIntoMap) != nil)
	if d, ok := cls.Decl.(*syntax.ClassDecl); ok && !cls.External {
		c := m.checkerOf[cls]
		paramsOf := func(ps []*syntax.Param) ([][]*mAnn, []bool) {
			var pa [][]*mAnn
			var defs []bool
			for _, p := range ps {
				pa = append(pa, c.fromSource(p.Annotations, cls))
				defs = append(defs, p.Default != nil)
			}
			return pa, defs
		}
		ctorAnns := c.fromSource(d.CtorMods.Annotations, cls)
		if d.HasPrimary && (classInject || assisted || implicit || m.findRole(ctorAnns, rInject) != nil || m.findRole(ctorAnns, rAssistedInject) != nil) {
			var pa [][]*mAnn
			var defs []bool
			for _, p := range d.CtorParams {
				pa = append(pa, c.fromSource(p.Modifiers.Annotations, cls))
				defs = append(defs, p.Default != nil)
			}
			return d.Sym.Ctor, pa, defs, assisted || m.findRole(ctorAnns, rAssistedInject) != nil
		}
		for _, md := range d.Members {
			if sc, ok := md.(*syntax.SecondaryCtor); ok && sc.Sym != nil {
				as := c.fromSource(sc.Annotations, cls)
				if m.findRole(as, rInject) != nil || m.findRole(as, rAssistedInject) != nil {
					pa, defs := paramsOf(sc.Params)
					return sc.Sym, pa, defs, m.findRole(as, rAssistedInject) != nil
				}
			}
		}
		return nil, nil, nil, false
	}
	cls.Ensure()
	cf := m.classfile(cls.Name)
	if cf == nil {
		return nil, nil, nil, false
	}
	var pick *types.FunSym
	var pickAnns [][]*mAnn
	var pickAssisted bool
	for _, f := range cls.Ctors {
		desc := types.FunDesc(f)
		for i := range cf.Methods {
			am := &cf.Methods[i]
			if am.Name != "<init>" || am.Desc != desc {
				continue
			}
			as := convertAll(am.Annots)
			explicit := m.findRole(as, rInject) != nil || m.findRole(as, rAssistedInject) != nil
			if explicit || (classInject || assisted || implicit) && (pick == nil || len(cls.Ctors) == 1) {
				pick = f
				pickAnns = nil
				for j := range f.Params {
					var pa []*mAnn
					if j < len(am.Params) {
						pa = convertAll(am.Params[j])
					}
					pickAnns = append(pickAnns, pa)
				}
				pickAssisted = assisted || m.findRole(as, rAssistedInject) != nil
				if explicit {
					var defs []bool
					for _, p := range f.Params {
						defs = append(defs, p.Default)
					}
					return pick, pickAnns, defs, pickAssisted
				}
			}
		}
	}
	if pick == nil {
		return m.privateCtor(cls, cf, classInject || implicit, assisted)
	}
	var defs []bool
	for _, p := range pick.Params {
		defs = append(defs, p.Default)
	}
	return pick, pickAnns, defs, pickAssisted
}

// privateCtor returns the private constructor that Metro injects of
// class cls of the class path, which kc doesn't read from its metadata,
// as the graph calls it: newInstance of the factory that Metro wrote for
// the class, which declares the constructor's parameters.
func (m *metroAnalysis) privateCtor(cls *types.ClassSym, cf *classfile.Annotated, inject, assisted bool) (*types.FunSym, [][]*mAnn, []bool, bool) {
	var pick *classfile.AnnotatedMethod
	n := 0
	for i := range cf.Methods {
		am := &cf.Methods[i]
		if am.Name != "<init>" || am.Access&classfile.AccSynthetic != 0 {
			continue
		}
		n++
		as := convertAll(am.Annots)
		if am.Access&classfile.AccPrivate == 0 {
			continue
		}
		if m.findRole(as, rInject) != nil || m.findRole(as, rAssistedInject) != nil {
			pick, assisted = am, assisted || m.findRole(as, rAssistedInject) != nil
			break
		}
		if inject || assisted {
			pick = am
		}
	}
	if pick == nil || pick.Access&classfile.AccPrivate == 0 || n > 1 && m.findRole(convertAll(pick.Annots), rInject) == nil && m.findRole(convertAll(pick.Annots), rAssistedInject) == nil {
		return nil, nil, nil, false
	}
	fcls := m.class(cls.Name + "$MetroFactory")
	if fcls == nil {
		return nil, nil, nil, false
	}
	_, f := m.factoryStatic(fcls, "newInstance")
	if f == nil || len(f.TypeParams) > 0 {
		return nil, nil, nil, false
	}
	var pa [][]*mAnn
	var defs []bool
	for j, p := range f.Params {
		var as []*mAnn
		if j < len(pick.Params) {
			as = convertAll(pick.Params[j])
		}
		pa = append(pa, as)
		defs = append(defs, p.Default)
	}
	return f, pa, defs, assisted
}

// contributions writes what a class contributing to a scope adds to the
// module: for each scope a nested interface of @Binds functions that bind
// it, for a graph to find, and the hint that finds the class.
func (m *metroAnalysis) contributions(c *Checker, d *syntax.ClassDecl) {
	cls := d.Sym
	anns := m.annsOf(cls)
	scopes := map[string]bool{}
	byScope := map[string][]string{}
	var order []string
	providers := m.usesProviderPath(cls)
	if providers {
		// MetroPrePlan wrote its contribution providers, or couldn't,
		// which it reports here.
		n := 0
		if _, _, err := m.providerHolder(c, d, &n); err != nil {
			m.unsupported(c, d.P, "%v", err)
		}
	}
	for _, a := range anns {
		switch a.cls {
		case mContributesTo, mContributesBinding, mContributesIntoSet, mContributesIntoMap:
		default:
			continue
		}
		if providers && a.cls != mContributesTo {
			continue // its contribution providers' (see metrocontribprov.go)
		}
		scope := a.args["scope"].class
		if scope == "" {
			continue
		}
		if !scopes[scope] {
			scopes[scope] = true
			order = append(order, scope)
		}
		if a.cls == mContributesTo {
			continue
		}
		if len(cls.TypeParams) > 0 && !m.genericContribution(c, d, a) {
			continue
		}
		fn, err := m.bindsFor(c, cls, a, anns)
		if err != nil {
			m.unsupported(c, d.P, "%v", err)
			continue
		}
		byScope[scope] = append(byScope[scope], fn)
	}
	for _, scope := range order {
		sc := m.class(scope)
		if sc == nil {
			m.errorf(c, d.P, "", "unresolved Metro scope %s", scope)
			continue
		}
		if fns := byScope[scope]; len(fns) > 0 {
			var b strings.Builder
			fmt.Fprintf(&b, "@dev.zacsweers.metro.internal.MetroContribution(scope = %s::class)\n@dev.zacsweers.metro.BindingContainer\n", metroClassName(sc))
			fmt.Fprintf(&b, "interface %s {\n%s\n}\n", contributionName(sc), strings.Join(fns, "\n"))
			m.plan.members[cls.Name] = append(m.plan.members[cls.Name], b.String())
			if m.generateFactories {
				// A binding container, whose metadata Metro reads.
				name := cls.Name + "$" + contributionName(sc)
				m.facts.of(name)
				m.facts.container[name] = true
			}
		}
		m.hint(cls, sc)
	}
}

// genericContribution reports, as Metro, a contribution a of a class with
// type parameters that Metro rejects, and returns whether it is allowed:
// a binding, which derived bindings make a generic @Binds function. Into
// a multibinding Metro derives none.
func (m *metroAnalysis) genericContribution(c *Checker, d *syntax.ClassDecl, a *mAnn) bool {
	name := a.cls[strings.LastIndexByte(a.cls, '/')+1:]
	if a.cls != mContributesBinding {
		p, ok := annPos(c, d.Annotations, d.Sym, func(x *mAnn) bool {
			return x.cls == a.cls || m.roles[rContributesIntoSet][x.cls]
		})
		if !ok {
			p = d.P
		}
		m.errorf(c, p, "", "`@%s` classes with type parameters can't contribute to multibindings.", name)
		return false
	}
	if !m.derivedBindings {
		m.errorf(c, d.TypeParams[0].P, "", "type parameters on `@%s` classes need derived bindings, which are disabled. Enable the `enable-derived-bindings` compiler option or set `metro.enableDerivedBindings` to true.", name)
		return false
	}
	return true
}

// derivedSite reports, as Metro, the @Provides and @Binds functions of a
// class that have type parameters: while derived bindings are disabled,
// all of them; while they are enabled, those that contribute to a
// multibinding, which Metro doesn't derive, on the multibinding's
// annotation.
func (m *metroAnalysis) derivedSite(c *Checker, d *syntax.ClassDecl) {
	for _, md := range d.Members {
		f, ok := md.(*syntax.FunDecl)
		if !ok || len(f.TypeParams) == 0 {
			continue
		}
		as := c.fromSource(f.Annotations, d.Sym)
		kind := "Provides"
		switch {
		case m.findRole(as, rProvides) != nil:
		case m.findRole(as, rBinds) != nil:
			kind = "Binds"
		default:
			continue
		}
		if !m.derivedBindings {
			m.errorf(c, f.TypeParams[0].P, "", "type parameters on `@Provides` and `@Binds` functions need derived bindings, which are disabled. Enable the `enable-derived-bindings` compiler option or set `metro.enableDerivedBindings` to true.")
			continue
		}
		if !m.intoMultibinding(as) {
			continue
		}
		p := f.P
		for _, match := range []func(*mAnn) bool{
			func(a *mAnn) bool { return m.roles[rIntoSet][a.cls] },
			func(a *mAnn) bool { return m.roles[rElementsIntoSet][a.cls] },
			func(a *mAnn) bool { return m.roles[rIntoMap][a.cls] },
			func(a *mAnn) bool { return m.meta(a.cls).mapKey },
		} {
			if q, ok := annPos(c, f.Annotations, d.Sym, match); ok {
				p = q
				break
			}
		}
		m.errorf(c, p, "", "`@%s` functions with type parameters can't contribute to multibindings.", kind)
	}
}

// intoMultibinding reports whether annotations as make a binding an
// element of a multibinding.
func (m *metroAnalysis) intoMultibinding(as []*mAnn) bool {
	return m.findRole(as, rIntoSet) != nil || m.findRole(as, rElementsIntoSet) != nil || m.findRole(as, rIntoMap) != nil
}

// annPos returns the position of the first of annotations as, of a
// declaration in scope, that match accepts.
func annPos(c *Checker, as []syntax.Annotation, scope *types.ClassSym, match func(*mAnn) bool) (syntax.Pos, bool) {
	for i := range as {
		if a := c.fromSourceAnn(&as[i], scope); a != nil && match(a) {
			return as[i].P, true
		}
	}
	return syntax.Pos{}, false
}

// memberInjectionSite reports a class that declares injected members
// where Metro doesn't allow them: an interface, or a class that isn't
// final and isn't annotated @HasMemberInjections.
func (m *metroAnalysis) memberInjectionSite(c *Checker, d *syntax.ClassDecl) {
	cls := d.Sym
	if cls.Object || find(m.annsOf(cls), "dev/zacsweers/metro/HasMemberInjections") != nil {
		return
	}
	for _, md := range d.Members {
		var as []syntax.Annotation
		var p syntax.Pos
		switch md := md.(type) {
		case *syntax.PropDecl:
			as, p = md.Annotations, md.P
		case *syntax.FunDecl:
			as = md.Annotations
			p = md.NameP
		default:
			continue
		}
		if m.findRole(c.fromSource(as, cls), rInject) == nil {
			continue
		}
		switch {
		case cls.Interface:
			m.errorf(c, p, "", "only regular classes can have member injections but containing class was INTERFACE.")
		case !cls.Final:
			m.errorf(c, d.NameP, "", "non-final class '%s' has declared member injections and must be annotated with @HasMemberInjections.", cls.DisplayName())
		default:
			continue
		}
		return
	}
}

// multibindingSite reports, as Metro's MultibindsChecker, the members
// of class d that are @IntoSet, @IntoMap or @ElementsIntoSet, or that the
// interop options make so, as Guice's @ProvidesIntoSet, but neither
// @Provides nor @Binds, and its private @Provides properties.
func (m *metroAnalysis) multibindingSite(c *Checker, d *syntax.ClassDecl) {
	for _, md := range d.Members {
		var as []syntax.Annotation
		var p syntax.Pos
		switch md := md.(type) {
		case *syntax.PropDecl:
			as, p = md.Annotations, md.NameP
		case *syntax.FunDecl:
			as, p = md.Annotations, md.NameP
		default:
			continue
		}
		if len(as) == 0 {
			continue
		}
		anns := c.fromSource(as, d.Sym)
		if pd, ok := md.(*syntax.PropDecl); ok && pd.Visibility == syntax.Private && m.findRole(anns, rProvides) != nil && !m.privateProviderProps {
			// Metro's BindingContainerCallableChecker, without its option
			// enable-private-provider-properties.
			m.errorf(c, modPos(pd.Written, "private", pd.P), "", "`@Provides` properties cannot be private yet.")
			continue
		}
		if m.findRole(anns, rIntoSet) == nil && m.findRole(anns, rIntoMap) == nil && m.findRole(anns, rElementsIntoSet) == nil ||
			m.findRole(anns, rProvides) != nil || m.findRole(anns, rBinds) != nil {
			continue
		}
		m.errorf(c, p, "", "`@IntoSet`, `@IntoMap`, and `@ElementsIntoSet` must be used in conjunction with `@Provides` or `@Binds` annotations.")
	}
}

// optionalDep reports whether a dependency is optional, as Metro's
// computeMetroDefault: by default if its parameter has a default value;
// with optional-binding-behavior DISABLED never; with
// REQUIRE_OPTIONAL_BINDING only if it also is annotated @OptionalBinding.
func (m *metroAnalysis) optionalDep(hasDefault bool, anns []*mAnn) bool {
	switch m.optionalBehavior {
	case "DISABLED":
		return false
	case "REQUIRE_OPTIONAL_BINDING":
		return hasDefault && m.findRole(anns, rOptionalBinding) != nil
	}
	return hasDefault
}

// optionalSites reports Metro's errors for the parameters of a class's
// injected constructor and @Provides functions annotated
// @OptionalBinding (validateInjectionSiteType): such a parameter needs a
// default value, and optional-binding-behavior DISABLED allows none.
// Metro also warns that the annotation is redundant by default, which kc
// doesn't.
func (m *metroAnalysis) optionalSites(c *Checker, d *syntax.ClassDecl) {
	check := func(p *syntax.Param, anns []*mAnn) {
		if m.findRole(anns, rOptionalBinding) == nil || m.findRole(anns, rAssisted) != nil {
			return
		}
		switch {
		case m.optionalBehavior == "DISABLED":
			m.errorf(c, p.P, "", "@OptionalBinding is disabled in this project.")
		case p.Default == nil && p.Type != nil:
			m.errorf(c, p.Type.P, "", "@OptionalBinding-annotated parameters must have a default value.")
		}
	}
	cls := d.Sym
	if ctor, _, _, _ := m.ctorOf(cls); ctor != nil {
		if ctor == cls.Ctor && d.HasPrimary {
			for _, p := range d.CtorParams {
				check(&p.Param, c.fromSource(p.Modifiers.Annotations, cls))
			}
		}
		for _, md := range d.Members {
			if sc, ok := md.(*syntax.SecondaryCtor); ok && sc.Sym == ctor {
				for _, p := range sc.Params {
					check(p, c.fromSource(p.Annotations, cls))
				}
			}
		}
	}
	for _, md := range d.Members {
		if f, ok := md.(*syntax.FunDecl); ok && m.findRole(c.fromSource(f.Annotations, cls), rProvides) != nil {
			for _, p := range f.Params {
				check(p, c.fromSource(p.Annotations, cls))
			}
		}
	}
}

// contributionName is the name of a contributing class's nested
// interface for a scope, MetroContributionTo and the scope's qualified
// name.
func contributionName(scope *types.ClassSym) string {
	parts := strings.Split(fqName(scope), ".")
	for i, p := range parts {
		if i == len(parts)-1 {
			parts[i] = p
		} else {
			parts[i] = strings.ToLower(p[:1]) + p[1:]
		}
	}
	s := strings.Join(parts, "")
	return "MetroContributionTo" + strings.ToUpper(s[:1]) + s[1:]
}

// hint writes the hint of a class's contribution to a scope: a public
// function in package metro.hints, named after the scope, that takes the
// class, also an internal one, as Metro's does.
func (m *metroAnalysis) hint(cls, scope *types.ClassSym) {
	fn := strings.ReplaceAll(fqName(scope), ".", "_")
	var name strings.Builder
	for _, p := range strings.Split(fqName(cls), ".") {
		name.WriteString(strings.ToUpper(p[:1]) + p[1:])
	}
	name.WriteString(strings.ToUpper(fn[:1]) + fn[1:])
	facade := name.String() + "Kt"
	imp := ""
	top := cls
	for top.Outer != nil {
		top = top.Outer
	}
	if !strings.Contains(top.Name, "/") {
		imp = "import " + metroClassName(top) + "\n\n" // a class of the default package
	}
	suppress := "" // which would warn of itself
	for o := cls; o != nil; o = o.Outer {
		if declaredVisibility(o) != syntax.Public {
			suppress = "@kotlin.Suppress(\"EXPOSED_PARAMETER_TYPE\")\n"
		}
	}
	param := metroClassName(cls)
	if n := len(cls.TypeParams); n > 0 {
		// Metro's takes the raw class, which has the same descriptor.
		param += "<" + strings.Repeat("*, ", n-1) + "*>"
	}
	src := fmt.Sprintf("@file:JvmName(%q)\npackage metro.hints\n\n%s@kotlin.Deprecated(\"This synthesized declaration should not be used directly\", level = kotlin.DeprecationLevel.HIDDEN)\n%sfun %s(contributed: %s) {}\n",
		facade, imp, suppress, fn, param)
	m.plan.Files = append(m.plan.Files, MetroFile{Path: "metro/hints/" + facade + ".kt", Src: src})
}

// bindsFor writes the @Binds function of a class's @ContributesBinding,
// @ContributesIntoSet or @ContributesIntoMap annotation a.
func (m *metroAnalysis) bindsFor(c *Checker, cls *types.ClassSym, a *mAnn, anns []*mAnn) (string, error) {
	bound, err := m.boundType(cls, a)
	if err != nil {
		return "", err
	}
	ts, ok := kotlinTypeSrc(bound)
	if !ok {
		return "", fmt.Errorf("kc can't name the bound type %s of %s", bound, cls.DisplayName())
	}
	var lines []string
	lines = append(lines, "@dev.zacsweers.metro.Binds")
	prefix := "bindsAs"
	switch a.cls {
	case mContributesIntoSet:
		lines = append(lines, "@dev.zacsweers.metro.IntoSet")
		prefix = "bindIntoSetAs"
	case mContributesIntoMap:
		lines = append(lines, "@dev.zacsweers.metro.IntoMap")
		prefix = "bindIntoMapAs"
		key := m.mapKeyAnn(anns)
		if key == nil {
			return "", fmt.Errorf("@ContributesIntoMap needs a map key annotation on %s", cls.DisplayName())
		}
		key = m.implicitKey(key, cls)
		s, err := m.kotlinAnnSrc(key)
		if err != nil {
			return "", err
		}
		lines = append(lines, s)
	}
	if q := m.qualifierAnn(anns); q != nil {
		s, err := m.kotlinAnnSrc(q)
		if err != nil {
			return "", err
		}
		lines = append(lines, s)
	}
	name := prefix + strings.ReplaceAll(strings.ReplaceAll(bound.C.DisplayName(), ".", ""), "`", "")
	// A class with type parameters binds as a derived binding, a @Binds
	// function with the class's type parameters.
	tps, ok1 := typeParamsSrc(cls.TypeParams)
	inst, ok2 := kotlinTypeSrc(cls.This())
	if !ok1 || !ok2 {
		return "", fmt.Errorf("kc can't name the type parameters of %s", cls.DisplayName())
	}
	lines = append(lines, fmt.Sprintf("fun %s%s(instance: %s): %s = throw java.lang.IllegalStateException(\"Never called\")", tps, name, inst, ts))
	return strings.Join(lines, "\n"), nil
}

// implicitKey returns a map key annotation with its value, the class, if
// it is an implicit class key without one.
func (m *metroAnalysis) implicitKey(key *mAnn, cls *types.ClassSym) *mAnn {
	if !m.meta(key.cls).implicitClassKey {
		return key
	}
	if v, ok := key.args["value"]; ok && v.class != mNothing {
		return key
	}
	k := &mAnn{cls: key.cls, args: map[string]mVal{"value": {tag: 'c', class: cls.Name}}}
	return k
}

// boundType returns the type a contribution annotation binds a class as.
func (m *metroAnalysis) boundType(cls *types.ClassSym, a *mAnn) (types.Type, error) {
	cls = ensured(cls) // the class path's, whose supertypes are read lazily
	if b, ok := a.args["boundType"]; ok && b.tag == 'c' && b.class != mNothing && b.class != "kotlin/Unit" {
		// Anvil's.
		if k := m.class(b.class); k != nil {
			return types.ClassType(k), nil
		}
	}
	if b, ok := a.args["binding"]; ok && b.ann != nil && len(b.ann.typeArgs) == 1 && b.ann.typeArgs[0].K != types.Nothing {
		t := b.ann.typeArgs[0]
		if t.K != types.Class {
			return t, fmt.Errorf("kc can't bind %s as %s", cls.DisplayName(), t)
		}
		return t, nil
	}
	var supers []types.Type
	for _, s := range cls.Supers {
		if s.K == types.Class && s.C.Name != "java/lang/Object" && s.C.KotlinName != "kotlin/Any" {
			supers = append(supers, s)
		}
	}
	if len(supers) == 0 {
		if cls.Super != nil && cls.Super.Name != "java/lang/Object" {
			supers = append(supers, types.ClassType(cls.Super))
		}
		for _, i := range cls.Interfaces {
			supers = append(supers, types.ClassType(i))
		}
	}
	if len(supers) != 1 {
		return types.InvalidType, fmt.Errorf("%s has %d supertypes: its contribution needs binding = binding<T>() to name the bound type", cls.DisplayName(), len(supers))
	}
	return supers[0], nil
}

// graphCalls notes the calls of createGraph and createGraphFactory in a
// file, which metroInsert replaces.
func (m *metroAnalysis) graphCalls(c *Checker) {
	type site struct {
		x   *syntax.Call
		cls *types.ClassSym
	}
	var sites []site
	c.inferGraphTypeArgs()
	metroCallsIn(c.file, func(x *syntax.Call, outer *syntax.ClassDecl) {
		var scope *types.ClassSym
		if outer != nil {
			scope = outer.Sym
		}
		sites = append(sites, site{x, scope})
	})
	for _, s := range sites {
		fn := ""
		switch f := s.x.Fun.(type) {
		case *syntax.Ident:
			fn = f.Name
			if !c.importsMetroFun(fn) {
				continue
			}
		case *syntax.Member:
			fn = f.Name
			if q := qualifiedName(f.X); q != metroPkg {
				continue
			}
		}
		ref := s.x.TypeArgs[0].Type
		if ref == nil {
			continue
		}
		t := c.metroResolve(ref, s.cls)
		if t.K != types.Class {
			continue
		}
		cls := t.C
		var src string
		switch {
		case isDynamicCreate(fn):
			src = m.dynamicGraph(c, s.x, s.cls, cls, fn == "createDynamicGraphFactory")
			if src == "" {
				continue // reported
			}
		case fn == "createGraph" && isSource(cls) && m.findRole(m.annsOf(cls), rGraph) != nil:
			// The module's own graph's class, which the companion's
			// invoke() returns, but which a delegation of the companion
			// to the graph, companion object : G by createGraph(), needs
			// before the companion is initialized.
			src = metroClassName(cls) + ".Impl()"
		case fn == "createGraph":
			src = m.graphCall(cls)
		default:
			src = m.factoryCall(cls)
		}
		if src == "" {
			m.errorf(c, s.x.P, "", "%s is not a Metro graph factory", cls.DisplayName())
			continue
		}
		calls := m.plan.calls[c.file.Path]
		if calls == nil {
			calls = map[syntax.Pos]string{}
			m.plan.calls[c.file.Path] = calls
		}
		calls[s.x.P] = src
	}
}

// dynamicGraph writes the class of the dynamic graph that call x of
// createDynamicGraph, or of createDynamicGraphFactory if factory is set,
// in class scope or at top level, creates of graph class g, or of the graph
// of factory class g, and returns the Kotlin expression that, with the
// call's arguments, replaces it; or "" after reporting why it can't. As
// Metro, it writes one class for each graph and set of binding containers,
// in the package of the call's file, whose containers' bindings replace
// the graph's.
func (m *metroAnalysis) dynamicGraph(c *Checker, x *syntax.Call, scope, g *types.ClassSym, factory bool) string {
	graph := g
	if factory {
		graph = m.outer(g)
		if graph == nil || m.findRole(m.annsOf(g), rGraphFactory) == nil {
			m.errorf(c, x.P, "", "%s is not a Metro graph factory", g.DisplayName())
			return ""
		}
	}
	a := m.findRole(m.annsOf(graph), rGraph)
	if a == nil {
		m.errorf(c, x.P, "", "%s is not a Metro graph", graph.DisplayName())
		return ""
	}
	var containers []*types.ClassSym
	var names []string
	for _, arg := range x.Args {
		e := arg
		if call, ok := e.(*syntax.Call); ok {
			e = call.Fun
		}
		name := qualifiedName(e)
		var k *types.ClassSym
		if name != "" {
			if t := c.metroResolve(&syntax.TypeRef{P: x.P, Name: name}, scope); t.K == types.Class {
				k = t.C
			}
		}
		if k != nil && !k.Local && !m.isContainer(k) {
			m.errorf(c, rootPos(e), "", "`%s` only accepts concrete, non-local binding container types as arguments. '%s' is not a binding container.", x.Sym.Name, k.DisplayName())
			return ""
		}
		if k == nil || len(k.TypeParams) > 0 {
			m.unsupported(c, x.P, "kc can't tell the binding container that an argument of %s is: pass an object or call a container's constructor", qualifiedName(x.Fun))
			return ""
		}
		containers = append(containers, k)
		names = append(names, k.Name)
	}
	h := fnv.New32a()
	fmt.Fprintf(h, "%s|%s", graph.Name, strings.Join(names, ","))
	name := fmt.Sprintf("Dynamic%sImpl_%05x", strings.ReplaceAll(graph.DisplayName(), ".", ""), h.Sum32()&0xfffff)
	qual := name
	if c.file.Package != "" {
		qual = c.file.Package + "." + name
	}
	if !m.dynamics[qual] {
		m.dynamics[qual] = true
		gc := c
		if oc := m.checkerOf[graph]; oc != nil {
			gc = oc
		}
		gr := m.newGraph(gc, graph, x.P, nil)
		gr.c, gr.pos = c, x.P // its errors are the call's
		gr.impl, gr.dynamic = name, containers
		if !gr.setup(a, rGraphFactory, "@DependencyGraph.Factory") {
			return ""
		}
		if factory && gr.factory != g {
			m.errorf(c, x.P, "", "%s is not the factory of graph %s", g.DisplayName(), graph.DisplayName())
			return ""
		}
		if !factory && gr.create != nil && len(gr.create.params) > 0 {
			m.errorf(c, x.P, "", "graph %s has a factory: call createDynamicGraphFactory", graph.DisplayName())
			return ""
		}
		if !gr.resolveAccessors() {
			return ""
		}
		if factory {
			var ps, as []string
			for i, k := range containers {
				ps = append(ps, fmt.Sprintf("private val `$d%d`: %s", i, metroClassName(k)))
				as = append(as, fmt.Sprintf("`$d%d`", i))
			}
			params, args := createParams(gr.create)
			if args != "" {
				as = append(as, args)
			}
			ret, _ := kotlinTypeSrc(gr.create.ret)
			fs := metroClassName(g)
			if !g.Interface {
				fs += "()"
			}
			gr.fields = append(gr.fields, fmt.Sprintf("class Factory(%s) : %s {\noverride fun %s(%s): %s = %s(%s)\n}",
				strings.Join(ps, ", "), fs, backtick(gr.create.name), params, ret, name, strings.Join(as, ", ")))
		}
		src := gr.class("internal class " + name)
		if c.file.Package != "" {
			src = "package " + c.file.Package + "\n\n" + src
		}
		dir := strings.ReplaceAll(c.file.Package, ".", "/")
		m.plan.Files = append(m.plan.Files, MetroFile{Path: path.Join("metro/dynamic", dir, name+".kt"), Src: src})
	}
	if factory {
		return qual + ".Factory()"
	}
	return qual + "()"
}

// factoryCall returns the Kotlin expression for createGraphFactory of
// factory class f.
func (m *metroAnalysis) factoryCall(f *types.ClassSym) string {
	g := m.outer(f)
	if g == nil {
		return ""
	}
	if isSource(g) {
		if m.plan.noCompanions || companionIsGraph(g) {
			return "kotlin.run { " + metroClassName(f) + ".Impl }" // see mGraph.write
		}
		if !f.Interface {
			return metroClassName(g) + ".Companion.factory()" // see mGraph.write
		}
		return metroFactoryCall(g)
	}
	g.Ensure()
	if comp := g.Companion; comp != nil {
		if comp.IsSubclassOf(f) {
			return metroFactoryCall(g)
		}
		if len(comp.Methods["factory"]) > 0 {
			return metroClassName(g) + ".Companion.factory()"
		}
	}
	if cp := m.u.ext.cp; cp != nil && cp.Has(f.Name+"$Impl") {
		// Metro's, which it hides, deprecated with level HIDDEN, but
		// for companion-mode NONE.
		return "kotlin.run { @Suppress(\"DEPRECATION_ERROR\") " + metroClassName(f) + ".Impl }"
	}
	return metroFactoryCall(g)
}

// outer returns the class that cls is nested in, or nil. A class of the
// class path has one only if it is inner, so a nested class's is read
// from its InnerClasses entry.
func (m *metroAnalysis) outer(cls *types.ClassSym) *types.ClassSym {
	if cls.Outer != nil || isSource(cls) {
		return cls.Outer
	}
	if cp := m.u.ext.cp; cp != nil {
		if info, err := cp.Load(cls.Name); err == nil && info.Inner != nil && info.Inner.Outer != "" {
			return m.class(info.Inner.Outer)
		}
	}
	return nil
}

// nested returns the classes nested in cls: the program's, or those
// that a class file of the class path lists in its InnerClasses.
func (m *metroAnalysis) nested(cls *types.ClassSym) []*types.ClassSym {
	var out []*types.ClassSym
	if len(cls.Nested) > 0 || isSource(cls) {
		for _, n := range slices.Sorted(maps.Keys(cls.Nested)) {
			out = append(out, cls.Nested[n])
		}
		return out
	}
	if cf := m.classfile(cls.Name); cf != nil {
		for _, n := range cf.Nested {
			if k := m.class(n); k != nil && m.outer(k) == cls {
				out = append(out, k)
			}
		}
	}
	return out
}

// importsMetroFun reports whether the file can call Metro's function
// name by its simple name.
func (c *Checker) importsMetroFun(name string) bool {
	if c.file.Package == metroPkg {
		return true
	}
	for _, imp := range c.file.Imports {
		if imp.Star && imp.Path == metroPkg || !imp.Star && imp.Path == metroPkg+"."+name && (imp.Alias == "" || imp.Alias == name) {
			return true
		}
	}
	return false
}

// metroCallsIn is metroCalls, with the class each call is in, or nil.
func metroCallsIn(file *syntax.File, f func(*syntax.Call, *syntax.ClassDecl)) {
	var visit func(ds []syntax.Decl, outer *syntax.ClassDecl)
	visit = func(ds []syntax.Decl, outer *syntax.ClassDecl) {
		var own []syntax.Decl
		for _, d := range ds {
			if cd, ok := d.(*syntax.ClassDecl); ok {
				visit(cd.Members, cd)
				shallow := *cd
				shallow.Members = nil
				own = append(own, &shallow)
				continue
			}
			own = append(own, d)
		}
		metroCalls(&syntax.File{Decls: own}, func(x *syntax.Call) { f(x, outer) })
	}
	visit(file.Decls, nil)
}

// inferGraphTypeArgs gives each call of Metro's createGraph or
// createGraphFactory written without a type argument the one Kotlin
// infers from the type its context expects, where the syntax gives it: a
// variable's or property's declared type, a function's or getter's
// declared return type for its expression body or a return, or the
// interface that a class delegates to it, companion object : G by
// createGraph(). kc's Metro plan checks no code, so others stay
// unsupported (metroIntrinsics).
func (c *Checker) inferGraphTypeArgs() {
	set := func(x syntax.Expr, ref *syntax.TypeRef) {
		call, ok := x.(*syntax.Call)
		if !ok || ref == nil || len(call.TypeArgs) != 0 {
			return
		}
		switch f := call.Fun.(type) {
		case *syntax.Ident:
			if !metroCreateFuns[f.Name] || len(call.Args) != 0 && !isDynamicCreate(f.Name) || !c.importsMetroFun(f.Name) {
				return
			}
		case *syntax.Member:
			if !metroCreateFuns[f.Name] || len(call.Args) != 0 && !isDynamicCreate(f.Name) || qualifiedName(f.X) != metroPkg {
				return
			}
		default:
			return
		}
		call.TypeArgs = []*syntax.TypeArg{{P: call.P, Type: ref}}
	}
	var fun func(d *syntax.FunDecl, ret *syntax.TypeRef)
	body := func(b any, ret *syntax.TypeRef) {
		syntax.Inspect(b, func(n any) bool {
			switch n := n.(type) {
			case *syntax.LocalFun:
				fun(n.Decl, n.Decl.Ret)
				return false
			case *syntax.VarStmt:
				set(n.Init, n.Type)
			case *syntax.Jump:
				if n.Kind == syntax.RETURN && n.Label == "" {
					set(n.X, ret)
				}
			}
			return true
		})
	}
	fun = func(d *syntax.FunDecl, ret *syntax.TypeRef) {
		if d == nil {
			return
		}
		set(d.ExprBody, ret)
		body(d.ExprBody, ret)
		body(d.Body, ret)
	}
	var decls func(ds []syntax.Decl)
	decls = func(ds []syntax.Decl) {
		for _, d := range ds {
			switch d := d.(type) {
			case *syntax.FunDecl:
				fun(d, d.Ret)
			case *syntax.PropDecl:
				set(d.Init, d.Type)
				body(d.Init, nil)
				fun(d.Getter, d.Type)
				fun(d.Setter, nil)
			case *syntax.InitBlock:
				body(d.Body, nil)
			case *syntax.SecondaryCtor:
				body(d.Body, nil)
			case *syntax.ClassDecl:
				for _, st := range d.Supers {
					set(st.Delegate, st.Type)
				}
				decls(d.Members)
			}
		}
	}
	decls(c.file.Decls)
}
