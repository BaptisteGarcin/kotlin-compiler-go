package check

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// A graph's bindings, and the Impl class kc writes for it.
//
// Each binding the graph's members need, directly or through other
// bindings, becomes a private function of Impl that returns its value;
// a scoped binding's holds it in a kotlin.Lazy. A request for a binding
// as () -> T, Provider<T> or Lazy<T> gets a function that wraps it, and a
// set or map multibinding one that collects its elements.

// mGraph is a graph being resolved.
type mGraph struct {
	m      *metroAnalysis
	c      *Checker
	g      *types.ClassSym
	pos    syntax.Pos
	scopes map[string]bool // the keys of the scope annotations the graph has

	bindings map[string][]*mBinding
	multis   map[string]*mMulti
	// derived are the @Provides and @Binds functions with type
	// parameters, which bind each type they return that a request
	// matches: see derivedBinding.
	derived []mDerived
	// implicit holds the bindings of injected classes, made when first
	// requested, by key.
	implicit map[string]*mBinding

	ctorParams []string // Impl's constructor's parameters
	fields     []string // Impl's properties and functions
	supers     []string // the interfaces Impl implements besides the graph
	overrides  []string
	nfun       int
	wrappers   map[string]string // request key -> the function that returns it
	stack      []*mBinding
	containers map[*types.ClassSym]string // binding containers' instances
	// containerTypes are the types of generic binding containers that
	// the graph's factory includes, as Cont<String>.
	containerTypes map[*types.ClassSym]types.Type
	failed         bool
	excluded       map[string]bool
	// contributor is the class from another compilation whose
	// contribution's bindings are being added.
	contributor *types.ClassSym

	// A graph extension's graph is an inner class of its parent's, whose
	// bindings it uses. The names of each graph's members start with its
	// prefix, so a child's never hide its parent's.
	parent   *mGraph
	prefix   string
	children map[*types.ClassSym]*mGraph
	impl     string // the name of the graph's class

	// dynamic are the binding containers of a dynamic graph, whose
	// bindings replace the graph's, and whose instances its class's
	// constructor takes first.
	dynamic []*types.ClassSym

	factory   *types.ClassSym
	create    *mMember
	accessors []*mMember
	// optionals are the accessors annotated @OptionalBinding, which Impl
	// overrides only if the graph has their bindings.
	optionals []*mMember

	// closeable is set on a graph that is a CloseableGraph: its class
	// has a GraphLifecycleState, lifecycle, and implements close(), which
	// calls its @OnGraphClose functions, onClose; it calls its
	// @OnGraphInit functions, onInit, once created (see lifecycle).
	closeable       bool
	onInit, onClose []*mMember
	lifecycleSrc    struct{ first, init, close string }
}

// mBinding is how a graph gets the value of a key.
type mBinding struct {
	key    string
	t      types.Type
	what   string // for messages
	scoped bool
	scope  string
	deps   []*mReq
	// expr writes the value's Kotlin from its dependencies'.
	expr func(args []string) string
	// prepare, if set, resolves what expr needs besides its
	// dependencies, while the binding is on the stack of those being
	// written, which finds cycles: an injected class's members, which
	// may request the class itself as Lazy or Provider. It returns false
	// after reporting why it can't.
	prepare  func() bool
	fn       string // the function of Impl that returns it, once written
	priority int64
	multi    *mMulti
	// from is the class that contributes the binding, if any. Only the
	// priorities of contributed bindings decide between them.
	from string
	// owner is the graph whose class has the binding's function.
	owner *mGraph
}

// mMulti is a set or map multibinding.
type mMulti struct {
	key      string
	t        types.Type // Set<T> or Map<K, V>
	isMap    bool
	declared bool
	elems    []*mElem
}

// mElem is an element of a multibinding: a binding, the elements of a
// collection binding into a set, or a map entry with its key's Kotlin.
type mElem struct {
	b        *mBinding
	elements bool
	mapKey   string
	mapKeyID string
}

// mReq is a request for a key's value: as is, or wrapped, outermost first,
// in () -> T, a Provider<T> or a Lazy<T>. A map's values may be wrapped
// too: vwrap.
type mReq struct {
	key      string
	t        types.Type // the key's type
	q        string
	wrap     []mWrap
	vwrap    []mWrap
	full     types.Type // the type requested
	optional bool       // a parameter with a default value
	name     string
	depth    int // how many derived bindings it is a dependency of
}

func (m *metroAnalysis) newGraph(c *Checker, cls *types.ClassSym, pos syntax.Pos, parent *mGraph) *mGraph {
	return &mGraph{m: m, c: c, g: cls, pos: pos, scopes: map[string]bool{}, bindings: map[string][]*mBinding{},
		multis: map[string]*mMulti{}, implicit: map[string]*mBinding{}, wrappers: map[string]string{},
		containers: map[*types.ClassSym]string{}, containerTypes: map[*types.ClassSym]types.Type{}, excluded: map[string]bool{}, parent: parent,
		children: map[*types.ClassSym]*mGraph{}, impl: "Impl"}
}

// name returns the name of a member of the graph's class: $, the graph's
// prefix, kind and n.
func (gr *mGraph) name(kind byte, n int) string {
	return fmt.Sprintf("`$%s%c%d`", gr.prefix, kind, n)
}

func (gr *mGraph) errorf(format string, args ...any) {
	gr.failed = true
	gr.m.errorf(gr.c, gr.pos, "", format, args...)
}

func (gr *mGraph) unsupported(format string, args ...any) {
	gr.failed = true
	gr.m.unsupported(gr.c, gr.pos, format, args...)
}

// keyOf returns the key of a type with a qualifier.
func keyOf(t types.Type, q string) (string, bool) {
	if t.P {
		t = t.NonNull() // a Java declaration's, as Metro
	}
	s, ok := kotlinTypeSrc(t)
	if !ok {
		return "", false
	}
	if q != "" {
		return s + " @" + q, true
	}
	return s, true
}

// request returns a request for type t with qualifier q.
func (gr *mGraph) request(t types.Type, q string) (*mReq, bool) {
	if t.P {
		t = t.NonNull() // a Java declaration's, as Metro
	}
	r := &mReq{full: t, q: q}
	for {
		w := gr.m.wrapperOf(t)
		if w.k == 0 || w.k == 'f' && !gr.m.functionProviders {
			break
		}
		r.wrap = append(r.wrap, w)
		t = t.A.List[len(t.A.List)-1].T
	}
	if isMapType(t) {
		v := t.A.List[1].T
		for {
			w := gr.m.wrapperOf(v)
			if w.k == 0 || w.k == 'f' && !gr.m.functionProviders {
				break
			}
			r.vwrap = append(r.vwrap, w)
			v = v.A.List[len(v.A.List)-1].T
		}
		if len(r.vwrap) > 0 {
			args := slices.Clone(t.A.List)
			args[1] = types.Arg{V: args[1].V, T: v}
			t = types.GenericType(t.C, args)
		}
	}
	r.t = t
	k, ok := keyOf(t, q)
	r.key = k
	return r, ok
}

// mWrap is how a type wraps a value: k is f for () -> T, p for a
// Provider<T> and l for a Lazy<T>, or 0 for none. A provider or lazy type
// is cls, whose abstract function or property sam returns the value.
type mWrap struct {
	k       byte
	cls     *types.ClassSym
	sam     string
	samProp bool
}

// wrapsKey is a string that is the same for the same wrappers.
func wrapsKey(ws []mWrap) string {
	var b strings.Builder
	for _, w := range ws {
		b.WriteByte(w.k)
		if w.cls != nil {
			b.WriteString(w.cls.Name)
		}
		b.WriteByte(';')
	}
	return b.String()
}

// wrapperOf returns how type t wraps a value: as () -> T, or as a type of
// the provider or lazy roles, Metro's Provider and Kotlin's Lazy or those
// that the interop options add, as javax.inject.Provider and dagger.Lazy.
func (m *metroAnalysis) wrapperOf(t types.Type) mWrap {
	if t.K != types.Class || t.N || t.A == nil {
		return mWrap{}
	}
	switch {
	case t.IsFunc() && len(t.A.List) == 1 && !t.C.Suspend && !t.E:
		return mWrap{k: 'f'}
	case len(t.A.List) != 1:
		return mWrap{}
	case t.C.Name == mProvider:
		return mWrap{k: 'p', cls: t.C, sam: "invoke"}
	case t.C.Name == "kotlin/Lazy":
		return mWrap{k: 'l', cls: t.C, sam: "value", samProp: true}
	}
	k := byte(0)
	switch {
	case m.is(t.C.Name, rProvider):
		k = 'p'
	case m.is(t.C.Name, rLazy):
		k = 'l'
	default:
		return mWrap{}
	}
	var sam *mMember
	for _, mm := range m.inherited(t.C) {
		if !mm.abstract {
			continue
		}
		if sam != nil || len(mm.params) > 0 || mm.recv != nil || mm.suspend {
			return mWrap{}
		}
		sam = mm
	}
	if sam == nil {
		return mWrap{}
	}
	return mWrap{k: k, cls: t.C, sam: sam.name, samProp: sam.prop}
}

func isMapType(t types.Type) bool {
	return t.K == types.Class && !t.N && t.A != nil && len(t.A.List) == 2 && t.C.KotlinName == "kotlin/collections/Map"
}

func isSetType(t types.Type) bool {
	return t.K == types.Class && !t.N && t.A != nil && len(t.A.List) == 1 && t.C.KotlinName == "kotlin/collections/Set"
}

// add adds a binding.
func (gr *mGraph) add(b *mBinding) {
	b.owner = gr
	if c := gr.contributor; c != nil {
		b.from, b.priority = c.Name, gr.m.contributedPriority(c, b.key)
	}
	gr.bindings[b.key] = append(gr.bindings[b.key], b)
}

// addElem adds an element to a multibinding of the graph.
func (gr *mGraph) addElem(mu *mMulti, e *mElem) {
	e.b.owner = gr
	if c := gr.contributor; c != nil && e.mapKeyID != "" && e.b.from == "" {
		// A contribution provider's map entry, with its class's
		// @ContributesIntoMap's priority.
		e.b.from, e.b.priority = c.Name, math.MinInt32
		if a := find(gr.m.annsOf(c), mContributesIntoMap); a != nil {
			e.b.priority = gr.m.contributionPriority(a)
		}
	}
	mu.elems = append(mu.elems, e)
}

// prioritized returns a map multibinding's entries without the contributed
// ones of a key that another contributed entry of the key has a higher
// priority than, as Metro's computeLowerPriorityContributions: only where
// a contribution has a priority.
func prioritized(elems []*mElem) []*mElem {
	explicit := false
	high := map[string]int64{}
	for _, e := range elems {
		if e.b.from == "" {
			continue
		}
		explicit = explicit || e.b.priority != math.MinInt32
		if p, ok := high[e.mapKeyID]; !ok || e.b.priority > p {
			high[e.mapKeyID] = e.b.priority
		}
	}
	if !explicit {
		return elems
	}
	var out []*mElem
	for _, e := range elems {
		if e.b.from == "" || e.b.priority >= high[e.mapKeyID] {
			out = append(out, e)
		}
	}
	return out
}

// multi returns the multibinding of a key, which it creates.
func (gr *mGraph) multi(t types.Type, q string) *mMulti {
	if gr.m.kclassInterop && isMapType(t) && isClassType(t.A.List[0].T) {
		args := slices.Clone(t.A.List)
		args[0].T = gr.kclassOf(args[0].T)
		t = types.GenericType(t.C, args)
	}
	key := gr.multiKey(t, q)
	mu := gr.multis[key]
	if mu == nil {
		mu = &mMulti{key: key, t: t, isMap: isMapType(t)}
		gr.multis[key] = mu
	}
	return mu
}

// graph resolves the bindings of graph class d, annotated a, and writes
// its Impl class and companion.
func (m *metroAnalysis) graph(c *Checker, d *syntax.ClassDecl, a *mAnn) {
	gr := m.newGraph(c, d.Sym, d.P, nil)
	if !gr.setup(a, rGraphFactory, "@DependencyGraph.Factory") || !gr.resolveAccessors() {
		return
	}
	gr.write()
}

