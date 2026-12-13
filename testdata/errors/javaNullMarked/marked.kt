// jSpecify's null-marked code, @NullMarked: its types that no annotation
// says the nullability of aren't platform types, as K2 reads them.

fun bounds(a: NM<String>, b: NM<String?>) {} // ERROR type argument is not within its bounds

fun members(m: NM<String>, s: String?) {
    m.s = null // ERROR inferred type is Nothing? but
    m.n = null
    m.u = null
    val a: String = m.n // ERROR type mismatch
    val b: String = m.u
    val c: NM<String> = m.self()
    m.put(null) // ERROR inferred type is Nothing? but
    m.putUnmarked(null)
    val d: String = m.get()
    val e: Int = m.unmarked() // ERROR type mismatch: inferred type is String! but Int was expected
    val f: Int = m.conflict() // ERROR type mismatch: inferred type is String but Int was expected
    NM.id<String?>(null) // ERROR type argument is not within its bounds
    // As in K2, a bound only nullability violates leaves the candidate
    // applicable, and the argument is held to the bound.
    NM.id<String?>( // ERROR type argument is not within its bounds
        null, // ERROR inferred type is Nothing? but
    )
    val g: Int = NM.Nested().s() // ERROR type mismatch: inferred type is String but Int was expected
}

fun nullableBound(b: NB<String?>, c: NB<String>) {
    b.put(null)
    val a: String = b.get() // ERROR type mismatch
    val d: String = c.get()
    val e: Any = NB.star().get() // ERROR type mismatch
}

fun raw() {
    NM.raw().put(null) // ERROR inferred type is Nothing? but
    NM.raw().putUnmarked(null)
}

class Eq : NM<String>() {
    override fun equals(other: Any?): Boolean = false
}

fun scopes() {
    Old.take(null) // ERROR inferred type is Nothing? but
    val a: Int = Old.s() // ERROR type mismatch: inferred type is String but Int was expected
    pm.PM.take(null) // ERROR inferred type is Nothing? but
}

// A star of a type parameter whose bound has a jSpecify annotation, in a
// signature that isn't null-marked, is a flexible out projection of the
// bound, which bounds a call's variable for it; in null-marked code, as
// NB.star()'s, and in Kotlin's signatures it stays a star.
fun takeStar(b: NB<*>) {}

fun forcedStars() {
    Stars.id(NB.make())
    val a: String = Stars.id(NB.star()) // ERROR inferred type is NB<out Any!>! but String was expected
    takeStar(NB.make()) // ERROR cannot infer type for type parameter 'T'
}

// Unmarked code's NM<? super String> is NM<in String!>, whose captured
// type's upper bound is T's, not null, as in K2: put takes no null.
fun lowerBounded() {
    NM.lower().put("")
    NM.lower().put(null) // ERROR inferred type is Nothing? but String was expected
}
