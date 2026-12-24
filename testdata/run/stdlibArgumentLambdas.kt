// The lambdas that are the branches of an if or a when passed to a call
// take their parameters' types from the call's parameter, as K2's
// postponed arguments, and give their results' types to its variables.

fun <T, R> with2(t: T, f: T.() -> R): R = t.f()
fun <T, R> indexed(t: T, f: (Int, T) -> R): R = f(1, t)
fun <T, R> opt(t: T, f: ((T) -> R)?): R? = f?.invoke(t)
fun <T> one(t: T): T = t
fun over(s: String, f: (Char) -> Boolean) = "string ${s.count(f)}"
fun over(n: Int, f: (Int) -> Boolean) = "int ${f(n)}"
fun interface Step<A, B> { fun go(a: A): B }
fun <A, B> step(a: A, s: Step<A, B>): B = s.go(a)
fun act(r: Runnable) = r.run()
class Box<T>(val v: T) {
    fun <R> map(f: (T) -> R): Box<R> = Box(f(v))
}

fun main() {
    val words = listOf("apple", "fig", "banana")
    for (b in listOf(true, false)) {
        println(words.map(if (b) { { it.length } } else { { s -> s.first().code } }).sum())
        println(words.filter(if (b) { s -> s.length > 3 } else { s -> s.contains('g') }))
        println(words.sortedBy(if (b) { { it.length } } else { { -it.length } }))
        println(words.map(if (b) { { it.length } } else { { "x$it" } }).joinToString())
        println(words.fold(0, if (b) { a, x -> a + x.length } else { a, x -> a - x.length }) + 1)
        println(with2("abc", if (b) { { length } } else { { this.length * 2 } }) + 1)
        println(indexed("abc", if (b) { i, s -> s.length + i } else { _, s -> s.length }) + 1)
        println(opt("abc", if (b) { { it.length } } else null)?.plus(1))
        println(Box("abc").map(if (b) { { it.length } } else { { 0 } }).v + 1)
        println(over("abca", if (b) { { it == 'a' } } else { { it > 'a' } }))
        println("abc".filter(if (b) { { it > 'a' } } else { { true } }))
        val fs: List<(Int) -> Int> = listOf(if (b) { { it + 1 } } else { { it } }, { x -> x * 2 })
        println(fs.map { it(10) })
        val n: String? = if (b) "four" else null
        println(words.map(if (n != null) { { it.length + n.length } } else { { it.length } }))
        println(mapOf("a" to 1).map(if (b) { { it.value } } else { { (k, v) -> k.length + v } }))
        println(step("abc", if (b) { { it.length } } else { { 0 } }) + 1)
        println(words.sortedWith(if (b) { x, y -> x.length - y.length } else { x, y -> y.length - x.length }))
        println(words.stream().map(if (b) { { it.length } } else { { 1 } }).reduce(0) { x, y -> x + y })
        act(if (b) { { println("run") } } else { { println("don't") } })
        println(one(if (b) { { 1 } } else { { 2 } })())
    }
    for (k in 0..3) {
        println(words.map(when (k) { 0 -> { s -> s.length }; 1 -> String::length; 2 -> { { it.hashCode() % 7 } }; else -> { { 3 } } }).sum())
        println(words.map(if (k == 0) { { it.length } } else if (k == 1) { { it.length * 2 } } else { { s -> s.length * 3 } }).sum())
    }
}
