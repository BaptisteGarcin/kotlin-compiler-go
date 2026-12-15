fun foo(i: Int) = i
fun foo(s: String) = s

fun <T> f(i: Int, c: Collection<T>): List<T> = TODO()
fun <T> f(a: Any, l: List<T>): Collection<T> = TODO()

fun <T> none(): List<T> = TODO()

fun h(r: () -> Unit, s: String) {}
fun h(r: () -> Unit, s: Int) {}

fun test() {
    foo(none()) // ERROR cannot infer type for type parameter 'T'
    f(1, none()) // ERROR cannot infer type for type parameter 'T'
    foo(listOf(1)) // ERROR none of the 2 candidates
    h({}, none()) // ERROR cannot infer type for type parameter 'T'
}