// setup reads the graph's annotation a, its factory, annotated
// factoryAnn, and its members and contributions, and adds their bindings.
func (gr *mGraph) setup(a *mAnn, factoryAnn mRole, factoryName string) bool {
	m, cls := gr.m, ensured(gr.g)
	if len(cls.TypeParams) > 0 {
		gr.unsupported("Metro graphs with type parameters are not supported, as Metro 1.6.0 doesn't compile them")
		return false
	}
	if !cls.Interface && !cls.Abstract {
		gr.errorf("%s must be an interface or an abstract class", cls.DisplayName())
		return false
	}
	suspendCloseable := false
	cls.Supertypes(func(s *types.ClassSym) bool {
		gr.closeable = gr.closeable || s.Name == mCloseableGraph
		suspendCloseable = suspendCloseable || s.Name == mSuspendCloseableGraph
		return true
	})
	if suspendCloseable {
		gr.unsupported("kc doesn't support Metro graphs that are SuspendCloseableGraphs")
		return false
	}
	// The graph itself.
	if k, ok := keyOf(cls.This(), ""); ok {
		gr.add(&mBinding{key: k, t: cls.This(), what: cls.DisplayName(), expr: func([]string) string { return "this" }})
	}
	var scopeClasses []string
	if s := a.args["scope"]; s.tag == 'c' && s.class != mNothing {
		scopeClasses = append(scopeClasses, s.class)
	}
	scopeClasses = append(scopeClasses, a.args["additionalScopes"].classes()...)
	for _, s := range scopeClasses {
		gr.scopes[singleIn(s)] = true
	}
	for _, s := range m.scopesOf(m.annsOf(cls)) {
		gr.scopes[s] = true
	}
	excludes := a.args["excludes"].classes()
	if _, ok := a.args["excludes"]; !ok && m.anvilInterop {
		excludes = a.args["exclude"].classes() // Anvil's
	}
	for _, e := range excludes {
		gr.excluded[e] = true
	}

	// The factory and its parameters.
	var factory *types.ClassSym
	var create *mMember
	for _, n := range m.nested(cls) {
		if m.findRole(m.annsOf(n), factoryAnn) != nil {
			factory = n
		}
	}
	if factory != nil {
		for _, mm := range m.inherited(factory) {
			if mm.abstract {
				if create != nil {
					gr.errorf("%s %s must have a single abstract function", factoryName, factory.DisplayName())
					return false
				}
				create = mm
			}
		}
		if create == nil || create.prop {
			gr.errorf("%s %s must have a single abstract function", factoryName, factory.DisplayName())
			return false
		}
		if !factory.Interface && !factory.Abstract {
			gr.errorf("%s %s must be an interface or an abstract class", factoryName, factory.DisplayName())
			return false
		}
	}
	var containers []*types.ClassSym
	containerSeen := map[*types.ClassSym]bool{}
	addContainer := func(k *types.ClassSym, instance string) {
		if k == nil || containerSeen[k] || gr.excluded[k.Name] {
			return
		}
		containerSeen[k] = true
		if instance != "" {
			gr.containers[k] = instance
		}
		containers = append(containers, k)
	}
	if create != nil {
		for i, p := range create.params {
			pa := create.paramAnns[i]
			field := gr.name('p', i)
			ts, ok := kotlinTypeSrc(p.Type)
			if !ok {
				gr.unsupported("kc can't name the type %s of a graph factory parameter", p.Type)
				return false
			}
			gr.ctorParams = append(gr.ctorParams, fmt.Sprintf("private val %s: %s", field, ts))
			switch {
			case m.findRole(pa, rProvides) != nil:
				k, _ := keyOf(p.Type, m.qualifier(pa))
				gr.add(&mBinding{key: k, t: p.Type, what: "@Provides parameter " + p.Name, expr: func([]string) string { return field }})
			case find(pa, mIncludes) != nil:
				if p.Type.K != types.Class {
					gr.unsupported("kc can't include %s in a graph", p.Type)
					return false
				}
				inc := p.Type.C
				k, _ := keyOf(p.Type, "")
				gr.add(&mBinding{key: k, t: p.Type, what: "@Includes parameter " + p.Name, expr: func([]string) string { return field }})
				if m.isContainer(inc) {
					addContainer(inc, field)
					gr.containerTypes[inc] = p.Type
					continue
				}
				gr.includeAccessors(p.Type, field)
			default:
				gr.errorf("graph factory parameters must be annotated @Provides or @Includes: %s", p.Name)
				return false
			}
		}
	}

	containerArgs := a.args["bindingContainers"].classes()
	if a.cls != metroRoleClass[rGraph] && a.cls != metroRoleClass[rGraphExtension] {
		// Another framework's, as Dagger's @Component(modules = ...).
		containerArgs = append(containerArgs, a.args["modules"].classes()...)
	}
	for _, k := range containerArgs {
		addContainer(m.class(k), "")
	}

	// Contributions to the graph's scopes.
	type contrib struct {
		cls *types.ClassSym
		ann *mAnn
	}
	var contribs []contrib
	replaced := map[string]bool{}
	for _, scope := range scopeClasses {
		for _, cc := range m.contributorsOf(scope) {
			for _, ca := range m.annsOf(cc) {
				switch ca.cls {
				case mContributesTo, mContributesBinding, mContributesIntoSet, mContributesIntoMap:
					if ca.args["scope"].class != scope {
						continue
					}
					for _, r := range ca.args["replaces"].classes() {
						replaced[r] = true
					}
					contribs = append(contribs, contrib{cc, ca})
					if o := m.findRole(m.annsOf(cc), rOrigin); o != nil && o.args["context"].str == providerOrigin {
						// A contribution provider, which replaces what the
						// contributions of its class do, as Metro's.
						var oas []*mAnn
						if oc := m.class(o.args["value"].class); oc != nil {
							oas = m.annsOf(oc)
						}
						for _, oa := range oas {
							switch oa.cls {
							case mContributesBinding, mContributesIntoSet, mContributesIntoMap:
								if oa.args["scope"].class == scope {
									for _, r := range oa.args["replaces"].classes() {
										replaced[r] = true
									}
								}
							}
						}
					}
				}
			}
		}
	}
	var supers []*types.ClassSym
	for _, ct := range contribs {
		origin := ""
		if a := m.findRole(m.annsOf(ct.cls), rOrigin); a != nil {
			origin = a.args["value"].class
		}
		if replaced[ct.cls.Name] || gr.excluded[ct.cls.Name] || origin != "" && (replaced[origin] || gr.excluded[origin]) {
			continue
		}
		switch ct.ann.cls {
		case mContributesTo:
			if m.isContainer(ct.cls) {
				addContainer(ct.cls, "")
				continue
			}
			if !slices.Contains(supers, ct.cls) && !cls.IsSubclassOf(ct.cls) {
				supers = append(supers, ct.cls)
			}
		default:
			if isSource(ct.cls) && m.usesProviderPath(ct.cls) {
				continue // its contribution providers'
			}
			if err := gr.contributedBinding(ct.cls, ct.ann); err != nil {
				gr.unsupported("%v", err)
				return false
			}
		}
	}
	for _, s := range supers {
		ts, ok := kotlinTypeSrc(s.This())
		if !ok || len(s.TypeParams) > 0 {
			gr.unsupported("kc can't implement contributed interface %s with type parameters, as Metro 1.6.0 doesn't compile them", s.DisplayName())
			return false
		}
		gr.supers = append(gr.supers, ts)
	}

	// The members of the graph and of the interfaces it implements.
	var accessors, optionals []*mMember
	var treeSeen []*mMember
	callbacks := false
	tree := append([]*types.ClassSym{cls}, supers...)
	for _, t := range tree {
		for _, mm := range m.inherited(t) {
			if slices.ContainsFunc(treeSeen, mm.same) {
				continue
			}
			treeSeen = append(treeSeen, mm)
			switch {
			case find(mm.anns, mOnGraphInit) != nil || find(mm.anns, mOnGraphClose) != nil:
				callbacks = true
				switch {
				case mm.suspend:
					gr.errorf("suspend provider support is disabled. Enable the `enable-suspend-providers` compiler option or set `metro.enableSuspendProviders` to true.")
				case mm.ret.K != types.Unit:
					gr.errorf("lifecycle callbacks must return Unit.")
				case find(mm.anns, mOnGraphInit) != nil:
					gr.onInit = append(gr.onInit, mm)
				default:
					gr.onClose = append(gr.onClose, mm)
				}
			case m.findRole(mm.anns, rOptionalBinding) != nil:
				switch {
				case mm.abstract:
					gr.errorf("@OptionalBinding accessors must have a default body.")
				case !cls.Interface && mm.owner == cls && !gr.open(mm):
					gr.errorf("@OptionalBinding accessors must be open or abstract.")
				default:
					optionals = append(optionals, mm)
				}
			case gr.closeable && mm.abstract && mm.name == "close" && !mm.prop && mm.recv == nil && len(mm.params) == 0:
				// AutoCloseable's, which Impl implements.
			case mm.generic && (m.findRole(mm.anns, rProvides) != nil || m.findRole(mm.anns, rBinds) != nil):
				// Of a generic supertype, which Metro doesn't bind: a
				// request finds no binding, as Metro's.
				if mm.abstract && m.findRole(mm.anns, rBinds) != nil {
					gr.bindsOverride(mm)
				}
			case m.findRole(mm.anns, rProvides) != nil:
				gr.provides(mm, "this")
			case m.findRole(mm.anns, rBinds) != nil:
				gr.binds(mm, true)
			case m.findRole(mm.anns, rMultibinds) != nil:
				gr.multibinds(mm)
				if mm.abstract {
					accessors = append(accessors, mm)
				}
			case mm.abstract:
				accessors = append(accessors, mm)
			}
		}
	}
	// The @Provides of the graph's companion blocks, static ones.
	for _, mm := range m.declared(cls) {
		if mm.static && m.findRole(mm.anns, rProvides) != nil {
			gr.provides(mm, metroClassName(cls))
		}
	}
	if callbacks && !gr.closeable {
		gr.errorf("'%s' has lifecycle callbacks, so it must implement CloseableGraph or SuspendCloseableGraph.", cls.DisplayName())
	}
	// Binding containers, and those they include.
	for i := 0; i < len(containers); i++ {
		k := containers[i]
		for _, inc := range m.findRole(m.annsOf(k), rBindingContainer).argClasses("includes") {
			addContainer(m.class(inc), "")
		}
		if o := m.findRole(m.annsOf(k), rOrigin); o != nil && o.args["context"].str == providerOrigin {
			// A contribution provider's bindings are its class's
			// contributions, with their priorities.
			gr.contributor = m.class(o.args["value"].class)
		}
		gr.container(k)
		gr.contributor = nil
	}
	gr.addDynamic()
	gr.factory, gr.create, gr.accessors, gr.optionals = factory, create, accessors, optionals
	return !gr.failed
}

// addDynamic adds the bindings of a dynamic graph's containers, each of
// which replaces the graph's bindings of its key.
func (gr *mGraph) addDynamic() {
	var params []string
	for i, k := range gr.dynamic {
		field := gr.name('d', i)
		params = append(params, fmt.Sprintf("private val %s: %s", field, metroClassName(k)))
		before := map[string]int{}
		for key, bs := range gr.bindings {
			before[key] = len(bs)
		}
		gr.containers[k] = field
		gr.container(k)
		for key, bs := range gr.bindings {
			if n := before[key]; n > 0 && len(bs) > n {
				gr.bindings[key] = bs[n:]
			}
		}
	}
	gr.ctorParams = append(params, gr.ctorParams...)
}

// resolveAccessors implements the graph's abstract members.
func (gr *mGraph) resolveAccessors() bool {
	for _, mm := range gr.accessors {
		gr.accessor(mm, false)
	}
	for _, mm := range gr.optionals {
		gr.accessor(mm, true)
	}
	gr.lifecycle()
	return !gr.failed
}

// open reports whether the graph's member mm, declared in its class, is
// open, as an @OptionalBinding accessor of an abstract class must be.
func (gr *mGraph) open(mm *mMember) bool {
	d, ok := gr.g.Decl.(*syntax.ClassDecl)
	if !ok {
		return true
	}
	for _, md := range d.Members {
		switch md := md.(type) {
		case *syntax.FunDecl:
			if !mm.prop && md.Name == mm.name && md.Sym != nil && len(md.Sym.Params) == len(mm.params) {
				return md.Open || md.Override
			}
		case *syntax.PropDecl:
			if mm.prop && md.Name == mm.name && md.Sym != nil {
				return md.Open || md.Override
			}
		}
	}
	return true
}

// lifecycle writes what Impl does for the graph's lifecycle, as Metro's
// generated code: an extension of a closeable graph checks that its
// parent is open first; once the class's properties are initialized, a
// graph calls its @OnGraphInit functions, with their parameters
// injected, and then a closeable extension of a closeable graph
// registers with it, which closes it first when it closes. A closeable
// graph's close() acts once: it closes its extensions and calls its
// @OnGraphClose functions, each of which may fail without stopping the
// others, and then throws the first failure; an extension then stops
// being tracked by its parent.
func (gr *mGraph) lifecycle() {
	src := &gr.lifecycleSrc
	parent := ""
	if gr.parent != nil && gr.parent.closeable {
		parent = gr.parent.name('L', 0)
		src.first = "init { " + parent + ".checkOpen() }"
	}
	state := gr.name('L', 0)
	calls := func(ms []*mMember) []string {
		var out []string
		for _, mm := range ms {
			var deps []*mReq
			var args []string
			for i, p := range mm.params {
				var pa []*mAnn
				if i < len(mm.paramAnns) {
					pa = mm.paramAnns[i]
				}
				r, ok := gr.request(p.Type, gr.m.qualifier(pa))
				if !ok {
					gr.unsupported("kc can't name the type %s of %s's parameter %s", p.Type, mm.name, p.Name)
					return nil
				}
				r.name = p.Name
				r.optional = gr.m.optionalDep(i < len(mm.defaults) && mm.defaults[i], pa)
				x := gr.expr(r, mm.owner.DisplayName()+"."+mm.name)
				if x == "" && !r.optional {
					return nil
				}
				deps, args = append(deps, r), append(args, x)
			}
			out = append(out, backtick(mm.name)+"("+namedArgs(deps, args, isSource(mm.owner) || mm.owner.KotlinName != "")+")")
		}
		return out
	}
	init := calls(gr.onInit)
	if gr.closeable && parent != "" {
		init = append(init, parent+".addCloseableChild(this, "+state+")")
	}
	if len(init) > 0 {
		src.init = "init {\n" + strings.Join(init, "\n") + "\n}"
	}
	if !gr.closeable {
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "private val %s: %s = %s()\n", state, mLifecycleState, mLifecycleState)
	fmt.Fprintf(&b, "override fun close() {\nif (%s.markClosed()) {\n", state)
	if parent != "" {
		b.WriteString("try {\n")
	}
	fmt.Fprintf(&b, "%s.closeChildren()\n", state)
	for _, c := range calls(gr.onClose) {
		fmt.Fprintf(&b, "try { %s } catch (`$e`: kotlin.Throwable) { %s.recordCloseFailure(`$e`) }\n", c, state)
	}
	if parent != "" {
		fmt.Fprintf(&b, "} finally { %s.removeChild(%s) }\n", parent, state)
	}
	fmt.Fprintf(&b, "%s.throwCloseFailure()\n}\n}", state)
	src.close = b.String()
}

