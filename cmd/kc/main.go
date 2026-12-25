// Command kc compiles a subset of Kotlin to JVM class files.
//
//	kc [@argfile] [-d outdir] [-cp path] [-build-cp path] [-module-name name] [-jvm-target version] [-Xjdk-release=version] [-Xmodule-path=path] [-Xadd-modules=modules] [-Xstring-concat=mode] [-Xlambdas=mode] [-Xsam-conversions=mode] [-lombok] [-parcelize] [-serialization] [-compose] [-metro] [-P plugin:id:key=value] [-Xdebug] [-Werror] [-nowarn] [-Wextra] [-Xrender-internal-diagnostic-names] [-Xexplicit-api=mode] [-Xreturn-value-checker=mode] [-Xescaping-functions=+fq,-fq] [-Xmulti-platform] [-Xfragments names -Xfragment-sources f:path,... -Xfragment-refines a:b,...] [-Xcommon-sources paths] [-XXlenient-mode] [-Xseparate-kmp-compilation] [-Xexpect-actual-classes] [-Xjvm-expose-boxed] [-Xemit-jvm-type-annotations] [-Xallow-kotlin-package] [-Xno-param-assertions] [-Xno-call-assertions] [-Xno-receiver-assertions] [-Xassertions=mode] [-XXLanguage:+Feature] [-Xname-based-destructuring=mode] [-Xexplicit-context-arguments] [-Xcontext-sensitive-resolution] [-Xcompanion-blocks] [-Xcompanion-blocks-and-extensions] [-Xcollection-literals] [-Xlocal-type-aliases] [-Xconsistent-data-class-copy-visibility] [-Xcallable-references-to-contextual] [-language-version version] [-api-version version] [-Xjsr305=level] [-Xjspecify-annotations=level] [-Xnullability-annotations=@fq:level] [-j N] [-time] [-cpuprofile file] [-memprofile file] [-blockprofile file] [-features] files-or-dirs...
//	kc -serve [-libraries N]
//	kc -version
//
// An argument @file stands for the arguments in the file, separated by
// whitespace, which quotes ("a b" or 'a b') group, as kotlinc's and
// java's argument files.
//
// kc -serve compiles again and again, as a tool that runs many small
// compiles (bench/conformance) asks: see serve.go.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/check"
	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/codegen"
	"github.com/barteo/kotlin-compiler-go/internal/driver"
	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// version is the release this kc was built as. The release workflow
// (.github/workflows/release.yml) sets it with
// -ldflags "-X main.version=<tag>".
var version = "dev"

func main() {
	// No sampling of allocations unless -memprofile asks for it: linking
	// runtime/pprof turns it on, and each sample walks the checker's deep
	// stacks, ≈2% of a compile's instructions.
	runtime.MemProfileRate = 0
	if len(os.Args) == 2 && (os.Args[1] == "-version" || os.Args[1] == "--version") {
		printVersion(os.Stdout)
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "-kotlin-version" || os.Args[1] == "--kotlin-version") {
		fmt.Println(classfile.KotlinVersion)
		return
	}
	if len(os.Args) >= 2 && (os.Args[1] == "-serve" || os.Args[1] == "--serve") {
		flags := flag.NewFlagSet("kc -serve", flag.ExitOnError)
		max := flags.Int("libraries", 16, "how many class paths, with what was read from them, to keep for later compiles when no compile uses them")
		flags.Parse(os.Args[2:])
		if flags.NArg() > 0 {
			fmt.Fprintln(os.Stderr, "usage: kc -serve [-libraries N]")
			os.Exit(2)
		}
		// The answers go to stdout, where what the compiler wrote would
		// garble them.
		out := os.Stdout
		os.Stdout = os.Stderr
		tuneGC(128 << 20) // several servers may stay
		if err := serve(os.Stdin, out, *max); err != nil {
			fmt.Fprintln(os.Stderr, "kc -serve:", err)
			os.Exit(1)
		}
		return
	}
	tuneGC(256 << 20)
	code, _ := compile(os.Args[1:], os.Stderr, nil)
	os.Exit(code)
}

