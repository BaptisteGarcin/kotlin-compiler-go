// kotlinc: -jvm-default=disable
@file:Suppress("DECLARATION_CANT_BE_INLINED")

package lib

// An interface's inline member compiled without JVM default methods: its
// body is only in DefaultImpls, which kotlinc's JVM back end can't inline
// from.
interface Walker {
    val steps: List<Int>

    inline fun walk(each: (Int) -> Unit) {
        for (s in steps) each(s)
    }
}
