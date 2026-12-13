// kotlinc: -XXLanguage:+FullValueClasses
import values.*

class Count(override val n: Int) : Base()

value class Local(val p: Pair2, val k: Long)

fun main() {
    val p = Pair2(1, "one")
    println(p)
    println(p == Pair2(1, "one"))
    val t = Tagged(Id(7), "seven")
    println(t)
    println(t.id.raw)
    println(Num(21, "m").twice())
    println(Count(5).twice())
    println(Local(p, 3L))
    println(Local(p, 3L) == Local(Pair2(1, "one"), 3L))
    println(Nothing2)
    val (first, second) = p
    println("$first $second")
}
