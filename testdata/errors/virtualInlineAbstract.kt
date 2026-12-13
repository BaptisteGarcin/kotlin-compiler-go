// An abstract inline member has no body for a call to copy: kotlinc's JVM
// back end fails on the call, which kc reports as not supported.
abstract class Abstract {
    @Suppress("DECLARATION_CANT_BE_INLINED", "NOTHING_TO_INLINE")
    abstract inline fun f(): Int
}

fun call(a: Abstract) = a.f() // ERROR calls of abstract inline functions are not supported
