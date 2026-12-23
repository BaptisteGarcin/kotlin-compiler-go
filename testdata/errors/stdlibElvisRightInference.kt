// The right side of an elvis gives the left call's variables its type,
// and no more: its errors are reported once, a branch's null isn't lost,
// and as an argument, where K2 checks the lambda first, it gives nothing
// (kc reports the variable, K2 its use as an Any).
fun <T : Any> find(v: Any?, f: (T) -> Unit): T? = null
fun <T : Any> nul(): T? = null

fun test(b: Boolean, s: String?) {
    val x = find(null) { println(it.length) } ?: if (b) "a" else 1 // ERROR unresolved reference: length
    val y = find(null) { println(it.size) } ?: if (b) "a" else "b" // ERROR unresolved reference: size
    val z = find(null) { println(it.length) } ?: if (b) nope() else "b" // ERROR unresolved reference: nope
    val w: Int = nul() ?: run { "a" } // ERROR type mismatch: inferred type is String but Int was expected
    val v = nul() ?: nul() // ERROR cannot infer type for type parameter 'T'
    println(find(null) { println(it.length) } ?: if (b) "a" else "b") // ERROR cannot infer type for type parameter 'T'
    val q = if (b) nul() else 1
    q + 1 // ERROR operator '+' cannot be applied to Int? and Int
    val r: Int = if (b) nul() else 1 // ERROR cannot infer type for type parameter 'T'
    val t = s ?: find(null) { println(it.length) }
    t.length // ERROR only safe (?.) or non-null asserted (!!.) calls are allowed
}
