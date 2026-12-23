// kotlinc: -jvm-default=disable
// Lambdas, references and function values converted to fun interfaces
// whose bodies are in DefaultImpls classes, which their objects call.
fun interface N { fun one(): Long; fun n(): Long = one() }
fun interface M<T> { fun one(t: T): T; val p: T? get() = null; fun T.e(): T = one(this) }
fun interface SN { suspend fun one(): Long; fun n(): String = "sn" }
class K(private val z: Long) {
    private fun q() = z
    fun a() = N { q() + z }
    fun b(f: () -> Long) = N(f)
    fun c() = N(::q)
}
inline fun mk(crossinline f: () -> Long) = N { f() }
fun <T> e(m: M<T>, t: T): T = with(m) { t.e() }
fun main() {
    println(N { 1L }.n())
    println(K(4).a().n()); println(K(4).b { 9 }.n()); println(K(5).c().n())
    val y = 3L; println(mk { y }.n())
    val m = M<Int> { it + 1 }; println("${m.p} ${e(m, 4)} ${m.one(2)}")
    println(SN { 1L }.n())
    val n: N = { 2L } as? N ?: N { 7 }; println(n.n())
    val l = listOf<N>(N { 1 }, N { 2 }).map { it.n() }; println(l)
}
