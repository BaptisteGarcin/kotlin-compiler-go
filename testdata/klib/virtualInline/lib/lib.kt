// kotlinc: -jvm-default=enable
// Inline members that can be overridden, whose DECLARATION_CANT_BE_INLINED
// a @Suppress silences: a call copies the body, an interface's from its
// default method, as kotlinc does.
@file:Suppress("DECLARATION_CANT_BE_INLINED")

package lib

interface Tagged {
    fun tag(): String

    inline fun tagged(block: () -> String): String = tag() + ":" + block()

    inline fun <reified T> named(): String = T::class.java.simpleName + tag()
}

open class Box(val value: Int) : Tagged {
    override fun tag() = "box$value"

    open inline fun map(f: (Int) -> Int): Box = Box(f(value))
}
