// kotlinc: -Xconsistent-data-class-copy-visibility
package lib

// With the flag, a data class's copy() has its primary constructor's
// visibility, unless @ExposedCopyVisibility: the class files and the
// metadata say so to the program compiled against them.

data class Secret private constructor(val x: Int, val s: String = "s") {
    fun next() = copy(x = x + 1)

    companion object {
        fun of(x: Int) = Secret(x)
    }
}

data class Inside internal constructor(val x: Int) {
    companion object {
        fun of(x: Int) = Inside(x)
    }
}

fun again(i: Inside) = i.copy(x = i.x * 2)

data class Guarded protected constructor(val x: Int) {
    fun doubled() = copy(x * 2)

    companion object {
        fun of(x: Int) = Guarded(x)
    }
}

data class Published @PublishedApi internal constructor(val x: Int) {
    companion object {
        fun of(x: Int) = Published(x)
    }
}

@ExposedCopyVisibility
data class Exposed private constructor(val x: Int) {
    companion object {
        fun of(x: Int) = Exposed(x)
    }
}

data class Open(val x: Int, private val hidden: Int = 7)

data class Generic<T : Any> private constructor(val t: T, val list: List<T>) {
    fun <R> with(t: T, f: (Generic<T>) -> R): R = listOf(t).map { copy(t = it, list = list + it) }.map(f).single()

    companion object {
        fun <T : Any> of(t: T) = Generic(t, listOf(t))
    }
}
