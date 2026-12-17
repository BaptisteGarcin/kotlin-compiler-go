inner class Top // ERROR modifier 'inner' is not applicable to 'top level class'

object O {
    inner class InObject // ERROR modifier 'inner' is not applicable inside an object or an interface
}

class Outer {
    inner class Inner
    class Nested {
        fun make() = Inner() // ERROR of non-inner class cannot be used as receiver
    }
    class NestedDefault(val i: Any = Inner()) // ERROR of non-inner class cannot be used as receiver
}

class G<T> {
    inner class I
}

fun f(i: G<Int>.I, j: G.I) {} // ERROR one type argument expected for class G

open class Outer2 {
    open inner class Inner
    class Nested : Inner() // ERROR of non-inner class cannot be used as receiver
    class Nested2 : Inner {
        constructor() // ERROR explicit 'this' or 'super' call is required
    }
}

fun outside() = object : Outer2.Inner() {} // ERROR constructor of inner class Outer2.Inner can be called only with receiver of containing class
