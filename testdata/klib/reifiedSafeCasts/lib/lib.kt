// as? to a reified type parameter in the classes of objects and lambdas,
// which a copy in another module copies: null for a value of another type.
package lib

interface G { fun n(): Any? }
inline fun <reified T> obj(x: Any?): G = object : G { override fun n() = x as? T }
inline fun <reified T> lam(x: Any?): () -> Any? = { x as? T }
inline fun <reified A, reified B> two(x: Any?): G = object : G {
    val a = x as? A
    override fun n(): Any? { for (i in 0..1) { val b = x as? B ?: continue; return "$a $b $i ${x as? A}" }; return a }
}
inline fun <reified T> through(x: Any?): G = obj<T>(x)
interface S { suspend fun s(): Any? }
inline fun <reified T> susp(x: Any?, crossinline f: () -> Any?): S = object : S {
    override suspend fun s(): Any? { val v = x as? T; one(); return listOf(v, f()) }
}
suspend fun one() = 1
