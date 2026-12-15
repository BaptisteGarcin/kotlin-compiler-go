package foo

class X
object O

fun main() {
    java = null // ERROR inferred type is Nothing? but
    X = null // ERROR inferred type is Nothing? but
    X = 1 // ERROR type mismatch: inferred type is Int but Unit was expected
    java.lang.System = null // ERROR inferred type is Nothing? but
    foo.X = 1 // ERROR type mismatch: inferred type is Int but Unit was expected
    O = 1 // ERROR type mismatch: inferred type is Int but O was expected
    foo.O = null // ERROR inferred type is Nothing? but
    System() // ERROR it is private in 'System'
}
