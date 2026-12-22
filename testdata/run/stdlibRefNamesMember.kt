// A reference names a function, not the variable of its name, which it
// may initialize: val f: (String) -> Int = ::f is fun f(s: String). One
// without an expected type names the closest scope's function: a member
// before a top-level one.
fun size(s: String): Int = s.length
fun own(a: Int): String = "top"
fun other(): String = "top"

val twice: (Int) -> Int = ::twice
fun twice(x: Int) = 2 * x

object Refs {
    val size: (String) -> Int = ::size
}

class Holder {
    val size: (String) -> Int = ::size
    val shout: (String) -> String = ::shout
    fun shout(s: String) = "$s!"
    fun all() = listOf(1).size.toString() + size("abc")
}

class Member {
    fun own(a: Int) = "member"
    fun ref() = ::own
    fun top() = ::other
    inner class Inner {
        fun ref() = ::own
    }
}

object Single {
    fun own(a: Int) = "object"
    fun ref() = ::own
}

fun main() {
    println(twice(4))
    println(Refs.size("ab"))
    val h = Holder()
    println(h.size("abcd"))
    println(h.shout("a"))
    println(h.all())
    val m = Member()
    println(m.ref()(1))
    println(m.top()())
    println(m.Inner().ref()(1))
    println(Single.ref()(1))
    val f = ::own
    println(f(1))
}
