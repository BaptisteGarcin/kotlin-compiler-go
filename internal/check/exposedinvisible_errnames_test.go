package check

import (
	"strings"
	"testing"
)

// TestExposedInvisibleErrorNames checks that a library's internal class,
// which INVISIBLE_REFERENCE reports, keeps its type, as in K2, so that a
// declaration that exposes it is EXPOSED_* too
// (testsWithStdLib/InaccessibleInternalClass.kt).
func TestExposedInvisibleErrorNames(t *testing.T) {
	src := `import kotlin.sequences.IndexingSequence
interface I {
    val v: IndexingSequence<String>
    fun f(): IndexingSequence<Int>?
    fun g(x: IndexingSequence<Int>)
}
private fun h(): IndexingSequence<Int>? = null
internal fun i(): IndexingSequence<Int>? = null
`
	want := []string{
		"1:INVISIBLE_REFERENCE",
		"3:EXPOSED_PROPERTY_TYPE", "3:INVISIBLE_REFERENCE",
		"4:EXPOSED_FUNCTION_RETURN_TYPE", "4:INVISIBLE_REFERENCE",
		"5:EXPOSED_PARAMETER_TYPE", "5:INVISIBLE_REFERENCE",
		"7:INVISIBLE_REFERENCE",
		"8:INVISIBLE_REFERENCE",
	}
	if got := checkErrorNames(t, src); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("errors %v, want %v", got, want)
	}
}
