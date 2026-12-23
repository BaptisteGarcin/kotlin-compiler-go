import lib.*
import kotlin.coroutines.*

class User {
    private val p = 5
    fun a() = seq<Int>(listOf(1, p, "s")).toList()
    fun b() = cross<Int> { "$it$p" }.n()
}

fun main() {
    val o = seq<Int>(listOf(1))
    println(o.javaClass.name + " " + o.iterator().javaClass.name)
    println(seq<String>(listOf(1, "a", null, "b")).toList()); println(seq<Int>(listOf(1, "a", 2)).toList())
    println(plain<Int>().n()); println(deep<String>("x").n()); println(deep<Int>("y").n())
    println(inherits<Int>("s").b()); println(inherits<String>("s").b())
    println(cross<String> { it + "!" }.n()); println(cross<Int> { "${it + 1}" }.n())
    val c: suspend () -> Unit = { println(suspending<Double>().s()) }
    c.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() })
    println(5.member<Int>().n()); println("s".member<Int>().n())
    println(through<Long>().n()); println(outer<Int, Char>().n())
    println(value<User> { println("f") }.n())
    println(User().a()); println(User().b())
    println(listOf(1, 2).map { seq<Int>(listOf(it, "a")).first() })
    println(o.javaClass != seq<Int>(listOf(1)).javaClass)
}
