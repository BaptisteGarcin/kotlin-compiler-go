package check

import (
	"slices"
	"strings"
	"testing"
)

// TestOverrideErrorNames checks, as kotlinc 2.5.0 reports them, the
// errors of overrides whose modifiers conflict.
func TestOverrideErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		// A private override is INCOMPATIBLE_MODIFIERS, but still
		// overrides, weakening the access of what it overrides
		// (kt151.kt).
		{"a private override", `
open class C {
    internal open fun foo() {}
}
interface T {
    fun foo() {}
}
class F : C(), T {
    private override fun foo() {}
}
`, []string{
			"9:INCOMPATIBLE_MODIFIERS", "9:INCOMPATIBLE_MODIFIERS",
			"9:CANNOT_WEAKEN_ACCESS_PRIVILEGE", "9:CANNOT_WEAKEN_ACCESS_PRIVILEGE",
		}},
		// An enum class's supertype list: only its first class, Any
		// written too, is CLASS_IN_SUPERTYPE_FOR_ENUM, a later one only
		// MANY_CLASSES_IN_SUPERTYPE_LIST.
		{"several classes of an enum class", `
open class C2
open class C3
enum class H : Any(), C2()
enum class I : C2(), C3()
enum class J : C2(), Any()
`, []string{
			"4:CLASS_IN_SUPERTYPE_FOR_ENUM", "4:MANY_CLASSES_IN_SUPERTYPE_LIST",
			"5:CLASS_IN_SUPERTYPE_FOR_ENUM", "5:MANY_CLASSES_IN_SUPERTYPE_LIST",
			"6:CLASS_IN_SUPERTYPE_FOR_ENUM", "6:MANY_CLASSES_IN_SUPERTYPE_LIST",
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
