package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// ignored are kotlinc's options that change nothing for kc: they turn on
// what kc always does, tune how kotlinc works, or report about it. Those
// true take a value, which without = is the next argument.
var ignored = map[string]bool{
	// On by default since the language version that kc follows.
	"Xcontext-parameters": false, "Xwhen-guards": false, "Xmulti-dollar-interpolation": false, "Xnon-local-break-continue": false,
	"Xnested-type-aliases": false, "Xannotation-target-all": false, "Xexplicit-backing-fields": false, "Xallow-reified-type-in-catch": false,
	"Xallow-contracts-on-more-functions": false, "Xallow-condition-implies-returns-contracts": false, "Xallow-holdsin-contract": false,
	"Xallow-returns-result-of": false, "Xdata-flow-based-exhaustiveness": false, "Xindy-allow-annotated-lambdas": false,
	"Xannotations-in-metadata": false, "Xintrinsic-const-evaluation": false,
	// How kotlinc works.
	"progressive": false, "verbose": false, "Xbackend-threads": false, "Xuse-fast-jar-file-system": false, "Xuse-fir-lt": false,
	"Xuse-fir-ic": false, "Xuse-javac": false, "Xuse-old-class-files-reading": false, "Xuse-metadata-on-incremental-classpath": false,
	"Xenable-incremental-compilation": false, "Xfir-aggressive-pruning": false, "Xverify-ir": false, "Xvalidate-bytecode": false,
	"Xno-optimize": false, "Xno-reset-jar-timestamps": false, "Xno-unified-null-checks": false, "Xsanitize-parentheses": false,
	"Xabi-stability": false, "Xallow-pre-17-runtime-jdk": false, "Xdisable-default-scripting-plugin": false, "Xdisable-standard-script": false,
	"Xdont-sort-source-files": false, "Xsuppress-version-warnings": false, "Xsuppress-missing-builtins-error": false,
	"Xdont-warn-on-error-suppression": false, "Xallow-unstable-dependencies": false, "Xskip-prerelease-check": false,
	"Xskip-metadata-version-check": false, "Xallow-any-scripts-in-source-roots": false,
	// Reports.
	"Xreport-perf": false, "Xdetailed-perf": false, "Xdump-perf": false, "Xprofile": false, "Xreport-output-files": false,
	"Xreport-all-warnings": false,
}

// refused are kotlinc's other options, which kc doesn't support: with
// them it would compile otherwise than kotlinc.
var refused = strings.Fields(`XXdebug-level-compiler-checks XXdump-model Xallow-no-source-files Xbuild-file Xcheck-phase-conditions
Xcompiler-plugin Xcompiler-plugin-order Xdefault-script-extension Xdirect-java-actualization Xdisable-ir-checkers Xdisable-phases
Xdo-not-normalize-nan-values-in-const-context Xdump-directory Xdump-fqname Xenable-additional-ir-checkers Xenhanced-coroutines-debugging
Xfragment-dependency Xfragment-friend-dependency Xgenerate-strict-metadata-version Xheader-mode Xheader-mode-type
Xignored-annotations-for-bridges Xjava-direct Xjava-package-prefix Xjvm-enable-preview Xlist-phases Xmetadata-klib Xmetadata-version
Xmultifile-parts-inherit Xno-inline Xno-new-java-annotation-targets Xno-source-debug-extension Xoutput-builtins-metadata
Xphases-to-dump Xphases-to-dump-after Xphases-to-dump-before Xphases-to-validate Xphases-to-validate-after Xphases-to-validate-before
Xprint-configuration Xprofile-phases Xscript-resolver-environment Xstdlib-compilation Xsupport-compatqual-checker-framework-annotations
Xuse-14-inline-classes-mangling-scheme Xuse-inline-scopes-numbers Xuse-type-table Xvalhalla-value-classes Xverbose-phases
Xwhen-expressions expression script script-templates`)

// features are kotlinc's options that turn on a language feature.
var features = map[string]string{
	"Xeager-lambda-analysis": "EagerLambdaAnalysis", "Xfull-value-classes": "FullValueClasses",
	"Xstrict-equality-for-structural-classes": "StrictEqualsForStructuralClasses",
}

// plugins are the compiler plugins kc has, by how the names of their jars
// begin, and the flags that turn them on: the options (-P) of those
// that take annotations do. The scripting plugin, which kotlinc's distribution and
// build tools always pass, is for scripts, which kc doesn't compile.
var pluginJars = []struct{ prefix, flag string }{
	{"kotlin-serialization-compiler-plugin", "-serialization"}, {"kotlinx-serialization-compiler-plugin", "-serialization"}, {"serialization-compiler-plugin", "-serialization"},
	{"kotlin-parcelize-compiler", "-parcelize"}, {"parcelize-compiler", "-parcelize"},
	{"kotlin-compose-compiler-plugin", "-compose"}, {"compose-compiler-plugin", "-compose"},
	{"kotlin-allopen-compiler-plugin", ""}, {"allopen-compiler-plugin", ""}, {"kotlin-noarg-compiler-plugin", ""}, {"noarg-compiler-plugin", ""},
	{"kotlin-sam-with-receiver-compiler-plugin", ""}, {"sam-with-receiver-compiler-plugin", ""}, {"kotlin-assignment-compiler-plugin", ""}, {"assignment-compiler-plugin", ""}, {"kotlin-power-assert-compiler-plugin", ""}, {"power-assert-compiler-plugin", ""},
	{"kotlin-lombok-compiler-plugin", "-lombok"}, {"lombok-compiler-plugin", "-lombok"},
	{"kotlin-scripting-", ""},
}

