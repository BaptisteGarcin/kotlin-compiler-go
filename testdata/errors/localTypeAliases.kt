// kotlinc: -Xlocal-type-aliases
// Typealiases declared in a function's body and in a local class, with
// kotlinc's -Xlocal-type-aliases: as K2's, resolved where they are
// declared, and capturing the code's type parameters is an error.
open class Generic<T>
class Cell<C>(val x: C)
@Target(AnnotationTarget.TYPEALIAS)
annotation class Note(val s: String)

fun <T> captures(t: T) {
    class L
    typealias Before = Later // ERROR unresolved
    typealias Later = String
    typealias LT = L // ERROR captures outer type parameters: 'T'
    typealias GT = Generic<T> // ERROR captures outer type parameters: 'T'
    typealias C = Cell<T> // ERROR captures outer type parameters: 'T'
    typealias R = R // ERROR recursive
    val a = LT() // ERROR cannot infer type for type parameter 'T'
    val b = GT() // ERROR cannot infer type for type parameter 'T'
    val c: T = C(t).x
}

fun redeclared() {
    class A // ERROR conflicting declarations: A
    typealias A = String // ERROR conflicting declarations
    typealias B = Int // ERROR conflicting declarations: B
    typealias B = Long // ERROR conflicting declarations
    if (true) {
        typealias B = String // shadows
        val s: B = ""
    }
}

fun modifiers() {
    protected typealias P = String // ERROR modifier 'protected' is not applicable
}

fun inLocalClass() {
    class Local<T> {
        val prop = 0
        typealias N = Cell<String>
        @Note("$prop") // ERROR cannot be used as receiver
        typealias M = Int
        fun n(): N = Cell("")
    }
}
