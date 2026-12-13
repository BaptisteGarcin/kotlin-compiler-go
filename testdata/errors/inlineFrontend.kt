// What kotlinc's frontend takes for inlined, and what is public API.
operator fun ((Int) -> Int).plusAssign(p: (Int) -> Int) {}
inline operator fun ((Int) -> Int).timesAssign(p: (Int) -> Int) {}

inline operator fun ((Int) -> Int).minusAssign(p: (Int) -> Int) {
    this *= p
    this += p // ERROR illegal usage of inline-parameter 'p'
}

inline operator fun ((Int) -> Int).contains(p: (Int) -> Int): Boolean {
    return p in this && this in p // ERROR illegal usage of inline-parameter 'p'
}

open class Base {
    open fun each(block: () -> Unit) {}
    open fun other(block: () -> Unit) {}
}

class Final : Base() {
    override inline fun each(block: () -> Unit) = block()
}

open class Open : Base() {
    override inline fun each(block: () -> Unit) = block() // ERROR 'inline' modifier is not allowed on virtual members
}

fun loops(f: Final, o: Open) {
    for (i in 0..3) {
        f.each { if (i == 1) continue }
        o.each { break } // inlined, as kotlinc's frontend takes it, though it reports the member
    }
}

enum class E {
    A {
        inline fun test() = super.f()
    };

    fun f() = 1
}

open class A {
    internal open fun foo() {}
}

class B : A() {
    private fun hidden() {}

    override inline fun foo() {
        hidden()
    }
}
