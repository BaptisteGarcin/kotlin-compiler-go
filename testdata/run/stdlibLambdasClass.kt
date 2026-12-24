// kotlinc: -Xlambdas=class
package lambdasclass

class Counter(private val start: Int) {
    private var hidden = 0
    fun adder(): (Int) -> Int = { start + it + hidden++ }
    fun nested(): () -> () -> String = { { "nested $start" } }
}

fun interface Op { fun apply(x: Int): Int }

fun twice(f: (Int) -> Int, x: Int) = f(f(x))

inline fun <T> keep(noinline f: () -> T): () -> T = f

val top = { "top" }

fun <T> generic(x: T): (T) -> List<T> = { listOf(x, it) }

fun main() {
    var n = 0
    val inc = { n++ }
    inc(); inc()
    println(n)
    val c = Counter(10)
    val add = c.adder()
    println(add(1) + add(2))
    println(c.nested()()())
    println(twice({ it * 3 }, 2))
    val op = Op { it + 1 }
    println(op.apply(1))
    println(keep { "kept" }())
    println(top())
    println(generic("a")("b"))
    val a = { 1 }
    val b = { x: String, y: Int -> x.length + y }
    println(a.javaClass.name)
    println(b.javaClass.name)
    println(inc.javaClass.name)
    println(a.javaClass.superclass.name)
    println(a)
    println(b)
    println(a === { 1 })
    val obj = object { override fun toString() = "obj" }
    println(obj)
    println(listOf(3, 1, 2).sortedBy { -it })
    println(listOf(1, 2, 3).map { x -> { x * n } }.map { it() })
}
