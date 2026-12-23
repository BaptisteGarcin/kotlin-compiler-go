// kotlinc: -Xlambdas=class -Xsam-conversions=class
// Expressions of types that are type parameters bounded by a value class,
// but for those that kotlinc 2.5.0 compiles to code that fails: casts to a
// T : V over a String, and inline functions of one, as t.let { ... }.

import kotlin.reflect.KProperty

interface Named { fun name(): String }
@JvmInline value class I(val i: Int) : Named { override fun name() = "I$i"; operator fun inc() = I(i + 1); operator fun plus(o: Int) = I(i + o) }
@JvmInline value class S(val s: String) : Named { override fun name() = "S$s"; operator fun get(k: Int) = s[k]; operator fun invoke() = "call $s" }
@JvmInline value class SN(val s: String?)

fun <T : I> equal(a: T, b: T, c: T?, x: Any?): String = "${a == b} ${a != b} ${a == c} ${c == null} ${a == x} ${x == a} ${a.equals(b)} ${a.hashCode()} $a"
fun <T : S> equalS(a: T, b: T, c: T?, x: Any?): String = "${a == b} ${a != b} ${a == c} ${c == null} ${a == x} ${x == a} ${a.equals(b)} ${a.hashCode() == b.hashCode()} $a"
fun <T : SN> equalSN(a: T, b: T, c: T?): String = "${a == b} ${a == c} ${c == null} ${c?.s} ${c.toString()}"
fun <T : S> safe(t: T?): String = "${t?.s} ${t?.name()} ${t?.s?.length ?: -1}"
fun <T : I> safeI(t: T?): String = "${t?.i} ${t?.name()}"
fun <T : S> asserted(t: T?): T = t!!
fun <T : I> assertedI(t: T?): T = t!!
fun <T : I> cast(a: Any?): T = a as T
fun <T : I> upcast(t: T): String { val a: Any = t; val n: Named = t; val i: I = t; val q: I? = t; return "$a ${n.name()} $i $q ${a is I} ${n is S}" }
fun <T : S> upcastS(t: T?): String { val a: Any? = t; val n: Named? = t; val s: S? = t; return "$a ${n?.name()} $s ${a is S}" }
fun <T : I> isIt(t: T): Boolean { val a: Any = t; return a is I && (t as Any) !is S }
fun <T : S> smart(a: Any, t: T): String = if (a is S) (if (a == t) "same ${a.s}" else "other") else "none"
inline fun <reified T : S> reified(a: Any): String = "${a is T} ${T::class.simpleName}"
inline fun <T : I> inlined(t: T, u: T = t, f: (T) -> T): T = f(f(u))
inline fun <T : S> inlinedS(t: T, crossinline f: (T) -> String): () -> String = { f(t) }
inline fun <T : SN> inlinedSN(t: T, u: T = t, f: (T) -> String?): String? = f(u)
fun <T : I> branches(t: T, u: T, b: Boolean): T {
    val v = if (b) t else u
    return when { v.i > 2 -> t; else -> try { v } finally { println("finally $v") } }
}
fun <T : S> captured(t: T, o: T): String {
    var v: T = t
    var n: T? = null
    val f = { x: T -> n = v; v = x }
    f(o)
    fun local(u: T, w: T = u): String = "${u.s}${w.s}${v.s}"
    return "$v $n ${local(t)} ${local(t, v)}"
}
fun <T : I> loops(l: List<T>, t: T): Int { var s = t.i; for (x in l) s += x.i; for ((k, x) in l.withIndex()) s += k * x.i; return s }
fun <T : S> operators(t: T): String = "${t[0]} ${t()}"
fun <T : I> reference(t: T): String { val f: (T) -> T = ::same; val g = t::name; return "${f(t)} ${g()} ${listOf(t).map(I::i)}" }
fun <T : I> same(t: T): T = t
fun <T : S> string(t: T, n: T?): String = "a$t" + n + "b" + t.toString() + StringBuilder().append(t).append(n)
fun <T : I> pair(t: T): Pair<T, T?> = t to null
fun <T : S> holder(t: T): Any = object : Named { val f = t; override fun name() = f.name() + t.s; override fun toString() = name() }
class Prop<T : S>(t: T) {
    val lazily: T by lazy { t }
    val own: T by Own(t)
}
class Own<T>(val t: T) { operator fun getValue(r: Any?, p: KProperty<*>): T = t }
fun <T : I> list(vararg t: T): MutableList<T> = mutableListOf(*t)

fun main() {
    println(equal(I(1), I(1), I(2), I(1)))
    println(equal(I(1), I(2), null, "x"))
    println(equalS(S("a"), S("a"), S("b"), S("a")))
    println(equalS(S("a"), S("b"), null, null))
    println("${equalSN(SN(null), SN(null), null)} | ${equalSN(SN("a"), SN("b"), SN("a"))} | ${equalSN(SN(null), SN("b"), SN(null))}")
    println("${safe(S("ab"))} | ${safe<S>(null)} | ${safeI(I(1))} | ${safeI<I>(null)}")
    println("${asserted(S("a"))} ${assertedI(I(1))} ${runCatching { asserted<S>(null) }.exceptionOrNull() is NullPointerException} ${runCatching { assertedI<I>(null) }.exceptionOrNull() is NullPointerException}")
    println("${cast<I>(I(1))} ${runCatching { cast<I>("x") }.exceptionOrNull() is ClassCastException}")
    println("${runCatching { cast<I>(null) }.exceptionOrNull() is NullPointerException}")
    println("${upcast(I(1))} | ${upcastS(S("a"))} | ${upcastS<S>(null)} | ${isIt(I(1))}")
    println("${smart(S("a"), S("a"))} ${smart(S("a"), S("b"))} ${smart(1, S("b"))}")
    println("${reified<S>(S("a"))} ${reified<S>(1)}")
    println("${inlined(I(1)) { it }} ${inlined(I(1), I(5)) { it }} ${inlinedS(S("q")) { it.s + it }()} ${inlinedSN(SN("k")) { it.s }} ${inlinedSN(SN("k"), SN(null)) { it.s }}")
    println("${branches(I(1), I(3), true)} ${branches(I(1), I(3), false)}")
    println(captured(S("old"), S("new")))
    println("${loops(listOf(I(1), I(2)), I(3))} ${operators(S("op"))}")
    println("${reference(I(1))} ${string(S("a"), null)} ${string(S("a"), S("n"))} ${pair(I(1))} ${holder(S("h"))}")
    val p = Prop(S("p"))
    println("${p.lazily} ${p.own}")
    val l = list(I(1), I(2))
    l[0] = l[1]
    l += I(4)
    println("$l ${l.sumOf { it.i }} ${l.first()} ${l.indexOf(I(4))} ${I(4) in l}")
}
