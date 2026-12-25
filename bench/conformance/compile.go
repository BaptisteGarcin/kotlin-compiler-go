package main

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// A diag is an error kc reported.
type diag struct {
	file    string // as the test names it
	line    int
	feature string // the unsupported feature, or ""
	msg     string
	name    string // the diagnostic's name, if kc knows it: a warning's
}

// compileResult is what compiling a test's modules came to.
type compileResult struct {
	ok      bool
	diags   []diag
	warns   []diag // kc's warnings (see warnings.go)
	crash   string // kc's panic: its message and where
	other   string // another failure: the last line kc wrote
	javac   string // javac's errors compiling the Java sources against kc's classes
	outDirs []string
	// tried are the names of the files of the modules it compiled, or
	// tried to: the modules after one that failed aren't compiled.
	tried map[string]bool
	// dropped are the lines of the code kc's recovery from syntax errors
	// left out, and so didn't check, by file (kc -features's dropped
	// lines).
	dropped map[string][]lineSpan
}

// lineSpan is the lines from one to another, both included.
type lineSpan struct{ from, to int }

// compiler compiles the test's modules into dir, each against the ones
// before it, with kc, or with kotlinc for the harness's self-check.
type compiler struct {
	kc      string   // the kc binary
	kotlinc string   // the kotlinc command, used instead of kc if set
	libs    []string // the standard library and kotlin-test
	reflect string
	javac   string // compiles the Java sources of a module others depend on
	timeout time.Duration
	// servers, if set, run kc's compiles, instead of a process each.
	servers *kcPool
	// annotations is the JetBrains annotations jar, which the test
	// infrastructure puts on every module's class path, if set.
	annotations string
	// minimalStdlib is the minimal standard library that a diagnostics
	// test without WITH_STDLIB compiles against (see writeMinimalStdlib).
	minimalStdlib string
	// mockJDK is the directory of the mock JDK's classes that a
	// diagnostics test without FULL_JDK compiles against before the JDK's
	// (see writeMockJDKClasses).
	mockJDK string
	// annotationsJVM is kotlin-annotations-jvm.jar, which a test with
	// WITH_KOTLIN_JVM_ANNOTATIONS compiles against, if set.
	annotationsJVM string
	// jvmTarget is the -jvm-target of the modules without a JVM_TARGET
	// directive, if set.
	jvmTarget string
	// language is the -language-version of the modules, if not the
	// compiler's default.
	language string
	// foreign is the class path of the third-party annotations of each
	// directory of foreignSuite, by its path (buildForeign).
	foreign map[string][]string
	// checkerSets is set to enable kotlinc's extra and experimental
	// checkers as the diagnostics tests' infrastructure does: see
	// checkerFlags.
	checkerSets bool
}

// libraries says which of the libraries a test compiles against.
type libraries struct {
	stdlib bool // the standard library and kotlin-test
	// minimal is set for the minimal standard library instead of
	// stdlib's (see writeMinimalStdlib).
	minimal bool
	// mockJDK is set for the mock JDK's classes that differ from the
	// JDK's (mockJDKClasses), for a test without FULL_JDK.
	mockJDK bool
	// annotationsJVM is set for kotlin-annotations-jvm
	// (WITH_KOTLIN_JVM_ANNOTATIONS).
	annotationsJVM bool
	reflect        bool
	// javaLast is set for compiling the last module's Java sources too,
	// with javac after kc, as the box mode runs them.
	javaLast bool
	optIns   []string // the opt-ins the test infrastructure gives it
	// foreign is the class path of the third-party annotations a
	// foreignAnnotationsTests test compiles against (foreignFor).
	foreign []string
}

