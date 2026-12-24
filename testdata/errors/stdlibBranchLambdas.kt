// The lambdas that are branches of a call's argument, which take their
// parameters' types from the call: their errors are their own.
fun <T> one(t: T): T = t
fun <T, R> two(t: T, f: (T) -> R): R = f(t)

fun test(b: Boolean, l: List<String>) {
    one(if (b) { { it } } else { { 1 } }) // ERROR unresolved reference: it
    two("a", if (b) { { it.foo } } else { { it.length } }) // ERROR unresolved reference: foo
    l.map(if (b) { { it.length } } else { { it.size } }) // ERROR unresolved reference: size
    val s: String = two("a", if (b) { { it.length } } else { { "x" } }) // ERROR type mismatch: inferred type is Int but String was expected
    l.filter(if (b) { { it.length } } else { { true } }) // ERROR type mismatch: inferred type is Int but Boolean was expected
}
