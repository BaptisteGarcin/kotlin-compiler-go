// The right side of an elvis gives the call on its left its type variables
// before that call's lambda is analyzed wherever the elvis is completed on
// its own: properties, inferred bodies, receivers, operands, statements,
// templates, a when's subject and a loop's range.

fun <R> find(f: (R?) -> Int): R? = null
fun <T, R> Iterable<T>.fnd(d: R? = null, f: (T, R?) -> Unit): R? { forEach { f(it, d) }; return d }
val p1 = find { it?.length ?: 3 } ?: "p1"
fun e1() = find { it?.length ?: 3 } ?: "e1"
fun e2() { println((find { it?.length ?: 3 } ?: "e2").length) }
fun e3() { find { it?.length ?: 3 } ?: "e3" }
fun e4() { val x = find { it?.length ?: 3 } ?: "e4"; println(x) }
fun e6(): String { return find { it?.length ?: 3 } ?: "e6" }
fun e7() { val l = { find { it?.length ?: 3 } ?: "e7" }; println(l()) }
class K { val q = find { it?.length ?: 3 } ?: "q"; val g get() = find { it?.length ?: 3 } ?: "g" }
fun e8() { "${find { it?.length ?: 3 } ?: "e8"}".let(::println) }
fun e9() = run { find { it?.length ?: 3 } ?: "e9" }
fun <T : Any> foo(f: (T) -> Unit): T? = null
class Reg { fun <T : Any> look(k: String, f: (T) -> Unit = {}): T? = null }
val Reg.ext get() = look("a") { println(it) } ?: 5
val list = foo { it.size } ?: listOf(1, 2)
private val lz by lazy { foo { it.length } ?: "lz" }
fun chain() = (foo { it.length } ?: "chain").uppercase().length
fun safe() = 1
fun nested() = foo { it.length } ?: (foo { it.length } ?: "nested")
fun jump(): Int { foo<String> { it.length } ?: return 1; return 2 }
fun branch(b: Boolean) = if (b) "x" else find { it?.length ?: 0 } ?: "br"
fun loc(): String {
 fun g() = find { it?.length ?: 3 } ?: "loc"
 return g() }
fun ob(): Any { val o = object { val z = find { it?.length ?: 3 } ?: "ob" }; return o.z.length }
fun wh(i: Int) = when (i) { 0 -> "z"; else -> "w" }.let { a -> find { it?.length ?: 3 } ?: a }
fun tpl(n: Int) = "a${foo { it.length } ?: "t"}b${find { it?.toInt() ?: 0 } ?: n}"
fun getr() = (foo { it.length } ?: "g").length + (foo { it.size } ?: listOf("a")).size
var pv = foo { it.inc() } ?: 7

fun ops(): String {
    val a = (foo { it.length } ?: "a") == "a"
    val b = (foo { it.length } ?: "b") < "c"
    val c = (foo { it.length } ?: "c")[0]
    val d = 'd' in (foo { it.length } ?: "d")
    val e = (foo { it.length } ?: "e") is String
    val f = (foo { it.length } ?: "f") as CharSequence
    val g = (foo { it.inc() } ?: 3)..5
    val h = foo { it.length } ?: "h" ?: "i"
    val i = -(foo { it.inc() } ?: 3) * 2
    val j = !(foo { it.not() } ?: true)
    return "$a$b$c$d$e$f$g$h$i$j"
}
fun right(x: Int?) = foo { it.toString() } ?: (x ?: "nested")
fun sum(x: Int?) = foo { it.length } ?: ("a" + x)
fun range() { for (c in foo { it.length } ?: "xy") print(c); println() }
fun subject() = when (foo { it.length } ?: "") { "" -> 1; else -> 2 }
fun raise(): Int = try { throw foo { it.message } ?: Exception("e") } catch (e: Exception) { e.message!!.length }

fun main() {
    println(p1); println(e1()); e2(); e3(); e4(); println(e6()); e7(); println(K().q + K().g); e8(); println(e9())
    println(Reg().ext); println(list); println(lz); println(chain()); println(safe()); println(nested()); println(jump()); println(branch(false)); println(loc()); println(ob()); println(wh(0)); println(tpl(4)); println(getr()); println(pv)
    listOf(1).map { x -> foo { it.length } ?: "m$x" }.forEach { println(it.length) }
    with("w") { foo { it.length } ?: this }.also { println(it) }
    println(ops()); println(right(null)); println(right(2)); println(sum(1)); range(); println(subject()); println(raise())
}
