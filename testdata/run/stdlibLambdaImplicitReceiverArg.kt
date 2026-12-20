// A lambda or an anonymous function called where it is written, without
// its first argument: as in K2, an implicit receiver is passed for it,
// the innermost whose type fits.

class Foo(val n: Int) {
    fun a() = with("s") { { d: Foo -> d.n + length }() }
    fun b() = { d: Foo, e: Int -> d.n * e }(3)
    fun c() = (fun(d: Foo) = d.n + 100)()
    fun d() = with(7) { { d: Int -> d + n }() }
}

fun Int.ext() = { d: Int -> d * 2 }()

fun main() {
    val f = Foo(5)
    println(listOf(f.a(), f.b(), f.c(), f.d(), 21.ext()))
}
