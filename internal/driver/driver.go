// Package driver runs the compilation pipeline.
package driver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/barteo/kotlin-compiler-go/internal/check"
	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/classpath"
	"github.com/barteo/kotlin-compiler-go/internal/codegen"
	"github.com/barteo/kotlin-compiler-go/internal/javasrc"
	"github.com/barteo/kotlin-compiler-go/internal/kmeta"
	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/lower"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
	"github.com/barteo/kotlin-compiler-go/psi"
)

type Options struct {
	// Frontend picks the parser: "syntax", kc's token parser, the
	// default, or "psi", which parses a lossless psi tree and lowers it.
	// If empty, $KC_FRONTEND picks it.
	Frontend  string
	OutDir    string
	Jobs      int
	Timing    io.Writer // if set, per-phase timings are written here
	ClassPath []string  // jars and directories, searched after the JDK
	// JavaSourceRoots are directories of Java sources, as kotlinc's
	// -Xjava-source-roots: the Kotlin code sees a top-level class of
	// one of their .java files only if the file is where the class's
	// name puts it, <package's directories>/<Name>.java under the root
	// (see javaRootClasses).
	JavaSourceRoots []string
	// ModulePath are jars and directories of Java modules, as kotlinc's
	// -Xmodule-path, and AddModules the modules its -Xadd-modules adds
	// to the module graph: see classpath.ModuleOptions.
	ModulePath []string
	AddModules []string
	// FriendPaths are the entries of ClassPath whose internal declarations
	// the module sees, as with kotlinc's -Xfriend-paths: a unit test's main
	// code.
	FriendPaths []string
	// BuildClassPath names the entries of ClassPath that the build
	// writes, as its earlier modules' jars and class directories, which
	// Libraries reads anew for each compile over the others, which it
	// keeps (see Libraries). It doesn't change what a compile sees: if an
	// output and another entry have classes of a package, the compile
	// reads its class path unshared, in its own order.
	BuildClassPath []string
	// KeepHidden keeps Java classes' members that Kotlin can't use, for
	// the Analysis API: see check.Library.KeepHidden.
	KeepHidden bool
	// JavaTypes reads Java declarations' types as kotlinc does where
	// checking approximates them, for the Analysis API: see
	// check.Library.JavaTypes.
	JavaTypes bool
	JDKHome   string // JDK whose classes are used; found automatically if empty
	NoJDK     bool   // don't use JDK classes
	// JDKRelease, if not 0, is the Java release whose API the JDK's
	// classes are, as kotlinc's -Xjdk-release: its lib/ct.sym's, unless
	// it is the JDK's own release.
	JDKRelease int
	// ModuleName is the module's name, which the JVM names of internal
	// members end with, as with kotlinc's -module-name; "main" if empty.
	ModuleName string
	// JVMTarget is the JVM version the class files are for, as kotlinc's
	// -jvm-target names it: "1.8" (also if empty), or "9" to "28". It
	// sets their version, and inline functions of class files built for a
	// higher one are errors, as with kotlinc.
	JVMTarget string
	// StringConcat is kotlinc's -Xstring-concat, how string templates
	// are concatenated from JVM target 9: "indy-with-constants" (the
	// default if empty), "indy" or "inline".
	StringConcat string
	// NoJVMDefault compiles interfaces without JVM default methods, their
	// bodies in DefaultImpls classes, as kotlinc's -jvm-default=disable.
	NoJVMDefault bool
	// JVMDefaultCompat compiles interfaces with JVM default methods and
	// their bodies also in DefaultImpls classes, and classes with bridges
	// to the default methods they inherit, as kotlinc's -jvm-default=enable.
	JVMDefaultCompat bool
	// JavaParameters is kotlinc's -java-parameters: the class files list
	// methods' parameters for java.lang.reflect.Parameter.
	JavaParameters bool
	// Assertions are kotlinc's -Xno-param-assertions, -Xno-call-assertions,
	// -Xno-receiver-assertions and -Xassertions: which checks the code makes.
	Assertions codegen.Assertions
	// EmitTypeAnnotations is kotlinc's -Xemit-jvm-type-annotations: the
	// class files have the annotations of the types in signatures as
	// type annotations.
	EmitTypeAnnotations bool
	// Parcelize compiles as kotlinc does with the parcelize compiler
	// plugin: classes annotated @Parcelize get their Parcelable members.
	Parcelize bool
	// ParcelizeAnnotations are the qualified names of annotations that do
	// what @Parcelize does (the plugin's additionalAnnotation).
	ParcelizeAnnotations []string
	// AllOpen are the annotations, by qualified name, of the all-open
	// compiler plugin, which opens the classes that have them (and
	// kotlin-spring's), and NoArg those of the no-arg one, which gives them
	// a constructor without parameters (kotlin-jpa's): it runs the class's
	// initializers with NoArgInitializers.
	AllOpen, NoArg []string
	// SamWithReceiver and Assignment are the annotations of the plugins of
	// those names, as AllOpen.
	SamWithReceiver, Assignment []string
	// PowerAssert are the functions, by qualified name, of the power-assert
	// plugin.
	PowerAssert []string
	// Lombok applies the lombok plugin to the Java sources, with the text
	// of its configuration file, LombokConfig.
	Lombok       bool
	LombokConfig string
	// NoArgInitializers makes no-arg constructors run initializers.
	NoArgInitializers bool
	// Serialization compiles as kotlinc does with the kotlinx.serialization
	// compiler plugin: classes annotated @Serializable get their
	// serializers.
	Serialization bool
	// Compose compiles as kotlinc does with the Compose compiler plugin:
	// @Composable functions take a Composer and change flags.
	Compose bool
	// StabilityConfigs are the texts of the Compose plugin's stability
	// configuration files.
	StabilityConfigs []string
	// Metro compiles as kotlinc does with the Metro dependency injection
	// compiler plugin: @DependencyGraph interfaces get implementations
	// that build what they return.
	Metro bool
	// MetroOptions are the Metro plugin's options, by key, as kotlinc's
	// -P plugin:dev.zacsweers.metro.compiler:key=value passes them.
	MetroOptions map[string]string
	// Debug compiles as kotlinc's -Xdebug: suspend functions save dead
	// variables' values in their continuations as they are, not nulled
	// out, for debuggers.
	Debug bool
	// LambdasClass is kotlinc's -Xlambdas=class: see
	// codegen.Options.LambdasClass.
	LambdasClass bool
	// SAMClass is kotlinc's -Xsam-conversions=class: see
	// codegen.Options.SAMClass.
	SAMClass bool
	// OptIns are the qualified names of the requirement markers the whole
	// module opts in to, as kotlinc's -opt-in.
	OptIns []string
	// ExtraWarnings also reports the warnings kotlinc reports with
	// -Wextra, and ExperimentalWarnings those it reports with
	// -Xuse-fir-experimental-checkers: see check.Options.
	ExtraWarnings, ExperimentalWarnings bool
	// NoWarn leaves out the warnings, as kotlinc's -nowarn: the checker
	// doesn't look for those it finds in passes of their own.
	NoWarn bool
	// ExplicitAPI is kotlinc's -Xexplicit-api and ExplicitReturnTypes
	// its -XXexplicit-return-types: see check.Options.
	ExplicitAPI, ExplicitReturnTypes check.APIMode
	// ReturnValues is kotlinc's -Xreturn-value-checker: see check.Options.
	ReturnValues check.ReturnValueMode
	// EscapingFunctions is kotlinc's -Xescaping-functions: see
	// check.Options.
	EscapingFunctions []string
	// MultiPlatform is kotlinc's -Xmulti-platform: the sources may have
	// expect and actual declarations, which are otherwise errors.
	MultiPlatform bool
	// Fragments are the multiplatform module's fragments, as
	// FragmentArgs.Fragments returns them: see check.Fragment.
	Fragments []check.Fragment
	// Lenient is kotlinc's -XXlenient-mode: see check.Options.
	Lenient bool
	// SeparateKmp is kotlinc's -Xseparate-kmp-compilation: see
	// check.Options.
	SeparateKmp bool
	// ExpectActualClasses is kotlinc's -Xexpect-actual-classes: see
	// check.Options.
	ExpectActualClasses bool
	// JvmExposeBoxed is kotlinc's -Xjvm-expose-boxed: see
	// check.Options.
	JvmExposeBoxed bool
	// AllowKotlinPackage is kotlinc's -Xallow-kotlin-package: the
	// program's files may be in the kotlin package, which only the
	// standard library may otherwise use (KOTLIN_PACKAGE_USAGE).
	AllowKotlinPackage bool
	// Features are the language features turned on or off: see
	// check.Options.
	Features langfeat.Set
	// FirstTarget is kotlinc's -Xannotation-default-target=first-only: see
	// codegen.Options.
	FirstTarget bool
	// APIVersion is kotlinc's -api-version, checked by
	// classfile.ParseAPIVersion, or "" for its default: see
	// check.Library.SetAPIVersion.
	APIVersion string
	// JSR305 is kotlinc's -Xjsr305: see check.Library.SetJSR305.
	JSR305 check.JSR305
	// JSpecify is kotlinc's -Xjspecify-annotations, check.ParseJSpecify's
	// level, zero for its default, strict: see check.Library.SetJSpecify.
	JSpecify check.ReportLevel
	// NullabilityAnnotations is kotlinc's -Xnullability-annotations, as
	// check.ParseNullabilityAnnotations reads it: see
	// check.Library.SetNullabilityAnnotations.
	NullabilityAnnotations check.NullabilityAnnotations
	// Libraries, if set, keeps the class path and library for later
	// compiles of the same configuration, and gives this compile those
	// of an earlier one: see Libraries.
	Libraries *Libraries
	// Lost, if set, is told what recovery from syntax errors left out of
	// each file that has them, and so wasn't checked (syntax.Lost): all
	// of each file, if a file can't be recovered.
	Lost func(path string, lost *syntax.Lost)
	// follow is set on a compile done again after errFollow.
	follow bool
}

