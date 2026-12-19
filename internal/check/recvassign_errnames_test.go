package check

import (
	"slices"
	"testing"
)

// TestAssignClassExtPropInLambda checks that a name assigned in a lambda
// with a receiver that has no such property is an extension property of
// the class the code is in, through the class's this, as in K2: a val is
// VAL_REASSIGNMENT, a var is assigned
// (reassignOfNonMemberProperty_lateInitialization.kt).
func TestAssignClassExtPropInLambda(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want []string
	}{
		{`val Some.z: String get() = "ok"
var Some.w: String get() = "ok"; set(v) {}
class Some {
    val b: String = 123.run {
        z = "error"
        w = "fine"
        val q: String = z
        "there"
    }
    fun f() { with(1) { z = "e"; w = "x" } }
}`, []string{"10:VAL_REASSIGNMENT", "5:VAL_REASSIGNMENT"}},
	} {
		if got := checkErrorNames(t, tc.src); !slices.Equal(got, tc.want) {
			t.Errorf("%s:\ngot  %v\nwant %v", tc.src, got, tc.want)
		}
	}
}
