// Lambdas created with invokedynamic, of their own types, called through
// their interfaces: with primitives, nulls, generics, value classes and
// the null checks of their parameters.

@JvmInline value class W(val x: Int)
class Host(val k: Long) {
    fun cap(n: Int): (Int) -> Long = { it + n + k }
    fun order(s: String): () -> String = { s + k + this }
    fun unit(): (String) -> Unit = { println(it + k) }
    fun nul(): (String?) -> Int? = { it?.length }
    fun <T> gen(t: T): (T) -> T = { t }
    fun vc(): (W) -> Int = { it.x }
    fun str(): (String, String) -> Int = { a, b -> a.compareTo(b) }
}
object Obj { val y = 2; fun g(): () -> Int = { y } }
fun cmp(): Comparator<String> = Comparator { a, b -> a.length - b.length }
fun interface IntOp { fun op(i: Int): Int }
fun fi(): IntOp = IntOp { it * 2 }
fun main() {
    val h = Host(100L)
    println(h.cap(1)(2)); println(h.order("s")().take(4)); h.unit()("u"); println(h.nul()(null)); println(h.nul()("abc"))
    println(h.gen("g")("x")); println(h.vc()(W(7))); println(h.str()("a", "b")); println(Obj.g()())
    println(listOf("ccc", "a", "bb").sortedWith(cmp())); println(fi().op(21))
    val f: (Int, Long, Double, Char, Boolean) -> String = { i, l, d, c, b -> "$i$l$d$c$b" }
    println(f(1, 2L, 3.0, 'c', true))
    val anyF: (Any?) -> Any? = { it }
    println(anyF(null))
    try { (h.unit() as (Any?) -> Unit)(null) } catch (e: NullPointerException) { println("npe " + e.message) }
}
