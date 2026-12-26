package check

import (
	"context"
	"fmt"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// MetroPrePlan returns the plan of the declarations that Metro generates
// and the program can name, which are declared before PlanMetro resolves
// the program's signatures: the files, parsed again, are planned with it
// as Library.MetroPlan, and the plan PlanMetro returns keeps it. They are
// the assisted factories of generate-assisted-factories (see
// planAssistedFactories) and the contribution providers of
// generate-contribution-providers (see planContributionProviders). It
// returns nil if neither option is on; otherwise a plan, maybe empty, as
// resolving the files' signatures changed them: they must be parsed
// again.
func MetroPrePlan(files []*syntax.File, lib *Library, features langfeat.Set) *MetroPlan {
	assisted := strings.TrimSpace(lib.MetroOptions["generate-assisted-factories"]) == "true"
	providers := strings.TrimSpace(lib.MetroOptions["generate-contribution-providers"]) == "true"
	if !assisted && !providers {
		return nil
	}
	plan := &MetroPlan{members: map[string][]string{}}
	u, checkers, err := signatures(context.Background(), files, lib, nil, Options{Features: features})
	if err != nil {
		return plan
	}
	for _, c := range checkers {
		c.allAnnotations()
	}
	m := newMetroAnalysis(u, checkers)
	if m.options(lib.MetroOptions) != nil {
		return plan // PlanMetro reports it
	}
	if assisted {
		m.planAssistedFactories(plan)
	}
	if providers {
		m.planContributionProviders(plan)
	}
	return plan
}

// planAssistedFactories adds, with Metro's option generate-assisted-factories,
// the assisted factories Metro generates (AssistedFactoryFirGenerator):
// to each class with an assisted-injected constructor that has no nested
// class named Factory, the nested
//
//	@AssistedFactory fun interface Factory { fun create(<assisted parameters>): Owner }
//
// whose parameters keep their @Assisted annotations, with their
// identifiers, and their default values; with those, it is an interface,
// as Kotlin's source can't give a fun interface's function any.
func (m *metroAnalysis) planAssistedFactories(plan *MetroPlan) {
	n := 0
	for _, c := range m.checkers {
		for _, d := range c.classes {
			cls := d.Sym
			if cls == nil || cls.Local || cls.Inner || cls.Interface || len(cls.TypeParams) > 0 || hasNested(d, "Factory") {
				continue
			}
			ctor, pa, _, assisted := m.ctorOf(cls)
			if ctor == nil || !assisted {
				continue
			}
			// The declarations of the constructor's parameters, whose
			// default values the factory's function copies.
			site := mDefaultSite{kind: 'p'}
			var decls []*syntax.Param
			if ctor == cls.Ctor && d.HasPrimary {
				for _, p := range d.CtorParams {
					decls = append(decls, &syntax.Param{Default: p.Default})
				}
			} else {
				i := 0
				for _, md := range d.Members {
					if sc, ok := md.(*syntax.SecondaryCtor); ok {
						if sc.Sym == ctor {
							site, decls = mDefaultSite{kind: 's', n: i}, sc.Params
						}
						i++
					}
				}
			}
			var params []string
			ok, defaults := true, false
			for i, p := range ctor.Params {
				var as []*mAnn
				if i < len(pa) {
					as = pa[i]
				}
				a := m.findRole(as, rAssisted)
				if a == nil {
					continue
				}
				ts, tok := kotlinTypeSrc(p.Type)
				asrc, err := m.kotlinAnnSrc(a)
				if !tok || err != nil {
					ok = false
					break
				}
				src := asrc + " " + backtick(p.Name) + ": " + ts
				if i < len(decls) && decls[i].Default != nil {
					n++
					st := site
					st.idx = i
					st.ph = fmt.Sprintf("`$metroAssistedDefault%d$`", n)
					plan.factoryDefaults = appendSite(plan.factoryDefaults, cls.Name, st)
					src += " = kotlin.run { " + st.ph + " }"
					defaults = true
				}
				params = append(params, src)
			}
			if !ok {
				continue
			}
			// Kotlin's source can't give a fun interface's function
			// default values, which Metro's does.
			kind := "fun interface"
			if defaults {
				kind = "interface"
			}
			plan.members[cls.Name] = append(plan.members[cls.Name], fmt.Sprintf("@%s %s Factory { fun create(%s): %s }",
				strings.ReplaceAll(mAssistedFactory, "/", "."), kind, strings.Join(params, ", "), metroClassName(cls)))
		}
	}
}

func appendSite(m map[string][]mDefaultSite, owner string, st mDefaultSite) map[string][]mDefaultSite {
	if m == nil {
		m = map[string][]mDefaultSite{}
	}
	m[owner] = append(m[owner], st)
	return m
}

// hasNested reports whether a class declares a nested class named name.
func hasNested(d *syntax.ClassDecl, name string) bool {
	for _, md := range d.Members {
		if cd, ok := md.(*syntax.ClassDecl); ok && cd.Name == name {
			return true
		}
	}
	return false
}
