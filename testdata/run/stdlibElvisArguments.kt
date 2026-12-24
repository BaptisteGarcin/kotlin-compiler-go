// An elvis passed for a type that the call infers has K2's variable K of
// its own: its right side gives the call on its left its variables before
// that call's lambda is analyzed, as where the elvis is an initializer.
// A branch of its right side that is a nullable generic call takes the
// type from the left side or the other branches, and makes it nullable.
import kotlin.reflect.typeOf

@Suppress("UNCHECKED_CAST")
fun <T : Any> find(v: Any?, f: (T) -> Unit): T? = (v as T?)?.also(f)
@Suppress("UNCHECKED_CAST")
fun <T> lookup(v: Any?): T? = v as T?
fun <A> id(a: A): A = a
fun <A : CharSequence> chars(a: A): A = a
fun <A, B> pass(a: A, f: (A) -> B): B = f(a)
fun <A> first(a: List<A>): A = a[0]
class Box<T>(val v: T)
inline fun <reified T> show(name: String, v: T) = println("$name: ${typeOf<T>()} = $v")

fun args(v: String?) {
    val a = listOf(find(v) { print("${it.length} ") } ?: "d")
    show("listOf", a)
    val b = id(find(v) { print("${it.length} ") } ?: "d")
    show("id", b)
    val c = chars(find(v) { print("${it.uppercase()} ") } ?: "d")
    show("chars", c)
    val d = mapOf("a" to (find(v) { print("${it.length} ") } ?: "d"))
    show("mapOf", d)
    val e = Box(find(v) { print("${it.length} ") } ?: "d").v.length
    show("Box", e)
    val f: List<CharSequence> = listOf(find(v) { print("${it.uppercase()} ") } ?: "d", "e")
    show("expected", f)
    val g = pass(find(v) { print("${it.length} ") } ?: "d") { it.length }
    show("pass", g)
    val h = first(find(v?.let { listOf(it) }) { print("${it.size} ") } ?: listOf("d"))
    show("first", h)
    val i = listOf(find(v) { print("${it.length} ") } ?: find(v) { print("${it.length} ") } ?: "d")
    show("chain", i)
    val j = listOf(find(v) { print("${it.length} ") } ?: if (v == null) "n" else "d")
    show("if", j)
}

fun branches(v: String?, b: Boolean) {
    val a = lookup(v) ?: if (b) lookup(null) else "d"
    show("if", a)
    val c = v ?: when { b -> lookup("w"); else -> "d" }
    show("when", c?.length)
    val d = lookup(v) ?: try { lookup("t") } catch (e: Exception) { "d" }
    show("try", d)
    val e = find(v) { print("${it.length} ") } ?: if (b) lookup(null) else "d"
    show("lambda", e)
    val f = listOf(lookup(v) ?: if (b) lookup(null) else "d")
    show("argument", f)
}

fun main() {
    args("abc")
    args(null)
    branches("abc", true)
    branches(null, true)
    branches(null, false)
}
