class C<T> {
    fun <T> g() {
        T // ERROR none of the 2 candidates for 'T' is applicable
    }
}

fun <X> generic(x: X): X = x
fun <R> runLike(f: () -> R): R = f()

fun use() {
    runLike<String> { ::generic } // ERROR inapplicable candidate: ::generic
}
