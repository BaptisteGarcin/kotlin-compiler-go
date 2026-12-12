// T::class of a reified T is a KClass<T & Any>, and T::class.java both a
// Class<T> and a Class<T & Any>, as in K2. Of a T that isn't reified, a
// class named T in scope wins, as in K2 (KT-63377).
import kotlin.reflect.KClass

inline fun <reified T> a(): KClass<T & Any> = T::class
inline fun <reified T> b(): Class<T> = T::class.java
inline fun <reified T> c(): Class<T & Any> = T::class.java
inline fun <reified T : Any> d(): KClass<T> = T::class

class Outer {
    class T
    fun <T> bar(): KClass<Outer.T> = T::class
    inline fun <reified T> foo(): KClass<Outer.T> = T::class // ERROR type mismatch
}

class Owner<T> {
    class T
    fun baz(): KClass<Owner.T> = T::class
}

fun <U> noClass() = U::class // ERROR cannot use 'U' as reified type parameter
