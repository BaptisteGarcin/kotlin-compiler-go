// Type parameters bounded by a value class, <T : V>, are the class's
// underlying values in descriptors, and mangle names, and name$default
// takes a value boxed whose class can't hold null for an omitted one,
// across modules compiled by kc and by kotlinc.
package lib

@JvmInline value class I(val i: Int)
@JvmInline value class S(val s: String)
@JvmInline value class SN(val s: String?)
@JvmInline value class SS(val s: SN)
@JvmInline value class W<X>(val x: X)

fun <T : I> same(t: T): T = t
fun <T : S> sameS(t: T): T = t
fun <T : SN> sameSN(t: T): T = t
fun <T : Result<Int>> sameR(t: T): T = t
fun <T : UInt> sameU(t: T): T = t
fun <T : I> orNull(t: T, b: Boolean): T? = if (b) t else null
fun <T : S> orNullS(t: T, b: Boolean): T? = if (b) t else null
fun <T : S?> nullable(t: T, n: T?): T? = n ?: t
fun <T : I, U : T> chain(u: U, t: T): Int = u.i - t.i
fun <T : I> defaults(a: T, b: T = a, c: T? = b, d: Int = 1): String = "$a $b $c $d"
fun <T : S, U : T> defaultsS(a: T, b: T = a, c: T? = b, u: U? = null): String = "$a $b $c $u"
fun <T : SN> defaultsSN(a: T, b: T = a, c: T? = b): String = "$a $b $c"
fun plain(a: SN = SN(null), b: W<Int> = W(1), c: Result<Int> = Result.success(2), d: SS = SS(a), e: I = I(3), f: S = S("f"), g: SN? = null): String = "$a $b $c $d $e $f $g"
val <T : S> T.twice: String get() = s + s
var <T : I> T.property: T
    get() = this
    set(v) { println("set $v") }
suspend fun <T : I> suspending(t: T, u: T = t): T = u
suspend fun plainSuspending(t: SN = SN("s"), r: Result<Int> = Result.success(5)): String = "$t $r"
fun <T : I> count(vararg t: T): Int = t.size

open class Holder<T : S, J : I>(open val a: T, var n: T? = null, val d: J, val e: J = d) {
    open fun member(t: T, u: T = t): T = if (t.s > a.s) t else u
    fun call(t: T): String = "${member(t)} ${member(t, a)} $a $n $d $e"
}
class Plain(val a: SN = SN("a"), val r: Result<Int> = Result.success(1), val w: W<String> = W("w"))
data class Data<T : S, J : I>(val a: T, val j: J, val n: J? = null)
data class PlainData(val a: SN, val r: Result<Int>, val i: I, val w: W<Int> = W(4))
interface Fn<T : I> { fun f(t: T): T; val q: T; fun d(t: T, u: T = t): Int = t.i + u.i }
interface PlainFn { fun d(t: SN = SN("d"), r: Result<Int> = Result.success(0)): String = "$t $r" }
interface Generic<T> { fun f(t: T): T; val q: T; fun d(t: T, u: T = t): T = u }
fun <T : I> useFn(f: Fn<T>, t: T): String = "${f.f(t)} ${f.q} ${f.d(t)} ${f.d(t, f.q)}"
fun <T> useGeneric(f: Generic<T>, t: T): String = "${f.f(t)} ${f.q} ${f.d(t)} ${f.d(t, f.q)}"
object Obj { @JvmStatic fun <T : S> static(t: T, u: T = t): T = u }

@JvmInline value class Wrapped<T : S>(val s: T) { fun next(o: T = s): String = s.s + o.s }
fun <T : S> wrap(t: T): Wrapped<T> = Wrapped(t)
fun <T : S> unwrap(w: Wrapped<T>, n: Wrapped<T>? = null): String = "${w.s} ${n?.s}"
@JvmInline value class Def(val s: SN = SN("def")) { fun or(o: SN = s): String = "$o" }
