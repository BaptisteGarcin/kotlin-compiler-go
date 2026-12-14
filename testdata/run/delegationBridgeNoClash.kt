// An own member, delegated or declared, that overrides an inherited one
// with another JVM signature bridges it: no clash with the other supertype.
interface Base1<T> { fun foo(a: T): String }
open class Base2Impl<T> { open fun foo(a: String): String = "base2" }
class Impl : Base1<String> { override fun foo(a: String): String = "impl " + a }

class Test3(x: Base1<String>) : Base2Impl<Int>(), Base1<String> by x

class Test4 : Base2Impl<Int>(), Base1<String> {
    override fun foo(a: String): String = "test4 " + a
}

fun main() {
    println(Test3(Impl()).foo("a"))
    val b: Base1<String> = Test3(Impl())
    println(b.foo("b"))
    println(Test4().foo("c"))
    val c: Base1<String> = Test4()
    println(c.foo("d"))
    val d: Base2Impl<Int> = Test4()
    println(d.foo("e"))
}
