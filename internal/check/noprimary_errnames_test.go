package check

import (
	"slices"
	"strings"
	"testing"
)

// TestNoPrimarySuperCallErrorNames checks, as kotlinc 2.5.0 reports
// them, the errors of a superclass call of a class without a primary
// constructor: the call is still resolved
// (errorInsideDelegationCallNoPrimary.kt).
func TestNoPrimarySuperCallErrorNames(t *testing.T) {
	src := `
open class A(i: Int)
class B : A(x) {
    constructor(i: Int) : super(i)
}
class C : A(1) {
    constructor(i: Int) : super(i)
}
class D : A("") {
    constructor(i: Int) : super(i)
}
`
	want := slices.Sorted(slices.Values([]string{
		"3:SUPERTYPE_INITIALIZED_WITHOUT_PRIMARY_CONSTRUCTOR", "3:UNRESOLVED_REFERENCE",
		"6:SUPERTYPE_INITIALIZED_WITHOUT_PRIMARY_CONSTRUCTOR",
		"9:ARGUMENT_TYPE_MISMATCH", "9:SUPERTYPE_INITIALIZED_WITHOUT_PRIMARY_CONSTRUCTOR",
	}))
	if got := checkErrorNames(t, src); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("got %v, want %v", got, want)
	}
}