func (a *mAnn) argClasses(name string) []string {
	if a == nil {
		return nil
	}
	return a.args[name].classes()
}

// includeAccessors binds what the members of an included graph or
// interface return, from the instance in field.
func (gr *mGraph) includeAccessors(t types.Type, field string) {
	inc := t.C
	for _, mm := range gr.m.inheritedAs(t) {
		if len(mm.params) > 0 || mm.recv != nil || mm.ret.K == types.Unit || !mm.abstract {
			continue
		}
		k, ok := keyOf(mm.ret, gr.m.qualifier(mm.anns))
		if !ok {
			continue
		}
		get := field + "." + backtick(mm.name)
		if !mm.prop {
			get += "()"
		}
		gr.add(&mBinding{key: k, t: mm.ret, what: inc.DisplayName() + "." + mm.name, expr: func([]string) string { return get }})
	}
}

func backtick(name string) string { return "`" + name + "`" }

// contributorsOf returns the classes that contribute to a scope: the
// program's, and those that the class path's hints name.
func (m *metroAnalysis) contributorsOf(scope string) []*types.ClassSym {
	var out []*types.ClassSym
	for _, c := range m.checkers {
		for _, d := range c.classes {
			if d.Sym == nil || d.Sym.Local || d.Sym.Anonymous {
				continue
			}
			for _, a := range m.annsOf(d.Sym) {
				switch a.cls {
				case mContributesTo, mContributesBinding, mContributesIntoSet, mContributesIntoMap:
					if a.args["scope"].class == scope && !slices.Contains(out, d.Sym) {
						out = append(out, d.Sym)
					}
				}
			}
		}
	}
	sc := m.class(scope)
	cp := m.u.ext.cp
	if sc == nil || cp == nil {
		return out
	}
	hint := strings.ReplaceAll(fqName(sc), ".", "_")
	for _, name := range cp.Package("metro/hints") {
		info, err := cp.Load(name)
		if err != nil {
			continue
		}
		for _, mt := range info.Methods {
			if mt.Name != hint || !strings.HasPrefix(mt.Desc, "(L") || !strings.HasSuffix(mt.Desc, ";)V") {
				continue
			}
			cn := mt.Desc[2 : len(mt.Desc)-3]
			if m.u.sourceClass(cn) != nil {
				continue // the program's, from an earlier compilation
			}
			if cls := m.u.ext.class(cn); cls != nil && !slices.Contains(out, cls) {
				out = append(out, cls)
			}
		}
	}
	return out
}

// contributedBinding adds the bindings of a contributing class's
// @ContributesBinding, @ContributesIntoSet or @ContributesIntoMap a.
func (gr *mGraph) contributedBinding(cls *types.ClassSym, a *mAnn) error {
	m := gr.m
	scope := a.args["scope"].class
	if !isSource(cls) {
		// Its nested contribution interfaces' @Binds functions.
		cf := m.classfile(cls.Name)
		if cf == nil {
			return fmt.Errorf("kc can't read contributing class %s", cls.DisplayName())
		}
		found := false
		for _, n := range cf.Nested {
			nc := m.class(n)
			if nc == nil {
				continue
			}
			ca := find(m.annsOf(nc), mContribution)
			if ca == nil || ca.args["scope"].class != scope {
				continue
			}
			if _, done := gr.containers[nc]; done {
				continue
			}
			found = true
			gr.containers[nc] = ""
			gr.contributor = cls
			gr.container(nc)
			gr.contributor = nil
		}
		if !found && find(m.annsOf(cls), mContributesBinding) == a {
			return fmt.Errorf("kc can't find the contribution of %s to its scope: its class files have no MetroContribution interface", cls.DisplayName())
		}
		return nil
	}
	anns := m.annsOf(cls)
	bound, err := m.boundType(cls, a)
	if err != nil {
		return err
	}
	q := m.qualifier(anns)
	if cls.Object {
		return fmt.Errorf("kc doesn't support contributing objects (%s)", cls.DisplayName())
	}
	if len(cls.TypeParams) > 0 {
		// A derived binding, as the @Binds function of its hint, which
		// genericContribution allows only as a binding.
		if a.cls != mContributesBinding || !m.derivedBindings {
			gr.failed = true // genericContribution reported it
			return nil
		}
		var qa []*mAnn
		if x := m.qualifierAnn(anns); x != nil {
			qa = append(qa, x)
		}
		inst := &types.VarSym{Name: "instance", Type: cls.This()}
		gr.template(mDerived{mm: &mMember{name: "bindsAs" + strings.ReplaceAll(strings.ReplaceAll(bound.C.DisplayName(), ".", ""), "`", ""), owner: cls, ret: bound, params: []*types.VarSym{inst}, anns: qa, typeParams: cls.TypeParams}, binds: true})
		return nil
	}
	dep, ok := gr.request(cls.This(), "")
	if !ok {
		return fmt.Errorf("kc can't name %s", cls.DisplayName())
	}
	prio := m.contributionPriority(a)
	alias := func(key string) *mBinding {
		return &mBinding{key: key, t: bound, what: cls.DisplayName() + " as " + bound.String(), deps: []*mReq{dep},
			expr: func(args []string) string { return args[0] }, priority: prio, from: cls.Name}
	}
	switch a.cls {
	case mContributesBinding:
		k, ok := keyOf(bound, q)
		if !ok {
			return fmt.Errorf("kc can't name %s", bound)
		}
		gr.add(alias(k))
	case mContributesIntoSet:
		st := gr.setOf(bound)
		mu := gr.multi(st, q)
		gr.addElem(mu, &mElem{b: alias("")})
	case mContributesIntoMap:
		key := m.mapKeyAnn(anns)
		if key == nil {
			return fmt.Errorf("@ContributesIntoMap needs a map key annotation on %s", cls.DisplayName())
		}
		return gr.mapElem(m.implicitKey(key, cls), bound, q, alias(""))
	}
	return nil
}

// contributionPriority returns the priority of @ContributesBinding a, as
// Metro reads it: its Int priority, or with Anvil interop Anvil's rank.
// Anvil's deprecated priority, an enum, Metro ignores.
func (m *metroAnalysis) contributionPriority(a *mAnn) int64 {
	if p, ok := a.args["priority"]; ok && p.isInt() {
		return p.num
	}
	if r, ok := a.args["rank"]; ok && r.isInt() && m.anvilInterop {
		return r.num
	}
	return math.MinInt32
}

// contributedPriority returns the priority of the @ContributesBinding of
// class cls that binds key.
func (m *metroAnalysis) contributedPriority(cls *types.ClassSym, key string) int64 {
	anns := m.annsOf(cls)
	for _, a := range anns {
		if a.cls != mContributesBinding {
			continue
		}
		if t, err := m.boundType(cls, a); err == nil {
			if k, ok := keyOf(t, m.qualifier(anns)); ok && k == key {
				return m.contributionPriority(a)
			}
		}
	}
	return math.MinInt32
}

func (gr *mGraph) setOf(t types.Type) types.Type {
	set := gr.c.u.ext.kclass("kotlin/collections/Set")
	return types.GenericType(set, []types.Arg{{V: types.Inv, T: t}})
}

// mapElem adds an entry to the map multibinding of values of type v,
// with qualifier q, under the key of map key annotation key.
func (gr *mGraph) mapElem(key *mAnn, v types.Type, q string, b *mBinding) error {
	m := gr.m
	val, ok := key.args["value"]
	if !ok {
		for _, x := range key.args {
			val = x
		}
	}
	keyCls := m.class(key.cls)
	if keyCls == nil {
		return fmt.Errorf("unknown map key %s", key.cls)
	}
	keyCls.Ensure()
	var kt types.Type
	if ps := keyCls.AnnotationParams; len(ps) == 1 {
		kt = ps[0].Type
	} else if kp := keyCls.KProps; len(kp) == 1 {
		for _, p := range kp {
			kt = p.Getter.Ret
		}
	} else if ms := keyCls.Methods; len(ms) >= 1 {
		for _, fs := range ms {
			for _, f := range fs {
				if f.Abstract && len(f.Params) == 0 {
					kt = f.Ret
				}
			}
		}
	}
	if kt.K == types.Invalid {
		return fmt.Errorf("kc can't read the key type of map key %s", keyCls.DisplayName())
	}
	kt = kt.NonNull() // a Java annotation's is a platform type
	src, err := m.kotlinValSrc(val)
	if err != nil {
		return err
	}
	if val.tag == 'c' && isClassType(kt) {
		if m.kclassInterop {
			kt = gr.kclassOf(kt) // as Metro's keys, which convert back
		} else {
			src += ".java" // a Java annotation's key, as Dagger's @ClassKey
		}
	}
	mapCls := gr.c.u.ext.kclass("kotlin/collections/Map")
	mt := types.GenericType(mapCls, []types.Arg{{V: types.Inv, T: kt}, {V: types.Inv, T: v}})
	if _, ok := keyOf(mt, q); !ok {
		return fmt.Errorf("kc can't name %s", mt)
	}
	mu := gr.multi(mt, q)
	gr.addElem(mu, &mElem{b: b, mapKey: src, mapKeyID: val.key()})
	return nil
}

// multiKey returns the key a multibinding of type t is found by: maps
// by key class and value type, sets by element type.
func (gr *mGraph) multiKey(t types.Type, q string) string {
	s, _ := kotlinTypeSrc(t)
	if isMapType(t) {
		kt := t.A.List[0].T
		vt, _ := kotlinTypeSrc(t.A.List[1].T)
		kc := "?"
		if kt.K == types.Class {
			kc = kt.C.Name
			if gr.m.kclassInterop && isClassType(kt) {
				kc = "kotlin/reflect/KClass"
			}
		} else {
			kc, _ = kotlinTypeSrc(kt)
		}
		s = "Map<" + kc + "," + vt + ">"
	}
	if isSetType(t) {
		et, _ := kotlinTypeSrc(t.A.List[0].T)
		s = "Set<" + et + ">"
	}
	if q != "" {
		s += " @" + q
	}
	return s
}

// container adds the bindings of a binding container's members.
func (gr *mGraph) container(k *types.ClassSym) {
	m := gr.m
	k.Ensure()
	recv := ""
	switch {
	case gr.containers[k] != "":
		recv = gr.containers[k]
	case k.Object:
		recv = metroClassName(k)
	}
	var sub types.Subst
	if t, ok := gr.containerTypes[k]; ok {
		sub = classSubst(t)
	}
	for _, mm := range m.declared(k) {
		mm = mm.subst(sub)
		switch {
		case m.findRole(mm.anns, rBindsOptionalOf) != nil:
			gr.optionalBinding(mm)
		case mm.static && m.findRole(mm.anns, rProvides) != nil:
			gr.provides(mm, metroClassName(k)) // a Java class's, or of a companion block
		case mm.static:
		case m.findRole(mm.anns, rProvides) != nil:
			r := recv
			if r == "" {
				if k.Interface || k.Abstract {
					what := "an abstract class"
					if k.Interface {
						what = "an interface"
					}
					gr.errorf("abstract binding containers cannot contain @Provides callables ('%s' is %s). Either convert it to an object class or move these declarations to its companion object.", k.DisplayName(), what)
					return
				}
				r = gr.instance(k)
			}
			gr.provides(mm, r)
		case m.findRole(mm.anns, rBinds) != nil:
			gr.binds(mm, false)
		case m.findRole(mm.anns, rMultibinds) != nil:
			gr.multibinds(mm)
		}
	}
	if comp := k.Companion; comp != nil && !k.Object {
		for _, mm := range m.declared(comp) {
			if m.findRole(mm.anns, rProvides) != nil {
				gr.provides(mm, metroClassName(comp))
			}
		}
	}
}

