// What gives a builder's variable no bound leaves it uninferred: an
// ambiguous println, an equality, a string template, or a value whose type
// only has it as an argument. An overload that takes a more specific type
// is preferred to one that takes Any?. Nor does a value of a builder smart
// cast to another class (KT-55281), or one assigned to a var, smart cast to
// the variable, fix it as a receiver.
open class Ctl<T> {
    val xs = mutableListOf<T>()
    fun yield(t: T) { xs.add(t) }
    fun get(): T = xs[0]
    fun orNull(): T? = xs.firstOrNull()
}
class Sub<T> : Ctl<T>()
fun <T> build(f: Ctl<T>.() -> Unit): Ctl<T> = Ctl<T>().also { it.f() }
fun consume(x: Any?) {}
fun over(x: Any?) {}
fun over(x: String) {}
fun Any?.ext() {}

fun test() {
    build { println(get()) } // ERROR cannot infer type for type parameter 'T'
    build { println(get() == null) } // ERROR cannot infer type for type parameter 'T'
    build { println("${get()}") } // ERROR cannot infer type for type parameter 'T'
    build { consume(xs) } // ERROR cannot infer type for type parameter 'T'
    build { val x: Any? = xs } // ERROR cannot infer type for type parameter 'T'
    build { orNull() } // ERROR cannot infer type for type parameter 'T'
    val a: Ctl<Any?> = build { over(get()) }
    val b = build { consume(get()) }
    b.xs[0].length // ERROR unresolved reference: length
    val c = build { consume(get()); yield(1) }
    c.yield("") // ERROR type mismatch: inferred type is String but Int was expected
    build { var x: Any? = null; x = get(); x.ext() } // ERROR the type of a receiver hasn't been inferred yet
    build { yield(""); var x: Any? = null; x = get(); x.ext() } // ERROR the type of a receiver hasn't been inferred yet
    build { this as Sub<*>; consume(get()) } // ERROR cannot infer type for type parameter 'T'
    build { if (this is Sub<*>) consume(get()) } // ERROR cannot infer type for type parameter 'T'
    build { this as Sub<*>; val x: Any? = get() } // ERROR cannot infer type for type parameter 'T'
}
