package check

import (
	"strings"
	"testing"
)

// TestLocalInnerErrorNames checks the type of an inner class of a local
// class, which has the arguments of the type parameters the local class
// sees around it too, as K2 has it: a C<Long, String, Short>.Inner isn't
// a C<Long, String, Boolean>.Inner (renderingOfGenericInnerTypes.kt).
func TestLocalInnerErrorNames(t *testing.T) {
	src := `class X<T> {
    private fun <S> g() = run {
        class C<R> { inner class Inner { fun takeSame(i: Inner) {} } }
        C<Long>().Inner()
    }
    fun caller() {
        X<Boolean>().g<String>().takeSame(X<Short>().g<String>())
        X<Boolean>().g<String>().takeSame(X<Boolean>().g<Int>())
        X<Boolean>().g<String>().takeSame(X<Boolean>().g<String>())
    }
}
fun <S> h(s: S): S {
    class C<R>(val r: R) { inner class Inner { fun get(): S = s } }
    return C("x").Inner().get()
}
`
	want := []string{"7:ARGUMENT_TYPE_MISMATCH", "8:ARGUMENT_TYPE_MISMATCH"}
	if got := checkErrorNames(t, src); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("errors %v, want %v", got, want)
	}
}
