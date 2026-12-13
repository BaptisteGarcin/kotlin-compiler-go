package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// languageSettingsSample is a part of LanguageVersionSettings.kt at
// v2.5.0, in its format: the features the tests name.
const languageSettingsSample = `
enum class LanguageFeature(
    val sinceVersion: LanguageVersion?,
    val issue: String,
) {
    ProperIeee754Comparisons(KOTLIN_1_4, enabledInProgressiveMode = true, NO_ISSUE_SPECIFIED),
    AllowAccessToProtectedFieldFromSuperCompanion(KOTLIN_2_1, "KT-39868"),
    NullableNothingInReifiedPosition(KOTLIN_2_1, forcesPreReleaseBinaries = true, issue = "KT-54227"), // KT-54227
    PCLAEnhancementsIn21(KOTLIN_2_1, "KT-69170"),
    PrioritizedEnumEntries(KOTLIN_2_1, forcesPreReleaseBinaries = true, issue = "KT-58920"),
    AvoidWrongOptimizationOfTypeOperatorsOnValueClasses(KOTLIN_2_2, "KT-67517"), // KT-67517, KT-67518, KT-67520
    BreakContinueInInlineLambdas(KOTLIN_2_2, "KT-1436"),
    JvmNullOutSpilledCoroutineLocals(KOTLIN_2_2, sinceApiVersion = ApiVersion.KOTLIN_2_2, issue = "KT-63720"),
    MultiDollarInterpolation(KOTLIN_2_2, "KT-2425"),
    WhenGuards(KOTLIN_2_2, "KT-13626"),
    AllowReturnInExpressionBodyWithExplicitType(KOTLIN_2_3, "KT-76926"),
    DataFlowBasedExhaustiveness(sinceVersion = KOTLIN_2_3, issue = "KT-76635"),
    NestedTypeAliases(KOTLIN_2_3, forcesPreReleaseBinaries = true, issue = "KT-45285"),
    ResolveTopLevelLambdasAsSyntheticCallArgument(KOTLIN_2_3, "KT-67869"),
    ForbidExposingLessVisibleTypesInInline(KOTLIN_2_4, enabledInProgressiveMode = true, "KTLC-283"),
    AllowReifiedTypeInCatchClause(KOTLIN_2_4, issue = "KT-54363"),
    ProhibitExtendingAnnotationClasses(KOTLIN_2_4, enabledInProgressiveMode = true, "KTLC-374"),
    RefinedVarargConversionRulesForCallableReferences(KOTLIN_2_4, enabledInProgressiveMode = false, "KT-39697"), // And KT-81841
    SkipHiddenObjectsInResolution(KOTLIN_2_4, issue = "KT-82555"),
    JvmEnhancedBridges(KOTLIN_2_4, "KT-82900"),
    ContextParameters(sinceVersion = KOTLIN_2_4, "KT-72222"),
    ExplicitBackingFields(sinceVersion = KOTLIN_2_4, issue = "KT-14663"),
    AllowReturnsResultOfContract(sinceVersion = KOTLIN_2_5, sinceApiVersion = ApiVersion.KOTLIN_2_4, issue = "KT-85948", forcesPreReleaseBinaries = true),
    UnnamedLocalVariables(sinceVersion = KOTLIN_2_5, issue = "KT-74809"),
    NameBasedDestructuring(sinceVersion = KOTLIN_2_5, "KT-19627"),
    ExplicitContextArguments(sinceVersion = KOTLIN_2_6, issue = "KT-81684"),
    ForbidParenthesizedLhsInAssignments(null, enabledInProgressiveMode = true, issue = "KT-70507", enabledInLatestLVTests = false),
    MultiPlatformProjects(sinceVersion = null, NO_ISSUE_SPECIFIED, enabledInLatestLVTests = false),
    CollectionLiterals(sinceVersion = null, issue = "KT-80489", enabledInLatestLVTests = true) {
        override fun crossFeatureChecks() {}
    },
    ContextSensitiveResolutionUsingExpectedType(sinceVersion = null, issue = "KT-16768", enabledInLatestLVTests = true),
    StrictEquals(sinceVersion = null, sinceApiVersion = ApiVersion.KOTLIN_2_5, issue = "KT-83683", testOnly = true),
    RichErrors(sinceVersion = null, "KT-68296", enabledInLatestLVTests = true, testOnly = true),
    DeprecateNameMismatchInShortDestructuringWithParentheses(sinceVersion = null, issue = "KT-19627", enabledInLatestLVTests = true),
    EnableNameBasedDestructuringShortForm(sinceVersion = null, issue = "KT-19627", enabledInLatestLVTests = true),
    CompanionBlocks(sinceVersion = null, issue = "KT-11968", forcesPreReleaseBinaries = true),
    CompanionExtensions(sinceVersion = null, issue = "KT-11968", forcesPreReleaseBinaries = true),
    ContractSyntaxV2(sinceVersion = null, NO_ISSUE_SPECIFIED),
    ;

    constructor(
        sinceVersion: LanguageVersion?,
    ) : this(sinceVersion)
}

enum class LanguageVersion(val major: Int, val minor: Int) {
    KOTLIN_2_5(2, 5),
    KOTLIN_2_6(2, 6),
    ;

    companion object {
        val LATEST_STABLE = KOTLIN_2_5
    }
}
`

