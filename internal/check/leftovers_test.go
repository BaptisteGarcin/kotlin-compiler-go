package check

import (
	"strings"
	"testing"
)

// TestLeftoverWarnings checks code from the diagnostics conformance
// leftovers, warnings kc missed or reported where kotlinc 2.5.0 doesn't,
// against kotlinc's diagnostics: one "line:NAME" per warning and
// "line:error" per error.
func TestLeftoverWarnings(t *testing.T) {
	w := Options{Warnings: true}
	for _, tc := range []struct {
		name, src string
		opts      Options
		want      []string
	}{
		// A final modifier that is an error where it is,
		// WRONG_MODIFIER_CONTAINING_DECLARATION, isn't also redundant.
		{"final class nested in an interface", `
interface I {
    final class Nested
}
`, w, []string{"3:error"}},
		// A typealias marked @UnsafeNumber is a number type that differs
		// by platform: converting it isn't redundant.
		{"conversion of an @UnsafeNumber typealias", `
package kotlinx.cinterop
@Target(AnnotationTarget.TYPEALIAS)
annotation class UnsafeNumber
@UnsafeNumber typealias size_t = Int
typealias plain_t = Int
fun test(s: size_t, p: plain_t) {
    s.toInt()
    p.toInt()
}
`, w, []string{"9:REDUNDANT_CALL_OF_CONVERSION_METHOD"}},
		// lateinit of a member extension property, which kotlinc rejects,
		// is unnecessary too when a constructor assigns it.
		{"lateinit member extension assigned in a constructor", `
class B {
    lateinit var Any.x9: String
    constructor(arg: String) {
        x9 = arg
    }
}
`, w, []string{"3:UNNECESSARY_LATEINIT", "3:error"}},
		// A named anonymous function, an erroneous argument of
		// @Deprecated, is still checked: foo, which the annotation
		// deprecates, is deprecated in it.
		{"deprecated use in a named anonymous function argument", `
@Deprecated(fun box() = foo)
fun foo()
`, w, []string{"2:DEPRECATION", "2:error", "2:error", "3:error"}},
		// Reflection in an erroneous contract description is still
		// reflection without kotlin-reflect.
		{"reflection in a contract description", `
import kotlin.contracts.*
@OptIn(ExperimentalContracts::class, ExperimentalExtendedContracts::class)
inline fun test(block: () -> Unit) {
    contract { (Boolean::class.isOpen) holdsIn block }
    block()
}
`, w, []string{"5:NO_REFLECTION_IN_CLASS_PATH", "5:error"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkWarningsWith(t, tc.src, tc.opts); strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}
