package classpath

import (
	"archive/zip"
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// The Java Platform Module System, as kotlinc's command line sets it up
// (its ClasspathRootsResolver, JavaModuleGraph and CliJavaModuleResolver).
//
// A compile is of a named Java module if its Java sources have a
// module-info.java (ModuleOptions.Source): then its class path is its
// module path too, as kotlinc's command line makes it, and the code sees
// the classes of the JDK's modules its module reads, directly or not,
// only. Otherwise it is of the unnamed module, which sees all of the
// JDK's modules and the modules of -Xmodule-path that -Xadd-modules adds
// to its module graph. Either way the code may use a class of a module
// only if its module reads it and it exports the class's package:
// kotlinc's JAVA_MODULE_DOES_NOT_DEPEND_ON_MODULE,
// JAVA_MODULE_DOES_NOT_READ_UNNAMED_MODULE and
// JAVA_MODULE_DOES_NOT_EXPORT_PACKAGE (see Path.ModuleAccess).

// A ModuleDesc is a Java module: its name, the modules it requires and
// the packages it exports, by internal name (java/util). An automatic
// module, a jar of the module path without a module-info class, requires
// nothing and exports all its packages.
type ModuleDesc struct {
	Name      string
	Automatic bool
	Requires  []classfile.ModuleRequire
	Exports   []classfile.ModuleExport
	// ctSym is set on a module of a ct.sym's earlier Java release, whose
	// missing dependencies the module graph leaves out.
	ctSym bool
}

// NewModuleDesc returns the module of a module-info class file's Module
// attribute.
func NewModuleDesc(m *classfile.Module) *ModuleDesc {
	return &ModuleDesc{Name: m.Name, Requires: m.Requires, Exports: m.Exports}
}

// exports reports whether m exports package pkg, by internal name, to
// all modules or, if to isn't "", to module to.
func (m *ModuleDesc) exports(pkg, to string) bool {
	if m.Automatic {
		return true
	}
	for _, e := range m.Exports {
		if e.Package != pkg {
			continue
		}
		if len(e.To) == 0 || to != "" && slices.Contains(e.To, to) {
			return true
		}
	}
	return false
}

// exportsAny reports whether m exports a package to all modules.
func (m *ModuleDesc) exportsAny() bool {
	for _, e := range m.Exports {
		if len(e.To) == 0 {
			return true
		}
	}
	return false
}

// ModuleOptions say how a compile is in the Java module system.
type ModuleOptions struct {
	// Source is the named module of the compile's module-info.java, or
	// nil for the unnamed module. SourceFile is that file, which a
	// problem of its module names.
	Source     *ModuleDesc
	SourceFile string
	// ModulePath are kotlinc's -Xmodule-path entries, jars and
	// directories, and AddModules its -Xadd-modules, the modules the
	// module graph has besides those the compile's module reads:
	// ALL-MODULE-PATH adds all of the module path's.
	ModulePath []string
	AddModules []string
	// RequireStdlib makes a named module that doesn't read kotlin.stdlib
	// a problem, as kotlinc's command line does unless
	// -Xallow-kotlin-package.
	RequireStdlib bool
}

// A ModuleProblem is an error in the module graph, which kotlinc reports
// as its command line's: a module the graph needs isn't found. File is
// the module-info.java it is of, or "".
type ModuleProblem struct {
	File string
	Msg  string
}

// modules is the module graph of a Path: see Path.setupModules.
type modules struct {
	source *ModuleDesc
	// user are the modules of the module path, by name, the source's
	// too: the first of a name. jdk are the JDK's.
	user map[string]*ModuleDesc
	jdk  map[string]*ModuleDesc
	// graph are the modules of the module graph, and hideJDK is set if
	// the JDK's modules outside it are hidden: those a named module
	// doesn't read.
	graph   map[string]bool
	hideJDK bool
	// roots are the module path's entries that are modules, in order,
	// and problems the module graph's.
	roots    []moduleRoot
	problems []ModuleProblem
}

// find returns the module of a name: the JDK's, then the module path's.
func (ms *modules) find(name string) *ModuleDesc {
	if m := ms.jdk[name]; m != nil {
		return m
	}
	return ms.user[name]
}

// allDependencies returns the modules of the graph of roots: theirs, java.base
// and the modules they require, and those that these require
// transitively, as kotlinc's JavaModuleGraph.getAllDependencies, in
// order.
func (ms *modules) allDependencies(roots []string) []string {
	var order []string
	visited := map[string]bool{}
	add := func(name string) bool {
		if visited[name] {
			return false
		}
		visited[name] = true
		order = append(order, name)
		return true
	}
	remove := func(name string) {
		delete(visited, name)
		order = slices.DeleteFunc(order, func(s string) bool { return s == name })
	}
	for _, r := range roots {
		add(r)
	}
	add("java.base")
	var dfs func(name string) bool
	dfs = func(name string) bool {
		m := ms.find(name)
		if m == nil || m.Automatic {
			return false
		}
		for _, r := range m.Requires {
			if r.Transitive && add(r.Module) {
				dfs(r.Module)
			}
		}
		return true
	}
	for _, name := range roots {
		m := ms.find(name)
		if m == nil || m.Automatic {
			continue
		}
		for _, r := range m.Requires {
			if add(r.Module) {
				// ct.sym can miss internal modules of non-transitive
				// dependencies.
				if !dfs(r.Module) && !r.Transitive && m.ctSym {
					remove(r.Module)
				}
			}
		}
	}
	return order
}

// reads reports whether module name reads module dep, as kotlinc's
// JavaModuleGraph.reads.
func (ms *modules) reads(name, dep string) bool {
	if name == dep || dep == "java.base" {
		return true
	}
	visited := map[string]bool{}
	var dfs func(n string) bool
	dfs = func(n string) bool {
		if visited[n] {
			return false
		}
		visited[n] = true
		m := ms.find(n)
		if m == nil {
			return false
		}
		if m.Automatic {
			return true
		}
		for _, r := range m.Requires {
			if r.Module == dep {
				return true
			}
			if r.Transitive && dfs(r.Module) {
				return true
			}
			// Incorrect, but kotlinc's, for compatibility (KT-66622).
			if r.Transitive && dfs(dep) {
				return true
			}
		}
		return false
	}
	m := ms.find(name)
	if m == nil {
		return false
	}
	if m.Automatic {
		return true
	}
	for _, r := range m.Requires {
		if dfs(r.Module) {
			return true
		}
	}
	return dfs(name)
}

// defaultRoots are the root modules of the unnamed module's graph:
// java.se, if the JDK has it, else its java.* modules that export a
// package to all, and its other modules that export one, as kotlinc's
// computeDefaultRootModules (JEP 261).
func (ms *modules) defaultRoots() []string {
	var roots []string
	_, hasSE := ms.jdk["java.se"]
	if hasSE {
		roots = append(roots, "java.se")
	}
	names := make([]string, 0, len(ms.jdk))
	for name := range ms.jdk {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		m := ms.jdk[name]
		if !m.exportsAny() {
			continue
		}
		if strings.HasPrefix(name, "java.") {
			if !hasSE {
				roots = append(roots, name)
			}
		} else {
			roots = append(roots, name)
		}
	}
	return roots
}

// An Access is whether the code may use a class of the class path, as
// Path.ModuleAccess says.
type Access int

const (
	// Accessible: the class's module is the code's, or the code's
	// module reads it and it exports the class's package to the code's.
	Accessible Access = iota
	// NotExported: the class's module doesn't export its package to the
	// code's module (JAVA_MODULE_DOES_NOT_EXPORT_PACKAGE).
	NotExported
	// NotRead: the code's named module doesn't read the class's module
	// (JAVA_MODULE_DOES_NOT_DEPEND_ON_MODULE).
	NotRead
	// UnnamedNotRead: the class is in the unnamed module, of the class
	// path, which the code's named module doesn't read
	// (JAVA_MODULE_DOES_NOT_READ_UNNAMED_MODULE).
	UnnamedNotRead
)

// ModuleAccess reports whether the program's code may use class name,
// by internal name, as its Java module and the class's say, and returns
// the class's module. A class of the program's sources, or of no module
// when the program is of none either, is accessible.
func (p *Path) ModuleAccess(name string) (Access, string) {
	e, ok := p.lookup(name)
	if !ok {
		if p.base != nil {
			return p.base.ModuleAccess(name)
		}
		return Accessible, ""
	}
	if e.info != nil {
		return Accessible, "" // a source file's: the program's own
	}
	ms := p.mods
	var source *ModuleDesc
	if ms != nil {
		source = ms.source
	}
	pkg := ""
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		pkg = name[:i]
	}
	var their *ModuleDesc
	if j, ok := e.src.(jdkImage); ok {
		their = j.moduleDescs()[j.moduleOf(pkg)]
		if their == nil {
			// A package of no module, or of one whose module-info isn't
			// read, as a JDK's before 12's ct.sym has.
			return Accessible, ""
		}
	} else if e.module != nil {
		their = e.module.desc
	}
	switch {
	case their == nil && source == nil:
		return Accessible, ""
	case their == nil:
		return UnnamedNotRead, ""
	case source != nil && their.Name == source.Name:
		return Accessible, ""
	case source != nil && !ms.reads(source.Name, their.Name):
		return NotRead, their.Name
	}
	to := ""
	if source != nil {
		to = source.Name
	}
	if !their.exports(pkg, to) {
		return NotExported, their.Name
	}
	return Accessible, their.Name
}

