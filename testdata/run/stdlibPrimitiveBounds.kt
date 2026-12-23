// kotlinc: -Xlambdas=class -Xsam-conversions=class
// Type parameters bounded by a primitive type, <T : Int>: as kotlinc's,
// their values are primitives, int, and boxed where they are nullable or
// passed where a reference is taken. The flags avoid the invokedynamic
// lambdas and SAM conversions of kotlinc 2.5.0 that fail at run time for a
// T : Int.

import kotlin.coroutines.*

fun <T : Int> id(t: T): T = t
fun <T : Int> orNull(t: T, b: Boolean): T? = if (b) t else null
fun <T : Int?> nullable(t: T): T = t
fun <T : Int?> definite(t: T & Any): Int = t + 1
fun <T : Int, U : T> chain(u: U, t: T): Int = u - t
fun <T : Long> wide(a: Int, t: T, b: Int): String = "$a $t $b ${t + b}"
fun <T : Boolean> cond(t: T): Int = if (t) 1 else 2
fun <T : Boolean> not(t: T): Boolean = !t && !(t || false)
fun <T : Char> text(t: T): String = "<$t>" + t + ('a'..'z').contains(t)
fun <T : Double> dbl(t: T, u: T): String = "${t == u} ${t < u} ${t.compareTo(u)} ${t.equals(u)} ${t * 2}"
fun <T : Float> flt(t: T, u: T): String = "${t == u} ${t != u} ${t >= u}"
fun <T : Byte> bytes(t: T): Int = t + t
fun <T : Short> shorts(t: T): Int = t.toInt() shl 1
fun <T> multi(t: T): Int where T : Comparable<Int>, T : Int = t.compareTo(2)
fun <T : Int> cmp(a: T, b: T, c: Int): String =
    "${a == b} ${a != b} ${a === b} ${a < b} ${a >= c} ${a == c} ${a.equals(b)} ${a.compareTo(c)} ${a.hashCode()} ${maxOf(a, b)}"
fun <T : Int> nullableCmp(a: T?, b: T?, c: T): String = "${a == b} ${a == c} ${a == null} ${a?.plus(1)} ${a ?: c} ${a.hashCode()}"
fun <T : Int> arith(a: T, b: T): String {
    var s = a + b
    s += a
    s -= b * a
    return "$s ${-a} ${a % b} ${a / b} ${a.toLong()} ${a.toDouble()} ${a shl 2} ${a and b} ${a..b} ${a in 1..9}"
}
fun <T : Int> locals(a: T, b: T): String {
    var x = a
    val y: T = if (a > b) a else b
    val z = when (a) { 1 -> a; b -> b; else -> y }
    var n: T? = null
    x = b
    if (n == null) n = x
    val f = { n = a; x }
    val r = f()
    return "$x $y $z $n $r"
}
fun <T : Int> smart(a: T?): Int = if (a != null) a + 1 else -1
fun <T : Int> elvis(a: T?, b: T): T = a ?: b
fun <T : Int> bang(a: T?): T = a!!
fun <T : Int> any(a: T): Any = a
fun <T : Int> number(a: T): Number = a
fun <T : Int> comparable(a: T): Comparable<Int> = a
fun <T : Int> isChecks(a: T, b: Any): String = "${b == a} ${(a as Any) is Int} ${(a as Number).toLong()}"
@Suppress("UNCHECKED_CAST")
fun <T : Int> casts(a: Any): T = a as T
@Suppress("UNCHECKED_CAST")
fun <T : Int> safeCast(a: Any?): T? = a as? T
@Suppress("UNCHECKED_CAST")
fun <T : Int> back(a: Int): T = a as T
fun <T : Int> tryIt(a: T, b: T): T = try { if (a > 2) throw RuntimeException(); a } catch (e: RuntimeException) { b } finally { println("finally") }
fun <T : Int> loop(n: T): Int { var s = 0; for (i in 0..n + 0) s += i; while (s < n * 9) s += n; return s }
fun <T : Int> arrays(a: Array<T>, l: List<T>, vararg v: T): String {
    a[0] = v[1]
    var s = 0
    for (x in a) s += x
    for (x in l) s += x
    for (x in v) s += x
    return "$s ${a[0] + l[0]} ${v.size} ${l.first()} ${intArrayOf(v[0])[0]}"
}
fun <T : Int> collections(t: T): String {
    val l = mutableListOf(t)
    l.add(t)
    l[0] = t
    val m = mapOf(t to t)
    val p = Pair(t, t)
    return "$l $m ${m[t]} ${p.first + p.second} ${l.map { it + 1 }} ${l.sum()} ${l.contains(t)} ${listOf(3, 1).indexOf(t)}"
}
fun <T : Int> lambdas(t: T): String {
    val f: (T) -> T = { it }
    val g = { x: T -> x + t }
    val h: () -> T = { t }
    val r = ::id2
    val k: (T) -> Int = { x -> x * 2 }
    fun local(x: T, y: T = t): Int = x * 10 + y
    return "${f(t)} ${g(t)} ${h()} ${r(t)} ${k(t)} ${local(t)} ${local(t, t)}"
}
fun id2(i: Int): Int = i
fun <T : Int> T.ext(o: T): Int = this + o
val <T : Int> T.prop: T get() = this
var <T : Int> T.mut: T
    get() = this
    set(v) { println("$this $v") }
