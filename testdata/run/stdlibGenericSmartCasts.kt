// Smart casts of values of generic class types keep the declared type: x of
// type Box<T> is a Box<T> & Named after x is Named, whose members of both
// types it has, and which a call that takes either takes.

import java.io.Closeable
open class Box<T>(var v: T) { fun box() = v; fun add(s: String) = "box $s"; open fun over(x: String) = "B" }
class CBox<T>(v: T) : Box<T>(v), Closeable, Named { override fun close() { println("closed") }; override fun name() = "cbox"; fun x() = 1; override fun over(x: Int) = "I" }
interface Named { fun name(): String; fun over(x: Int): String }
fun <T> takeBox(b: Box<T>): T = b.v
fun <T> id(t: T): T = t
fun <T> a1(x: Box<T>): T { if (x is Closeable) { x.close(); x.add("q"); return takeBox(x) }; return x.v }
fun <T> a2(x: Box<T>): List<Box<T>> { if (x is Closeable) { return listOf(x) }; return emptyList() }
fun <T> a3(x: Box<T>) { if (x is Named) { println(x.over(1)); println(x.over("s")); println(x.name()) } }
fun <T> a4(x: Box<T>): Box<T> { if (x is Closeable) { val y = id(x); y.close(); println(y.box()); return y }; return x }
class H<T>(val b: Box<T>) { fun f(): T { if (b is Named) { println(b.name()); println(b.over("z")); return takeBox(b) }; return b.v } }
fun <T> a5(x: Box<T>) { if (x is Named) { val l = { println(x.over("l")); println(x.over(2)) }; l() } }
fun <T> Box<T>.a6(): T { if (this is Named) { println(name()); println(over("t")); println(over(3)); return takeBox(this) }; return v }
fun <T> a7(x: Box<T>) { if (x is Named) { val y = x; println(y.over("al")); println(y.over(4)) } }
fun <T> a8(x: Box<T>) { if (x !is Named || x !is Closeable) return; println(x.over("m")); println(x.over(5)); x.close(); println(takeBox(x)) }
fun main() { println(a1(CBox("a"))); println(a2(CBox(1)).size); a3(CBox(1)); println(a4(CBox(2)).v); println(H(CBox("h")).f()); a5(CBox(1)); println(CBox(7).a6()); a7(CBox(1)); a8(CBox(9)) }
