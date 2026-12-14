// A smart cast of a value of a builder's variable, x of val x = get() in
// buildBox { }, makes x an X & B but says nothing of X: put(a) infers it.
interface A { fun a() = "a" }
interface B { fun b() = "b" }
class AB : A, B
class OnlyA : A { override fun a() = "only a" }

fun mkA(): A = OnlyA()
fun takeB(b: B) = println(b.b())

@Suppress("UNCHECKED_CAST")
class Box<U>(var v: Any?) {
    fun put(x: U) { v = x }
    fun get(): U = v as U
}

fun <X> buildBox(block: Box<X>.() -> Unit): Box<X> {
    val b = Box<X>(AB())
    b.block()
    return b
}

fun asCast() = buildBox {
    val x = get()
    x as B
    takeB(x)
    put(mkA())
}

fun isCheck() = buildBox {
    val x = get()
    if (x is B) takeB(x)
    put(mkA())
}

fun whenIs() = buildBox {
    val x = get()
    when (x) {
        is B -> takeB(x)
        else -> println("else")
    }
    put(mkA())
}

fun main() {
    println(asCast().get().a())
    println(isCheck().get().a())
    println(whenIs().get().a())
}
