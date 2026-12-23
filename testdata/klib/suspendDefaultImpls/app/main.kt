import kotlin.coroutines.*
import lib.*

interface AppSource<T> {
    suspend fun pick(k: Int, z: T): String = "app pick $k $z"

    suspend fun same(z: T): T = z

    suspend fun defaults(z: T, n: Int = 2): String = "app defaults $z $n"
}

interface AppStrings : AppSource<String>

interface AppInts : AppSource<Int>

interface AppLists<U> : AppSource<List<U>>

interface SubStrings : LibStrings

class Subs : SubStrings

class Strings : LibStrings

class Ints : LibInts

class Lists : LibLists<String>

class Overrides : LibStrings {
    override suspend fun pick(k: Int, z: String): String = "over " + super.pick(k, z)
}

fun run(block: suspend () -> Unit) {
    block.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() })
}

suspend fun <T> all(s: Source<T>, z: T) {
    println(s.pick(1, z))
    println(s.same(z))
    println(s.defaults(z))
    println(s.defaults(z, 5))
    println(with(s) { z.ext(3L) })
    println(s.own(z, 'c'))
}

suspend fun <T> app(s: AppSource<T>, z: T) {
    println(s.pick(1, z))
    println(s.same(z))
    println(s.defaults(z))
    println(s.defaults(z, 5))
}

fun main() {
    run {
        all(Strings(), "a")
        all(Ints(), 7)
        all(Lists(), listOf("b"))
        all(Overrides(), "d")
        all(Subs(), "f")
        println(Strings().pick(4, "e"))
        println(Ints().same(8) + 1)
    }
}
