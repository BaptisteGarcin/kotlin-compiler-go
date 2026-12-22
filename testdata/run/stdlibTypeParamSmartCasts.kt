// Smart casts of values of a type parameter's type to another type
// parameter's, x of type T a T & R after x is R, and of generic types in
// whens, loops, lambdas and members.

import java.io.Closeable

interface Named { val name: String get() = "n"; fun over(x: Int) = "named" }
open class Box<T>(val v: T) { fun get() = v; open fun over(x: String) = "box" }
class NBox<T>(v: T) : Box<T>(v), Named, Closeable { override fun close() { println("close") } }
interface Src<out T> { fun next(): T }
interface Snk<in T> { fun put(t: T) }
class Pipe<T>(var t: T) : Src<T>, Snk<T> { override fun next() = t; override fun put(t: T) { this.t = t } }
fun <T> two(s: Src<T>): T { if (s is Snk<*>) { println(s.next()); return s.next() }; return s.next() }
fun <T> cast(s: Src<T>, t: T): T { @Suppress("UNCHECKED_CAST") (s as Snk<T>); s.put(t); return s.next() }
fun <T> lam(b: Box<T>) { if (b is Named) { val f = { b.name + b.get() + b.over(1) + b.over("") }; println(f()); listOf(b).forEach { println(it.name); println(it.v) } } }
fun <T> nul(b: Box<T>?) { if (b is Named?) println(b?.name); if (b is Closeable) { b.close(); println(b.v); b.use { println(it.v) } } }
fun <T> wh(b: Box<T>): String = when (b) { is NBox -> b.name + b.v; is Named -> "x"; else -> "e" }
fun <T, C> gen(c: C, x: T) where C : Collection<T> { if (c is MutableList<*>) { println(c.size); println(c.contains(x)); println(c.first()) } }
fun <T> lst(c: Collection<T>): T { if (c is RandomAccess) { println(c.size); return c.first() }; return c.last() }
fun <K, V> mp(m: Map<K, V>, k: K): V? { if (m is Cloneable) { return m[k] }; return null }
class H<T>(val b: Box<T>) { fun f(): T { if (b is Named) { println(b.name); return b.v }; return b.get() } }
fun <T : Comparable<T>> cmp(a: T, b: Any): Int { if (b is Box<*> && a is String) return a.length; return 0 }
inline fun <reified R, T> fil(l: List<T>): List<R> { val o = mutableListOf<R>(); for (x in l) if (x is R) { o.add(x) }; return o }
inline fun <reified R : Any, T> fold(x: T, f: (R) -> String): String = if (x is R) f(x) else "no"
fun <T> ret(b: Box<T>) = if (b is Named) b else null
fun <T> elv(b: Box<T>): Box<T> { val n = b as? Named ?: return b; println(n.name); println(b.name); return b }
fun <T> smart(vararg bs: Box<T>) { for (b in bs) { if (b !is Named || b !is Closeable) continue; println(b.name); b.close(); println(b.v) } }
fun <T, R : T> sub(t: T, r: R): R { if (t is R0) println(t); return r }
interface R0
interface A { fun a() = "a" }
interface P { fun p() = "p" }
class AP : A, P, Comparable<AP> { override fun compareTo(other: AP) = 0; override fun toString() = "AP" }
fun <T> both(t: T, l: MutableList<T>) { l.add(t) }
fun <T, R> b1(t: T, r: MutableList<R>, tl: MutableList<T>) { if (t is A) { println(t.a()); tl.add(t) } }
inline fun <T, reified R> b2(t: T, tl: MutableList<T>, rl: MutableList<R>) { if (t is R) { tl.add(t); rl.add(t); both(t, tl); both(t, rl) } }
inline fun <T : A, reified R : P> b3(t: T) { if (t is R) { println(t.a()); println(t.p()) } }
fun <T : A, R : P> b4(t: T): R { @Suppress("UNCHECKED_CAST") (t as R); println(t.a()); println(t.p()); return t }
fun main() {
    println(two(Pipe(3))); println(cast(Pipe("a"), "b")); lam(NBox(1)); nul(NBox('c')); nul<Int>(null); println(wh(NBox(2)))
    gen(mutableListOf(1), 1); println(lst(arrayListOf(1, 2))); println(mp(hashMapOf(1 to 2), 1)); println(H(NBox(5)).f()); println(cmp("abc", Box(1)))
    println(fil<Int, Any>(listOf(1, "a"))); println(fil<String?, Any?>(listOf(null, "a", 1))); println(fold<String, Any>("a") { it.length.toString() }); println(ret(NBox(1)) != null); println(elv(NBox(1)).v); smart(NBox(1), Box(2)); println(sub(1, 2))
    val l = mutableListOf<Any>(); val m = mutableListOf<A>(); b1(AP(), m, l); b2<Any, A>(AP(), l, m); b3<AP, P>(AP()); println(b4<A, P>(AP())); println(l); println(m)
}
