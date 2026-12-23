// kotlinc: -Xlambdas=class -Xsam-conversions=class
// Members, locals and operators on values of <T : Int> and the like, held
// as primitives: overrides and bridges, collections, delegates, captures,
// suspend functions and references. As in stdlibPrimitiveBounds.kt, the
// flags avoid the invokedynamic lambdas and SAM conversions of kotlinc
// 2.5.0 that fail at run time for a T : Int.
import kotlin.coroutines.*
import kotlin.properties.*
import kotlin.reflect.*

interface Num { fun n(): Number; val v: Any; fun c(): Comparable<Int>; fun <Q> o(q: Q): Any? }
class NumI<T : Int>(val t: T) : Num { override fun n(): T = t; override val v: T get() = t; override fun c(): T = t; override fun <Q> o(q: Q): T = t }
abstract class NumA<X> { abstract fun a(x: X): X; abstract var p: X; open fun d(x: X, y: X = x): X = y }
class NumB<T : Long>(override var p: T) : NumA<T>() { override fun a(x: T): T = x; override fun d(x: T, y: T): T = super.d(x, y) }
class NumC : NumA<Int>() { override fun a(x: Int): Int = x; override var p: Int = 3 }
open class Base<T : Int>(open val z: T) { open fun m(t: T): T = t; protected open fun pr(t: T): T = z; fun callPr(t: T) = pr(t) }
class Der(z: Int) : Base<Int>(z) { override val z: Int get() = super.z + 1; override fun m(t: Int): Int = super.m(t) + 2; override fun pr(t: Int): Int = t }
class Der2<U : Int>(z: U) : Base<U>(z) { override fun m(t: U): U = super.m(t); fun q(): U { val f = { super.m(z) }; return f() } }

class L<T : Int>(vararg val xs: T) : AbstractList<T>() { override val size get() = xs.size; override fun get(index: Int): T = xs[index] }
class ML<T : Long> : AbstractMutableList<T>() { val l = ArrayList<T>(); override val size get() = l.size; override fun get(index: Int): T = l[index]; override fun set(index: Int, element: T): T = l.set(index, element); override fun removeAt(index: Int): T = l.removeAt(index); override fun add(index: Int, element: T) { l.add(index, element) } }
class Itr<T : Char>(val a: T, val b: T) : Iterator<T>, Iterable<T> { var i = 0; override fun hasNext() = i < 2; override fun next(): T = if (i++ == 0) a else b; override fun iterator() = this }
class Cmp<T : Int>(val t: T) : Comparator<T> { override fun compare(x: T, y: T): Int = (x - t).compareTo(y - t) }
class M<K : Int, V : Double> : AbstractMap<K, V>() { override val entries: Set<Map.Entry<K, V>> get() = emptySet(); override fun get(key: K): V? = null; override fun containsKey(key: K): Boolean = key == size }
class Dg<T : Int>(var x: T) : ReadWriteProperty<Any?, T> { override fun getValue(thisRef: Any?, property: KProperty<*>): T { println(property.name); return x }; override fun setValue(thisRef: Any?, property: KProperty<*>, value: T) { x = value } }
class Dh<T : Int>(var x: T) { operator fun getValue(r: Any?, p: KProperty<*>): T = x; operator fun setValue(r: Any?, p: KProperty<*>, v: T) { x = v } }
fun <T : Int> delegates(t: T, u: T): String { var a: T by Dg(t); var b by Dh(t); val c by lazy { u }; a = u; b = u; return "$a $b $c" }
class HasD<T : Int>(t: T) { var a: T by Dg(t); var o: T by Delegates.observable(t) { p, x, y -> println("$x $y") }; var nn: T by Delegates.notNull(); @JvmField val f: T = t; @JvmField var g: T? = t; private var pv: T = t; fun touch() = { pv = f; pv } }

