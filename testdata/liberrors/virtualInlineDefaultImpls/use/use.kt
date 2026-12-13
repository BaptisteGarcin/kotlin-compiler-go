import lib.Walker

fun sum(w: Walker): Int {
    var n = 0
    w.walk { n += it } // ERROR it is an inline member of an interface compiled without JVM default methods
    return n
}
