// A T smart cast to a value class V is a V & T: neither another type
// parameter's nor another class's, nor a reified type argument.
@JvmInline value class V(val s: String)
@JvmInline value class W(val s: String)
fun takeW(w: W) {}

fun <T, U> f(o: T, u: U): Map<T, T> {
    if (o is V) {
        val a: Map<U, U> = mapOf(o to o) // ERROR type mismatch: inferred type is Map<V & T & Any, V & T & Any> but Map<U, U> was expected
        val b: List<W> = listOf(o) // ERROR type mismatch: inferred type is List<V & T & Any> but List<W> was expected
        takeW(o) // ERROR type mismatch: inferred type is V & T & Any but W was expected
        o.nope // ERROR unresolved reference: nope
        val c: U = o // ERROR type mismatch: inferred type is V & T & Any but U was expected
        val d = arrayOf(o) // ERROR reified type parameter 'T' was inferred to the intersection
        return mapOf(o to u) // ERROR type mismatch: inferred type is Map<V & T & Any, U> but Map<T, T> was expected
    }
    o.s // ERROR unresolved reference: s
    return mapOf(o to o)
}
