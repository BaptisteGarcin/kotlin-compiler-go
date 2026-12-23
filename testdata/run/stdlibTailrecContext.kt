// Tail calls that omit default values, in functions with context
// parameters, which come first in the mask of omitted arguments.
context(s: String)
tailrec fun one(n: Int, t: Int = s.length + n): Int = if (n == 0) t else one(n - 1)

context(s: String, k: Int)
tailrec fun two(n: Int, t: Int = n * k, u: String = s + t): String =
    if (n == 0) "$t $u" else if (n % 2 == 0) two(n - 1, u = "u") else two(n - 1, n)

fun main() {
    println(with("abc") { one(3) })
    println(with("abc") { one(0) })
    println(with("abc") { with(5) { two(3) } })
    println(with("abc") { with(5) { two(4) } })
    println(with("abc") { with(5) { two(0, 7) } })
}