// compile writes the test's files and extra into dir and compiles them.
// extra are files added to every module, such as helpers: the test
// infrastructure adds them to each module the directives apply to, and
// those at the top of a test apply to all.
func (c *compiler) compile(t *test, dir string, extra []*srcFile, libs libraries) (*compileResult, error) {
	res := &compileResult{tried: map[string]bool{}}
	byPath := map[string]string{}
	common, last := commonModules(t)
	for mi, m := range t.modules {
		if common[m.name] {
			// Compiled as a fragment of the platform modules that depend
			// on it.
			res.outDirs = append(res.outDirs, "")
			continue
		}
		src := filepath.Join(dir, fmt.Sprintf("m%d", mi), "src")
		out := filepath.Join(dir, fmt.Sprintf("m%d", mi), "out")
		files := append(m.files[:len(m.files):len(m.files)], extra...)
		// A platform module's compilation has the files of the common
		// modules it depends on (dependsOn), each a fragment of its own.
		frags := fragmentsOf(t, m)
		fragOf := map[*srcFile]string{}
		if len(frags) > 1 {
			files = nil
			for _, fm := range frags {
				for _, f := range fm.files {
					fragOf[f] = fm.name
				}
				files = append(files, fm.files...)
			}
			// The helpers go in the most common fragment.
			for _, f := range extra {
				fragOf[f] = frags[len(frags)-1].name
			}
			files = append(files, extra...)
		}
		var paths, javas []string
		var fragSources []string
		kotlin := false
		for _, f := range files {
			res.tried[f.name] = true
			p := filepath.Join(src, filepath.FromSlash(f.name))
			if fm, ok := fragOf[f]; ok && fm != m.name {
				p = filepath.Join(src, "_"+fm, filepath.FromSlash(f.name))
			}
			if fm, ok := fragOf[f]; ok && !isJava(f) {
				fragSources = append(fragSources, fm+":"+p)
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return nil, err
			}
			if err := os.WriteFile(p, []byte(f.text), 0o644); err != nil {
				return nil, err
			}
			paths = append(paths, p)
			byPath[p] = f.name
			if isJava(f) {
				javas = append(javas, p)
			} else {
				kotlin = true
			}
		}
		if err := os.MkdirAll(out, 0o755); err != nil {
			return nil, err
		}
		// The third-party annotations come first: java8-annotations has
		// its own org.jetbrains.annotations, whose @NotNull and @Nullable
		// are type annotations (TYPE_USE), as the tests read them, which
		// annotations-13.0's copies would hide.
		cp := slices.Clone(libs.foreign)
		if libs.mockJDK && c.mockJDK != "" {
			cp = append(cp, c.mockJDK)
		}
		if c.annotations != "" {
			cp = append(cp, c.annotations)
		}
		switch {
		case libs.minimal:
			cp = append(cp, c.minimalStdlib)
		case libs.stdlib:
			cp = append(cp, c.libs...)
		}
		if libs.annotationsJVM && c.annotationsJVM != "" {
			cp = append(cp, c.annotationsJVM)
		}
		if libs.reflect {
			cp = append(cp, c.reflect)
		}
		var deps, friends []string
		for _, fm := range frags {
			d, f := moduleDeps(t.modules[:mi], res.outDirs, fm)
			for _, o := range d {
				if !slices.Contains(deps, o) {
					deps = append(deps, o)
				}
			}
			friends = append(friends, f...)
		}
		// A module that the test infrastructure compiles as a Java module
		// without a module-info.java (FORCE_COMPILE_AS_JAVA_MODULE), the
		// unnamed module, reads its dependencies from the module path
		// only, and ADDITIONAL_JAVA_MODULES adds modules to its graph
		// (-Xadd-modules). A named module's class path is its module path
		// too, as kotlinc's command line makes it.
		var modulePath []string
		if hasDirective(t, m, "FORCE_COMPILE_AS_JAVA_MODULE") && len(javaModuleRoots(javas)) == 0 {
			modulePath = deps
		} else {
			cp = append(cp, deps...)
		}
		args := []string{"-d", out, "-module-name", m.name}
		if len(modulePath) > 0 {
			args = append(args, "-Xmodule-path="+strings.Join(modulePath, string(os.PathListSeparator)))
		}
		if add := moduleDirective(t, m, "ADDITIONAL_JAVA_MODULES"); add != "" {
			args = append(args, "-Xadd-modules="+strings.Join(strings.Fields(strings.ReplaceAll(add, ",", " ")), ","))
		}
		// javac, which compiles the module's Java sources, reads the
		// module path's classes from its class path, as before.
		javacCP := slices.Concat(cp, modulePath)
		if len(frags) > 1 {
			var names, refines []string
			for _, fm := range frags {
				names = append(names, fm.name)
				for _, d := range fm.dependsOn {
					refines = append(refines, fm.name+":"+d)
				}
			}
			args = append(args, "-Xmulti-platform", "-Xfragments="+strings.Join(names, ","), "-Xfragment-refines="+strings.Join(refines, ","))
			if t.has("LENIENT_MODE") {
				args = append(args, "-XXlenient-mode")
			}
			if len(fragSources) > 0 {
				args = append(args, "-Xfragment-sources="+strings.Join(fragSources, ","))
			}
		}
		if len(cp) > 0 {
			args = append(args, "-cp", strings.Join(cp, string(os.PathListSeparator)))
		}
		name := c.kc
		friendFlag := "-friend-paths"
		if c.kotlinc != "" {
			name = c.kotlinc
			friendFlag = "-Xfriend-paths"
			args = append(args, "-no-stdlib", "-no-reflect", "-nowarn")
		} else {
			args = append(args, "-features", "-j", "1")
			if c.checkerSets {
				args = append(args, checkerFlags(t, m)...)
			}
		}
		if len(friends) > 0 {
			args = append(args, friendFlag+"="+strings.Join(friends, ","))
		}
		for _, o := range libs.optIns {
			args = append(args, "-opt-in="+o)
		}
		if mode := jvmDefaultMode(t, m); mode != "" {
			args = append(args, "-jvm-default="+mode)
		}
		args = append(args, explicitAPIFlags(t, m)...)
		args = append(args, languageFlags(t, m)...)
		if !t.has("ENABLE_EXPECT_ACTUAL_CLASSES_WARNING") {
			// The test infrastructure mutes the warning that expect and
			// actual classes are in Beta, unless a test asks for it.
			args = append(args, "-Xexpect-actual-classes")
		}
		if len(frags) == 1 && slices.Contains(args, "-XXLanguage:+MultiPlatformProjects") {
			// A multiplatform test of one module: a fragment that no other
			// refines, whose expect declarations need no actual ones, as
			// in the test infrastructure.
			var srcs []string
			for _, p := range paths {
				if !strings.HasSuffix(p, ".java") {
					srcs = append(srcs, m.name+":"+p)
				}
			}
			args = append(args, "-Xfragments="+m.name)
			if len(srcs) > 0 {
				args = append(args, "-Xfragment-sources="+strings.Join(srcs, ","))
			}
		}
		if t.has("SEPARATE_KMP_COMPILATION") && (len(frags) > 1 || slices.Contains(args, "-XXLanguage:+MultiPlatformProjects")) {
			// The test infrastructure's separate compilation scheme, of
			// the platform's compilation (not a metadata one, which the
			// tests' .ll.kt variants describe).
			args = append(args, "-Xseparate-kmp-compilation")
		}
		if allowsKotlinPackage(t) {
			args = append(args, "-Xallow-kotlin-package")
		}
		args = append(args, jsr305Flags(t)...)
		args = append(args, jspecifyFlags(t)...)
		args = append(args, nullabilityFlags(t)...)
		args = append(args, assertionsFlags(t)...)
		if v := moduleDirective(t, m, "API_VERSION"); v != "" && v != "LATEST" {
			args = append(args, "-api-version", v)
		}
		if t.anyOf("LAMBDAS", "CLASS") {
			args = append(args, "-Xlambdas=class")
		}
		if t.anyOf("SAM_CONVERSIONS", "CLASS") {
			args = append(args, "-Xsam-conversions=class")
		}
		if hasDirective(t, m, "JVM_EXPOSE_BOXED") {
			args = append(args, "-Xjvm-expose-boxed")
		}
		if hasDirective(t, m, "EMIT_JVM_TYPE_ANNOTATIONS") {
			args = append(args, "-Xemit-jvm-type-annotations")
		}
		if mode := returnValueMode(t, m); mode != "" {
			args = append(args, "-Xreturn-value-checker="+mode)
		}
		target := moduleDirective(t, m, "JVM_TARGET")
		if target == "" {
			target = c.jvmTarget
		}
		// The API of an earlier Java release, as the test's JDK_RELEASE
		// or JDK has it. Its JVM target is the release's, as kotlinc's
		// -Xjdk-release makes it, unless the module's is the release's
		// too: the test infrastructure sets JDK_RELEASE alone, which
		// kotlinc's command line refuses with another -jvm-target.
		release := jdkRelease(t, m, target)
		if release != "" {
			args = append(args, "-Xjdk-release="+release)
			if target != release && !(target == "1.8" && slices.Contains([]string{"6", "1.6", "7", "1.7", "8", "1.8"}, release)) {
				target = ""
			}
		}
		if target != "" {
			args = append(args, "-jvm-target", target)
		}
		if c.language != "" {
			args = append(args, "-language-version", c.language)
		}
		// The Java sources are a source root, the module's directory, as
		// the test infrastructure's java-sources directory: kotlinc finds
		// a Java class there only in the file its name puts it in. With
		// module-info.java files, the source roots are their directories,
		// one a named Java module, as the test infrastructure's
		// addJavaSourceRootsByJavaModules makes them.
		if roots := javaModuleRoots(javas); len(roots) > 0 {
			args = append(args, "-Xjava-source-roots="+strings.Join(roots, ","))
		} else if len(javas) > 0 {
			args = append(args, "-Xjava-source-roots="+src)
		}
		for _, p := range paths {
			if !strings.HasSuffix(p, ".java") {
				args = append(args, p)
			}
		}
		// The Java sources of a module the next ones depend on are
		// compiled with javac, after the Kotlin ones, as the test
		// infrastructure does; those of the last module are only read.
		later := mi < last
		javaAfter := len(javas) > 0 && (later || libs.javaLast)
		if !kotlin {
			res.outDirs = append(res.outDirs, out)
			if !later && javaAfter {
				if msg, err := c.javacErrors(out, append(javacCP, out), javas); err != nil || msg != "" {
					res.javac = msg
					return res, err
				}
			}
			if later && len(javas) > 0 {
				if err := c.compileJava(out, javacCP, javas); err != nil {
					return nil, err
				}
				if !t.fullJDK() {
					if err := shadowMockJDK(out); err != nil {
						return nil, err
					}
				}
			}
			continue
		}
		output, failed, timedOut := c.run(name, args)
		res.outDirs = append(res.outDirs, out)
		// What the compiler said, without the directory's name, for
		// comparing two runs kept with -keep.
		kept := "test: " + t.path + "\n" + strings.ReplaceAll(output, dir, "")
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("m%d", mi), "compiler.out"), []byte(kept), 0o644); err != nil {
			return nil, err
		}
		if c.kotlinc == "" {
			res.warns = append(res.warns, kcWarnings(output, byPath)...)
		}
		if !failed {
			switch {
			case later && len(javas) > 0:
				if err := c.compileJava(out, append(javacCP, out), javas); err != nil {
					return nil, err
				}
			case javaAfter:
				// The test's own Java sources, which call the Kotlin
				// classes: javac's errors are kc's, as a missing member.
				if msg, err := c.javacErrors(out, append(javacCP, out), javas); err != nil || msg != "" {
					res.javac = msg
					return res, err
				}
			}
			continue
		}
		if timedOut {
			res.crash = "timed out"
			return res, nil
		}
		if c.kotlinc != "" {
			if res.other = kotlincError(output, usesCheckType(t)); res.other == "" {
				continue
			}
			return res, nil
		}
		parseKcOutput(output, byPath, res)
		return res, nil
	}
	res.ok = true
	return res, nil
}

