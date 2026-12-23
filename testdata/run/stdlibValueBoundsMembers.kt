// kotlinc: -Xlambdas=class -Xsam-conversions=class
// Classes of type parameters bounded by a value class: their members,
// overrides, delegation and data classes.

interface Named { fun name(): String = "$this" }
@JvmInline value class I(val i: Int) : Named
@JvmInline value class S(val s: String) : Named
@JvmInline value class SN(val s: String?)
@JvmInline value class W<X>(val x: X)

open class Holder<T : S, J : I>(open val a: T, var b: J, var c: T? = null, val d: J = b, val e: J? = null) {
    open fun member(t: T, u: T = t): T = if (t.s > a.s) t else u
    fun call(t: T): String = "${member(t)} ${member(t, a)} $a $b $c $d $e"
    lateinit var late: List<T>
    private var hidden: J = b
    fun lambda(): J { val f = { hidden = b; hidden }; return f() }
    companion object { @JvmStatic fun <T : S> static(t: T, u: T = t): T = u }
    inner class Inner(val x: T) { fun both(): String = "$x $a" }
}
class Sub<T : S>(a: T) : Holder<T, I>(a, I(1)) { override fun member(t: T, u: T): T = super.member(u, t); override val a: T get() = super.a }
class Fixed(a: S) : Holder<S, I>(a, I(2), S("c")) { override fun member(t: S, u: S): S = S(super.member(t, u).s + "!"); override val a: S get() = S(super.a.s + "+") }

data class Data<T : S, J : I, N : SN>(val a: T, val b: J, val n: N, val m: J? = null, val q: T? = null)
data class Plain(val a: SN, val b: W<Int>, val c: Result<Int> = Result.success(1), val d: I = I(1))
class Ctor(val a: SN = SN("d"), val b: Result<Int> = Result.success(2)) { constructor(i: Int, w: W<Int> = W(i)) : this(SN("$i $w")) }
@JvmInline value class Wrapped<T : S>(val s: T) { fun next(): Int = s.s.length; fun with(t: T = s): T = t }
@JvmInline value class WrappedI<T : I>(val s: T)
@JvmInline value class WrappedSN<T : SN>(val s: T)
@JvmInline value class Def(val s: SN = SN("def"))
fun <T : S> wrap(t: T?): Wrapped<T>? = if (t == null) null else Wrapped(t)
fun <T : I> wrapI(t: T?): WrappedI<T>? = if (t == null) null else WrappedI(t)
fun <T : I> wrapDefault(a: T, w: WrappedI<T> = WrappedI(a), n: WrappedI<T>? = w): String = "$w $n ${w == n} ${w.s.i}"

interface Generic<T> { fun f(t: T): T; val q: T; fun d(t: T, u: T = t): T = u; var m: T }
interface Bounded<T : I> { fun f(t: T): T; val q: T; fun d(t: T, u: T = t): Int = t.i + u.i }
interface BoundedSN<T : SN> { fun d(t: T, u: T = t): String = "$t $u" }
open class G1<T : S>(override val q: T) : Generic<T> { override fun f(t: T): T = q; override var m: T = q }
class G2 : Generic<S> { override fun f(t: S): S = S(t.s + 2); override val q: S = S("q2"); override var m: S = q }
class G3(q: S) : G1<S>(q) { override fun f(t: S): S = S(super.f(t).s + 3) }
open class G4<T : I>(override val q: T) : Generic<T> { override fun f(t: T): T = q; override var m: T = q; override fun d(t: T, u: T): T = t }
class G5<T : SN>(override val q: T) : Generic<T> { override fun f(t: T): T = q; override var m: T = q }
class B1<T : I>(override val q: T) : Bounded<T> { override fun f(t: T): T = t }
class B2 : Bounded<I> { override fun f(t: I): I = I(t.i * 2); override val q: I = I(9); override fun d(t: I, u: I): Int = super.d(t, u) * 10 }
class ByGeneric<T : S>(g: Generic<T>) : Generic<T> by g
class ByBounded<T : I>(g: Bounded<T>) : Bounded<T> by g
class SNs<T : SN> : BoundedSN<T>
interface Covariant { fun n(): Any; fun h(): Named; fun o(): Any? }
class CovariantOf<T : I, U : S>(val t: T, val u: U?) : Covariant { override fun n(): T = t; override fun h(): T = t; override fun o(): U? = u }
abstract class Abstract<T> { abstract fun make(): T; abstract val v: T?; fun use(): String = "${make()} $v" }
class Make<T : SN>(val t: T) : Abstract<T>() { override fun make(): T = t; override val v: T? get() = null }
fun interface Fn<T : S> { fun go(t: T): T }
fun interface Any1<T> { fun go(t: T): T }
class Coll<T : S>(val l: List<T>) : AbstractList<T>() { override val size: Int get() = l.size; override fun get(index: Int): T = l[index] }
class Cmp<T : I>(val t: T) : Comparable<Cmp<T>> { override fun compareTo(other: Cmp<T>): Int = t.i - other.t.i }

