package check

import (
	"slices"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// contextualRefOptions turns on references to declarations with context
// parameters (CallableReferencesToContextual).
var contextualRefOptions = Options{Features: langfeat.Set(0).With(langfeat.CallableReferencesToContextual, true)}

// TestCallableReferenceErrorNames checks, as kotlinc 2.5.0 names them,
// the errors of callable references whose right side no function takes
// with the left side's receiver: extensions of other receivers, a left
// side with the wrong number of type arguments, nested SAM interfaces,
// companion blocks' members passed for a function type with a
// receiver, and references to declarations with context parameters.
func TestCallableReferenceErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		opts      Options
		want      []string
	}{
		{"extensions of other receivers", `
class C<A> { companion object }
class G<A> { companion object }
class NG { companion object }
fun C.Companion.extFoo() { }
fun G.Companion.foo() { }
fun NG.Companion.foo() { }
fun test() {
    C<*>?::extFoo
    G<*>::foo
    C<*>::toString
}
`, Options{}, []string{"10:NONE_APPLICABLE", "9:UNRESOLVED_REFERENCE_WRONG_RECEIVER"}},
		{"a left side with the wrong number of type arguments", `
class G<A> { companion object { fun bar() { } } }
class NG { companion object { fun bar() { } } }
fun G.Companion.foo() { }
fun NG.Companion.foo() { }
fun test() {
    NG<Int>::foo
    G<Int, Int>::foo
    NG<Int>::bar
}
`, Options{}, []string{"7:NONE_APPLICABLE", "7:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "8:NONE_APPLICABLE", "8:WRONG_NUMBER_OF_TYPE_ARGUMENTS", "9:UNRESOLVED_REFERENCE", "9:WRONG_NUMBER_OF_TYPE_ARGUMENTS"}},
		{"a nested fun interface's constructor", `
class K<T> {
    fun interface I {
        fun foo()
    }
}
fun test() {
    val a = K.I::class
    val b = K<Any>::I
}
`, Options{}, nil},
		{"a companion block's members for a function type with a receiver", `
import kotlin.reflect.*
fun <T> accept(t: T) { }
class C {
    fun baz(x: Int) {}
    companion {
        fun foo() {}
        fun bar(s: String) = s
        val readonly = 1
    }
}
fun test() {
    accept<(C) -> Unit>(C::foo)
    accept<(C, String) -> String>(C::bar)
    accept<(C, Int) -> Unit>(C::baz)
    accept<(C) -> Int>(C::readonly)
    accept<KProperty1<C, Int>>(C::readonly)
    accept<() -> Unit>(C::foo)
    accept<(String) -> String>(C::bar)
    accept<KProperty0<Int>>(C::readonly)
}
`, companionOptions, []string{"13:INAPPLICABLE_CANDIDATE", "14:INAPPLICABLE_CANDIDATE", "16:INAPPLICABLE_CANDIDATE", "17:INAPPLICABLE_CANDIDATE"}},
		{"references to contextual declarations", `
class Logger
class Other
context(logger: Logger) fun info(s: String) { }
context(a: Logger) val p: Int get() = 1
context(b: Other) val p: Int get() = 2
context(a: Logger) val q: () -> Int get() = { 1 }
val q: context(Logger) () -> Int get() = { 2 }
fun <T> accept(t: T) { }
fun noLogger() {
    ::info
    ::p
}
context(logger: Logger)
fun withLogger() {
    val r: (String) -> Unit = ::info
    accept<context(Logger) (String) -> Unit>(::info)
    val s = ::p
    val qs = ::q
    val q1: () -> (() -> Int) = ::q
    val q2: () -> (context(Logger) () -> Int) = ::q
}
`, contextualRefOptions, []string{"11:NO_CONTEXT_ARGUMENT", "12:NONE_APPLICABLE", "17:INAPPLICABLE_CANDIDATE", "19:OVERLOAD_RESOLUTION_AMBIGUITY"}},
		// A named argument ::nope that names nothing: K2 doesn't report
		// a call whose candidates all take it, and prefers those that
		// don't, as their parameter has an argument already, whose
		// errors it reports (problems/kt53910.kt). Positional, it is
		// NONE_APPLICABLE.
		{"a named reference that names nothing", `
fun th(vararg args: Int, func: () -> Unit) {}
fun th(args: String, func: () -> Unit) {}
fun fo(args: Int, func: () -> Unit) {}
fun fo(args: String, func: () -> Unit) {}
fun g(args: Int, func: () -> Unit) {}
fun test() {
    th(1, func = ::nope)
    th(true, func = ::nope)
    th(1, 2, func = ::nope)
    fo(1, func = ::nope)
    g(true, func = ::nope)
    fo(1, ::nope)
}
`, Options{}, []string{"10:ARGUMENT_PASSED_TWICE", "10:ARGUMENT_TYPE_MISMATCH", "10:ARGUMENT_TYPE_MISMATCH", "10:UNRESOLVED_REFERENCE", "11:UNRESOLVED_REFERENCE", "12:ARGUMENT_TYPE_MISMATCH", "12:UNRESOLVED_REFERENCE", "13:NONE_APPLICABLE", "13:UNRESOLVED_REFERENCE", "8:UNRESOLVED_REFERENCE", "9:UNRESOLVED_REFERENCE"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := checkErrorNamesWith(t, tc.src, tc.opts)
			if !slices.Equal(got, tc.want) {
				t.Errorf("errors\n got %q\nwant %q", got, tc.want)
			}
		})
	}
}
