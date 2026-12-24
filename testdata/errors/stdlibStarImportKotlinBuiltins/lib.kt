package lib

class List(val s: String) {
    val own = 1

    companion object {
        fun of() = 1
    }
}

class Function<T, R>(val s: String)

class Throwable(val i: Int) {
    val own = 1
}

enum class Annotation { A }

object Iterator {
    val own = 1
}

class Cloneable {
    class Nested(val i: Int)
}
