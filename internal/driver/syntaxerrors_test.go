package driver

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// TestSyntaxErrorAfterAnnotationAt checks that the error kc's parser
// stops at, at the end of a line that ends in @, is the one kotlinc's
// parser reports at the next token, on the next line, and not reported
// apart.
func TestSyntaxErrorAfterAnnotationAt(t *testing.T) {
	src := "package a\n\n@\n:Suppress(x = y\n"
	_, errs := syntax.Parse("a.kt", src)
	if len(errs) == 0 || errs[0].Pos.Line != 3 {
		t.Fatalf("kc's parser: got %v, want an error on line 3", errs)
	}
	out, soft := syntaxErrors("a.kt", src, nil, errs, nil)
	for _, e := range append(out, soft...) {
		if e.Pos.Line == 3 {
			t.Errorf("error on line 3, after @: %v", e)
		}
	}
	if len(out) == 0 || out[0].Pos.Line != 4 {
		t.Errorf("got %v, want psi's errors from line 4", out)
	}
}

func TestOnlySpaceBetween(t *testing.T) {
	src := "@\n  \n  :x y"
	for _, tc := range []struct {
		a, b syntax.Pos
		want bool
	}{
		{syntax.Pos{Line: 1, Col: 2}, syntax.Pos{Line: 3, Col: 3}, true},
		{syntax.Pos{Line: 1, Col: 1}, syntax.Pos{Line: 3, Col: 3}, false},
		{syntax.Pos{Line: 3, Col: 5}, syntax.Pos{Line: 3, Col: 6}, true},
		{syntax.Pos{Line: 3, Col: 3}, syntax.Pos{Line: 3, Col: 6}, false},
	} {
		if got := onlySpaceBetween(src, tc.a, tc.b); got != tc.want {
			t.Errorf("onlySpaceBetween(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

// TestSalvageAnnotationArguments checks that the arguments of an
// annotation that recovery leaves out are checked, as kotlinc's FIR
// resolves them: names that a named argument's = and an error
// element's = don't keep from being salvaged.
func TestSalvageAnnotationArguments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.kt")
	src := "fun f() {\n    @Suppress(names = missingA.class)\n    missingB(1) { return 0 }\n}\nfun g() = 1 +\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Compile([]string{path}, Options{OutDir: t.TempDir(), Jobs: 1})
	if err == nil {
		t.Fatal("compiled, want errors")
	}
	for _, w := range []string{"a.kt:2:23: unresolved reference: missingA", "a.kt:3:19: 'return' is not allowed here"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("errors %q, want %q", err, w)
		}
	}
}

// TestRecoveredErrorNames checks the errors kotlinc reports on code that
// its FIR keeps around a syntax error, which recovery from kotlinc's
// grammar keeps too, as the diagnostics conformance tests expect them.
// Each want is "line:NAME", and each line in it has no other error but
// SYNTAX.
func TestRecoveredErrorNames(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		// object<T> where T : A {}: the where clause is a syntax error,
		// the object is kept (classObjects/typeParametersInAnnonymousObject).
		{"object expression with a where clause", `fun f() {
    val x = object<T> where T : Comparable<T> { }
}
`, []string{"2:TYPE_PARAMETERS_IN_OBJECT"}},
		// if without its condition, in a when entry: an if without else
		// as a value (when/guard/suggestGuard).
		{"if without a condition", `fun f(x: Any) {
    when (x) {
        if x == "1" -> 1
    }
}
`, []string{"3:INVALID_IF_AS_EXPRESSION"}},
		// (@ b) = 2: the @ without a name is left out, the assignment
		// kept (labels/labelsMustBeNamed).
		{"@ without a name in an assignment's target", `fun f() {
    var b = 1
    (@ b) = 2
}
`, nil},
		// class Foo() : WithPC0, this(): an error supertype that is
		// called, which initializes the superclass (Constructors).
		{"supertype list with an error call", `class WithPC0()
class Foo() : WithPC0, this() {
}
`, []string{"2:FINAL_SUPERTYPE"}},
		// @A before the package directive is a file annotation
		// (modifiers/IllegalModifiers).
		{"file annotation without file:", `@myAnnotation public
package p

class A
`, []string{"1:UNRESOLVED_REFERENCE", "1:WRONG_MODIFIER_TARGET"}},
		// Of an annotation class that can't annotate a file, the target
		// check, as without the syntax error; one with a use-site target
		// is no syntax error, and its target is checked.
		{"file annotation without file: of a known class", `@Deprecated("x")
package p
`, []string{"1:WRONG_ANNOTATION_TARGET"}},
		{"use-site target before the package directive", `@get:Deprecated("x")
package p
fun f() = 1 +
`, []string{"1:INAPPLICABLE_TARGET_ON_PROPERTY", "1:WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET"}},
		// ++s. and A.else = 42 without a selector: the receiver, which
		// isn't a variable, and is the type inc() and the value are
		// resolved against (LValueAssignment,
		// exceptions/assignmentWithIncorrectLValue).
		{"increment of a missing selector", `fun f() {
    val s = "s"
    ++s.
}
`, []string{"3:UNRESOLVED_REFERENCE", "3:VARIABLE_EXPECTED"}},
		{"assignment to a keyword selector", `object A
fun f() {
    A.else = 42
}
`, []string{"3:VARIABLE_EXPECTED", "3:ASSIGNMENT_TYPE_MISMATCH"}},
		// A function type without its -> or a parameter's type: kept
		// with error types (incompleteCode/diagnosticWithSyntaxError,
		// syntax/complicatedLTGT).
		{"function type supertype without ->", `class A : (name: ) {
}
`, []string{"1:ABSTRACT_MEMBER_NOT_IMPLEMENTED", "1:UNSUPPORTED"}},
		{"function type with a keyword for a parameter type", `fun test(x: Int, y: Int) {
    if (x < (if (y > 115) 1 else 2)) {
        Unit
    }
}
`, []string{"2:CONDITION_TYPE_MISMATCH", "2:EXPLICIT_TYPE_ARGUMENTS_IN_PROPERTY_ACCESS", "2:UNRESOLVED_REFERENCE"}},
		// { left, right } without ->: its parameters are kept, but not
		// counted (problems/forEachOnZip).
		{"lambda without ->", `fun f(l: List<String>) {
    l.zip(l).forEach { left, right
    }
}
`, []string{"2:CANNOT_INFER_VALUE_PARAMETER_TYPE"}},
		// A function with a name as an expression is K2's error
		// expression: its type is an error whose members K2 reports, so a
		// generic call it is the argument or receiver of infers nothing,
		// an explicit type argument of one on a receiver of that type is
		// uninferred, and its invoke is unresolved
		// (declarationChecks/namedFunAsLastExpressionInBlock.kt,
		// functionAsExpression/NameDeprecation.kt).
		{"named function as an expression", `class Inv<T>
fun <E> Inv<E>.check() {}
infix fun <T> T.checkType(f: Inv<T>.() -> Unit) {}
fun test() {
    val x = fun named1(x: Int): Int { return 1 }
    x checkType { check<Function1<Int, Int>>() }
    val b = (fun named2(): Boolean { return true })()
    run(fun named3() {})
}
`, []string{"5:ANONYMOUS_FUNCTION_WITH_NAME", "6:CANNOT_INFER_PARAMETER_TYPE", "6:UNRESOLVED_REFERENCE_WRONG_RECEIVER",
			"6:UNRESOLVED_REFERENCE_WRONG_RECEIVER", "6:CANNOT_INFER_PARAMETER_TYPE", "7:UNRESOLVED_REFERENCE", "7:ANONYMOUS_FUNCTION_WITH_NAME",
			"8:CANNOT_INFER_PARAMETER_TYPE", "8:ANONYMOUS_FUNCTION_WITH_NAME"}},
		// A constant invoked, whose one invoke is a generic extension of
		// another receiver: K2 stops at the receiver, so that nothing
		// infers T (inference/crashWithNestedLambdasRedCode.kt).
		{"generic invoke of another receiver", `operator fun <T> String.invoke(t: T) {}
fun main() {
    8 { { 1 } }
}
`, []string{"3:UNRESOLVED_REFERENCE_WRONG_RECEIVER", "3:CANNOT_INFER_PARAMETER_TYPE"}},
		// A function without its parameter list is kept without
		// parameters, and a selector in parentheses after a dot is read
		// as written, C().f a call without arguments
		// (problems/invalidCode.kt).
		{"function without parameters, selector in parentheses", `interface I {
    fun <T> f = "".
    (C().f)
    class C : I
}
`, []string{"3:ILLEGAL_SELECTOR", "3:FUNCTION_CALL_EXPECTED", "3:TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "3:CANNOT_INFER_PARAMETER_TYPE"}},
		// The assignment of a selector in parentheses after a dot, x.(a)
		// = v: as K2, the access isn't a variable, even where the name
		// is one (testsWithStdLib/pcla/unsafeAssignment.kt).
		{"assignment of a selector in parentheses", `class Foo { var a: Int? = null }
fun f(foo: Foo) {
    with(foo) { this.(a) = 57 }
}
`, []string{"3:ILLEGAL_SELECTOR", "3:VARIABLE_EXPECTED"}},
		// An infix call of a function without parameters, its operand
		// missing: the call's one candidate, as K2 resolves it.
		{"infix call without its operand", `class C { fun <T> f() {} }
fun u() = C() f
`, []string{"2:TOO_MANY_ARGUMENTS", "2:INFIX_MODIFIER_REQUIRED", "2:CANNOT_INFER_PARAMETER_TYPE"}},
		// @ :A(...) without a declaration: the annotation, without the
		// target that its colon misses, and its arguments checked.
		{"dangling annotation with a stray target colon", `package a

@
:Suppress(receiver = 1
`, []string{"4:NAMED_PARAMETER_NOT_FOUND"}},
		// A member's annotation whose arguments swallow the class's next
		// member: a reference's arguments are checked, as a call of it,
		// and the member is a named anonymous function
		// (invalidAnnotation.kt).
		{"annotation arguments that swallow a member", `class X {
    @Throws(Nope::claut(key) {
    }

    @Throws(Exception::class)
    override fun close() {}
}
`, []string{"2:UNRESOLVED_REFERENCE", "2:UNRESOLVED_REFERENCE", "6:WRONG_MODIFIER_TARGET", "6:ANNOTATION_ARGUMENT_MUST_BE_CONST", "6:ANONYMOUS_FUNCTION_WITH_NAME"}},
		// some.< before type arguments keeps the receiver, and $x<out
		// Any> is an access of no type with its type arguments checked,
		// whose members are reported (nullCalleeExpression.kt).
		{"type arguments of a broken name", `val unwrapped = some.<cabc$Wrapper<out Any>::unwrap
`, []string{"1:UNRESOLVED_REFERENCE", "1:PROJECTION_ON_NON_CLASS_TYPE_ARGUMENT", "1:UNRESOLVED_REFERENCE"}},
		// (*a) in a when's condition: empty parentheses times a, the
		// stray ) skipped and the next entry's empty condition of no
		// type: the function is kept (deprecatedSyntaxInConditions_after.kt,
		// whose times, without the standard library's operator
		// extensions, is unresolved).
		{"empty parentheses in a when condition", `fun t(a: Array<Any>) {
    when (a) {
        (*a) -> {}
    }
    val x: Int = ""
}
`, []string{"5:INITIALIZER_TYPE_MISMATCH"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "a.kt")
			if err := os.WriteFile(path, []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			err := Compile([]string{path}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}})
			if err == nil {
				t.Fatal("compiled, want errors")
			}
			var got []string
			var errs []error
			if j, ok := err.(interface{ Unwrap() []error }); ok {
				errs = j.Unwrap()
			} else {
				errs = []error{err}
			}
			for _, e := range errs {
				if se, ok := e.(*syntax.Error); ok && se.Name != "SYNTAX" {
					got = append(got, fmt.Sprintf("%d:%s", se.Pos.Line, se.Name))
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("errors %v, want %v (all: %v)", got, tc.want, err)
			}
		})
	}
}
