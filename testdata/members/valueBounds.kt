// Type parameters bounded by a value class are its underlying values in
// descriptors, and mangle names, but where V?'s values are boxed; and
// $default methods take boxed those whose class can't hold null.
package valuebounds

interface Iface { fun hi(): String }
@JvmInline value class I(val v: Int) : Iface { override fun hi() = "i" }
@JvmInline value class S(val v: String) : Iface { override fun hi() = "s" }
@JvmInline value class SN(val v: String?)
@JvmInline value class VV(val v: S)
@JvmInline value class W<X>(val v: X)
@JvmInline value class WL<X>(val v: List<X>)

fun <T : I> i(t: T): T = t
fun <T : I> iN(t: T?): T? = t
fun plainI(t: I): I = t
fun plainIN(t: I?): I? = t
fun <T : S> s(t: T): T = t
fun <T : S> sN(t: T?): T? = t
fun plainS(t: S): S = t
fun plainSN(t: S?): S? = t
fun <T : SN> sn(t: T): T = t
fun <T : SN> snN(t: T?): T? = t
fun <T : VV> vv(t: T, u: T?): T = t
fun <T : I?> bn(t: T): T = t
fun <T : S?> bns(t: T): T = t
fun <T : S?> dnn(t: T & Any): T & Any = t
fun <T : S, U : T> chain(u: U, t: T): U = u
fun <T : S, U : T> chainN(u: U?, t: T): U? = u
fun <T : I, U : T> chainI(u: U, t: T): U = u
fun <T> two(t: T): String where T : S, T : Iface = t.hi()
fun <T> two2(t: T): String where T : Iface, T : S = t.hi()
fun <T : W<String>> w(t: T): T = t
fun <T : W<Int>> wi(t: T): T = t
fun <T : WL<String>> wl(t: T): T = t
fun <T : Result<Int>> res(t: T): T = t
fun plainRes(t: Result<Int>): Result<Int> = t
fun <T : S> ret(): T? = null
fun <T : I> retI(): T? = null
fun <T : S> T.ext(): Int = v.length
val <T : S> T.prop: T get() = this
fun <T : S> arr(a: Array<T>, l: List<T>, vararg v: T): Int = a.size
fun <T : I> arrI(a: Array<T>, vararg v: T): Int = a.size
fun <T : S> dflt(a: T, b: T = a, c: T? = b, d: Int = 1): T = b
fun <T : I> dfltI(a: T, b: T = a, c: T? = b, d: Int = 1): T = b
fun <T : S, U : T> dfltC(a: U, b: U = a): T = b
fun plainDfltI(a: I, b: I = a, c: I? = b): I = b
fun <T : S> lam(t: T, f: (T) -> T): T = f(t)
inline fun <T : I> lamI(t: T, f: (T) -> T): T = f(t)
suspend fun <T : I> susp(t: T): T = t
suspend fun <T : S> suspS(t: T): T = t
inline fun <reified T : I> cast(a: Any): T = a as T
fun <T : I> ucast(a: Any): T = a as T
fun <T : S> isEq(a: T, b: T): Boolean = a == b
class C<T : S, J : I>(val a: T, var b: J, var c: T?, @JvmField val d: Int) {
  fun m(t: T): T = t
  fun only(): T = a
  fun onlyI(): J = b
  lateinit var l: List<T>
  companion object { @JvmStatic fun <T : S> st(t: T): T = t }
}
class CD<T : I>(val a: T, val b: T = a)
data class D<T : S, J : I>(val a: T, val b: J, val n: J?)
@JvmInline value class X<T : S>(val x: T)
@JvmInline value class XI<T : I>(val x: T)
fun <T : S> takeX(x: X<T>, y: X<T>?): X<T>? = y
fun <T : I> takeXI(x: XI<T>, y: XI<T>?): XI<T>? = y
interface G<T> { fun f(t: T): T; val q: T; fun d(t: T, u: T): T }
abstract class B<T : I> : G<T> { override fun d(t: T, u: T): T = u; override fun f(t: T): T = t }
class Fx : B<I>() { override fun f(t: I): I = t; override val q: I = I(1) }
class K<T : S>(override val q: T) : G<T> { override fun d(t: T, u: T): T = u; override fun f(t: T): T = t }
class KP(override val q: S) : G<S> { override fun d(t: S, u: S): S = u; override fun f(t: S): S = t }
open class O<T : S>(open val z: T) { open fun m(t: T): T = t; open fun r(): T = z }
class Ov : O<S>(S("")) { override val z: S get() = S("x"); override fun m(t: S): S = t; override fun r(): S = z }
interface Num { fun n(): Any; fun h(): Iface }
class NumOf<T : I>(val t: T) : Num { override fun n(): T = t; override fun h(): T = t }

