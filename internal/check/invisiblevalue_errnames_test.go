package check

import (
	"strings"
	"testing"
)

// TestInvisibleClassValueErrorNames checks a class without a companion
// used as a value that the code can't see: INVISIBLE_REFERENCE besides
// NO_COMPANION_OBJECT, at the qualifier that names the invisible class
// (visibility/privateSealedNested.kt).
func TestInvisibleClassValueErrorNames(t *testing.T) {
	src := `class Some {
    private class Private {
        class Public
    }
    protected class Prot
}
fun main() {
    Some.Private
    Some.Private.Public
    Some.Prot
}
`
	want := []string{
		"10:INVISIBLE_REFERENCE", "10:NO_COMPANION_OBJECT",
		"8:INVISIBLE_REFERENCE", "8:NO_COMPANION_OBJECT",
		"9:INVISIBLE_REFERENCE", "9:NO_COMPANION_OBJECT",
	}
	if got := checkErrorNames(t, src); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("errors %v, want %v", got, want)
	}
}
