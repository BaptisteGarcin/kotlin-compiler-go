package driver

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/check"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// FragmentArgs collects kotlinc's flags of a multiplatform module's
// fragments: -Xfragments, -Xfragment-sources, -Xfragment-refines and the
// older -Xcommon-sources.
type FragmentArgs struct {
	names   []string
	sources map[string][]string
	refines map[string][]string
	common  []string
}

// Names takes -Xfragments=a,b.
func (a *FragmentArgs) Names(v string) error {
	for _, n := range strings.Split(v, ",") {
		if n = strings.TrimSpace(n); n != "" && !slices.Contains(a.names, n) {
			a.names = append(a.names, n)
		}
	}
	return nil
}

// Sources takes -Xfragment-sources=a:path,b:path.
func (a *FragmentArgs) Sources(v string) error {
	if a.sources == nil {
		a.sources = map[string][]string{}
	}
	for _, s := range strings.Split(v, ",") {
		name, path, ok := strings.Cut(s, ":")
		if !ok || name == "" || path == "" {
			return fmt.Errorf("incorrect fragment source %q: fragment:path", s)
		}
		a.sources[name] = append(a.sources[name], path)
	}
	return nil
}

// Refines takes -Xfragment-refines=b:a, b refines a.
func (a *FragmentArgs) Refines(v string) error {
	if a.refines == nil {
		a.refines = map[string][]string{}
	}
	for _, s := range strings.Split(v, ",") {
		from, to, ok := strings.Cut(s, ":")
		if !ok || from == "" || to == "" {
			return fmt.Errorf("incorrect fragment refinement %q: fragment:refined", s)
		}
		a.refines[from] = append(a.refines[from], to)
	}
	return nil
}

// Common takes -Xcommon-sources=path,path.
func (a *FragmentArgs) Common(v string) error {
	for _, p := range strings.Split(v, ",") {
		if p != "" {
			a.common = append(a.common, p)
		}
	}
	return nil
}

// Fragments returns the fragments the flags describe, nil if none.
// -Xcommon-sources without -Xfragments makes two: common, of those files,
// and the platform's, of the others, which refines it.
func (a *FragmentArgs) Fragments() ([]check.Fragment, error) {
	if len(a.names) == 0 {
		if len(a.sources) > 0 || len(a.refines) > 0 {
			return nil, fmt.Errorf("-Xfragment-sources and -Xfragment-refines need -Xfragments")
		}
		if len(a.common) == 0 {
			return nil, nil
		}
		return []check.Fragment{{Name: "common", Paths: cleanPaths(a.common)}, {Name: "platform", Refines: []string{"common"}, Rest: true}}, nil
	}
	var fs []check.Fragment
	for _, n := range a.names {
		fs = append(fs, check.Fragment{Name: n, Paths: cleanPaths(a.sources[n]), Refines: a.refines[n]})
	}
	for n := range a.sources {
		if !slices.Contains(a.names, n) {
			return nil, fmt.Errorf("-Xfragment-sources names fragment %s, which -Xfragments doesn't", n)
		}
	}
	for n, rs := range a.refines {
		for _, r := range append([]string{n}, rs...) {
			if !slices.Contains(a.names, r) {
				return nil, fmt.Errorf("-Xfragment-refines names fragment %s, which -Xfragments doesn't", r)
			}
		}
	}
	return fs, nil
}

func cleanPaths(ps []string) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = filepath.Clean(p)
	}
	return out
}

// fragmentOfPaths returns the index of the fragment of each of paths
// among fragments, -1 for none, and which fragments are common: refined by
// another.
func fragmentOfPaths(fragments []check.Fragment, paths []string) ([]int, map[int]bool) {
	byPath := map[string]int{}
	rest := -1
	common := map[int]bool{}
	for k, f := range fragments {
		for _, p := range f.Paths {
			byPath[p] = k
		}
		if f.Rest {
			rest = k
		}
		for _, r := range f.Refines {
			if j := slices.IndexFunc(fragments, func(g check.Fragment) bool { return g.Name == r }); j >= 0 {
				common[j] = true
			}
		}
	}
	of := make([]int, len(paths))
	for i, p := range paths {
		k, ok := byPath[filepath.Clean(p)]
		if !ok {
			if abs, err := filepath.Abs(p); err == nil {
				k, ok = byPath[abs]
			}
		}
		if !ok {
			k = rest
		}
		of[i] = k
	}
	return of, common
}

// refinedClosure returns the fragments fragment k sees: itself and those
// it refines, directly or not.
func refinedClosure(fragments []check.Fragment, k int) map[int]bool {
	seen := map[int]bool{k: true}
	work := []int{k}
	for len(work) > 0 {
		f := fragments[work[len(work)-1]]
		work = work[:len(work)-1]
		for _, r := range f.Refines {
			if j := slices.IndexFunc(fragments, func(g check.Fragment) bool { return g.Name == r }); j >= 0 && !seen[j] {
				seen[j] = true
				work = append(work, j)
			}
		}
	}
	return seen
}