fun <T : I?> dnnI(t: T & Any): T & Any = t
fun <T : S?> bnsN(t: T?): T? = t
fun <T : SN> dSN(t: T, u: T = t): T = u
fun plainDSN(t: SN, u: SN = t): SN = u
fun <T : S?> dSq(t: T, u: T = t): T = u
fun <T : I?> dIq(t: T, u: T = t): T = u
fun <T : W<Int>> dW(t: T, u: T = t): T = u
fun <T : UInt> dU(t: T, u: T = t): T = u
fun <T : Result<Int>> dR(t: T, u: T = t): T = u
fun plainW(t: W<Int>): W<Int> = t
fun <T : S?, U : T> cq(u: U): U = u
fun <T : S, U : T?> cq2(u: U): U = u
fun <T : I, U : T?> cq3(u: U): U = u
suspend fun <T : I> sd(t: T, u: T = t): T = u
suspend fun <T : S> sd2(t: T, u: T = t): T = u
fun interface Sam<T> { fun go(t: T): T }
fun interface SamB<T : S> { fun go(t: T): T }
fun <T : I> dn(t: T): T = t
class Ctor<T : S> @JvmOverloads constructor(val a: T, val b: T = a, val l: Long = 1)
interface P<T : S> { val a: T; fun d(t: T, u: T = t): T = u; var m: T }
class PI<T : S>(override val a: T, override var m: T) : P<T>

@JvmInline value class WA<X : Any>(val v: X)
@JvmInline value class VI(val v: I)
@JvmInline value class VSN(val v: SN)
@JvmInline value class IN(val v: Int?)
@JvmInline value class TI<T : Int>(val v: T)
@JvmInline value class TI2<T : I>(val v: T)
fun a1(t: I = I(1)): Any = t
fun a2(t: S = S("")): Any = t
fun a3(t: SN = SN(null)): Any = t
fun a4(t: W<Int> = W(1)): Any = t
fun a5(t: WA<Int> = WA(1)): Any = t
fun a6(t: VI = VI(I(1))): Any = t
fun a7(t: VSN = VSN(SN(""))): Any = t
fun a8(t: IN = IN(null)): Any = t
fun a9(t: Result<Int> = Result.success(1)): Any = t
fun b1(t: TI<Int> = TI(1)): Any = t
fun b2(t: TI2<I> = TI2(I(1))): Any = t
fun b3(t: SN? = SN(null)): Any? = t
fun <T> b4(t: W<T>, u: W<T> = t): Any = u
suspend fun b5(t: SN = SN(null)): Any = t
data class DK(val x: SN, val y: I)
open class Op { open fun m(t: SN = SN(null)): Any = t }
interface If { fun m(t: SN = SN(null)): Any = t }
inline fun inl(t: SN = SN(null), f: () -> Unit): Any { f(); return t }
class Vm { fun e(t: Result<Int> = Result.success(1)) = t }
@JvmInline value class Mv(val v: Int) { fun e(t: SN = SN(null)): Any = t }
@JvmInline value class DefV(val v: SN = SN("d"))
fun <T : I?> c1(t: T = I(1) as T): Any? = t
fun <T : I> c2(t: T? = null): Any? = t
fun <T : VI> c3(t: T = VI(I(1)) as T): Any? = t
fun <T : I, U : T> c4(t: T, u: U = t as U): Any? = u
fun <T : SN, U : T> c5(t: T, u: U = t as U): Any? = u

// The members that classes get for Java's collections.
abstract class C1 : Collection<S>
abstract class C1I : Collection<I>
abstract class C1N : Collection<I?>
abstract class C1R : Collection<Result<Int>>
abstract class C2<T : S> : Collection<T>
abstract class C3 : List<S>
abstract class C4 : Set<I>
abstract class C6 : MutableCollection<S>
abstract class C7 : MutableList<I>
abstract class C8<K : S, V : I> : MutableMap<K, V>
abstract class C9 : Map.Entry<S, I>
abstract class C10 : MutableMap.MutableEntry<S, I>
class A1(val l: List<S>) : AbstractList<S>() { override val size: Int get() = l.size; override fun get(index: Int): S = l[index] }
class A3 : ArrayList<S>()
class A4 : HashMap<S, I>()
class A7(val m: Map<S, I>) : AbstractMap<S, I>() { override val entries get() = m.entries }
class A8<T : S>(val l: List<T>) : AbstractList<T>() { override val size: Int get() = l.size; override fun get(index: Int): T = l[index] }
