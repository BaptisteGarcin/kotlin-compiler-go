// kotlinc: -Xlambdas=class -Xsam-conversions=class
// Type parameters bounded by a value class, <T : V>: as kotlinc's, their
// values are the class's underlying value, and boxed where a reference is
// taken, or where they are nullable and null couldn't be told apart.

import kotlin.coroutines.*

interface Named { fun name(): String = "named $this" }
@JvmInline value class I(val i: Int) : Named { operator fun plus(o: I) = I(i + o.i); fun twice() = I(i * 2) }
@JvmInline value class S(val s: String) : Named, Comparable<S> {
    val size: Int get() = s.length
    override fun compareTo(other: S): Int = s.compareTo(other.s)
    override fun name(): String = "S:$s"
}
@JvmInline value class SN(val s: String?)
@JvmInline value class SS(val s: S)
@JvmInline value class W<X>(val x: X)

fun <T : I> id(t: T): T = t
fun <T : S> idS(t: T): T = t
fun <T : SN> idSN(t: T): T = t
fun <T : SS> idSS(t: T): T = t
fun <T : W<Int>> idW(t: T): T = t
fun <T : Result<Int>> idR(t: T): T = t
fun <T : UInt> idU(t: T): T = t
fun <T : I> orNull(t: T, b: Boolean): T? = if (b) t else null
fun <T : S> orNullS(t: T, b: Boolean): T? = if (b) t else null
fun <T : SN> orNullSN(t: T, b: Boolean): T? = if (b) t else null
fun <T : I?> nullable(t: T): T = t
fun <T : S?> nullableS(t: T): T = t
fun <T : I?> definite(t: T, d: T & Any): T & Any = t ?: d
fun <T : S?> definiteS(t: T, d: T & Any): T & Any = t ?: d
fun <T : I, U : T> chain(u: U, t: T): I = u + t
fun <T : S, U : T> chainS(u: U?, t: T): S = u ?: t
fun <T> both(t: T): String where T : Named, T : S = t.name() + t.size
fun <T : I> defaults(a: T, b: T = a, c: T? = b, d: Int = 1): String = "$a $b $c $d"
fun <T : S> defaultsS(a: T, b: T = a, c: T? = b, d: Int = 1): String = "$a $b $c $d"
fun <T : SN> defaultsSN(a: T, b: T = a, c: T? = b, d: Int = 1): String = "$a $b $c $d"
fun <T : Result<Int>> defaultsR(a: T, b: T = a, c: T? = b): String = "$a $b $c"
fun plainDefaults(a: SN = SN(null), b: W<String?> = W(a.s), c: Result<Int> = Result.success(1), d: I = I(4), e: S = S("e"), f: SS = SS(e)): String =
    "$a $b $c $d $e $f"
fun <T : I> T.ext(o: T): I = this + o
val <T : S> T.prop: Int get() = size
var <T : I> T.mut: T
    get() = this
    set(v) { println("set $this $v") }
fun <T : I> many(vararg ts: T): String = ts.joinToString { it.i.toString() } + ts.size
fun <T : S> array(a: Array<T>, t: T): Int { a[0] = t; return a.size }
fun <T : S> list(t: T): List<T> = listOf(t)
fun <T : S> smaller(a: T, b: T): T = if (a < b) a else b
fun <T : S> largest(l: List<T>): S? = l.maxOrNull()
suspend fun <T : I> suspending(t: T, u: T = t): T = u
suspend fun <T : S> suspendingS(t: T, u: T = t): T { yieldNow(); return u }
suspend fun <T : SN> suspendingSN(t: T, u: T? = t): T? { yieldNow(); return u }
suspend fun yieldNow() = suspendCoroutine<Unit> { it.resume(Unit) }
tailrec fun <T : I> count(t: T, n: Int, acc: Int = 0): Int = if (n == 0) acc else count(t, n - 1, acc + t.i)
context(c: T) fun <T : S> contextual(): String = "ctx ${c.s}"

fun run(b: suspend () -> Unit) = b.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() })

fun main() {
    println("${id(I(1))} ${idS(S("a"))} ${idSN(SN(null))} ${idSS(SS(S("b")))} ${idW(W(3))} ${idR(Result.success(4))} ${idU(5u)}")
    println("${orNull(I(1), true)} ${orNull(I(1), false)} ${orNullS(S("a"), true)} ${orNullS(S("a"), false)}")
    println("${orNullSN(SN(null), true)} ${orNullSN(SN(null), false)} ${orNullSN(SN("x"), true)?.s}")
    println("${nullable(I(1))} ${nullable<I?>(null)} ${nullableS(S("a"))} ${nullableS<S?>(null)}")
    println("${definite(I(1), I(2))} ${definite<I?>(null, I(2))} ${definiteS(S("a"), S("b"))} ${definiteS<S?>(null, S("b"))}")
    println("${chain(I(1), I(2))} ${chainS(null, S("a"))} ${chainS(S("b"), S("a"))} ${both(S("abc"))}")
    println("${defaults(I(1))} | ${defaults(I(1), I(2))} | ${defaults(I(1), c = null)} | ${defaults(I(1), d = 5)}")
    println("${defaultsS(S("a"))} | ${defaultsS(S("a"), S("b"))} | ${defaultsS(S("a"), c = null)}")
    println("${defaultsSN(SN(null))} | ${defaultsSN(SN("a"), SN(null))} | ${defaultsSN(SN("a"), c = null)}")
    println("${defaultsR(Result.success(1))} | ${defaultsR(Result.success(1), Result.success(2))} | ${defaultsR(Result.success(1), c = null)}")
    println("${plainDefaults()} | ${plainDefaults(SN("x"))} | ${plainDefaults(b = W("y"), c = Result.success(3))} | ${plainDefaults(d = I(9), f = SS(S("z")))}")
    println("${I(1).ext(I(2))} ${S("abc").prop} ${I(5).mut}")
    I(5).mut = I(6)
    println("${many(I(1), I(2))} ${many<I>()} ${many(*arrayOf(I(7)), I(8))}")
    val a = arrayOf(S("x"), S("y"))
    println("${array(a, S("z"))} ${a.toList()} ${list(S("l"))} ${smaller(S("b"), S("a"))} ${largest(listOf(S("p"), S("q")))}")
    run {
        println("${suspending(I(1))} ${suspending(I(1), I(2))} ${suspendingS(S("a"))} ${suspendingS(S("a"), S("b"))}")
        println("${suspendingSN(SN(null))} ${suspendingSN(SN("a"), null)} ${suspendingSN(SN("a"), SN("b"))}")
    }
    println(count(I(3), 4))
    with(S("c")) { println(contextual()) }
}