// printVersion writes kc's version, the Go release it was built with and
// its platform. A build that isn't a release's names its commit, if Go
// recorded one.
func printVersion(w io.Writer) {
	v := version
	if v == "dev" {
		if info, ok := debug.ReadBuildInfo(); ok {
			var rev, modified string
			for _, s := range info.Settings {
				switch s.Key {
				case "vcs.revision":
					rev = s.Value
				case "vcs.modified":
					modified = s.Value
				}
			}
			if rev != "" {
				v += " (" + rev
				if modified == "true" {
					v += ", modified"
				}
				v += ")"
			}
		}
	}
	fmt.Fprintf(w, "kc %s %s %s/%s\n", v, runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

// compile compiles as the command line args say, writing diagnostics to
// stderr, and returns the exit code and the compiler's error, if it ran.
// libs, if set, keeps class paths for later compiles: see
// driver.Libraries.
func compile(args []string, stderr io.Writer, libs *driver.Libraries) (int, error) {
	args, err := expandArgFiles(args)
	if err != nil {
		fmt.Fprintln(stderr, "kc:", err)
		return 2, nil
	}
	// -XXLanguage:+Name takes its value after a colon, which Go's flag
	// package can't parse.
	var langArgs langfeat.Args
	args = slices.DeleteFunc(args, func(a string) bool {
		v, ok := strings.CutPrefix(a, "-XXLanguage:")
		if ok {
			langArgs.XXLanguage(v)
		}
		return ok
	})
	flags := flag.NewFlagSet("kc", flag.ContinueOnError)
	flags.SetOutput(stderr)
	outDir := flags.String("d", ".", "output directory for class files")
	jobs := flags.Int("j", runtime.NumCPU(), "number of parallel workers")
	timing := flags.Bool("time", false, "print per-phase timings to stderr")
	cpuProfile := flags.String("cpuprofile", "", "write a CPU profile of the compile to this file, for go tool pprof")
	memProfile := flags.String("memprofile", "", "write a profile of the allocations to this file at the end of the compile, for go tool pprof; on kc -serve it counts those of the earlier compiles too")
	blockProfile := flags.String("blockprofile", "", "write a profile of where goroutines waited during the compile to this file, for go tool pprof")
	features := flags.Bool("features", false, "print diagnostics as path, line:col, severity (error or warning), the diagnostic's name if known, unsupported feature and message, separated by tabs")
	werror := flags.Bool("Werror", false, "fail the compile if there are warnings, as kotlinc's -Werror")
	nowarn := flags.Bool("nowarn", false, "don't report warnings, as kotlinc's -nowarn")
	renderNames := flags.Bool("Xrender-internal-diagnostic-names", false, "print each diagnostic's name before its message, as kotlinc's -Xrender-internal-diagnostic-names: [UNNECESSARY_SAFE_CALL]")
	wextra := flags.Bool("Wextra", false, "also report the warnings of kotlinc's extra checkers, as kotlinc's -Wextra (UNREACHABLE_CODE)")
	experimental := flags.Bool("Xuse-fir-experimental-checkers", false, "also report the warnings of kotlinc's experimental checkers, as kotlinc's -Xuse-fir-experimental-checkers (REDUNDANT_INTERPOLATION_PREFIX)")
	var classPath string
	flags.StringVar(&classPath, "cp", "", "class path: jars and directories separated by "+string(os.PathListSeparator))
	flags.StringVar(&classPath, "classpath", "", "same as -cp")
	friendPaths := flags.String("friend-paths", "", "entries of the class path whose internal declarations are visible, as a unit test's main code (kotlinc's -Xfriend-paths), separated by "+string(os.PathListSeparator))
	modulePath := flags.String("Xmodule-path", "", "jars and directories of Java modules, separated by the path list separator, as kotlinc's -Xmodule-path: the modules of the unnamed module's graph (see -Xadd-modules) or those a named module, of a module-info.java of the Java sources, reads")
	addModules := flags.String("Xadd-modules", "", "modules, separated by commas, that the module graph has besides those the compile's module reads, as kotlinc's -Xadd-modules: ALL-MODULE-PATH for all of -Xmodule-path's")
	javaRoots := flags.String("Xjava-source-roots", "", "directories of Java sources, separated by commas, as kotlinc's -Xjava-source-roots: the Kotlin code sees a top-level class of one only in the file its name puts it in, <package's directories>/<Name>.java")
	buildPaths := flags.String("build-cp", "", "entries of the class path that the build writes, as its earlier modules' jars and class directories, separated by "+string(os.PathListSeparator)+": kc -serve reads them anew for each compile over the others, which it keeps")
	jdkHome := flags.String("jdk-home", "", "JDK whose classes to use (default: $JAVA_HOME, or the java command on PATH)")
	noJDK := flags.Bool("no-jdk", false, "don't use JDK classes")
	moduleName := flags.String("module-name", "main", "the module's name, which internal members' JVM names end with")
	lombok := flags.Bool("lombok", false, "compile as kotlinc does with the lombok compiler plugin: the members Lombok gives the module's Java classes are visible")
	parcelize := flags.Bool("parcelize", false, "compile as kotlinc does with the parcelize compiler plugin: classes annotated @Parcelize get their Parcelable members")
	serialization := flags.Bool("serialization", false, "compile as kotlinc does with the kotlinx.serialization compiler plugin: classes annotated @Serializable get their serializers")
	compose := flags.Bool("compose", false, "compile as kotlinc does with the Compose compiler plugin: @Composable functions take a Composer and change flags")
	metro := flags.Bool("metro", false, "compile as kotlinc does with the Metro dependency injection compiler plugin: @DependencyGraph interfaces get implementations")
	debug := flags.Bool("Xdebug", false, "compile as kotlinc's -Xdebug: suspend functions keep dead variables' values for debuggers")
	var optIns []string
	flags.Func("opt-in", "opt in to the requirement marker with this qualified name, as kotlinc's -opt-in; may be repeated", func(v string) error {
		optIns = append(optIns, v)
		return nil
	})
	var escapingFunctions []string
	flags.Func("Xescaping-functions", "add (+fq.name) or remove (-fq.name) a callable whose lambda arguments are judged for escaping local variables, as kotlinc's -Xescaping-functions, with -XXLanguage:+ReportEscapingCapturedVariable and -Wextra; a list separated by commas, may be repeated", func(v string) error {
		for _, e := range strings.Split(v, ",") {
			if e = strings.TrimSpace(e); e == "" {
				continue
			}
			if e[0] != '+' && e[0] != '-' {
				return fmt.Errorf("%q: +fq.name or -fq.name expected", e)
			}
			escapingFunctions = append(escapingFunctions, e)
		}
		return nil
	})
	plugins := pluginOptions{metro: map[string]string{}}
	flags.Func("P", "compiler plugins' options, as kotlinc's -P: plugin:<id>:key=value, or several separated by commas, of org.jetbrains.kotlin.allopen (annotation, preset: spring, quarkus, micronaut or jpa) and org.jetbrains.kotlin.noarg (annotation, preset: jpa, invokeInitializers), whose annotations turn them on, of dev.zacsweers.metro.compiler, for -metro, and of the other plugins kc has; may be repeated", plugins.set)
	// (Keep -Werror and -nowarn above: the flags from here are another
	// change's.)
	jvmTarget := flags.String("jvm-target", "1.8", "the JVM version the class files are for, as kotlinc's -jvm-target: 1.8, or 9 to 28. Inline functions of class files built for a higher one can't be inlined")
	jdkRelease := flags.String("Xjdk-release", "", "compile against the API of this Java release, as kotlinc's -Xjdk-release and javac's --release: 1.8 or 8, or 9 and later, read from the JDK's lib/ct.sym; also the -jvm-target, unless given (1.8 for 8)")
	lambdas := flags.String("Xlambdas", "indy", "how lambdas of function types compile, as kotlinc's -Xlambdas: indy (the default: invokedynamic call sites, LambdaMetafactory) or class (a class of its own for each, which extends kotlin.jvm.internal.Lambda)")
	samConversions := flags.String("Xsam-conversions", "indy", "how lambdas and function values converted to Java and fun interfaces compile, as kotlinc's -Xsam-conversions: indy (the default: invokedynamic call sites, LambdaMetafactory) or class (a class of its own for each lambda, a wrapper class for function values)")
	stringConcat := flags.String("Xstring-concat", "", "how string templates are concatenated from -jvm-target 9, as kotlinc's -Xstring-concat: indy-with-constants (the default: StringConcatFactory.makeConcatWithConstants), indy (makeConcat) or inline (StringBuilder)")
	explicitAPI := flags.String("Xexplicit-api", "disable", "kotlinc's explicit API mode: strict (errors) or warning (warnings) where a declaration of the public API doesn't say its visibility or its inferred type, or disable")
	explicitReturnTypes := flags.String("XXexplicit-return-types", "disable", "as kotlinc's -XXexplicit-return-types: strict (errors) or warning (warnings) where a declaration of the public API doesn't say its inferred type, or disable")
	returnValues := flags.String("Xreturn-value-checker", "default", "kotlinc's return value checker: check (warn of the unused values of calls of must-use declarations, the default), full (also make the program's declarations must-use) or disable")
	flags.BoolFunc("Xmulti-platform", "compile multiplatform sources' expect and actual declarations, as kotlinc's -Xmulti-platform, without which they are errors", func(v string) error {
		if v != "false" {
			langArgs.MultiPlatformFlag()
		}
		return nil
	})
	expectActualClasses := flags.Bool("Xexpect-actual-classes", false, "as kotlinc's -Xexpect-actual-classes: don't warn that expect and actual classes are in Beta (EXPECT_ACTUAL_CLASSIFIERS_ARE_IN_BETA_WARNING)")
	lenient := flags.Bool("XXlenient-mode", false, "as kotlinc's -XXlenient-mode: an expect declaration of a common fragment needs no actual declaration")
	separateKmp := flags.Bool("Xseparate-kmp-compilation", false, "as kotlinc's -Xseparate-kmp-compilation: with -Xmulti-platform, the classes of the declarations' signatures whose supertypes the class path lacks are errors (MISSING_DEPENDENCY_SUPERCLASS)")
	var fragmentArgs driver.FragmentArgs
	flags.Func("Xfragments", "the fragments (source sets) of a multiplatform module, as kotlinc's -Xfragments: names separated by commas; implies -Xmulti-platform", func(v string) error {
		langArgs.MultiPlatformFlag()
		return fragmentArgs.Names(v)
	})
	flags.Func("Xfragment-sources", "the source files of the fragments, as kotlinc's -Xfragment-sources: fragment:path, separated by commas", fragmentArgs.Sources)
	flags.Func("Xfragment-refines", "which fragments refine which, as kotlinc's -Xfragment-refines: fragment:refined, separated by commas", fragmentArgs.Refines)
	flags.Func("Xcommon-sources", "the source files of the common fragment, as kotlinc's -Xcommon-sources: paths separated by commas; the others are the platform fragment's", fragmentArgs.Common)
	languageVersion := flags.String("language-version", "", "the version of the Kotlin language the program is in, as kotlinc's -language-version, and 2.0 and 2.1: 2.0 to 2.5 (the default). Compilers of that version and later read the classes; errors that a later version made of warnings are warnings; but features of later versions aren't refused")
	apiVersion := flags.String("api-version", "", "the version of the Kotlin standard library's API the program may use, as kotlinc's -api-version: 2.2 to 2.5 (default the language version, or the standard library's if older). Declarations of a later @SinceKotlin version are unavailable, and @DeprecatedSinceKotlin's versions are judged against it")
	var jsr305 []string
	flags.Func("Xjsr305", "the report level of JSR-305's nicknames and defaults, as kotlinc's -Xjsr305: ignore, warn (the default) or strict; under-migration:level for those annotated @UnderMigration; @fq.Name:level for one annotation class; may be repeated, or a list separated by commas", func(v string) error {
		jsr305 = append(jsr305, v)
		return nil
	})
	var jspecify []string
	flags.Func("Xjspecify-annotations", "the report level of jSpecify's nullability annotations, as kotlinc's -Xjspecify-annotations: strict (the default: they make types), warn (only warnings) or ignore (as if absent, with the defaults of JSR-305 and Chromium); the last given counts", func(v string) error {
		jspecify = append(jspecify, v)
		return nil
	})
	var nullability []string
	flags.Func("Xnullability-annotations", "the report levels of Java's nullability and mutability annotations, as kotlinc's -Xnullability-annotations: @fq.Name:level for an annotation class or the annotations of a package, level ignore, warn or strict; may be repeated, or a list separated by commas", func(v string) error {
		nullability = append(nullability, v)
		return nil
	})
	flags.Func("Xname-based-destructuring", "name-based destructuring, as kotlinc's -Xname-based-destructuring: only-syntax (square brackets and the full form, on by default), name-mismatch (also warn of val (a, b) = e whose names aren't the properties') or complete (val (a, b) = e reads the properties a and b)", func(v string) error {
		langArgs.NameBasedDestructuringMode(v)
		return nil
	})
	flags.BoolFunc("Xexplicit-context-arguments", "pass context arguments by name, needsA(a = A()), as kotlinc's -Xexplicit-context-arguments", func(v string) error {
		if v != "false" {
			langArgs.ExplicitContextArgumentsFlag()
		}
		return nil
	})
	flags.BoolFunc("Xcontext-sensitive-resolution", "resolve a simple name by its expected type, val c: Color = RED, and is Left by the subject's sealed class, as kotlinc's -Xcontext-sensitive-resolution", func(v string) error {
		if v != "false" {
			langArgs.ContextSensitiveResolutionFlag()
		}
		return nil
	})
	flags.BoolFunc("Xcompanion-blocks", "declare a class's static members in companion { ... } blocks, called C.f(), as kotlinc's -Xcompanion-blocks", func(v string) error {
		if v != "false" {
			langArgs.CompanionBlocksFlag()
		}
		return nil
	})
	flags.BoolFunc("Xcompanion-blocks-and-extensions", "companion blocks and companion extensions, companion fun C.f() called C.f(), as kotlinc's -Xcompanion-blocks-and-extensions", func(v string) error {
		if v != "false" {
			langArgs.CompanionBlocksAndExtensionsFlag()
		}
		return nil
	})
	flags.BoolFunc("Xcollection-literals", "collection literals, [a, b] calling the expected type's operator of or listOf, as kotlinc's -Xcollection-literals", func(v string) error {
		if v != "false" {
			langArgs.CollectionLiteralsFlag()
		}
		return nil
	})
	flags.BoolFunc("Xlocal-type-aliases", "typealiases declared in blocks and local classes, as kotlinc's -Xlocal-type-aliases", func(v string) error {
		if v != "false" {
			langArgs.LocalTypeAliasesFlag()
		}
		return nil
	})
	flags.BoolFunc("Xconsistent-data-class-copy-visibility", "give data classes' copy() the visibility of their primary constructors, as kotlinc's -Xconsistent-data-class-copy-visibility: as @ConsistentCopyVisibility on each that isn't annotated @ExposedCopyVisibility", func(v string) error {
		if v != "false" {
			langArgs.ConsistentDataClassCopyVisibilityFlag()
		}
		return nil
	})
	flags.BoolFunc("Xcallable-references-to-contextual", "references to functions and properties with context parameters, ::f, which bind the context arguments in scope, as kotlinc's -Xcallable-references-to-contextual", func(v string) error {
		if v != "false" {
			langArgs.CallableReferencesToContextualFlag()
		}
		return nil
	})
	allowKotlinPackage := flags.Bool("Xallow-kotlin-package", false, "allow the program's files to be in the kotlin package, as kotlinc's -Xallow-kotlin-package")
	jvmExposeBoxed := flags.Bool("Xjvm-expose-boxed", false, "expose every declaration with value classes in its signature that @JvmExposeBoxed could expose, as kotlinc's -Xjvm-expose-boxed")
	jvmDefault := flags.String("jvm-default", "enable", "how interfaces' bodies compile, as with kotlinc: enable (JVM default methods, also in DefaultImpls classes; kotlinc's default), no-compatibility (JVM default methods alone) or disable (DefaultImpls classes)")
	var assertions codegen.Assertions
	flags.BoolVar(&assertions.NoParam, "Xno-param-assertions", false, "don't check that the parameters of non-private functions of non-null types aren't null, as kotlinc's -Xno-param-assertions")
	flags.BoolVar(&assertions.NoCall, "Xno-call-assertions", false, "don't check that values of platform types (from Java) used as non-null types aren't null, as kotlinc's -Xno-call-assertions")
	flags.BoolVar(&assertions.NoReceiver, "Xno-receiver-assertions", false, "don't check that values of platform types passed as extension receivers aren't null, as kotlinc's -Xno-receiver-assertions")
	flags.StringVar(&assertions.Mode, "Xassertions", codegen.AssertLegacy, "how calls of kotlin.assert are compiled, as kotlinc's -Xassertions: legacy (the standard library's, which checks kotlin._Assertions.ENABLED; the default), jvm (checked if the class's assertions are enabled, as Java's assert), always-enable or always-disable (not evaluated)")
	javaParameters := flags.Bool("java-parameters", false, "write methods' parameter names in the class files for Java reflection (java.lang.reflect.Parameter), as kotlinc's -java-parameters")
	emitTypeAnnotations := flags.Bool("Xemit-jvm-type-annotations", false, "write the annotations of the types in signatures as JVM type annotations too, as kotlinc's -Xemit-jvm-type-annotations")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "usage: kc -version | kc -kotlin-version | kc [-d outdir] [-cp path] [-module-name name] [-jvm-target version] [-Xjdk-release=version] [-java-parameters] [-lombok] [-parcelize] [-serialization] [-compose] [-metro] [-P plugin:id:key=value] [-Werror] [-nowarn] [-Wextra] [-Xrender-internal-diagnostic-names] [-Xexplicit-api=mode] [-Xreturn-value-checker=mode] [-Xescaping-functions=+fq,-fq] [-Xmulti-platform] [-Xfragments names -Xfragment-sources f:path,... -Xfragment-refines a:b,...] [-Xcommon-sources paths] [-XXlenient-mode] [-Xseparate-kmp-compilation] [-Xexpect-actual-classes] [-Xjvm-expose-boxed] [-Xallow-kotlin-package] [-language-version version] [-api-version version] [-Xjsr305=level] [-Xjspecify-annotations=level] [-Xnullability-annotations=@fq:level] [-j N] [-time] files-or-dirs...")
		flags.PrintDefaults()
	}
	var more kotlincArgs
	if args, err = more.translate(flags, args, &langArgs); err != nil {
		fmt.Fprintln(stderr, "kc: error:", err)
		return 2, nil
	}
	if err := flags.Parse(args); err != nil {
		return 2, nil
	}
	if !*nowarn {
		for _, w := range more.warnings {
			fmt.Fprintln(stderr, "kc: warning:", w)
		}
	}
	if flags.NArg() == 0 {
		flags.Usage()
		return 2, nil
	}

	var paths []string
	for _, arg := range flags.Args() {
		err := filepath.WalkDir(arg, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && (p == arg || strings.HasSuffix(p, ".kt")) {
				paths = append(paths, p)
			}
			return nil
		})
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1, nil
		}
	}
	if len(paths) == 0 {
		fmt.Fprintf(stderr, "kc: no .kt files in %s\n", strings.Join(flags.Args(), " "))
		return 1, nil
	}

	apiMode, ok := check.ParseAPIMode(*explicitAPI)
	if !ok {
		fmt.Fprintf(stderr, "kc: unsupported -Xexplicit-api=%s: strict, warning or disable\n", *explicitAPI)
		return 2, nil
	}
	returnTypesMode, ok := check.ParseAPIMode(*explicitReturnTypes)
	if !ok {
		fmt.Fprintf(stderr, "kc: unsupported -XXexplicit-return-types=%s: strict, warning or disable\n", *explicitReturnTypes)
		return 2, nil
	}
	returnValueMode, ok := check.ParseReturnValueMode(*returnValues)
	if !ok {
		fmt.Fprintf(stderr, "kc: unsupported -Xreturn-value-checker=%s: check, full, disable or default\n", *returnValues)
		return 2, nil
	}
	langArgs.LanguageVersion(*languageVersion)
	languageFeatures := langArgs.Set()
	language := languageFeatures.Version()
	if len(langArgs.Errors) > 0 {
		for _, e := range langArgs.Errors {
			fmt.Fprintln(stderr, "kc: error:", e)
		}
		return 2, nil
	}
	if !*nowarn {
		for _, w := range langArgs.Warnings {
			fmt.Fprintln(stderr, "kc: warning:", w)
		}
	}
	if !isSet(flags, "jvm-default") && !language.Has("JvmDefaultEnableByDefault") {
		*jvmDefault = "disable"
	}
	if *jvmDefault != "no-compatibility" && *jvmDefault != "enable" && *jvmDefault != "disable" {
		fmt.Fprintf(stderr, "kc: unsupported -jvm-default=%s: no-compatibility, enable or disable\n", *jvmDefault)
		return 2, nil
	}
	jsr305Settings, jsr305Warnings, jsr305Errors := check.ParseJSR305(jsr305)
	if len(jsr305Errors) > 0 {
		for _, e := range jsr305Errors {
			fmt.Fprintln(stderr, "kc: error:", e)
		}
		return 2, nil
	}
	if !*nowarn {
		for _, w := range jsr305Warnings {
			fmt.Fprintln(stderr, "kc: warning:", w)
		}
	}
	jspecifyLevel, jspecifyErrors := check.ParseJSpecify(jspecify)
	if len(jspecifyErrors) > 0 {
		for _, e := range jspecifyErrors {
			fmt.Fprintln(stderr, "kc: error:", e)
		}
		return 2, nil
	}
	nullabilityLevels, nullabilityErrors := check.ParseNullabilityAnnotations(nullability)
	if len(nullabilityErrors) > 0 {
		for _, e := range nullabilityErrors {
			fmt.Fprintln(stderr, "kc: error:", e)
		}
		return 2, nil
	}
	if len(jspecify) == 0 {
		// As kotlinc, which reads jSpecify's level from
		// -Xnullability-annotations without -Xjspecify-annotations.
		jspecifyLevel = nullabilityLevels.JSpecifyLevel()
	}
	if *apiVersion == "" && language != langfeat.Latest {
		*apiVersion = language.String()
	} else if *apiVersion != "" {
		warning, err := classfile.ParseAPIVersion(*apiVersion, language.String())
		if err != nil {
			fmt.Fprintln(stderr, "kc: error:", err)
			return 2, nil
		}
		if warning != "" && !*nowarn {
			fmt.Fprintln(stderr, "kc: warning:", warning)
		}
	}
	releaseNum, releaseTarget, releaseErrs := jdkReleaseFlag(*jdkRelease, *jvmTarget, isSet(flags, "jvm-target"))
	if len(releaseErrs) > 0 {
		for _, e := range releaseErrs {
			fmt.Fprintln(stderr, "kc: error:", e)
		}
		return 2, nil
	}
	if releaseTarget != "" {
		*jvmTarget = releaseTarget
	}
	if _, ok := classfile.TargetMajor(*jvmTarget); !ok {
		fmt.Fprintf(stderr, "kc: unsupported -jvm-target %s: 1.8, or 9 to 28\n", *jvmTarget)
		return 2, nil
	}
	if !codegen.ValidAssertionsMode(assertions.Mode) {
		fmt.Fprintf(stderr, "kc: unsupported -Xassertions=%s: always-enable, always-disable, jvm or legacy\n", assertions.Mode)
		return 2, nil
	}
	switch *stringConcat {
	case "", "indy-with-constants", "indy", "inline":
	default:
		fmt.Fprintf(stderr, "kc: unsupported -Xstring-concat %s: indy-with-constants, indy or inline\n", *stringConcat)
		return 2, nil
	}
	if major, _ := classfile.TargetMajor(*jvmTarget); major < classfile.Java9 && (*stringConcat == "indy" || *stringConcat == "indy-with-constants") && !*nowarn {
		fmt.Fprintf(stderr, "kc: warning: `-Xstring-concat=%s` does nothing with JVM target `%s`.\n", *stringConcat, *jvmTarget)
	}
	if *samConversions != "indy" && *samConversions != "class" {
		fmt.Fprintf(stderr, "kc: unsupported -Xsam-conversions %s: indy or class\n", *samConversions)
		return 2, nil
	}
	if *lambdas != "indy" && *lambdas != "class" {
		fmt.Fprintf(stderr, "kc: unsupported -Xlambdas %s: indy or class\n", *lambdas)
		return 2, nil
	}
	var stabilityConfigs []string
	if *compose {
		if !*nowarn {
			for _, w := range plugins.warnings {
				fmt.Fprintf(stderr, "warning: %s\n", w)
			}
		}
		for _, path := range plugins.stabilityConfigs {
			b, err := os.ReadFile(path)
			if err != nil {
				if !*nowarn {
					fmt.Fprintf(stderr, "warning: Stability configuration file not found at %s\n", path)
				}
				continue
			}
			stabilityConfigs = append(stabilityConfigs, string(b))
		}
	}
	lombokConfig := ""
	if *lombok && !*nowarn {
		fmt.Fprintln(stderr, "warning: Lombok Kotlin compiler plugin is an experimental feature. See: https://kotlinlang.org/docs/components-stability.html.")
	}
	if *lombok && plugins.lombokConfig != "" {
		b, err := os.ReadFile(plugins.lombokConfig)
		if err != nil && !*nowarn {
			path := plugins.lombokConfig
			if abs, err := filepath.Abs(path); err == nil {
				path = abs
			}
			fmt.Fprintf(stderr, "warning: lombok.config file not found: %s\n", path)
		}
		lombokConfig = string(b)
	}
	opts := driver.Options{StabilityConfigs: stabilityConfigs, ParcelizeAnnotations: plugins.parcelize, Lombok: *lombok, LombokConfig: lombokConfig, OutDir: *outDir, JVMTarget: *jvmTarget, StringConcat: *stringConcat, Jobs: *jobs, JDKHome: *jdkHome, NoJDK: *noJDK, JDKRelease: releaseNum, ModuleName: *moduleName,
		NoJVMDefault: *jvmDefault == "disable", JVMDefaultCompat: *jvmDefault == "enable", JavaParameters: *javaParameters, Parcelize: *parcelize, AllOpen: plugins.allOpen, NoArg: plugins.noArg, NoArgInitializers: plugins.noArgInit, SamWithReceiver: plugins.samWithReceiver, Assignment: plugins.assignment, PowerAssert: plugins.powerAssert, Serialization: *serialization, Compose: *compose, Metro: *metro, MetroOptions: plugins.metro, Debug: *debug, OptIns: optIns,
		ExtraWarnings: *wextra, ExperimentalWarnings: *experimental, ExplicitAPI: apiMode, ExplicitReturnTypes: returnTypesMode, ReturnValues: returnValueMode, EscapingFunctions: escapingFunctions, MultiPlatform: languageFeatures.On(langfeat.MultiPlatformProjects), Lenient: *lenient, SeparateKmp: *separateKmp, ExpectActualClasses: *expectActualClasses, JvmExposeBoxed: *jvmExposeBoxed, AllowKotlinPackage: *allowKotlinPackage, APIVersion: *apiVersion, JSR305: jsr305Settings, JSpecify: jspecifyLevel, NullabilityAnnotations: nullabilityLevels,
		Features: languageFeatures, NoWarn: *nowarn, Libraries: libs, JavaTypes: true}
	opts.LambdasClass = *lambdas == "class"
	opts.SAMClass = *samConversions == "class"
	opts.Assertions = assertions
	opts.EmitTypeAnnotations = *emitTypeAnnotations
	if opts.Fragments, err = fragmentArgs.Fragments(); err != nil {
		fmt.Fprintln(stderr, "kc: error:", err)
		return 2, nil
	}
	if classPath != "" {
		opts.ClassPath = filepath.SplitList(classPath)
	}
	opts.ClassPath = append(opts.ClassPath, more.libraries()...)
	opts.FirstTarget = !language.Has("PropertyParamAnnotationDefaultTargetMode")
	if more.targetsSet {
		opts.FirstTarget = more.firstTarget
	}
	jar := ""
	if strings.HasSuffix(*outDir, ".jar") {
		// As kotlinc, a jar rather than a directory.
		jar = *outDir
		if opts.OutDir, err = os.MkdirTemp("", "kc-jar-"); err != nil {
			fmt.Fprintln(stderr, "kc: error:", err)
			return 1, nil
		}
		defer os.RemoveAll(opts.OutDir)
	}
	if *friendPaths != "" {
		opts.FriendPaths = filepath.SplitList(*friendPaths)
	}
	if *modulePath != "" {
		opts.ModulePath = filepath.SplitList(*modulePath)
	}
	if *addModules != "" {
		opts.AddModules = strings.Split(*addModules, ",")
	}
	if *javaRoots != "" {
		opts.JavaSourceRoots = strings.Split(*javaRoots, ",")
	}
	if *buildPaths != "" {
		opts.BuildClassPath = filepath.SplitList(*buildPaths)
	}
	if *timing {
		opts.Timing = stderr
	}
	if *cpuProfile != "" {
		f, err := os.Create(*cpuProfile)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1, nil
		}
		defer f.Close()
		if err := pprof.StartCPUProfile(f); err != nil {
			fmt.Fprintln(stderr, err)
			return 1, nil
		}
		defer pprof.StopCPUProfile()
	}
	if *memProfile != "" {
		// A sample per 4 KB allocated, rather than per 512 KB: a compile
		// allocates too little for the default to show where.
		rate := runtime.MemProfileRate
		runtime.MemProfileRate = 4096
		defer func() {
			// The profile has what was allocated up to the last collection.
			runtime.GC()
			// Written at the rate it was sampled at, which pprof
			// scales the samples by.
			if f, err := os.Create(*memProfile); err == nil {
				pprof.Lookup("allocs").WriteTo(f, 0)
				f.Close()
			}
			runtime.MemProfileRate = rate
		}()
	}
	if *blockProfile != "" {
		runtime.SetBlockProfileRate(1)
		defer func() {
			runtime.SetBlockProfileRate(0)
			if f, err := os.Create(*blockProfile); err == nil {
				pprof.Lookup("block").WriteTo(f, 0)
				f.Close()
			}
		}()
	}
	if *features {
		// What recovery from syntax errors left out of a file, which
		// isn't checked: path, the span, "dropped".
		opts.Lost = func(path string, lost *syntax.Lost) {
			for _, s := range lost.Dropped {
				fmt.Fprintf(stderr, "%s\t%s-%s\tdropped\n", path, s.From, s.To)
			}
		}
	}
	warnings, err := driver.CompileWarnings(paths, opts)
	if *nowarn {
		warnings = nil
	}
	raised := false // a warning made an error
	if more.levels != nil {
		warnings = slices.DeleteFunc(warnings, func(w *syntax.Error) bool { return more.levels[w.Name] == "disabled" })
		for i, w := range warnings {
			if more.levels[w.Name] == "error" {
				e := *w
				e.Severity = syntax.SevError
				warnings[i], raised = &e, true
			}
		}
	}
	for _, w := range warnings {
		switch {
		case *features:
			printDiag(stderr, w)
		case *renderNames:
			fmt.Fprintln(stderr, named(w))
		default:
			fmt.Fprintln(stderr, w)
		}
	}
	if err != nil {
		switch {
		case *features:
			printFeatures(stderr, err)
		case *renderNames:
			printNamed(stderr, err)
		default:
			fmt.Fprintln(stderr, err)
		}
		return 1, err
	}
	if raised {
		return 1, nil
	}
	if *werror && slices.ContainsFunc(warnings, func(w *syntax.Error) bool { return more.levels[w.Name] != "warning" }) {
		fmt.Fprintln(stderr, "kc: warnings found and -Werror specified")
		return 1, nil
	}
	if jar != "" {
		var runtime []string
		if more.includeRuntime {
			stdlib := findJar(opts.ClassPath, "kotlin-stdlib")
			if stdlib == "" {
				fmt.Fprintln(stderr, "kc: error: -include-runtime: no kotlin-stdlib jar on the class path")
				return 1, nil
			}
			runtime = append(runtime, stdlib)
			if reflect := findJar(opts.ClassPath, "kotlin-reflect"); reflect != "" && !more.noReflect {
				runtime = append(runtime, reflect)
			}
		}
		if err := writeJar(jar, opts.OutDir, runtime); err != nil {
			fmt.Fprintln(stderr, "kc: error:", err)
			return 1, nil
		}
	}
	return 0, nil
}

