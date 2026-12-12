// A call of a method of a Java superclass that Kotlin can't see is
// INVISIBLE_REFERENCE in K2, with or without a receiver, not unresolved.
import p.*

class K : J.C() {
    fun test() {
        sam(null) // ERROR cannot access 'sam': it is private in 'J.C'
        this.sam(null) // ERROR cannot access 'sam': it is private in 'J.C'
        pkg(1) // ERROR cannot access 'pkg': it is package-private in 'J.C'
        pub()
        nothing() // ERROR unresolved reference: nothing
    }
}

fun test(k: K) {
    k.sam(null) // ERROR cannot access 'sam': it is private in 'J.C'
    k.pub()
}
