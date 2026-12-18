// StringBuilder and StringBuffer join to java.lang.AbstractStringBuilder,
// a package-private class.

fun <T : CharSequence> second(a: T, b: T): T = b

fun <T> id(t: T): T = t

fun take(c: CharSequence) = c.length

fun main() {
    val x = second(StringBuilder("f"), StringBuffer("gh"))
    println(x)
    val c: CharSequence = x
    println(c)
    println(take(second(StringBuilder("f"), StringBuffer("gh"))))
    val y = if (c.length > 1) StringBuilder("a") else StringBuffer("b")
    println(take(y))
    println(id(y))
    val l = listOf(StringBuilder("f"), StringBuffer("gh"))
    println(l)
    println(l.first())
    val m = mutableListOf(x, y)
    m.add(StringBuilder("q"))
    println(m)
    var w = x
    w = y
    println(w)
    val f = { second(StringBuilder("f"), StringBuffer("gh")) }
    println(f())
    println(x == y)
    println("$x$y")
}