// printFeatures prints each diagnostic of err as printDiag does. Errors
// without a position are printed as they are.
func printFeatures(w io.Writer, err error) {
	var errs []error
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		errs = j.Unwrap()
	} else {
		errs = []error{err}
	}
	for _, e := range errs {
		var se *syntax.Error
		if errors.As(e, &se) {
			printDiag(w, se)
		} else {
			fmt.Fprintln(w, e)
		}
	}
}

// printNamed prints each diagnostic of err with its name, as named does.
// Errors without a position are printed as they are.
func printNamed(w io.Writer, err error) {
	var errs []error
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		errs = j.Unwrap()
	} else {
		errs = []error{err}
	}
	for _, e := range errs {
		var se *syntax.Error
		if errors.As(e, &se) {
			fmt.Fprintln(w, named(se))
		} else {
			fmt.Fprintln(w, e)
		}
	}
}

// named returns diagnostic d as its Error does, with its name, if kc
// knows it, in brackets before the message, as kotlinc's
// -Xrender-internal-diagnostic-names prints it.
func named(d *syntax.Error) string {
	if d.Name == "" {
		return d.Error()
	}
	c := *d
	c.Msg = "[" + d.Name + "] " + d.Msg
	return c.Error()
}

// printDiag prints diagnostic d as path, line:col, its severity (error
// or warning), its name if kc knows it, the unsupported feature it is
// about (empty for other diagnostics) and the message, separated by
// tabs, on a line.
func printDiag(w io.Writer, d *syntax.Error) {
	fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", d.File, d.Pos, d.Severity, d.Name, d.Feature, strings.ReplaceAll(d.Msg, "\n", " "))
}

