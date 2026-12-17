package check

import (
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// TestStrayTailErrorNames checks code where kc reported errors kotlinc 2.5.0
// doesn't, or under another name, against kotlinc's errors.
func TestStrayTailErrorNames(t *testing.T) {
	csr := Options{Features: langfeat.Set(0).With(langfeat.ContextSensitiveResolutionUsingExpectedType, true)}
	for _, tc := range []struct {
		name, src string
		opts      Options
		want      []string
	}{
		// x!! of an x known to be null: the Nothing of x's declared
		// type, whose members resolve, after the statement as in it.
		{"not-null assertion of null", `
class A { fun m1() = true }
fun f1(x: A?) {
    if (x == null) {
        x!!.m1()
        x.m1()
    }
}
fun f2(x: A?) {
    if (x == null) {
        x!!
        x.m1()
    }
}
`, Options{}, nil},
		// A lambda's last statement after a jump is its result all the
		// same: run's R is an Int.
		{"lambda's last statement after a jump", `
fun a() = run { throw Exception(); 3 }
fun c(): String { val v: String = run { return ""; 3 }; return v }
fun d(): String { val v: String = run { throw Exception(); 3 }; return v }
fun h() { val v: String = run { while (true) {}; 3 } }
`, Options{}, []string{"3:RETURN_TYPE_MISMATCH", "4:RETURN_TYPE_MISMATCH", "5:RETURN_TYPE_MISMATCH"}},
		// A delegate that names a local class without a companion object
		// is the companion object of a class of the name further out. An
		// operator's receiver is still the local class, a qualifier, whose
		// operator is unresolved.
		{"delegate past a class without a companion", `
import kotlin.reflect.KProperty
class X {
    companion object {
        operator fun getValue(thisRef: Any?, property: KProperty<*>) = ""
    }
}
fun test() {
    class X(y: Int)
    val d by X
    X + ""
}
`, Options{}, []string{"11:UNRESOLVED_REFERENCE"}},
		// A private abstract member of a superclass is invisible to the
		// class, which can't implement it.
		{"private abstract member", `
abstract class AB {
    private abstract fun f()
}
class D : AB()
`, Options{}, []string{"3:INCOMPATIBLE_MODIFIERS", "3:INCOMPATIBLE_MODIFIERS", "5:INVISIBLE_ABSTRACT_MEMBER_FROM_SUPER_ERROR"}},
		// A class of a function type with context parameters is invoked
		// with the context's value.
		{"invoke of a context function type's subclass", `
class A
class Test1 : context(A) () -> Unit {
    override fun invoke(p1: A) {}
}
fun usage() {
    Test1()(A())
    with(A()) {
        Test1()()
    }
}
`, Options{}, []string{"3:SUPERTYPE_IS_EXTENSION_OR_CONTEXT_FUNCTION_TYPE"}},
		// @Target ambiguous with kotlin.annotation.Target is read as
		// that, whose arguments' names are the targets: TYPE.
		{"ambiguous @Target", `
abstract class Base {
    annotation class Target(val target: AnnotationTarget)
    enum class AnnotationTarget { TYPE }
}
class Derived : Base() {
    @Target(AnnotationTarget.TYPE)
    annotation class Ann
    fun foo(x: @Ann String) {}
}
`, Options{}, []string{"7:AMBIGUOUS_ANNOTATION_ARGUMENT", "7:ARGUMENT_TYPE_MISMATCH", "7:COMPILER_REQUIRED_ANNOTATION_AMBIGUITY"}},
		// A local variable of an inferred type initialized with an enum
		// entry is no context-sensitive resolution ambiguity; one with a
		// declared type, initialized otherwise, or a parameter is.
		{"context-sensitive ambiguity of locals", `
enum class Sample { FIRST, SECOND }
fun mk() = Sample.SECOND
fun b(s: Sample) { val FIRST = Sample.SECOND; when (s) { FIRST -> 1; else -> 0 } }
fun c(s: Sample) { val FIRST: Sample = Sample.SECOND; when (s) { FIRST -> 1; else -> 0 } }
fun d(s: Sample) { val FIRST = mk(); when (s) { FIRST -> 1; else -> 0 } }
fun e(s: Sample) { var FIRST = Sample.SECOND; when (s) { FIRST -> 1; else -> 0 } }
fun f(s: Sample, FIRST: Sample) { when (s) { FIRST -> 1; else -> 0 } }
`, csr, []string{"5:CONTEXT_SENSITIVE_RESOLUTION_AMBIGUITY", "6:CONTEXT_SENSITIVE_RESOLUTION_AMBIGUITY", "8:CONTEXT_SENSITIVE_RESOLUTION_AMBIGUITY"}},
		// A var of a function type assigned a callable reference is
		// smart cast to the reference's type: its invoke returns a String.
		{"callable reference assigned", `
fun baz(options: String = ""): String = ""
fun bar(normalizeNames: Boolean = false): String = ""
fun bar2(): String = ""
val cs: CharSequence = ""
fun expectString(x: String) {}
fun foo(c: Boolean) {
    var d1: () -> CharSequence = { cs }
    d1 = ::bar2
    expectString(d1.invoke())
    var d2: () -> CharSequence = { cs }
    d2 = ::baz
    expectString(d2.invoke())
    var d4: () -> CharSequence = { cs }
    d4 = if (c) ::baz else ::bar
    expectString(d4.invoke())
}
`, Options{}, nil},
		// A branch whose call is inferred Nothing jumps: s isn't null
		// after the if, an argument's too, but not after one that a
		// lambda argument may change.
		{"branches inferred Nothing", `
fun <K> id(it: K) = it
fun <K> id2(it: K, f: () -> Unit) = it
fun <E> sc2(arg: E?): E = TODO()
fun fail(): Nothing = TODO()
fun t1(s: String?) {
    id(if (s != null) "" else fail())
    s.length
}
fun t2(s0: String?) {
    var s = s0
    id2(if (s != null) "" else fail()) { s = null }
    s.length
}
fun t3(s: String?) {
    if (s == null) sc2(null)
    s.length
}
`, Options{}, []string{"13:SMARTCAST_IMPOSSIBLE"}},
		// A reference to a function overloaded by context parameters is
		// to the one whose context arguments are there.
		{"reference to a context overload", `
fun baz() {}
context(s: String)
fun baz() {}
fun test() {
    ::baz
    val f: () -> Unit = ::baz
}
`, Options{}, nil},
		// A function without its context arguments gives way to a
		// property of the name invoked.
		{"property invoked past a function without its context", `
class A
class RA
class RB
context(a: A)
fun foo3(): RA = RA()
val foo3: () -> RB
    get() = { RB() }
fun usage2() {
    val t3: RB = foo3()
}
context(a: A)
fun usage() {
    val t3: RA = foo3()
}
`, Options{}, nil},
		// A property of a built-in type is invoked by an extension
		// invoke, which reads it before it is initialized only through
		// its receiver.
		{"extension invoke of a built-in type", `
fun foo(): Int = 0
object Explicit {
    operator fun Any.invoke(): String = "Fail"
    val foo: String = foo()
}
object E2 {
    operator fun Any.invoke(): String = "Fail"
    val foo: Int = 1
    fun t(): String = foo()
}
object O {
    operator fun Any.invoke(): String = "Fail"
    val a: Int = a + 1
    val f: () -> String = f()
}
`, Options{}, []string{"14:UNINITIALIZED_VARIABLE", "15:INITIALIZER_TYPE_MISMATCH", "15:UNINITIALIZED_VARIABLE"}},
		// lateinit on a destructuring declaration's entry is let be, as
		// kotlinc does.
		{"lateinit destructuring entries", `
data class Person(val fullName: String, val age: Int)
fun d(person: Person) {
    var (a, lateinit b) = person
    val (lateinit c, d) = person
}
`, Options{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkErrorNamesWith(t, tc.src, tc.opts); strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}
