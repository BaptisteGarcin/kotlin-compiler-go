package check

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The Metro dependency injection compiler plugin (-metro).
//
// Metro reads annotations: @DependencyGraph on an interface asks for an
// implementation of it whose members return what the graph binds, and
// classes say how to build them (@Inject constructors, @Provides and
// @Binds members of binding containers, @Contributes* aggregation into a
// scope). kc compiles a module that uses Metro twice over:
//
//   - PlanMetro declares the program and resolves its signatures, as
//     checking does before it checks bodies, then reads the annotations
//     and resolves each graph's bindings (metroplan.go). It writes, as
//     Kotlin, what the plugin adds: a graph's Impl class and its
//     companion object, a contributing class's nested
//     MetroContributionTo... interface of @Binds functions, and the
//     metro.hints functions that downstream modules find the module's
//     contributions by.
//   - The files, parsed again, are then checked with the plan
//     (Library.MetroPlan): declare adds the members to their classes,
//     and replaces the calls of createGraph and createGraphFactory with
//     the graph's companion (metroInsert).
//
// The code kc writes has the shape of Metro's where other compilations
// meet it: graphs' companions, the hints and the contribution interfaces,
// which graphs compiled by kotlinc with Metro read, as kc reads theirs.
// Inside a graph, bindings are private functions of its Impl class that
// call constructors and providers directly, with scoped bindings held in
// kotlin.Lazy instances.

// MetroPlan is what the plugin adds to a module, computed by PlanMetro.
type MetroPlan struct {
	// members are the Kotlin members to add to classes, by internal name.
	members map[string][]string
	// supers are supertypes to add to classes, by internal name.
	supers map[string][]string
	// calls replace calls of createGraph and createGraphFactory: by file
	// path and position, the Kotlin expression that replaces each.
	calls map[string]map[syntax.Pos]string
	// Files are source files to compile with the module: the hints.
	Files []MetroFile
	// noCompanions is companion-mode NONE or COMPANION_BLOCK: graphs get
	// no companion objects, and their factories an object Impl nested in
	// them.
	noCompanions bool
	// blockCreators is companion-mode COMPANION_BLOCK or COMPATIBILITY:
	// a graph's creators are also static, in a companion block of the
	// graph (see mGraph.blockCreator).
	blockCreators bool
	// pluginData are Metro's metadata of classes, by internal name, which
	// generate-factories writes (see metrofactory.go).
	pluginData map[string][]byte
	// factoryDefaults are, by the internal name of a class whose
	// factories copy default values, where the class declares them.
	factoryDefaults map[string][]mDefaultSite
	// topLevel are the Kotlin declarations to add to files, by path: the
	// holders of contribution providers (see metrocontribprov.go), with
	// topDefaults, the default values they copy.
	topLevel    map[string][]string
	topDefaults map[string][]mDefaultSite
	// blockDefaults are, by the internal name of a graph whose static
	// creator copies default values of its factory function, the internal
	// names of the classes that declare them, by parameter, or "" (see
	// metroBlockDefaults).
	blockDefaults map[string][]string
	// private are the program's private declarations that the plan's
	// code uses, by file path and position: 1 calls or reads one, 2
	// writes a property. A class's position stands for its primary
	// constructor. Their classes get the accessors the code calls them
	// through (see syntax.FunDecl.PluginAccess).
	private map[string]map[syntax.Pos]uint8
}

// MetroFile is a source file of the plan.
type MetroFile struct {
	Path, Src string
}

const metroPkg = "dev.zacsweers.metro"

// UsesMetro reports whether a file imports declarations of Metro's
// runtime or names its annotations qualified, which the plugin then
// reads.
func UsesMetro(f *syntax.File) bool {
	for _, imp := range f.Imports {
		if imp.Path == metroPkg || strings.HasPrefix(imp.Path, metroPkg+".") || strings.HasPrefix(imp.Path, "dev.zacsweers.metrox.") {
			return true
		}
	}
	found := false
	var visit func(ds []syntax.Decl)
	visit = func(ds []syntax.Decl) {
		for _, d := range ds {
			if cd, ok := d.(*syntax.ClassDecl); ok {
				for _, a := range cd.Annotations {
					if strings.HasPrefix(a.Name, metroPkg+".") {
						found = true
					}
				}
				visit(cd.Members)
			}
		}
	}
	visit(f.Decls)
	return found
}