// expandArgFiles replaces each argument @file with the arguments in the
// file, as kotlinc and java do.
func expandArgFiles(args []string) ([]string, error) {
	var out []string
	for _, a := range args {
		name, ok := strings.CutPrefix(a, "@")
		if !ok || name == "" {
			out = append(out, a)
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			return nil, err
		}
		words, err := splitArgFile(string(b))
		if err != nil {
			return nil, fmt.Errorf("%s: %v", name, err)
		}
		out = append(out, words...)
	}
	return out, nil
}

// splitArgFile returns the arguments in an argument file: words
// separated by whitespace, where double or single quotes group and, in
// them, a backslash escapes the next character.
func splitArgFile(s string) ([]string, error) {
	var out []string
	var w strings.Builder
	in := false // a word has begun
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case ' ', '\t', '\n', '\r', '\f':
			if in {
				out = append(out, w.String())
				w.Reset()
				in = false
			}
		case '"', '\'':
			in = true
			for i++; ; i++ {
				if i >= len(s) {
					return nil, errors.New("unterminated quote")
				}
				if s[i] == c {
					break
				}
				if s[i] == '\\' && i+1 < len(s) {
					i++
				}
				w.WriteByte(s[i])
			}
		default:
			in = true
			w.WriteByte(c)
		}
	}
	if in {
		out = append(out, w.String())
	}
	return out, nil
}

