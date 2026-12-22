// A value class's toString() names the class alone, without the classes
// around it, as a data class's does.

@JvmInline value class Top(val t: Int)

class Outer {
    @JvmInline value class N(val t: Int)
    data class D(val n: N, val m: Middle.Deep?)
    class Middle {
        @JvmInline value class Deep(val s: String?)
    }
    companion object {
        @JvmInline value class C(val x: Long)
    }
    @JvmInline value class Own(val t: Int) {
        override fun toString() = "own $t"
    }
}

object Registry {
    @JvmInline value class Key(val name: String)
}

interface Shape {
    @JvmInline value class Side(val n: Double)
}

@JvmInline value class Wrap(val n: Outer.N)

fun main() {
    println(Top(1))
    println(Outer.N(1))
    println("${Outer.N(2)} ${Outer.Middle.Deep(null)} ${Outer.Companion.C(3L)}")
    val any: Any = Registry.Key("k")
    println(any)
    println(any.toString().length)
    println(listOf(Shape.Side(1.5), Outer.Own(4)))
    println(Outer.D(Outer.N(5), Outer.Middle.Deep("d")))
    println(Outer.D(Outer.N(5), null))
    println(Wrap(Outer.N(6)))
}