fun <T : Int> T.receiver(): String = run { "${this + 1}" } + with(this) { "$this" } + let { it.toString() } + also { println(it) }
inline fun <T : Int> inl(t: T, f: (T) -> T): T = f(f(t))
inline fun <reified T : Int> isT(a: Any): Int = if (a is T) 1 else 2
inline fun <reified T : Int> asT(a: Any): T = a as T
inline fun <reified T : Int> safeT(a: Any): T? = a as? T
inline fun <reified T : Int> ofT(t: T): Int = arrayOf(t, t)[1] + arrayOfNulls<T>(2).size
fun <T : Int> defaults(a: T, b: T = a, c: Int = b + 1, d: T? = null, e: Long = 3): String = "$a $b $c $d $e"
suspend fun <T : Int> susp(t: T): T { pause(); return t }
suspend fun <T : Long> susp2(t: T, f: suspend (T) -> T): Long { val a = susp3(t); pause(); return f(a) + t }
suspend fun <T : Long> susp3(t: T): T = t
suspend fun <T : Int> suspDefault(t: T, u: T = t): Int { pause(); return t + u }
suspend fun pause() = suspendCoroutine<Unit> { it.resume(Unit) }

class Box<T : Int>(val a: T, var b: T?, var c: T, val d: T = c) {
    constructor(a: T) : this(a, null, a)
    init { println("init ${a + c}") }
    val sum = a + c
    val lz by lazy { a }
    var custom: T = a
        get() = field
        set(v) { field = v }
    fun member(t: T): T = if (t == a) c else t
    fun set() { c = a; b = c; b = null; custom = a }
    fun <U : T> inner(u: U): Int = u + a
    inner class In(val x: T) { fun s() = x + a }
    override fun toString() = "$a $b $c $d $sum $lz $custom"
}
data class Data<T : Int, L : Long>(val a: T, val l: L, val n: T?)
class Defaults<T : Int> @JvmOverloads constructor(val a: T, val b: T = a, val c: Long = 5L) {
    @JvmOverloads fun over(x: T, y: T = x, z: String = "z") = "$x $y $z"
}

interface Fn<T> { fun f(t: T): T; val q: T; fun g(t: T): String = "g$t" }
abstract class Abs<T : Int> : Fn<T> { override fun f(t: T): T = t }
class Conc : Abs<Int>() { override fun f(t: Int): Int = super.f(t) + 1; override val q: Int = 7 }
class Gen<T : Int>(override val q: T) : Fn<T> { override fun f(t: T): T = if (t > q) t else q }
class By<T : Int>(f: Fn<T>) : Fn<T> by f
interface PrimFn<T : Int> { fun f(t: T): T; fun h(t: T, u: T = t): Int = t + u }
class PrimImpl : PrimFn<Int> { override fun f(t: Int): Int = t * 3 }
class PrimGen<X : Int> : PrimFn<X> { override fun f(t: X): X = t }
fun interface Sam<T : Int> { fun go(t: T): T }
fun <T : Int> useSam(s: Sam<T>, t: T): T = s.go(t)
class Cmp<T : Int>(val t: T) : Comparable<Cmp<T>> { override fun compareTo(other: Cmp<T>): Int = t.compareTo(other.t) }

