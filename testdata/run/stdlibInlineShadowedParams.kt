// An inline function whose body declares another variable of the name of
// one of its inline parameters still inlines the lambdas passed for it:
// they can return from the caller, and suspend in a suspend one.
import kotlin.coroutines.*
interface Q { fun q(): Int }
inline fun lam(xs: List<Int>, block: () -> Unit) { xs.forEach { block -> print(block) }; block() }
inline fun lamPlain(block: () -> Unit) { val g = { block: Int -> block + 1 }; print(g(1)); block() }
inline fun local(block: () -> Unit) { run { val block = 3; print(block) }; block() }
inline fun localFn(block: () -> Unit) { run { val block = { print("L") }; block.invoke(); block() }; block() }
inline fun destr(block: () -> Unit) { run { val (block, y) = 1 to 2; print(block + y) }; block() }
inline fun destrLam(block: () -> Unit) { listOf(1 to 2).forEach { (block, y) -> print(block + y) }; block() }
inline fun forv(block: () -> Unit) { for (block in 1..2) print(block); block() }
inline fun forDestr(block: () -> Unit) { for ((block, z) in listOf(1 to 2)) print(block + z); block() }
inline fun catchv(block: () -> Unit) { try { error("x") } catch (block: Exception) { print(block.message) }; block() }
inline fun objm(block: () -> Unit) { val o = object : Q { override fun q(): Int { val block = 5; return block } }; print(o.q()); block() }
inline fun objp(block: () -> Unit) { val o = object { fun q(block: Int) = block }; print(o.q(7)); block() }
inline fun whenv(block: () -> Unit) { when (val block = 1 + 1) { 2 -> print(block) else -> {} }; block() }
inline fun anon(block: () -> Unit) { val f = fun(block: Int): Int { return block }; print(f(8)); block() }
class C { val block = 9; inline fun member(block: () -> Unit) { print(this.block); block() } }
fun t(n: Int): String {
    when (n) {
        0 -> lam(listOf(1)) { return "r0" }
        1 -> lamPlain { return "r1" }
        2 -> local { return "r2" }
        3 -> localFn { return "r3" }
        4 -> destr { return "r4" }
        5 -> destrLam { return "r5" }
        6 -> forv { return "r6" }
        7 -> forDestr { return "r7" }
        8 -> catchv { return "r8" }
        9 -> objm { return "r9" }
        10 -> objp { return "r10" }
        11 -> whenv { return "r11" }
        12 -> anon { return "r12" }
        13 -> C().member { return "r13" }
    }
    return "no"
}
suspend fun s(): Int = suspendCoroutine { it.resume(4) }
suspend fun ss(): Int { var r = 0; lam(listOf(1)) { r = s() }; forv { r += s() }; return r }
fun main() {
    for (i in 0..13) println(t(i))
    ::ss.startCoroutine(Continuation(EmptyCoroutineContext) { println(it) })
}
