import java.util.function.Supplier

// Without a star import of java.util.function, Function is kotlin.Function,
// of one type argument, which function types are subtypes of.

fun arity(f: Function<Int>) = when (f) {
    is Function0<*> -> 0
    is Function1<*, *> -> 1
    else -> -1
}

class Three : Function<Int>, () -> Int {
    override fun invoke() = 3
}

fun main() {
    val f: Function<Int> = { 1 }
    println(arity(f))
    println(arity { s: String -> s.length })
    println(arity(Three()))
    println(Function::class == kotlin.Function::class)
    println((f as Any) is java.util.function.Function<*, *>)
    println(Supplier { 2 }.get())
}
