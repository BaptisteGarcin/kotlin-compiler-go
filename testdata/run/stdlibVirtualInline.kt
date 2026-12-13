// An open or interface member declared inline, whose
// DECLARATION_CANT_BE_INLINED a @Suppress silences: as with kotlinc, a call
// copies the body of the member it resolves to, whatever the receiver's
// class, so a lambda passed to it can return from the caller, and its
// reified type parameters are known. Its method can still be called, by
// reflection or from Java, and isn't final.
@file:Suppress("DECLARATION_CANT_BE_INLINED", "NOTHING_TO_INLINE")

open class Base(val tag: String) {
    open inline fun wrap(block: (String) -> String): String = "<" + block(tag) + ">"

    open inline fun <reified T> kind(x: Any): String = if (x is T) "${T::class.simpleName} $tag" else "not ${T::class.simpleName}"

    open inline val shout: String get() = tag.uppercase()
}

class Derived : Base("derived")

interface Walker {
    val steps: List<Int>

    inline fun walk(each: (Int) -> Unit) {
        for (s in steps) each(s)
    }

    inline fun firstOver(n: Int): Int {
        walk { if (it > n) return it }
        return -1
    }
}

class Path(override val steps: List<Int>) : Walker

fun firstEven(w: Walker): Int {
    w.walk { if (it % 2 == 0) return it }
    return -1
}

fun main() {
    val b: Base = Derived()
    println(b.wrap { it.reversed() })
    println(b.kind<String>("s"))
    println(b.kind<Int>("s"))
    println(b.shout)
    val p = Path(listOf(1, 3, 4, 7))
    println(firstEven(p))
    println(p.firstOver(3))
    var sum = 0
    for (i in 1..3) {
        (p as Walker).walk {
            if (it == 4) return@walk
            sum += it * i
        }
    }
    println(sum)
    // The method, as reflection calls it.
    println(Base::class.java.getMethod("wrap", Function1::class.java).invoke(Derived(), { s: String -> s + "!" }))
    println(java.lang.reflect.Modifier.isFinal(Base::class.java.getMethod("wrap", Function1::class.java).modifiers))
}
