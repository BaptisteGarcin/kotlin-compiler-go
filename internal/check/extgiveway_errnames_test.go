package check

import (
	"slices"
	"testing"
)

// TestImplicitRecvExtensionGivesWay checks that an implicit receiver whose
// extensions can't take a call's arguments, with the type arguments its
// type fixes, gives way to an outer receiver whose can, as in K2: f(1) for
// fun <T> C<T>.f(x: T) in a C<String>'s lambda in a C<Int>'s is the outer
// one's (restrictSuspension/outerYield.kt). A receiver type parameter
// T.f(x: T) fixes nothing, and a call no receiver takes is the inner one's.
func TestImplicitRecvExtensionGivesWay(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want []string
	}{
		{`class C<T>
fun <T> C<T>.f(x: T) {}
fun <T> T.h(x: T) {}
fun test() {
    with(C<Int>()) {
        with(C<String>()) {
            f(1)
            f("")
            h(1)
        }
    }
}`, nil},
		{`class C<T>
fun <T> C<T>.f(x: T) {}
fun test() {
    with(C<Int>()) {
        with(C<String>()) {
            f(1.0)
        }
    }
}`, []string{"6:ARGUMENT_TYPE_MISMATCH"}},
	} {
		if got := checkErrorNames(t, tc.src); !slices.Equal(got, tc.want) {
			t.Errorf("%s:\ngot  %v\nwant %v", tc.src, got, tc.want)
		}
	}
}
