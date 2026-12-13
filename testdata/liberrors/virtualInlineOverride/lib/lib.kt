@file:Suppress("DECLARATION_CANT_BE_INLINED")

package lib

// Inline members that can be overridden: kotlinc's JVM back end takes
// their methods for ones that can't, so an override's of the same
// signature is an accidental override.
open class Box {
    open inline fun map(f: (Int) -> Int): Int = f(1)
}

interface Walker {
    inline fun walk(each: (Int) -> Unit) = each(1)
}
