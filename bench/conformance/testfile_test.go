package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLanguageSkip(t *testing.T) {
	tests := []struct{ directive, skip string }{
		{"", ""},
		{"// LANGUAGE: +ContextParameters\n", ""},
		{"// LANGUAGE: +ContextParameters +ExplicitContextArguments\n", ""},
		{"// LANGUAGE: +ContextSensitiveResolutionUsingExpectedType\n", ""},
		{"// LANGUAGE: +EagerLambdaAnalysis, +InferThrowableTypeParameterToUpperBound\n", ""},
		{"// LANGUAGE: +ContextParameters +ExplicitContextArguments +ContractSyntaxV2\n", "LANGUAGE"},
		{"// LANGUAGE: -ContextParameters\n", "LANGUAGE"},
		{"// LANGUAGE: +NestedTypeAliases\n", ""},
		// Experimental in 2.5, but kc turns it on (kcFeatures).
		{"// LANGUAGE: +NestedTypeAliases +LocalTypeAliases\n", ""},
		{"// LANGUAGE: +LocalTypeAliases +ContractSyntaxV2\n", "LANGUAGE"},
		{"// LANGUAGE: +ExplicitBackingFields\n", ""},
		{"// LANGUAGE: -ExplicitBackingFields\n", "LANGUAGE"},
		{"// LANGUAGE: +BreakContinueInInlineLambdas\n", ""},
		{"// LANGUAGE: +WhenGuards +BreakContinueInInlineLambdas\n", ""},
		{"// LANGUAGE: +MultiDollarInterpolation\n", ""},
		{"// LANGUAGE: +DataFlowBasedExhaustiveness\n", ""},
		{"// LANGUAGE: +AllowReifiedTypeInCatchClause\n", ""},
		{"// LANGUAGE: +AllowReturnInExpressionBodyWithExplicitType\n", ""},
		{"// LANGUAGE: +ProperIeee754Comparisons\n", ""},
		{"// LANGUAGE: -ProperIeee754Comparisons\n", "LANGUAGE"},
		{"// LANGUAGE: +JvmNullOutSpilledCoroutineLocals\n", ""},
		{"// LANGUAGE: +PCLAEnhancementsIn21\n", ""},
		{"// LANGUAGE: +ResolveTopLevelLambdasAsSyntheticCallArgument\n", ""},
		{"// LANGUAGE: +AvoidWrongOptimizationOfTypeOperatorsOnValueClasses\n", ""},
		{"// LANGUAGE: +RefinedVarargConversionRulesForCallableReferences\n", ""},
		{"// LANGUAGE: +AllowAccessToProtectedFieldFromSuperCompanion\n", ""},
		{"// LANGUAGE: +NullableNothingInReifiedPosition\n", ""},
		{"// LANGUAGE: +PrioritizedEnumEntries\n", ""},
		{"// LANGUAGE: -ForbidParenthesizedLhsInAssignments\n", ""},
		{"// LANGUAGE: +ForbidParenthesizedLhsInAssignments\n", ""},
		{"// LANGUAGE: +ReportEscapingCapturedVariable\n", ""},
		{"// LANGUAGE: +ForbidUselessTypeArgumentsIn26\n", ""},
		{"// LANGUAGE: +ProhibitExtendingAnnotationClasses\n", ""},
		{"// LANGUAGE: -ProhibitExtendingAnnotationClasses\n", "LANGUAGE"},
		{"// LANGUAGE: +ContextParameters +ForbidExposingLessVisibleTypesInInline\n", ""},
		{"// LANGUAGE: +ForbidExposingLessVisibleTypesInInline +ContractSyntaxV2\n", "LANGUAGE"},
		// Kotlin 2.4's and 2.5's features are on by default.
		{"// LANGUAGE: +JvmEnhancedBridges +SkipHiddenObjectsInResolution\n", ""},
		{"// LANGUAGE: +UnnamedLocalVariables +AllowReturnsResultOfContract\n", ""},
		{"// LANGUAGE: -UnnamedLocalVariables\n", "LANGUAGE"},
		// Experimental in 2.5.
		{"// LANGUAGE: +ForbidParenthesizedLhsInAssignments +ContractSyntaxV2\n", "LANGUAGE"},
		{"// LANGUAGE: -ContractSyntaxV2\n", ""},
		// Experimental in 2.5, but kc turns it on (kcFeatures).
		{"// LANGUAGE: +MultiPlatformProjects\n", ""},
		// Experimental in 2.5, as CompanionBlocksAndExtensions' halves,
		// but kc turns them on (kcFeatures).
		{"// LANGUAGE: +CompanionBlocks\n", ""},
		{"// LANGUAGE: +CompanionBlocks +CompanionExtensions\n", ""},
		{"// LANGUAGE: -CompanionBlocks\n", ""},
		// Experimental in 2.5, but kc turns them on (kcFeatures).
		{"// LANGUAGE: +NameBasedDestructuring +DeprecateNameMismatchInShortDestructuringWithParentheses +EnableNameBasedDestructuringShortForm\n", ""},
		{"// LANGUAGE: -NameBasedDestructuring\n", ""},
		{"// LANGUAGE: +EnableNameBasedDestructuringShortForm +ContractSyntaxV2\n", "LANGUAGE"},
		// No such feature.
		{"// LANGUAGE: +CompanionBlocksAndExtensions\n", "LANGUAGE"},
		{"// LANGUAGE: ContextParameters\n", "LANGUAGE"},
	}
	dir := t.TempDir()
	for i, tt := range tests {
		path := filepath.Join(dir, "t.kt")
		if err := os.WriteFile(path, []byte(tt.directive+"fun box() = \"OK\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		test, err := readTest(path, "t.kt")
		if err != nil {
			t.Fatal(err)
		}
		if got := commonSkip(test); got != tt.skip {
			t.Errorf("%d: %q skips for %q, want %q", i, tt.directive, got, tt.skip)
		}
	}
}

// The code before a module's first // FILE: starts that file; comments
// alone are no file.
func TestCodeBeforeFirstFile(t *testing.T) {
	tests := []struct {
		src   string
		names []string
		first string // the first file's text
		line  int    // and its line
	}{
		{"// RUN_PIPELINE_TILL: CODEGEN\nimport java.util.*;\n// FILE: A.java\nclass A {}\n// FILE: b.kt\nfun b() {}\n",
			[]string{"A.java", "b.kt"}, "// RUN_PIPELINE_TILL: CODEGEN\nimport java.util.*;\n\nclass A {}\n", 1},
		{"// RUN_PIPELINE_TILL: CODEGEN\n\n// FILE: A.java\nclass A {}\n",
			[]string{"A.java"}, "class A {}\n", 4},
		{"// MODULE: lib\nclass L\n// MODULE: main(lib)\n// FILE: m.kt\nfun m() {}\n",
			[]string{"module_lib_t.kt", "m.kt"}, "class L\n", 2},
	}
	dir := t.TempDir()
	for i, tt := range tests {
		path := filepath.Join(dir, "t.kt")
		if err := os.WriteFile(path, []byte(tt.src), 0o644); err != nil {
			t.Fatal(err)
		}
		test, err := readTest(path, "t.kt")
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, f := range test.files() {
			names = append(names, f.name)
		}
		if !slices.Equal(names, tt.names) {
			t.Errorf("%d: files %v, want %v", i, names, tt.names)
			continue
		}
		if f := test.files()[0]; f.text != tt.first || f.line != tt.line {
			t.Errorf("%d: first file %q at line %d, want %q at %d", i, f.text, f.line, tt.first, tt.line)
		}
	}
}

// A test with LANGUAGE_FEATURE_TOGGLED runs in the file whose features
// are as they are by default: its main file where they are on, its
// .disabled.kt variant where they are off, and the main file of either
// with LANGUAGE_FEATURE_TOGGLED_IDENTICAL.
func TestToggledSkip(t *testing.T) {
	tests := []struct {
		path, directive string
		read            bool   // whether the diagnostics mode reads the file
		skip            string // and why it skips it
	}{
		{"a.kt", "", true, ""},
		// UnnamedLocalVariables is on in 2.5, ContractSyntaxV2 off.
		{"a.kt", "// LANGUAGE_FEATURE_TOGGLED: UnnamedLocalVariables\n", true, ""},
		{"a.disabled.kt", "// LANGUAGE_FEATURE_TOGGLED: UnnamedLocalVariables\n", false, "LANGUAGE_FEATURE_TOGGLED"},
		{"a.kt", "// LANGUAGE_FEATURE_TOGGLED: ContractSyntaxV2\n", true, "LANGUAGE_FEATURE_TOGGLED"},
		{"a.disabled.kt", "// LANGUAGE_FEATURE_TOGGLED: ContractSyntaxV2\n", true, ""},
		{"a.kt", "// LANGUAGE_FEATURE_TOGGLED: ContractSyntaxV2\n// LANGUAGE_FEATURE_TOGGLED_IDENTICAL\n", true, ""},
		// ExplicitContextArguments is off, but kc turns it on.
		{"a.kt", "// LANGUAGE_FEATURE_TOGGLED: ExplicitContextArguments\n", true, ""},
		{"a.disabled.kt", "// LANGUAGE_FEATURE_TOGGLED: ExplicitContextArguments\n", true, ""},
		// Both off: the variant has them as kc does.
		{"a.disabled.kt", "// LANGUAGE_FEATURE_TOGGLED: ContractSyntaxV2\n// LANGUAGE_FEATURE_TOGGLED: MultiPlatformProjects\n", true, ""},
		// One on and one off: neither file.
		{"a.kt", "// LANGUAGE_FEATURE_TOGGLED: UnnamedLocalVariables\n// LANGUAGE_FEATURE_TOGGLED: ContractSyntaxV2\n", true, "LANGUAGE_FEATURE_TOGGLED"},
		{"a.disabled.kt", "// LANGUAGE_FEATURE_TOGGLED: UnnamedLocalVariables\n// LANGUAGE_FEATURE_TOGGLED: ContractSyntaxV2\n", false, "LANGUAGE_FEATURE_TOGGLED"},
		{"a.kt", "// LANGUAGE_FEATURE_TOGGLED: UnnamedLocalVariables\n// LANGUAGE_FEATURE_TOGGLED: ContractSyntaxV2\n// LANGUAGE_FEATURE_TOGGLED_IDENTICAL\n", true, ""},
		// Features kc turns on and off: both files, with them on and off.
		{"a.kt", "// LANGUAGE_FEATURE_TOGGLED: EnableNameBasedDestructuringShortForm\n", true, ""},
		{"a.disabled.kt", "// LANGUAGE_FEATURE_TOGGLED: EnableNameBasedDestructuringShortForm\n", true, ""},
		{"a.disabled.kt", "// LANGUAGE_FEATURE_TOGGLED: NameBasedDestructuring\n", true, ""},
		// No such feature.
		{"a.kt", "// LANGUAGE_FEATURE_TOGGLED: NoSuchFeature\n", true, "LANGUAGE_FEATURE_TOGGLED"},
		{"a.disabled.kt", "// LANGUAGE_FEATURE_TOGGLED: NoSuchFeature\n", false, "LANGUAGE_FEATURE_TOGGLED"},
	}
	dir := t.TempDir()
	for i, tt := range tests {
		path := filepath.Join(dir, "t.kt")
		if err := os.WriteFile(path, []byte(tt.directive+"fun f() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		test, err := readTest(path, "tests/"+tt.path)
		if err != nil {
			t.Fatal(err)
		}
		if !isDiagTest(test.path) {
			t.Errorf("%d: %s isn't a diagnostics test", i, test.path)
		}
		if got := toggledVariant(test); got != tt.read {
			t.Errorf("%d: %s %q read %v, want %v", i, tt.path, tt.directive, got, tt.read)
		}
		if got := diagSkip(test); got != tt.skip {
			t.Errorf("%d: %s %q skips for %q, want %q", i, tt.path, tt.directive, got, tt.skip)
		}
	}
}

// The -XXLanguage arguments passed to kc and kotlinc: those of the
// LANGUAGE directive and the directory that change anything, and of
// LANGUAGE_FEATURE_TOGGLED where kc runs both files.
func TestLanguageFlags(t *testing.T) {
	tests := []struct {
		path, directive string
		want            []string
	}{
		{"diagnostics/tests/a.kt", "", nil},
		{"diagnostics/tests/a.kt", "// LANGUAGE: +ContextParameters\n", nil},
		{"diagnostics/tests/a.kt", "// LANGUAGE: +NameBasedDestructuring +EnableNameBasedDestructuringShortForm\n", []string{"-XXLanguage:+EnableNameBasedDestructuringShortForm"}},
		{"diagnostics/tests/a.kt", "// LANGUAGE: -NameBasedDestructuring\n", []string{"-XXLanguage:-NameBasedDestructuring"}},
		{"diagnostics/tests/crv/a.kt", "", nil},
		{"diagnostics/tests/a.kt", "// LANGUAGE_FEATURE_TOGGLED: EnableNameBasedDestructuringShortForm\n", []string{"-XXLanguage:+EnableNameBasedDestructuringShortForm"}},
		{"diagnostics/tests/a.disabled.kt", "// LANGUAGE_FEATURE_TOGGLED: EnableNameBasedDestructuringShortForm\n", nil},
		{"diagnostics/tests/a.disabled.kt", "// LANGUAGE_FEATURE_TOGGLED: NameBasedDestructuring\n", []string{"-XXLanguage:-NameBasedDestructuring"}},
		// The default variant of a feature kc can't turn on runs as is.
		{"diagnostics/tests/a.disabled.kt", "// LANGUAGE_FEATURE_TOGGLED: ContractSyntaxV2\n", nil},
		// Companion blocks and extensions, which kc turns on and off.
		{"diagnostics/tests/a.kt", "// LANGUAGE_FEATURE_TOGGLED: CompanionBlocks\n// LANGUAGE_FEATURE_TOGGLED: CompanionExtensions\n", []string{"-XXLanguage:+CompanionBlocks", "-XXLanguage:+CompanionExtensions"}},
		{"diagnostics/tests/a.kt", "// LANGUAGE: +CompanionBlocks +CompanionExtensions\n// LANGUAGE: -CompanionBlocks -CompanionExtensions\n", nil},
		// A directory's feature, which the test's LANGUAGE turns off again.
		{"diagnostics/tests/contextSensitiveResolutionUsingExpectedType/a.kt", "", []string{"-XXLanguage:+ContextSensitiveResolutionUsingExpectedType"}},
		{"diagnostics/tests/contextSensitiveResolutionUsingExpectedType/a.kt", "// LANGUAGE: -ContextSensitiveResolutionUsingExpectedType\n", nil},
	}
	dir := t.TempDir()
	for i, tt := range tests {
		path := filepath.Join(dir, "t.kt")
		if err := os.WriteFile(path, []byte(tt.directive+"fun f() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		root, rel, _ := strings.Cut(tt.path, "/")
		test, err := readTest(path, rel)
		if err != nil {
			t.Fatal(err)
		}
		test.root = root + "/"
		if got := languageFlags(test, test.modules[0]); !slices.Equal(got, tt.want) {
			t.Errorf("%d: %s %q: flags %q, want %q", i, tt.path, tt.directive, got, tt.want)
		}
	}
}

// Each module gets the LANGUAGE directives before the first module and
// its own, not another module's.
func TestLanguageFlagsPerModule(t *testing.T) {
	tests := []struct {
		path, src string
		want      [][]string
	}{
		{"diagnostics/tests/a.kt",
			"// LANGUAGE: +ExplicitContextArguments\n// MODULE: m1\n// LANGUAGE: +CompanionBlocks\n// FILE: m1.kt\nclass C\n// MODULE: m2(m1)\n// LANGUAGE: -CompanionBlocks\n// FILE: m2.kt\nfun f() {}\n",
			[][]string{
				{"-XXLanguage:+ExplicitContextArguments", "-XXLanguage:+CompanionBlocks"},
				{"-XXLanguage:+ExplicitContextArguments"},
			}},
		// A module's LANGUAGE turns its directory's feature off for it alone.
		{"diagnostics/tests/collectionLiterals/a.kt",
			"// MODULE: lib\n// LANGUAGE: -CollectionLiterals\n// FILE: a.kt\nclass A\n// MODULE: on(lib)\n// FILE: b.kt\nclass B\n",
			[][]string{nil, {"-XXLanguage:+CollectionLiterals"}},
		},
	}
	dir := t.TempDir()
	for i, tt := range tests {
		path := filepath.Join(dir, "t.kt")
		if err := os.WriteFile(path, []byte(tt.src), 0o644); err != nil {
			t.Fatal(err)
		}
		root, rel, _ := strings.Cut(tt.path, "/")
		test, err := readTest(path, rel)
		if err != nil {
			t.Fatal(err)
		}
		test.root = root + "/"
		if len(test.modules) != len(tt.want) {
			t.Fatalf("%d: %d modules, want %d", i, len(test.modules), len(tt.want))
		}
		for mi, m := range test.modules {
			if got := languageFlags(test, m); !slices.Equal(got, tt.want[mi]) {
				t.Errorf("%d: module %s: flags %q, want %q", i, m.name, got, tt.want[mi])
			}
		}
	}
}

// A JDK_KIND that names the harness's JDK is a full JDK; others are skipped.
func TestJDKKind(t *testing.T) {
	tests := []struct {
		path, directive string
		full            bool
		skip            string
		release         string // the first module's -Xjdk-release
	}{
		{"tests/a.kt", "", false, "", ""},
		{"tests/a.kt", "// FULL_JDK\n", true, "", ""},
		{"tests/a.kt", "// JDK_KIND: FULL_JDK_21\n", true, "", ""},
		{"tests/a.kt", "// JDK_KIND: FULL_JDK_17\n", true, "", "17"},
		{"tests/a.kt", "// JDK_KIND: FULL_JDK_11\n", true, "", "11"},
		{"tests/a.kt", "// JDK_KIND: FULL_JDK_11\n// JVM_TARGET: 1.8\n", true, "", ""},
		{"tests/a.kt", "// JDK_KIND: FULL_JDK_11\n// JDK_RELEASE: 9\n// JVM_TARGET: 10\n", true, "", "9"},
		{"tests/a.kt", "// JDK_KIND: FULL_JDK_11\n// JDK_RELEASE: 12\n", true, "JDK_KIND", "12"},
		{"tests/a.kt", "// JDK_KIND: FULL_JDK_21\n// JDK_RELEASE: 11\n", true, "", "11"},
		{"tests/a.kt", "// JDK_KIND: FULL_JDK_11\nval z: <!JAVA_MODULE_DOES_NOT_EXPORT_PACKAGE!>sun.jvmstat.monitor.Monitor?<!> = null\n", true, "", ""},
		{"tests/a.kt", "// JDK_KIND: FULL_JDK_25\n", false, "JDK_KIND", ""},
		{"tests/a.kt", "// JDK_KIND: MODIFIED_MOCK_JDK\n", false, "JDK_KIND", ""},
		{"tests/testsWithJava17/a.kt", "", true, "", "17"},
		{"tests/testsWithJava17/a.kt", "// JVM_TARGET: 17\n", true, "", "17"},
	}
	dir := t.TempDir()
	for i, tt := range tests {
		path := filepath.Join(dir, "t.kt")
		if err := os.WriteFile(path, []byte(tt.directive+"fun f() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		test, err := readTest(path, tt.path)
		if err != nil {
			t.Fatal(err)
		}
		if got := test.fullJDK(); got != tt.full {
			t.Errorf("%d: %q full JDK %v, want %v", i, tt.directive, got, tt.full)
		}
		if got := diagSkip(test); got != tt.skip {
			t.Errorf("%d: %q skips for %q, want %q", i, tt.directive, got, tt.skip)
		}
		m := test.modules[0]
		if got := jdkRelease(test, m, moduleDirective(test, m, "JVM_TARGET")); got != tt.release {
			t.Errorf("%d: %q release %q, want %q", i, tt.directive, got, tt.release)
		}
	}
}

// A test whose RUN_PIPELINE_TILL the test infrastructure doesn't check
// is invalid only by its marks, unless its DIAGNOSTICS directive switches
// an error off.
func TestPipelineUnchecked(t *testing.T) {
	c := &diagConfig{sev: map[string]string{"UNUSED_VARIABLE": sevWarning, "UNRESOLVED_REFERENCE": sevError}}
	tests := []struct {
		path, directive string
		unchecked       bool
	}{
		{"tests/a.kt", "", false},
		{"tests/a.kt", "// LANGUAGE_FEATURE_TOGGLED: ExplicitContextArguments\n", true},
		{"tests/a.disabled.kt", "// LANGUAGE_FEATURE_TOGGLED: ExplicitContextArguments\n", true},
		{"tests/a.kt", "// LANGUAGE_FEATURE_TOGGLED: ExplicitContextArguments\n// DIAGNOSTICS: -UNUSED_VARIABLE\n", true},
		{"tests/a.kt", "// LANGUAGE_FEATURE_TOGGLED: ExplicitContextArguments\n// DIAGNOSTICS: -UNUSED_VARIABLE -UNRESOLVED_REFERENCE\n", false},
		{"tests/a.kt", "// LANGUAGE_FEATURE_TOGGLED: ExplicitContextArguments\n// DIAGNOSTICS: -UNKNOWN\n", false},
		{"tests/j+k/missingTypeOfParameterInFakeOverride_1.kt", "", true},
	}
	dir := t.TempDir()
	for i, tt := range tests {
		path := filepath.Join(dir, "t.kt")
		if err := os.WriteFile(path, []byte(tt.directive+"fun f() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		test, err := readTest(path, tt.path)
		if err != nil {
			t.Fatal(err)
		}
		if got := c.pipelineUnchecked(test); got != tt.unchecked {
			t.Errorf("%d: %s %q unchecked %v, want %v", i, tt.path, tt.directive, got, tt.unchecked)
		}
	}
}
