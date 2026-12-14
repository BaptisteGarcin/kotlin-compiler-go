package main

import (
	"slices"
	"strings"
	"testing"
)

func TestMissCause(t *testing.T) {
	e := mark{"a.kt", expected{name: "X", line: 10}}
	tests := []struct {
		name     string
		dt       diagTest
		category string
		want     string
	}{
		{"accepted", diagTest{}, catAcceptsInvalid, causeAccepted},
		{"dropped", diagTest{dropped: map[string][]lineSpan{"a.kt": {{9, 11}}}, kc: []diag{{file: "a.kt", line: 1}}}, catRejectsInvalid, causeParse},
		{"dropped elsewhere", diagTest{dropped: map[string][]lineSpan{"a.kt": {{1, 3}}, "b.kt": {{10, 10}}}, kc: []diag{{file: "a.kt", line: 1}}}, catRejectsInvalid, causeMissingCheck},
		{"module", diagTest{tried: map[string]bool{"b.kt": true}, kc: []diag{{file: "b.kt", line: 1}}}, catRejectsInvalid, causeModule},
		{"nearby", diagTest{kc: []diag{{file: "a.kt", line: 12}}}, catRejectsInvalid, causeNearby},
		{"other file", diagTest{kc: []diag{{file: "b.kt", line: 10}}}, catRejectsInvalid, causeMissingCheck},
		{"far", diagTest{kc: []diag{{file: "a.kt", line: 20}}}, catRejectsInvalid, causeMissingCheck},
		{"nearby, marked", diagTest{kc: []diag{{file: "a.kt", line: 11}}, marks: []mark{{"a.kt", expected{name: "Y", line: 11}}}}, catRejectsInvalid, causeMissingCheck},
	}
	for _, tt := range tests {
		if got := tt.dt.missCause(tt.category, e); got != tt.want {
			t.Errorf("%s: missCause = %s, want %s", tt.name, got, tt.want)
		}
	}
	// Names only the full standard library declares, in a test without
	// WITH_STDLIB.
	only := map[string]bool{"println": true, "rangeTo": true}
	for _, tt := range []struct {
		dt   diagTest
		e    expected
		want string
	}{
		{diagTest{stdlibOnly: only}, expected{name: "UNRESOLVED_REFERENCE", line: 10, text: "println"}, causeEnvironment},
		{diagTest{stdlibOnly: only}, expected{name: "UNRESOLVED_REFERENCE", line: 10, text: ".."}, causeEnvironment},
		{diagTest{stdlibOnly: only}, expected{name: "UNSIGNED_LITERAL_WITHOUT_DECLARATIONS_ON_CLASSPATH", line: 10, text: "1u"}, causeEnvironment},
		{diagTest{stdlibOnly: only}, expected{name: "UNRESOLVED_REFERENCE", line: 10, text: "foo"}, causeMissingCheck},
		{diagTest{stdlibOnly: only}, expected{name: "ARGUMENT_TYPE_MISMATCH", line: 10, text: "println"}, causeMissingCheck},
		{diagTest{}, expected{name: "UNRESOLVED_REFERENCE", line: 10, text: "println"}, causeMissingCheck},
		{diagTest{stdlibOnly: only, dropped: map[string][]lineSpan{"a.kt": {{10, 10}}}}, expected{name: "UNRESOLVED_REFERENCE", line: 10, text: "println"}, causeEnvironment},
		{diagTest{stdlibOnly: only, stdlibOnlyPackages: map[string]bool{"kotlin.math": true}}, expected{name: "UNRESOLVED_IMPORT", line: 10, text: "math", imported: "kotlin.math"}, causeEnvironment},
		{diagTest{stdlibOnly: only, stdlibOnlyPackages: map[string]bool{"kotlin.math": true}}, expected{name: "UNRESOLVED_IMPORT", line: 10, text: "foo", imported: "kotlin.foo"}, causeMissingCheck},
		{diagTest{mockJDK: true}, expected{name: "UNRESOLVED_IMPORT", line: 10, text: "function", imported: "java.util.function"}, causeEnvironment},
		{diagTest{}, expected{name: "UNRESOLVED_IMPORT", line: 10, text: "function", imported: "java.util.function"}, causeMissingCheck},
		{diagTest{mockJDK: true}, expected{name: "UNRESOLVED_REFERENCE", line: 10, text: "parameters"}, causeEnvironment},
		{diagTest{}, expected{name: "UNRESOLVED_REFERENCE", line: 10, text: "parameters"}, causeMissingCheck},
	} {
		if got := tt.dt.missCause(catRejectsInvalid, mark{"a.kt", tt.e}); got != tt.want {
			t.Errorf("%+v: missCause = %s, want %s", tt.e, got, tt.want)
		}
	}
}