// PlanMetro returns what the Metro plugin adds to the program of files,
// which the files, parsed again, are then checked with. Its diagnostics
// are the plugin's. features are the module's language features, which
// the companion modes that write companion blocks need.
func PlanMetro(files []*syntax.File, lib *Library, features langfeat.Set) (*MetroPlan, []*syntax.Error) {
	u, checkers, err := signatures(context.Background(), files, lib, nil, Options{Features: features})
	if err != nil {
		return nil, []*syntax.Error{{Msg: err.Error()}}
	}
	broken := false
	for _, c := range checkers {
		c.allAnnotations()
		broken = broken || len(c.errs) > 0
	}
	m := newMetroAnalysis(u, checkers)
	if err := m.options(lib.MetroOptions); err != nil {
		return nil, []*syntax.Error{{Msg: "kc: " + err.Error(), Feature: "metro"}}
	}
	if pre := lib.MetroPlan; pre != nil {
		// MetroPrePlan's, which the files declare already, and
		// the checked files need too.
		for name, srcs := range pre.members {
			m.plan.members[name] = append(m.plan.members[name], srcs...)
		}
		for name, sites := range pre.factoryDefaults {
			for _, st := range sites {
				m.plan.factoryDefaults = appendSite(m.plan.factoryDefaults, name, st)
			}
		}
		for path, srcs := range pre.topLevel {
			if m.plan.topLevel == nil {
				m.plan.topLevel = map[string][]string{}
			}
			m.plan.topLevel[path] = append(m.plan.topLevel[path], srcs...)
		}
		for path, sites := range pre.topDefaults {
			for _, st := range sites {
				m.plan.topDefaults = appendSite(m.plan.topDefaults, path, st)
			}
		}
	}
	m.run()
	if m.generateFactories {
		m.plan.pluginData = m.facts.encode()
	}
	if broken {
		// The program's own errors, which checking reports, may be why.
		m.errs = nil
	}
	return m.plan, m.errs
}

// metroExperimentalOptions are the options that Metro 1.6.0 marks
// experimental, with their defaults, which kc refuses other values of.
// kc implements Metro's other options that change the code it writes,
// and ignores those that only tune Metro's own code generation, reports
// or diagnostics.
var metroExperimentalOptions = map[string]string{
	"enable-top-level-function-injection": "false",
	"enable-suspend-providers":            "false",
	"interop-include-hilt-annotations":    "false",
	"enable-circuit-codegen":              "false",
}

