package check

import (
	"slices"
	"testing"
)

// TestSuspendPropertyReference checks that a callable reference to a
// suspend property is UNSUPPORTED, in a suspend function too, as in K2,
// while a read outside a coroutine is ILLEGAL_SUSPEND_PROPERTY_ACCESS
// (coroutines/callableReference/property.kt).
func TestSuspendPropertyReference(t *testing.T) {
	src := `import kotlin.coroutines.coroutineContext
val c = ::coroutineContext
suspend fun s() {
    val e = ::coroutineContext
    val f = coroutineContext
}
fun g() { val h = coroutineContext }`
	want := []string{"2:UNSUPPORTED", "4:UNSUPPORTED", "7:ILLEGAL_SUSPEND_PROPERTY_ACCESS"}
	if got := checkErrorNames(t, src); !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}