func TestMain(m *testing.M) {
	on, err := langfeat.ParseSettings(languageSettingsSample)
	if err != nil {
		panic(err)
	}
	defaultOn = on
	os.Exit(m.Run())
}

func TestParseLanguageFeatures(t *testing.T) {
	for f, want := range map[string]bool{
		"ProperIeee754Comparisons":            true,
		"JvmEnhancedBridges":                  true,
		"ContextParameters":                   true,
		"UnnamedLocalVariables":               true,
		"ExplicitContextArguments":            false, // 2.6
		"CollectionLiterals":                  false, // experimental
		"ForbidParenthesizedLhsInAssignments": false,
		"CompanionBlocks":                     false,
		"CompanionExtensions":                 false,
		"ContractSyntaxV2":                    false, // experimental, and not kc's
	} {
		on, ok := defaultOn[f]
		if !ok || on != want {
			t.Errorf("%s: on %v (known %v), want %v", f, on, ok, want)
		}
	}
	if _, ok := defaultOn["LanguageVersion"]; ok {
		t.Error("read a name past the enum's entries")
	}
}

// The directories whose tests kotlinc's test infrastructure gives a
// language feature or a compiler option.
func TestPathSkip(t *testing.T) {
	tests := []struct{ root, path, directive, skip string }{
		// kc turns CollectionLiterals on.
		{"diagnostics/", "tests/collectionLiterals/basic.kt", "", ""},
		{"diagnostics/", "tests/collectionLiterals/stdlibTypes/list.kt", "", ""},
		// kc turns ContextSensitiveResolutionUsingExpectedType on.
		{"diagnostics/", "tests/contextSensitiveResolutionUsingExpectedType/enum.kt", "", ""},
		// The ALLOW_KOTLIN_PACKAGE directive gives -Xallow-kotlin-package,
		// as the rich errors tests' kotlin.RichError needs.
		{"diagnostics/", "tests/richErrors/basic.kt", "", ""},
		{"diagnostics/", "tests/richErrors/basic.kt", "// ALLOW_KOTLIN_PACKAGE\n", ""},
		{"diagnostics/", "tests/other.kt", "// ALLOW_KOTLIN_PACKAGE\n", ""},
		// kc turns StrictEquals on.
		{"diagnostics/", "tests/strictEquals/enabled/a.kt", "", ""},
		{"diagnostics/", "tests/strictEquals/disabled/a.kt", "// LANGUAGE: -StrictEquals\n", ""},
		// kc turns MultiPlatformProjects on.
		{"diagnostics/", "tests/multiplatform/a.kt", "", ""},
		// Features on by default in 2.5 change nothing.
		{"diagnostics/", "tests/crv/a.kt", "", ""},
		{"diagnostics/", "tests/crvFull/contracts/a.kt", "", ""},
		{"diagnostics/", "tests/nestedTypeAliases/a.kt", "", ""},
		{"diagnostics/", "testsWithStdLib/properties/backingField/a.kt", "", ""},
		// A LANGUAGE directive is checked first.
		{"diagnostics/", "tests/strictEquals/enabled/a.kt", "// LANGUAGE: +ContractSyntaxV2\n", "LANGUAGE"},
		// A directory of the diagnostics tests' isn't the box tests'.
		{"codegen/box/", "tests/collectionLiterals/a.kt", "", ""},
		{"codegen/box/", "collectionLiterals/a.kt", "", ""},
		// -Xjava-direct.
		{"diagnostics/", "tests/jvm/javaDirect/simpleHierarchy.kt", "", "-Xjava-direct"},
		{"codegen/box/", "javaDirect/typeAliasNotVisibleFromJava.kt", "// TARGET_BACKEND: JVM\n", "-Xjava-direct"},
		{"diagnostics/", "tests/jvm/other.kt", "", ""},
	}
	dir := t.TempDir()
	for i, tt := range tests {
		path := filepath.Join(dir, "t.kt")
		if err := os.WriteFile(path, []byte(tt.directive+"fun box() = \"OK\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		test, err := readTest(path, tt.path)
		if err != nil {
			t.Fatal(err)
		}
		test.root = tt.root
		if got := commonSkip(test); got != tt.skip {
			t.Errorf("%d: %s%s skips for %q, want %q", i, tt.root, tt.path, got, tt.skip)
		}
	}
}

// The tests that run with -Xallow-kotlin-package: those of the
// directive, and the directory the test infrastructure gives it to.
func TestAllowsKotlinPackage(t *testing.T) {
	tests := []struct {
		path, directive string
		want            bool
	}{
		{"tests/richErrors/basic.kt", "// ALLOW_KOTLIN_PACKAGE\n", true},
		{"tests/richErrors/basic.kt", "", false},
		{"tests/other.kt", "// ALLOW_KOTLIN_PACKAGE\n", true},
		{"tests/withAllowedKotlinPackage/a.kt", "", true},
	}
	dir := t.TempDir()
	for _, tt := range tests {
		path := filepath.Join(dir, "t.kt")
		if err := os.WriteFile(path, []byte(tt.directive+"fun f() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		test, err := readTest(path, tt.path)
		if err != nil {
			t.Fatal(err)
		}
		test.root = "diagnostics/"
		if got := allowsKotlinPackage(test); got != tt.want {
			t.Errorf("%s with %q: %v, want %v", tt.path, tt.directive, got, tt.want)
		}
	}
}