// run runs the compiler command name with args, on a server if there
// are servers, and returns its output and whether it failed or timed
// out.
func (c *compiler) run(name string, args []string) (out string, failed, timedOut bool) {
	if c.servers != nil && c.kotlinc == "" {
		code, out, timedOut := c.servers.compile(args, c.timeout)
		return out, code != 0, timedOut
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdout = &stderr
	err := cmd.Run()
	return stderr.String(), err != nil, ctx.Err() != nil
}

// javaModuleRoots returns the directories of the module-info.java files
// among the Java sources javas.
func javaModuleRoots(javas []string) []string {
	var roots []string
	for _, p := range javas {
		if filepath.Base(p) == "module-info.java" {
			roots = append(roots, filepath.Dir(p))
		}
	}
	return roots
}

// compileJava compiles the Java sources javas against the class path cp
// into out. Sources with a module-info.java are a named Java module,
// which reads the directories of cp that are named modules, with a
// module-info.class, from the module path.
func (c *compiler) compileJava(out string, cp, javas []string) error {
	args := []string{"-d", out, "-nowarn", "-proc:none"}
	if roots := javaModuleRoots(javas); len(roots) > 0 {
		var mp, rest []string
		for _, e := range cp {
			if e == out {
				continue
			}
			if namedModule(e) {
				mp = append(mp, e)
			} else {
				rest = append(rest, e)
			}
		}
		if len(mp) > 0 {
			args = append(args, "--module-path", strings.Join(mp, string(os.PathListSeparator)))
		}
		cp = rest
		// The module's Kotlin classes, which kc compiled into out, are
		// the module's too, as its packages that only they are in,
		// which its module-info.java may export.
		if name := moduleName(roots[0]); name != "" && hasClasses(out) {
			args = append(args, "--patch-module", name+"="+out)
		}
	}
	if len(cp) > 0 {
		args = append(args, "-cp", strings.Join(cp, string(os.PathListSeparator)))
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()
	b, err := exec.CommandContext(ctx, c.javac, append(args, javas...)...).CombinedOutput()
	if m := packageInModule.FindSubmatch(b); err != nil && m != nil {
		// A source of a package of the JDK's modules, as a library's
		// java.util.Date, which javac compiles only as a patch of the
		// module, from its source root.
		if root := sourceRoot(javas); root != "" {
			args = append(args, "--patch-module", string(m[1])+"="+root)
			b, err = exec.CommandContext(ctx, c.javac, append(args, javas...)...).CombinedOutput()
		}
	}
	if err != nil {
		return fmt.Errorf("javac: %v\n%s", err, b)
	}
	return nil
}

// namedModule reports whether the class path entry e, a jar or a
// directory, is a named Java module: it has a module-info.class, at its
// root or, in a multi-release jar, among its versions' classes.
func namedModule(e string) bool {
	if _, err := os.Stat(filepath.Join(e, "module-info.class")); err == nil {
		return true
	}
	if !strings.HasSuffix(e, ".jar") {
		return false
	}
	z, err := zip.OpenReader(e)
	if err != nil {
		return false
	}
	defer z.Close()
	for _, f := range z.File {
		if f.Name == "module-info.class" || strings.HasPrefix(f.Name, "META-INF/versions/") && strings.HasSuffix(f.Name, "/module-info.class") {
			return true
		}
	}
	return false
}

// moduleName returns the name of the module that the module-info.java
// in the directory root declares, or "".
func moduleName(root string) string {
	b, err := os.ReadFile(filepath.Join(root, "module-info.java"))
	if err != nil {
		return ""
	}
	if m := moduleDecl.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

var moduleDecl = regexp.MustCompile(`(?m)^\s*(?:open\s+)?module\s+([\w.]+)`)

// hasClasses reports whether the directory dir has a class file.
func hasClasses(dir string) bool {
	found := false
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".class") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// javacErrors compiles the Java sources javas against the class path cp
// into out, as compileJava does, and returns javac's errors if it fails
// on the sources. err is set only if javac couldn't run.
func (c *compiler) javacErrors(out string, cp, javas []string) (msg string, err error) {
	err = c.compileJava(out, cp, javas)
	if err == nil {
		return "", nil
	}
	m := err.Error()
	if !strings.Contains(m, ".java:") {
		return "", err
	}
	return m, nil
}

// shadowMockJDK removes from a library's class directory out the classes
// of the JDK's packages it declares again, as a library's
// java.util.Date, which a test without FULL_JDK doesn't see: the test
// infrastructure's mock JDK, a jar, comes before the library on its
// class path, and kotlinc finds the JDK's class. (Given a JDK of modules,
// as the harness gives kc, kotlinc finds the library's.) The packages
// the mock JDK doesn't have (mockJDKMissing) stay.
func shadowMockJDK(out string) error {
	for _, top := range []string{"java", "javax"} {
		root := filepath.Join(out, top)
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) && p == root {
					return filepath.SkipDir
				}
				return err
			}
			rel, _ := filepath.Rel(out, filepath.Dir(p))
			if d.IsDir() || !strings.HasSuffix(p, ".class") || mockJDKMissing[strings.ReplaceAll(filepath.ToSlash(rel), "/", ".")] {
				return nil
			}
			return os.Remove(p)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// packageInModule matches javac's error for a source of a package of a
// module of the JDK.
var packageInModule = regexp.MustCompile(`package exists in another module: ([\w.]+)`)

// sourceRoot returns the directory that the Java sources javas are in by
// their packages, or "" if they aren't all in one.
func sourceRoot(javas []string) string {
	root := ""
	for _, j := range javas {
		b, err := os.ReadFile(j)
		if err != nil {
			return ""
		}
		dir := filepath.Dir(j)
		if m := javaPackage.FindSubmatch(b); m != nil {
			pkg := filepath.FromSlash(strings.ReplaceAll(string(m[1]), ".", "/"))
			d, ok := strings.CutSuffix(dir, string(filepath.Separator)+pkg)
			if !ok {
				return ""
			}
			dir = d
		}
		if root != "" && root != dir {
			return ""
		}
		root = dir
	}
	return root
}

// javaPackage matches a Java source's package declaration.
var javaPackage = regexp.MustCompile(`(?m)^\s*package\s+([\w.]+)\s*;`)

// parseKcOutput reads the diagnostics kc -features printed, or its
// panic.
func parseKcOutput(out string, byPath map[string]string, res *compileResult) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "panic: ") || strings.HasPrefix(line, "fatal error: ") {
			res.crash = panicWhere(lines[i:])
			return
		}
	}
	for _, line := range lines {
		if d, warning, ok := parseKcLine(line, byPath); ok && !warning {
			res.diags = append(res.diags, d)
		}
		parseDropped(line, byPath, res)
	}
	if len(res.diags) == 0 {
		res.other = lines[len(lines)-1]
	}
}

