// The common supertype of builtin types, Number & Comparable<*> or
// Comparable<*> & Serializable, is approximated as Any in declarations,
// as kotlinc does, and erases to Object.

fun mix(b: Boolean) = if (b) 1 else ""
fun nums(b: Boolean, i: Int, l: Long) = if (b) i else l
fun <T> sel(a: T, b: T): T = a
private fun privMix(b: Boolean) = if (b) 'c' else 2.5

fun main() {
    println(mix(true))
    println(mix(false))
    println(nums(false, 1, 2L))
    val n = if (mix(true) == 1) 3 else 4L
    println(n.toDouble() + 1)
    val s: java.io.Serializable = sel(1, "x")
    println(s)
    val c: Comparable<*> = sel("a", 'b')
    println(c)
    println(privMix(false))
    println(listOf(1, "a", 2L).joinToString())
    val xs = listOf(1, 2L, 3.0)
    println(xs.sumOf { it.toDouble() })
}