// options reads the plugin's options.
func (m *metroAnalysis) options(opts map[string]string) error {
	roles, err := metroRoles(opts)
	if err != nil {
		return err
	}
	m.roles = roles
	// Metro's enableDaggerAnvilInterop, which its Anvil interop implies:
	// Anvil's rank is a contribution's priority, and its exclude a graph's
	// excludes.
	m.anvilInterop = strings.TrimSpace(opts["interop-include-anvil-annotations"]) == "true" ||
		strings.TrimSpace(opts["enable-dagger-anvil-interop"]) == "true"
	// Metro's enableGuiceRuntimeInterop, which its Guice interop implies.
	m.guiceInterop = strings.TrimSpace(opts["interop-include-guice-annotations"]) == "true" ||
		strings.TrimSpace(opts["enable-guice-runtime-interop"]) == "true"
	for key, v := range opts {
		def, experimental := metroExperimentalOptions[key]
		switch {
		case key == "contributes-as-inject":
			m.contributesAsInject = v != "false"
		case key == "enable-function-providers":
			m.functionProviders = v != "false"
		case key == "enable-derived-bindings":
			m.derivedBindings = strings.TrimSpace(v) == "true"
		case key == "enable-private-provider-properties":
			// Metro's Gradle plugin turns it on for Kotlin 2.4.20 and later.
			m.privateProviderProps = strings.TrimSpace(v) == "true"
		case key == "optional-binding-behavior":
			switch b := strings.ToUpper(strings.TrimSpace(v)); b {
			case "", "DEFAULT":
			case "DISABLED", "REQUIRE_OPTIONAL_BINDING":
				m.optionalBehavior = b
			default:
				return fmt.Errorf("Metro option %s=%s is not one of DEFAULT, DISABLED and REQUIRE_OPTIONAL_BINDING", key, v)
			}
		case key == "enable-kclass-to-class-interop":
			m.kclassInterop = strings.TrimSpace(v) == "true"
		case key == "generate-contribution-providers":
			m.contributionProviders = strings.TrimSpace(v) == "true"
		case key == "generate-assisted-factories":
			// Read by MetroPrePlan.
		case key == "generate-factories":
			// kc's own option.
			switch strings.TrimSpace(v) {
			case "true":
				m.generateFactories = true
			case "false", "":
			default:
				return fmt.Errorf("option generate-factories=%s is not true or false", v)
			}
		case key == "companion-mode":
			// Metro reads companion-object and COMPANION_OBJECT alike.
			switch mode := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(v), "-", "_")); mode {
			case "COMPANION_OBJECT", "":
			case "NONE":
				m.plan.noCompanions = true
			case "COMPANION_BLOCK", "COMPATIBILITY":
				// Metro's errors.
				opt := "companion-mode=" + strings.ToLower(strings.ReplaceAll(mode, "_", "-"))
				if !m.u.features.On(langfeat.CompanionBlocks) {
					return fmt.Errorf("%s requires -Xcompanion-blocks or -Xcompanion-blocks-and-extensions.", opt)
				}
				if strings.TrimSpace(opts["generate-classes-in-ir"]) != "true" {
					return fmt.Errorf("%s requires generate-classes-in-ir=true.", opt)
				}
				m.plan.blockCreators = true
				m.plan.noCompanions = mode == "COMPANION_BLOCK"
			default:
				return fmt.Errorf("Metro option %s=%s is not supported", key, v)
			}
		case metroInteropOptions[key]:
			// Read by metroRoles.
		case experimental:
			if strings.TrimSpace(v) != def && strings.TrimSpace(v) != "" {
				return fmt.Errorf("Metro option %s=%s is not supported: it is experimental in Metro 1.6.0", key, v)
			}
		}
	}
	return nil
}

// metroInteropOptions are the options of Metro's interop with other
// frameworks that kc implements.
var metroInteropOptions = map[string]bool{
	"interop-include-javax-annotations":   true,
	"interop-include-jakarta-annotations": true,
	"interop-include-dagger-annotations":  true,
	"interop-include-anvil-annotations":   true,
	"enable-dagger-anvil-interop":         true,
	// Metro then calls the factories that Dagger generated for the class
	// path's declarations, and kc calls the declarations themselves.
	"enable-dagger-runtime-interop":                   true,
	"interop-include-guice-annotations":               true,
	"enable-guice-runtime-interop":                    true,
	"interop-include-kotlin-inject-annotations":       true,
	"interop-include-kotlin-inject-anvil-annotations": true,
}

