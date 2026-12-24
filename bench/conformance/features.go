package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// defaultOn tells, for each language feature of the Kotlin the tests are
// for, whether it is on by default: its sinceVersion is the latest stable
// language version or earlier. kc follows that Kotlin, so a LANGUAGE
// directive that turns a feature on that is on, or off that is off,
// changes nothing; one that turns on a feature still experimental (no
// sinceVersion, or a later one), turns off one that is on, or names one
// that doesn't exist, asks for what kc doesn't do. main sets it with
// readLanguageFeatures.
var defaultOn map[string]bool

// readLanguageFeatures reads which language features are on by default
// from the checkout's LanguageVersionSettings.kt.
func readLanguageFeatures(kotlin string) (map[string]bool, error) {
	src, err := os.ReadFile(filepath.Join(kotlin, langfeat.SettingsFile))
	if err != nil {
		return nil, err
	}
	return langfeat.ParseSettings(string(src))
}

// changesNothing reports whether the LANGUAGE directive's value f, such
// as +ContextParameters, leaves the feature as it is by default.
func changesNothing(f string) bool {
	if len(f) < 2 || (f[0] != '+' && f[0] != '-') {
		return false
	}
	on, ok := defaultOn[f[1:]]
	return ok && on == (f[0] == '+')
}

// kcFeatures are the language features kc turns on and off with
// -XXLanguage, as kotlinc does (internal/langfeat): a test whose LANGUAGE
// directive, directory or LANGUAGE_FEATURE_TOGGLED sets them is run with
// the flags that set them (languageFlags), not skipped.
var kcFeatures = map[string]bool{
	"NameBasedDestructuring":                                   true,
	"DeprecateNameMismatchInShortDestructuringWithParentheses": true,
	"EnableNameBasedDestructuringShortForm":                    true,
	"ExplicitContextArguments":                                 true,
	"ContextSensitiveResolutionUsingExpectedType":              true,
	"EagerLambdaAnalysis":                                      true,
	"InferThrowableTypeParameterToUpperBound":                  true,
	"CompanionBlocks":                                          true,
	"CompanionExtensions":                                      true,
	"CollectionLiterals":                                       true,
	"CollectionLiteralsBasedAnnotationResolution":              true,
	"StrictEquals":                                             true,
	"RichErrors":                                               true,
	"ForbidParenthesizedLhsInAssignments":                      true,
	"MultiPlatformProjects":                                    true,
	"FullValueClasses":                                         true,
	"CallableReferencesToContextual":                           true,
	"ProhibitGenericQualifiersOnConstructorCalls":              true,
	"LocalTypeAliases":                                         true,
	"ForbidUselessTypeArgumentsIn26":                           true,
	"ReportEscapingCapturedVariable":                           true,
	"DataClassCopyRespectsConstructorVisibility":               true,
	"ErrorAboutDataClassCopyVisibilityChange":                  true,
}

// kcToggles reports whether kc can set the LANGUAGE directive's value f,
// such as +EnableNameBasedDestructuringShortForm, with -XXLanguage.
func kcToggles(f string) bool {
	if len(f) < 2 || (f[0] != '+' && f[0] != '-') || !kcFeatures[f[1:]] {
		return false
	}
	_, ok := langfeat.Supported(f[1:])
	return ok
}

// languageFlags returns the -XXLanguage arguments that set the language
// features as the test infrastructure sets them for module m of t: by its
// directory (pathLanguage), the LANGUAGE directives before the first
// module, which apply to all, then m's own, and its
// LANGUAGE_FEATURE_TOGGLED where kc sets them all (toggledByKC), on for
// the main file and off for the .disabled.kt variant. Those that change
// nothing are left out. A module's LANGUAGE is its own: a library module
// compiled with a feature on and a leaf module without it, as
// callingDeserializedCompanionMemberWithoutLf.kt's, each get theirs.
func languageFlags(t *test, m *module) []string {
	var fs []string
	for _, d := range pathLanguage {
		if strings.HasPrefix(t.testDataPath(), d.dir) {
			fs = append(fs, d.feature)
		}
	}
	for _, v := range t.global["LANGUAGE"] {
		fs = append(fs, splitList(v)...)
	}
	if m != nil {
		for _, v := range m.directives["LANGUAGE"] {
			fs = append(fs, splitList(v)...)
		}
	}
	for _, f := range t.values("LANGUAGE_FEATURE_TOGGLED") {
		if !toggledByKC(t) {
			break // the variant run is the one with the defaults
		}
		if t.isDisabledVariant() {
			fs = append(fs, "-"+f)
		} else {
			fs = append(fs, "+"+f)
		}
	}
	// The last value of a feature counts, as a test's LANGUAGE directive
	// over its directory's: -ContextSensitiveResolutionUsingExpectedType
	// in a directory that turns it on turns it off.
	last := map[string]int{}
	for i, f := range fs {
		if len(f) > 1 {
			last[f[1:]] = i
		}
	}
	var args []string
	for i, f := range fs {
		if len(f) > 1 && last[f[1:]] != i {
			continue
		}
		if !changesNothing(f) {
			args = append(args, "-XXLanguage:"+f)
		}
	}
	return args
}

