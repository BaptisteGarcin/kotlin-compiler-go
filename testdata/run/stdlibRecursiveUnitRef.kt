// A reference to the function whose return type is being inferred, where
// the expected function type returns Unit: as K2 coerces the reference's
// result to Unit, the return type isn't needed.

var visited = 0

fun f(vararg xs: Int) = xs.also { visited += it.size }.map { it - 1 }.filter { it >= 0 }.forEach(::f)

fun walk(depth: Int) = if (depth > 0) listOf(depth - 1).forEach(::walk) else visited++

fun take(g: (Int) -> Unit) = g(0)

fun q(x: Int) = if (x > 0) Unit else take(::q)

class C {
    var count = 0
    fun m(x: Int) = listOf(x).forEach { if (it > 0) { count++; listOf(it - 1).forEach(::m) } }
    fun n(xs: List<Int>) = xs.forEach(this::n1)
    fun n1(x: Int) = run { count += x }
}

fun main() {
    f(1, 2, 3)
    println(visited)
    walk(3)
    println(visited)
    val c = C()
    c.m(3)
    println(c.count)
    c.n(listOf(10, 20))
    println(c.count)
    println(f() == Unit)
}
