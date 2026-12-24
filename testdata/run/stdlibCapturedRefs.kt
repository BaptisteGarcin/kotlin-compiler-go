package capturedrefs

import java.util.concurrent.Callable

fun run(f: () -> Unit) = f()

fun <T> holder(x: T): () -> T {
    var v = x
    run { v = x }
    return { v }
}

fun main() {
    var i = 0
    var l = 0L
    var s = "a"
    var c = 'x'
    var z = false
    var d = 1.5
    var n: Int? = null
    var u = 1u
    run { i++; l += 2; s += "b"; c++; z = !z; d *= 2; n = 5; u += 2u }
    println("$i $l $s $c $z $d $n $u")
    val o = object : Runnable {
        override fun run() { i += 10; s += "c" }
    }
    o.run()
    fun loc() { i += 100 }
    loc()
    println("$i $s")
    println(o.javaClass.declaredFields.map { it.type.name }.sorted())
    println(holder("h")())
    val f: () -> Unit = { i++ }
    val r = Runnable(f)
    r.run()
    println(i)
    println(r.javaClass.name.contains("\$\$Lambda"))
    val g: () -> String = { "called" }
    println(Callable(g).call())
    val cmp: ((String, String) -> Int)? = { a, b -> b.compareTo(a) }
    println(mutableListOf("a", "c", "b").apply { java.util.Collections.sort(this, cmp) })
    val none: ((String, String) -> Int)? = null
    println(mutableListOf("b", "a").apply { java.util.Collections.sort(this, none) })
}
