package driver

import (
	"slices"
	"strings"
	"testing"
)

// TestLoopRecoveryErrorNames checks the errors of loops that recovery
// from syntax errors keeps, as FIR does, by line and name as kotlinc
// 2.5.0 reports them with the standard library:
//
//   - a loop where an expression is expected is checked: a for is of
//     type Unit, a while of no type (ForbidStatementAsDirectFunctionBody.kt);
//   - the iterator() of a range of an error type, and the componentN of
//     a destructured value of one, are ambiguous among the standard
//     library's operator extensions;
//   - a loop without a range, whose destructured variable may have stray
//     tokens, val or var without a name, is checked without componentN
//     calls, also as the operand of an in
//     (forInStringWithIndexNameBasedDestructuringFullForm.kt);
//   - a loop without a body is checked.
func TestLoopRecoveryErrorNames(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	for _, tc := range []struct {
		src  string
		want []string
	}{
		{`fun foo2() = for (i in A()) {}
val s: String = for (i in 1..2) {}
fun foo3() = while ("") { x }
fun foo7() = 1 + for (i in 1..2) {}
class A`, []string{"1:EXPRESSION_EXPECTED", "1:ITERATOR_MISSING", "2:EXPRESSION_EXPECTED", "2:INITIALIZER_TYPE_MISMATCH",
			"3:CONDITION_TYPE_MISMATCH", "3:EXPRESSION_EXPECTED", "3:UNRESOLVED_REFERENCE", "4:EXPRESSION_EXPECTED", "4:NONE_APPLICABLE"}},
		{`fun test() {
    val (a, b) = unresolved
    for ((c, d) in unresolved2) {}
    for (i in ) {}
}`, []string{"2:COMPONENT_FUNCTION_AMBIGUITY", "2:COMPONENT_FUNCTION_AMBIGUITY", "2:UNRESOLVED_REFERENCE",
			"3:COMPONENT_FUNCTION_AMBIGUITY", "3:COMPONENT_FUNCTION_AMBIGUITY", "3:ITERATOR_AMBIGUITY", "3:UNRESOLVED_REFERENCE",
			"4:ITERATOR_AMBIGUITY", "4:SYNTAX"}},
		{`fun test(str: String) {
    for ((var index, var value) in str.withIndex()) {}
    for ((a, b x) {}
    for ((var e) in listOf(1)) {}
}`, []string{"2:ITERATOR_AMBIGUITY", "2:SYNTAX", "2:SYNTAX", "2:SYNTAX", "2:SYNTAX", "2:SYNTAX",
			"3:ITERATOR_AMBIGUITY", "3:SYNTAX", "3:SYNTAX",
			"4:EXPRESSION_EXPECTED", "4:ITERATOR_AMBIGUITY", "4:SYNTAX", "4:SYNTAX", "4:SYNTAX", "4:SYNTAX", "4:SYNTAX", "4:TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR"}},
		{`fun test(x: Int) {
    for ((a, b) in x)
}`, []string{"2:COMPONENT_FUNCTION_AMBIGUITY", "2:COMPONENT_FUNCTION_AMBIGUITY", "2:ITERATOR_MISSING", "3:SYNTAX"}},
	} {
		checkLineNames(t, tc.src, tc.want, lib)
	}
}

// TestParamRecoveryErrorNames checks, as TestLoopRecoveryErrorNames,
// that a function whose parameter has no type, or whose parameter list
// ends in stray tokens without ')', is kept as FIR keeps it, its
// parameter of an error type (completeFunctionArgumentsOfNestedCalls.kt).
// kotlinc also reports "Incomplete code" after each "Type expected".
func TestParamRecoveryErrorNames(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	for _, tc := range []struct {
		src  string
		want []string
	}{
		{`fun demo() {
    fun map(f : ) = 1
    map(1)
    val bar = 51
    fun map2(f : fun
    val foo = 3;
    bar + map2 { foo }
}`, []string{"2:SYNTAX", "5:NON_MEMBER_FUNCTION_NO_BODY", "5:SYNTAX", "5:SYNTAX", "7:NONE_APPLICABLE"}},
	} {
		checkLineNames(t, tc.src, tc.want, lib)
	}
}

