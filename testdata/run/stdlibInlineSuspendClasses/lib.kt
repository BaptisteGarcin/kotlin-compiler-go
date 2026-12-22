package lib
import kotlin.coroutines.*
fun interface Sink<in T> { suspend fun emit(v: T) }
interface Task { fun go(): suspend () -> String }
interface STask { suspend fun go(): suspend () -> String }
suspend fun hop() {}
fun <T> blk(f: suspend () -> T): T { var r: Result<T>? = null; f.startCoroutine(Continuation(EmptyCoroutineContext) { r = it }); return r!!.getOrThrow() }
inline fun task(crossinline b: () -> (suspend () -> String)): Task = object : Task { override fun go() = b() }
inline fun stask(crossinline b: suspend () -> (suspend () -> String)): STask = object : STask { override suspend fun go(): suspend () -> String { hop(); return b() } }
// The class of the lambda in task's object is mk's file's.
inline fun mk(n: Int): Task = task { suspend { hop(); "mk$n" } }
inline fun mks(n: Int): STask = stask { suspend { hop(); "mks$n" } }
inline fun mkSink(n: Int, out: MutableList<String>): Task = task { val s = Sink<Any> { hop(); out.add("$it$n") }; suspend { s.emit("e"); out.toString() } }
inline fun <reified T> rtask(): Task = task { suspend { hop(); T::class.simpleName!! + listOf<Any>("a", 1).filter { it is T } } }
inline fun <reified T> deep(x: Any): suspend () -> String = { val f: suspend () -> Boolean = { hop(); x is T }; val g = suspend { val h = object { suspend fun q(): String { hop(); return (x is T).toString() } }; h.q() }; "${f()}${g()}" }
inline fun <reified T, reified U> pair(x: Any): suspend () -> String = { deep<T>(x)() + "/" + deep<U>(x)() }
inline fun <reified T> fin(x: Any, out: MutableList<Any>): Int { try { return out.size } finally { out.add(suspend { hop(); x is T }) } }
inline fun <reified T> inObj(x: Any): Task = object : Task { override fun go(): suspend () -> String = { hop(); "io" + (x is T) } }
inline fun plainObj(x: Any): Task = object : Task { override fun go(): suspend () -> String = { hop(); "po" + x } }
inline val <reified T> T.acc: suspend () -> String get() = { hop(); "acc" + T::class.simpleName + this }
suspend fun target(a: Any): String { hop(); return "t$a" }
inline fun <reified T> ref(): suspend (Any) -> String = if (T::class == String::class) ::target else { a -> "no" + (a is T) }
abstract class Base(val tag: String) {
    inline fun <reified T> member(x: Any): suspend () -> String = { hop(); tag + (x is T) }
    inline fun plain(x: Any): suspend () -> String = { hop(); tag + x }
    inline fun obj(x: Any): Task = task { suspend { hop(); tag + x } }
}
class Impl(t: String) : Base(t) { fun own() = blk { member<Int>(1)() + plain(2)() + obj(3).go()() } }
interface Src<out T> { suspend fun collect(s: Sink<T>) }
inline fun <T> unsafe(crossinline b: suspend Sink<T>.() -> Unit): Src<T> = object : Src<T> { override suspend fun collect(s: Sink<T>) { s.b() } }
inline fun <T, R> Src<T>.trans(crossinline t: suspend Sink<R>.(T) -> Unit): Src<R> = unsafe { collect { v -> hop(); t(v) } }
inline fun <reified T> isA(): suspend (Any) -> Boolean = { it is T }
inline fun <reified T> sinkOf(out: MutableList<String>): Sink<Any> = Sink { v -> out.add("${v is T}") }
inline fun <reified T> Src<Any>.only(): Src<T> = trans { v -> if (v is T) emit(v) }
class Box(val tag: String) {
    inline fun <T> Src<T>.tagged(crossinline f: (T) -> String): Src<String> = unsafe { this@tagged.collect { v -> emit(tag + f(v)) } }
}
fun <T> of(vararg xs: T): Src<T> = unsafe { for (x in xs) emit(x) }
fun <T> Src<T>.list(): List<T> = blk { val l = ArrayList<T>(); collect { l.add(it) }; l }
