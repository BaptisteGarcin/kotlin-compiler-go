// Inline functions that call their lambda in a try with a finally block,
// which a jump out of the lambda, in another module, runs.
package lib

fun log(s: Any?) = println("  $s")
class Res(val name: String) { fun close() { log("close $name") } }

inline fun <T> guarded(f: () -> T): T = try { f() } finally { log("fin") }
inline fun <T> thrower(bad: Boolean, f: () -> T): T = try { f() } finally { log("t"); if (bad) throw IllegalStateException("bad") }
inline fun <T> switcher(n: Int, f: () -> T): T = try { f() } finally {
    when (n) { 1 -> log("one"); 2 -> log("two"); 3 -> log("three"); 1000 -> log("many"); else -> log("other") }
}
inline fun <T> strings(n: String, f: () -> T): T = try { f() } finally { when (n) { "a" -> log("A"); "b" -> log("B"); else -> log("?") } }
inline fun <T> value(b: Boolean, f: () -> T): T = try { f() } finally { log(if (b) "yes" else "no"); log(if (b) 1L else 2L) }
inline fun <T> looped(n: Int, f: () -> T): T = try { f() } finally { var i = 0; while (i < n) { if (i == 2) break; log(i++) } }
inline fun <T> nested(f: () -> T): T = try { try { f() } finally { log("in") } } finally { log("out") }
inline fun <T> inFinally(r: Res, f: () -> T): T = try { f() } finally {
    try { log("closing"); if (r.name == "x") throw IllegalStateException("x") } catch (e: IllegalStateException) { log("caught ${e.message}") } finally { r.close() }
}
inline fun <T> caught(f: () -> T): T? = try { f() } catch (e: IllegalStateException) { log("c"); null } finally { log("cf") }
inline fun forward(f: () -> Unit) = guarded(f)
inline fun forwardInFinally(g: () -> Unit, f: () -> Unit) { try { f() } finally { guarded(g) } }
inline fun <T> twice(f: () -> T): T = guarded { nested(f) }
inline fun <T> withDefault(tag: String = "d", f: () -> T): T = try { f() } finally { log(tag) }
inline fun unit(f: () -> Unit) { try { f() } finally { log("u") } }
inline fun long(f: () -> Long): Long = 1L + try { f() } finally { log("l") }
suspend inline fun <T> suspending(f: () -> T): T = try { pause(); f() } finally { log("s") }
suspend fun pause() {}
class Box(var n: Int) {
    inline fun <T> locked(f: (Int) -> T): T { n++; try { return f(n) } finally { n--; log("n $n") } }
}