// Modular reports whether the code's Java module isn't only the unnamed
// module of a class path and the JDK: it is named, or its graph has
// modules of the module path.
func (p *Path) Modular() bool {
	if p.base != nil && p.mods == nil {
		return p.base.Modular()
	}
	return p.mods != nil && (p.mods.source != nil || len(p.mods.user) > 0)
}

// jdkVisible reports whether the JDK's class name is in a module of the
// module graph, which a named module's code sees.
func (p *Path) jdkVisible(name string) bool {
	if p.mods == nil || !p.mods.hideJDK {
		return true
	}
	pkg := ""
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		pkg = name[:i]
	}
	return p.jdkPackageVisible(pkg)
}

func (p *Path) jdkPackageVisible(pkg string) bool {
	if p.mods == nil || !p.mods.hideJDK {
		return true
	}
	m := p.image.moduleOf(pkg)
	return m == "" || p.mods.graph[m]
}

// OpenModules is OpenRelease for a compile in the Java module system, as
// mo says: the entries are its class path, and mo's module path entries
// in the module graph follow them. It returns the problems of the
// module graph, which kotlinc reports as errors.
func OpenModules(jdkHome string, release int, mo *ModuleOptions, entries []string, friends ...string) (*Path, []ModuleProblem, error) {
	p, err := openPath(jdkHome, release, entries, friends, mo)
	if err != nil {
		return nil, nil, err
	}
	return p, p.mods.problems, nil
}

