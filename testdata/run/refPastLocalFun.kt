// A reference passes a local function that doesn't fit the expected
// type for a top-level one that does.
fun ms(): Int = 1
fun takeI(f: () -> Int) = println(f() + 1)
fun takeS(f: () -> String) = println(f() + "!")

fun main() {
    fun ms(): String = "local"
    takeI(::ms)
    takeS(::ms)
    println(ms())
}
