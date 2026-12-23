// kotlinc: -jvm-default=disable
// super calls of members with bodies that a subinterface or a superclass
// inherits from a generic interface: its DefaultImpls class, or the
// superclass's bridge, has them with the type arguments of the supertype,
// a primitive result boxed, and the erased form calls the override.

import kotlin.coroutines.*

interface I<T> {
    fun p(z: T): T = z
    fun l(z: List<T>, n: Long): T = z[0]
    fun u(z: T) { println("u $z") }
    val q: T? get() = null
    val m: T get() = TODO("m")
    var w: T?
        get() = null
        set(v) { println("w=$v") }
    suspend fun s(z: T): T = z
}

interface Ints : I<Int>
interface Strings : I<String>
interface Lists<A> : I<List<A>>
open class IntBase : I<Int>
open class StringBase : I<String>

class A : IntBase() {
    override fun p(z: Int): Int = super.p(z) + 1
    override fun l(z: List<Int>, n: Long): Int = super.l(z, n) * 2
    override fun u(z: Int) = super.u(z)
    override val q: Int? get() = super.q
    override val m: Int get() = try { super.m } catch (e: NotImplementedError) { 5 }
    override var w: Int?
        get() = super.w
        set(v) { super.w = v; super.w = 3 }
    override suspend fun s(z: Int): Int = super.s(z) + 1
}

class B : StringBase() {
    override fun p(z: String): String = super.p(z) + "+"
    override fun l(z: List<String>, n: Long): String = super.l(z, n) + n
    override fun u(z: String) = super.u(z)
    override val q: String? get() = super.q
    override var w: String?
        get() = super.w
        set(v) { super.w = v + "w" }
    override suspend fun s(z: String): String { val r = super.s(z); return r + "s" }
}

class C : Ints {
    override fun p(z: Int): Int = super.p(z) + 1
    override fun l(z: List<Int>, n: Long): Int = super.l(z, n) * 2
    override fun u(z: Int) = super.u(z)
    override val q: Int? get() = super.q
    override val m: Int get() = try { super.m } catch (e: NotImplementedError) { 5 }
    override var w: Int?
        get() = super.w
        set(v) { super.w = v }
    override suspend fun s(z: Int): Int = super.s(z) + 1
}

class D : Strings {
    override fun p(z: String): String = super.p(z) + "+"
    override val q: String? get() = super.q
    override suspend fun s(z: String): String { val r = super.s(z); return r + "s" }
}

class E : Lists<String> {
    override fun p(z: List<String>): List<String> = super.p(z) + "x"
    inner class In { fun g() = super@E.p(listOf("in")) }
}

interface N : Strings {
    override fun p(z: String): String = super.p(z) + "n"
    override suspend fun s(z: String): String = super.s(z) + "n"
}

class F : N

fun <T> all(i: I<T>, z: T) {
    println(i.p(z))
    println(i.l(listOf(z), 1L))
    i.u(z)
    println(i.q)
    i.w = z
    println(i.w)
    suspend { println(i.s(z)) }.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() })
}

fun main() {
    all(A(), 1)
    println(A().m)
    all(B(), "b")
    all(C(), 2)
    println(C().m)
    all(D(), "d")
    all(E(), listOf("e"))
    println(E().In().g())
    all(F(), "f")
}