// metroRoles returns the annotations and types of each role that the
// plugin's options give: Metro's own, those of the frameworks its
// interop options include, and those of its custom-* options.
func metroRoles(opts map[string]string) (*mRoles, error) {
	rs := newRoles()
	on := func(key string) bool { return strings.TrimSpace(opts[key]) == "true" }
	if on("interop-include-dagger-annotations") {
		rs.dagger()
	}
	if on("interop-include-anvil-annotations") {
		rs.anvil()
	}
	if on("interop-include-guice-annotations") {
		rs.guice()
	}
	if on("interop-include-kotlin-inject-annotations") {
		rs.kotlinInject()
	}
	if on("interop-include-kotlin-inject-anvil-annotations") {
		rs.kotlinInjectAnvil()
	}
	if on("interop-include-javax-annotations") {
		rs.javax("javax/inject")
	}
	if on("interop-include-jakarta-annotations") {
		rs.javax("jakarta/inject")
	}
	for _, key := range slices.Sorted(maps.Keys(opts)) {
		v := strings.TrimSpace(opts[key])
		if !strings.HasPrefix(key, "custom-") || v == "" {
			continue
		}
		r, ok := metroCustomOptions[key]
		if !ok {
			return nil, fmt.Errorf("Metro option %s (custom annotations) is not supported", key)
		}
		for _, id := range strings.Split(v, ":") {
			if id = strings.TrimSpace(id); id != "" {
				rs.add(r, id)
			}
		}
	}
	return rs, nil
}

// MetroFiles returns whether the plugin, with options opts, reads a
// file: one that UsesMetro, or that imports or names in full the
// annotations its options add, as Dagger's.
func MetroFiles(opts map[string]string) func(*syntax.File) bool {
	rs, err := metroRoles(opts)
	if err != nil {
		// PlanMetro reports the options.
		return func(*syntax.File) bool { return true }
	}
	pkgs := rs.packages()
	return func(f *syntax.File) bool {
		if UsesMetro(f) {
			return true
		}
		for _, imp := range f.Imports {
			for _, p := range pkgs {
				if imp.Path == p || strings.HasPrefix(imp.Path, p+".") {
					return true
				}
			}
		}
		found := false
		var visit func(ds []syntax.Decl)
		visit = func(ds []syntax.Decl) {
			for _, d := range ds {
				if cd, ok := d.(*syntax.ClassDecl); ok {
					for _, a := range cd.Annotations {
						for _, p := range pkgs {
							if strings.HasPrefix(a.Name, p+".") {
								found = true
							}
						}
					}
					visit(cd.Members)
				}
			}
		}
		visit(f.Decls)
		return found
	}
}

// allAnnotations resolves the annotations of the file and its
// declarations.
func (c *Checker) allAnnotations() {
	c.annotations(c.file.Annotations, nil, fileSite)
	c.annotations(c.file.Dangling, nil, annotSite{kind: siteUnchecked})
	c.danglingContexts(c.file.DanglingContexts, nil)
	c.annotations(c.contractAnnots, nil, annotSite{kind: siteUnchecked})
	for _, d := range c.file.Decls {
		c.declAnnotations(d, nil)
	}
	for _, d := range c.classes {
		if d.Sym != nil && d.Sym.Outer == nil {
			continue // a top-level class, checked above
		}
		c.declAnnotations(d, d.Sym.Outer)
	}
}

