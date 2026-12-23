import lib.*
import kotlin.coroutines.*

fun a(): Int { guarded { return 1 } }
fun b(x: Boolean): Int { thrower(x) { return 2 } }
fun c(n: Int): Int { switcher(n) { return n } }
fun d(n: String): Int { strings(n) { return 3 } }
fun e(x: Boolean): String { value(x) { return "e" } }
fun f(n: Int): Long { looped(n) { return 4L } }
fun g(): Int { nested { return 5 } }
fun h(r: Res): Int { inFinally(r) { return 6 } }
fun i(x: Boolean): Int { caught { if (x) return 7; throw IllegalStateException() }; return 8 }
fun j() { for (i in 0..3) { guarded { if (i == 1) continue; if (i == 2) break; log(i) } } }
fun k(): Int { forward { return 9 }; return 0 }
fun l(x: Boolean): Int { forwardInFinally({ if (x) return 10 }) { return 11 }; return 0 }
fun m(): Int = twice { return 12 }
fun n(): Int { withDefault { return 13 } }
fun o(b: Box): Int { b.locked { return it }; return 0 }
fun p(x: Boolean): Long = long { if (x) return 14L; 15L }
suspend fun q(x: Boolean): Int { suspending { if (x) return 16 }; return 17 }
fun r(): Int { unit { try { return 18 } finally { log("mine") } }; return 0 }
fun s(): Int { nested { guarded { inFinally(Res("s")) { return 19 } } } }

fun main() {
    println(a()); println(b(false)); println(try { b(true) } catch (e: IllegalStateException) { "bad" })
    for (n in listOf(0, 1, 2, 3, 1000)) println(c(n))
    println(d("a")); println(d("z"))
    println(e(true)); println(e(false))
    println(f(0)); println(f(5))
    println(g()); println(h(Res("x"))); println(h(Res("y")))
    println(i(true)); println(i(false))
    j()
    println(k()); println(l(true)); println(l(false)); println(m()); println(n())
    val b = Box(0); println(o(b)); println(b.n)
    println(p(true)); println(p(false))
    val c: suspend () -> Unit = { println(q(true)); println(q(false)) }
    c.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() })
    println(r()); println(s())
    println(value(true) { 1 } + switcher(2) { 2 } + nested { 3 } + inFinally(Res("z")) { 4 })
}