fun <T> useGeneric(g: Generic<T>, t: T): String { g.m = t; return "${g.f(t)} ${g.q} ${g.d(t)} ${g.d(t, g.q)} ${g.m}" }
fun <T : I> useBounded(g: Bounded<T>, t: T): String = "${g.f(t)} ${g.q} ${g.d(t)} ${g.d(t, g.q)}"
fun <T : S> fn(t: T): Fn<T> = Fn { if (it.s.isEmpty()) t else it }
fun <T : S> any1(t: T): Any1<T> = Any1 { if (it.s.isEmpty()) t else it }

fun main() {
    val h = Holder(S("m"), I(1))
    println("${h.call(S("z"))} | ${Holder(S("m"), I(1), S("c"), I(4), I(5)).call(S("a"))} | ${Sub(S("k")).call(S("a"))} | ${Fixed(S("k")).call(S("a"))}")
    h.b = I(8); h.c = S("set"); h.late = listOf(S("late"))
    println("${h.b} ${h.c} ${h.late} ${h.lambda()} ${Holder.static(S("st"))} ${Holder.static(S("st"), S("u"))} ${h.Inner(S("in")).both()}")
    val d = Data(S("a"), I(1), SN(null))
    println("$d ${d.copy(a = S("b"))} ${d.copy(n = SN("n"), m = I(3))} ${d.copy(q = S("q")).copy(b = I(7))} ${d == Data(S("a"), I(1), SN(null))} ${d.hashCode() == d.copy().hashCode()}")
    val (a, b, n, m, q) = d
    println("$a $b $n $m $q")
    val p = Plain(SN(null), W(3))
    println("$p ${p.copy(a = SN("x"))} ${p.copy(b = W(4), c = Result.success(5))} ${p == p.copy()} ${p == p.copy(d = I(2))}")
    println("${Ctor().a} ${Ctor(SN(null)).a} ${Ctor(b = Result.success(7)).b} ${Ctor(3).a} ${Ctor(3, W(4)).a} ${Def()} ${Def(SN(null))}")
    println("${wrap(S("w"))} ${wrap<S>(null)} ${wrap(S("w"))?.next()} ${Wrapped(S("w")).with()} ${Wrapped(S("w")).with(S("v"))} ${wrapI(I(1))} ${wrapI<I>(null)} ${WrappedSN(SN(null))}")
    println("${wrapDefault(I(1))} | ${wrapDefault(I(1), WrappedI(I(2)))} | ${wrapDefault(I(1), n = null)} | ${WrappedI(I(1)) == WrappedI(I(1))} ${Wrapped(S("e")) == Wrapped(S("e"))} ${Wrapped(S("e")).hashCode() == Wrapped(S("e")).hashCode()}")
    println("${useGeneric(G1(S("g")), S("t"))} | ${useGeneric(G2(), S("t"))} | ${useGeneric(G3(S("g")), S("t"))} | ${useGeneric(G4(I(4)), I(5))}")
    println("${useGeneric(G5(SN(null)), SN("t"))} | ${useGeneric(ByGeneric(G2()), S("t"))} | ${G1(S("g")).d(S("x"))} ${G4(I(4)).d(I(1), I(2))}")
    println("${useBounded(B1(I(1)), I(2))} | ${useBounded(B2(), I(2))} | ${useBounded(ByBounded(B2()), I(3))} | ${SNs<SN>().d(SN(null))} ${SNs<SN>().d(SN(null), SN("u"))}")
    val c: Covariant = CovariantOf(I(1), S("u"))
    println("${c.n()} ${c.h().name()} ${c.o()} ${CovariantOf<I, S>(I(1), null).o()} ${Make(SN(null)).use()} ${Make(SN("mk")).make()}")
    println("${fn(S("f")).go(S(""))} ${fn(S("f")).go(S("g"))} ${any1(S("f")).go(S(""))} ${any1(S("f")).go(S("g"))}")
    println("${Coll(listOf(S("a"), S("b")))} ${Coll(listOf(S("a"), S("b"))).contains(S("b"))} ${Coll(listOf(S("a"))).indexOf(S("a"))} ${Cmp(I(1)) < Cmp(I(2))}")
}
