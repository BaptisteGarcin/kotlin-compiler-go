// A smart cast of a value of a type parameter's type T to a value class V
// makes it a V & T: a V, unboxed, for V's members and parameters, and
// still a T, as mapOf(o to o) for an expected Map<T, T> needs.
@JvmInline value class V(val s: String) {
    fun up() = s.uppercase()
    val len get() = s.length
}
@JvmInline value class N(val s: String?)
@JvmInline value class G<X>(val x: X) { fun get(): X = x }
interface Shape { fun name(): String }
@JvmInline value class Q(val i: Int) : Shape, Comparable<Q> {
    override fun name() = "q$i"
    override fun compareTo(other: Q) = i - other.i
}

fun takeV(x: V) = println("v ${x.s}")
fun takeNullable(x: V?) = println("vn ${x?.s}")
fun takeAny(x: Any?) = println("any $x")
fun <T> id(x: T): T = x

fun <T> nested(o: T): Map<T, T> {
    if (o is V) return mapOf(o to o)
    if (o is Q) return mapOf(o to o)
    if (o is UInt) return mapOf(o to o)
    if (o is Result<*>) return mapOf(o to o)
    return emptyMap()
}
fun <T> deep(o: T): List<List<T>> = if (o is V) listOf(listOf(o)) else emptyList()
fun <T> viaLocal(o: T): List<T> {
    if (o !is V) return emptyList()
    val r = listOf(o).map { it }
    return r
}
fun <T> infix(o: T): Pair<T, List<T>> = if (o is UInt) o to listOf(o) else o to emptyList()
fun <T : Shape> bounded(o: T): Pair<T, T> {
    if (o is Q) {
        println(o.name() + o.i)
        val s: Shape = o
        println(s.name())
        return o to o
    }
    return o to o
}

fun <T> uses(o: T) {
    if (o is V) {
        takeV(o); takeNullable(o); takeAny(o)
        println(id(o)); println(o.up()); println(o.len); println("$o" + o + o.s)
        println(o == V("a")); println(o.hashCode() == V("a").hashCode())
        val z = o
        takeV(z)
        val any: Any = o
        val t: T = o
        println(any == t)
        println(listOf(o)[0].s); println(setOf(o, o).size); println(arrayOf<Any?>(o)[0])
        println(o.let { it.s }); println(o.run { s }); with(o) { println(up()) }
        val f = { o.s + z.s }
        println(f())
        val (a, b) = o to 1
        println(a.s + b)
    }
    if (o is Q) {
        println(o.i + 1); println(o < Q(100)); println(maxOf(o, Q(2)).i)
    }
    if (o is G<*>) { println(o.x); println(o.get()) }
    if (o is V?) { println(o?.s); takeNullable(o) }
    if (o is N) { println(o.s); println(o == N(null)) }
    when (o) {
        is V -> println(o.s + "!")
        is Q -> println(o.i * 2)
        else -> println("else")
    }
}

fun <T> unsigned(o: T): Long {
    if (o is UInt) {
        println(o + 1u); println(o > 3u); println(o in 1u..9u); println(o == 7u); println(listOf(o).sum())
        var k: UInt = o
        k += o
        println(k)
        return o.toLong()
    }
    return 0
}

fun <T> back(o: T): T {
    if (o is V) return o
    if (o is Q) { val q = o; return q }
    return try { if (o is N) o else o } finally { println("finally") }
}
fun <T> choose(o: T, b: Boolean): T { val r = if (o is V) { if (b) o else o } else o; return r }
fun <T> equal(a: T, b: T) {
    if (a is V && b is V) { println(a == b); println(a.equals(b)); println(a in listOf(b)); println(mapOf(a to b)[a]) }
}
fun <T> casts(o: T): T { println((o as? Q)?.i); o as V; println(o.up()); return o }
fun <T> nullable(o: T): List<T> { if (o is V?) { println(o?.s); return listOf(o) }; return emptyList() }
fun <T> put(o: T, ts: MutableList<T>, vs: MutableList<V>, m: MutableMap<T, T>) {
    if (o is V) { ts.add(o); vs.add(o); m[o] = o }
}
fun <T> closure(o: T): () -> T { if (o is V) { val x = o; return { println(x.s); x } }; return { o } }
fun <T> each(xs: List<T>) { for (x in xs) { if (x !is V) continue; val m = mutableListOf(x); m.add(x); println(m) } }
inline fun <T> inlined(o: T, f: (T) -> Unit) { if (o is V) { f(o); println(o.s) } }
inline fun <reified R, T> reified(o: T): List<R> = if (o is V && o is R) listOf(o) else emptyList()
fun <T> T.ext() { if (this is V) { println(s); println(this.s); takeV(this) } }
fun <T> seq(o: T) = sequence { if (o is Q) { yield(o); yield(o.i) } }
fun <T : Comparable<T>> larger(a: T, b: T): T = if (a is UInt && b is UInt) { println(a < b); if (a > b) a else b } else a
class Holder<T>(private val o: T) {
    val r: T get() = if (o is V) o else o
    fun text(): String = if (o is V) o.up() else "?"
    fun list(): List<T> = if (o is V) listOf(o) else listOf()
}

fun main() {
    println(nested(V("a"))); println(nested(Q(3))); println(nested(4000000000u)); println(nested(Result.success(1))); println(nested(1))
    println(deep(V("b"))); println(viaLocal(V("c"))); println(infix(7u)); println(infix("s")); println(bounded(Q(4)))
    uses(V("a")); uses(Q(3)); uses(G("g")); uses(N(null)); uses(null); uses("s")
    println(unsigned(7u))
    println(back(V("r"))); println(back(Q(5))); println(back(N("n"))); println(choose(V("c"), true))
    equal(V("e"), V("e")); equal<Any>(V("e"), V("f"))
    println(casts(V("k"))); println(nullable(V("n"))); println(nullable<V?>(null)); println(nullable<Any>(3))
    val ts = mutableListOf<Any?>(); val vs = mutableListOf<V>(); val m = mutableMapOf<Any?, Any?>()
    put(V("m"), ts, vs, m)
    println("$ts $vs $m")
    println(closure(V("l"))()); each(listOf(V("x"), 1)); inlined(V("i")) { println(it) }
    println(reified<V, Any>(V("r"))); println(reified<Q, Any>(V("r"))); V("e").ext()
    println(seq(Q(5)).toList()); println(larger(3u, 2u))
    with(Holder(V("h"))) { println(r); println(text()); println(list()) }
}
