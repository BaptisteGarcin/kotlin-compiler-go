// An inline parameter passed on to an inline operator or infix function,
// b + block, b[block] = v, and one whose name the body declares again.
import kotlin.coroutines.*
class B(val s: String = "") { override fun toString() = s }
inline operator fun B.plus(f: () -> String) = B(s + f())
inline infix fun B.then(f: () -> String) = B(s + f() + ";")
inline operator fun B.get(i: Int, f: (Int) -> Int): Int = f(i) * 2
inline operator fun B.set(f: (Int) -> Int, v: Int) { println("set " + f(v)) }
inline operator fun B.minusAssign(f: () -> Unit) { f(); f() }
inline operator fun B.rangeTo(f: () -> Int): Int = f()
inline operator fun B.compareTo(f: () -> Int): Int = f()
inline fun chain(b: B, block: () -> String): B { var x = b + block; x += block; return x then block then block }
inline fun idx(b: B, block: (Int) -> Int): Int { b[block] = 3; return b[5, block] + 1 }
inline fun ma(b: B, block: () -> Unit) { b -= block }
inline fun rng(b: B, block: () -> Int) = "" + (b..block) + (b < block)
inline fun cross(crossinline block: () -> Unit): () -> Unit = { listOf(1).forEach { block -> print(block) }; block() }
inline fun cross2(crossinline block: () -> Unit): () -> Unit { val o = object { fun loc(block: Int): Int { return block } }; print(o.loc(6)); return { block() } }
inline fun notInvocable(block: () -> Unit) { listOf(1).forEach { block -> print(block); block() } }
inline fun notInvocable2(crossinline block: () -> Unit): () -> Unit = { val block = 4; print(block); block() }
operator fun Int.invoke(s: String) { print("inv$this$s") }
inline fun extInvoke(block: () -> Unit) { run { val block = 5; block("q"); block.invoke("z") }; block() }
inline fun dow(block: () -> Unit) { do { val block = 1; print(block) } while (block > 1); block() }
inline fun selfInit(block: () -> Int): Int { run { val block = block(); print(block) }; return block() }
inline fun tmpl(block: () -> Unit) { run { val block = 1; println("$block ${block + 1}") }; block() }
inline fun deflt(block: () -> Unit = { val block = 3; println(block) }) { block() }
suspend fun s(n: Int): String = suspendCoroutine { it.resume("s$n") }
suspend fun sus(): String { var n = 0; val r = chain(B("a")) { s(n++) }; ma(r) { print(s(9)) }; return r.toString() }
inline fun idxPlus(a: Array<B>, block: () -> String) { a[0] += block }
fun early(b: B): String { chain(b) { return "early" }; return "late" }
fun main() {
    var n = 0
    println(chain(B("b")) { "x" + n++ })
    println(idx(B()) { it + 1 })
    val q = arrayOf(B("0")); idxPlus(q) { "p" }; println(q[0]);
    ma(B()) { print("m") }
    println(rng(B()) { -1 })
    cross { println("c") }(); cross2 { println("d") }()
    notInvocable { println("ni") }; notInvocable2 { println("nj") }()
    extInvoke { println("e") }; dow { println("w") }; println(selfInit { ++n }); tmpl { println("t") }; deflt()
    println(early(B()))
    ::sus.startCoroutine(Continuation(EmptyCoroutineContext) { println(it) })
}
