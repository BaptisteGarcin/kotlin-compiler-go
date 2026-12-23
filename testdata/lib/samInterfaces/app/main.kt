import lib.*
import kotlin.coroutines.*

class Ticker(private var n: Long) {
    private fun tick() = ++n
    fun clock() = Clock { tick() + n }
    fun ref() = Clock(::tick)
    fun value(f: () -> Long) = Clock(f)
}
class X : One
fun interface Shorter : Comparator<String> { override fun compare(a: String, b: String): Int; fun min(a: String, b: String) = if (compare(a, b) < 0) a else b }

fun main() {
    println(use(Clock { 5 }))
    println(use { 6 })
    val c = Clock { 7 }
    println("${c.later(3)} ${c.name} ${c.hi("you")}")
    val t = Ticker(1)
    println("${t.clock().later(0)} ${t.ref().later(0)} ${t.value { 40 }.later(2)}")
    println(clock { 8 }.later(1))
    val m = Mapper<Int> { it * 3 }
    println("${m.twice(2)} ${with(m) { 5.mapped }}")
    val s: suspend () -> Unit = { val l = Loader { it.length }; println("${l.load("four")} ${l.hi("me")}") }
    s.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() })
    println(listOf("ccc", "a", "bb").sortedWith(ByLength { a, b -> a.length - b.length }))
    println("${steps(IntStep { it + 1 }, 1)} ${steps(TextStep { "$it!" }, "s")} ${steps(Inherited { it * 2 }, 4L)}")
    println("${X().x + 1} ${(X() as HasX).x}")
    println(Shorter { a, b -> a.length - b.length }.min("xx", "y"))
}
