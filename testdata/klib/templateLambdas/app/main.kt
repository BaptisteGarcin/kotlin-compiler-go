import lib.*

class Box(val w: Int, val h: Int) {
    fun shaped(): Shape = shape({ w * h }) { "box" + w }
}

fun main() {
    val words = listOf("ccc", "a", "bb", "dddd")
    var compared = 0
    println(words.sortedWith(byKey { compared++; it.length }) + (compared > 0))
    println(Box(2, 3).shaped())
    println(Box(4, 5).shaped().name())
    val by = 3
    println(counter(1) { it * by }.asSequence().toList())
    println(deferred { "late" }()())
}
