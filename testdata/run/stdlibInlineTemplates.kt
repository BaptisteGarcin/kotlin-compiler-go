// Lambdas passed to library inline functions that keep them in objects of
// their own classes, templates (thenBy's comparator, sortedBy's, Iterable's):
// kotlinc regenerates the class for each call, Caller$f$$inlined$name$N,
// with the lambda inlined into its methods, which then read the lambda's
// captures (shared vars, the caller's this) from fields of their own.

class P(val name: String, val age: Int)

class Sorter(val bias: Int) {
    fun sort(ps: List<P>, k: Int): List<String> =
        ps.sortedWith(compareBy<P> { it.age % k }.thenBy { it.name.length + bias }).map { it.name }

    fun descending(ps: List<P>): List<String> =
        ps.sortedWith(compareByDescending<P> { it.age }.thenByDescending { it.name }).map { it.name }
}

@JvmInline
value class Key(val k: Int) {
    // Where this is a value class's value, the lambda stays an object.
    fun sort(xs: List<Int>): List<Int> = xs.sortedBy { (it * k) % 7 }
}

// A public inline function's method keeps the lambda an object, which
// kotlinc's inliner copies into callers in other modules.
inline fun <T> byLength(xs: List<T>, crossinline name: (T) -> String): List<T> = xs.sortedBy { name(it).length }

// A labeled return from the inlined selector, and a lambda in it.
fun labeled(xs: List<String>): List<String> =
    xs.sortedBy {
        if (it.isEmpty()) return@sortedBy -1
        it.map { c -> c.code }.sum()
    }

fun main() {
    val ps = listOf(P("bob", 3), P("al", 3), P("cy", 1), P("dee", 2))
    var calls = 0
    println(ps.sortedBy { calls++; it.name }.map { it.name } + (calls > 0))
    println(Sorter(1).sort(ps, 2))
    println(Sorter(0).descending(ps))
    println(ps.sortedWith(compareBy<P> { it.age }.thenComparator { a, b -> b.name.compareTo(a.name) }).map { it.name })
    val words = listOf("apple", "avocado", "banana", "blueberry", "cherry")
    val first = 0
    println(words.groupingBy { it[first] }.eachCount())
    println(ps.sortedByDescending { it.age }.map { it.name })
    val sorted = ps.sortedBy { it.age }
    println(sorted.binarySearchBy(2) { it.age })
    val m = ps.toMutableList()
    var swaps = 0
    m.sortBy { swaps++; -it.age }
    println(m.map { it.name })
    m.sortByDescending { it.name }
    println(m.map { it.name })
    val n = 3
    val it3 = Iterable { (1..n).iterator() }
    println(it3.toList() + it3.toList())
    println(Sequence { listOf("x", "y").iterator() }.toList())
    println(Key(3).sort(listOf(1, 2, 3, 4, 5)))
    println(byLength(listOf("ccc", "a", "bb")) { it })
    println(labeled(listOf("b", "", "a")))
    // A call in a lambda, and in a loop: each its own copy.
    val sorters = (1..2).map { k -> { xs: List<P> -> xs.sortedBy { it.age * k + it.name.length } } }
    println(sorters.map { s -> s(ps).map { it.name } })
    for (k in 1..2) {
        println(ps.sortedBy { it.name.length * k - it.age }.map { it.name })
    }
}