// parallel runs fn(i) for i in [0, n) on up to jobs goroutines.
func parallel(n, jobs int, fn func(i int)) {
	if jobs < 1 {
		jobs = 1
	}
	var wg sync.WaitGroup
	next := make(chan int)
	for range min(jobs, n) {
		wg.Go(func() {
			for i := range next {
				fn(i)
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}

// classWriter writes class files on goroutines of its own, so that code
// generation, also with -j 1, doesn't wait for the file system: creating
// thousands of files took a fifth of a large project's code generation.
type classWriter struct {
	major uint16 // the class files' major version: see cf.SetMajor
	jobs  chan classFile
	wg    sync.WaitGroup
	mkdir func(dir string) error
	mu    sync.Mutex
	errs  []error
	nanos atomic.Int64 // spent writing, summed over the writers
	count atomic.Int64
	// ahead, if set, created some of the files before they were written,
	// and is told at the end which were (see ahead).
	ahead   *ahead
	names   []string      // the classes queued, by internal name, guarded by mu
	paths   []string      // their files
	blocked atomic.Int64  // how long write waited at a full queue, summed over its callers
	waited  time.Duration // how long wait waited for the writers
}

type classFile struct {
	path string
	data []byte
}

// newClassWriter starts the writers. mkdir creates a file's directory.
func newClassWriter(mkdir func(dir string) error, major uint16) *classWriter {
	w := &classWriter{jobs: make(chan classFile, 256), mkdir: mkdir, major: major}
	for range max(2, min(4, runtime.NumCPU())) {
		w.wg.Go(func() {
			for f := range w.jobs {
				start := time.Now()
				err := w.mkdir(filepath.Dir(f.path))
				if err == nil {
					err = os.WriteFile(f.path, f.data, 0o644)
				}
				w.nanos.Add(int64(time.Since(start)))
				w.count.Add(1)
				if err != nil {
					w.mu.Lock()
					w.errs = append(w.errs, err)
					w.mu.Unlock()
				}
			}
		})
	}
	return w
}

// write queues the class file data of class name, in internal form, to
// be written to its file under outDir. It blocks only if the writers are
// far behind. A name whose file would not be under outDir is an error,
// and nothing is written for it.
func (w *classWriter) write(outDir, name string, data []byte) {
	path, err := classFilePath(outDir, name)
	if err != nil {
		w.mu.Lock()
		w.errs = append(w.errs, err)
		w.mu.Unlock()
		return
	}
	w.mu.Lock()
	w.names = append(w.names, name)
	w.paths = append(w.paths, path)
	w.mu.Unlock()
	f := classFile{path, cf.SetMajor(data, w.major)}
	select {
	case w.jobs <- f:
	default:
		start := time.Now()
		w.jobs <- f
		w.blocked.Add(int64(time.Since(start)))
	}
}

// classFilePath returns the path of the class file of class name, in
// internal form (a/b/C), under outDir. The name's segments, separated by
// '/', must not be empty, "." or "..", and it must have no backslash, a
// separator on Windows: such a name, of a declaration in backticks or of
// a method read from the class path, would put the file outside outDir.
func classFilePath(outDir, name string) (string, error) {
	ok := !strings.ContainsRune(name, '\\')
	for seg := range strings.SplitSeq(name, "/") {
		ok = ok && seg != "" && seg != "." && seg != ".."
	}
	rel := filepath.FromSlash(name) + ".class"
	if !ok || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("can't write class %q: its name would put its file outside %s", name, outDir)
	}
	return filepath.Join(outDir, rel), nil
}

// wait waits for the queued files to be written and returns the errors
// writing them. No more files may be queued after it. The files created
// ahead that weren't written are removed.
func (w *classWriter) wait() error {
	start := time.Now()
	close(w.jobs)
	w.wg.Wait()
	w.waited = time.Since(start)
	if w.ahead != nil {
		w.ahead.finish(w.paths)
	}
	return errors.Join(w.errs...)
}

// OpenLibrary opens the class path opts names (the JDK, unless NoJDK, and
// ClassPath and FriendPaths) and returns the library the checker reads it
// through, set up as opts says. The caller closes the class path when it
// is done with the library. Java sources are not read.
func OpenLibrary(opts Options) (*classpath.Path, *check.Library, error) {
	cp, err := openClassPath(opts)
	if err != nil {
		return nil, nil, err
	}
	return cp, newLibrary(cp, opts), nil
}

// openClassPath opens the class path opts names.
func openClassPath(opts Options) (*classpath.Path, error) {
	jdk := opts.JDKHome
	if jdk == "" && !opts.NoJDK {
		// Without a JDK, programs can use everything but Java classes.
		jdk, _ = classpath.FindJDK()
	}
	if jdk == "" {
		return classpath.Open("", opts.ClassPath, opts.FriendPaths...)
	}
	return classpath.OpenRelease(jdk, opts.JDKRelease, opts.ClassPath, opts.FriendPaths...)
}

// newLibrary returns the library over cp, set up as opts says.
func newLibrary(cp *classpath.Path, opts Options) *check.Library {
	lib := check.NewLibrary(cp)
	lib.Module = opts.ModuleName
	lib.NoJVMDefault = opts.NoJVMDefault
	lib.JVMDefaultCompat = opts.JVMDefaultCompat
	lib.Parcelize = opts.Parcelize
	lib.AllOpen, lib.NoArg, lib.NoArgInitializers = opts.AllOpen, opts.NoArg, opts.NoArgInitializers
	lib.SamWithReceiver, lib.Assignment = opts.SamWithReceiver, opts.Assignment
	lib.PowerAssert = opts.PowerAssert
	lib.ParcelizeAnnotations = opts.ParcelizeAnnotations
	lib.Lombok = opts.Lombok
	lib.Compose = opts.Compose
	lib.OptIns = opts.OptIns
	lib.SetAPIVersion(opts.APIVersion)
	lib.SetJSR305(opts.JSR305)
	lib.SetJSpecify(opts.JSpecify)
	lib.SetNullabilityAnnotations(opts.NullabilityAnnotations)
	if opts.KeepHidden {
		lib.KeepHidden()
	}
	if opts.JavaTypes {
		lib.JavaTypes()
	}
	if opts.Serialization {
		lib.EnableSerialization()
	}
	return lib
}

// Compile compiles the given .kt files into class files in opts.OutDir.
// The .java files among them are the module's Java sources, whose
// declarations the Kotlin code sees, as kotlinc's; javac compiles them.
// Diagnostics are returned as a joined error.
func Compile(paths []string, opts Options) error {
	_, err := CompileWarnings(paths, opts)
	return err
}

// CompileWarnings is Compile, which also returns the warnings, whether
// or not the compile fails: those of the files checked, if they were.
func CompileWarnings(paths []string, opts Options) (warnings []*syntax.Error, err error) {
	err = compile(paths, opts, &warnings)
	if errors.Is(err, errFollow) {
		warnings, opts.follow = nil, true
		err = compile(paths, opts, &warnings)
	}
	if errors.Is(err, errWhole) {
		warnings = nil
		err = compile(paths, opts, &warnings) // the last compile is forgotten
	}
	return warnings, err
}

func compile(paths []string, opts Options, warnings *[]*syntax.Error) error {
	major, ok := cf.TargetMajor(opts.JVMTarget)
	if !ok {
		return fmt.Errorf("unsupported JVM target %q: 1.8, or 9 to 28", opts.JVMTarget)
	}
	// The class files are created while the sources are parsed and
	// checked (see ahead): first those of the last compile to the
	// directory, if they are known. A compile that fails removes them.
	created := startAhead(opts.OutDir)
	defer created.finish(nil)
	if last := opts.Libraries.lastOutputs(opts.OutDir); last != "" {
		created.add(strings.SplitSeq(last, "\n"))
	}
	var javaPaths []string
	paths = slices.DeleteFunc(slices.Clone(paths), func(p string) bool {
		if strings.HasSuffix(p, ".java") {
			javaPaths = append(javaPaths, p)
			return true
		}
		return false
	})
	javaRoot := map[string]string{} // the root of each Java source of JavaSourceRoots
	for _, root := range opts.JavaSourceRoots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && strings.HasSuffix(p, ".java") {
				if _, dup := javaRoot[p]; !dup && !slices.Contains(javaPaths, p) {
					javaPaths = append(javaPaths, p)
					javaRoot[p] = root
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	start := time.Now()
	phase := func(name string) {
		if opts.Timing != nil {
			now := time.Now()
			fmt.Fprintf(opts.Timing, "%-8s %v\n", name, now.Sub(start).Round(time.Microsecond))
			start = now
		}
	}

	// The class path is indexed while the sources are parsed. Then the
	// Kotlin standard library's default imports are read, also in the
	// background: checking waits for a package only if it is not read yet.
	type cpResult struct {
		cp     *classpath.Path
		lib    *check.Library
		warmed func() // waits for cp's indexes: see classpath.Path.Warm
		done   func() // called once the compile is done with cp
		shared bool   // cp and lib's classes are opts.Libraries': see Libraries
		err    error
	}
	cpDone := make(chan cpResult, 1)
	// The classes the Java sources name that aren't theirs. The program's
	// Kotlin classes are added once they are parsed, before checking reads
	// any Java source's class.
	java := &javaOutside{}
	// Read before the class path is: a class path that changes later
	// isn't the key's.
	keyed := make(chan string, 1)
	var prefetch time.Duration
	prefetched := make(chan struct{})
	go func() {
		key := ""
		if reusable(opts) {
			key = compileKey(opts, paths, javaPaths)
		}
		keyed <- key
		var r cpResult
		mods, modErr := moduleOptions(opts, javaPaths)
		if modErr != nil {
			r.err = modErr
		} else if opts.Libraries != nil && mods == nil {
			// A shared library's default imports are read once: then
			// Prefetch finds them read. Java sources, if any, are
			// layered over it so the jars stay shared.
			var add func(*classpath.Path) error
			if len(javaPaths) > 0 {
				add = func(cp *classpath.Path) error { return addJava(cp, javaPaths, javaRoot, opts, java) }
			}
			r.cp, r.lib, r.done, r.shared, r.err = opts.Libraries.getWithJava(opts, add)
		} else {
			if mods != nil {
				r.cp, r.err = openModularClassPath(opts, mods)
			} else {
				r.cp, r.err = openClassPath(opts)
			}
			if r.err == nil && len(javaPaths) > 0 {
				r.err = addJava(r.cp, javaPaths, javaRoot, opts, java)
			}
			if r.err == nil {
				r.lib = newLibrary(r.cp, opts)
				r.done = func() { r.cp.Close() }
			}
		}
		if r.err == nil {
			r.warmed = r.cp.Warm()
		}
		lib := r.lib
		cpDone <- r
		if lib != nil {
			start := time.Now()
			lib.Prefetch()
			prefetch = time.Since(start)
		}
		close(prefetched)
	}()
	openCP := sync.OnceValue(func() cpResult { return <-cpDone })
	// The compile leaves nothing running: what it started in the
	// background ends before it returns, also when it didn't need it.
	defer func() {
		if r := openCP(); r.err == nil {
			<-prefetched
			r.warmed()
			r.done()
		}
	}()

	frontend, err := frontendOf(opts)
	if err != nil {
		return err
	}
	files := make([]*syntax.File, len(paths))
	srcs := make([]string, len(paths))
	errLists := make([][]*syntax.Error, len(paths))
	softLists := make([][]*syntax.Error, len(paths))
	ioErrs := make([]error, len(paths))
	parallel(len(paths), opts.Jobs, func(i int) {
		src, err := os.ReadFile(paths[i])
		if err != nil {
			ioErrs[i] = err
			return
		}
		srcs[i] = psi.SourceText(src)
		files[i], errLists[i], softLists[i] = parse(frontend, paths[i], srcs[i])
		if len(opts.PowerAssert) > 0 && files[i] != nil {
			files[i].Src, files[i].ByteCols = srcs[i], frontend == "psi"
		}
	})
	if err := errors.Join(ioErrs...); err != nil {
		return err
	}
	// After syntax errors, the files are checked as far as the parser
	// recovered them, as kotlinc does, for the errors it finds besides
	// (see checkRecovered); a file the lexer rejects isn't.
	var diags []error
	broken, unrecovered := false, false
	for i, es := range errLists {
		for _, e := range es {
			diags = append(diags, e)
		}
		broken = broken || len(es)+len(softLists[i]) > 0
		unrecovered = unrecovered || len(es)+len(softLists[i]) > 0 && files[i] == nil
	}
	// Until the checker runs, kc's parser's errors are all reported.
	early := slices.Clip(diags)
	for _, es := range softLists {
		for _, e := range es {
			early = append(early, e)
		}
	}
	if opts.Lost != nil {
		reportLost(opts.Lost, paths, srcs, files, unrecovered)
	}
	if unrecovered {
		return errors.Join(early...)
	}
	classes := map[string]string{} // the files' facades and parts, by name
	multifile := map[string]bool{} // the multi-file classes' facades
	for _, f := range files {
		if !f.HasFacade() {
			continue // a file of expect declarations, as a common one
		}
		if prev, dup := classes[f.Class()]; dup && broken {
			return errors.Join(early...) // as when only the syntax was checked
		} else if dup {
			return fmt.Errorf("%s: duplicate JVM class name %s (also from %s)", f.Path, f.Class(), prev)
		}
		classes[f.Class()] = f.Path
		if f.Part != "" {
			multifile[f.Facade] = true
		}
	}
	for name := range multifile {
		if prev, dup := classes[name]; dup && broken {
			return errors.Join(early...)
		} else if dup {
			return fmt.Errorf("%s: duplicate JVM class name %s (also a multi-file class)", prev, name)
		}
	}
	phase("parse")
	r := openCP()
	if r.err != nil && broken {
		return errors.Join(early...) // as without the class path
	}
	if r.err != nil {
		return r.err
	}
	cp := r.cp
	java.cp = cp
	if len(javaPaths) > 0 {
		java.kotlin = kotlinClasses(files)
	}
	if opts.Timing != nil && r.shared {
		fmt.Fprintf(opts.Timing, "%-8s 0s (%d classes, indexed by an earlier compile; waited %v after parse)\n", "index",
			cp.Len(), time.Since(start).Round(time.Microsecond))
	} else if opts.Timing != nil {
		fmt.Fprintf(opts.Timing, "%-8s %v (%d classes, concurrent with parse; waited %v after it)\n", "index",
			cp.IndexTime.Round(time.Microsecond), cp.Len(), time.Since(start).Round(time.Microsecond))
	}
	start = time.Now()

	if broken {
		return checkRecovered(files, errLists, softLists, r.lib, opts, major, diags, warnings)
	}
	// Listed here, not as they are created: the checker changes the
	// declarations.
	created.add(slices.Values(slices.Collect(declaredClasses(files))))
	if opts.Metro && opts.MetroOptions["enabled"] != "false" && slices.ContainsFunc(files, check.MetroFiles(opts.MetroOptions)) {
		r.lib.MetroOptions = opts.MetroOptions
		var err error
		if files, err = planMetro(files, srcs, frontend, r.lib, opts.Jobs, opts.Features); err != nil {
			return err
		}
		phase("metro")
	}
	checkOpts := check.Options{Warnings: !opts.NoWarn,
		JVMTarget: major, ExtraWarnings: opts.ExtraWarnings, ExperimentalWarnings: opts.ExperimentalWarnings,
		ExplicitAPI: opts.ExplicitAPI, ExplicitReturnTypes: opts.ExplicitReturnTypes, NotMultiplatform: !opts.MultiPlatform, Fragments: opts.Fragments, Lenient: opts.Lenient, SeparateKmp: opts.SeparateKmp && opts.MultiPlatform, ExpectActualClasses: opts.ExpectActualClasses, MatchExpects: opts.MultiPlatform, ReturnValues: opts.ReturnValues, EscapingFunctions: opts.EscapingFunctions, JvmExposeBoxed: opts.JvmExposeBoxed, KotlinPackage: !opts.AllowKotlinPackage, Features: opts.Features}
	// The common fragments of a multiplatform module are checked first,
	// each on its own (fragmentViews): the check of the whole module, as
	// the platform's fragment sees it, is the one code generation uses.
	var views []*syntax.Error
	var commonPaths map[string]bool
	if opts.MultiPlatform && len(opts.Fragments) > 1 {
		views, commonPaths = fragmentViews(frontend, paths, srcs, r.lib, opts.Jobs, checkOpts)
	}
	if opts.MultiPlatform {
		check.ExpectView(files)
	}
	// The last compile of the module, if this one reuses it.
	key := <-keyed
	var again *reuse
	if key != "" && cp.HasKotlin() && len(multifile) == 0 {
		if again = opts.Libraries.reuse(key, files, srcs, javaPaths, opts.follow, opts.Jobs); again != nil {
			checkOpts.Only, checkOpts.LazyOperators = again.check, true
			if opts.Timing != nil {
				fmt.Fprintf(opts.Timing, "%-8s %d of %d files (the others' classes are the last compile's)\n", "again", len(again.check), len(files))
			}
		}
	} else {
		key = ""
	}
	checked, _ := check.CheckOptions(context.Background(), files, r.lib, opts.Jobs, nil, checkOpts)
	checked = mergeViews(checked, views, commonPaths)
	if again.retyped(files) {
		return errFollow
	}
	if again.failed(files, checked) {
		opts.Libraries.forget(key)
		return errWhole
	}
	for _, e := range checked {
		if e.IsWarning() {
			*warnings = append(*warnings, e)
		} else {
			diags = append(diags, e)
		}
	}
	if again != nil {
		*warnings = again.addWarnings(files, *warnings)
	}
	var made *compiled // this compile, for the next one
	if by, ok := fileWarnings(files, *warnings); ok && key != "" {
		made = &compiled{key: key, srcs: srcs, files: make([]compiledFile, len(files))}
		for i := range files {
			if again != nil && !again.changed[i] {
				made.files[i] = again.last.files[i]
			} else {
				made.files[i].warnings = by[i]
				if ts, ok := declaredTypes(files[i]); ok {
					made.files[i].types = ts
				}
			}
		}
	}
	if len(diags) > 0 {
		return errors.Join(diags...)
	}
	phase("check")
	if opts.Timing != nil {
		<-prefetched
		if cp.HasKotlin() {
			fmt.Fprintf(opts.Timing, "%-8s %v (Kotlin default imports, after index, concurrent with parse and check)\n", "prefetch",
				prefetch.Round(time.Microsecond))
		}
		if r.shared {
			fmt.Fprintf(opts.Timing, "(load, kmeta and inline: over all the compiles that share the class path)\n")
		}
		n, d := cp.Loaded()
		fmt.Fprintf(opts.Timing, "%-8s %v (%d classes, part of check and prefetch)\n", "load", d.Round(time.Microsecond), n)
		if cp.HasKotlin() {
			n, d := cp.Kotlin.Get()
			fmt.Fprintf(opts.Timing, "%-8s %v (%d Kotlin declarations from metadata, part of check and prefetch)\n", "kmeta", d.Round(time.Microsecond), n)
			n, d = cp.Inline.Get()
			fmt.Fprintf(opts.Timing, "%-8s %v (%d bodies of inline functions read and analyzed, part of check)\n", "inline", d.Round(time.Microsecond), n)
		}
	}

	optional := check.OptionalExpects(files)
	check.DropExpects(files)
	codegen.HostCompanionStatics(files)
	codegen.LowerHeldParams(files)
	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return err
	}
	// The interfaces of the function types the program uses.
	var arities uint32
	for _, f := range files {
		arities |= f.Arities
	}
	// With the Kotlin standard library, function types are its interfaces.
	if arities != 0 && !cp.HasKotlin() {
		if err := os.MkdirAll(filepath.Join(opts.OutDir, filepath.FromSlash(types.FunctionPackage)), 0o755); err != nil {
			return err
		}
		for n := range types.MaxArity + 1 {
			if arities&(1<<n) != 0 {
				c := codegen.FunctionInterface(n)
				if err := os.WriteFile(filepath.Join(opts.OutDir, filepath.FromSlash(c.Name)+".class"), cf.SetMajor(c.Bytes, major), 0o644); err != nil {
					return err
				}
			}
		}
	}
	genErrs := make([]error, len(files))
	hasFacade := make([]bool, len(files))
	// Classes go to directories by package, each created once.
	var dirs sync.Map
	mkdir := func(dir string) error {
		if _, ok := dirs.Load(dir); ok {
			return nil
		}
		err := os.MkdirAll(dir, 0o755)
		if err == nil {
			dirs.Store(dir, true)
		}
		return err
	}
	w := newClassWriter(mkdir, major)
	w.ahead = created
	genOpts := codegen.Options{Stdlib: cp.HasKotlin(), Module: opts.ModuleName,
		Spilling: cp.Has("kotlin/coroutines/jvm/internal/SpillingKt") && !opts.Debug, DropDead: !cp.Has("kotlin/coroutines/jvm/internal/SpillingKt") && !opts.Debug, Compose: opts.Compose,
		JVMDefaultCompat: opts.JVMDefaultCompat, NoJVMDefault: opts.NoJVMDefault, JVMTarget: major, StringConcat: opts.StringConcat, JavaParameters: opts.JavaParameters, Cache: &codegen.Cache{},
		APIVersion: opts.APIVersion, Program: codegen.ProgramClasses(files), ClassFile: cp.Load,
		Inlines: codegen.InlineFiles(files), Lambdas: codegen.LambdaNames(files),
		Language: opts.Features.Version(), FirstTarget: opts.FirstTarget,
		PreRelease: opts.Features.PreRelease(), AreEqual: opts.Features.On(langfeat.FullValueClasses)}
	genOpts.LambdasClass = opts.LambdasClass
	genOpts.SAMClass = opts.SAMClass
	genOpts.Assertions = opts.Assertions
	if opts.Compose {
		genOpts.ShouldExecute = hasMethod(cp, "androidx/compose/runtime/Composer", "shouldExecute", "(ZI)Z")
	}
	for _, text := range opts.StabilityConfigs {
		ps, err := codegen.ParseStabilityConfig(text)
		if err != nil {
			return err
		}
		genOpts.StableTypes = append(genOpts.StableTypes, ps...)
	}
	genOpts.EmitTypeAnnotations = opts.EmitTypeAnnotations
	parts := make([]*cf.Class, len(files)) // the files' parts of multi-file classes
	parallel(len(files), opts.Jobs, func(i int) {
		if again != nil && !again.changed[i] {
			f := again.last.files[i]
			hasFacade[i] = f.facade
			for _, c := range f.classes {
				w.write(opts.OutDir, c.path, c.data)
			}
			return
		}
		classes, err := codegen.GenerateFile(files[i], genOpts)
		if err != nil {
			genErrs[i] = err
			return
		}
		for _, c := range classes {
			if c.Part != nil {
				parts[i] = c.Part
			}
			hasFacade[i] = hasFacade[i] || c.Name == files[i].Class()
			w.write(opts.OutDir, c.Name, c.Bytes)
			if made != nil {
				made.files[i].classes = append(made.files[i].classes, classFile{c.Name, c.Bytes})
			}
		}
		if made != nil {
			made.files[i].facade = hasFacade[i]
		}
	})
	if err := errors.Join(genErrs...); err != nil {
		w.wait()
		if again != nil {
			opts.Libraries.forget(key)
			return errWhole
		}
		return err
	}
	// The facades of multi-file classes, from all their parts.
	byFacade := map[string][]*cf.Class{}
	for i, f := range files {
		if parts[i] != nil {
			byFacade[f.Facade] = append(byFacade[f.Facade], parts[i])
		}
	}
	for name, ps := range byFacade {
		c, err := codegen.MultifileFacade(name, ps)
		if err != nil {
			w.wait()
			return err
		}
		w.write(opts.OutDir, c.Name, c.Bytes)
	}
	var optionalMeta []*kmeta.Class
	for _, o := range optional {
		optionalMeta = append(optionalMeta, codegen.OptionalAnnotationMeta(o.File, o.Decl, genOpts)...)
	}
	if err := errors.Join(w.wait(), writeModule(opts, files, hasFacade, optionalMeta)); err != nil {
		return err
	}
	opts.Libraries.setOutputs(opts.OutDir, w.names)
	if made != nil {
		opts.Libraries.setCompiled(made)
	}
	phase("codegen")
	if opts.Timing != nil {
		fmt.Fprintf(opts.Timing, "%-8s %v (%d class files created ahead, concurrent with parse and check; %d more that weren't written, removed)\n", "create",
			created.took.Round(time.Microsecond), len(created.files)-created.removed, created.removed)
		fmt.Fprintf(opts.Timing, "%-8s %v (%d class files, part of codegen, summed over writers; codegen waited for them %v at a full queue, summed over workers, and %v at its end)\n", "write",
			time.Duration(w.nanos.Load()).Round(time.Microsecond), w.count.Load(),
			time.Duration(w.blocked.Load()).Round(time.Microsecond), w.waited.Round(time.Microsecond))
		fmt.Fprintf(opts.Timing, "%-8s %v (Kotlin metadata, part of codegen, summed over workers)\n", "meta",
			time.Duration(codegen.MetaTime.Swap(0)).Round(time.Microsecond))
	}
	return nil
}

// writeModule writes META-INF/<module>.kotlin_module, which lists the
// file facades of each package, as kotlinc does: Kotlin compilers and
// reflection read it to find top-level declarations.
// optional are the metadata of the module's optional annotation classes
// without actual ones (codegen.OptionalAnnotationMeta).
func writeModule(opts Options, files []*syntax.File, hasFacade []bool, optional []*kmeta.Class) error {
	facades := map[string][]kmeta.ModulePart{}
	for i, f := range files {
		if !hasFacade[i] {
			continue
		}
		pkg, name := "", f.Class()
		if j := strings.LastIndexByte(name, '/'); j >= 0 {
			pkg, name = strings.ReplaceAll(name[:j], "/", "."), name[j+1:]
		}
		part := kmeta.ModulePart{Name: name}
		if f.Part != "" {
			part.Facade = f.Facade[strings.LastIndexByte(f.Facade, '/')+1:]
		}
		facades[pkg] = append(facades[pkg], part)
	}
	module := opts.ModuleName
	if module == "" {
		module = "main"
	}
	dir := filepath.Join(opts.OutDir, "META-INF")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// As kotlinc names it: a Gradle module name, root:project, has a ':'.
	file := strings.ReplaceAll(module, ":", "_") + ".kotlin_module"
	return os.WriteFile(filepath.Join(dir, file), kmeta.WriteModule(facades, optional, opts.Features.Version()), 0o644)
}

// hasMethod reports whether class name on class path cp has method
// name with descriptor desc.
func hasMethod(cp *classpath.Path, class, name, desc string) bool {
	info, err := cp.Load(class)
	if err != nil {
		return false
	}
	for _, m := range info.Methods {
		if m.Name == name && m.Desc == desc {
			return true
		}
	}
	return false
}

// addJava parses the module's Java sources and adds their classes to the
// class path, ahead of its own.
func addJava(cp *classpath.Path, paths []string, roots map[string]string, opts Options, outside *javaOutside) error {
	files := make([]*javasrc.File, len(paths))
	errs := make([]error, len(paths))
	parallel(len(paths), opts.Jobs, func(i int) {
		src, err := os.ReadFile(paths[i])
		if err != nil {
			errs[i] = err
			return
		}
		files[i], errs[i] = javasrc.Parse(paths[i], string(src))
		if files[i] != nil {
			// A member left out, as Java PSI leaves it, but for which
			// kotlinc goes on as well: javac reports Java's syntax
			// errors.
			errs[i] = nil
			if root, ok := roots[paths[i]]; ok {
				javaRootClasses(files[i], root)
			}
		}
	})
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if opts.Lombok {
		javasrc.NewLombok(opts.LombokConfig).Apply(files)
	}
	addJavaSet(cp, files, outside)
	return nil
}

// javaRootClasses leaves out of f, a Java source of the source root
// root, the top-level classes that kotlinc doesn't find there: it looks
// a class pkg.Name up as the file pkg/Name.java under the root, so
// another class of that file, and every class of a file in another
// directory than its package's, are missing to the Kotlin code, which
// sees the Java types that name them as classes it can't access (as the
// test infrastructure's java-sources directory has them). So are the
// package's annotations of a package-info.java in another directory.
func javaRootClasses(f *javasrc.File, root string) {
	rel, err := filepath.Rel(root, f.Path)
	if err != nil {
		return
	}
	dir, file := filepath.Split(filepath.ToSlash(rel))
	if strings.TrimSuffix(dir, "/") != strings.ReplaceAll(f.Package, ".", "/") {
		f.Classes = nil
		f.PackageAnnotations = nil
		return
	}
	name := strings.TrimSuffix(file, ".java")
	f.Classes = slices.DeleteFunc(f.Classes, func(c *javasrc.Class) bool { return c.Name != name })
}

// addJavaSet adds the classes of parsed Java sources files to the class
// path, ahead of its own, and returns them.
func addJavaSet(cp *classpath.Path, files []*javasrc.File, outside *javaOutside) *javasrc.Set {
	set := javasrc.NewSet(files)
	set.Outside = outside
	// The named Java modules of the sources' module-info.java files.
	modules := map[*javasrc.File]*classpath.Module{}
	for _, name := range set.Names() {
		var module *classpath.Module
		if f := set.Module(name); f != nil {
			if module = modules[f]; module == nil {
				module = classpath.NewSourceModule(func() (*cf.Info, error) { return set.ModuleInfo(f) })
				modules[f] = module
			}
		}
		cp.AddSource(name, sync.OnceValues(func() (*cf.Info, error) { return set.Info(name) }), module)
	}
	return set
}

// JavaSources are a module's Java sources, whose classes AddJavaSources
// put over a class path.
type JavaSources struct {
	*javasrc.Set
	// Path is the class path with the sources' classes: an overlay of
	// the class path AddJavaSources was given, which it leaves as it is.
	Path    *classpath.Path
	outside *javaOutside
}

// AddJavaSources returns the classes of a module's parsed Java sources
// over class path cp, ahead of its own, which checks of other sources can
// go on sharing. The classes they name may be the module's Kotlin
// classes, which SetKotlin tells them of before any of their classes is
// read.
func AddJavaSources(cp *classpath.Path, files []*javasrc.File) *JavaSources {
	outside := &javaOutside{cp: cp}
	o := cp.Overlay()
	return &JavaSources{Set: addJavaSet(o, files, outside), Path: o, outside: outside}
}

// SetKotlin sets the module's Kotlin sources.
func (j *JavaSources) SetKotlin(files []*syntax.File) {
	j.outside.kotlin = kotlinClasses(files)
}

// javaOutside looks up the classes the Java sources name that aren't
// theirs: the class path's, and the program's Kotlin classes.
type javaOutside struct {
	cp     *classpath.Path
	kotlin map[string]*kotlinClass // by internal name
}

// kotlinClass is a class of the program's Kotlin sources, as the Java
// sources see it.
type kotlinClass struct {
	decl  *syntax.ClassDecl
	file  *syntax.File
	outer string // the internal name of the class it is nested in, or ""
}

func (o *javaOutside) Has(name string) bool {
	return o.kotlin[name] != nil || o.cp.Has(name) && !o.cp.IsSource(name)
}

func (o *javaOutside) Supers(name string) ([]string, bool) {
	if k := o.kotlin[name]; k != nil {
		// Its supertypes by the names written, which Java sources need
		// for the member types it inherits: KotlinInner3 in a Java
		// subclass of a Kotlin class whose superclass declares it. A
		// supertype with type arguments only where SuperSigs gives its
		// signature: the inner classes inherited through it, as
		// SuperClass<String>'s NestedInSuperClass, take their outer
		// class's type arguments from it; else they stay unresolved.
		var supers []string
		for _, st := range k.decl.Supers {
			if st.Type == nil || st.Type.Name == "" {
				continue
			}
			if len(st.Type.Args) > 0 {
				if _, ok := o.typeSig(k, st.Type); !ok {
					continue
				}
			}
			if n := o.kotlinType(k, st.Type.Name); n != "" {
				supers = append(supers, n)
			}
		}
		return supers, k.decl.Interface
	}
	info, err := o.cp.Load(name)
	if err != nil {
		return nil, false
	}
	supers := info.Interfaces
	if info.Super != "" {
		supers = append([]string{info.Super}, supers...)
	}
	return supers, info.Access&cf.AccInterface != 0
}

// SuperSigs returns the type parameters of one of the program's Kotlin
// classes and its supertypes' generic signatures, if it can write them
// all (see typeSig).
func (o *javaOutside) SuperSigs(name string) (tparams, sigs []string, ok bool) {
	k := o.kotlin[name]
	if k == nil {
		return nil, nil, false
	}
	for _, tp := range k.decl.TypeParams {
		tparams = append(tparams, tp.Name)
	}
	for _, st := range k.decl.Supers {
		if st.Type == nil {
			continue
		}
		sig, ok := o.typeSig(k, st.Type)
		if !ok {
			return nil, nil, false
		}
		sigs = append(sigs, sig)
	}
	return tparams, sigs, true
}

// InnerOf returns the class one of the program's inner Kotlin classes is
// in, or "".
func (o *javaOutside) InnerOf(name string) string {
	if k := o.kotlin[name]; k != nil && k.decl.Inner {
		return k.outer
	}
	return ""
}

// javaOfKotlin are the Java classes of the Kotlin types a Kotlin class's
// supertypes' type arguments name by their simple names, as Java sees
// them: kotlin.Int is java.lang.Integer.
var javaOfKotlin = map[string]string{
	"Any": "java/lang/Object", "String": "java/lang/String", "CharSequence": "java/lang/CharSequence",
	"Number": "java/lang/Number", "Comparable": "java/lang/Comparable", "Throwable": "java/lang/Throwable",
	"Int": "java/lang/Integer", "Long": "java/lang/Long", "Short": "java/lang/Short", "Byte": "java/lang/Byte",
	"Char": "java/lang/Character", "Boolean": "java/lang/Boolean", "Float": "java/lang/Float", "Double": "java/lang/Double",
	"Iterable": "java/lang/Iterable", "MutableIterable": "java/lang/Iterable",
	"Collection": "java/util/Collection", "MutableCollection": "java/util/Collection",
	"List": "java/util/List", "MutableList": "java/util/List", "Set": "java/util/Set", "MutableSet": "java/util/Set",
	"Map": "java/util/Map", "MutableMap": "java/util/Map",
}

// typeSig returns the generic signature of a type written in Kotlin class
// k's supertypes, with its type arguments, as Java sees it: a class of
// the program or the class path, a built-in type named by its simple
// name, or k's type parameter. Not a function type, a nested class's
// type with its outer class's arguments, or a name it doesn't resolve.
func (o *javaOutside) typeSig(k *kotlinClass, t *syntax.TypeRef) (string, bool) {
	if t == nil || t.Name == "" {
		return "", false
	}
	if len(t.Args) == 0 && !strings.Contains(t.Name, ".") {
		for _, tp := range k.decl.TypeParams {
			if tp.Name == t.Name {
				return "T" + tp.Name + ";", true
			}
		}
	}
	n := o.kotlinType(k, t.Name)
	if n == "" {
		n = javaOfKotlin[t.Name]
	}
	if n == "" || strings.HasPrefix(n, "kotlin/") {
		return "", false // a Kotlin type Java sees by another name
	}
	var b strings.Builder
	b.WriteString("L" + n)
	if len(t.Args) > 0 {
		b.WriteByte('<')
		for _, a := range t.Args {
			if a.Variance == types.Star {
				b.WriteByte('*')
				continue
			}
			switch a.Variance {
			case types.Out:
				b.WriteByte('+')
			case types.In:
				b.WriteByte('-')
			}
			s, ok := o.typeSig(k, a.Type)
			if !ok {
				return "", false
			}
			b.WriteString(s)
		}
		b.WriteByte('>')
	}
	b.WriteByte(';')
	return b.String(), true
}

// exists reports whether a class of the program or the class path has an
// internal name.
func (o *javaOutside) exists(name string) bool {
	return o.kotlin[name] != nil || o.cp.Has(name)
}

// qualified returns the internal name of a class by its dotted name, with
// the longest package prefix it exists in, or "".
func (o *javaOutside) qualified(dotted string) string {
	segs := strings.Split(dotted, ".")
	for i := len(segs) - 1; i >= 0; i-- {
		n := strings.Join(segs[i:], "$")
		if i > 0 {
			n = strings.Join(segs[:i], "/") + "/" + n
		}
		if o.exists(n) {
			return n
		}
	}
	return ""
}

// kotlinType resolves the name of a type written in Kotlin class k's
// supertypes, without type arguments, to an internal name, or "". It
// looks in the classes k is nested in, the file's explicit imports, its
// package, its star imports and java.lang, and takes the name as
// qualified last. It doesn't know type aliases.
func (o *javaOutside) kotlinType(k *kotlinClass, written string) string {
	first, rest, _ := strings.Cut(written, ".")
	nested := func(n string) string {
		if n == "" || rest == "" {
			return n
		}
		n += "$" + strings.ReplaceAll(rest, ".", "$")
		if !o.exists(n) {
			return ""
		}
		return n
	}
	for outer := k.outer; outer != ""; outer = o.kotlin[outer].outer {
		if n := outer + "$" + first; o.exists(n) {
			return nested(n)
		}
	}
	f := k.file
	for _, imp := range f.Imports {
		if imp.Star {
			continue
		}
		name := imp.Alias
		if name == "" {
			name = imp.Path[strings.LastIndex(imp.Path, ".")+1:]
		}
		if name == first {
			return nested(o.qualified(imp.Path))
		}
	}
	pkg := ""
	if f.Package != "" {
		pkg = strings.ReplaceAll(f.Package, ".", "/") + "/"
	}
	if o.exists(pkg + first) {
		return nested(pkg + first)
	}
	for _, imp := range f.Imports {
		if !imp.Star {
			continue
		}
		if q := o.qualified(imp.Path + "." + first); q != "" {
			return nested(q)
		}
	}
	if o.exists("java/lang/" + first) {
		return nested("java/lang/" + first)
	}
	return o.qualified(written)
}

// IsKotlin reports whether a class is one of the program's Kotlin classes
// or facades, whose const vals the Java sources can't evaluate.
func (o *javaOutside) IsKotlin(class string) bool { return o.kotlin[class] != nil }

func (o *javaOutside) Constant(class, field string) (any, string) {
	if o.kotlin[class] != nil {
		return nil, ""
	}
	info, err := o.cp.Load(class)
	if err != nil {
		return nil, ""
	}
	for _, f := range info.Fields {
		if f.Name == field {
			return f.Constant, f.Desc
		}
	}
	return nil, ""
}

// Element returns the descriptor of the type of an element of an
// annotation class of the class path, or "" if it has none of the name or
// is one of the program's Kotlin classes.
func (o *javaOutside) Element(class, name string) string {
	if o.kotlin[class] != nil {
		return ""
	}
	info, err := o.cp.Load(class)
	if err != nil {
		return ""
	}
	for _, m := range info.Methods {
		if ret, ok := strings.CutPrefix(m.Desc, "()"); ok && m.Name == name {
			return ret
		}
	}
	return ""
}

// kotlinClasses returns the program's classes by internal name, nested
// ones too, and its files' facades.
func kotlinClasses(files []*syntax.File) map[string]*kotlinClass {
	m := map[string]*kotlinClass{}
	var add func(f *syntax.File, outer, prefix string, d *syntax.ClassDecl)
	add = func(f *syntax.File, outer, prefix string, d *syntax.ClassDecl) {
		name := prefix + d.Name
		m[name] = &kotlinClass{decl: d, file: f, outer: outer}
		for _, n := range d.Members {
			if n, ok := n.(*syntax.ClassDecl); ok {
				add(f, name, name+"$", n)
			}
		}
	}
	for _, f := range files {
		prefix := ""
		if f.Package != "" {
			prefix = strings.ReplaceAll(f.Package, ".", "/") + "/"
		}
		for _, d := range f.Decls {
			if d, ok := d.(*syntax.ClassDecl); ok {
				add(f, "", prefix, d)
			}
		}
		if f.HasFacade() {
			m[f.Class()] = &kotlinClass{decl: &syntax.ClassDecl{}, file: f}
		}
	}
	return m
}

// frontendOf returns the parser opts pick.
func frontendOf(opts Options) (string, error) {
	f := opts.Frontend
	if f == "" {
		f = os.Getenv("KC_FRONTEND")
	}
	switch f {
	case "", "syntax":
		return "syntax", nil
	case "psi":
		return "psi", nil
	}
	return "", fmt.Errorf("unknown frontend %q: want syntax or psi", f)
}

// MetroPluginID is the id of Metro's compiler plugin, whose options
// MetroOptions are.
const MetroPluginID = "dev.zacsweers.metro.compiler"

// planMetro returns the files, parsed again from srcs, to check with what
// the Metro plugin adds to them, in lib, and the files of Kotlin it adds.
func planMetro(files []*syntax.File, srcs []string, frontend string, lib *check.Library, jobs int, features langfeat.Set) ([]*syntax.File, error) {
	plan, errs := check.PlanMetro(files, lib, features)
	if len(errs) > 0 {
		diags := make([]error, len(errs))
		for i, e := range errs {
			diags[i] = e
		}
		return nil, errors.Join(diags...)
	}
	again := make([]*syntax.File, len(files), len(files)+len(plan.Files))
	parallel(len(files), jobs, func(i int) {
		again[i], _, _ = parse(frontend, files[i].Path, srcs[i])
		if again[i] != nil {
			again[i].Src, again[i].ByteCols = files[i].Src, files[i].ByteCols
		}
	})
	for _, f := range plan.Files {
		pf, perrs := syntax.Parse(f.Path, f.Src)
		if len(perrs) > 0 {
			return nil, perrs[0]
		}
		again = append(again, pf)
	}
	lib.MetroPlan = plan
	return again, nil
}

// reportLost tells lost what recovery left out of files: all of every
// file if one can't be recovered, as none is then checked.
func reportLost(lost func(string, *syntax.Lost), paths, srcs []string, files []*syntax.File, unrecovered bool) {
	for i, f := range files {
		switch {
		case unrecovered:
			end := syntax.Pos{Line: strings.Count(srcs[i], "\n") + 2, Col: 1}
			lost(paths[i], &syntax.Lost{Decls: true, Dropped: []syntax.Span{{From: syntax.Pos{Line: 1, Col: 1}, To: end}}})
		case f.Lost != nil:
			lost(paths[i], f.Lost)
		}
	}
}

// parse parses a source file with frontend. If it has syntax errors, it
// returns all of them, as kotlinc reports them (see syntaxErrors), with
// the file as far as parsing recovered: without the declarations and
// statements that failed, or nil if it can't. soft are the errors of kc's
// parser where it is stricter than kotlinc's, which checkRecovered
// reports unless the checker reports an error on the same line.
//
// kc's parser is the faster, and parses nearly every file that compiles;
// a file it rejects is lowered from psi's tree, which has kotlinc's
// grammar: as a whole if kotlinc's parser accepts it and kc lowers all of
// it, as it does type arguments without a call (Unit<Int>, C<Int>.x,
// which kc's parser doesn't take), else recovered. So is a file whose
// annotation has an argument that doesn't parse (File.BadAnnotationArg),
// whose error kotlinc's parser reports, as psi's does, also for an
// annotation the checker doesn't read, as @Suppress(1 +).
func parse(frontend, path, src string) (f *syntax.File, errs, soft []*syntax.Error) {
	if frontend != "psi" {
		f, perrs := syntax.Parse(path, src)
		if len(perrs) == 0 && !f.AmbiguousLT && !f.BadAnnotationArg {
			return f, nil, nil
		}
		s := psi.Parse(path, src)
		if len(s.Diagnostics()) == 0 {
			if len(perrs) == 0 {
				return f, nil, nil // a comparison for kotlinc too
			}
			if pf := lowerWhole(path, src, s); pf != nil {
				return pf, nil, nil
			}
		}
		f, lerrs := lowerRecovering(s)
		errs, soft = syntaxErrors(path, src, s, perrs, lerrs)
		return f, errs, soft
	}
	s := psi.Parse(path, src)
	f, _, lerrs := lower.File(s)
	if len(lerrs) > 0 {
		// Checked as far as statement-level recovery gets, as with kc's
		// parser.
		rf, rerrs := lowerRecovering(s)
		errs, soft = syntaxErrors(path, src, s, lerrs, rerrs)
		return rf, errs, soft
	}
	return f, nil, nil
}

// lowerWhole returns the file of psi tree s of source src, which has no
// syntax errors but which kc's parser rejects, as lower.File lowers it,
// if what kc's parser rejects is only type arguments without a call,
// Unit<Int> and C<Int>.x: the source parses with them blanked out, so
// that kc's parser reports the other errors it finds, which kotlinc
// reports in later phases. Else, or if it can't lower all of it, nil.
func lowerWhole(path, src string, s *psi.Snapshot) (f *syntax.File) {
	masked, ok := blankTypeArgsWithoutCall(s, src)
	if !ok {
		return nil
	}
	if _, errs := syntax.Parse(path, masked); len(errs) > 0 {
		return nil
	}
	defer func() {
		if recover() != nil {
			f = nil
		}
	}()
	f, _, errs := lower.File(s)
	if len(errs) > 0 {
		return nil
	}
	return f
}

// blankTypeArgsWithoutCall returns src with the type argument lists of
// psi tree s's calls without arguments, x<Int>, blanked out, each rune
// but newlines a space, so that the rest keeps its positions, and
// whether there were any.
func blankTypeArgsWithoutCall(s *psi.Snapshot, src string) (string, bool) {
	var sb strings.Builder
	end := 0 // of the source written to sb
	for id := 1; id <= s.NodeCount(); id++ {
		n := s.Node(psi.NodeID(id))
		if n.NumericKind() != psi.KindCALL_EXPRESSION || n.ChildKind(psi.KindVALUE_ARGUMENT_LIST).Valid() ||
			n.ChildKind(psi.KindLAMBDA_ARGUMENT).Valid() {
			continue
		}
		ta := n.ChildKind(psi.KindTYPE_ARGUMENT_LIST)
		if !ta.Valid() {
			continue
		}
		r := ta.Range()
		if r.Start < end {
			continue // in a list blanked out already
		}
		sb.WriteString(src[end:r.Start])
		for _, c := range src[r.Start:r.End] {
			if c == '\n' {
				sb.WriteByte('\n')
			} else {
				sb.WriteByte(' ')
			}
		}
		end = r.End
	}
	if end == 0 {
		return "", false
	}
	sb.WriteString(src[end:])
	return sb.String(), true
}

// lowerRecovering returns the file of psi tree s as lower.FileRecovering
// recovers it, and its errors, or nil if it can't.
func lowerRecovering(s *psi.Snapshot) (f *syntax.File, errs []*syntax.Error) {
	defer func() {
		// A file the token parser rejects can hold what lowering has no
		// case for; it is then left unchecked, with its syntax errors.
		if recover() != nil {
			f, errs = nil, nil
		}
	}()
	f, _, errs = lower.FileRecovering(s)
	return f, errs
}

// checkRecovered checks files, some of which have syntax errors, errLists
// by file, as far as the parser recovered them, and returns the syntax
// errors, diags, with the checker's errors but for those at or after a
// syntax error on a line recovery left code out of: a declaration or
// statement with a syntax error is left out of its file, so the
// checker's errors there would be about what parsing left
// (syntax.ErrorLines).
// Of its warnings, added to warnings, only those are reported that what
// is left out can't be the reason for (check.Options.Recovered): many
// are about what isn't used, which a declaration left out may use. The
// errors of softLists, kc's parser's where kotlinc's parser reports
// none, are reported only on lines the checker reports no error on:
// there, the checker's is kotlinc's error.
// The checker's syntax errors, those of annotation arguments it parses,
// aren't reported on a line with a syntax error: psi's are kotlinc's.
// ownSyntaxErrors are the checker's errors judged by the syntax of the
// declaration they are on alone, which code recovery left out of the
// line can't be the reason for: kotlinc reports them on what it keeps.
var ownSyntaxErrors = map[string]bool{
	"VARIABLE_WITH_NO_TYPE_NO_INITIALIZER": true, // var (var x) = p
}

func checkRecovered(files []*syntax.File, errLists, softLists [][]*syntax.Error, lib *check.Library, opts Options, major uint16, diags []error, warnings *[]*syntax.Error) error {
	syntaxLines := map[string]syntax.ErrorLines{}
	errLines := map[string]map[int]bool{} // the lines with syntax errors
	for i, es := range errLists {
		ps := make([]syntax.Pos, len(es))
		lines := map[int]bool{}
		for j, e := range es {
			ps[j] = e.Pos
			lines[e.Pos.Line] = true
		}
		syntaxLines[files[i].Path] = syntax.NewErrorLines(files[i], ps)
		errLines[files[i].Path] = lines
	}
	// A multiplatform module's expect declarations are matched with the
	// actual ones that recovery kept, as in the module's check.
	if opts.MultiPlatform {
		check.ExpectView(files)
	}
	checked, _ := check.CheckOptions(context.Background(), files, lib, opts.Jobs, nil, check.Options{JVMTarget: major,
		Warnings: true, Recovered: true, ExtraWarnings: opts.ExtraWarnings, ExperimentalWarnings: opts.ExperimentalWarnings, ReturnValues: opts.ReturnValues, EscapingFunctions: opts.EscapingFunctions, KotlinPackage: !opts.AllowKotlinPackage, Features: opts.Features,
		NotMultiplatform: !opts.MultiPlatform, Fragments: opts.Fragments, Lenient: opts.Lenient, SeparateKmp: opts.SeparateKmp && opts.MultiPlatform, MatchExpects: opts.MultiPlatform,
		// Expect and actual classes aren't in Beta here unless the
		// compilation is multiplatform and they are.
		ExpectActualClasses: opts.ExpectActualClasses || !opts.MultiPlatform})
	checkerLines := map[string]map[int]bool{}
	for _, e := range checked {
		if e.IsWarning() {
			*warnings = append(*warnings, e)
			continue
		}
		if e.Name == "SYNTAX" && errLines[e.File][e.Pos.Line] {
			continue
		}
		if !syntaxLines[e.File].Hides(e.Pos) || ownSyntaxErrors[e.Name] {
			diags = append(diags, e)
			if checkerLines[e.File] == nil {
				checkerLines[e.File] = map[int]bool{}
			}
			checkerLines[e.File][e.Pos.Line] = true
		}
	}
	for _, es := range softLists {
		for _, e := range es {
			if !checkerLines[e.File][e.Pos.Line] {
				diags = append(diags, e)
			}
		}
	}
	return errors.Join(diags...)
}
