package check

import (
	"strings"
	"testing"
)

// TestRedeclaredTypeParamErrorNames checks type parameters of one name:
// each is REDECLARATION, a use of the name is either one
// (OVERLOAD_RESOLUTION_AMBIGUITY), and a property's receiver that names
// it uses neither (INCORRECT_TYPE_PARAMETER_OF_PROPERTY), as K2 has it
// (redeclarations/RedeclaredTypeParameters.kt).
func TestRedeclaredTypeParamErrorNames(t *testing.T) {
	src := `fun <T, T> f(x: T): T = x
class P<T, T>(val x: T)
val <T, T> T.foo : Int
    get() = 1
fun <T, T> List<T>.g() {}
fun <T, U> h(x: T, y: U) {}
`
	want := []string{
		"1:OVERLOAD_RESOLUTION_AMBIGUITY", "1:OVERLOAD_RESOLUTION_AMBIGUITY", "1:REDECLARATION", "1:REDECLARATION",
		"2:OVERLOAD_RESOLUTION_AMBIGUITY", "2:REDECLARATION", "2:REDECLARATION",
		"3:INCORRECT_TYPE_PARAMETER_OF_PROPERTY", "3:INCORRECT_TYPE_PARAMETER_OF_PROPERTY", "3:OVERLOAD_RESOLUTION_AMBIGUITY", "3:REDECLARATION", "3:REDECLARATION",
		"5:OVERLOAD_RESOLUTION_AMBIGUITY", "5:REDECLARATION", "5:REDECLARATION",
	}
	if got := checkErrorNames(t, src); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("errors\n%v\nwant\n%v", got, want)
	}
}