// pathLanguage are the language features kotlinc's test infrastructure
// gives the tests under a directory, whether or not their LANGUAGE
// directive names them: the LANGUAGE values of the forTestsMatching
// blocks of compiler/tests-common-new's BaseDiagnosticConfiguration.kt
// (configureCommonDiagnosticTestPaths) at the tag. The directories are
// relative to compiler/testData. No block of the box tests'
// (BaseCodegenConfiguration.kt, CommonCodegenConfiguration.kt) gives one.
// The tests under one with an experimental feature are skipped like those
// whose directive turns it on.
var pathLanguage = []struct{ dir, feature string }{
	{"diagnostics/tests/crv/", "+UnnamedLocalVariables"},
	{"diagnostics/tests/crvFull/", "+UnnamedLocalVariables"},
	{"diagnostics/tests/crvFull/contracts/", "+AllowReturnsResultOfContract"},
	{"diagnostics/tests/contextSensitiveResolutionUsingExpectedType/", "+ContextSensitiveResolutionUsingExpectedType"},
	{"diagnostics/testsWithStdLib/properties/backingField/", "+ExplicitBackingFields"},
	{"diagnostics/tests/multiplatform/", "+MultiPlatformProjects"},
	{"diagnostics/tests/nestedTypeAliases/", "+NestedTypeAliases"},
	{"diagnostics/tests/collectionLiterals/", "+CollectionLiterals"},
	{"diagnostics/tests/strictEquals/enabled/", "+StrictEquals"},
	{"diagnostics/tests/richErrors/", "+RichErrors"},
}

// pathSkips are the directories, relative to compiler/testData, whose
// tests need a compiler option kc doesn't have, which kotlinc's test
// classes give them.
var pathSkips = []struct{ dir, reason string }{
	// The regression tests of the Java facade over a syntax tree,
	// compiler/java-direct, whose JavaUsingAst test classes run the
	// diagnostics and box tests with USE_JAVA_DIRECT (-Xjava-direct).
	// No directive asks for it, and kotlinc's PSI-based facade, which
	// kc follows, disagrees with their RUN_PIPELINE_TILL.
	{"diagnostics/tests/jvm/javaDirect/", "-Xjava-direct"},
	{"codegen/box/javaDirect/", "-Xjava-direct"},
}

// testDataPath is the test's path relative to compiler/testData.
func (t *test) testDataPath() string { return t.root + t.path }

// pathSkip returns why a directive the test infrastructure gives the
// test for its directory keeps the harnesses from running it, or "".
func pathSkip(t *test) string {
	p := t.testDataPath()
	for _, d := range pathLanguage {
		if strings.HasPrefix(p, d.dir) && !changesNothing(d.feature) && !kcToggles(d.feature) {
			return "LANGUAGE " + d.feature + " (directory)"
		}
	}
	for _, d := range pathSkips {
		if strings.HasPrefix(p, d.dir) {
			return d.reason
		}
	}
	return ""
}

// allowsKotlinPackage reports whether t runs with -Xallow-kotlin-package,
// as kotlinc's test infrastructure runs it: its ALLOW_KOTLIN_PACKAGE
// directive lets its files declare the kotlin package, as the rich errors
// tests' kotlin.RichError, and the infrastructure gives the directive to
// the tests of withAllowedKotlinPackage/ too
// (BaseDiagnosticConfiguration.kt's forTestsMatching).
func allowsKotlinPackage(t *test) bool {
	return t.has("ALLOW_KOTLIN_PACKAGE") ||
		strings.HasPrefix(t.testDataPath(), "diagnostics/tests/withAllowedKotlinPackage/")
}
