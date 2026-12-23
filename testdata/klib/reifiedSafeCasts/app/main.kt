import lib.*
import kotlin.coroutines.*

fun main() {
    println(obj<Int>("s").n()); println(obj<Int>(1).n()); println(obj<String?>(null).n())
    println(obj<Array<String>>(arrayOf(1)).n()); println(obj<Array<String>>(arrayOf("a")).n() != null)
    println(lam<Int>("s")()); println(lam<Int>(2)())
    println(two<Int, String>("s").n()); println(two<Int, String>(1).n()); println(two<Any, CharSequence>("s").n())
    println(through<Long>(1L).n()); println(through<Long>(1).n())
    val c: suspend () -> Unit = { println(susp<Int>("s") { 5 }.s()); println(susp<String>("s") { 5 }.s()) }
    c.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() })
}