func TestImportedPrefix(t *testing.T) {
	for _, tt := range []struct{ line, elem, want string }{
		{"import kotlin.math.*", "math", "kotlin.math"},
		{"import java.util.function.Supplier;", "function", "java.util.function"},
		{"  import a.`b`.c as d", "b", "a.b"},
		{"val x = 1", "x", ""},
	} {
		if got := importedPrefix(tt.line, tt.elem); got != tt.want {
			t.Errorf("importedPrefix(%q, %q) = %q, want %q", tt.line, tt.elem, got, tt.want)
		}
	}
}

func TestCompareMissed(t *testing.T) {
	base := missedHeader + "\n" +
		"t1.kt\tt1.kt:3\tX\tnearby\n" +
		"t1.kt\tt1.kt:5\tY\tmissing-check\n" +
		"t1.kt\tt1.kt:5\tY\tmissing-check\n"
	cats := map[string]string{"t1.kt": catRejectsInvalid, "t2.kt": catUnsupported}
	rs := []*result{{path: "t1.kt", category: catRejectsInvalid}, {path: "t2.kt", category: catRejectsInvalid}}

	// One of the two Y errors is reported now, X is still missed (with
	// another cause), and t2's errors weren't checked in the baseline.
	now := []string{"t1.kt\tt1.kt:3\tX\tmissing-check", "t1.kt\tt1.kt:5\tY\tmissing-check", "t2.kt\tt2.kt:1\tZ\tnearby"}
	if err := compareMissed("errors", "base", []byte(base), cats, rs, now); err != nil {
		t.Errorf("no regression: %v", err)
	}

	now = append(now, "t1.kt\tt1.kt:7\tW\tnearby")
	err := compareMissed("errors", "base", []byte(base), cats, rs, now)
	if err == nil || !strings.Contains(err.Error(), "1 expected errors") {
		t.Errorf("one regression: got %v", err)
	}
	err = compareMissed("warnings", "base", []byte(base), cats, rs, now)
	if err == nil || !strings.Contains(err.Error(), "1 expected warnings") {
		t.Errorf("one regression in warnings: got %v", err)
	}
}

func TestMissedWarningLines(t *testing.T) {
	sev := map[string]string{"W": sevWarning, "E": sevError}
	w := func(file string, line int) mark { return mark{file, expected{name: "W", line: line}} }
	rs := []*result{
		{path: "hit.kt", category: catAcceptsValid},
		{path: "broken.kt", category: catRejectsInvalid},
		{path: "modules.kt", category: catRejectsInvalid},
		{path: "crash.kt", category: catCrash},
	}
	dts := []*diagTest{
		// One of two warnings on their lines, an error mark, and a
		// warning of another name on the missed one's line.
		{marks: []mark{w("a.kt", 1), w("a.kt", 2), {"a.kt", expected{name: "E", line: 3}}},
			kcWarns: []diag{{file: "a.kt", line: 1, name: "W"}, {file: "a.kt", line: 2, name: "V"}}},
		{marks: []mark{w("b.kt", 4)}, dropped: map[string][]lineSpan{"b.kt": {{3, 5}}}},
		{marks: []mark{w("c.kt", 5), w("d.kt", 6)}, tried: map[string]bool{"c.kt": true}},
		{marks: []mark{w("e.kt", 7)}},
	}
	want := []string{
		"broken.kt\tb.kt:4\tW\t" + causeParse,
		"hit.kt\ta.kt:2\tW\t" + causeMissingCheck,
		"modules.kt\tc.kt:5\tW\t" + causeMissingCheck,
		"modules.kt\td.kt:6\tW\t" + causeModule,
	}
	if got := missedWarningLines(sev, rs, dts); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("missedWarningLines:\ngot  %q\nwant %q", got, want)
	}
}