// fragmentViews checks the files of each common fragment of a
// multiplatform module as K2 checks them, in a session of the fragment's
// own: with the files of the fragments it refines, and the expect
// declarations of those files in place of the actual ones the platform's
// fragment has (check.ExpectView). It returns the errors and warnings it
// finds in the common fragments' files, and their paths: kotlinc reports
// those files' diagnostics from those sessions, not from the platform's.
// A view whose files don't parse is left out.
func fragmentViews(frontend string, paths, srcs []string, lib *check.Library, jobs int, base check.Options) ([]*syntax.Error, map[string]bool) {
	of, common := fragmentOfPaths(base.Fragments, paths)
	if len(common) == 0 {
		return nil, nil
	}
	var diags []*syntax.Error
	commonPaths := map[string]bool{}
	for k := range base.Fragments {
		if !common[k] {
			continue
		}
		sees := refinedClosure(base.Fragments, k)
		var files []*syntax.File
		only := map[*syntax.File]bool{}
		ok := true
		for i, p := range paths {
			if of[i] < 0 || !sees[of[i]] {
				continue
			}
			f, errs, soft := parse(frontend, p, srcs[i])
			if f == nil || len(errs)+len(soft) > 0 {
				ok = false
				break
			}
			if len(lib.PowerAssert) > 0 {
				f.Src, f.ByteCols = srcs[i], frontend == "psi"
			}
			files = append(files, f)
			if of[i] == k {
				only[f] = true
			}
		}
		if !ok || len(only) == 0 {
			continue
		}
		for f := range only {
			commonPaths[f.Path] = true
		}
		check.ExpectView(files)
		opts := base
		opts.Only = only
		opts.Fragments = nil // matched in the platform's view
		errs, err := check.CheckOptions(context.Background(), files, lib, jobs, nil, opts)
		if err != nil {
			continue
		}
		for _, e := range errs {
			if !matchingDiagnostic(e.Name) {
				diags = append(diags, e)
			}
		}
	}
	return diags, commonPaths
}

// matchingDiagnostic reports whether name is a diagnostic of matching
// expect and actual declarations, which the platform's view reports, or
// of the JVM backend, which compiles the module as one. The warning that
// expect and actual classes are in Beta is a common checker's, which each
// fragment's view reports.
func matchingDiagnostic(name string) bool {
	if name == "EXPECT_ACTUAL_CLASSIFIERS_ARE_IN_BETA_WARNING" {
		return false
	}
	for _, p := range []string{"ACTUAL_", "EXPECT_ACTUAL_", "NO_ACTUAL_", "AMBIGUOUS_ACTUALS", "AMBIGUOUS_EXPECTS", "CONFLICTING_JVM_DECLARATIONS",
		"CONFLICTING_INHERITED_JVM_DECLARATIONS", "ACCIDENTAL_OVERRIDE"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// platformWarnings are the warnings of K2's platform checkers, which run
// on common code too, with expect classes resolved to their actual ones:
// in a common file they are the whole module's view's, which sees the
// actual declarations, as well as the common fragment's.
var platformWarnings = map[string]bool{
	"WRONG_TYPE_FOR_JAVA_OVERRIDE":                         true,
	"ATOMIC_REF_WITHOUT_CONSISTENT_IDENTITY":               true,
	"ATOMIC_REF_CALL_ARGUMENT_WITHOUT_CONSISTENT_IDENTITY": true,
}

// mergeViews returns the platform view's diagnostics, checked, with the
// warnings and deprecations of the common fragments' files replaced by
// the fragment views' (fragmentViews), and the fragment views' errors
// added. The platform view resolves the common fragments' code against
// the actual declarations, where K2 resolves it against the expect ones
// only, so its other errors in those files, which the views don't
// report, are left out where the module has another error: code
// generation, which compiles that view, can't do without what they lack,
// so they stay where they would be its only errors. The diagnostics of
// matching expect and actual declarations, of the JVM back end and of
// missing dependencies (the platform checkers'), and the errors kc
// doesn't name, its own, stay.
func mergeViews(checked, views []*syntax.Error, commonPaths map[string]bool) []*syntax.Error {
	if len(commonPaths) == 0 {
		return checked
	}
	type key struct {
		file, name string
		line, col  int
		warn       bool
	}
	keyOf := func(e *syntax.Error) key { return key{e.File, e.Name, e.Pos.Line, e.Pos.Col, e.IsWarning()} }
	seen := map[key]bool{}
	var out, platformOnly []*syntax.Error
	add := func(e *syntax.Error) {
		k := keyOf(e)
		if !seen[k] {
			seen[k] = true
			out = append(out, e)
		}
	}
	inViews := map[key]bool{}
	for _, e := range views {
		inViews[keyOf(e)] = true
	}
	for _, e := range checked {
		switch {
		case !commonPaths[e.File]:
			add(e)
		case e.IsWarning() && platformWarnings[e.Name]:
			add(e)
		case e.IsWarning() || strings.HasPrefix(e.Name, "DEPRECATION"):
			// The views' instead.
		case e.Name == "" || matchingDiagnostic(e.Name) || strings.HasPrefix(e.Name, "MISSING_DEPENDENCY_") || inViews[keyOf(e)]:
			add(e)
		default:
			platformOnly = append(platformOnly, e)
		}
	}
	for _, e := range views {
		add(e)
	}
	failed := slices.ContainsFunc(out, func(e *syntax.Error) bool { return !e.IsWarning() })
	if !failed {
		for _, e := range platformOnly {
			add(e)
		}
	}
	return out
}
