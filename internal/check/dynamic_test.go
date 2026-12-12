package check

import (
	"slices"
	"testing"
)

// TestDynamicReceiver checks an extension on Kotlin/JS's dynamic type,
// which kotlinc reports on the JVM, and the calls in it, which K2 resolves
// against the dynamic receiver
// (tests/dynamicTypes/withInvisibleSynthesized.kt).
func TestDynamicReceiver(t *testing.T) {
	got := checkErrorNames(t, `open class C {
    private fun sam(s: Runnable?) {}
}

class K : C() {
    fun dynamic.test() {
        sam(null)
        sam(
            name = null,
            name = null
        )
    }

    fun test() {
        sam(null)
    }
}

val dynamic.p: Int get() = 1
`)
	want := []string{
		"10:ARGUMENT_PASSED_TWICE",
		"15:INVISIBLE_REFERENCE",
		"19:DYNAMIC_RECEIVER_NOT_ALLOWED",
		"19:UNSUPPORTED",
		"6:DYNAMIC_RECEIVER_NOT_ALLOWED",
		"6:UNSUPPORTED",
		"8:NONE_APPLICABLE",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