func TestMisnameKind(t *testing.T) {
	e := mark{"a.kt", expected{name: "X", line: 10}}
	y := mark{"a.kt", expected{name: "Y", line: 10}}
	for _, tt := range []struct {
		name string
		kc   []diag
		want string
	}{
		{"another expected error", []diag{{file: "a.kt", line: 10, name: "Y"}}, misnamedSecondary},
		{"another name", []diag{{file: "a.kt", line: 10, name: "Z"}}, misnamedOther},
		{"unnamed", []diag{{file: "a.kt", line: 10}}, misnamedOther},
		{"both", []diag{{file: "a.kt", line: 10, name: "Y"}, {file: "a.kt", line: 10, name: "Z"}}, misnamedMixed},
		{"expected elsewhere", []diag{{file: "a.kt", line: 10, name: "Z"}, {file: "a.kt", line: 11, name: "Y"}}, misnamedOther},
	} {
		dt := diagTest{marks: []mark{e, y, {"a.kt", expected{name: "Z", line: 11}}}, kc: tt.kc}
		if got := dt.misnameKind(e); got != tt.want {
			t.Errorf("%s: misnameKind = %s, want %s", tt.name, got, tt.want)
		}
	}
}

// The warnings a test switches off: the test infrastructure's unused
// diagnostics, but where the directory, the DIAGNOSTICS directive or a
// mark switches them on, and NEWER_VERSION_IN_SINCE_KOTLIN with
// API_VERSION.
func TestSwitchedOff(t *testing.T) {
	tests := []struct {
		path, src string
		marks     []string
		off, on   []string
	}{
		{"tests/a.kt", "", nil, []string{"UNUSED_VARIABLE", "UNUSED_EXPRESSION", "UNUSED_PARAMETER"}, []string{"NEWER_VERSION_IN_SINCE_KOTLIN"}},
		{"tests/a.kt", "// WITH_EXTRA_CHECKERS\n", nil, []string{"UNUSED_VARIABLE", "UNUSED_EXPRESSION"}, nil},
		{"tests/a.kt", "// DIAGNOSTICS: +UNUSED_VARIABLE -DEBUG_INFO_SMARTCAST\n", nil, []string{"UNUSED_EXPRESSION", "DEBUG_INFO_SMARTCAST"}, []string{"UNUSED_VARIABLE"}},
		{"tests/a.kt", "", []string{"UNUSED_PARAMETER"}, []string{"UNUSED_VARIABLE"}, []string{"UNUSED_PARAMETER"}},
		{"tests/controlFlowAnalysis/deadCode/a.kt", "", nil, nil, []string{"UNUSED_VARIABLE", "UNUSED_EXPRESSION"}},
		{"tests/extraCheckers/a.kt", "// DIAGNOSTICS: -UNUSED_PARAMETER\n", nil, []string{"UNUSED_PARAMETER"}, []string{"UNUSED_VARIABLE"}},
		{"tests/crv/a.kt", "", nil, []string{"UNUSED_VARIABLE"}, []string{"UNUSED_EXPRESSION"}},
		{"tests/crvFull/a.kt", "// DIAGNOSTICS: +UNUSED_VARIABLE\n", nil, nil, []string{"UNUSED_VARIABLE"}},
		{"tests/a.kt", "// API_VERSION: 2.3\n", nil, []string{"NEWER_VERSION_IN_SINCE_KOTLIN"}, nil},
		{"tests/a.kt", "// DONT_WARN_ON_ERROR_SUPPRESSION\n", nil, []string{"ERROR_SUPPRESSION"}, nil},
	}
	for i, tt := range tests {
		test := readTestString(t, tt.src+"fun f() {}\n")
		test.root, test.path = "diagnostics/", tt.path
		var ms []mark
		for _, n := range tt.marks {
			ms = append(ms, mark{name: n})
		}
		off := switchedOff(test, ms)
		for _, n := range tt.off {
			if !off[n] {
				t.Errorf("%d: %s: %s is on, want off", i, tt.path, n)
			}
		}
		for _, n := range tt.on {
			if off[n] {
				t.Errorf("%d: %s: %s is off, want on", i, tt.path, n)
			}
		}
	}
}

