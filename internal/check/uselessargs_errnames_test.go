package check

import (
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// TestForbidUselessTypeArgumentsNames checks that, as in kotlinc 2.5.0
// with ForbidUselessTypeArgumentsIn26, the KTLC-390 warnings of useless
// type arguments are the errors they become in Kotlin 2.6, and that
// without it they are warnings only.
func TestForbidUselessTypeArgumentsNames(t *testing.T) {
	src := `
typealias MyUnit<T> = Unit
inline fun <reified T> r() = T<Int>::class
fun test() {
    MyUnit<Int>::class
}
`
	opts := Options{Features: langfeat.Set(0).With(langfeat.ForbidUselessTypeArgumentsIn26, true)}
	want := []string{"3:TYPE_ARGUMENTS_NOT_ALLOWED", "5:CLASS_LITERAL_LHS_NOT_A_CLASS"}
	if got := checkErrorNamesWith(t, src, opts); !slices.Equal(got, want) {
		t.Errorf("with the feature: got %v, want %v", got, want)
	}
	if got := checkErrorNamesWith(t, src, Options{}); len(got) != 0 {
		t.Errorf("without the feature: got %v, want none", got)
	}
}

// TestBareGenericClassLHSNames checks that a callable reference's left
// side naming a generic class without its type arguments is an error, as
// in kotlinc 2.5.0, whatever the member: G::foo, List::size,
// Comparable::compareTo, but not Inner::x of an inner class without type
// parameters of its own in the outer class's code, nor C::class.
func TestBareGenericClassLHSNames(t *testing.T) {
	src := `
open class Base { fun b() {} }
class G<T> {
    fun foo() {}
    fun m() = G::foo
    inner class In { fun x() {}; fun y() = In::x }
    inner class In2<U> { fun x() {}; fun y() = In2::x }
}
class D<T> : Base()
fun Any.anyExt() {}
fun test() {
    G::foo
    D::b
    G::anyExt
    G::hashCode
    List::size
    java.util.ArrayList::size
    Comparable::compareTo
    val f: (G<Int>) -> Int = G::hashCode
    G::class
    G<*>::foo
}
`
	want := []string{"5:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "7:WRONG_NUMBER_OF_TYPE_ARGUMENTS",
		"12:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "13:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "14:WRONG_NUMBER_OF_TYPE_ARGUMENTS",
		"15:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "16:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "17:WRONG_NUMBER_OF_TYPE_ARGUMENTS",
		"18:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "19:WRONG_NUMBER_OF_TYPE_ARGUMENTS"}
	want = slices.Sorted(slices.Values(want))
	if got := checkErrorNames(t, src); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("got %v, want %v", got, want)
	}
}
