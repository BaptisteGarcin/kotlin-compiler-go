package check

import (
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// TestCollectionLiteralShapeErrorNames checks, as kotlinc 2.5.0 reports
// them, the errors of collection literals whose class comes from what
// is around them: a builder's variable's declared bound, and the other
// branches of the ifs and whens they are branches of, at any depth.
func TestCollectionLiteralShapeErrorNames(t *testing.T) {
	cl := Options{Features: langfeat.Set(0).With(langfeat.CollectionLiterals, true)}
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"a builder's variable with a declared bound", `
interface Box<T> {
    var x: T
}
fun <Z : Set<Int>> buildBox(block: Box<Z>.() -> Unit): Box<Z> = TODO()
fun <Z : MutableCollection<Int>> buildBox2(block: Box<Z>.() -> Unit): Box<Z> = TODO()
fun test() {
    buildBox { x = [] }
    buildBox { x = ["!"] }
    buildBox { x = [42] }
    buildBox2 { x = [] }
    buildBox2 {
        x = mutableSetOf()
        x = []
    }
    buildBox2 {
        x = mutableSetOf()
        x = ["!"]
    }
}
`, []string{
			"11:CANNOT_INFER_PARAMETER_TYPE", "11:UNRESOLVED_COLLECTION_LITERAL",
			"18:ARGUMENT_TYPE_MISMATCH", "9:ARGUMENT_TYPE_MISMATCH",
		}},
		// A lambda's literal of a variable the outer call's expected
		// type fixes: its elements that don't fit, as K2's postponed
		// literal (inReturnPositions.kt).
		{"a lambda's literal whose variable the expected type fixes", `
class MyList<T> {
    companion object {
        operator fun <K> of(vararg k: K) = MyList<K>()
    }
}
fun <U> runLike(block: () -> MyList<U>) = block()
fun f(): MyList<String> = runLike { [1, "2"] }
`, []string{"8:ARGUMENT_TYPE_MISMATCH"}},
		{"a when's literal branch before the others", `
fun cond(): Boolean = true
fun test() {
    val a = when {
        cond() -> []
        else -> mutableSetOf<Int>()
    }
    val b = when {
        cond() -> []
        cond() -> setOf<Int>()
        else -> mutableSetOf<Int>()
    }
    val c: MutableSet<Int> = a
}
`, []string{"9:AMBIGUOUS_COLLECTION_LITERAL"}},
		{"nested ifs and whens of literals", `
fun cond(): Boolean = true
fun test() {
    when {
        cond() -> setOf<Int>()
        else -> when {
            cond() -> setOf<String>()
            else -> []
        }
    }
    when {
        cond() -> when {
            cond() -> setOf<Int>()
            else -> []
        }
        else -> mutableSetOf<Int>()
    }
    val x = if (cond()) (if (cond()) [] else setOf(1)) else mutableSetOf(2)
    val y = if (cond()) (if (cond()) [] else setOf(1)) else setOf(2)
}
`, []string{"14:AMBIGUOUS_COLLECTION_LITERAL", "18:AMBIGUOUS_COLLECTION_LITERAL"}},
		{"an if's literals passed to overloads", `
fun f(a: Set<Int>): Int = 1
fun f(a: String): String = ""
fun k(a: Set<Int>): Int = 1
fun k(a: Collection<Int>): String = ""
fun t(c: Boolean, s: Set<Int>) {
    f(if (c) [1] else [2])
    f(if (c) [] else [])
    f(if (c) [1] else s)
    f(if (c) [1] else 1)
    f(if (c) "" else [])
    val y: Int = k(if (c) [1] else [2])
    f(when { c -> [1]; else -> if (c) [] else [3] })
    [setOf(1)] + if (c) [[]] else [[4, 5, 6]]
    [1] + if (c) [] else []
}
`, []string{"10:NONE_APPLICABLE", "11:UNRESOLVED_COLLECTION_LITERAL", "13:OVERLOAD_RESOLUTION_AMBIGUITY", "14:OVERLOAD_RESOLUTION_AMBIGUITY",
			"15:CANNOT_INFER_PARAMETER_TYPE", "15:CANNOT_INFER_PARAMETER_TYPE", "7:OVERLOAD_RESOLUTION_AMBIGUITY",
			"8:CANNOT_INFER_PARAMETER_TYPE", "8:CANNOT_INFER_PARAMETER_TYPE"}},
		{"a lambda's literal among a generic call's arguments", `
fun <T> id(t: T): T = t
fun <X> select(vararg x: X): X = x[0]
class Generic<T>
fun <D> expectGeneric(d: Generic<D>) = Unit
fun test() {
    expectGeneric(run {
        ["!"]
    })
    val s: Set<Int> = select(run { [1] }, setOf<Int>())
    select(id(select(run { [] }, mutableSetOf<Int>())), setOf<Int>())
    val m: MutableSet<Int> = select(run { val q = 1; [q] }, mutableSetOf<Int>())
    val d: Generic<String> = run { ["!"] }
}
`, []string{"11:AMBIGUOUS_COLLECTION_LITERAL", "13:UNRESOLVED_COLLECTION_LITERAL", "7:CANNOT_INFER_PARAMETER_TYPE",
			"7:CANNOT_INFER_PARAMETER_TYPE", "8:UNRESOLVED_COLLECTION_LITERAL"}},
		{"a reference in a literal for a variable bounded by a function type", `
interface X
interface Y
object Z : X, Y
fun X.d(): Int = 0
fun Y.d(): Long = 0
fun X.e(): Int = 0
fun Y.e(): String = ""
fun <T : () -> Int> g(x: List<T>) { }
fun <T : () -> Int> f(x: List<T>) { }
@JvmName("fs") fun <T : () -> String> f(x: List<T>) { }
fun test() {
    g([Z::d])
    f([Z::d])
    f([Z::e])
}
`, []string{"15:CANNOT_INFER_PARAMETER_TYPE", "15:OVERLOAD_RESOLUTION_AMBIGUITY", "15:OVERLOAD_RESOLUTION_AMBIGUITY"}},
		// A spread literal is an array, which takes the vararg
		// parameter's class: arrayOf, whose elements give T.
		{"a literal spread for a generic vararg", `
fun <T> takeTs(vararg ts: T) { }
fun test() {
    takeTs(*["a", "b"])
    takeTs(1, *[2, 3])
    takeTs<String>(*[1])
}
`, []string{"6:ARGUMENT_TYPE_MISMATCH"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkErrorNamesWith(t, tc.src, cl); strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}
