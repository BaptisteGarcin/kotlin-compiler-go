import kotlin.coroutines.*
import lib.*


open class AppHolder<T : S>(override val a: T) : Holder<T, I>(a, d = I(1)) {
    override fun member(t: T, u: T): T = super.member(u, t)
    open fun more(t: T, u: T = a): String = t.s + u.s
}
class SHolder(a: S) : Holder<S, I>(a, a, I(2)) { override fun member(t: S, u: S): S = S(super.member(t, u).s + "!"); override val a: S get() = S(super.a.s + "+") }
open class AppFn<T : I>(override val q: T) : Fn<T> { override fun f(t: T): T = if (t.i < q.i) q else t }
class IFn : Fn<I> { override fun f(t: I): I = I(t.i * 2); override val q: I = I(5) }
open class AppGeneric<T : S>(override val q: T) : Generic<T> { override fun f(t: T): T = q }
class ByFn<T : I>(f: Fn<T>) : Fn<T> by f
open class AppPlainFn : PlainFn

// What use/ calls and extends, without the library's types.
@JvmInline value class Num(val i: Int)
@JvmInline value class Str(val s: String)
@JvmInline value class Opt(val s: String?)
@JvmInline value class OptOpt(val s: Opt)
@JvmInline value class Box<X>(val x: X)
interface Erased<T> { fun f(t: T): T; val q: T; fun d(t: T, u: T = t): T = u }
fun <T> callErased(f: Erased<T>, t: T): String = "${f.f(t)} ${f.q} ${f.d(t)} ${f.d(t, f.q)}"
fun <T : Num> appSame(t: T): T = t
fun <T : Str> appSameS(t: T): T = t
fun <T : Num> appDefaults(a: T, b: T = a, n: T? = null, l: Long = 1): String = "$a $b $n $l"
fun <T : Opt> appDefaultsSN(a: T, b: T = a, n: T? = null): String = "$a $b $n"
fun appPlain(a: Opt = Opt(null), b: Box<Int> = Box(1), c: Result<Int> = Result.success(2), d: OptOpt = OptOpt(a), e: Num = Num(3), f: Str = Str("f"), g: Opt? = null): String = "$a $b $c $d $e $f $g"
suspend fun <T : Num> appSuspending(t: T, u: T = t): T = u
suspend fun appPlainSuspending(t: Opt = Opt("s"), r: Result<Int> = Result.success(5)): String = "$t $r"
data class AppData<T : Str, J : Num>(val a: T, val b: T?, val j: J)
data class AppPlainData(val a: Opt, val r: Result<Int>, val i: Num, val w: Box<Int> = Box(4))
interface Face<T : Str> { fun go(t: T): T; fun twice(t: T, u: T = t): String = go(t).s + go(u).s }
interface AppPlainFace { fun d(t: Opt = Opt("d"), r: Result<Int> = Result.success(0)): String = "$t $r" }
class AppPlainClass(val a: Opt = Opt("a"), val r: Result<Int> = Result.success(1), val w: Box<String> = Box("w"))
open class Base<T : Str>(open val a: T, var n: T? = null) {
    open fun member(t: T, u: T = t): T = if (t.s > a.s) t else u
    open fun more(t: T, u: T = a): String = t.s + u.s
    fun call(t: T): String = "${member(t)} ${member(t, a)} ${more(t)} $a $n"
}
class Fixed(a: Str) : Base<Str>(a) { override fun member(t: Str, u: Str): Str = Str(super.member(t, u).s + "!"); override val a: Str get() = Str(super.a.s + "+") }
open class Bounded<T : Num>(override val q: T) : Erased<T> { override fun f(t: T): T = q }
@JvmInline value class Value<T : Num>(val s: T) { fun next(): Int = s.i + 1 }
fun <T : Num> value(t: T): Value<T> = Value(t)
fun <T : Num> unvalue(w: Value<T>, n: Value<T>? = null): String = "${w.s} ${n?.s} ${w.next()}"
@JvmInline value class AppDef(val s: Opt = Opt("def")) { fun or(o: Opt = s): String = "$o" }

fun run(b: suspend () -> Unit) = b.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() })

fun main() {
    println("${same(I(1))} ${sameS(S("a"))} ${sameSN(SN(null))} ${sameR(Result.success(1))} ${sameU(3u)} ${orNull(I(1), true)} ${orNull(I(1), false)} ${orNullS(S("a"), true)} ${orNullS(S("a"), false)}")
    println("${nullable(S("a"), null)} ${nullable<S?>(null, S("b"))} ${chain(I(5), I(3))} ${S("x").twice} ${I(3).property}")
    I(3).property = I(4)
    println("${defaults(I(1))} | ${defaults(I(1), I(2))} | ${defaults(I(1), c = null, d = 4)} | ${defaultsS<S, S>(S("a"))} | ${defaultsS(S("a"), S("b"), u = S("u"))}")
    println("${defaultsSN(SN(null))} | ${defaultsSN(SN("a"), SN(null))} | ${defaultsSN(SN("a"), c = null)}")
    println("${plain()} | ${plain(SN("x"), W(9))} | ${plain(c = Result.success(7), d = SS(SN("y")))} | ${plain(e = I(4), f = S("z"), g = SN(null))}")
    println("${count(I(1), I(2))} ${Obj.static(S("a"))} ${Obj.static(S("a"), S("b"))}")
    println("${Holder(S("a"), d = I(1)).call(S("b"))} | ${Holder(S("a"), S("n"), I(3), I(4)).call(S("b"))} | ${AppHolder(S("c")).call(S("a"))} | ${SHolder(S("c")).call(S("d"))} | ${AppHolder(S("c")).more(S("d"))}")
    println("${Plain().a} ${Plain(SN(null)).a} ${Plain(r = Result.success(3)).r} ${Plain(w = W("v")).w}")
    println("${Data(S("a"), I(1))} ${Data(S("a"), I(1)).copy(j = I(4))} ${Data(S("a"), I(1), I(3)).copy(a = S("b"))} ${Data(S("a"), I(1)) == Data(S("a"), I(1))}")
    println("${PlainData(SN(null), Result.success(1), I(2))} ${PlainData(SN("a"), Result.success(1), I(2)).copy(r = Result.success(3))} ${PlainData(SN("a"), Result.success(1), I(2)).copy(a = SN(null), w = W(8))}")
    println("${useFn(AppFn(I(3)), I(2))} | ${useFn(IFn(), I(2))} | ${useFn(ByFn(IFn()), I(2))} | ${useGeneric(AppGeneric(S("q")), S("t"))}")
    println("${AppPlainFn().d()} | ${AppPlainFn().d(SN(null))} | ${AppPlainFn().d(r = Result.success(4))}")
    println("${wrap(S("a"))} ${unwrap(wrap(S("a")))} ${unwrap(Wrapped(S("a")), Wrapped(S("b")))} ${wrap(S("a")).next()} ${wrap(S("a")).next(S("c"))} ${Def()} ${Def(SN(null))} ${Def().or()} ${Def().or(SN(null))}")
    run { println("${suspending(I(1))} ${suspending(I(1), I(2))} ${plainSuspending()} ${plainSuspending(SN(null))}") }
}