// TestWhenSubjectRecoveryErrorNames checks, as
// TestLoopRecoveryErrorNames, that a when whose subject declares a
// variable and has neither ')' nor branches is kept as FIR keeps it, with
// the code after it (explicitBackingFieldDeclarationScope.kt), and that
// a destructuring declaration without an initializer reports only that.
func TestWhenSubjectRecoveryErrorNames(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	for _, tc := range []struct {
		src  string
		want []string
	}{
		{`fun foo() {
    when (val local: List<String> field = mutableListOf()) {
        else -> "2"
    }
    val (a, b)
}`, []string{"2:ILLEGAL_DECLARATION_IN_WHEN_SUBJECT", "2:NO_ELSE_IN_WHEN", "2:SYNTAX", "2:SYNTAX", "2:SYNTAX", "2:SYNTAX", "2:UNRESOLVED_REFERENCE",
			"3:SYNTAX", "3:SYNTAX", "5:INITIALIZER_REQUIRED_FOR_DESTRUCTURING_DECLARATION"}},
	} {
		checkLineNames(t, tc.src, tc.want, lib)
	}
}

// checkLineNames checks that src's errors, with the standard library
// lib, are want, by line and name: line:NAME.
func checkLineNames(t *testing.T, src string, want []string, lib string) {
	t.Helper()
	var got []string
	for _, d := range diagnosticsOf(t, src, Options{Jobs: 1, ClassPath: []string{lib}}) {
		line, rest, _ := strings.Cut(d, ":")
		_, name, _ := strings.Cut(rest, " ")
		got = append(got, line+":"+name)
	}
	slices.Sort(got)
	want = slices.Clone(want)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s:\ngot  %v\nwant %v", src, got, want)
	}
}

// TestPrefixRecoveryErrorNames checks, as TestLoopRecoveryErrorNames,
// that a prefix ++ without an operand is kept as FIR keeps it: alone it
// is only the syntax error, and a ++ on it is K2's inc of its error, on
// an operand that is no variable (extraCheckers/kt72537.kt). Of the
// standard library's inc extensions, which K2's error type takes, the
// inc isn't unresolved (it is of the tests' minimal one, which has none).
func TestPrefixRecoveryErrorNames(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	checkLineNames(t, `fun main() {
    val x = ++++
}
fun f() {
    val v = ++
}`, []string{"2:SYNTAX", "2:VARIABLE_EXPECTED", "5:SYNTAX"}, lib)
}

// TestLocalTypeAliasAnnotations checks that the annotations of a local
// typealias, which kc doesn't support, are checked as a typealias's, as
// kotlinc checks them, also where an expression is expected
// (incompleteCode/classesAndPropertiesAsExpressions.kt).
func TestLocalTypeAliasAnnotations(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	checkLineNames(t, `annotation class Anno
fun t() {
    @Anno typealias B1 = Anno
    val b = @Anno typealias B = Anno
}`, []string{"3:UNSUPPORTED_FEATURE", "3:WRONG_ANNOTATION_TARGET", "4:EXPRESSION_EXPECTED", "4:UNSUPPORTED_FEATURE", "4:WRONG_ANNOTATION_TARGET"}, lib)
}

// TestSelectorlessRecoveryErrorNames checks that a qualified expression
// without its selector, X. or X. with a stray second dot, has X's type,
// as FIR gives it (coroutines/inference/expectedSomeTypesOnIllegalSelector.kt).
func TestSelectorlessRecoveryErrorNames(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	checkLineNames(t, `val LIST: List<Int> get() = TODO()
fun f1(): String = (LIST.
)
fun f2() = (LIST.
).size
fun f3(): Int = listOf(1).
fun f4() {
    listOf(LIST.map { it }.
    .forEach { })
}`, []string{"2:RETURN_TYPE_MISMATCH", "2:SYNTAX", "4:SYNTAX", "6:RETURN_TYPE_MISMATCH", "6:SYNTAX", "9:INFIX_MODIFIER_REQUIRED", "9:SYNTAX"}, lib)
}
