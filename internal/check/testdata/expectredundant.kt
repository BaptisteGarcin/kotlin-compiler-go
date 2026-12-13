// The redundant visibility modifiers and Unit return types of expect
// declarations, as kotlinc reports them in a common source set (with
// the actual declarations in another).

package p

internal expect class W<V>(value: V) {
    public fun get(): V // REDUNDANT_VISIBILITY_MODIFIER
    fun set(value: V)
    internal fun x(): Unit // REDUNDANT_RETURN_UNIT_TYPE
}
expect class Pub {
    public fun a() // REDUNDANT_VISIBILITY_MODIFIER
    internal fun b()
    public val c: Int // REDUNDANT_VISIBILITY_MODIFIER
    public class N { public fun q() } // REDUNDANT_VISIBILITY_MODIFIER
}
public expect fun top(): Unit // REDUNDANT_VISIBILITY_MODIFIER REDUNDANT_RETURN_UNIT_TYPE
internal expect inline fun <T> probe(c: T): Unit // REDUNDANT_RETURN_UNIT_TYPE
expect fun top2(): kotlin.Unit // REDUNDANT_RETURN_UNIT_TYPE
expect interface I { public fun i() } // REDUNDANT_VISIBILITY_MODIFIER
internal class Plain { public fun a() {} } // REDUNDANT_VISIBILITY_MODIFIER
interface FC<T> { suspend fun emit(value: T) }
internal expect class SC<T> : FC<T> {
    public override suspend fun emit(value: T) // REDUNDANT_VISIBILITY_MODIFIER
    override fun toString(): String
    public override fun hashCode(): Int // REDUNDANT_VISIBILITY_MODIFIER
}

internal actual class W<V> actual constructor(value: V) {
    actual fun get(): V = TODO()
    actual fun set(value: V) {}
    internal actual fun x() {}
}
actual class Pub {
    actual fun a() {}
    internal actual fun b() {}
    actual val c: Int = 1
    actual class N { actual fun q() {} }
}
public actual fun top() {} // REDUNDANT_VISIBILITY_MODIFIER
@Suppress("NOTHING_TO_INLINE")
internal actual inline fun <T> probe(c: T) {}
actual fun top2() {}
actual interface I { actual fun i() }
internal actual class SC<T> : FC<T> {
    actual override suspend fun emit(value: T) {}
    actual override fun toString(): String = ""
    actual override fun hashCode(): Int = 0
}
