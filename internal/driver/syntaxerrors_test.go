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
