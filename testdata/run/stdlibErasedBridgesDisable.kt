// kotlinc: -jvm-default=disable
// Overrides of generic interfaces' members, called through the generic
// interface: lambdas converted to a fun interface that narrows one, and
// the members of collection classes that Java declares with Objects.
import kotlin.coroutines.*

interface I<T> { fun f(t: T): T }
fun interface J : I<Int> { override fun f(t: Int): Int }
interface N { fun n(): Int }
interface B<T> { fun n(): T; fun x(s: String): T }
fun interface NB : B<Long> { fun one(): Long; override fun n(): Long = one(); override fun x(s: String): Long = s.length + one() }
interface S<T> { suspend fun s(t: T): T }
interface S2 : S<Int> { override suspend fun s(t: Int): Int = t + 1 }
class SC : S2
interface Narrow { fun n(): Any; val w: Any? }
interface Narrower : Narrow { override fun n(): String = "n"; override val w: Int get() = 1 }
class Narrowed : Narrower
@JvmInline value class Meters(val m: Int)
interface P<T> { val got: T; fun take(t: T): T; var set: T }
interface PM : P<Meters> { override val got: Meters get() = Meters(1); override fun take(t: Meters) = Meters(t.m + 1) }
class PMC(override var set: Meters) : PM

fun <T> call(i: I<T>, t: T): T = i.f(t)
fun <T> both(b: B<T>): List<T> = listOf(b.n(), b.x("ab"))
fun <T> take(p: P<T>, t: T): List<T> { p.set = t; return listOf(p.got, p.take(t), p.set) }
inline fun inlined(crossinline g: (Int) -> Int): J = J { g(it) }

class LongList : AbstractMutableList<Long>() {
    val l = ArrayList<Long>()
    override val size get() = l.size
    override fun get(index: Int) = l[index]
    override fun add(index: Int, element: Long) { l.add(index, element) }
    override fun removeAt(index: Int) = l.removeAt(index)
    override fun set(index: Int, element: Long) = l.set(index, element)
}
class LongSet : AbstractMutableSet<Long>() {
    val l = HashSet<Long>()
    override val size get() = l.size
    override fun iterator() = l.iterator()
    override fun add(element: Long) = l.add(element)
}
class IntSet : AbstractMutableSet<Int>() {
    val l = HashSet<Int>()
    override val size get() = l.size
    override fun iterator() = l.iterator()
    override fun add(element: Int) = l.add(element)
}
class IntMap : AbstractMap<String, Int>() { override val entries get() = mapOf("k" to 7).entries }
class LongMap : java.util.HashMap<Long, Double>()

@Suppress("UNCHECKED_CAST")
fun main() {
    println(call(J { it + 1 }, 3))
    println(call(object : J { override fun f(t: Int) = t * 2 }, 3))
    val k = 10
    println(call({ x: Int -> x + k }.let { g -> J { g(it) } }, 3))
    println(call(inlined { it - k }, 3))
    println(call(J(Int::inc), 3))
    println(both(NB { 5L }))
    val c: suspend () -> Unit = { val s: S<Int> = SC(); println(s.s(3)) }
    c.startCoroutine(Continuation(EmptyCoroutineContext) { it.getOrThrow() })
    val n: Narrow = Narrowed()
    println("${n.n()} ${n.w}")
    println(take(PMC(Meters(9)), Meters(3)))

    val l = LongList()
    l.add(4L); l.add(5L)
    println("${l.remove(4L)} ${l.remove(4L)} ${(l as MutableCollection<Any?>).remove("x")} ${l.removeAt(0)} $l")
    val s = LongSet()
    s.add(4L)
    println("${s.contains(4L)} ${s.remove(4L)} ${(s as MutableCollection<Any?>).remove(null)} $s")
    val i = IntSet()
    i.add(4)
    println("${i.remove(4)} $i")
    val m = IntMap()
    println("${m.getOrDefault("k", 3)} ${m.getOrDefault("a", 3)} ${(m as Map<Any?, Int>).getOrDefault(1, 4)}")
    val h = LongMap()
    h[1L] = 2.0
    println("${h.remove(1L, 3.0)} ${h.getOrDefault(1L, 9.0)} ${(h as java.util.Map<Any?, Any?>).remove("a", "b")} ${h.remove(1L, 2.0)} $h")
}