// moduleRoot is an entry of the module path and its module.
type moduleRoot struct {
	path string
	desc *ModuleDesc
}

// readModuleRoots reads the modules of mo's module path, and of the
// class path entries, which a named module's module path has too: the
// classes of the entries are given theirs as they are indexed. It is
// called before the entries are indexed.
func (p *Path) readModuleRoots(mo *ModuleOptions, entries []string) error {
	ms := &modules{source: mo.Source, user: map[string]*ModuleDesc{}}
	p.mods = ms
	p.rootModules = map[string]*ModuleDesc{}
	add := func(path string, classPath bool) error {
		d, err := readModuleRoot(path)
		if err != nil {
			return fmt.Errorf("module path: %s: %w", path, err)
		}
		if d != nil {
			ms.roots = append(ms.roots, moduleRoot{path, d})
			if classPath {
				p.rootModules[filepath.Clean(path)] = d
			}
		}
		return nil
	}
	if mo.Source != nil {
		for _, e := range entries {
			if err := add(e, true); err != nil {
				return err
			}
		}
	}
	for _, e := range mo.ModulePath {
		if err := add(e, false); err != nil {
			return err
		}
	}
	// The source module, then the module path's, the first of a name.
	if mo.Source != nil {
		ms.user[mo.Source.Name] = mo.Source
	}
	for _, r := range ms.roots {
		if _, dup := ms.user[r.desc.Name]; !dup {
			ms.user[r.desc.Name] = r.desc
		}
	}
	return nil
}