// metroInsert adds the plan's members to the file's classes, and replaces
// its calls of createGraph and createGraphFactory.
func (c *Checker) metroInsert() {
	plan := c.u.metro
	if plan == nil {
		return
	}
	prefix := ""
	if c.file.Package != "" {
		prefix = strings.ReplaceAll(c.file.Package, ".", "/") + "/"
	}
	// The file's classes, by internal name, whose default values the
	// plan's declarations copy.
	classes := map[string]*syntax.ClassDecl{}
	var index func(decls []syntax.Decl, outer string)
	index = func(decls []syntax.Decl, outer string) {
		for _, d := range decls {
			if cd, ok := d.(*syntax.ClassDecl); ok {
				classes[outer+cd.Name] = cd
				index(cd.Members, outer+cd.Name+"$")
			}
		}
	}
	index(c.file.Decls, prefix)
	if srcs := plan.topLevel[c.file.Path]; len(srcs) > 0 {
		decls, err := parseMembers(c.file.Path, syntax.Pos{Line: 1, Col: 1}, strings.Join(srcs, "\n"))
		if err != nil {
			c.errorf(syntax.Pos{Line: 1, Col: 1}, "", "metro: %v\n%s", err, strings.Join(srcs, "\n"))
		} else {
			if sites := plan.topDefaults[c.file.Path]; sites != nil {
				metroFactoryDefaults(nil, decls, sites, classes)
			}
			seesPrivate(decls)
			c.file.Decls = append(c.file.Decls, decls...)
		}
	}
	var visit func(decls []syntax.Decl, outer string)
	visit = func(decls []syntax.Decl, outer string) {
		for _, d := range decls {
			cd, ok := d.(*syntax.ClassDecl)
			if !ok {
				continue
			}
			name := outer + cd.Name
			for _, src := range plan.supers[name] {
				ref, err := parseType(c.file.Path, cd.P, src)
				if err != nil {
					c.errorf(cd.P, "", "metro: %v", err)
					continue
				}
				cd.Supers = append(cd.Supers, &syntax.SuperType{Type: ref})
			}
			if srcs := plan.members[name]; len(srcs) > 0 {
				members, err := parseMembers(c.file.Path, cd.P, strings.Join(srcs, "\n"))
				if err != nil {
					c.errorf(cd.P, "", "metro: %v\n%s", err, strings.Join(srcs, "\n"))
					continue
				}
				if owners := plan.blockDefaults[name]; owners != nil {
					c.metroBlockDefaults(members, owners, prefix)
				}
				if sites := plan.factoryDefaults[name]; sites != nil {
					metroFactoryDefaults(cd, members, sites, classes)
				}
				seesPrivate(members)
				cd.Members = append(cd.Members, members...)
			}
			// After the class's own, whose classes, as a generated
			// assisted factory, may get members too.
			visit(cd.Members, name+"$")
		}
	}
	visit(c.file.Decls, prefix)
	if uses := plan.private[c.file.Path]; len(uses) > 0 {
		pluginAccess(c.file.Decls, uses)
	}
	if len(plan.pluginData) > 0 {
		var data func(decls []syntax.Decl, outer string)
		data = func(decls []syntax.Decl, outer string) {
			for _, d := range decls {
				if cd, ok := d.(*syntax.ClassDecl); ok {
					name := outer + cd.Name
					if b, ok := plan.pluginData[name]; ok {
						cd.PluginData = map[string][]byte{metroPluginID: b}
					}
					data(cd.Members, name+"$")
				}
			}
		}
		data(c.file.Decls, prefix)
	}
	if calls := plan.calls[c.file.Path]; len(calls) > 0 {
		c.inferGraphTypeArgs() // as the plan's calls were found
		metroCalls(c.file, func(x *syntax.Call) {
			src, ok := calls[x.P]
			if !ok {
				return
			}
			r, err := parseExpr(c.file, x.P, src)
			if err != nil {
				c.errorf(x.P, "", "metro: %v", err)
				return
			}
			args := x.Args
			*x = *r
			if len(x.Args) == 0 {
				// A dynamic graph's constructor, or its factory's, takes
				// the call's binding containers.
				x.Args = args
			}
		})
	}
}

// pluginAccess marks the private declarations that the plan's code
// uses, by position (see MetroPlan.private).
func pluginAccess(decls []syntax.Decl, uses map[syntax.Pos]uint8) {
	for _, d := range decls {
		switch d := d.(type) {
		case *syntax.FunDecl:
			d.PluginAccess = d.PluginAccess || uses[d.P] != 0
		case *syntax.PropDecl:
			d.PluginAccess |= uses[d.P]
		case *syntax.SecondaryCtor:
			d.PluginAccess = d.PluginAccess || uses[d.P] != 0
		case *syntax.ClassDecl:
			d.CtorPluginAccess = d.CtorPluginAccess || uses[d.P] != 0
			pluginAccess(d.Members, uses)
		}
	}
}

// seesPrivate marks the classes of the plan's members, and those nested
// in them, as code that uses the module's private declarations, as
// Metro's IR does (see syntax.ClassDecl.SeesPrivate).
func seesPrivate(members []syntax.Decl) {
	for _, d := range members {
		if cd, ok := d.(*syntax.ClassDecl); ok {
			cd.SeesPrivate = true
			seesPrivate(cd.Members)
		}
	}
}

