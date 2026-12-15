import p1.*
import p2.*

fun test(a: A) { // ERROR every classifier named A is deprecated with level HIDDEN
    a.v1 // ERROR unresolved reference: v1
}
