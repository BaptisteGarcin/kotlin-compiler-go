// A candidate of an inner level of scope that doesn't apply once its type
// variables are inferred gives way to one of an outer level that does, as
// in K2's tower: one whose variable is out of its bounds, or would be
// inferred into an empty intersection.

interface A
interface B

abstract class Foo<T>
class Bar<T> : Foo<T>(), Comparable<Bar<T>> {
    override fun compareTo(other: Bar<T>) = 0
}

object Scope {
    fun <T : Comparable<T>, S : T> greater(x: Bar<in S>, other: Foo<T>) = "Scope.greater"

    object Nested {
        // S would be Bar<Long> & Long: Scope's greater infers without it.
        fun <T : Comparable<T>, S : T> greater(x: Bar<in S>, t: T) = "Nested.greater"
        fun test(b: Bar<Long>) = greater(b, b)
    }
}

object GoodOld {
    fun <T : Comparable<T>, S : T> greater(x: Bar<in S>, t: T) = "GoodOld.greater"

    object Nested {
        fun <T : Comparable<T>, S : T> greater(x: Bar<in S>, other: Foo<T>) = "GoodOld.Nested.greater"
        fun test(b: Bar<Long>) = greater(b, b)
    }
}

fun <T> foo(x: T, y: T) = "top-level foo"

object InObject {
    fun <T : A> foo(x: T, y: T) = "InObject.foo"
    fun test(a: A, b: B) = foo(a, b)
    fun both(a: A, a2: A) = foo(a, a2)
}

class InClass {
    fun <T : A> foo(x: T, y: T) where T : Any = "InClass.foo"
    fun test(a: A, b: B) = foo(a, b)
}

class O {
    fun <T : A> foo(x: T, y: T) = "member foo"
}

fun <T> O.foo(x: T, y: T) = "extension foo"

fun local(a: A, b: B): String {
    fun <T : A> foo(x: T, y: T) = "local foo"
    return foo(a, b)
}

fun main() {
    val a: A = object : A {}
    val b: B = object : B {}
    println(Scope.Nested.test(Bar()))
    println(GoodOld.Nested.test(Bar()))
    println(InObject.test(a, b))
    println(InObject.both(a, a))
    println(InClass().test(a, b))
    println(O().foo(a, b))
    println(O().foo(a, a))
    println(local(a, b))
}
