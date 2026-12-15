fun main() {
    ggetT<*>() // ERROR projections are not allowed on type arguments
    ggetT<out Any, in Int>() // ERROR projections are not allowed on type arguments
}
