import lib.Box
import lib.Tagged

class Plain : Tagged {
    override fun tag() = "plain"
}

fun firstTagged(ts: List<Tagged>): String {
    for (t in ts) {
        t.tagged { if (t is Box) return t.tag() else "skip" }
    }
    return "none"
}

fun main() {
    val b = Box(2)
    println(b.map { it * 21 }.value)
    println(b.tagged { "x" })
    println(Plain().tagged { "y" })
    println(firstTagged(listOf(Plain(), Box(7))))
    println(Plain().named<String>() + " " + (b as Tagged).named<Int>())
}
