import java.util.Collections

object K {
    fun <T> e(): T? = null
    fun f(x: Int) = x
}

fun test() {
    Collections.emptyList // ERROR cannot infer type for type parameter 'T'
    Collections.emptyList<Int> // ERROR function invocation 'emptyList()' expected
    Collections.max // ERROR no value passed for parameter
    Math.abs // ERROR function invocation 'abs()' expected
    K.e // ERROR cannot infer type for type parameter 'T'
    K.f // ERROR function invocation 'f()' expected
}