// optionalBinding adds the binding of a @BindsOptionalOf member, which
// returns T: a java.util.Optional<T> of the binding of T, or an empty
// one if the graph has none.
func (gr *mGraph) optionalBinding(mm *mMember) {
	m := gr.m
	if !mm.abstract || len(mm.params) > 0 || mm.recv != nil || mm.ret.K == types.Unit {
		gr.errorf("@BindsOptionalOf %s must be an abstract function without parameters that returns a type", mm.name)
		return
	}
	opt := m.class("java/util/Optional")
	dep, ok := gr.request(mm.ret, m.qualifier(mm.anns))
	ts, ok2 := kotlinTypeSrc(dep.full)
	if opt == nil || !ok || !ok2 {
		gr.unsupported("kc can't name the type %s of @BindsOptionalOf %s", mm.ret, mm.name)
		return
	}
	dep.name, dep.optional = mm.name, true
	t := types.GenericType(opt, []types.Arg{{V: types.Inv, T: dep.full}})
	k, ok := keyOf(t, dep.q)
	if !ok {
		gr.unsupported("kc can't name the type %s of @BindsOptionalOf %s", mm.ret, mm.name)
		return
	}
	gr.add(&mBinding{key: k, t: t, what: "@BindsOptionalOf " + mm.owner.DisplayName() + "." + mm.name, deps: []*mReq{dep},
		expr: func(args []string) string {
			if args[0] == "" {
				return "java.util.Optional.empty<" + ts + ">()"
			}
			return "java.util.Optional.of<" + ts + ">(" + args[0] + ")"
		}})
}

// membersInjector returns the binding of a MembersInjector<T>, an object
// that injects the members of a T, or nil if r requests none.
func (gr *mGraph) membersInjector(r *mReq) *mBinding {
	t := r.t
	if r.q != "" || t.C.Name != mMembersInjector || t.A == nil || len(t.A.List) != 1 || t.A.List[0].T.K != types.Class {
		return nil
	}
	target := t.A.List[0].T
	ts, ok1 := kotlinTypeSrc(target)
	fs, ok2 := kotlinTypeSrc(t)
	if !ok1 || !ok2 {
		gr.unsupported("kc can't name %s", t)
		return nil
	}
	var stmts []string
	b := &mBinding{key: r.key, t: t, what: fs}
	b.prepare = func() bool {
		var ok bool
		stmts, ok = gr.memberInjections(target, "instance", target.C.DisplayName())
		return ok
	}
	b.expr = func([]string) string {
		return fmt.Sprintf("object : %s {\noverride fun injectMembers(instance: %s) {\n%s\n}\n}", fs, ts, strings.Join(stmts, "\n"))
	}
	return b
}

// instance returns the property of Impl that holds a binding container's
// instance, which Impl creates.
func (gr *mGraph) instance(k *types.ClassSym) string {
	if s, ok := gr.containers[k]; ok && s != "" {
		return s
	}
	name := gr.name('c', len(gr.containers))
	gr.containers[k] = name
	gr.fields = append(gr.fields, fmt.Sprintf("private val %s: %s = %s()", name, metroClassName(k), metroClassName(k)))
	return name
}

// provides adds the binding of a @Provides member, called on recv.
func (gr *mGraph) provides(mm *mMember, recv string) {
	if len(mm.typeParams) > 0 && mm.typeArgs == "" {
		gr.template(mDerived{mm: mm, recv: recv})
		return
	}
	b := gr.providesBinding(mm, recv)
	if b == nil {
		return
	}
	gr.scope(b, gr.m.scopesOf(mm.anns))
	gr.bind(b, mm.anns, b.t)
}

// providesBinding returns the binding of a @Provides member, which recv
// has, or nil after reporting why it can't.
func (gr *mGraph) providesBinding(mm *mMember, recv string) *mBinding {
	m := gr.m
	if len(mm.params) > 0 && mm.prop {
		gr.unsupported("kc can't call @Provides %s", mm.name)
		return nil
	}
	var deps []*mReq
	if mm.recv != nil {
		// An extension's receiver is its first dependency.
		r, ok := gr.request(*mm.recv, m.qualifier(mm.recvAnns))
		if !ok {
			gr.unsupported("kc can't name the type %s of %s's receiver", *mm.recv, mm.name)
			return nil
		}
		r.name = "<this>"
		deps = append(deps, r)
	}
	for i, p := range mm.params {
		var pa []*mAnn
		if i < len(mm.paramAnns) {
			pa = mm.paramAnns[i]
		}
		r, ok := gr.request(p.Type, m.qualifier(pa))
		if !ok {
			gr.unsupported("kc can't name the type %s of %s's parameter %s", p.Type, mm.name, p.Name)
			return nil
		}
		r.name = p.Name
		r.optional = m.optionalDep(i < len(mm.defaults) && mm.defaults[i], pa)
		deps = append(deps, r)
	}
	name := backtick(mm.name) + mm.typeArgs
	home := gr.impl
	if isSource(mm.owner) {
		m.usePrivate(mm.owner, mm.decl, 1)
	}
	call := func(args []string) string {
		if mm.via != "" {
			// A private one of the class path: its factory's static,
			// which takes the container and the receiver first.
			var pos []string
			if mm.viaInstance {
				inst := recv
				if recv == "this" {
					inst = "this@" + home
				}
				pos = append(pos, inst)
			}
			rest := deps
			if mm.recv != nil {
				pos, args, rest = append(pos, args[0]), args[1:], deps[1:]
			}
			if named := namedArgs(rest[len(rest)-len(args):], args, true); named != "" {
				pos = append(pos, named)
			}
			return hiddenCall(mm.via + "(" + strings.Join(pos, ", ") + ")")
		}
		target := name
		if mm.recv != nil {
			// Called on its receiver, with the container in scope.
			target = "(" + args[0] + ")." + name
			args = args[1:]
		} else if recv != "this" {
			target = recv + "." + name
		} else {
			// Also from an extension's class, which may call it.
			target = "this@" + home + "." + name
		}
		x := target
		if !mm.prop {
			x += "(" + namedArgs(deps[len(deps)-len(args):], args, isSource(mm.owner) || mm.owner.KotlinName != "") + ")"
		}
		if mm.recv != nil && recv != "this" {
			x = "kotlin.with(" + recv + ") { " + x + " }"
		}
		return x
	}
	ret := mm.ret
	if ret.P {
		ret = ret.NonNull() // a Java method's, as Metro
	}
	return &mBinding{t: ret, what: "@Provides " + mm.owner.DisplayName() + "." + mm.name, deps: deps, expr: call}
}

// namedArgs writes the arguments of a call: by name where an optional
// parameter has no binding, as Kotlin's default value then applies.
func namedArgs(deps []*mReq, args []string, kotlin bool) string {
	skip := false
	for _, a := range args {
		skip = skip || a == ""
	}
	var out []string
	for i, a := range args {
		switch {
		case a == "":
		case skip && kotlin:
			out = append(out, backtick(deps[i].name)+" = "+a)
		default:
			out = append(out, a)
		}
	}
	return strings.Join(out, ", ")
}

// scope makes a binding scoped if it has a scope annotation.
func (gr *mGraph) scope(b *mBinding, scopes []string) {
	if len(scopes) == 0 {
		return
	}
	b.scoped, b.scope = true, scopes[0]
	if !gr.scopes[b.scope] {
		gr.errorf("[Metro/IncompatiblyScopedBindings] %s is scoped (%s), but graph %s doesn't have that scope", b.what, b.scope, gr.g.DisplayName())
	}
}

// bind adds a binding of type t declared with annotations anns: as the
// key of t and its qualifier, or into a multibinding.
func (gr *mGraph) bind(b *mBinding, anns []*mAnn, t types.Type) {
	m := gr.m
	q := m.qualifier(anns)
	switch {
	case m.findRole(anns, rIntoSet) != nil:
		st := gr.setOf(t)
		mu := gr.multi(st, q)
		gr.addElem(mu, &mElem{b: b})
	case m.findRole(anns, rElementsIntoSet) != nil:
		if t.K != types.Class || t.A == nil || len(t.A.List) != 1 {
			gr.unsupported("kc can't read the element type of @ElementsIntoSet %s", b.what)
			return
		}
		st := gr.setOf(t.A.List[0].T)
		mu := gr.multi(st, q)
		gr.addElem(mu, &mElem{b: b, elements: true})
	case m.findRole(anns, rIntoMap) != nil:
		key := m.mapKeyAnn(anns)
		if key == nil {
			gr.errorf("@IntoMap %s needs a map key annotation", b.what)
			return
		}
		if err := gr.mapElem(key, t, q, b); err != nil {
			gr.unsupported("%v", err)
		}
	default:
		k, ok := keyOf(t, q)
		if !ok {
			gr.unsupported("kc can't name the type %s of %s", t, b.what)
			return
		}
		b.key = k
		gr.add(b)
	}
}

// binds adds the binding of a @Binds member: its parameter's or
// receiver's value as its type. An abstract one of the graph's is
// implemented by Impl.
func (gr *mGraph) binds(mm *mMember, inGraph bool) {
	if len(mm.typeParams) > 0 && mm.typeArgs == "" {
		gr.template(mDerived{mm: mm, binds: true})
		if inGraph && mm.abstract {
			gr.bindsOverride(mm)
		}
		return
	}
	b := gr.bindsBinding(mm)
	if b == nil {
		return
	}
	gr.scope(b, gr.m.scopesOf(mm.anns))
	gr.bind(b, mm.anns, mm.ret)
	if inGraph && mm.abstract {
		gr.bindsOverride(mm)
	}
}

// bindsBinding returns the binding of a @Binds member, or nil after
// reporting why it can't.
func (gr *mGraph) bindsBinding(mm *mMember) *mBinding {
	m := gr.m
	var from types.Type
	var fromAnns []*mAnn
	switch {
	case mm.recv != nil && len(mm.params) == 0:
		from, fromAnns = *mm.recv, mm.recvAnns
	case mm.recv == nil && len(mm.params) == 1:
		from = mm.params[0].Type
		if len(mm.paramAnns) > 0 {
			fromAnns = mm.paramAnns[0]
		}
	default:
		gr.errorf("@Binds %s must have one parameter or a receiver", mm.name)
		return nil
	}
	dep, ok := gr.request(from, m.qualifier(fromAnns))
	if !ok {
		gr.unsupported("kc can't name the type %s of @Binds %s", from, mm.name)
		return nil
	}
	return &mBinding{t: mm.ret, what: "@Binds " + mm.owner.DisplayName() + "." + mm.name, deps: []*mReq{dep}, expr: func(args []string) string { return args[0] }}
}

// bindsOverride implements an abstract @Binds member of the graph, which
// returns its parameter or receiver.
func (gr *mGraph) bindsOverride(mm *mMember) {
	var from types.Type
	switch {
	case mm.recv != nil && len(mm.params) == 0:
		from = *mm.recv
	case mm.recv == nil && len(mm.params) == 1:
		from = mm.params[0].Type
	default:
		gr.errorf("@Binds %s must have one parameter or a receiver", mm.name)
		return
	}
	ret, ok1 := kotlinTypeSrc(mm.ret)
	ft, ok2 := kotlinTypeSrc(from)
	if !ok1 || !ok2 {
		gr.unsupported("kc can't implement @Binds %s", mm.name)
		return
	}
	tps, ok := typeParamsSrc(mm.typeParams)
	if !ok {
		gr.unsupported("kc can't implement @Binds %s", mm.name)
		return
	}
	switch {
	case mm.prop:
		gr.overrides = append(gr.overrides, fmt.Sprintf("override val %s%s.%s: %s get() = this", tps, ft, backtick(mm.name), ret))
	case mm.recv != nil:
		gr.overrides = append(gr.overrides, fmt.Sprintf("override fun %s%s.%s(): %s = this", tps, ft, backtick(mm.name), ret))
	default:
		p := backtick(mm.params[0].Name)
		gr.overrides = append(gr.overrides, fmt.Sprintf("override fun %s%s(%s: %s): %s = %s", tps, backtick(mm.name), p, ft, ret, p))
	}
}

// typeParamsSrc writes the declarations of a function's type parameters,
// with a space after them, or "" for none.
func typeParamsSrc(tps []*types.TypeParamSym) (string, bool) {
	if len(tps) == 0 {
		return "", true
	}
	var out []string
	for _, tp := range tps {
		d := tp.Name
		if tp.Reified {
			d = "reified " + d
		}
		switch len(tp.Bounds) {
		case 0:
		case 1:
			b, ok := kotlinTypeSrc(tp.Bounds[0])
			if !ok {
				return "", false
			}
			d += " : " + b
		default:
			return "", false
		}
		out = append(out, d)
	}
	return "<" + strings.Join(out, ", ") + "> ", true
}

// mDerived is a @Provides or @Binds function with type parameters, a
// derived binding's template, which recv has.
type mDerived struct {
	mm    *mMember
	recv  string
	binds bool
	owner *mGraph
}

// metroDerivedDepth is how deep Metro derives bindings from bindings
// derived for their dependencies.
const metroDerivedDepth = 64

