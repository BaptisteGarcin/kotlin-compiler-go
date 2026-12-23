// kotlinc: -Xlambdas=class -Xsam-conversions=class
// Default arguments of inline, local and tailrec functions, delegates,
// loops, casts and interface members with values of <T : Int> and the
// like. For the flags, see stdlibPrimitiveBounds.kt.
@Suppress("UNCHECKED_CAST")
inline fun <T : Int> nb(a: T, crossinline f: (T) -> Int, b: T = f(a) as T): () -> Int = { f(b) + a }
inline fun <T : Boolean> ib(b: T, d: T = b, noinline f: () -> String = { "$b" }): String = if (d) f() else "no"
inline val <T : Int> T.sq: Int get() = this * this
inline fun <T : Int> T.ex(o: T = this): Int = this + o
class M<T : Int>(var p: T) {
    inline fun mi(t: T = p, vararg s: String): Int = t + s.size
    inline fun <U : Int> mu(u: U, t: T = p): Int = u + t
    operator fun <U : Int> plusAssign(u: U) { p = (p + u) as T }
    var q: T = p; private set
    lateinit var s: String
    val lz: T by lazy(LazyThreadSafetyMode.NONE) { p }
    var ob: T by kotlin.properties.Delegates.observable(p) { _, o, n -> println("$o->$n") }
}
fun <T : Int> wh(t: T): String = when { t is Comparable<*> && t > 2 -> "big"; t == 1 -> "one"; else -> when (t) { 0 -> "zero"; is Number -> "n${t + 1}"; else -> "?" } }
fun <T : Int> safe(t: T): String = "${t as? Int} ${t as? Long} ${(t as Any) as? String} ${(t as Number).toLong()} ${t is Any}"
fun <T : Int> tn(t: T?): Int { val x: T = t ?: return -1; val y: T = t; return try { x } finally { println(y) } }
fun <T : Int> el(l: List<T>, m: Map<T, T>): Int { var s = 0; for (x in l) s += x; for ((k, v) in m) s += k * v; val (a, b) = l; return s + a + b + l.first() + m.getValue(l[0]) + l.maxOf { it } }
fun <T : Int> arr(a: Array<T>, t: T): Int { a[0] = t; for (x in a) if (x == t) return x + a[a.size - 1]; return 0 }
fun <T : Double> dd(a: T, b: T): String = "${a == b} ${a < b} ${a.equals(b)} ${a.compareTo(b)} ${a.hashCode()} ${-a} ${a % b}"
fun <T : Byte> by(a: T): String = "$a ${a + 1} ${a.toInt() and 15} ${listOf(a)}"
fun <T : Short> sh(a: T, b: T): String = "$a ${a + b} ${a < b} ${a == b}"
tailrec fun <T : Int> tr(t: T, n: Int, d: T = t): Int = if (n == 0) d + 0 else tr(d, n - 1)
fun <T : Int> cap(t: T): Int { var v: T = t; val f = { d: Int -> val w = (v + d) as T; v = w; w }; f(1); f(2); fun l(x: T = v): Int { return x }; return l() + v }
fun <T : Int> seq(t: T) = sequence { yield(t); val n: T = t; yield(n); yieldAll(listOf(t)) }.toList()
interface Def<T : Int> { fun a(t: T, u: T = t, vararg s: String): Int = t + u + s.size; val T.x: Int get() = this + 1; fun g(t: T) = t.x }
object DI : Def<Int>; class DT<T : Int> : Def<T> { override fun a(t: T, u: T, vararg s: String): Int = super.a(u, t, *s) * 2 }
fun <T : Int> refs(t: T): String { val f: (T) -> T = ::idt; val g: (T) -> Int = { x -> x.sq }; val h: (Int) -> Int = t::plus; return "${f(t)} ${g(t)} ${h(1)}" }
fun <T : Int> idt(t: T): T = t
fun main() {
    println(nb(1, { it + 1 })()); println(nb(1, { it + 1 }, 7)()); println(ib(true)); println(ib(true, false)); println(3.sq); println(3.ex()); println(3.ex(4))
    val m = M(2); println(m.mi()); println(m.mi(3)); println(m.mi(3, "a")); println(m.mi(s = arrayOf("a"))); println(m.mu(1)); println(m.mu(1, 5)); m += 4; println("${m.p} ${m.q} ${m.lz}"); m.ob = 8; println(m.ob)
    for (i in 0..3) println(wh(i)); println(safe(4)); println(tn(3)); println(tn<Int>(null)); println(el(listOf(1, 2), mapOf(1 to 2, 3 to 4))); println(arr(arrayOf(1, 2), 5))
    println(dd(0.0, -0.0)); println(dd(1.5, 1.0)); println(by(3)); println(sh(3, 4)); println(tr(5, 3)); println(cap(1)); println(seq(2))
    println("${DI.a(1)} ${DI.a(1, 2)} ${DI.a(1, 2, "s")} ${DI.a(1, s = arrayOf("q"))} ${DI.g(3)} ${DT<Int>().a(1)} ${DT<Int>().a(1, 4, "x")} ${DT<Int>().g(2)}"); println(refs(3))
}
