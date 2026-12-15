// kotlinc: -XXLanguage:+CollectionLiterals
package p

import p.get as of

class B {
    companion object {
        operator fun of(vararg xs: String): B = B()
    }
}

operator fun B.Companion.get(vararg xs: Int): B = B()

fun test() {
    var y: B = [1] // ERROR inferred type is Int but String was expected
    y = ["1"]
}