// parseType parses a type, written in Kotlin, at position p.
func parseType(path string, p syntax.Pos, src string) (*syntax.TypeRef, error) {
	members, err := parseMembers(path, p, "val x: "+src+"\n")
	if err != nil {
		return nil, err
	}
	return members[0].(*syntax.PropDecl).Type, nil
}

// parseExpr parses a call, written in Kotlin, at position p of file,
// which gets the annotations of its expressions.
func parseExpr(file *syntax.File, p syntax.Pos, src string) (*syntax.Call, error) {
	members, annotated, err := parseMembersAnnotated(file.Path, p, "val x = "+src+"\n")
	if err != nil {
		return nil, err
	}
	if len(annotated) > 0 {
		if file.Annotated == nil {
			file.Annotated = map[any][]syntax.Annotation{}
		}
		maps.Copy(file.Annotated, annotated)
	}
	call, ok := members[0].(*syntax.PropDecl).Init.(*syntax.Call)
	if !ok {
		return nil, fmt.Errorf("not a call: %s", src)
	}
	return call, nil
}

// metroCalls calls f for each call in the file's code that may be one of
// createGraph, createGraphFactory, createDynamicGraph or
// createDynamicGraphFactory: a call by a simple or qualified name of them
// with one type argument, and arguments only if dynamic.
func metroCalls(file *syntax.File, f func(*syntax.Call)) {
	allCalls(file, func(x *syntax.Call) {
		if len(x.TypeArgs) != 1 {
			return
		}
		name := ""
		switch fn := x.Fun.(type) {
		case *syntax.Ident:
			name = fn.Name
		case *syntax.Member:
			name = fn.Name
		}
		if metroCreateFuns[name] && (len(x.Args) == 0 || isDynamicCreate(name)) {
			f(x)
		}
	})
}

// metroCreateFuns are Metro's functions that create graphs, whose calls
// the plugin replaces.
var metroCreateFuns = map[string]bool{"createGraph": true, "createGraphFactory": true, "createDynamicGraph": true, "createDynamicGraphFactory": true}

func isDynamicCreate(name string) bool {
	return name == "createDynamicGraph" || name == "createDynamicGraphFactory"
}

// metroIntrinsics reports the calls of Metro's createGraph functions that
// kc has not replaced: their bodies only throw, as Metro's plugin replaces
// each call.
func (c *Checker) metroIntrinsics() {
	if c.u.metro == nil {
		return
	}
	allCalls(c.file, func(x *syntax.Call) {
		if x.Sym == nil || x.Sym.Facade != "dev/zacsweers/metro/CreateGraphKt" {
			return
		}
		if !isDynamicCreate(x.Sym.Name) && c.metroInferred(x) {
			return
		}
		c.unsupported(x.P, "metro", "kc can't compile this call of %s", x.Sym.Name)
	})
}

// metroInferred replaces a call of createGraph or createGraphFactory
// whose type argument Kotlin inferred from where the plan doesn't look,
// as a parameter's type, with the graph's companion, as the plan's calls
// are, now that checking has inferred it; it reports whether it did.
func (c *Checker) metroInferred(x *syntax.Call) bool {
	t := x.T
	if t.K != types.Class || t.N || t.C.Local || t.C.Anonymous {
		return false
	}
	m := newMetroAnalysis(c.u, nil)
	var src string
	if c.u.metro != nil {
		m.plan.noCompanions = c.u.metro.noCompanions
		m.plan.blockCreators = c.u.metro.blockCreators
	}
	if x.Sym.Name == "createGraph" {
		t.C.Ensure()
		switch {
		case isSource(t.C):
			src = metroClassName(t.C) + ".Impl()"
		default:
			src = m.graphCall(t.C)
		}
	} else if src = m.factoryCall(t.C); src == "" {
		return false
	}
	r, err := parseExpr(c.file, x.P, src)
	if err != nil {
		return false
	}
	nerrs := len(c.errs)
	if rt := c.expr(r, t); len(c.errs) > nerrs || rt.K != types.Class || !rt.C.IsSubclassOf(t.C) && rt.C != t.C {
		c.errs = c.errs[:nerrs]
		return false
	}
	*x = *r
	x.T = t
	return true
}