// TestStrayBackendStandIns checks that kc's errors that stand for a
// failure of kotlinc's after its frontend, in a test invalid without an
// error mark, aren't stray: unnamed ones and the JVM backend's. Others
// are, as are all in a test that marks an error.
func TestStrayBackendStandIns(t *testing.T) {
	kc := []diag{
		{file: "a.kt", line: 1, msg: "the JVM back end can't write a union type in the signature of function 'f'"},
		{file: "a.kt", line: 2, name: "CONFLICTING_JVM_DECLARATIONS", msg: "platform declaration clash: the following declarations have the same JVM signature (f()V)"},
		{file: "a.kt", line: 3, name: "UNRESOLVED_REFERENCE", msg: "unresolved reference: x"},
	}
	lines := func(ds []diag) []int {
		var out []int
		for _, d := range ds {
			out = append(out, d.line)
		}
		return out
	}
	for _, tc := range []struct {
		name string
		dt   diagTest
		want []int
	}{
		{"frontend, no error marks", diagTest{pipeline: "FRONTEND", rejects: true, kc: kc}, []int{3}},
		{"FIR2IR, no error marks", diagTest{pipeline: "FIR2IR", kc: kc}, []int{3}},
		{"valid", diagTest{pipeline: "CODEGEN", kc: kc}, []int{1, 2, 3}},
		{"error marks", diagTest{pipeline: "FRONTEND", rejects: true, kc: kc, errors: []mark{{"a.kt", expected{name: "X", line: 9}}}, marks: []mark{{"a.kt", expected{name: "X", line: 9}}}}, []int{1, 2, 3}},
	} {
		if got := lines(tc.dt.stray()); !slices.Equal(got, tc.want) {
			t.Errorf("%s: stray lines %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestDropSyntaxErrorAnchors checks that kc's errors anchored on a
// declaration that ends in a syntax error are dropped, as the test
// infrastructure drops them, and those of one that doesn't are kept.
func TestDropSyntaxErrorAnchors(t *testing.T) {
	src := "interface I { fun f() }\n" +
		"class B : I {\n" + // 2
		"}\n" +
		"fun sum(): Int {\n" + // 4
		"    for (e in 1..2)\n" +
		"        e +=\n" +
		"}\n" + // 7: ends in the for's syntax error
		"fun two(): Int {\n" +
		"}\n" + // 9
		"class A : I {\n" + // 10: ends in a syntax error
		"    fun g() = 1 +\n"
	tst := &test{modules: []*module{{files: []*srcFile{{name: "a.kt", text: src}}}}}
	ds := []diag{
		{file: "a.kt", line: 2, name: "ABSTRACT_MEMBER_NOT_IMPLEMENTED"},
		{file: "a.kt", line: 10, name: "ABSTRACT_MEMBER_NOT_IMPLEMENTED"},
		{file: "a.kt", line: 7, name: "NO_RETURN_IN_FUNCTION_WITH_BLOCK_BODY"},
		{file: "a.kt", line: 9, name: "NO_RETURN_IN_FUNCTION_WITH_BLOCK_BODY"},
		{file: "a.kt", line: 6, name: "UNRESOLVED_REFERENCE"},
	}
	var got []int
	for _, d := range dropSyntaxErrorAnchors(tst, ds) {
		got = append(got, d.line)
	}
	if want := []int{2, 9, 6}; !slices.Equal(got, want) {
		t.Errorf("kept lines %v, want %v", got, want)
	}
}