// template adds a derived binding's template.
func (gr *mGraph) template(d mDerived) {
	// Also while derived bindings are disabled, which derivedSite
	// reports, so that requests don't report them missing too.
	m := gr.m
	if m.intoMultibinding(d.mm.anns) {
		// Metro derives no multibindings: derivedSite reported a
		// program's function, and the graph adds nothing more.
		gr.failed = true
		if !isSource(d.mm.owner) {
			gr.unsupported("kc can't derive multibindings from %s, which has type parameters", d.mm.name)
		}
		return
	}
	d.owner = gr
	gr.derived = append(gr.derived, d)
}

// derivedBinding returns the binding that a template of the graph or of
// its ancestors derives for a request: that of the template whose type
// matches the request's, binding its type parameters, or of the most
// specific of several; or nil if none matches.
func (gr *mGraph) derivedBinding(r *mReq) *mBinding {
	type match struct {
		d mDerived
		s types.Subst
	}
	var ms []match
	for g := gr; g != nil && len(ms) == 0; g = g.parent {
		for _, d := range g.derived {
			if gr.m.qualifier(d.mm.anns) != r.q {
				continue
			}
			s := types.Subst{}
			if derivedMatch(d.mm.ret, r.t, d.mm.typeParams, s) && gr.derivedBounds(d.mm.typeParams, s) {
				ms = append(ms, match{d, s})
			}
		}
	}
	if len(ms) == 0 {
		return nil
	}
	pick := ms[0]
	if len(ms) > 1 {
		// The most specific: one whose type no other's is more specific
		// than, matching it but not matched by it.
		var best []match
		for _, a := range ms {
			general := false
			for _, b := range ms {
				if a.d.mm != b.d.mm && derivedMatch(a.d.mm.ret, b.d.mm.ret, a.d.mm.typeParams, types.Subst{}) && !derivedMatch(b.d.mm.ret, a.d.mm.ret, b.d.mm.typeParams, types.Subst{}) {
					general = true
				}
			}
			if !general {
				best = append(best, a)
			}
		}
		if len(best) != 1 {
			var names []string
			for _, a := range ms {
				names = append(names, "`"+a.d.mm.owner.DisplayName()+"."+a.d.mm.name+"`")
			}
			list := strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
			pos := gr.pos
			if d, ok := gr.g.Decl.(*syntax.ClassDecl); ok && gr.m.checkerOf[gr.g] == gr.c {
				pos = d.NameP
			}
			gr.failed = true
			gr.m.errorf(gr.c, pos, "", "[Metro/AmbiguousDerivedBinding] `%s` matches the generic providers %s. None of them is more specific than all the others. Add an exact binding for `%s`, or make one provider's return type more specific.", r.t, list, r.t)
			return nil
		}
		pick = best[0]
	}
	if r.depth >= metroDerivedDepth {
		gr.errorf("derived bindings for %s nest deeper than %d", r.key, metroDerivedDepth)
		return nil
	}
	mm := pick.d.mm.subst(pick.s)
	var args []string
	for _, tp := range pick.d.mm.typeParams {
		ts, ok := kotlinTypeSrc(pick.s[tp].T)
		if !ok {
			gr.unsupported("kc can't name the type argument %s of %s", pick.s[tp].T, mm.name)
			return nil
		}
		args = append(args, ts)
	}
	mm.typeArgs = "<" + strings.Join(args, ", ") + ">"
	mm.generic = false
	owner := pick.d.owner
	var b *mBinding
	if pick.d.binds {
		b = owner.bindsBinding(mm)
	} else {
		b = owner.providesBinding(mm, pick.d.recv)
	}
	if b == nil {
		return nil
	}
	for _, dep := range b.deps {
		dep.depth = r.depth + 1
	}
	b.key = r.key
	b.owner = owner
	owner.scope(b, gr.m.scopesOf(mm.anns))
	return b
}

// derivedMatch reports whether type t, a request's, matches type p, a
// template's, whose type parameters tps it binds in s.
func derivedMatch(p, t types.Type, tps []*types.TypeParamSym, s types.Subst) bool {
	if p.K == types.TypeParam && slices.Contains(tps, p.Param()) {
		tp := p.Param()
		v := t
		if p.N {
			if !t.N {
				return false // T? matches only a nullable type
			}
			v = t.NonNull()
		} else if t.N && (p.D || nonNullBound(tp)) {
			return false
		}
		if a, ok := s[tp]; ok {
			return sameType(a.T, v)
		}
		s[tp] = types.Arg{V: types.Inv, T: v}
		return true
	}
	if p.K != t.K || p.N != t.N {
		return false
	}
	if p.K != types.Class {
		return sameType(p, t)
	}
	if p.C != t.C || (p.A == nil) != (t.A == nil) {
		return false
	}
	if p.A == nil {
		return true
	}
	if len(p.A.List) != len(t.A.List) {
		return false
	}
	for i, pa := range p.A.List {
		ta := t.A.List[i]
		if pa.V != ta.V || !derivedMatch(pa.T, ta.T, tps, s) {
			return false
		}
	}
	return true
}

// nonNullBound reports whether a type parameter's bounds exclude null.
func nonNullBound(tp *types.TypeParamSym) bool {
	return slices.ContainsFunc(tp.Bounds, func(b types.Type) bool { return !b.N && !b.P })
}

// derivedBounds reports whether the type arguments s binds satisfy their
// parameters' bounds, which may mention the parameters.
func (gr *mGraph) derivedBounds(tps []*types.TypeParamSym, s types.Subst) bool {
	for _, tp := range tps {
		a, ok := s[tp]
		if !ok {
			return false // not in the template's type: nothing infers it
		}
		for _, b := range tp.Bounds {
			if !gr.c.subtype(a.T, s.ApplyExact(b)) {
				return false
			}
		}
	}
	return true
}

// sameType reports whether two types are the same as keys.
func sameType(a, b types.Type) bool {
	ka, ok1 := kotlinTypeSrc(a)
	kb, ok2 := kotlinTypeSrc(b)
	return ok1 && ok2 && ka == kb
}

// multibinds declares a multibinding.
func (gr *mGraph) multibinds(mm *mMember) {
	r, ok := gr.request(mm.ret, gr.m.qualifier(mm.anns))
	if !ok || !isMapType(r.t) && !isSetType(r.t) {
		gr.errorf("@Multibinds %s must return a Set or a Map", mm.name)
		return
	}
	mu := gr.multi(r.t, r.q)
	mu.declared = true
}

// accessor implements an abstract member of the graph: a property or a
// function that returns a binding, or a function that injects the members
// of its parameter.
func (gr *mGraph) accessor(mm *mMember, optional bool) {
	m := gr.m
	if len(mm.params) == 1 && mm.ret.K == types.Unit && !mm.prop && mm.recv == nil {
		gr.injector(mm)
		return
	}
	if len(mm.params) > 0 && mm.recv == nil && mm.ret.K == types.Class && m.findRole(m.annsOf(mm.ret.C), rGraphExtension) != nil {
		gr.extensionCreator(mm)
		return
	}
	switch {
	case len(mm.params) > 0 && mm.ret.K == types.Unit:
		gr.errorf("inject functions must have exactly one parameter.")
		return
	case len(mm.params) > 0:
		gr.errorf("inject functions must not return anything other than Unit.")
		return
	case mm.ret.K == types.Unit:
		gr.errorf("graph accessor members must have a return type and cannot be Unit.")
		return
	}
	// An extension's receiver, as Metro has it, plays no part.
	recv := ""
	if mm.recv != nil {
		rs, ok := kotlinTypeSrc(*mm.recv)
		if !ok {
			gr.unsupported("kc can't name the receiver type %s of graph member %s", *mm.recv, mm.name)
			return
		}
		recv = rs + "."
	}
	if mm.mutable {
		gr.errorf("graph accessor %s must be a val", mm.name)
		return
	}
	r, ok := gr.request(mm.ret, m.qualifier(mm.anns))
	ret, ok2 := kotlinTypeSrc(mm.ret)
	if !ok || !ok2 {
		gr.unsupported("kc can't name the type %s of graph member %s", mm.ret, mm.name)
		return
	}
	r.name, r.optional = mm.name, optional
	x := gr.expr(r, mm.owner.DisplayName()+"."+mm.name)
	if x == "" {
		return
	}
	if mm.prop {
		gr.overrides = append(gr.overrides, fmt.Sprintf("override val %s%s: %s get() = %s", recv, backtick(mm.name), ret, x))
	} else {
		gr.overrides = append(gr.overrides, fmt.Sprintf("override fun %s%s(): %s = %s", recv, backtick(mm.name), ret, x))
	}
}

// extensionCreator implements a graph function that creates a graph
// extension from its parameters: the extension's contributed factory's.
func (gr *mGraph) extensionCreator(mm *mMember) {
	child := gr.extension(mm.ret.C)
	if child == nil {
		return
	}
	if child.create == nil || mm.owner != child.factory && !mm.owner.IsSubclassOf(child.factory) || !mm.same(child.create) {
		// Only the function of the extension's factory, which the graph
		// implements, itself or by a contribution, as Metro has it.
		gr.errorf("ad-hoc graph extension factories are not supported in Metro. Use `@GraphExtension.Factory` instead.")
		return
	}
	params, args := createParams(mm)
	ret, _ := kotlinTypeSrc(mm.ret)
	gr.overrides = append(gr.overrides, fmt.Sprintf("override fun %s(%s): %s = %s(%s)", backtick(mm.name), params, ret, child.impl, args))
}

// injector implements a graph function that injects the members of its
// parameter.
func (gr *mGraph) injector(mm *mMember) {
	t := mm.params[0].Type
	ts, ok := kotlinTypeSrc(t)
	if !ok || t.K != types.Class {
		gr.unsupported("kc can't inject the members of %s", t)
		return
	}
	// The parameter's name, as an override with another would warn.
	target := backtick(mm.params[0].Name)
	stmts, ok := gr.memberInjections(t, target, mm.name)
	if !ok {
		return
	}
	gr.overrides = append(gr.overrides, fmt.Sprintf("override fun %s(%s: %s) {\n%s\n}", backtick(mm.name), target, ts, strings.Join(stmts, "\n")))
}

// memberInjections returns the statements that inject the @Inject
// properties and functions of the class of type t, and its
// superclasses', into x, with their types as t sees them.
func (gr *mGraph) memberInjections(t types.Type, x, what string) ([]string, bool) {
	m := gr.m
	cls := t.C
	var chain []*types.ClassSym
	for s := cls; s != nil && s.Name != "java/lang/Object"; s = s.Super {
		chain = append([]*types.ClassSym{s}, chain...)
	}
	var stmts []string
	for _, s := range chain {
		if !isSource(s) {
			more, ok := gr.classPathInjections(t, s, x)
			if !ok {
				return nil, false
			}
			stmts = append(stmts, more...)
			continue
		}
		c := m.checkerOf[s]
		sub := m.memberSubst(t, s)
		for _, md := range s.Decl.(*syntax.ClassDecl).Members {
			switch md := md.(type) {
			case *syntax.PropDecl:
				var own []syntax.Annotation
				for _, a := range md.Annotations {
					if !a.Accessor {
						own = append(own, a)
					}
				}
				as := c.fromSource(own, s)
				if m.findRole(as, rInject) == nil || md.Sym == nil {
					continue
				}
				r, ok := gr.request(sub.ApplyExact(md.Sym.Type), m.qualifier(as))
				if !ok {
					gr.unsupported("kc can't name the type %s of %s", md.Sym.Type, md.Name)
					return nil, false
				}
				v := gr.expr(r, s.DisplayName()+"."+md.Name)
				if v == "" {
					return nil, false
				}
				m.usePrivate(s, md, 2)
				stmts = append(stmts, fmt.Sprintf("%s.%s = %s", x, backtick(md.Name), v))
			case *syntax.FunDecl:
				var own []syntax.Annotation
				for _, a := range md.Annotations {
					if !a.Accessor {
						own = append(own, a)
					}
				}
				as := c.fromSource(own, s)
				if m.findRole(as, rInject) == nil || md.Sym == nil {
					continue
				}
				var args []string
				for i, p := range md.Sym.Params {
					r, ok := gr.request(sub.ApplyExact(p.Type), m.qualifier(c.fromSource(md.Params[i].Annotations, s)))
					if !ok {
						gr.unsupported("kc can't name the type %s of %s", p.Type, p.Name)
						return nil, false
					}
					v := gr.expr(r, s.DisplayName()+"."+md.Name)
					if v == "" {
						return nil, false
					}
					args = append(args, v)
				}
				m.usePrivate(s, md, 1)
				stmts = append(stmts, fmt.Sprintf("%s.%s(%s)", x, backtick(md.Name), strings.Join(args, ", ")))
			}
		}
	}
	return stmts, true
}

