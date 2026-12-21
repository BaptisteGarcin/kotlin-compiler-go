package check

import (
	"cmp"
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// escapingSrc's ESCAPING_CAPTURED_VARIABLE warnings, as kotlinc 2.5.0
// reports them with -XXLanguage:+ReportEscapingCapturedVariable and
// -Wextra, are on the lines of escapingWant.
const escapingSrc = `
import java.util.concurrent.Executor
fun use(a: Any?) {}
fun loops(e: Executor, n: Int) {
    var i = 0
    while (i < n) {
        e.execute { use(i) }
        i++
    }
    var j = 0
    for (k in 0..n) {
        j = k
        e.execute { use(j) }
    }
    var b = 0
    if (n > 0) { e.execute { use(b) } } else { b = 1 }
    var t = 0
    try { e.execute { use(t) } } catch (x: Exception) { t = 2 } finally { }
    var w = 0
    when (n) { 1 -> e.execute { use(w) }; 2 -> w = 3; else -> {} }
    var o = 0
    val obj = object { fun f() { e.execute { use(o) } } }
    o = 1
    var f: () -> Unit = {}
    e.execute { f() }
    f = {}
    var lf = 0
    fun g() { lf = 1 }
    e.execute { use(lf) }
    var named = 0
    e.execute({ use(named) })
    named = 2
    var later = 0
    e.execute { use(later) }
    val r = Runnable { later = 4 }
    var pre = 0
    e.execute { e.execute { pre = 1 }; use(pre) }
    var unused = 0
    e.execute(Runnable { use(unused) })
    unused = 1
    var before = 0
    before = 1
    e.execute { use(before) }
    var own = 0
    e.execute { own = 1; use(own) }
    val v = 0
    e.execute { use(v) }
}
class Runner { fun run(f: () -> Unit) = f() }
fun custom(r: Runner) {
    var x = 0
    r.run { use(x) }
    x = 1
}
`

var escapingWant = []string{"7", "13", "18", "22", "25", "29", "31", "34", "37"}

// escapingLines returns the lines of src's ESCAPING_CAPTURED_VARIABLE
// warnings with options opts.
func escapingLines(t *testing.T, opts Options) []string {
	t.Helper()
	var lines []string
	for _, w := range checkWarningsWith(t, escapingSrc, opts) {
		if l, ok := strings.CutSuffix(w, ":ESCAPING_CAPTURED_VARIABLE"); ok {
			lines = append(lines, l)
		}
	}
	// By line number: checkWarningsWith sorts them as strings.
	slices.SortFunc(lines, func(a, b string) int { return cmp.Or(len(a)-len(b), strings.Compare(a, b)) })
	return slices.Compact(lines)
}

// TestEscapingCapturedVariable checks ESCAPING_CAPTURED_VARIABLE against
// kotlinc's, and that it needs ReportEscapingCapturedVariable and
// -Wextra, and follows -Xescaping-functions.
func TestEscapingCapturedVariable(t *testing.T) {
	on := langfeat.Set(0).With(langfeat.ReportEscapingCapturedVariable, true)
	if got := escapingLines(t, Options{Warnings: true, ExtraWarnings: true, Features: on}); !slices.Equal(got, escapingWant) {
		t.Errorf("got %v, want %v", got, escapingWant)
	}
	if got := escapingLines(t, Options{Warnings: true, ExtraWarnings: true}); len(got) != 0 {
		t.Errorf("without the feature: got %v, want none", got)
	}
	if got := escapingLines(t, Options{Warnings: true, Features: on}); len(got) != 0 {
		t.Errorf("without -Wextra: got %v, want none", got)
	}
	opts := Options{Warnings: true, ExtraWarnings: true, Features: on, EscapingFunctions: []string{"-java.util.concurrent.Executor.execute", "+Runner.run"}}
	if got, want := escapingLines(t, opts), []string{"52"}; !slices.Equal(got, want) {
		t.Errorf("with -Xescaping-functions: got %v, want %v", got, want)
	}
}
