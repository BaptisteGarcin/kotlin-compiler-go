// kotlinc: -jvm-default=disable
// Suspend functions with bodies and private accessors of interfaces whose
// bodies are in DefaultImpls: static methods that take the instance, whose
// continuations and lambdas call the private ones through accessors.

import kotlin.coroutines.*
interface I<T> {
  private val x: Int get() = 5
  private var y: Int get() = 6; set(v) { println("y=$v") }
  private val String.e: Int get() = length + x
  private var T.w: String get() = "w$this"; set(v) { println("$v$this") }
  private fun p(a: Int = x) = a + 1
  private suspend fun ps(): Int = t() + t()
  val pub: Int get() = listOf(1).map { it + x + y }.sum()
  fun f(t: T): Int { y = 3; y += 2; y++; t.w = "q"; println(t.w); return x + y + "abc".e }
  fun g(): () -> Int = { y = 9; x + p() + p(2) + "a".e }
  fun h() = object : Runnable { override fun run() { println(x); y = 1; println(p()) } }
  suspend fun s(): Int { val a = t(); return a + t() + x + ps() }
  suspend fun t(): Int = suspendCoroutine { it.resume(2) }
  suspend fun d(k: Int = x, z: T? = null): Int = k + t()
  suspend fun T.ext(b: Long): String { val a = t(); return "$this$b$a${t()}" }
  suspend fun lam(): Int { val l: suspend () -> Int = { t() + s() + x }; return l() }
  suspend fun <R> gen(r: R, f: suspend (T?) -> R): R { t(); return f(null) }
  suspend fun un() { t(); println("un") }
  suspend fun tail(): Int = t()
}
interface J : I<String> { override suspend fun t(): Int = super.t() + 10; suspend fun j() = s() + t() }
open class C : I<String> { override suspend fun t(): Int = super.t() + 1 }
class D : J { override suspend fun s(): Int { val q = super.s(); return q + t() } }
object O : I<Int>
class E(i: I<Int>) : I<Int> by i
fun run(b: suspend () -> Unit) { b.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() }) }
fun main() { val c = C(); println(c.f("a")); println(c.g()()); c.h().run(); println(c.pub)
 run { println(c.s()); println(c.d()); println(c.d(7)); println(with(c) { "z".ext(4) }); println(c.lam()); println(c.gen(5) { "r$it" }); c.un(); println(c.tail()) }
 val d = D(); run { println(d.s()); println(d.j()); println(d.d()); println(O.lam()); println(O.d()); println(E(O).s()); println(E(O).d(3)) }
}