// classPathInjections returns the statements that inject the members
// that class s of the class path, a superclass of type t or its class,
// declares into x: its fields annotated @Inject, which kotlinc writes for
// a property's annotation, by their properties or as Java fields, and
// then its methods annotated @Inject. A field's qualifier may be on its
// property, whose annotations are a method's, getX$annotations.
func (gr *mGraph) classPathInjections(t types.Type, s *types.ClassSym, x string) ([]string, bool) {
	m := gr.m
	cf := m.classfile(s.Name)
	if cf == nil {
		return nil, true
	}
	s.Ensure()
	sub := m.memberSubst(t, s)
	const static, private, synthetic = 0x0008, 0x0002, 0x1000
	injected := func(as []*mAnn) bool { return m.findRole(as, rInject) != nil }
	// injector returns the static function of the members injector that
	// Metro wrote for s that injects a private member, named after it.
	injector := func(name string) (string, *types.FunSym) {
		icls := m.class(s.Name + "$MetroMembersInjector")
		if icls == nil || len(s.TypeParams) > 0 {
			return "", nil
		}
		via, f := m.factoryStatic(icls, "inject"+capitalize(name))
		if f == nil || len(f.Params) == 0 {
			return "", nil
		}
		return via, f
	}
	var stmts []string
	for _, f := range cf.Fields {
		as := convertAll(f.Annots)
		if f.Access&(static|synthetic) != 0 || !injected(as) {
			continue
		}
		var ft types.Type
		via := ""
		if f.Access&private != 0 && s.KProps[f.Name] == nil {
			var inj *types.FunSym
			if via, inj = injector(f.Name); inj == nil || len(inj.Params) != 2 {
				gr.unsupported("kc can't inject %s.%s, a private field, without the members injector that Metro writes", s.DisplayName(), f.Name)
				return nil, false
			}
			ft = inj.Params[1].Type
			for _, am := range cf.Methods {
				if am.Name == "get"+capitalize(f.Name)+"$annotations" {
					as = append(as, convertAll(am.Annots)...)
				}
			}
		} else if kp := s.KProps[f.Name]; kp != nil && kp.Getter != nil {
			if kp.Setter == nil {
				gr.unsupported("kc can't inject %s.%s, whose setter it can't call", s.DisplayName(), f.Name)
				return nil, false
			}
			ft = kp.Getter.Ret
			for _, am := range cf.Methods {
				if am.Name == kp.Getter.JVM()+"$annotations" {
					as = append(as, convertAll(am.Annots)...)
				}
			}
		} else if i := slices.IndexFunc(s.Props, func(v *types.VarSym) bool { return v.Name == f.Name }); i >= 0 && f.Access&private == 0 {
			ft = s.Props[i].Type
		} else {
			gr.unsupported("kc can't inject %s.%s, a field it can't set", s.DisplayName(), f.Name)
			return nil, false
		}
		r, ok := gr.request(sub.ApplyExact(ft), m.qualifier(as))
		if !ok {
			gr.unsupported("kc can't name the type %s of %s", ft, f.Name)
			return nil, false
		}
		v := gr.expr(r, s.DisplayName()+"."+f.Name)
		if v == "" {
			return nil, false
		}
		if via != "" {
			stmts = append(stmts, hiddenCall(fmt.Sprintf("%s(%s, %s)", via, x, v)))
			continue
		}
		stmts = append(stmts, fmt.Sprintf("%s.%s = %s", x, backtick(f.Name), v))
	}
	for _, am := range cf.Methods {
		if am.Name == "<init>" || am.Access&(static|synthetic) != 0 || strings.HasSuffix(am.Name, "$annotations") || !injected(convertAll(am.Annots)) {
			continue
		}
		var fn *types.FunSym
		for _, fs := range s.Methods {
			for _, f := range fs {
				if f.Owner == s && f.JVM() == am.Name && types.FunDesc(f) == am.Desc {
					fn = f
				}
			}
		}
		via := ""
		params := []*types.VarSym(nil)
		if fn == nil && am.Access&private != 0 {
			// A private one, which its injector calls.
			var inj *types.FunSym
			if via, inj = injector(am.Name); inj != nil {
				params = inj.Params[1:]
			}
		} else if fn != nil && !fn.Ext && !fn.Private && !fn.Protected {
			params = fn.Params
		}
		if params == nil && via == "" {
			gr.unsupported("kc can't call %s.%s to inject it", s.DisplayName(), am.Name)
			return nil, false
		}
		var args []string
		for i, p := range params {
			var pa []*mAnn
			if i < len(am.Params) {
				pa = convertAll(am.Params[i])
			}
			r, ok := gr.request(sub.ApplyExact(p.Type), m.qualifier(pa))
			if !ok {
				gr.unsupported("kc can't name the type %s of %s", p.Type, p.Name)
				return nil, false
			}
			v := gr.expr(r, s.DisplayName()+"."+am.Name)
			if v == "" {
				return nil, false
			}
			args = append(args, v)
		}
		if via != "" {
			stmts = append(stmts, hiddenCall(fmt.Sprintf("%s(%s)", via, strings.Join(append([]string{x}, args...), ", "))))
			continue
		}
		stmts = append(stmts, fmt.Sprintf("%s.%s(%s)", x, backtick(fn.Name), strings.Join(args, ", ")))
	}
	return stmts, true
}

// resolve returns the binding of a request's key, or nil.
func (gr *mGraph) resolve(r *mReq) *mBinding {
	m := gr.m
	if bs := gr.bindings[r.key]; len(bs) > 0 {
		if len(bs) > 1 {
			best := bs[0]
			tie := false
			for _, b := range bs[1:] {
				switch {
				case b.priority > best.priority:
					best, tie = b, false
				case b.priority == best.priority:
					tie = true
				}
			}
			if tie || slices.ContainsFunc(bs, func(b *mBinding) bool { return b.from == "" }) {
				var whats []string
				for _, b := range bs {
					whats = append(whats, b.what)
				}
				gr.errorf("[Metro/DuplicateBinding] multiple bindings for %s: %s", r.key, strings.Join(whats, ", "))
				return nil
			}
			return best
		}
		return bs[0]
	}
	if isMapType(r.t) || isSetType(r.t) {
		if mu := gr.inheritedMulti(gr.multiKey(r.t, r.q)); mu != nil {
			return gr.multiBinding(mu)
		}
	}
	if b := gr.implicit[r.key]; b != nil {
		return b
	}
	if b := gr.derivedBinding(r); b != nil || gr.failed {
		if b != nil {
			gr.implicit[r.key] = b
		}
		return b
	}
	for anc := gr.parent; anc != nil; anc = anc.parent {
		if len(anc.bindings[r.key]) > 0 {
			b := anc.resolve(r)
			if b != nil && !b.scoped && b.multi == nil && gr.needsBelow(b.deps, anc, map[string]bool{}) {
				// An unscoped binding whose dependencies only the graph,
				// or an extension between it and the ancestor, provides:
				// as Metro, the graph calls it with its own.
				cp := *b
				cp.owner, cp.fn = gr, ""
				gr.implicit[r.key] = &cp
				return &cp
			}
			return b
		}
	}
	if r.q != "" || r.t.K != types.Class || r.t.N {
		return nil
	}
	cls := r.t.C
	keep := func(b *mBinding) *mBinding {
		if b != nil {
			b.owner = gr
			gr.implicit[r.key] = b
		}
		return b
	}
	anns := m.annsOf(cls)
	if m.findRole(anns, rAssistedFactory) != nil {
		return keep(gr.assistedFactory(r, cls))
	}
	if b := gr.extensionBinding(r, cls); b != nil || gr.failed {
		return keep(b)
	}
	if b := gr.membersInjector(r); b != nil || gr.failed {
		return keep(b)
	}
	if scopes := m.scopesOf(anns); len(scopes) > 0 && !gr.scopes[scopes[0]] {
		for anc := gr.parent; anc != nil; anc = anc.parent {
			if anc.scopes[scopes[0]] {
				return anc.resolve(r)
			}
		}
	}
	if m.hiddenImpl(cls) {
		// generate-contribution-providers binds only what it contributes.
		return nil
	}
	ctor, pa, defs, assisted := m.ctorOf(cls)
	if ctor == nil {
		if cls.Object && m.findRole(anns, rInject) != nil {
			name := metroClassName(cls)
			return keep(&mBinding{key: r.key, t: r.t, what: cls.DisplayName(), expr: func([]string) string { return name }})
		}
		return nil
	}
	if assisted {
		gr.errorf("%s is injected with assisted parameters: request its @AssistedFactory instead", cls.DisplayName())
		return nil
	}
	if len(cls.TypeParams) > 0 && (r.t.A == nil || r.t.HasParams()) {
		gr.unsupported("kc can't inject generic class %s", cls.DisplayName())
		return nil
	}
	b, ok := gr.ctorBinding(r, cls, ctor, pa, defs, nil)
	if !ok {
		return nil
	}
	return keep(b)
}

// needsBelow reports whether requests deps, of a binding of ancestor
// anc, need a binding that the graph, or a graph between it and anc,
// declares, and anc and its ancestors don't: directly, or through the
// unscoped bindings and injected classes that anc would use.
func (gr *mGraph) needsBelow(deps []*mReq, anc *mGraph, seen map[string]bool) bool {
	m := gr.m
	for _, d := range deps {
		if d == nil || seen[d.key] {
			continue
		}
		seen[d.key] = true
		for g := gr; g != anc; g = g.parent {
			if len(g.bindings[d.key]) > 0 {
				return true
			}
		}
		bound := false
		for g := anc; g != nil && !bound; g = g.parent {
			for _, b := range g.bindings[d.key] {
				bound = true
				if !b.scoped && gr.needsBelow(b.deps, anc, seen) {
					return true
				}
			}
		}
		if bound || d.q != "" || d.t.K != types.Class || d.t.N {
			continue
		}
		cls := d.t.C
		anns := m.annsOf(cls)
		if len(m.scopesOf(anns)) > 0 || m.findRole(anns, rAssistedFactory) != nil {
			continue
		}
		ctor, pa, _, assisted := m.ctorOf(cls)
		if ctor == nil || assisted || len(cls.TypeParams) > 0 {
			continue
		}
		var cdeps []*mReq
		for i, p := range ctor.Params {
			var as []*mAnn
			if i < len(pa) {
				as = pa[i]
			}
			if r, ok := gr.request(p.Type, m.qualifier(as)); ok {
				cdeps = append(cdeps, r)
			}
		}
		if gr.needsBelow(cdeps, anc, seen) {
			return true
		}
	}
	return false
}

// inheritedMulti returns the multibinding of a key, with the elements
// that the graph's ancestors add to it, or nil.
func (gr *mGraph) inheritedMulti(key string) *mMulti {
	if gr.parent == nil {
		return gr.multis[key]
	}
	if prev := gr.multis["inherited "+key]; prev != nil {
		return prev
	}
	merged := &mMulti{key: key}
	found := false
	for g := gr; g != nil; g = g.parent {
		if mu := g.multis[key]; mu != nil {
			if !found {
				merged.t, merged.isMap = mu.t, mu.isMap
			}
			found = true
			merged.declared = merged.declared || mu.declared
			merged.elems = append(slices.Clone(mu.elems), merged.elems...)
		}
	}
	if !found {
		return nil
	}
	gr.multis["inherited "+key] = merged
	return merged
}

// ctorBinding returns the binding that calls an injected constructor.
// Assisted parameters, by their position, take the values of assisted.
func (gr *mGraph) ctorBinding(r *mReq, cls *types.ClassSym, ctor *types.FunSym, pa [][]*mAnn, defs []bool, assisted map[int]string) (*mBinding, bool) {
	m := gr.m
	if d, ok := ctor.Decl.(syntax.Decl); ok && isSource(cls) {
		m.usePrivate(cls, d, 1)
	}
	var deps []*mReq
	subst := func(t types.Type) types.Type {
		if r.t.A != nil && len(cls.TypeParams) > 0 {
			sub := types.Subst{}
			for i, tp := range cls.TypeParams {
				if i < len(r.t.A.List) {
					sub[tp] = r.t.A.List[i]
				}
			}
			return sub.ApplyIn(t)
		}
		return t
	}
	for i, p := range ctor.Params {
		var as []*mAnn
		if i < len(pa) {
			as = pa[i]
		}
		if _, ok := assisted[i]; ok {
			deps = append(deps, nil)
			continue
		}
		dr, ok := gr.request(subst(p.Type), m.qualifier(as))
		if !ok {
			gr.unsupported("kc can't name the type %s of %s's parameter %s", p.Type, cls.DisplayName(), p.Name)
			return nil, false
		}
		dr.name = p.Name
		dr.optional = m.optionalDep(i < len(defs) && defs[i], as)
		deps = append(deps, dr)
	}
	ts, ok := kotlinTypeSrc(r.t)
	if !ok {
		gr.unsupported("kc can't name %s", r.t)
		return nil, false
	}
	kotlin := isSource(cls) || cls.KotlinName != ""
	names := make([]string, len(ctor.Params))
	for i, p := range ctor.Params {
		names[i] = p.Name
	}
	b := &mBinding{key: r.key, t: r.t, what: cls.DisplayName(), from: cls.Name}
	b.deps = slices.DeleteFunc(slices.Clone(deps), func(d *mReq) bool { return d == nil })
	// The members it injects, resolved when its function is written, as
	// they may depend on the class itself.
	var inject []string
	b.prepare = func() bool {
		var ok bool
		inject, ok = gr.memberInjections(r.t, "it", cls.DisplayName())
		return ok
	}
	b.expr = func(args []string) string {
		all := make([]string, len(deps))
		fullDeps := make([]*mReq, len(deps))
		j := 0
		for i, d := range deps {
			if d == nil {
				all[i] = assisted[i]
				fullDeps[i] = &mReq{name: names[i]}
				continue
			}
			all[i] = args[j]
			fullDeps[i] = d
			j++
		}
		var x string
		if ctor.Owner != cls {
			// A private one of the class path: its factory's newInstance.
			via, _ := m.factoryStatic(m.class(cls.Name+"$MetroFactory"), "newInstance")
			x = hiddenCall(via + "(" + namedArgs(fullDeps, all, true) + ")")
		} else {
			x = ts + "(" + namedArgs(fullDeps, all, kotlin) + ")"
		}
		if len(inject) > 0 {
			x += ".also {\n" + strings.Join(inject, "\n") + "\n}"
		}
		return x
	}
	gr.scope(b, m.scopesOf(m.annsOf(cls)))
	return b, true
}

