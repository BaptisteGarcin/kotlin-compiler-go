class L<T>

fun <T, Q> L<T>.m(f: (T) -> Q): Int = 1
fun <A, B> String.two(a: A): B = null!!

fun <T> g(t: T, f: (T) -> Int) {
    t.m(f) // ERROR cannot infer type for type parameter 'Q'
}

fun h(s: Int, f: (Int) -> Int) {
    s.m(f) // ERROR cannot infer type for type parameter 'T'
    val b: Int = 1.two(1) // ERROR cannot infer type for type parameter 'A'
    1.two<Int, Int>(1) // ERROR which needs a receiver of type String
}
