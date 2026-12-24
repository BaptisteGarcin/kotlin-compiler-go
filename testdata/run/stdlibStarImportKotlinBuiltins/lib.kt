package lib

class List(val s: String) {
    override fun toString() = "lib.List($s)"

    companion object {
        override fun toString() = "lib.List.Companion"
    }
}

class Function<T, R>(val s: String) {
    override fun toString() = "lib.Function($s)"
}

class Any(val i: Int) {
    override fun toString() = "lib.Any($i)"
}

class Throwable(val i: Int) {
    override fun toString() = "lib.Throwable($i)"
}

class IntArray(val s: String) {
    override fun toString() = "lib.IntArray($s)"
}

class Array(val s: String) {
    override fun toString() = "lib.Array($s)"
}

fun interface Comparable {
    fun f(): Int
}

object Iterator {
    operator fun invoke(s: String) = "lib.Iterator($s)"
}

typealias Iterable = StringBuilder

class Cloneable {
    class Nested(val i: Int)
}

// Not a built-in class: the star import's comes first.
class Pair(val i: Int) {
    override fun toString() = "lib.Pair($i)"
}

class Owner {
    class Set(val s: String) {
        override fun toString() = "lib.Owner.Set($s)"
    }
}
