import lib.*
import lib.Owner.*

// The built-in classes come before the program's classes that a star
// import brings, as before Java's: the types List and Function are
// Kotlin's. A call, a constructor reference or a value that the built-in
// class doesn't take goes on to the star-imported one.

fun size(l: List<String>) = l.size

fun call(f: Function<Int>) = f is Function0<*>

fun sizes(s: Set<Int>, a: Array<Int>, b: IntArray) = s.size + a.size + b.size

fun <T : Comparable<T>> larger(a: T, b: T) = if (a > b) a else b

fun first(i: Iterable<Int>) = i.iterator().let { it: Iterator<Int> -> it.next() }

fun caught() = try {
    throw IllegalStateException("caught")
} catch (e: Throwable) {
    e.message
}

fun nested(n: Cloneable.Nested) = n.i

fun pair(p: Pair) = p.i

class Version(val n: Int) : Comparable<Version> {
    override fun compareTo(other: Version) = n - other.n
}

fun <T> show(x: T) = println(x)

fun main() {
    show(size(listOf("x")))
    show(call { 1 })
    show(sizes(setOf(1), arrayOf(1, 2), intArrayOf(1, 2, 3)))
    show(larger(Version(1), Version(2)).n)
    show(first(listOf(7)))
    show(caught())
    show(nested(lib.Cloneable.Nested(4)))
    show(pair(Pair(5)))
    show(listOf(1) is List<*>)
    show(List::class == kotlin.collections.List::class)

    show(List("a"))
    show(List(3) { it })
    show(List)
    show(Function<String, Int>("b"))
    show(Any(1))
    show(Any()::class == kotlin.Any::class)
    show(Throwable(2))
    show(Throwable("t").message)
    show(IntArray("c"))
    show(IntArray(2).size)
    show(Array("d"))
    show(Array(2) { it }.size)
    show(Comparable { 3 }.f())
    show(Iterator("e"))
    show(Iterable("f").append("g"))
    show(Set("h"))

    val list: (String) -> lib.List = ::List
    show(list("i"))
    val any: (Int) -> lib.Any = ::Any
    show(any(4))
    val builtinAny: () -> kotlin.Any = ::Any
    show(builtinAny()::class == kotlin.Any::class)
    val throwable: (Int) -> lib.Throwable = ::Throwable
    show(throwable(5))
    val message: (String) -> kotlin.Throwable = ::Throwable
    show(message("j").message)
}