// resolveModules works out the module graph, once the JDK is open, and
// returns the module path entries in it that the class path entries
// aren't, which the path indexes after them.
func (p *Path) resolveModules(mo *ModuleOptions, entries []string) (extra []string) {
	ms := p.mods
	ms.jdk = map[string]*ModuleDesc{}
	if p.image != nil {
		ms.jdk = p.image.moduleDescs()
	}
	allModulePath := slices.Contains(mo.AddModules, "ALL-MODULE-PATH")
	var add []string
	for _, m := range mo.AddModules {
		if m != "ALL-MODULE-PATH" {
			add = append(add, m)
		}
	}
	var rootNames []string
	switch {
	case allModulePath && mo.Source != nil:
		ms.problems = append(ms.problems, ModuleProblem{Msg: "-Xadd-modules=ALL-MODULE-PATH can only be used when compiling the unnamed module"})
		return nil
	case mo.Source != nil:
		rootNames = append([]string{mo.Source.Name}, add...)
	case allModulePath:
		for _, r := range ms.roots {
			rootNames = append(rootNames, r.desc.Name)
		}
	default:
		if len(ms.jdk) == 0 && len(ms.user) == 0 {
			return nil
		}
		rootNames = append(ms.defaultRoots(), add...)
	}
	deps := ms.allDependencies(rootNames)
	automatic := false
	for _, name := range deps {
		if m := ms.find(name); m != nil && m.Automatic {
			automatic = true
		}
	}
	if automatic {
		// If an automatic module is in the graph, all are.
		for _, r := range ms.roots {
			if r.desc.Automatic && !slices.Contains(deps, r.desc.Name) {
				deps = append(deps, r.desc.Name)
			}
		}
	}
	ms.graph = map[string]bool{}
	for _, name := range deps {
		ms.graph[name] = true
		if ms.find(name) == nil {
			ms.problems = append(ms.problems, ModuleProblem{Msg: fmt.Sprintf("module %s cannot be found in the module graph", name)})
		}
	}
	if mo.Source != nil && mo.RequireStdlib && !ms.reads(mo.Source.Name, "kotlin.stdlib") {
		ms.problems = append(ms.problems, ModuleProblem{File: mo.SourceFile, Msg: "the Kotlin standard library is not found in the module graph. Please ensure you have the 'requires kotlin.stdlib' clause in your module definition"})
	}
	ms.hideJDK = mo.Source != nil
	// The module path's modules of the graph that the class path doesn't
	// have: the first of each name.
	for _, r := range ms.roots {
		clean := filepath.Clean(r.path)
		if _, onClassPath := p.rootModules[clean]; onClassPath {
			continue
		}
		if ms.graph[r.desc.Name] && ms.user[r.desc.Name] == r.desc && !slices.Contains(extra, r.path) {
			p.rootModules[clean] = r.desc
			extra = append(extra, r.path)
		}
	}
	return extra
}

// entryModule returns the module of the classes of the class path entry
// root, whose module-info class, if at its root, m reads: the module of
// the module system the entry is, if it is one.
func (p *Path) entryModule(root string, m *Module) *Module {
	if d := p.rootModules[filepath.Clean(root)]; d != nil {
		return &Module{info: moduleInfoOf(m), desc: d}
	}
	return m
}

// moduleInfoOf returns the function that reads the module-info of module
// m, or nil.
func moduleInfoOf(m *Module) func() (*classfile.Info, error) {
	if m == nil {
		return nil
	}
	return m.info
}

// readModuleRoot returns the module of a module path entry: a jar's or
// a directory's module-info class, or for a jar without one an automatic
// module, named by its manifest's Automatic-Module-Name or its file's
// name. A directory without one isn't a module: it returns nil.
func readModuleRoot(path string) (*ModuleDesc, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		data, err := os.ReadFile(filepath.Join(path, "module-info.class"))
		if err != nil {
			return nil, nil
		}
		m, err := classfile.ReadModule(data)
		if err != nil {
			return nil, err
		}
		return NewModuleDesc(m), nil
	}
	f, err := acquireJar(path, fi)
	if err != nil {
		return nil, err
	}
	defer files.release(f)
	return jarModule(path, f.jar.r)
}