@JvmInline value class Wrap<T : Int>(val s: T) { fun plus1() = s + 1; val twice: Int get() = s * 2 }
@JvmInline value class WrapL<T : Long>(val s: T)
fun <T : Int> wrap(w: Wrap<T>, n: Wrap<T>?): String = "$w $n ${w.s} ${n?.s} ${w == n} ${w.plus1()} ${w.twice} ${w.hashCode()}"
fun wrapl(w: WrapL<Long>): Long = w.s + 1
object Obj { @JvmStatic fun <T : Int> stat(t: T, u: T = t): Int = t + u }

fun run(b: suspend () -> Unit) { b.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() }) }

fun main() {
    println(listOf(id(1), orNull(2, true), orNull(2, false), nullable(3), nullable(null), definite<Int?>(4), chain(9, 4), wide(1, 1L shl 40, 2)))
    println(listOf(cond(true), cond(false), not(false), text('q'), dbl(1.5, 2.5), dbl(Double.NaN, Double.NaN), dbl(0.0, -0.0), flt(Float.NaN, Float.NaN), flt(0f, -0f)))
    println(listOf(bytes(100.toByte()), shorts(300.toShort()), multi(1), cmp(1000, 1000, 5), cmp(1, 2, 1)))
    println(listOf(nullableCmp(null, null, 1), nullableCmp(1000, 1000, 1000), nullableCmp(1, null, 2), arith(7, 3), locals(1, 5), locals(9, 5)))
    println(listOf(smart(1), smart<Int>(null), elvis(null, 3), elvis(2, 3), bang(4), any(5), number(6), comparable(7).compareTo(8), isChecks(9, 9)))
    println(listOf(casts<Int>(10), safeCast<Int>(11), safeCast<Int>(null), back<Int>(12), tryIt(1, 2), tryIt(3, 4), loop(4)))
    println(arrays(arrayOf(1, 2), listOf(3, 4), 5, 6))
    println(collections(3))
    println(lambdas(4))
    println(listOf(1.ext(2), 3.prop, 4.mut, 5.receiver(), inl(6) { it + 1 }, isT<Int>(7), isT<Int>(""), asT<Int>(7), asT<Int>(7) + 1, safeT<Int>(7), safeT<Int>(""), ofT(7), defaults(8), defaults(8, 9), defaults(1, d = 2, e = 4)))
    3.mut = 4
    run { println(susp(1)); println(susp2(2L) { it + 1 }); println(suspDefault(3)); println(suspDefault(3, 4)) }
    val b = Box(1, 2, 3)
    println(b); b.set(); println(b); println(Box(5)); println(b.member(1) + b.inner(2) + b.In(3).s())
    b.c = 9; b.b = b.c; b.c += 2; println("$b ${b.b}")
    val d = Data(1, 2L, null)
    println("$d ${d.copy(a = 3)} ${d.copy(n = 4, l = 5L)} ${d == d.copy()} ${d.hashCode()} ${d.component1() + d.component2()}")
    val (p, q, r) = d; println("$p $q $r")
    println("${Defaults(1).b} ${Defaults(1, 2).b} ${Defaults(1, c = 3).c} ${Defaults(1).over(3)} ${Defaults(1).over(3, 4)} ${Defaults(1).over(3, z = "y")}")
    for (f in listOf<Fn<Int>>(Conc(), Gen(4), By(Gen(5)))) println("${f.f(3)} ${f.q} ${f.g(1)}")
    println("${Conc().f(1)} ${Gen(4).f(9)} ${PrimImpl().f(2)} ${PrimImpl().h(3)} ${PrimGen<Int>().h(3, 4)} ${useSam({ it + 1 }, 2)} ${Cmp(1) < Cmp(2)}")
    println(wrap(Wrap(1), Wrap(1))); println(wrap(Wrap(1), null)); println(wrapl(WrapL(4L))); println(listOf(Wrap(3), WrapL(4L)))
    println("${Obj.stat(1)} ${Obj.stat(1, 2)}")
}
