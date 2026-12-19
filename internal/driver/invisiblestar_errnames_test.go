package driver

import (
	"strings"
	"testing"
)

// TestInvisibleStarImportErrorNames checks a simple name that several
// star imports give classifiers of, none of which the file can see: as a
// type, K2 finds none applicable (NONE_APPLICABLE), and as a call, the
// name unresolved; of one star import, the class is INVISIBLE_REFERENCE
// (contextSensitiveResolutionUsingExpectedType/typePosition/ambiguouslyImportedInvisible.kt).
func TestInvisibleStarImportErrorNames(t *testing.T) {
	got := javaErrorNames(t, map[string]string{
		"a.kt": "package a\nprivate class Left\nprivate class Only\nclass Pub\n",
		"b.kt": "package b\nprivate class Left\nclass Pub\n",
		"main.kt": `import a.*
import b.*
fun f(x: Any) {
    x is Left
    x is Only
    val l: Left? = null
    Left()
    x is Pub
}
`})
	want := []string{
		"main.kt:4:NONE_APPLICABLE",
		"main.kt:5:INVISIBLE_REFERENCE",
		"main.kt:6:NONE_APPLICABLE",
		"main.kt:7:UNRESOLVED_REFERENCE",
		"main.kt:8:OVERLOAD_RESOLUTION_AMBIGUITY",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("errors\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
