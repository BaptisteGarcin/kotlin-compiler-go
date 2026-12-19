package check

import (
	"slices"
	"strings"
	"testing"
)

// TestBackingFieldErrorNames checks, as kotlinc 2.5.0 reports them, the
// errors of a lateinit explicit backing field and of a var that a
// superclass's val of another type implements.
func TestBackingFieldErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		// lateinit is rejected on a field, but takes it as needing no
		// initializer, and is judged first (lateinitBackingFields.kt).
		{"a lateinit field", `
val b: Number
    lateinit field: Int?
val c: Number
    lateinit field: Int
class K {
    val d: Number
        lateinit field: Int?
}
`, []string{
			"2:INCONSISTENT_BACKING_FIELD_TYPE", "3:LATEINIT_NULLABLE_BACKING_FIELD", "3:WRONG_MODIFIER_TARGET",
			"5:WRONG_MODIFIER_TARGET",
			"7:INCONSISTENT_BACKING_FIELD_TYPE", "8:LATEINIT_NULLABLE_BACKING_FIELD", "8:WRONG_MODIFIER_TARGET",
		}},
		// A var implemented by a val is judged as a var's type too
		// (explicitBackingFieldAndMultipleIntersectionWithVar.kt).
		{"a var implemented by a val of another type", `
interface IVarNumber { var y: Number }
interface IVarAny { var y: Any }
open class CAny { val y: Any = 20 }
open class CNumber { val y: Number = 20 }
class A : CAny(), IVarNumber
class B : CNumber(), IVarAny
class D : CNumber(), IVarNumber
`, []string{
			"6:VAR_IMPLEMENTED_BY_INHERITED_VAL_ERROR", "6:VAR_TYPE_MISMATCH_ON_INHERITANCE",
			"7:VAR_IMPLEMENTED_BY_INHERITED_VAL_ERROR", "7:VAR_TYPE_MISMATCH_ON_INHERITANCE",
			"8:VAR_IMPLEMENTED_BY_INHERITED_VAL_ERROR",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := slices.Sorted(slices.Values(tc.want))
			if got := checkErrorNames(t, tc.src); strings.Join(got, " ") != strings.Join(want, " ") {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}
