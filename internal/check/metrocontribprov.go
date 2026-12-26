package check

import (
	"fmt"
	"hash/fnv"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Metro's option generate-contribution-providers binds a class's
// @ContributesBinding, @ContributesIntoSet and @ContributesIntoMap through
// @Provides functions that construct it (ContributionsFirGenerator), in
// place of the @Binds functions of its nested MetroContributionTo
// interfaces. The class itself is no binding of the graph: Metro writes no
// factory for it. For a class
//
//	@ContributesBinding(AppScope::class) @Inject class Impl(s: String) : Base
//
// Metro writes, in the class's package,
//
//	abstract class ImplContributions private constructor() {
//	  @MetroContribution(scope = AppScope::class)
//	  @Origin(Impl::class, context = "contribution_provider")
//	  @BindingContainer
//	  @ContributesTo(AppScope::class)
//	  object ToAppScope {
//	    @Provides fun provideImplAsBase(s: String): Base = Impl(s)
//	  }
//	}
//
// with a hint of the object, which is a contributed binding container.
// kc writes the same in the class's own file, where the constructor's
// default values, which the functions copy, mean the same, as Metro's
// copies. Where a scoped class binds more than once, a qualified
// @Provides function, provideScopedInstanceImpl, constructs it in its
// scope, which the others cast.
//
// Unlike Metro's, kc's holder and objects aren't hidden by @Deprecated,
// the program could name them; nor are they @IROnlyFactories, whose
// factories, which generate-factories writes, are source. A function
// whose binding is qualified or a map entry is named with a hash of its
// annotations, as Metro's, but not Metro's: Metro's is of the annotation's
// compiler object. Its names aren't shortened to Metro's
// max-generated-class-name-length. A class that a superclass of the
// class path injects members of takes a MembersInjector of the class,
// where Metro passes the members' values.

// providerOrigin is the context of the @Origin of a contribution provider.
const providerOrigin = "contribution_provider"

// usesProviderPath reports whether, with generate-contribution-providers,
// a class's binding contributions are contribution providers, as Metro's
// usesContributionProviderPath: it contributes a binding, a set element or
// a map entry, isn't annotated @ExposeImplBinding or an @AssistedFactory,
// and its injected constructor isn't private. kc keeps Metro's
// @Binds functions for classes with type parameters, local and private
// classes, and those that kc can't construct.
func (m *metroAnalysis) usesProviderPath(cls *types.ClassSym) bool {
	if !m.contributionProviders || cls == nil {
		return false
	}
	anns := m.annsOf(cls)
	if find(anns, mContributesBinding) == nil && find(anns, mContributesIntoSet) == nil && find(anns, mContributesIntoMap) == nil {
		return false
	}
	if find(anns, "dev/zacsweers/metro/ExposeImplBinding") != nil || m.findRole(anns, rAssistedFactory) != nil {
		return false
	}
	if len(cls.TypeParams) > 0 || cls.Local || cls.Anonymous || cls.Inner || cls.Interface {
		return false
	}
	for o := cls; o != nil; o = o.Outer {
		if declaredVisibility(o) == syntax.Private {
			return false
		}
	}
	if cls.Object {
		return true
	}
	ctor, _, _, assisted := m.ctorOf(cls)
	return ctor != nil && !assisted && !ctor.Private
}

// hiddenImpl reports whether a class is hidden behind contribution
// providers, so that the graph has no binding of it: the program's, or
// the class path's that has no factory, as Metro writes none.
func (m *metroAnalysis) hiddenImpl(cls *types.ClassSym) bool {
	if !m.usesProviderPath(cls) {
		return false
	}
	if isSource(cls) {
		return true
	}
	return m.classfile(cls.Name+"$MetroFactory") == nil
}

// planContributionProviders adds the contribution providers of the program's
// classes that usesProviderPath accepts to plan: the holder class of each,
// at the end of its file.
func (m *metroAnalysis) planContributionProviders(plan *MetroPlan) {
	n := 0
	for _, c := range m.checkers {
		for _, d := range c.classes {
			cls := d.Sym
			if cls == nil || !m.usesProviderPath(cls) {
				continue
			}
			src, sites, err := m.providerHolder(c, d, &n)
			if err != nil {
				m.unsupported(c, d.P, "%v", err)
				continue
			}
			if plan.topLevel == nil {
				plan.topLevel = map[string][]string{}
			}
			plan.topLevel[c.file.Path] = append(plan.topLevel[c.file.Path], src)
			for _, st := range sites {
				plan.topDefaults = appendSite(plan.topDefaults, c.file.Path, st)
			}
		}
	}
}

// relativeName is a class's name in its package, Outer.Inner.
func relativeName(cls *types.ClassSym) string {
	name := cls.Name[strings.LastIndexByte(cls.Name, '/')+1:]
	return strings.ReplaceAll(name, "$", ".")
}

// providerSimpleName is Metro's contributionSimpleName of a class: the
// names of it and its outer classes, capitalized.
func providerSimpleName(cls *types.ClassSym) string {
	var b strings.Builder
	for _, p := range strings.Split(relativeName(cls), ".") {
		b.WriteString(capitalize(p))
	}
	return b.String()
}

// holderName is the name of a class's contribution provider holder, as
// Metro's holderClassId: its relative name's segments and Contributions.
func holderName(cls *types.ClassSym) string {
	return strings.ReplaceAll(relativeName(cls), ".", "") + "Contributions"
}

// scopedQualifier is the name of the @Named qualifier of a class's
// synthetic scoped provider, as Metro's: metro_scoped_ and its class ID.
func scopedQualifier(cls *types.ClassSym) string {
	pkg := ""
	if i := strings.LastIndexByte(cls.Name, '/'); i >= 0 {
		pkg = cls.Name[:i+1]
	}
	return "metro_scoped_" + pkg + relativeName(cls)
}

// annHash is a function name's suffix for an annotation: an unsigned
// decimal hash of it.
func annHash(a *mAnn) string {
	h := fnv.New32a()
	h.Write([]byte(a.key()))
	return fmt.Sprint(h.Sum32())
}

// providerHolder writes the contribution provider holder of class d, and
// the sites of the default values its functions copy, numbered from *n.
func (m *metroAnalysis) providerHolder(c *Checker, d *syntax.ClassDecl, n *int) (string, []mDefaultSite, error) {
	cls := d.Sym
	anns := m.annsOf(cls)
	name := metroClassName(cls)

	// The constructor's parameters, which each function that constructs
	// the class takes.
	var params, args []string
	var sites []mDefaultSite
	var siteParams []mDefaultSite // a site per parameter with a default value, without its placeholder
	if !cls.Object {
		ctor, pa, defs, _ := m.ctorOf(cls)
		site := mDefaultSite{kind: 'p', of: cls.Name}
		if ctor != cls.Ctor || !d.HasPrimary {
			i := 0
			for _, md := range d.Members {
				if sc, ok := md.(*syntax.SecondaryCtor); ok {
					if sc.Sym == ctor {
						site = mDefaultSite{kind: 's', n: i, of: cls.Name}
					}
					i++
				}
			}
		}
		for i, p := range ctor.Params {
			var as []*mAnn
			if i < len(pa) {
				as = pa[i]
			}
			ts, ok := kotlinTypeSrc(p.Type)
			if !ok {
				return "", nil, fmt.Errorf("kc can't name the type %s of parameter %s of %s", p.Type, p.Name, cls.DisplayName())
			}
			var pre []string
			for _, a := range []*mAnn{m.qualifierAnn(as), m.findRole(as, rOptionalBinding)} {
				if a == nil {
					continue
				}
				s, err := m.kotlinAnnSrc(a)
				if err != nil {
					return "", nil, err
				}
				pre = append(pre, s)
			}
			src := strings.Join(append(pre, backtick(p.Name)+": "+ts), " ")
			if p.Vararg {
				src = "vararg " + src
				args = append(args, "*"+backtick(p.Name))
			} else {
				args = append(args, backtick(p.Name))
			}
			if i < len(defs) && defs[i] {
				st := site
				st.idx = i
				siteParams = append(siteParams, st)
				src += " = %s" // the placeholder of each function's copy
			}
			params = append(params, src)
		}
	}
	// The members that the class and its superclasses inject: as Metro,
	// the functions take their values and inject them, the program's
	// private ones through the accessors that usePrivate gives them. A
	// class path superclass's, the functions inject with an injector of
	// the class.
	taken := map[string]bool{}
	if !cls.Object {
		ctor, _, _, _ := m.ctorOf(cls)
		for _, p := range ctor.Params {
			taken[p.Name] = true
		}
	}
	fresh := func(name string) string {
		for taken[name] {
			name += "_"
		}
		taken[name] = true
		return name
	}
	var injParams, injStmts []string
	injector := ""
	var chain []*types.ClassSym
	for s := cls; s != nil && s.Name != "java/lang/Object" && s.KotlinName != "kotlin/Any"; s = s.Super {
		chain = append([]*types.ClassSym{s}, chain...)
		if !isSource(s) && m.hasInjectedMembers(s) {
			injector = fresh("metroMembersInjector")
		}
	}
	if injector != "" {
		injParams = []string{backtick(injector) + ": dev.zacsweers.metro.MembersInjector<" + name + ">"}
		injStmts = []string{backtick(injector) + ".injectMembers(it)"}
	} else {
		for _, s := range chain {
			sc := m.checkerOf[s]
			sub := m.memberSubst(cls.This(), s)
			param := func(name string, t types.Type, as []*mAnn) (string, error) {
				ts, ok := kotlinTypeSrc(sub.ApplyExact(t))
				if !ok {
					return "", fmt.Errorf("kc can't name the type %s of injected member %s of %s", t, name, s.DisplayName())
				}
				src := backtick(name) + ": " + ts
				for _, a := range []*mAnn{m.qualifierAnn(as), m.findRole(as, rOptionalBinding)} {
					if a != nil {
						q, err := m.kotlinAnnSrc(a)
						if err != nil {
							return "", err
						}
						src = q + " " + src
					}
				}
				injParams = append(injParams, src)
				return backtick(name), nil
			}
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
				var direct []syntax.Annotation
				for _, a := range own {
					if !a.Accessor {
						direct = append(direct, a)
					}
				}
				as := sc.fromSource(direct, s)
				if m.findRole(as, rInject) == nil {
					continue
				}
				switch md := md.(type) {
				case *syntax.PropDecl:
					if md.Sym == nil {
						continue
					}
					v, err := param(fresh(md.Name), md.Sym.Type, as)
					if err != nil {
						return "", nil, err
					}
					m.usePrivate(s, md, 2)
					injStmts = append(injStmts, fmt.Sprintf("it.%s = %s", backtick(md.Name), v))
				case *syntax.FunDecl:
					if md.Sym == nil {
						continue
					}
					var vs []string
					for i, p := range md.Sym.Params {
						v, err := param(fresh(p.Name), p.Type, sc.fromSource(md.Params[i].Annotations, s))
						if err != nil {
							return "", nil, err
						}
						vs = append(vs, v)
					}
					m.usePrivate(s, md, 1)
					injStmts = append(injStmts, fmt.Sprintf("it.%s(%s)", backtick(md.Name), strings.Join(vs, ", ")))
				}
			}
		}
	}
	// paramsSrc writes the parameters of a function that constructs the
	// class, with its own placeholders of the default values.
	paramsSrc := func() string {
		out := make([]string, 0, len(params)+len(injParams))
		j := 0
		for _, p := range params {
			if strings.HasSuffix(p, " = %s") {
				*n++
				st := siteParams[j]
				j++
				st.ph = fmt.Sprintf("`$metroProviderDefault%d$`", *n)
				sites = append(sites, st)
				p = strings.TrimSuffix(p, "%s") + "kotlin.run { " + st.ph + " }"
			}
			out = append(out, p)
		}
		return strings.Join(append(out, injParams...), ", ")
	}
	construct := name
	if !cls.Object {
		construct = name + "(" + strings.Join(args, ", ") + ")"
	}
	if len(injStmts) > 0 {
		construct += ".also { " + strings.Join(injStmts, "; ") + " }"
	}

	scopeSrc := ""
	for _, a := range anns {
		if m.meta(a.cls).scope {
			s, err := m.kotlinAnnSrc(a)
			if err != nil {
				return "", nil, err
			}
			scopeSrc = s
			break
		}
	}
	type contribution struct {
		a     *mAnn
		scope *types.ClassSym
	}
	var contribs []contribution
	var scopes []*types.ClassSym
	for _, a := range anns {
		switch a.cls {
		case mContributesBinding, mContributesIntoSet, mContributesIntoMap:
		default:
			continue
		}
		sc := m.class(a.args["scope"].class)
		if sc == nil {
			return "", nil, fmt.Errorf("unresolved Metro scope %s", a.args["scope"].class)
		}
		contribs = append(contribs, contribution{a, sc})
		if !slices.Contains(scopes, sc) {
			scopes = append(scopes, sc)
		}
	}
	shared := scopeSrc != "" && len(contribs) > 1
	qualified := "@dev.zacsweers.metro.Named(" + kotlinString(scopedQualifier(cls)) + ")"

	var b strings.Builder
	vis := ""
	for o := cls; o != nil; o = o.Outer {
		if declaredVisibility(o) != syntax.Public {
			vis = "internal "
		}
	}
	fmt.Fprintf(&b, "\n%sabstract class %s private constructor() {\n", vis, holderName(cls))
	for _, sc := range scopes {
		scope := metroClassName(sc) + "::class"
		fmt.Fprintf(&b, "@dev.zacsweers.metro.internal.MetroContribution(scope = %s)\n", scope)
		fmt.Fprintf(&b, "@dev.zacsweers.metro.Origin(%s::class, context = %q)\n", name, providerOrigin)
		fmt.Fprintf(&b, "@dev.zacsweers.metro.BindingContainer\n@dev.zacsweers.metro.ContributesTo(scope = %s)\n", scope)
		fmt.Fprintf(&b, "object To%s {\n", sc.Name[strings.LastIndexAny(sc.Name, "/$")+1:])
		if shared {
			fmt.Fprintf(&b, "@dev.zacsweers.metro.Provides %s %s\nfun provideScopedInstance%s(%s): kotlin.Any? = %s\n",
				scopeSrc, qualified, providerSimpleName(cls), paramsSrc(), construct)
		}
		for _, ct := range contribs {
			if ct.scope != sc {
				continue
			}
			bound, err := m.boundType(cls, ct.a)
			if err != nil {
				return "", nil, err
			}
			ts, ok := kotlinTypeSrc(bound)
			if !ok || bound.K != types.Class {
				return "", nil, fmt.Errorf("kc can't name the bound type %s of %s", bound, cls.DisplayName())
			}
			var lines []string
			lines = append(lines, "@dev.zacsweers.metro.Provides")
			prefix, suffix := "provide", ""
			switch ct.a.cls {
			case mContributesIntoSet:
				lines = append(lines, "@dev.zacsweers.metro.IntoSet")
				prefix = "provideIntoSet"
			case mContributesIntoMap:
				lines = append(lines, "@dev.zacsweers.metro.IntoMap")
				prefix = "provideIntoMap"
			}
			q := m.qualifierAnn(anns)
			if ct.a.args["ignoreQualifier"].num != 0 {
				q = nil
			}
			if q != nil {
				s, err := m.kotlinAnnSrc(q)
				if err != nil {
					return "", nil, err
				}
				lines = append(lines, s)
				suffix += annHash(q)
			}
			if ct.a.cls == mContributesIntoMap {
				key := m.mapKeyAnn(anns)
				if key == nil {
					return "", nil, fmt.Errorf("@ContributesIntoMap needs a map key annotation on %s", cls.DisplayName())
				}
				key = m.implicitKey(key, cls)
				s, err := m.kotlinAnnSrc(key)
				if err != nil {
					return "", nil, err
				}
				lines = append(lines, s)
				suffix += annHash(key)
			}
			nullable := ""
			if bound.N {
				nullable = "Nullable"
			}
			fn := prefix + providerSimpleName(cls) + "As" + nullable + providerSimpleName(bound.C) + suffix
			if shared {
				lines = append(lines, fmt.Sprintf("fun %s(%s instance: kotlin.Any?): %s = instance as %s", fn, qualified, ts, ts))
			} else {
				if scopeSrc != "" {
					lines = append(lines, scopeSrc)
				}
				lines = append(lines, fmt.Sprintf("fun %s(%s): %s = %s", fn, paramsSrc(), ts, construct))
			}
			b.WriteString(strings.Join(lines, "\n") + "\n")
		}
		b.WriteString("}\n")
	}
	b.WriteString("}\n")
	return b.String(), sites, nil
}
