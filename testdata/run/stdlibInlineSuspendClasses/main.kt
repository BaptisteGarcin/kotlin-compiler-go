// The classes of the suspend lambdas in inline functions, copied by other
// files, of other packages: the file of the function generates one, which
// the copies share, but for a copy with type arguments for reified type
// parameters, which has its own.

fun main() {
    println(v1.test())
    println(v2.test())
    println(v1.sources())
    println(v2.sources())
}