// assistedFactory returns the binding of an @AssistedFactory interface:
// an object whose function calls the assisted class's constructor.
func (gr *mGraph) assistedFactory(r *mReq, f *types.ClassSym) *mBinding {
	m := gr.m
	var sam *mMember
	for _, mm := range m.inheritedAs(r.t) {
		if mm.abstract {
			sam = mm
		}
	}
	if sam == nil || sam.prop || sam.ret.K != types.Class {
		gr.errorf("@AssistedFactory %s needs one abstract function", f.DisplayName())
		return nil
	}
	target := sam.ret.C
	ctor, pa, defs, assisted := m.ctorOf(target)
	if ctor == nil || !assisted && !slices.ContainsFunc(pa, func(as []*mAnn) bool { return m.findRole(as, rAssisted) != nil }) {
		gr.errorf("%s, which @AssistedFactory %s creates, has no @AssistedInject constructor", target.DisplayName(), f.DisplayName())
		return nil
	}
	// The object's function, whose parameters are named as the factory's,
	// calls its private $create, whose names can't hide what the
	// constructor's call names.
	var params, samParams, samNames []string
	samArgs := map[string]string{}
	for i, p := range sam.params {
		ts, ok := kotlinTypeSrc(p.Type)
		if !ok {
			gr.unsupported("kc can't name %s", p.Type)
			return nil
		}
		name := fmt.Sprintf("`$a%d`", i)
		params = append(params, name+": "+ts)
		samArgs[p.Name] = name
		samName := name
		if p.Name != "" {
			samName = backtick(p.Name)
		}
		samParams = append(samParams, samName+": "+ts)
		samNames = append(samNames, samName)
	}
	byPos := map[int]string{}
	for i, p := range ctor.Params {
		var as []*mAnn
		if i < len(pa) {
			as = pa[i]
		}
		if m.findRole(as, rAssisted) == nil {
			continue
		}
		arg, ok := samArgs[p.Name]
		if !ok {
			gr.errorf("@AssistedFactory %s has no parameter named %s for %s's assisted parameter", f.DisplayName(), p.Name, target.DisplayName())
			return nil
		}
		byPos[i] = arg
	}
	tr, _ := gr.request(sam.ret, "")
	inner, ok := gr.ctorBinding(tr, target, ctor, pa, defs, byPos)
	if !ok {
		return nil
	}
	if inner.scoped {
		gr.errorf("assisted-injected %s can't be scoped", target.DisplayName())
		return nil
	}
	fs, _ := kotlinTypeSrc(r.t)
	ret, _ := kotlinTypeSrc(sam.ret)
	samName := backtick(sam.name)
	return &mBinding{key: r.key, t: r.t, what: f.DisplayName(), deps: inner.deps, prepare: inner.prepare, expr: func(args []string) string {
		return fmt.Sprintf("object : %s {\noverride fun %s(%s): %s = `$create`(%s)\nprivate fun `$create`(%s): %s = %s\n}",
			fs, samName, strings.Join(samParams, ", "), ret, strings.Join(samNames, ", "), strings.Join(params, ", "), ret, inner.expr(args))
	}}
}

// multiBinding returns the binding of a multibinding, which collects
// its elements.
func (gr *mGraph) multiBinding(mu *mMulti) *mBinding {
	return &mBinding{key: mu.key, t: mu.t, what: "multibinding " + mu.key, multi: mu, owner: gr}
}

// expr returns the Kotlin expression of a request's value, writing the
// functions it calls, or "" after reporting why it can't.
func (gr *mGraph) expr(r *mReq, site string) string {
	b := gr.resolve(r)
	if b == nil {
		if gr.failed {
			return ""
		}
		if r.optional {
			return ""
		}
		gr.errorf("[Metro/MissingBinding] Cannot find an @Inject constructor or @Provides-annotated function/property for: %s\n    %s is requested at %s", r.key, r.key, site)
		return ""
	}
	if len(r.wrap) == 0 && len(r.vwrap) == 0 && slices.Contains(gr.stack, b) {
		var path []string
		for _, s := range gr.stack[slices.Index(gr.stack, b):] {
			path = append(path, s.what)
		}
		gr.errorf("[Metro/DependencyCycle] found a dependency cycle: %s -> %s", strings.Join(path, " -> "), b.what)
		return ""
	}
	fn := gr.fun(b, r.vwrap)
	if fn == "" {
		return ""
	}
	x := fn + "()"
	if b.multi != nil && b.multi.isMap && isMapType(r.t) && isClassType(r.t.A.List[0].T) && !isClassType(b.multi.t.A.List[0].T) {
		// enable-kclass-to-class-interop: a map keyed by KClass, as
		// Metro's, that the request keys by Class.
		if x = gr.javaKeys(b.multi, r, x); x == "" {
			return ""
		}
	}
	if len(r.wrap) == 0 {
		return x
	}
	return gr.wrapped(r, x)
}

// isClassType reports whether t is java.lang.Class.
func isClassType(t types.Type) bool {
	return t.K == types.Class && t.C.Name == "java/lang/Class" && t.A != nil && len(t.A.List) == 1
}

// kclassOf returns the KClass type of Class type t, with its argument.
func (gr *mGraph) kclassOf(t types.Type) types.Type {
	return types.GenericType(gr.c.u.ext.kclass("kotlin/reflect/KClass"), slices.Clone(t.A.List))
}

// javaKeys converts map x, of multibinding mu, keyed by KClass, to the
// map keyed by Class that request r asks for, as Metro's
// enable-kclass-to-class-interop.
func (gr *mGraph) javaKeys(mu *mMulti, r *mReq, x string) string {
	kt, ok1 := kotlinTypeSrc(mu.t.A.List[0].T)
	vt, ok2 := kotlinTypeSrc(mu.t.A.List[1].T)
	rt, ok3 := kotlinTypeSrc(r.t.A.List[0].T)
	if !ok1 || !ok2 || !ok3 {
		gr.unsupported("kc can't name %s", r.t)
		return ""
	}
	for i := len(r.vwrap) - 1; i >= 0; i-- {
		vt = wrapTypeSrc(r.vwrap[i], vt)
	}
	return fmt.Sprintf("%s.mapKeys<%s, %s, %s> { it.key.java }", x, kt, vt, rt)
}

// wrapped returns a call of the function that returns value x wrapped as
// request r asks.
func (gr *mGraph) wrapped(r *mReq, x string) string {
	key := fmt.Sprintf("%s|%s|%s", r.key, wrapsKey(r.wrap), wrapsKey(r.vwrap))
	if fn, ok := gr.wrappers[key]; ok {
		return fn + "()"
	}
	ts, ok := kotlinTypeSrc(r.full)
	if !ok {
		gr.unsupported("kc can't name %s", r.full)
		return ""
	}
	inner := x
	t := r.full
	var layers []mWrap
	for range r.wrap {
		layers = append(layers, gr.m.wrapperOf(t))
		t = t.A.List[len(t.A.List)-1].T
	}
	for i := len(layers) - 1; i >= 0; i-- {
		inner = wrapSrc(layers[i], inner, gr.innerType(r.full, i))
	}
	gr.nfun++
	fn := gr.name('w', gr.nfun)
	gr.wrappers[key] = fn
	gr.fields = append(gr.fields, fmt.Sprintf("private fun %s(): %s = %s", fn, ts, inner))
	return fn + "()"
}

// innerType returns the type that the i-th wrapper of t wraps.
func (gr *mGraph) innerType(t types.Type, i int) string {
	for range i + 1 {
		t = t.A.List[len(t.A.List)-1].T
	}
	s, _ := kotlinTypeSrc(t)
	return s
}

// wrapSrc writes value x, of type t, wrapped by wrapper w. A Lazy of
// another framework's than Kotlin computes its value once, as Kotlin's.
func wrapSrc(w mWrap, x, t string) string {
	switch {
	case w.k == 'f':
		return "{ " + x + " }"
	case w.cls.Name == mProvider:
		return "object : dev.zacsweers.metro.Provider<" + t + "> { override fun invoke(): " + t + " = " + x + " }"
	case w.cls.Name == "kotlin/Lazy":
		return "kotlin.lazy<" + t + "> { " + x + " }"
	}
	ws := wrapTypeSrc(w, t)
	get := fmt.Sprintf("override fun %s(): %s = ", backtick(w.sam), t)
	if w.samProp {
		get = fmt.Sprintf("override val %s: %s get() = ", backtick(w.sam), t)
	}
	if w.k == 'p' {
		return "object : " + ws + " { " + get + x + " }"
	}
	return "kotlin.lazy<" + t + "> { " + x + " }.let { `$l` -> object : " + ws + " { " + get + "`$l`.value } }"
}

// fun returns the function of Impl that returns a binding's value,
// writing it and those it calls, or "".
func (gr *mGraph) fun(b *mBinding, vwrap []mWrap) string {
	if b.owner != nil && b.owner != gr {
		return b.owner.fun(b, vwrap)
	}
	if b.multi != nil {
		return gr.multiFun(b.multi, vwrap)
	}
	if b.fn != "" {
		return b.fn
	}
	gr.nfun++
	n := gr.nfun
	b.fn = gr.name('b', n)
	gr.stack = append(gr.stack, b)
	args := make([]string, len(b.deps))
	for i, d := range b.deps {
		args[i] = gr.expr(d, b.what)
		if args[i] == "" && !d.optional {
			gr.stack = gr.stack[:len(gr.stack)-1]
			return ""
		}
	}
	if b.prepare != nil && !b.prepare() {
		gr.stack = gr.stack[:len(gr.stack)-1]
		return ""
	}
	gr.stack = gr.stack[:len(gr.stack)-1]
	ts, ok := kotlinTypeSrc(b.t)
	if !ok {
		gr.unsupported("kc can't name %s", b.t)
		return ""
	}
	x := b.expr(args)
	if b.scoped {
		holder := gr.name('s', n)
		gr.fields = append(gr.fields, fmt.Sprintf("private val %s: kotlin.Lazy<%s> = kotlin.lazy<%s> {\n%s\n}", holder, ts, ts, x))
		gr.fields = append(gr.fields, fmt.Sprintf("private fun %s(): %s = %s.value", b.fn, ts, holder))
	} else {
		gr.fields = append(gr.fields, fmt.Sprintf("private fun %s(): %s = %s", b.fn, ts, x))
	}
	return b.fn
}

// multiFun returns the function of Impl that collects a multibinding,
// with its map's values wrapped as vwrap says.
func (gr *mGraph) multiFun(mu *mMulti, vwrap []mWrap) string {
	key := fmt.Sprintf("%s|multi|%s", mu.key, wrapsKey(vwrap))
	if fn, ok := gr.wrappers[key]; ok {
		return fn
	}
	if len(mu.elems) == 0 && !mu.declared {
		gr.errorf("[Metro/EmptyMultibinding] multibinding %s has no elements and is not declared @Multibinds", mu.key)
		return ""
	}
	gr.nfun++
	fn := gr.name('m', gr.nfun)
	gr.wrappers[key] = fn
	if mu.isMap {
		kt, ok1 := kotlinTypeSrc(mu.t.A.List[0].T)
		v := mu.t.A.List[1].T
		vt, ok2 := kotlinTypeSrc(v)
		if !ok1 || !ok2 {
			gr.unsupported("kc can't name %s", mu.t)
			return ""
		}
		for i := len(vwrap) - 1; i >= 0; i-- {
			vt = wrapTypeSrc(vwrap[i], vt)
		}
		seen := map[string]bool{}
		var entries []string
		for _, e := range prioritized(mu.elems) {
			if seen[e.mapKeyID] {
				gr.errorf("[Metro/DuplicateMapKeys] multibinding %s has more than one entry for key %s", mu.key, e.mapKey)
				return ""
			}
			seen[e.mapKeyID] = true
			x := gr.elemExpr(e.b, vwrap, v)
			if x == "" {
				return ""
			}
			entries = append(entries, fmt.Sprintf("kotlin.Pair<%s, %s>(%s, %s)", kt, vt, e.mapKey, x))
		}
		body := fmt.Sprintf("kotlin.collections.emptyMap<%s, %s>()", kt, vt)
		if len(entries) > 0 {
			body = fmt.Sprintf("kotlin.collections.mapOf<%s, %s>(%s)", kt, vt, strings.Join(entries, ", "))
		}
		gr.fields = append(gr.fields, fmt.Sprintf("private fun %s(): kotlin.collections.Map<%s, %s> = %s", fn, kt, vt, body))
		return fn
	}
	et, ok := kotlinTypeSrc(mu.t.A.List[0].T)
	if !ok {
		gr.unsupported("kc can't name %s", mu.t)
		return ""
	}
	var single, collections []string
	for _, e := range mu.elems {
		x := gr.elemExpr(e.b, nil, mu.t.A.List[0].T)
		if x == "" {
			return ""
		}
		if e.elements {
			collections = append(collections, x)
		} else {
			single = append(single, x)
		}
	}
	body := fmt.Sprintf("kotlin.collections.setOf<%s>(%s)", et, strings.Join(single, ", "))
	for _, x := range collections {
		body += " + " + x
	}
	gr.fields = append(gr.fields, fmt.Sprintf("private fun %s(): kotlin.collections.Set<%s> = %s", fn, et, body))
	return fn
}