// parseDropped reads a line kc -features printed of code that recovery
// from syntax errors left out: the path, the span, from-to, and
// "dropped".
func parseDropped(line string, byPath map[string]string, res *compileResult) {
	f := strings.Split(line, "\t")
	if len(f) != 3 || f[2] != "dropped" {
		return
	}
	var from, fromCol, to, toCol int
	if n, _ := fmt.Sscanf(f[1], "%d:%d-%d:%d", &from, &fromCol, &to, &toCol); n != 4 {
		return
	}
	if toCol == 1 && to > from {
		to-- // the span ends at the start of the line
	}
	file := byPath[f[0]]
	if file == "" {
		file = filepath.Base(f[0])
	}
	if res.dropped == nil {
		res.dropped = map[string][]lineSpan{}
	}
	res.dropped[file] = append(res.dropped[file], lineSpan{from, to})
}

// panicWhere returns a panic's message and the innermost function of
// kc's it was in, with the line, from the panic's output.
func panicWhere(lines []string) string {
	msg := strings.TrimPrefix(strings.TrimPrefix(lines[0], "panic: "), "fatal error: ")
	msg = strings.TrimSuffix(msg, " [recovered, repanicked]")
	msg = strings.TrimSuffix(msg, " [recovered]")
	for j := 0; j+1 < len(lines); j++ {
		if strings.HasPrefix(lines[j], "github.com/barteo/kotlin-compiler-go/internal/") {
			fn, _, _ := strings.Cut(strings.TrimPrefix(lines[j], "github.com/barteo/kotlin-compiler-go/internal/"), "(0x")
			if i := strings.LastIndexByte(fn, '('); i > 0 && strings.HasSuffix(fn, ")") {
				fn = fn[:i] // the arguments
			}
			loc, _, _ := strings.Cut(strings.TrimSpace(lines[j+1]), " ")
			return msg + " in " + fn + " (" + filepath.Base(loc) + ")"
		}
	}
	return msg
}

