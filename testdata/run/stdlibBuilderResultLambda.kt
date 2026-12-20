// A lambda that a lambda argument returns, whose receiver has the call's
// variable, infers it from its body, as K2's builder inference does.
fun <R> b(f: (Int) -> (MutableList<R>.() -> Unit)): List<R> {
    val m = mutableListOf<R>()
    f(5)(m)
    return m
}

fun <T, R> Iterable<T>.d(f: (T) -> (MutableList<R>.() -> Unit)): List<R> {
    val m = mutableListOf<R>()
    for (x in this) f(x)(m)
    return m
}

fun <R> c(f: () -> (MutableList<R>.() -> Unit)): List<R> {
    val m = mutableListOf<R>()
    f()(m)
    return m
}

fun main() {
    val e = b { v -> { add(v * 2) } }
    val a = listOf(1, 2).d { { add("s$it") } }
    val h = c { { add(1L); add(2L) } }
    println(e.first() + 1)
    println(a.joinToString())
    println(h.sum())
}