// allCalls calls f for each call in the file's code.
func allCalls(file *syntax.File, f func(*syntax.Call)) {
	inspect := func(node any) {
		syntax.Inspect(node, func(n any) bool {
			if x, ok := n.(*syntax.Call); ok {
				f(x)
			}
			return true
		})
	}
	var decls func(ds []syntax.Decl)
	fun := func(d *syntax.FunDecl) {
		if d == nil {
			return
		}
		for _, p := range d.Params {
			inspect(p.Default)
		}
		inspect(d.Body)
		inspect(d.ExprBody)
	}
	decls = func(ds []syntax.Decl) {
		for _, d := range ds {
			switch d := d.(type) {
			case *syntax.FunDecl:
				fun(d)
			case *syntax.PropDecl:
				inspect(d.Init)
				fun(d.Getter)
				fun(d.Setter)
			case *syntax.InitBlock:
				inspect(d.Body)
			case *syntax.SecondaryCtor:
				inspect(d.Body)
			case *syntax.ClassDecl:
				for _, p := range d.CtorParams {
					inspect(p.Default)
				}
				for _, s := range d.Supers {
					inspect(s.Call)
					inspect(s.Delegate)
				}
				decls(d.Members)
			}
		}
	}
	decls(file.Decls)
}

// metroBlockDefaults puts in the place of the placeholders of default
// values in the static creator of members, which mGraph.blockCreator
// writes, the default values of the factory function it copies, which
// the classes of the file owners name, by parameter, declare; prefix is
// the file's package's.
func (c *Checker) metroBlockDefaults(members []syntax.Decl, owners []string, prefix string) {
	decls := map[string]*syntax.ClassDecl{}
	var find func(ds []syntax.Decl, outer string)
	find = func(ds []syntax.Decl, outer string) {
		for _, d := range ds {
			if cd, ok := d.(*syntax.ClassDecl); ok {
				decls[outer+cd.Name] = cd
				find(cd.Members, outer+cd.Name+"$")
			}
		}
	}
	find(c.file.Decls, prefix)
	// defaultOf returns the default value of parameter i of a function
	// named name with n parameters that class owner declares.
	defaultOf := func(owner, name string, n, i int) syntax.Expr {
		if cd := decls[owner]; cd != nil {
			for _, m := range cd.Members {
				if f, ok := m.(*syntax.FunDecl); ok && f.Name == name && len(f.Params) == n && f.Params[i].Default != nil {
					return f.Params[i].Default
				}
			}
		}
		return nil
	}
	for _, m := range members {
		b, ok := m.(*syntax.CompanionBlock)
		if !ok {
			continue
		}
		for _, bm := range b.Members {
			f, ok := bm.(*syntax.FunDecl)
			if !ok || len(f.Params) != len(owners) {
				continue
			}
			for i, p := range f.Params {
				call, ok := p.Default.(*syntax.Call)
				if !ok || len(call.Args) == 0 || owners[i] == "" {
					continue
				}
				l, ok := call.Args[len(call.Args)-1].(*syntax.Lambda)
				if !ok || len(l.Body.Stmts) != 1 {
					continue
				}
				if s, ok := l.Body.Stmts[0].(*syntax.ExprStmt); ok {
					if id, ok := s.X.(*syntax.Ident); ok && "`"+id.Name+"`" == metroDefault {
						if x := defaultOf(owners[i], f.Name, len(f.Params), i); x != nil {
							s.X = cloneTree(x)
						}
					}
				}
			}
		}
	}
}