func wrapTypeSrc(w mWrap, t string) string {
	switch {
	case w.k == 'f':
		return "() -> " + t
	case w.cls.Name == mProvider:
		return "dev.zacsweers.metro.Provider<" + t + ">"
	case w.cls.Name == "kotlin/Lazy":
		return "kotlin.Lazy<" + t + ">"
	}
	return metroClassName(w.cls) + "<" + t + ">"
}

// elemExpr returns the value of a multibinding's element binding,
// wrapped as vwrap says, as values of type v.
func (gr *mGraph) elemExpr(b *mBinding, vwrap []mWrap, v types.Type) string {
	if slices.Contains(gr.stack, b) && len(vwrap) == 0 {
		gr.errorf("[Metro/DependencyCycle] found a dependency cycle through %s", b.what)
		return ""
	}
	fn := gr.fun(b, nil)
	if fn == "" {
		return ""
	}
	x := fn + "()"
	vt, _ := kotlinTypeSrc(v)
	for i := len(vwrap) - 1; i >= 0; i-- {
		x = wrapSrc(vwrap[i], x, vt)
		vt = wrapTypeSrc(vwrap[i], vt)
	}
	return x
}

// class writes the graph's class, which starts with head.
func (gr *mGraph) class(head string) string {
	supers := []string{metroClassName(gr.g)}
	if !gr.g.Interface {
		supers[0] += "()"
	}
	supers = append(supers, gr.supers...)
	var b strings.Builder
	fmt.Fprintf(&b, "%s(%s) : %s {\n", head, strings.Join(gr.ctorParams, ", "), strings.Join(supers, ", "))
	lc := gr.lifecycleSrc
	for _, f := range append(append([]string{lc.first, lc.close}, gr.fields...), gr.overrides...) {
		if f != "" {
			b.WriteString(f)
			b.WriteByte('\n')
		}
	}
	if lc.init != "" {
		// After the properties, which the callbacks may use.
		b.WriteString(lc.init)
		b.WriteByte('\n')
	}
	b.WriteString("}\n")
	return b.String()
}

// write writes the graph's Impl class and its companion object.
func (gr *mGraph) write() {
	cls, factory, create := gr.g, gr.factory, gr.create
	gname := metroClassName(cls)
	members := []string{gr.class("class Impl internal constructor")}
	var compMembers []string
	var compSuper string
	if create != nil {
		params, args := createParams(create)
		ret, _ := kotlinTypeSrc(create.ret)
		impl := fmt.Sprintf("override fun %s(%s): %s = %s.Impl(%s)", backtick(create.name), params, ret, gname, args)
		fname := metroClassName(factory)
		switch {
		case gr.m.plan.noCompanions:
			// As Metro, an object Impl nested in the factory implements it.
			sup := fname
			if !factory.Interface {
				sup += "()"
			}
			gr.m.plan.members[factory.Name] = append(gr.m.plan.members[factory.Name], fmt.Sprintf("object Impl : %s {\n%s\n}", sup, impl))
		case factory.Interface && !companionIsGraph(cls):
			compSuper = fname
			compMembers = append(compMembers, impl)
		default:
			// An interface factory of a graph whose companion implements
			// the graph is too: as Metro, which the companion's
			// delegation, companion object : G by createGraphFactory<F>()
			// .create(), can then call before it is initialized.
			// A factory that is an abstract class: as Metro, an object
			// Impl nested in it implements it, and the companion's
			// factory() returns it.
			sup := fname
			if !factory.Interface {
				sup += "()"
			}
			gr.m.plan.members[factory.Name] = append(gr.m.plan.members[factory.Name], fmt.Sprintf("object Impl : %s {\n%s\n}", sup, impl))
			compMembers = append(compMembers, fmt.Sprintf("fun factory(): %s = %s.Impl", fname, fname))
		}
	} else {
		compMembers = append(compMembers, fmt.Sprintf("operator fun invoke(): %s = %s.Impl()", gname, gname))
	}
	if gr.m.plan.blockCreators {
		members = append(members, gr.blockCreator())
	}
	if gr.m.plan.noCompanions {
		// No companion.
	} else if comp := cls.Companion; comp != nil {
		gr.m.plan.members[comp.Name] = append(gr.m.plan.members[comp.Name], compMembers...)
		if compSuper != "" {
			gr.m.plan.supers[comp.Name] = append(gr.m.plan.supers[comp.Name], compSuper)
		}
	} else {
		head := "companion object"
		if compSuper != "" {
			head += " : " + compSuper
		}
		members = append(members, head+" {\n"+strings.Join(compMembers, "\n")+"\n}\n")
	}
	gr.m.plan.members[cls.Name] = append(gr.m.plan.members[cls.Name], members...)
}

// metroDefault is the placeholder of a default value that a static
// creator copies from the graph's factory function: metroInsert puts the
// factory's own in its place.
const metroDefault = "`$metroDefault$`"

// blockCreator writes the companion block of companion-mode
// COMPANION_BLOCK and COMPATIBILITY, with the graph's static creator, as
// Metro's: invoke(), for a graph without a factory; a copy of an
// interface factory's function, with the default values that the graph's
// file declares, in the factory's scope; or factory(), which returns an abstract class
// factory's object Impl. They construct the graph as the companion's
// do, which Metro's of COMPATIBILITY call.
func (gr *mGraph) blockCreator() string {
	cls, factory, create := gr.g, gr.factory, gr.create
	gname := metroClassName(cls)
	var f string
	switch {
	case create == nil:
		f = fmt.Sprintf("operator fun invoke(): %s = %s.Impl()", gname, gname)
	case factory.Interface:
		fname := metroClassName(factory)
		scope := fname + ".Impl"
		if !gr.m.plan.noCompanions && !companionIsGraph(cls) {
			scope = gname + ".Companion" // which implements the factory
		}
		var ps, as []string
		owners := make([]string, len(create.params))
		copied := false
		for i, p := range create.params {
			ts, _ := kotlinTypeSrc(p.Type)
			ps = append(ps, fmt.Sprintf("%s: %s", backtick(p.Name), ts))
			if owners[i] = gr.defaultOwner(create, i); owners[i] != "" {
				ps[i] += fmt.Sprintf(" = kotlin.with(%s) { %s }", scope, metroDefault)
				copied = true
			}
			as = append(as, backtick(p.Name))
		}
		if copied {
			if gr.m.plan.blockDefaults == nil {
				gr.m.plan.blockDefaults = map[string][]string{}
			}
			gr.m.plan.blockDefaults[cls.Name] = owners
		}
		ret, _ := kotlinTypeSrc(create.ret)
		mods := ""
		for _, sf := range create.owner.Methods[create.name] {
			if sf.Abstract && len(sf.Params) == len(create.params) {
				if sf.Operator {
					mods = "operator "
				}
				if sf.Suspend {
					mods += "suspend "
				}
				break
			}
		}
		f = fmt.Sprintf("%sfun %s(%s): %s = %s.Impl(%s)", mods, backtick(create.name), strings.Join(ps, ", "), ret, gname, strings.Join(as, ", "))
	default:
		fname := metroClassName(factory)
		f = fmt.Sprintf("fun factory(): %s = %s.Impl", fname, fname)
	}
	return "companion {\n" + f + "\n}\n"
}

// companionIsGraph reports whether the companion object of graph cls
// implements it, companion object : G by createGraph(), which Metro then
// doesn't make implement the graph's factory.
func companionIsGraph(cls *types.ClassSym) bool {
	comp := cls.Companion
	return comp != nil && comp.IsSubclassOf(cls)
}

// defaultOwner returns the internal name of the class of the graph's
// file whose declaration of factory function create, or of a function it
// overrides, declares the default value of its parameter i, as Metro's
// static creators copy, or "".
func (gr *mGraph) defaultOwner(create *mMember, i int) string {
	owner := ""
	create.owner.Supertypes(func(s *types.ClassSym) bool {
		d, ok := s.Decl.(*syntax.ClassDecl)
		if !ok || s.External || gr.m.checkerOf[s] != gr.c {
			return true
		}
		for _, m := range d.Members {
			if f, ok := m.(*syntax.FunDecl); ok && f.Name == create.name && len(f.Params) == len(create.params) && f.Params[i].Default != nil {
				owner = s.Name
				return false
			}
		}
		return true
	})
	return owner
}

// createParams writes the parameters of a factory function that
// overrides create, and the arguments that pass them on.
func createParams(create *mMember) (params, args string) {
	var ps, as []string
	for _, p := range create.params {
		ts, _ := kotlinTypeSrc(p.Type)
		ps = append(ps, fmt.Sprintf("%s: %s", backtick(p.Name), ts))
		as = append(as, backtick(p.Name))
	}
	return strings.Join(ps, ", "), strings.Join(as, ", ")
}

// extension returns the graph of a graph extension, class ext, which the
// graph creates: an inner class of the graph's, which it writes once
// resolved, or nil after reporting why it can't.
func (gr *mGraph) extension(ext *types.ClassSym) *mGraph {
	if child, ok := gr.children[ext]; ok {
		return child
	}
	a := gr.m.findRole(gr.m.annsOf(ext), rGraphExtension)
	if a == nil {
		return nil
	}
	child := gr.m.newGraph(gr.c, ext, gr.pos, gr)
	child.prefix = fmt.Sprintf("%se%d_", gr.prefix, len(gr.children))
	child.impl = gr.extensionName(strings.ReplaceAll(ext.DisplayName(), ".", "") + "Impl")
	gr.children[ext] = child
	for g := gr; g != nil; g = g.parent {
		if g.g == ext {
			gr.errorf("graph extension %s extends itself", ext.DisplayName())
			gr.children[ext] = nil
			return nil
		}
	}
	if !child.setup(a, rGraphExtensionFactory, "@GraphExtension.Factory") || !child.resolveAccessors() {
		gr.failed = true
		gr.children[ext] = nil
		return nil
	}
	gr.fields = append(gr.fields, child.class("inner class "+child.impl))
	return child
}

// extensionName returns name, or name with a number when the graph,
// an enclosing graph or another extension of the graph has that name.
func (gr *mGraph) extensionName(name string) string {
	taken := map[string]bool{}
	for g := gr; g != nil; g = g.parent {
		taken[g.impl] = true
	}
	for _, c := range gr.children {
		if c != nil {
			taken[c.impl] = true
		}
	}
	n := name
	for i := 2; taken[n]; i++ {
		n = name + strconv.Itoa(i)
	}
	return n
}

// extensionBinding returns the binding of a graph extension, or of the
// factory of one, which the graph creates, or nil if cls is neither.
func (gr *mGraph) extensionBinding(r *mReq, cls *types.ClassSym) *mBinding {
	anns := gr.m.annsOf(cls)
	switch {
	case gr.m.findRole(anns, rGraphExtension) != nil:
		child := gr.extension(cls)
		if child == nil {
			return nil
		}
		if child.create != nil && len(child.create.params) > 0 {
			gr.errorf("graph extension %s takes parameters: request its @GraphExtension.Factory", cls.DisplayName())
			return nil
		}
		impl := child.impl
		return &mBinding{key: r.key, t: r.t, what: cls.DisplayName(), expr: func([]string) string { return impl + "()" }}
	case gr.m.findRole(anns, rGraphExtensionFactory) != nil && gr.m.outer(cls) != nil && gr.m.findRole(gr.m.annsOf(gr.m.outer(cls)), rGraphExtension) != nil:
		ext := gr.m.outer(cls)
		child := gr.extension(ext)
		if child == nil {
			return nil
		}
		if child.factory != cls {
			gr.errorf("%s is not the factory of graph extension %s", cls.DisplayName(), ext.DisplayName())
			return nil
		}
		params, args := createParams(child.create)
		ret, _ := kotlinTypeSrc(child.create.ret)
		fs, _ := kotlinTypeSrc(r.t)
		if !cls.Interface {
			fs += "()" // an abstract class
		}
		src := fmt.Sprintf("object : %s {\noverride fun %s(%s): %s = %s(%s)\n}", fs, backtick(child.create.name), params, ret, child.impl, args)
		return &mBinding{key: r.key, t: r.t, what: cls.DisplayName(), expr: func([]string) string { return src }}
	}
	return nil
}
