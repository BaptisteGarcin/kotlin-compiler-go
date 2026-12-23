import lib.*

class Mine(s: IntSource) : IntSource by s
class Sub(s: IntSource) : Wrapper(s) { override fun next(): Int = super.next() * 10; override val last: Int get() = super.last * 100 }
class Counted : Counting { override var state = 0 }

fun ints(s: IntSource) = println(listOf(s.next() + 1, s.last + 1, with(s) { "abcd".sized + 1 }, s.state + 1))

fun main() {
    println(drain(Mine(Counter())))
    ints(Mine(Counter()))
    println(drain(Wrapper(Counter())))
    ints(Wrapper(Counter()))
    println(drain(Sub(Counter())))
    ints(Sub(Counter()))
    println(drain(GenericWrapper(Counter())))
    println(drain(Counted()))
    println(Counted().next() + Counted().last)
    println(drain(object : IntSource by Counter() {}))
    println(steps(IntStep { it + 1 }, 4))
    println(Wrapper(Counter()).next() + 1)
}
