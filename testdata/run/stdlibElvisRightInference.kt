// The right side of an elvis gives the variables of the call on its left
// their types, before that call's lambda is checked, whatever the right
// side is: an if, a when, a try, a call with a lambda, an object. So does
// the other branch of an if those of a nullable generic call.
fun <T : Any> find(v: Any?, f: (T) -> Unit): T? {
    @Suppress("UNCHECKED_CAST")
    if (v != null) f(v as T)
    @Suppress("UNCHECKED_CAST")
    return v as T?
}
fun <T : Any> nul(): T? = null
fun <T> any(): T? = null

fun early(p: String?): String {
    val x = find(p) { println(it.length) } ?: if (p == null) return "none" else p + "!"
    return x.trim()
}

fun loops() {
    for (i in 0..3) {
        val x = find(if (i == 3) "abc" else null) { println(it.length) } ?: if (i == 0) continue else if (i == 2) break else "q$i"
        println(x.length)
    }
}

fun body(b: Boolean) = find(null) { println(it.length) } ?: try { if (b) "ab" else throw Exception() } catch (e: Exception) { "x" }

fun oneOf(x: Int) = if (x > 1) nul() else x

fun main(args: Array<String>) {
    val e = args.isEmpty()
    val a = find("s") { println(it.length) } ?: if (e) "ab" else "c"
    println(a.length)
    val b = find(null) { println(it.length) } ?: when (args.size) { 0 -> "ab"; else -> "c" }
    println(b.length)
    val c = find(null) { println(it.length) } ?: run { "ab" }.trim()
    println(c.length)
    val d = find(1 to 1) { println(it.first + 1) } ?: (1 to 2)
    println(d.second)
    val f = find(listOf(1)) { println(it.size) } ?: listOf("a").map { it.length }
    println(f.sum())
    val g = find(null) { println(it.length) } ?: if (e) { val q = "z"; q } else "c"
    println(g.length)
    val h = find(null) { println(it.plus(1)) } ?: (1 + 2)
    println(h + 1)
    val i = find(null) { println(it.sum()) } ?: run {
        class L(val n: Int)
        val o = object { val q = 3 }
        listOf(L(1).n, o.q)
    }
    println(i.sum())
    val j = find(null) { it.run() } ?: object : Runnable { override fun run() = println("object") }
    j.run()
    val k = find(null) { println(it(1)) } ?: { n: Int -> n + 1 }
    println(k(1))
    println(early(null))
    println(early("abc"))
    loops()
    println(body(true) + body(false))
    println("${find(null) { println(it.length) } ?: if (e) "ab" else "c"}")
    println(listOf(1, 2).map { n -> find(null) { println(it.length) } ?: if (n == 1) return@map "one" else "other" })

    // Without a lambda, and in chains.
    val l = nul() ?: if (e) "a" else "b"
    println(l.length)
    val m = nul() ?: run { 1 }
    println(m + 1)
    val n = nul() ?: nul() ?: "abc"
    println(n.length)
    val o = find(null) { println(it.length) } ?: find("xy") { println(it.length) } ?: "abc"
    println(o.length)
    println(listOf(nul() ?: run { 1 }).sum())
    // The left side's type gives a nullable call's on the right.
    val s: String? = null
    val p = s ?: find("p") { println(it.length) }
    println(p?.length)

    // The branches of an if, a when and a try.
    val q = if (e) nul() else 1
    println(q?.plus(1))
    val r = when { !e -> listOf(1); else -> any() }
    println(r?.size)
    val t = try { nul() } catch (e: Exception) { "c" }
    println(t?.length)
    println("${oneOf(1)} ${oneOf(2)}")
}
