package check

import (
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// TestDataCopyVisibilityNames checks, as kotlinc 2.5.0 reports them, the
// errors of the copy() of data classes with non-public constructors with
// the language features that change its visibility.
func TestDataCopyVisibilityNames(t *testing.T) {
	src := `
data class Priv private constructor(val x: Int) {
    fun member() = copy()
    inline fun huh() = copy()
}
@ConsistentCopyVisibility
data class Consistent private constructor(val x: Int) {
    inline fun huh() = copy()
}
@ExposedCopyVisibility
data class Exposed private constructor(val x: Int) {
    inline fun huh() = copy()
}
data class Prot protected constructor(val x: Int) {
    inline fun huh() = copy()
}
data class Public(val x: Int, private val y: Int)
fun use(p: Priv, c: Consistent, e: Exposed, q: Prot, o: Public) {
    p.copy()
    c.copy()
    e.copy()
    q.copy()
    o.copy()
}
`
	const (
		changed = "DATA_CLASS_COPY_VISIBILITY_WILL_BE_CHANGED_ERROR"
		use     = "DATA_CLASS_INVISIBLE_COPY_USAGE_ERROR"
		inline  = "NON_PUBLIC_DATA_COPY_CALL_FROM_PUBLIC_INLINE_ERROR"
		call    = "NON_PUBLIC_CALL_FROM_PUBLIC_INLINE"
		hidden  = "INVISIBLE_REFERENCE"
	)
	errs := langfeat.Set(0).With(langfeat.ErrorAboutDataClassCopyVisibilityChange, true)
	consistent := langfeat.Set(0).With(langfeat.DataClassCopyRespectsConstructorVisibility, true)
	for _, tc := range []struct {
		name     string
		features langfeat.Set
		want     []string
	}{
		{"default", 0, []string{"8:" + call, "20:" + hidden}},
		{"errors", errs, []string{
			"2:" + changed, "4:" + inline, "8:" + call, "12:" + inline, "14:" + changed,
			"19:" + use, "20:" + hidden, "21:" + use, "22:" + use,
		}},
		{"consistent", consistent, []string{
			"4:" + call, "8:" + call, "15:PROTECTED_CALL_FROM_PUBLIC_INLINE_ERROR",
			"19:" + hidden, "20:" + hidden, "22:" + hidden,
		}},
		{"both", consistent.With(langfeat.ErrorAboutDataClassCopyVisibilityChange, true), []string{
			"4:" + call, "8:" + call, "12:" + inline, "15:PROTECTED_CALL_FROM_PUBLIC_INLINE_ERROR",
			"19:" + hidden, "20:" + hidden, "21:" + use, "22:" + hidden,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := slices.Sorted(slices.Values(tc.want))
			if got := checkErrorNamesWith(t, src, Options{Features: tc.features}); strings.Join(got, " ") != strings.Join(want, " ") {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}
