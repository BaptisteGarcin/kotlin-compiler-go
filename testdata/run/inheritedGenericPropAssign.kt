// A simple name assigns an inherited generic property with the type
// this class sees it with: v of a B<String> is a String?.
open class B<T> {
    var v: T? = null
}

class InInit : B<String>() {
    init {
        v = "init"
    }
}

class InMethod : B<String>() {
    fun set() {
        v = "method"
    }
}

class Compound : B<String>() {
    init {
        v = "a"
        v += "b"
    }
}

open class Outer<K> {
    open inner class Inner<L> {
        var x: L? = null
    }
}

class Sub : Outer<Int>() {
    inner class Leaf : Inner<String>() {
        init {
            x = "inner"
        }
    }
}

fun main() {
    println(InInit().v)
    val m = InMethod()
    m.set()
    println(m.v)
    println(Compound().v)
    println(Sub().Leaf().x)
}
