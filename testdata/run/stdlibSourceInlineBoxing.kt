// The program's own inline functions, whose copies keep a primitive that
// a generic parameter, receiver, local or result only carries between
// the caller and the inlined lambdas unboxed, as kotlinc's inliner does
// (see TestSourceInlineBoxing), and box it where it goes elsewhere.

import kotlin.coroutines.*

inline fun <T, R> pass(x: T, g: (T) -> R): R = g(x)

inline fun <T> timed(block: () -> T): T {
    val start = System.nanoTime()
    val r = block()
    if (System.nanoTime() < start) println("clock")
    return r
}

inline fun <T, R> Iterable<T>.myFold(initial: R, op: (R, T) -> R): R {
    var acc = initial
    for (e in this) acc = op(acc, e)
    return acc
}

inline fun <T, R> T.myLet(block: (T) -> R): R = block(this)

inline fun <T> T.myAlso(block: (T) -> Unit): T {
    block(this)
    return this
}

inline fun <T> T.myApply(block: T.() -> Unit): T {
    block()
    return this
}

inline fun <T> retry(n: Int, block: () -> T): T {
    var i = 0
    while (true) {
        try {
            return block()
        } catch (e: RuntimeException) {
            if (++i >= n) throw e
        }
    }
}

inline fun <T> twice(x: T, f: (T) -> T): T {
    val y = f(x)
    return f(y)
}

inline fun <T> escapes(x: T, g: (T) -> Int): Int {
    println(x)
    return g(x)
}

inline fun <T> joined(c: Boolean, x: T, y: T, g: (T) -> Int): Int = g(if (c) x else y)

inline fun <T> same(x: T, g: (T) -> T): Boolean = g(x) == x

inline fun <T> withDefault(x: T, y: T = x, g: (T, T) -> Int): Int = g(x, y)

inline fun <T> nested(x: T, g: (T) -> Int): Int = pass(x, g)

inline fun <T> capture(x: T, g: (T) -> Int): Int = listOf(1).sumOf { g(x) }

fun passInt() = pass(1) { it + 1 }

fun passChar() = pass('x') { it == 'x' }

fun timedLong() = timed { 42L }

fun folded(l: List<Int>) = l.myFold(0) { s, e -> s * 31 + e }

fun let5() = 5.myLet { it * 2 }

fun also5(): Int = 5.myAlso { println(it + 1) }

fun applied(): Double = 2.5.myApply { println(this * 2) }

fun retried(): Double {
    var n = 0
    return retry(3) {
        if (n++ < 1) throw IllegalStateException()
        1.5
    }
}

fun twiced() = twice(3) { it * it }

fun twicedFloat() = twice(1.5f) { it + 1 }

fun escaped() = escapes(3) { it }

fun joinedInt(c: Boolean) = joined(c, 1, 2) { it }

fun sameBig() = same(1000) { it }

fun defaulted() = withDefault(4) { a, b -> a * b }

fun nestedCall() = nested(7) { it + 1 }

fun captured() = capture(8) { it }

fun nullableLambda() = pass(3) { v: Int? -> (v ?: 0) + 1 }

fun functionValue(f: (Int) -> Int) = pass(4, f)

fun boxedArg(x: Any) = pass(x as Int) { it + 1 }

fun generic(l: List<Long>): Long = l.myFold(0L) { a, b -> a + b }

suspend fun one(): Int = 1

suspend fun suspendedPass(): Int = pass(one()) { it + one() }

suspend fun suspendedTimed(): Int {
    val a = one()
    return timed { a + one() }
}

suspend fun suspendedFold(l: List<Int>): Int = l.myFold(0) { s, e -> s + e + one() }

suspend fun suspendedLet(): Int = one().myLet { it + one() }

class Collect : Continuation<Int> {
    override val context: CoroutineContext get() = EmptyCoroutineContext

    override fun resumeWith(result: Result<Int>) {
        println(result.getOrThrow())
    }
}

val ints = listOf(1, 2)

suspend fun suspended(): Int {
    val a = suspendedPass()
    val b = suspendedTimed()
    val c = suspendedFold(ints)
    val d = suspendedLet()
    return a + 10 * b + 100 * c + 1000 * d
}

fun main() {
    println(passInt())
    println(passChar())
    println(timedLong())
    println(folded(listOf(1, 2, 3)))
    println(let5())
    println(also5())
    println(applied())
    println(retried())
    println(twiced())
    println(twicedFloat())
    println(escaped())
    println(joinedInt(false))
    println(sameBig())
    println(defaulted())
    println(nestedCall())
    println(captured())
    println(nullableLambda())
    println(functionValue { it * 3 })
    println(boxedArg(5))
    println(generic(listOf(1L, 2L)))
    ::suspended.startCoroutine(Collect())
}
