// r?.(f)(a) calls f with receiver r only if r isn't null: as kotlinc, r
// is evaluated first, then f and a, and only if r isn't null.
fun f(): Int.(Int) -> Int {
    println("f")
    return { this + it }
}

fun r(v: Int?): Int? {
    println("r")
    return v
}

fun a(): Int {
    println("a")
    return 10
}

fun main() {
    println(r(1)?.(f())(a()))
    println(r(null)?.(f())(a()))
    val s: String? = "kc"
    val len: String.() -> Int = { length }
    val n: Int = s?.(len)() ?: -1
    println(n)
}