fun <T : Int> objs(t: T): String {
    val o = object { val x: T = t; var y: T? = t; fun f(u: T): T = if (u == x) t else u; override fun toString() = "$x$y" }
    class Loc(val w: T) { fun s(): Int = w + t; inner class I { fun r(): T = w } }
    val c = object : Comparable<T> { override fun compareTo(other: T): Int = t - other }
    o.y = null
    return "$o ${o.f(t)} ${o.x + 1} ${Loc(t).s()} ${Loc(t).I().r()} ${c.compareTo(t)} ${c < t}"
}
fun <T : Long> objs2(t: T): String {
    val o = object { val x: T = t; var y: T? = t; fun f(u: T): T = if (u == x) t else u; override fun toString() = "$x$y" }
    class Loc(val a: Int, val w: T, val b: Int = a) { fun s(): Long = w + t + b }
    return "$o ${o.f(t)} ${o.x + 1} ${Loc(1, t).s()}"
}
fun <T : Int> whens(t: T): String = when (t) { 1 -> "one"; 2, 3 -> "few"; 4, 5 -> "some"; else -> "many" } + when { t == 1 -> "!"; t > 3 -> "?"; else -> "" }
fun <T : Char> whenc(t: T): String = when (t) { 'a' -> "A"; 'b', 'c' -> "BC"; else -> t.uppercase() }
fun <T : Boolean> whenb(t: T): Int = when (t) { true -> 1; false -> 0; else -> 2 }
fun <T : Boolean> loops(t: T): Int { var n = 0; while (t) { n++; if (n > 3) break }; do n++ while (!t && n < 9); return n }
fun <T : Double> mix(a: Int, t: T, b: T?, c: Long): String { val x = b ?: t; val y = try { x } finally { println(t) }; val z = if (a > 0) y else t; return "$z ${z + c} ${z == b} ${b == t} ${(b ?: 1.0) < t} ${-t} ${t.isNaN()}" }
inline fun <T : Long, R> inl(a: Int, t: T, crossinline f: (T, Int) -> R, noinline g: (T) -> T): R { val h = { f(g(t), a) }; f(t, 1); return h() }
inline fun <T : Int> rep(t: T, f: (T) -> Unit) { var i = 0; while (i < t) { f(t); i++ } }
tailrec fun <T : Int> tail(n: Int, t: T): T = if (n == 0) t else tail(n - 1, t)
fun <T : Int> capt(t: T, u: T): String { var x = t; val f = { x = u; x }; val g = { y: Int -> x + y }; f(); return "$x ${g(1)} ${f() + x}" }
fun <T : Double> captd(t: T, u: T): String { var x = t; var n: T? = null; val f = { x = u; n = x; x }; f(); return "$x $n" }
fun <T : Int> refs(t: T, u: T): String { val b: (T) -> T = ::idf; val d = t::ex; val f: (T, T) -> Int = { p, q -> p.compareTo(q) }; return "${b(t)} ${d()} ${f(t, u)} ${t.toString() + t.hashCode() + t.equals(u)}" }
fun <T : Int> idf(t: T): T = t
fun <T : Int> T.ex(): T = this
fun <T : Int> T?.orZero(): Int = this ?: 0
infix fun <T : Int> T.pls(o: T): Int = this + o
operator fun <T : Int> T.invoke(o: T): Int = this * o
operator fun <T : Int> List<T>.component7(): T = this[0]
var <T : Int> Dh<T>.ext: T get() = x; set(v) { x = v }
suspend fun pause() = suspendCoroutine<Unit> { it.resume(Unit) }
suspend fun <T : Int, D : Double> spill(t: T, d: D, n: T?): String { val x = t; pause(); val y = d; pause(); val f: suspend (T) -> T = { pause(); println(it + x); it }; return "${f(t)} $x $y ${n ?: t} ${sus(d)}" }
suspend fun <T : Double> sus(t: T): T = suspendCoroutine { it.resume(t) }
interface SI<T> { suspend fun s(t: T): T; suspend fun d(t: T, u: T = t): T { pause(); return u } }
class SC<T : Int> : SI<T> { override suspend fun s(t: T): T { pause(); return t } }
class SD : SI<Int> { override suspend fun s(t: Int): Int = d(t) }
fun <T : Int> seq(t: T) = sequence { yield(t); yieldAll(listOf(t, t)) }
@JvmOverloads fun <T : Int> ov(a: T, b: T = a, c: T? = null, d: Long = 1L): String = "$a $b $c $d"
fun <T : Int> va(vararg t: T): Int = t.size + t[0]
fun <T : Int> va2(vararg t: T): Int = va(*t) + va(t[0], *t)
fun <T : Int> nested(l: List<List<T>>, m: Map<String, T>, p: Pair<T, T?>): Int { var s = 0; for (x in l) for (y in x) s += y; for ((k, v) in m) s += v; val (a, b) = p; return s + a + (b ?: 0) }
fun <T : Int> build(t: T): String = buildString { append(t); append(' '); append(t + 1); append(listOf(t).joinToString { "${it + 1}" }) }
fun <T : Byte, S : Short> small(b: T, s: S): String { val m = mapOf(b to s); return "$b $s ${b + s} ${b == b} ${m[b]} ${b.toInt()} ${s < b}" }
fun <T : Int, C : Comparable<T>> ccmp(c: C, t: T): Int = c.compareTo(t)
fun <T : Int> comp(a: T, b: T): T = maxOf(a, b, Comparator { x, y -> x.compareTo(y) })
fun <T : Int> pr(t: T) { println(t); print(t); print("\n"); println(message = t) }
fun <T : Char> prc(t: T) { println(t); println(t.code); println("" + t + t) ; println(StringBuilder().append(t).append(t)) }
fun <T : Int> asserts(a: Any?): T? { @Suppress("UNCHECKED_CAST") val t = a as T?; return t }
object O { fun <T : Int> f(t: T, g: (T) -> T = { it }): T = g(t) }
fun <T : Int> unit(t: T): Unit { t; idf(t); if (t == 1) return; println("u") }
fun <A : Int, B : A, C : B> chain(a: A, b: B, c: C, n: A?): Int { val x: A = c; val y: A? = n; return a + b + c + x + (y ?: 0) }
fun <T : Int> comparisonChain(t: T, l: Long, d: Double, b: Byte): String = "${t < l} ${t < d} ${t + l} ${t * d} ${t - b} ${t == b.toInt()} ${t.toLong() == l}"