// kotlincError returns the first error kotlinc reported, or "" if all
// are the test infrastructure's: the CHECK_TYPE helpers, and the tests
// that call them (checkType), use names (_) that kotlinc rejects outside
// it. A test without them that uses such a name expects the error.
func kotlincError(out string, checkType bool) string {
	ignored := false
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "error:") {
			if strings.Contains(line, "/src/helpers/") || checkType && strings.Contains(line, "error: names _, __, ___") {
				ignored = true
				continue
			}
			return line
		}
	}
	if ignored {
		return ""
	}
	return strings.TrimSpace(out)
}

// usesCheckType reports whether the test adds the CHECK_TYPE helpers.
func usesCheckType(t *test) bool { return t.has("CHECK_TYPE") || t.has("CHECK_TYPE_WITH_EXACT") }

// progress prints how many tests are done, every 500.
func progress(done int64, total int) {
	if done%500 == 0 || done == int64(total) {
		fmt.Fprintf(os.Stderr, "%d/%d\n", done, total)
	}
}

// parseFeatures parses the files with kc's parser, with error recovery,
// and returns the errors: the unsupported features, as the parser stops
// at the first in kc itself, and syntax kc doesn't parse.
func parseFeatures(files []*srcFile) []diag {
	var ds []diag
	for _, f := range files {
		if isJava(f) {
			continue
		}
		for _, e := range parseAll(f) {
			ds = append(ds, diag{file: f.name, line: e.Pos.Line, feature: e.Feature, msg: e.Msg})
		}
	}
	return ds
}

