// MULTIPLE_VARARG_PARAMETERS can be suppressed: positional arguments go
// to the first vararg, the second is passed by name or left empty.
@Suppress("MULTIPLE_VARARG_PARAMETERS")
fun f2(vararg x: Int, vararg y: Int): Int {
    var s = 0
    for (i in x) s += i
    for (i in y) s += 10 * i
    return s + 100 * y.size
}

fun main() {
    println(f2(1, 2))
    println(f2(1, y = intArrayOf(3, 4, 5)))
    println(f2())
    println(f2(x = intArrayOf(7), y = intArrayOf(1)))
}
