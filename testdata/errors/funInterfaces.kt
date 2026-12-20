fun interface NoMethod // ERROR fun interfaces must have exactly one abstract method

fun interface TwoMethods { // ERROR fun interfaces must have exactly one abstract method
    fun a()
    fun b()
}

fun interface WithProperty {
    val x: Int // ERROR fun interfaces cannot have abstract properties
    fun a()
}

fun interface Generic {
    fun <T> a(x: T) // ERROR single abstract member cannot declare type parameters
}

fun interface WithDefault {
    fun a(x: Int = 1) // ERROR single abstract member cannot declare default values
}

interface Plain {
    fun a()
}

fun interface Good {
    fun a(): Int
}

fun take(p: Plain) {}
fun takeGood(g: Good) = g.a()

fun use() {
    take { } // ERROR type mismatch: inferred type is () -> Unit but Plain was expected
    takeGood { 1 }
    Plain { } // ERROR cannot create an instance of an interface: Plain
}

fun constructors(g: Good, f: () -> Int) {
    Good(f)
    Good(g) // ERROR type mismatch: inferred type is Good but () -> Int was expected
    val r = ::Good
    val j = ::Runnable // ERROR Java SAM interface constructor references are prohibited: ::Runnable
    val k: (() -> Unit) -> Runnable = ::Runnable // ERROR Java SAM interface constructor references are prohibited: ::Runnable
}

// As kotlinc, a default value that the function inherits is one only if
// it isn't an override's or a generic supertype's substitution.
interface BaseDefault {
    fun a(x: Int = 1)
}

fun interface DeriveDefault : BaseDefault // ERROR single abstract member cannot declare default values

fun interface OverrideDefault : BaseDefault {
    override fun a(x: Int)
}

interface GenericDefault<T> {
    fun a(x: T? = null)
}

fun interface SubstitutedDefault : GenericDefault<String>