// parseAll returns the errors of syntax.ParseAll, or none if it panics,
// as it can on an error outside the declarations it recovers in. kc
// itself then reports the error.
func parseAll(f *srcFile) (errs []*syntax.Error) {
	defer func() {
		if recover() != nil {
			errs = nil
		}
	}()
	_, errs = syntax.ParseAll(f.name, f.text)
	return errs
}

// unsupportedKeys returns the keys of the unsupported features among ds,
// and of the parse errors that aren't about a feature, without
// duplicates. A checker error without a name that says something isn't
// supported but names no feature counts as one, keyed by its message.
func unsupportedKeys(ds []diag, parse bool) []string {
	var keys []string
	seen := map[string]bool{}
	for _, d := range ds {
		k := d.feature
		switch {
		case k != "":
		case parse:
			k = "parse error: " + template(d.msg)
		case strings.Contains(d.msg, "not supported") && d.name == "":
			// A named error is one of kotlinc's, as its
			// ANNOTATION_ARGUMENT_WITH_CONTROL_FLOW_NOT_SUPPORTED.
			k = "checker: " + template(d.msg)
		default:
			continue
		}
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	return keys
}

var templates = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`'[^']*'`), "'_'"},
	{regexp.MustCompile(`"[^"]*"`), `"_"`},
	{regexp.MustCompile(`: [^ ]+$`), ": _"},
	{regexp.MustCompile(`(class file|in class) \S+`), "$1 _"},
	{regexp.MustCompile(`takes? \(.*\)$`), "take (_)"},
	{regexp.MustCompile(`type is .* but .* was expected`), "type is _ but _ was expected"},
	{regexp.MustCompile(`of type \S+`), "of type _"},
	{regexp.MustCompile(`takes \d+ arguments`), "takes n arguments"},
	{regexp.MustCompile(`the \d+ candidates`), "the n candidates"},
	{regexp.MustCompile(`\d+ candidates`), "n candidates"},
	{regexp.MustCompile(`\d+`), "n"},
}