// isSet reports whether the command line set the flag name.
func isSet(flags *flag.FlagSet, name string) bool {
	set := false
	flags.Visit(func(f *flag.Flag) {
		set = set || f.Name == name
	})
	return set
}

// jdkReleaseFlag reads -Xjdk-release=release as kotlinc does, with
// -jvm-target's value jvmTarget, explicit if the command line gave it:
// it returns the release's number, 0 if release is empty, the JVM target
// it sets if any, and kotlinc's errors.
func jdkReleaseFlag(release, jvmTarget string, explicit bool) (num int, target string, errs []string) {
	if release == "" {
		return 0, "", nil
	}
	switch release {
	case "1.6", "1.7", "1.8":
		num = int(release[2] - '0')
	default:
		n, err := strconv.Atoi(release)
		if err != nil || n < 6 {
			return 0, "", []string{"Unknown JDK release version: " + release}
		}
		num = n
	}
	if explicit && !compatibleTargetAndRelease(jvmTarget, release) {
		suggestion := "Please remove the '-jvm-target' option"
		if num < 8 {
			suggestion = "Please change the value of the 'jvm-target' option to 1.8"
		}
		errs = append(errs, fmt.Sprintf("'-Xjdk-release=%s' option conflicts with '-jvm-target %s'. %s", release, jvmTarget, suggestion))
	}
	switch {
	case num < 8:
		if !explicit {
			errs = append(errs, fmt.Sprintf("'-Xjdk-release=%s' option requires JVM target explicitly set to 1.8. Please specify the '-jvm-target' option", release))
		}
	case release == "8":
		target = "1.8"
	default:
		target = release
	}
	if explicit {
		target = ""
	}
	return num, target, errs
}

// compatibleTargetAndRelease is kotlinc's isCompatibleJvmTargetAndRelease:
// -jvm-target 1.8 goes with -Xjdk-release 6 to 8, as the standard library
// is built, and another target with its own release alone.
func compatibleTargetAndRelease(jvmTarget, release string) bool {
	if jvmTarget == "1.8" {
		return slices.Contains([]string{"6", "1.6", "7", "1.7", "8", "1.8"}, release)
	}
	return jvmTarget == release
}
