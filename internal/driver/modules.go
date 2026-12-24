package driver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/classpath"
	"github.com/barteo/kotlin-compiler-go/internal/javasrc"
)

// moduleOptions returns how the compile of opts, whose Java sources are
// javaPaths, is in the Java module system, or nil if it is only of the
// unnamed module of the class path, as without modules: its sources
// declare a named module, with a module-info.java (a Java source given
// as a file, or at the root of one of JavaSourceRoots, as kotlinc's
// Java source roots name one), or it has a module path.
func moduleOptions(opts Options, javaPaths []string) (*classpath.ModuleOptions, error) {
	var infos []string
	for _, p := range javaPaths {
		if filepath.Base(p) != "module-info.java" {
			continue
		}
		explicit := true
		for _, root := range opts.JavaSourceRoots {
			if rel, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(rel, "..") {
				// Under a source root, only at its root.
				explicit = rel == "module-info.java"
			}
		}
		if explicit && !slices.Contains(infos, p) {
			infos = append(infos, p)
		}
	}
	if len(infos) == 0 && len(opts.ModulePath) == 0 {
		return nil, nil
	}
	if len(infos) > 1 {
		var errs []error
		for _, p := range infos {
			errs = append(errs, fmt.Errorf("%s: error: too many source module declarations found", p))
		}
		return nil, errors.Join(errs...)
	}
	mo := &classpath.ModuleOptions{ModulePath: opts.ModulePath, AddModules: opts.AddModules, RequireStdlib: !opts.AllowKotlinPackage}
	if len(infos) == 1 {
		d, err := sourceModule(infos[0])
		if err != nil {
			return nil, err
		}
		mo.Source, mo.SourceFile = d, infos[0]
	}
	return mo, nil
}

// sourceModule reads the module that the module-info.java at path
// declares.
func sourceModule(path string) (*classpath.ModuleDesc, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	f, err := javasrc.Parse(path, string(src))
	if err != nil {
		return nil, err
	}
	if f.Module == nil {
		return nil, fmt.Errorf("%s: error: no module declaration", path)
	}
	m := &cf.Module{Name: f.Module.Name}
	for _, r := range f.Module.Requires {
		m.Requires = append(m.Requires, cf.ModuleRequire{Module: r.Module, Transitive: r.Transitive, Static: r.Static})
	}
	for _, e := range f.Module.Exports {
		m.Exports = append(m.Exports, cf.ModuleExport{Package: strings.ReplaceAll(e.Package, ".", "/"), To: e.To})
	}
	return classpath.NewModuleDesc(m), nil
}

// openModularClassPath opens the class path of opts as mo says: see
// classpath.OpenModules. The module graph's problems are errors, as
// kotlinc's command line reports them.
func openModularClassPath(opts Options, mo *classpath.ModuleOptions) (*classpath.Path, error) {
	jdk := opts.JDKHome
	if jdk == "" && !opts.NoJDK {
		jdk, _ = classpath.FindJDK()
	}
	cp, problems, err := classpath.OpenModules(jdk, opts.JDKRelease, mo, opts.ClassPath, opts.FriendPaths...)
	if err != nil {
		return nil, err
	}
	if len(problems) > 0 {
		cp.Close()
		var errs []error
		for _, p := range problems {
			if p.File != "" {
				errs = append(errs, fmt.Errorf("%s: error: %s", p.File, p.Msg))
			} else {
				errs = append(errs, fmt.Errorf("error: %s", p.Msg))
			}
		}
		return nil, errors.Join(errs...)
	}
	return cp, nil
}