// template replaces the names, types and counts in a message with _ or
// n, so that messages about different names group together. (As
// bench/survey's, which this copies, with numbers too.)
func template(msg string) string {
	for _, t := range templates {
		msg = t.re.ReplaceAllString(msg, t.repl)
	}
	return msg
}

// moduleDeps returns the class path of m's output directories of the
// modules before it, outs[i] being mods[i]'s, and those of them that
// are its friends. As the test infrastructure's, the class path holds
// commonModules returns the names of t's modules that a later one depends
// on (dependsOn), which are compiled as fragments of the platform modules
// that do, not on their own, and the index of the last module compiled.
func commonModules(t *test) (map[string]bool, int) {
	common := map[string]bool{}
	for _, m := range t.modules {
		for _, d := range m.dependsOn {
			common[d] = true
		}
	}
	last := len(t.modules) - 1
	for last > 0 && common[t.modules[last].name] {
		last--
	}
	return common, last
}

// fragmentsOf returns the modules whose files are fragments of m's
// compilation: m, then those it depends on (dependsOn), directly or not,
// the most common last.
func fragmentsOf(t *test, m *module) []*module {
	out := []*module{m}
	for i := 0; i < len(out); i++ {
		for _, d := range out[i].dependsOn {
			for _, o := range t.modules {
				if o.name == d && !slices.Contains(out, o) {
					out = append(out, o)
				}
			}
		}
	}
	return out
}

// only the modules m's // MODULE: line names, its dependencies and then
// its friends, in that order: of two modules that declare one class,
// the one named first wins. It isn't transitive: a module that m's
// dependency depends on isn't on m's class path unless m names it too,
// and a module that names none gets none.
func moduleDeps(mods []*module, outs []string, m *module) (cp, friends []string) {
	dir := func(name string) string {
		for i, mod := range mods {
			if mod.name == name && i < len(outs) {
				return outs[i]
			}
		}
		return ""
	}
	for _, d := range m.deps {
		if o := dir(d); o != "" && !slices.Contains(cp, o) {
			cp = append(cp, o)
		}
	}
	for _, f := range m.friends {
		if o := dir(f); o != "" {
			if !slices.Contains(cp, o) {
				cp = append(cp, o)
			}
			friends = append(friends, o)
		}
	}
	return cp, friends
}