// graphCall returns the Kotlin expression that replaces a call of
// createGraph with type argument cls.
func (m *metroAnalysis) graphCall(cls *types.ClassSym) string {
	cls.Ensure()
	comp := cls.Companion
	switch {
	case comp != nil && len(comp.Methods["invoke"]) > 0:
		return fqName(cls) + ".Companion.invoke()"
	case len(cls.Statics["invoke"]) > 0:
		// Of companion-mode COMPANION_BLOCK: the graph's static invoke().
		return fqName(cls) + ".invoke()"
	}
	if cp := m.u.ext.cp; cp != nil && cp.Has(cls.Name+"$Impl") {
		// Of companion-mode NONE: Metro's Impl, which it hides.
		return "kotlin.run { @Suppress(\"DEPRECATION_ERROR\") " + metroClassName(cls) + ".Impl() }"
	}
	return fqName(cls) + ".Companion.invoke()"
}

// metroFactoryCall returns the Kotlin expression that replaces a call of
// createGraphFactory of a factory of graph g.
func metroFactoryCall(g *types.ClassSym) string {
	return "kotlin.run { " + fqName(g) + ".Companion }"
}

// kotlinTypeSrc writes type t as Kotlin, with qualified names, which
// reads the same in any file; ok is false if a class it names has no
// name there, as a local class.
func kotlinTypeSrc(t types.Type) (string, bool) {
	var s string
	switch t.K {
	case types.Unit:
		s = "kotlin.Unit"
	case types.Nothing, types.Null:
		s = "kotlin.Nothing"
	case types.Bool:
		s = "kotlin.Boolean"
	case types.Int:
		s = "kotlin.Int"
	case types.Long:
		s = "kotlin.Long"
	case types.Double:
		s = "kotlin.Double"
	case types.Char:
		s = "kotlin.Char"
	case types.Float:
		s = "kotlin.Float"
	case types.Byte:
		s = "kotlin.Byte"
	case types.Short:
		s = "kotlin.Short"
	case types.String:
		s = "kotlin.String"
	case types.Any:
		s = "kotlin.Any"
	case types.Class:
		if t.C.Local || t.C.Anonymous {
			return "", false
		}
		if t.IsFunc() {
			args := t.A.List
			var ps []string
			for _, a := range args[:len(args)-1] {
				p, ok := kotlinTypeSrc(a.T)
				if !ok {
					return "", false
				}
				ps = append(ps, p)
			}
			r, ok := kotlinTypeSrc(args[len(args)-1].T)
			if !ok {
				return "", false
			}
			s = "(" + strings.Join(ps, ", ") + ") -> " + r
			if t.C.Suspend {
				s = "suspend " + s
			}
			if t.N {
				s = "(" + s + ")?"
			}
			return s, true
		}
		s = metroClassName(t.C)
		if t.A != nil {
			var args []string
			for _, a := range t.A.List {
				if a.V == types.Star {
					args = append(args, "*")
					continue
				}
				as, ok := kotlinTypeSrc(a.T)
				if !ok {
					return "", false
				}
				switch a.V {
				case types.Out:
					as = "out " + as
				case types.In:
					as = "in " + as
				}
				args = append(args, as)
			}
			s += "<" + strings.Join(args, ", ") + ">"
		}
	case types.TypeParam, types.TypeVar:
		s = t.Param().Name
	default:
		return "", false
	}
	if t.N {
		s += "?"
	}
	return s, true
}

// metroClassName is the qualified name of a class, with Kotlin's names for
// the built-in classes that are Java's on the JVM.
func metroClassName(cls *types.ClassSym) string {
	parts := strings.Split(fqName(cls), ".")
	for i, p := range parts {
		if kotlinKeywords[p] {
			parts[i] = "`" + p + "`"
		}
	}
	return strings.Join(parts, ".")
}

var kotlinKeywords = map[string]bool{"as": true, "break": true, "class": true, "continue": true, "do": true, "else": true, "false": true,
	"for": true, "fun": true, "if": true, "in": true, "interface": true, "is": true, "null": true, "object": true, "package": true,
	"return": true, "super": true, "this": true, "throw": true, "true": true, "try": true, "typealias": true, "typeof": true,
	"val": true, "var": true, "when": true, "while": true}
