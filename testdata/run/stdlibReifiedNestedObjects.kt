// Object expressions in the members of an object expression in an inline
// function with reified type parameters: each copy of the function copies
// their classes too, with its type arguments.
import kotlin.coroutines.*

interface G { fun n(): Any? }
interface S { suspend fun s(): Any? }
abstract class Base(val g: G) { abstract fun b(): Any? }

inline fun <reified T> seq(xs: List<Any?>): Iterable<T> = object : Iterable<T> {
    override fun iterator() = object : Iterator<T> {
        var i = 0
        fun skip() { while (i < xs.size && xs[i] !is T) i++ }
        override fun hasNext(): Boolean { skip(); return i < xs.size }
        override fun next(): T { skip(); return xs[i++] as T }
    }
}

inline fun <reified T : Any> deep(tag: String): G = object : G {
    val init = object : G { override fun n() = "init " + T::class.simpleName + tag }
    val lazy by lazy { object : G { override fun n() = "lazy " + T::class.simpleName + tag } }
    override fun n(): Any = listOf(1, 2).map { k ->
        object : G { override fun n() = object { override fun toString() = tag + T::class.simpleName + k }.toString() }
    }.map { it.n() }.toString() + init.n() + lazy.n()
}

inline fun <reified T> plain(): G = object : G { override fun n(): Any = object { override fun toString() = "plain" } }

inline fun <reified T : Any> inherits(x: Any?): Base = object : Base(object : G { override fun n() = x as? T }) {
    var count = 0
    override fun b(): Any? {
        val o = object : G {
            override fun n(): Any? { count++; return g.n() ?: T::class.simpleName }
        }
        o.n(); return o.n().toString() + count
    }
}

inline fun <reified T : Any> cross(crossinline f: (T) -> String): G = object : G {
    override fun n(): Any? = object : G { override fun n(): Any? = listOf(1, "a").filterIsInstance<T>().map { f(it) } }.n()
}

inline fun <reified T : Any> suspending(): S = object : S {
    override suspend fun s(): Any? = object : S {
        override suspend fun s(): Any? { val a = one(); val b = two(a); return T::class.simpleName + a + b }
        suspend fun two(x: Int): Int { one(); return x + 1 }
    }.s()
}
suspend fun one(): Int = suspendCoroutine { it.resume(1) }

inline fun <reified T> Any?.member(): G = object : G {
    val self = this@member
    override fun n(): Any? = object : G { override fun n(): Any? = "${self is T}" }.n()
}

inline fun <reified A : Any, reified B : Any> outer(): G = object : G {
    override fun n(): Any? = object : G { override fun n(): Any? = deep<B>("o").n().toString() + A::class.simpleName }.n()
}
inline fun <reified U : Any> through(): G = outer<U, String>()

inline fun <reified T : Any> value(f: () -> Unit): G {
    f()
    val o = object : G { override fun n(): Any? = object : G { override fun n() = T::class.java.name }.n() }
    f()
    return o
}

class User {
    private val p = 5
    fun a() = seq<Int>(listOf(1, p, "s")).toList()
    fun b() = cross<Int> { "$it$p" }.n()
}

fun main() {
    val o = seq<Int>(listOf(1))
    println(o.javaClass.name + " " + o.iterator().javaClass.name)
    println(seq<String>(listOf(1, "a", null, "b")).toList()); println(seq<Int>(listOf(1, "a", 2)).toList())
    println(plain<Int>().n()); println(deep<String>("x").n()); println(deep<Int>("y").n())
    println(inherits<Int>("s").b()); println(inherits<String>("s").b())
    println(cross<String> { it + "!" }.n()); println(cross<Int> { "${it + 1}" }.n())
    val c: suspend () -> Unit = { println(suspending<Double>().s()) }
    c.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() })
    println(5.member<Int>().n()); println("s".member<Int>().n())
    println(through<Long>().n()); println(outer<Int, Char>().n())
    println(value<User> { println("f") }.n())
    println(User().a()); println(User().b())
    println(listOf(1, 2).map { seq<Int>(listOf(it, "a")).first() })
    println(o.javaClass != seq<Int>(listOf(1)).javaClass)
}