fun main() {
    val a: Num = NumI(4); println("${a.n()} ${a.v} ${a.c().compareTo(3)} ${a.o("")} ${NumI(5).n() + 1}")
    val b: NumA<Long> = NumB(4L); b.p = 7L; println("${b.a(5L)} ${b.p} ${b.d(6L)} ${b.d(6L, 8L)} ${NumB(1L).p + 1} ${NumC().d(4)}")
    val c: Base<Int> = Der(3); println("${c.z} ${c.m(1)} ${c.callPr(9)} ${Der2(5).m(6)} ${Der2(5).q()} ${Base(3).callPr(1)}")
    println("${L(1, 2, 3)} ${L(4, 5).contains(5)} ${L(4, 5).indexOf(5)} ${L(1, 2).sum()} ${L(1)[0] + 1}")
    val ml = ML<Long>(); ml.add(3L); ml.add(4L); ml[0] = 9L; ml.remove(4L); println("$ml ${ml.removeAt(0) + 1}")
    for (x in Itr('x', 'y')) print(x); println(Itr('a', 'b').toList())
    println("${listOf(3, 1, 2).sortedWith(Cmp(0))} ${M<Int, Double>()[1]} ${M<Int, Double>().containsKey(0)}")
    println(delegates(1, 2)); val h = HasD(5); h.a = 6; h.o = 8; h.nn = 1; println("${h.a} ${h.o} ${h.nn} ${h.f} ${h.g} ${h.touch()()}")
    println(objs(3)); println(objs2(3L)); println(listOf(whens(1), whens(3), whens(5), whens(50), whenc('a'), whenc('c'), whenc('z'), whenb(true), whenb(false), loops(true), loops(false)))
    println(mix(1, 2.0, null, 3L)); println(mix(0, 2.0, 5.0, 3L)); println(mix(0, Double.NaN, Double.NaN, 3L))
    println(inl(2, 5L, { x, y -> println("$x $y"); x + y }, { it })); rep(2) { println(it + 1) }; println(tail(3, 4)); println(capt(1, 2)); println(captd(1.0, 2.0)); println(refs(1, 2))
    println("${1.ex()} ${null.orZero<Int>()} ${2.orZero()} ${1 pls 2} ${3(4)} ${Dh(3).ext}"); val dh = Dh(3); dh.ext = 5; dh.x += 1; println(dh.ext)
    suspend { println(spill(1, 2.5, null)); println(spill(1, 2.5, 7)); println(SC<Int>().s(3)); println(SC<Int>().d(3)); val s: SI<Int> = SD(); println(s.s(4)); println(s.d(4, 5)) }.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() })
    println(seq(3).toList()); println("${ov(1)} ${ov(1, 2)} ${ov(1, c = 3)} ${ov(1, d = 3)} ${va(1, 2)} ${va2(3, 4)}")
    println("${nested(listOf(listOf(1, 2), listOf(3)), mapOf("a" to 4), 5 to null)} ${build(3)} ${small(1, 2)} ${ccmp(3, 4)} ${comp(3, 4)}")
    pr(3); prc('p'); println(asserts<Int>(3)); println(asserts<Int>(null)); println(O.f(3)); println(O.f(3) { it + 1 }); unit(1); unit(2); println(chain(1, 2, 3, 4)); println(chain(1, 2, 3, null)); println(comparisonChain(1, 2L, 0.5, 1))
}