// checkerFlags returns kc's flags for the warnings of kotlinc's checkers
// that its command line enables only on request, as the diagnostics
// tests' infrastructure enables them for module m: the extra checkers
// (-Wextra, as UNREACHABLE_CODE) for WITH_EXTRA_CHECKERS and the tests of
// controlFlowAnalysis/deadCode and extraCheckers, whose markup expects
// their warnings without it, and the experimental ones (as
// REDUNDANT_INTERPOLATION_PREFIX) for WITH_EXPERIMENTAL_CHECKERS and the
// tests of extraCheckers, which expect EMPTY_RANGE.
func checkerFlags(t *test, m *module) []string {
	var flags []string
	has := func(d string) bool { return hasDirective(t, m, d) }
	if has("WITH_EXTRA_CHECKERS") || strings.HasPrefix(t.path, "tests/controlFlowAnalysis/deadCode/") ||
		strings.HasPrefix(t.path, "tests/extraCheckers/") {
		flags = append(flags, "-Wextra")
	}
	if has("WITH_EXPERIMENTAL_CHECKERS") || strings.HasPrefix(t.path, "tests/extraCheckers/") {
		flags = append(flags, "-Xuse-fir-experimental-checkers")
	}
	// The UNSTABLE_CAPTURE directive's +fq.name and -fq.name change the
	// functions whose lambdas ESCAPING_CAPTURED_VARIABLE judges, as
	// kotlinc's -Xescaping-functions, which its test infrastructure sets
	// from it.
	if fs := t.values("UNSTABLE_CAPTURE"); len(fs) > 0 {
		flags = append(flags, "-Xescaping-functions="+strings.Join(fs, ","))
	}
	return flags
}

// explicitAPIFlags returns the flags of the explicit API mode
// (-Xexplicit-api) and the explicit return types mode
// (-XXexplicit-return-types) that module m is compiled with, as kotlinc's
// options for both compilers: the EXPLICIT_API_MODE directive's, or strict
// for the tests of testsWithExplicitApi and testsWithExplicitReturnTypes,
// whose test classes set them.
func explicitAPIFlags(t *test, m *module) []string {
	api := strings.ToLower(moduleDirective(t, m, "EXPLICIT_API_MODE"))
	if strings.HasPrefix(t.path, "tests/testsWithExplicitApi/") {
		api = "strict"
	}
	var flags []string
	if api != "" {
		flags = append(flags, "-Xexplicit-api="+api)
	}
	if strings.HasPrefix(t.path, "tests/testsWithExplicitReturnTypes/") {
		flags = append(flags, "-XXexplicit-return-types=strict")
	}
	return flags
}

// returnValueMode returns the -Xreturn-value-checker mode module m is
// compiled with, as kotlinc's option for both compilers: the
// RETURN_VALUE_CHECKER_MODE directive's, or that the test classes of
// crv/ and crvFull/ set, or else disable, as the test infrastructure has
// it, rather than the compilers' default, check.
func returnValueMode(t *test, m *module) string {
	switch moduleDirective(t, m, "RETURN_VALUE_CHECKER_MODE") {
	case "CHECKER":
		return "check"
	case "FULL":
		return "full"
	case "DISABLED":
		return "disable"
	}
	switch {
	case strings.HasPrefix(t.path, "tests/crv/"):
		return "check"
	case strings.HasPrefix(t.path, "tests/crvFull/"):
		return "full"
	}
	return "disable"
}

// jvmDefaultMode returns the -jvm-default mode the JVM_DEFAULT_MODE
// directive asks for in module m: its own, or the test's before its
// first module, or "" for the default.
func jvmDefaultMode(t *test, m *module) string {
	return moduleDirective(t, m, "JVM_DEFAULT_MODE")
}

// hasDirective reports whether module m, or the test before its first
// module, has directive name, as JVM_EXPOSE_BOXED (-Xjvm-expose-boxed),
// which has no value.
func hasDirective(t *test, m *module, name string) bool {
	_, inModule := m.directives[name]
	_, inTest := t.global[name]
	return inModule || inTest
}

// moduleDirective returns the value of directive name in module m: its
// own, or the test's before its first module, or "" if neither has it.
// JVM_TARGET, the -jvm-target a module is compiled for, is one.
func moduleDirective(t *test, m *module, name string) string {
	for _, ds := range []map[string][]string{m.directives, t.global} {
		if vs := ds[name]; len(vs) > 0 {
			return strings.TrimSpace(vs[len(vs)-1])
		}
	}
	return ""
}
