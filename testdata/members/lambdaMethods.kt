package lambdamethods

// The methods of lambdas created with invokedynamic: as kotlinc's, they
// take the lambda's own types and return its result's, take this and
// the captures in the order of first use, and an object's lambdas read
// its instance rather than capture it.

class Host(val k: Long) {
    fun cap(n: Int): (Int) -> Long = { it + n + k }
    fun order(s: String): () -> String = { s + k + this }
    fun thisFirst(s: String): () -> String = { "$k$s" }
    fun unit(): (String) -> Unit = { println(it + k) }
    fun nullable(): (String?) -> Int? = { it?.length }
    fun <T> generic(t: T): (T) -> T = { t }
    fun two(): (String, String) -> Int = { a, b -> a.compareTo(b) }
    fun boxed(): (Int?) -> Int = { it ?: 0 }
    val field = { x: Double -> x * k }
    companion object {
        val c = 3
        fun fromCompanion(): () -> Int = { c }
    }
}

object Obj {
    val y = 2
    fun g(): () -> Int = { y }
    val lazyY by lazy { y + 1 }
}

fun interface IntOp {
    fun op(i: Int): Int
}

fun interface Gen<T> {
    fun op(t: T): T
}

fun cmp(): Comparator<String> = Comparator { a, b -> a.length - b.length }

fun sam(): IntOp = IntOp { it * 2 }

fun genSam(): Gen<Char> = Gen { it }

fun prims(): (Int, Long, Double, Char, Boolean) -> String = { i, l, d, c, b -> "$i$l$d$c$b" }

fun any(): (Any?) -> Any? = { it }

val top = { s: String -> s.length }

val lazyTop by lazy { "t" }
