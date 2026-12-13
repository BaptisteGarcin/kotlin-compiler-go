package check

import (
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// TestGapErrorNames checks code from the diagnostics conformance gaps,
// where kc reported errors kotlinc 2.5.0 doesn't, or under another name,
// or missed one, against kotlinc's errors.
func TestGapErrorNames(t *testing.T) {
	cl := Options{Features: langfeat.Set(0).With(langfeat.CollectionLiterals, true)}
	for _, tc := range []struct {
		name, src string
		opts      Options
		want      []string
	}{
		// A cast in a collection literal passed to overloads smart casts
		// the arguments after it, as kotlinc's data flow follows the
		// code's order.
		{"cast in a collection literal argument", `
fun <T> foo(s: Set<T>, x: Int) { }
fun <T> foo(s: Sequence<T>, x: String) { }
fun <T> bar(t: T, x: Int) { }
fun <T> bar(t: T, x: String) { }
fun test(x: Any, y: Any) {
    foo([x as String], x)
    bar([y as String], y)
}
`, cl, nil},
		// After an assignment of a value that doesn't fit, a var is the
		// intersection of its type and the value's, as in K2: its
		// members and the built-in operators of either resolve.
		{"var after a mismatched assignment", `
fun f() {
    var x: Int? = 1
    x = "a"
    x.length
    x.inc()
    x..2
    x in 1..2
    x === "1"
}
`, Options{}, []string{"4:ASSIGNMENT_TYPE_MISMATCH", "9:FORBIDDEN_IDENTITY_EQUALS"}},
		// x += 1 of an x known to be null is x = x + 1, null's
		// String?.plus, a String that x: Int? doesn't take.
		{"+= on a var known to be null", `
fun f() {
    var x: Int? = 1
    x = null
    x += 1
    x..2
}
`, Options{}, []string{"5:ASSIGNMENT_TYPE_MISMATCH"}},
		// x.f() of a function value whose receiver type is unresolved
		// is invoked without more errors.
		{"invoke of a function type with an unresolved receiver", `
class Bar
fun zbar(body: Unresolved.() -> Unit) = Bar().body()
`, Options{}, []string{"3:UNRESOLVED_REFERENCE"}},
		// The arguments of a call with no candidate are resolved each
		// without an expected type, as in K2: a lambda's parameter
		// without a type, a reference to a generic function and an
		// unresolved one are reported.
		{"arguments of unresolved calls", `
fun <T> consume(it: T) {}
class C
fun f(c: C) {
    undefined({ x -> }, ::consume, ::nonexistent)
    c.nope({ x -> })
    nope.x.y(::consume)
}
`, Options{}, []string{"5:CANNOT_INFER_PARAMETER_TYPE", "5:CANNOT_INFER_VALUE_PARAMETER_TYPE", "5:UNRESOLVED_REFERENCE", "5:UNRESOLVED_REFERENCE",
			"6:CANNOT_INFER_VALUE_PARAMETER_TYPE", "6:UNRESOLVED_REFERENCE", "7:CANNOT_INFER_PARAMETER_TYPE", "7:UNRESOLVED_REFERENCE"}},
		// A generic call's argument whose K? can't be the type that
		// isn't null its parameter has there: K isn't inferred, and the
		// argument doesn't fit, as K2's error type stays nullable.
		{"uninferred nullable variable in an argument", `
class A<T1, T2>
class V<R> {
    fun foo2(x: A<String?, R & Any>) {}
    fun foo4(x: Array<out R & Any>) {}
}
fun <K> g(): A<String?, K?> = null!!
fun <K> arr(): Array<K?> = null!!
fun <R> f(vp: V<R>) {
    vp.foo2(g())
    vp.foo4(arr())
}
`, Options{}, []string{"10:ARGUMENT_TYPE_MISMATCH", "10:CANNOT_INFER_PARAMETER_TYPE", "11:ARGUMENT_TYPE_MISMATCH", "11:CANNOT_INFER_PARAMETER_TYPE"}},
		// A public declaration's inferred type that is a local class is
		// its first supertype that isn't local, as in K2; a private one,
		// or one of a class in an object expression, keeps it.
		{"local class types approximated in public declarations", `
open class Base
fun <T> run(f: () -> T): T = f()
fun f() = run { class L : Base() { val x = 1 }; L() }
fun g() = f().x
private fun p() = run { class L2 : Base() { val y = 1 }; L2() }
fun q() = p().y
fun r() = object {
    inner class D { fun m() = run { class L3 : Base() { val z = 1 }; L3() } }
    fun s() = D().m().z
}
`, Options{}, []string{"5:UNRESOLVED_REFERENCE"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkErrorNamesWith(t, tc.src, tc.opts); strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}