// kotlincArgs are the arguments of kotlinc's that kc's flags don't take.
type kotlincArgs struct {
	kotlinHome              string
	noStdlib, noReflect     bool
	includeRuntime          bool
	firstTarget, targetsSet bool // -Xannotation-default-target
	levels                  map[string]string
	warnings                []string
}

// translate returns args with kotlinc's options that kc has by another
// name, or doesn't need, as flags takes them: the options, which kotlinc
// takes anywhere, before the files. It keeps in a what the caller handles.
func (a *kotlincArgs) translate(flags *flag.FlagSet, args []string, lang *langfeat.Args) ([]string, error) {
	var out, files []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			files = append(files, args[i+1:]...)
			break
		}
		if len(arg) < 2 || arg[0] != '-' {
			files = append(files, arg)
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(arg[1:], "-"), "=")
		if f := flags.Lookup(name); f != nil {
			out = append(out, arg)
			if b, ok := f.Value.(interface{ IsBoolFlag() bool }); !hasValue && (!ok || !b.IsBoolFlag()) && i+1 < len(args) {
				i++
				out = append(out, args[i])
			}
			continue
		}
		on := value != "false"
		switch name {
		case "h", "help", "X":
			out = append(out, "-h")
			continue
		case "no-stdlib":
			a.noStdlib = on
			continue
		case "no-reflect":
			a.noReflect = on
			continue
		case "include-runtime":
			a.includeRuntime = on
			continue
		case "kotlin-home":
			if a.kotlinHome = value; !hasValue && i+1 < len(args) {
				i++
				a.kotlinHome = args[i]
			}
			continue
		case "Xfriend-paths":
			out = append(out, "-friend-paths="+strings.Join(strings.Split(value, ","), string(os.PathListSeparator)))
			continue
		case "Xjvm-default":
			mode, ok := map[string]string{"all": "no-compatibility", "all-compatibility": "enable", "disable": "disable"}[value]
			if !ok {
				return nil, fmt.Errorf("unsupported -Xjvm-default=%s: all, all-compatibility or disable", value)
			}
			a.warnings = append(a.warnings, "the argument '-Xjvm-default' is deprecated since Kotlin 2.2.0. It will be removed in one of the future releases. Use `-jvm-default` instead.")
			out = append(out, "-jvm-default="+mode)
			continue
		case "Xannotation-default-target":
			if value != "first-only" && value != "first-only-warn" && value != "param-property" {
				return nil, fmt.Errorf("incorrect value for argument '-Xannotation-default-target'. Actual value: '%s', but allowed values: 'first-only-warn', 'param-property', 'first-only'.", value)
			}
			a.firstTarget, a.targetsSet = value != "param-property", true
			continue
		case "Xwarning-level":
			if err := a.level(value); err != nil {
				return nil, err
			}
			continue
		case "Xplugin":
			fs, err := pluginFlags(value)
			if err != nil {
				return nil, err
			}
			out = append(out, fs...)
			continue
		}
		if f, ok := features[name]; ok {
			if on {
				lang.Turn(f, true)
			}
			continue
		}
		if _, ok := ignored[name]; ok {
			continue
		}
		if slices.Contains(refused, name) {
			return nil, fmt.Errorf("kc doesn't support kotlinc's option %s", arg)
		}
		if strings.HasPrefix(name, "X") {
			// As kotlinc, for an option of another version.
			a.warnings = append(a.warnings, "flag is not supported by this version of the compiler: "+arg)
			continue
		}
		out = append(out, arg) // which flags reports
	}
	return append(append(out, "--"), files...), nil
}

// level reads a value of kotlinc's -Xwarning-level: NAME:level, or several
// separated by commas.
func (a *kotlincArgs) level(v string) error {
	for _, e := range strings.Split(v, ",") {
		name, level, ok := strings.Cut(e, ":")
		if !ok {
			return fmt.Errorf("invalid value for -Xwarning-level: %s: NAME:level expected", e)
		}
		if level != "error" && level != "warning" && level != "disabled" {
			return fmt.Errorf("incorrect value for warning level: %s. Available values are: error, warning, disabled", level)
		}
		if a.levels == nil {
			a.levels = map[string]string{}
		}
		a.levels[name] = level
	}
	return nil
}

// pluginFlags returns kc's flags for the plugins of kotlinc's -Xplugin:
// jars separated by commas.
func pluginFlags(v string) ([]string, error) {
	var out []string
jars:
	for _, jar := range strings.Split(v, ",") {
		base := filepath.Base(jar)
		for _, p := range pluginJars {
			if strings.HasPrefix(base, p.prefix) {
				if p.flag != "" {
					out = append(out, p.flag)
				}
				continue jars
			}
		}
		return nil, fmt.Errorf("kc doesn't have the compiler plugin %s: only all-open, no-arg, sam-with-receiver, assignment, power-assert, lombok, serialization, parcelize, Compose and, with -metro, Metro", jar)
	}
	return out, nil
}

// libraries returns the jars of kotlinc's -kotlin-home that it adds to the
// class path.
func (a *kotlincArgs) libraries() []string {
	if a.kotlinHome == "" || a.noStdlib {
		return nil
	}
	jars := []string{"kotlin-stdlib.jar", "kotlin-script-runtime.jar"}
	if !a.noReflect {
		jars = append(jars, "kotlin-reflect.jar")
	}
	for i, j := range jars {
		jars[i] = filepath.Join(a.kotlinHome, "lib", j)
	}
	return jars
}
