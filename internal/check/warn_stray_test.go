package check

import (
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// Warnings kotlinc doesn't report, beside an error on the same element or
// in code it compiles, from the diagnostics tests that kc reported them
// in (bench/results/diagnostics.md).
func TestWarningsKotlincDoesntReport(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"@DeprecatedSinceKotlin without versions", `package kotlin
@Deprecated("")
@DeprecatedSinceKotlin
fun foo() {}
fun test() { foo() }
`, []string{"3:error"}},
		{"an unresolved class literal", `
fun f() {
    Kek::class
    String::class
}
`, []string{"3:error", "4:UNUSED_EXPRESSION"}},
		{"projections of a typealias's arguments on a class literal's left side", `
class UpperBoundOutIn<out A, in T : A>
typealias UB<A, T> = UpperBoundOutIn<A, T>
fun f() {
    val a = UB<in Int, in Long>::class
    val b = UB<out Int, out Long>::class
    val c = UB<in Int, out Long>::class
    val x: UB<out Number, in Long>? = null
}
`, []string{"5:error", "6:error", "7:error", "8:REDUNDANT_PROJECTION", "8:REDUNDANT_PROJECTION"}},
		{"type arguments of a super qualifier that isn't a supertype", `
interface G<T> { fun foo() {} }
class CG : G<Int> {
    fun test() {
        super<G<Int>>.foo()
        super<G<E>>.foo()
    }
}
`, []string{"5:TYPE_ARGUMENTS_REDUNDANT_IN_SUPER_QUALIFIER", "6:error"}},
		{"is checks after an erroneous bare type", `
fun foo(a: Any) {
    when (a) {
        is Map -> {}
        is Map<out Any?, Any?> -> {}
        is Map<*, *> -> {}
        is List<*> -> {}
        is List<*> -> {}
        else -> {}
    }
}
`, []string{"4:error", "8:DUPLICATE_BRANCH_CONDITION_IN_WHEN"}},
		{"a conversion of an inferred backing field of another type than its property's", `
val a: Int
    field = 3.14
    get() = field.toInt()
val b: Int
    field = 3
    get() = field.toInt()
`, []string{"2:error", "4:error", "6:REDUNDANT_EXPLICIT_BACKING_FIELD", "7:REDUNDANT_CALL_OF_CONVERSION_METHOD", "7:error"}},
		{"a cast to a type with an argument that doesn't resolve", `
class Box<T>
fun f(z: Any) {
    z as Box<List<Int>>
    z as Box<List<Foo>>
    z as Box<List<Int>>
}
`, []string{"4:UNCHECKED_CAST", "5:error", "6:USELESS_CAST"}},
		{"an empty intersection of a call reported as a mismatch", `
fun interface EventHandler<E : Event> { fun handle(event: E) }
open class Event
open class WrongMouseEvent
fun consumeWrongMouseEvent(event: WrongMouseEvent) {}
fun consumeEventHandler(handler: EventHandler<Event>) {}
fun test() {
    consumeEventHandler(EventHandler(::consumeWrongMouseEvent))
    val h = EventHandler(::consumeWrongMouseEvent)
}
`, []string{"8:error", "9:INFERRED_TYPE_VARIABLE_INTO_EMPTY_INTERSECTION_WARNING"}},
		{"an empty intersection of a call whose other type argument isn't inferred", `
class In<in K>()
fun <T, R : Comparable<R>, K> Iterable<T>.maxOf(selector: (T) -> R, vararg x: In<K>) {}
fun bar() {
    listOf(1, 2, 3).maxOf({ foo }, In<String>(), In<Int>())
    listOf(1, 2, 3).maxOf({ it }, In<String>(), In<Int>())
}
`, []string{"5:error", "5:error", "6:INFERRED_TYPE_VARIABLE_INTO_EMPTY_INTERSECTION_WARNING"}},
		{"an empty intersection of a vararg reference's array and a variable's upper bound", `
interface In<in U>
fun <T2> myMap2(v: In<T2>, x: (T2) -> Unit): T2 = TODO()
fun ofString(vararg args: String) {}
fun ofAny(vararg args: Any) {}
fun ofInt(vararg args: Int) {}
fun f(s: In<String>, a: In<Any>, i: In<Int>, as_: In<Array<String>>, ai: In<Array<Int>>, ia: In<IntArray>) {
    myMap2(s, ::ofString)
    myMap2(a, ::ofAny)
    myMap2(i, ::ofInt)
    myMap2(as_, ::ofString)
    myMap2(ai, ::ofInt)
    myMap2(ia, ::ofInt)
}
`, []string{"10:INFERRED_TYPE_VARIABLE_INTO_EMPTY_INTERSECTION_WARNING", "12:INFERRED_TYPE_VARIABLE_INTO_EMPTY_INTERSECTION_WARNING", "8:INFERRED_TYPE_VARIABLE_INTO_EMPTY_INTERSECTION_WARNING"}},
		{"a reflection call whose lambda's parameter isn't inferred", `
fun foo(action: (Int) -> Unit) {}
fun f() {
    ::foo.call({ x -> x })
    ::foo.call({ x: Int -> x })
}
`, []string{"4:error", "5:NO_REFLECTION_IN_CLASS_PATH"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkWarnings(t, tc.src); !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// TestCanBeValDestructuring checks that var (a, b) = e, whose variables
// share the var, can be val only if none of them is assigned, as
// kotlinc's CAN_BE_VAL judges it.
func TestCanBeValDestructuring(t *testing.T) {
	got := checkWarningsWith(t, `
fun f() {
    var (v1, v2) = Pair(1, "")
    print(v1); print(v2)
    var (v3, v4) = Pair(1, "")
    print(v3); print(v4)
    v4 = ""
    print(v4)
    var (v5, v6) = Pair(1, "")
    v5 = 2
    print(v5); print(v6)
    var [v7, v8] = Pair(1, "")
    print(v7); print(v8)
    var [v9, v10] = Pair(1, "")
    v10 = ""
    print(v9); print(v10)
}
`, Options{Warnings: true, ExtraWarnings: true, Features: langfeat.Set(0).With(langfeat.NameBasedDestructuring, true)})
	if want := []string{"12:CAN_BE_VAL", "3:CAN_BE_VAL"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestTailrecInCompanionBlock checks that a companion block's tailrec
// function, which has no receiver, calls itself in tail position as
// kotlinc judges it.
func TestTailrecInCompanionBlock(t *testing.T) {
	got := checkWarningsWith(t, `
class C {
    companion {
        tailrec fun f() { f() }
        tailrec fun g(n: Int): Int = if (n == 0) 0 else C.g(n - 1)
        tailrec fun h(n: Int): Int = 1 + h(n - 1)
    }
}
`, Options{Warnings: true, Features: langfeat.Set(0).With(langfeat.CompanionBlocks, true)})
	if want := []string{"6:NON_TAIL_RECURSIVE_CALL", "6:NO_TAIL_CALLS_FOUND"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestUselessCastInCollectionLiteral checks that a cast in a collection
// literal, which a call's candidates check again after the cast made its
// value a T, isn't useless, as kotlinc doesn't report it.
func TestUselessCastInCollectionLiteral(t *testing.T) {
	got := checkWarningsWith(t, `
fun foo(x: Any, y: List<String>) { }
fun foo(x: Any, y: Set<Char>) { }
fun test(z: Any, t: Any, c: Char) {
    foo([z as Char], [z])
    foo([if (true) t as Char else return], [t])
    foo([c as Char], [c])
}
`, Options{Warnings: true, Features: langfeat.Set(0).With(langfeat.CollectionLiterals, true)})
	if want := []string{"7:USELESS_CAST"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestSigStars checks which type arguments of a method's parameter its
// generic signature writes ?, that warnElems keeps forced flexible.
func TestSigStars(t *testing.T) {
	render := func(s *sigStar) string {
		var r func(s *sigStar) string
		r = func(s *sigStar) string {
			switch {
			case s == nil:
				return "."
			case s.star:
				return "*"
			}
			out := "C<"
			for _, a := range s.args {
				out += r(a)
			}
			return out + ">"
		}
		return r(s)
	}
	for _, tc := range []struct {
		sig  string
		j, n int
		want string
	}{
		{"(LA<**+Ljava/lang/Object;>;)V", 0, 1, "C<**.>"},
		{"<T:Ljava/lang/Object;>(ITT;LA<LB<*>;[I*>;)V", 2, 3, "C<C<*>.*>"},
		{"(LA<*>;)V", 0, 2, "."},
		{"(LOuter<*>.Inner<*>;)V", 0, 1, "."},
	} {
		if got := render(sigStars(tc.sig, tc.j, tc.n)); got != tc.want {
			t.Errorf("sigStars(%q, %d, %d) = %s, want %s", tc.sig, tc.j, tc.n, got, tc.want)
		}
	}
}

// TestCompanionExtensionShadowed checks that a companion extension,
// companion fun C.f(), is shadowed by a function of C's companion block,
// not by an instance member, as kotlinc reports it.
func TestCompanionExtensionShadowed(t *testing.T) {
	got := checkWarningsWith(t, `
class C {
    fun member() {}
    companion {
        fun static() {}
        private fun hidden() {}
        fun other(x: Int) {}
    }
}
companion fun C.member() {}
companion fun C.static() {}
companion fun C.hidden() {}
companion fun C.other(x: String) {}
`, Options{Warnings: true, Features: langfeat.Set(0).With(langfeat.CompanionBlocks, true).With(langfeat.CompanionExtensions, true)})
	if want := []string{"11:EXTENSION_SHADOWED_BY_MEMBER"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestWrongInvocationKindNeverReturns checks WRONG_INVOCATION_KIND of a
// function whose body never returns normally, as kotlinc counts no
// calls of the parameter then.
func TestWrongInvocationKindNeverReturns(t *testing.T) {
	got := checkWarnings(t, `@file:OptIn(kotlin.contracts.ExperimentalContracts::class)
import kotlin.contracts.*
inline fun <R> once(fn: () -> R): R {
    contract { callsInPlace(fn, InvocationKind.EXACTLY_ONCE) }
    TODO()
}
inline fun <R> atMost(fn: () -> R): R {
    contract { callsInPlace(fn, InvocationKind.AT_MOST_ONCE) }
    throw IllegalStateException()
}
inline fun <R> calledFirst(fn: () -> R): R {
    contract { callsInPlace(fn, InvocationKind.EXACTLY_ONCE) }
    val r = fn()
    throw IllegalStateException(r.toString())
}
`)
	if want := []string{"4:WRONG_INVOCATION_KIND"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestVarargNothingOfMismatchedLiteral checks that a literal whose
// elements don't fit the Nothing its expected type gives its operator
// of's variable is still a Nothing array, as K2 infers it from the
// expected type: ILLEGAL_TYPE_ARGUMENT_FOR_VARARG_PARAMETER_WARNING, as
// for an empty one.
func TestVarargNothingOfMismatchedLiteral(t *testing.T) {
	got := checkWarningsWith(t, `
class MyList<T> {
    companion object {
        operator fun <T> of(vararg vals: T): MyList<T> = MyList<T>()
    }
}
fun test() {
    val a: MyList<Nothing> = []
    val b: MyList<Nothing> = ["1", "2"]
    val c: MyList<String> = ["1", "2"]
}
`, Options{Warnings: true, Features: langfeat.Set(0).With(langfeat.CollectionLiterals, true)})
	got = slices.DeleteFunc(got, func(s string) bool { return strings.HasSuffix(s, ":error") })
	if want := []string{"8:ILLEGAL_TYPE_ARGUMENT_FOR_VARARG_PARAMETER_WARNING", "9:ILLEGAL_TYPE_ARGUMENT_FOR_VARARG_PARAMETER_WARNING"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestUselessCastOfUninferredReceiversCall checks a cast of a call on a
// receiver whose type parameter couldn't be inferred: K2 resolves plus
// to the built-in String?.plus, the error type fitting its receiver, so
// the cast to String is useless.
func TestUselessCastOfUninferredReceiversCall(t *testing.T) {
	got := checkWarningsWith(t, `
fun <T> foo2(): T = TODO()
val test = foo2().plus("") as String
`, Options{Warnings: true})
	if want := []string{"3:USELESS_CAST", "3:error"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
