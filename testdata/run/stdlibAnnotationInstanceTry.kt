// Annotation instances whose arguments have a try, in place, in an inlined
// lambda or in a library's inlined body, or suspend: they are evaluated
// before the instance is created.

import kotlin.coroutines.*

annotation class Named(val x: Int, val s: String = "d", val xs: IntArray = [1])
annotation class Outer(val n: Named, val k: Int)

fun parse(s: String): Int = s.toInt()

suspend fun two(): Int = suspendCoroutine { it.resume(2) }

fun main() {
    println(Named(try { parse("z") } catch (e: NumberFormatException) { 3 }).x)
    val n = Named(1, try { "t" } finally { println("finally") }, intArrayOf(try { parse("4") } catch (e: Exception) { 0 }))
    println("${n.x} ${n.s} ${n.xs[0]}")
    println(Named(runCatching { parse("q") }.getOrDefault(5)).x)
    println(Named(listOf(1, 2).sumOf { try { parse("$it") } catch (e: Exception) { 0 } }, synchronized(n) { "sync" }).s)
    println(Outer(Named(s = "s", x = try { 6 } finally {}), try { 7 } finally {}).run { n.x + k })
    val b: suspend () -> Unit = { println(Outer(Named(two(), "u"), two()).let { it.n.x + it.k }) }
    b.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() })
}
