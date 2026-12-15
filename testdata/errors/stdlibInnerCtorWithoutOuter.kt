package abc

import abc.Outer.Inner
import abc.Outer.Companion.Inner

class Outer {
    inner class Inner() {
        constructor(x: Int) : this() {}
    }

    companion object {
        fun Inner(x: String) {}

        fun baz() {
            Inner() // ERROR no function 'Inner' takes 0 arguments
            Inner(1) // ERROR inferred type is Int but String was expected
            Inner("")
        }
    }
}

fun bar() {
    Inner() // ERROR no function 'Inner' takes 0 arguments
    Inner(1) // ERROR inferred type is Int but String was expected
    Inner("")
    with(Outer()) {
        Inner()
        Inner(1)
    }
}
