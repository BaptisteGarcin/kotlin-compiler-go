// Code kotlinc's grammar accepts and its FIR builder or checkers reject
// under names of their own, which kc's parser rejects: the file is
// recovered from psi's tree, and the code is kept, as FIR keeps it.

class C<T> {
    companion object {
        operator fun <T> invoke(name: String) = C<T>()
        val OK = ""
    }
    object Obj
    inner class Inner
}

typealias C2<T> = C<T>

// A qualifier with type arguments has no companion as its value.
fun typedQualifiers() {
    C<Int>.Companion.invoke("") // ERROR type arguments are only allowed on an outer class of an inner class: C
    C<Int>.invoke("") // ERROR unresolved reference: invoke
    val s: String = C2<String>.OK // ERROR unresolved reference: OK
    val o = C<Int>.Obj // ERROR nested C.Obj accessed via an instance reference
}

fun catchDefault() {
    try {
    } catch (e: Exception = Exception()) { // ERROR a catch parameter cannot have a default value
    }
}

fun loopModifiers(xs: IntArray) {
    for (private x in xs) { // ERROR modifier 'private' is not applicable to 'local variable'
        val s: String = x // ERROR type mismatch: inferred type is Int but String was expected
    }
}

fun whenSubjects(a: Any) {
    when (val y: Any) { // ERROR illegal variable declaration in 'when' subject
        is String -> y.length // ERROR variable 'y' must be initialized
    }
}

val x = object (val prop: Int) { // ERROR constructors are not allowed for objects
}

fun localExtension() {
    val String.count = 42 // ERROR local extension properties are not allowed
}

fun starVariance(xs: Array<out *>) { // ERROR modifier 'out' is not applicable to 'star projection'
}

fun <T> localAlias() {
    typealias X = T // ERROR The feature "local type aliases" is experimental
}

fun nullable(): Int? = null
fun Int.foo() {}

val ref = nullable()?::foo // ERROR this syntax is reserved for future use: safe callable references

fun lambdaReceiver() {
    1.{}() // ERROR no receiver can be passed to a value of type () -> Unit
}
