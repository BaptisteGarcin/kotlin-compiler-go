import kotlin.coroutines.*
fun <T> runBlocking(b: suspend () -> T): T { var r: Result<T>? = null; b.startCoroutine(Continuation(EmptyCoroutineContext) { r = it }); return r!!.getOrThrow() }
suspend fun getFalse() = false
suspend fun two(): Int = suspendCoroutine { it.resume(2) }
data class P(val name: String?, val n: Int, val u: UInt = 3u, val l: Long = 5L)
fun show(f: () -> Unit) { try { f(); println("no failure") } catch (e: Throwable) { println(e.message) } }
fun len(s: String?): Int { require(s != null) { "null given" }; return s.length }
inline fun check2(b: () -> Boolean) { assert(b()) }
class Box(val p: P) { val bad by lazy { assert(p.n == 9 || p.l > 6L); 1 }; init { check(p.n > 0) } }
fun main() {
  show { runBlocking { assert(run { getFalse() }) } }
  show { runBlocking { assert(two() + two() == 5) } }
  show { len(null) }
  println(len("abc"))
  val p = P("x", 1); val t: Any = "txt"
  show { assert(p.u == 4u && p.l == 5L) }
  show { assert(p.u == 3u && p.l == 6L) }
  show { check(t is String && t.length == 4) { "bad ${p.n}" } }
  show { Box(p).bad }
  show { Box(P(null, 0)) }
  show { listOf(1, 2).forEach { i -> assert(i < 2) } }
  show { val é = "\uD83D\uDE00"; assert("😀" + é == é) }
  show { assert(p.name?.length ?: 0 > 3) }
  show { requireNotNull(p.name?.takeIf { it.length > 3 }) }
	show {	assert(p.n > 3 &&
		p.n < 4 ||
		false) }
  assert(p.n == 1)
}