// jarModule returns the module of the jar at path, which z reads: see
// readModuleRoot. A multi-release jar's module-info class may be one of
// its versions', the earliest from 9.
func jarModule(path string, z *zip.ReadCloser) (*ModuleDesc, error) {
	var root, manifest *zip.File
	versioned := map[int]*zip.File{}
	for _, f := range z.File {
		switch {
		case f.Name == "module-info.class":
			root = f
		case f.Name == "META-INF/MANIFEST.MF":
			manifest = f
		case strings.HasPrefix(f.Name, "META-INF/versions/") && strings.HasSuffix(f.Name, "/module-info.class"):
			v, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(f.Name, "META-INF/versions/"), "/module-info.class"))
			if err == nil && v >= 9 {
				versioned[v] = f
			}
		}
	}
	var attrs map[string]string
	if manifest != nil {
		if data, err := readZip(manifest); err == nil {
			attrs = manifestAttrs(data)
		}
	}
	mi := root
	if mi == nil && strings.EqualFold(attrs["Multi-Release"], "true") && len(versioned) > 0 {
		vs := make([]int, 0, len(versioned))
		for v := range versioned {
			vs = append(vs, v)
		}
		mi = versioned[slices.Min(vs)]
	}
	if mi != nil {
		data, err := readZip(mi)
		if err != nil {
			return nil, err
		}
		m, err := classfile.ReadModule(data)
		if err != nil {
			return nil, err
		}
		return NewModuleDesc(m), nil
	}
	name := attrs["Automatic-Module-Name"]
	if name == "" {
		name = automaticModuleName(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	}
	if name == "" {
		return nil, fmt.Errorf("cannot infer automatic module name for the file")
	}
	return &ModuleDesc{Name: name, Automatic: true}, nil
}

// manifestAttrs reads the main attributes of a jar's manifest.
func manifestAttrs(data []byte) map[string]string {
	attrs := map[string]string{}
	key := ""
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			break // the main section ends
		}
		if strings.HasPrefix(line, " ") && key != "" {
			attrs[key] += line[1:]
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(k)
		attrs[key] = strings.TrimSpace(v)
	}
	return attrs
}

var (
	versionSuffix = regexp.MustCompile(`-(\d+(\.|$))`)
	nonAlnum      = regexp.MustCompile(`[^A-Za-z0-9]`)
	repeatedDots  = regexp.MustCompile(`\.{2,}`)
)

// automaticModuleName derives an automatic module's name from its jar's
// name without the .jar, as java.lang.module.ModuleFinder (and
// IntelliJ's LightJavaModule.moduleName) does: the version, from a - and
// a digit, is dropped, and characters but letters and digits become
// dots.
func automaticModuleName(name string) string {
	if loc := versionSuffix.FindStringIndex(name); loc != nil {
		name = name[:loc[0]]
	}
	name = nonAlnum.ReplaceAllString(name, ".")
	name = repeatedDots.ReplaceAllString(name, ".")
	name = strings.Trim(name, ".")
	if name != "" && unicode.IsDigit(rune(name[0])) {
		return ""
	}
	return name
}

// readJDKModules reads the module-info classes infos of a JDK's image
// src, by module name: a module whose module-info can't be read isn't
// one of them. ctSym marks those of a ct.sym's earlier release.
func readJDKModules(src source, infos map[string]entry, ctSym bool) map[string]*ModuleDesc {
	ms := map[string]*ModuleDesc{}
	for name, e := range infos {
		data, err := src.read(&e)
		if err != nil {
			continue
		}
		m, err := classfile.ReadModule(data)
		if err != nil || m.Name != name {
			continue
		}
		d := NewModuleDesc(m)
		d.ctSym = ctSym
		ms[name] = d
	}
	return ms
}
