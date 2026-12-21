// kotlinc: -Xlocal-type-aliases
// Typealiases declared in a function's body and in a local class, with
// kotlinc's -Xlocal-type-aliases: constructors, callable references,
// object expressions, is checks and companions through them.
open class Generic<K>(val k: K) {
    companion object C {
        const val prop: Int = 123
    }
}

fun general(): String {
    class Local2<T>(val p: T)
    open class Local {
        val p: String get() = "local"
        typealias Self = Local
        fun self(): Self = Self()
    }
    typealias TL = Local
    typealias TL2<K> = Local2<K>
    typealias TG<K> = Generic<K>
    typealias Names = List<String>
    typealias L<E> = List<E>

    val names: Names = listOf(TL().p, TL2("two").p, TG(3).k.toString())
    val ctor = ::TL
    val anon = object : TL() {}
    val x: Collection<String> = names
    val companion = TG
    return names.joinToString() + " " + ctor().self().p + " " + anon.p + " " + (x is L) + " " + companion.prop
}

fun main() {
    println(general())
    typealias S = String
    val s: S = "done"
    println(s)
}
