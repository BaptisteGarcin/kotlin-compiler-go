// Lambdas passed for crossinline parameters that the program's inline
// functions invoke in nested lambdas and object expressions: kotlinc
// copies them into those, which then capture what the lambdas capture
// (shared vars, the caller's this) rather than a function object.

import kotlin.contracts.*
import kotlin.coroutines.Continuation
import kotlin.coroutines.EmptyCoroutineContext
import kotlin.coroutines.startCoroutine

interface Action {
    fun run(): String
}

fun runIt(f: () -> Unit) = f()

fun <T> later(f: () -> T): () -> T = f

fun <T> block(f: suspend () -> T): T {
    var r: Result<T>? = null
    f.startCoroutine(Continuation(EmptyCoroutineContext) { r = it })
    return r!!.getOrThrow()
}

inline fun action(crossinline f: () -> String): Action = object : Action {
    override fun run() = "[" + f() + "]"
}

inline fun lambdaOf(crossinline f: () -> Int): () -> Int = { f() + 1 }

inline fun nested(crossinline f: () -> Int): () -> () -> Int = { { f() * 2 } }

inline fun twice(crossinline f: () -> String): Action = action { f() + f() }

inline fun forward(crossinline f: () -> String): Action = action(f)

inline fun both(crossinline f: () -> Int): Int {
    val direct = f()
    return direct + lambdaOf { f() }()
}

inline fun runnable(crossinline f: () -> Unit): Runnable = Runnable { f() }

inline fun withDefault(crossinline f: () -> String = { "default" }): Action = action { f() }

inline fun <reified T> typed(crossinline f: () -> Any): () -> String = { (f() is T).toString() + ":" + T::class.simpleName }

inline fun suspending(crossinline g: () -> Int): Int = block { g() * 10 }

inline fun inObject(crossinline f: () -> Int): Action = object : Action {
    val inner = object : Action {
        override fun run() = "inner" + f()
    }

    override fun run() = inner.run()
}

inline fun labeled(crossinline f: (Int) -> Int): () -> Int = { f(1) + f(2) }

class Holder(val tag: String) {
    inline fun wrap(crossinline f: () -> String): Action = object : Action {
        override fun run() = tag + ":" + f()
    }
}

class K(val tag: String) {
    private val secret = "s"
    private fun hidden() = "h"

    fun go(): String {
        var n = 0
        val a = action { n++; tag + n + secret + hidden() }
        val l = lambdaOf { n * 10 }
        return a.run() + a.run() + l() + twice { tag }.run() + forward { "fw$n" }.run()
    }

    fun member(): String = Holder("h").wrap { tag + secret }.run()
}

@JvmInline
value class V(val s: String) {
    fun go(): String = action { s + "!" }.run()
}

// A val that the copy, run once in a nested lambda, initializes is
// boxed, as a closure's would be.
@OptIn(ExperimentalContracts::class)
inline fun onceLater(crossinline f: () -> Unit) {
    contract { callsInPlace(f, InvocationKind.EXACTLY_ONCE) }
    Runnable { f() }.run()
}

fun main() {
    println(K("t").go())
    println(K("u").member())
    println(V("v").go())

    var count = 0
    val lo = lambdaOf { ++count }
    println(lo() + lo() + count)
    println(nested { 21 }()())
    println(both { 3 })
    runnable { count += 100 }.run()
    println(count)
    println(withDefault().run() + withDefault { "given" }.run())
    println(typed<String> { "x" }() + " " + typed<Int> { "x" }())
    println(suspending { 4 })
    println(inObject { 5 }.run())
    println(labeled { x -> if (x == 1) return@labeled 10; x * 100 }())

    // In a lambda and in an object of the caller's own.
    val outer = 7
    runIt { println(lambdaOf { outer }()) }
    val o = object : Action {
        val k = "obj"
        override fun run() = action { k + outer }.run()
    }
    println(o.run())

    // Each call site's copy, in a loop.
    val actions = (1..3).map { i -> action { "a$i" } }
    println(actions.joinToString { it.run() })
    println(actions[0]::class == actions[1]::class)
    val once: Int
    onceLater { once = 41 }
    println(once + 1)

    // A suspend lambda that a copy passes on to a nested suspend call,
    // which gets a class of the copy's, and a bound reference, which is
    // passed as an object.
    var got = ""
    suspend {
        flowOf(1, 2, 3, 4).mapNotNull { if (it % 2 == 0) it * 10 else null }.collect { got += "$it " }
    }.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() })
    println(got)
    println(Host("ab").both)
}

interface Flo<out T> {
    suspend fun collect(c: Col<T>)
}

fun interface Col<in T> {
    suspend fun emit(value: T)
}

inline fun <T, R> Flo<T>.transform(crossinline f: suspend Col<R>.(value: T) -> Unit): Flo<R> = object : Flo<R> {
    override suspend fun collect(c: Col<R>) {
        this@transform.collect { value -> c.f(value) }
    }
}

inline fun <T, R : Any> Flo<T>.mapNotNull(crossinline f: suspend (value: T) -> R?): Flo<R> = transform { value ->
    val r = f(value) ?: return@transform
    emit(r)
}

fun <T> flowOf(vararg xs: T): Flo<T> = object : Flo<T> {
    override suspend fun collect(c: Col<T>) {
        for (x in xs) c.emit(x)
    }
}

inline fun pair(crossinline f: () -> String) = object {
    fun go() = f() + f()
}.go()

class Host(val s: String) {
    fun part() = s
    val both = pair(::part)
}
