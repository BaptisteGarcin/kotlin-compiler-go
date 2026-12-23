// Signatures of the methods for the suspend bodies an interface inherits
// from a generic one (TestSignatures).
package si
interface Src<T> {
    suspend fun same(z: T): T = z
    suspend fun list(k: Int, z: List<T>): Map<String, T> = emptyMap()
    suspend fun defaults(z: T, n: Int = 1): List<T> = listOf(z)
    suspend fun List<T>.ext(b: T): T = b
    suspend fun <R : Any> own(z: T, r: R): R = r
}
interface StrSrc : Src<String>
interface IntSrc : Src<Int>
interface MidSrc<U> : Src<List<U>>
interface DeepSrc : MidSrc<String>
