fun expect1(f: (A) -> Unit) = f
fun expect0(f: () -> String) = f

fun foo(): String = ""
fun bar(s: String) {}

class A {
    fun foo() {}
    fun bar() {}
    fun baz() {}

    fun main() {
        expect0(::foo)
        expect1(::foo) // ERROR none of the 2 candidates for ::foo
        expect1(::bar) // ERROR none of the 2 candidates for ::bar
        expect1(::baz) // ERROR baz
    }
}
