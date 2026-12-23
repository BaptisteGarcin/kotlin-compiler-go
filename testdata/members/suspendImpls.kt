// The members that call the suspend bodies an interface or a class
// inherits from a generic interface: they take the type arguments of the
// supertype, and the continuation last (TestMembers).
package si

interface Src<T> {
    suspend fun mid(k: Int, z: T): Int = k
    suspend fun same(z: T): T = z
    suspend fun defaults(z: T, n: Int = 1): T = z
    suspend fun list(z: List<T>, l: Long): T = z[0]
    suspend fun unit(z: T) {}
    suspend fun T.ext(b: Long): String = "$b"
    suspend fun <R> own(z: T, r: R): R = r
}

interface StrSrc : Src<String>
interface IntSrc : Src<Int>
interface NullableSrc : Src<Int?>
interface MidSrc<U> : Src<List<U>>
interface DeepSrc : MidSrc<String>
interface BoundSrc<V : CharSequence> : Src<V>

class StrImpl : StrSrc
class IntImpl : IntSrc
class DeepImpl : DeepSrc
class DirectImpl : Src<String>
abstract class AbsImpl<V : Any> : Src<V>
class ConcImpl : AbsImpl<String>()
class OverImpl : StrSrc { override suspend fun mid(k: Int, z: String): Int = 1 }

interface PlainSrc { suspend fun x(a: String): Int = 1 }
interface SubPlainSrc : PlainSrc
