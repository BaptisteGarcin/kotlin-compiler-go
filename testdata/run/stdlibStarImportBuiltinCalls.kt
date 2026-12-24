import java.text.*
import java.util.function.*
import java.util.stream.Stream

// The built-in interfaces of the default imports come before the star
// imports, but have no constructor, so a call or a constructor reference of
// their name is the star-imported Java class's: Function { } of
// java.util.function.* is a SAM constructor, and Annotation("x") of
// java.text.* a constructor. As types they stay kotlin.Function and
// kotlin.Annotation.

fun shout(s: String) = s.uppercase()

fun run(f: java.util.function.Function<String, Int>) = f.apply("four")

fun kotlinType(f: Function<Int>) = f is java.util.function.Function<*, *>

fun isKotlinFunction(x: Any) = x is Function<*>

fun isKotlinAnnotation(x: Any) = x is Annotation

class Scope {
    fun Annotation(a: Int, b: Int) = a + b

    fun call() = Annotation("in a class").value
}

fun main() {
    val f = Function<String, Int> { it.length }
    println(f.apply("abc"))
    println(f.andThen { it * 2 }.apply("abc"))
    val expected: java.util.function.Function<String, Int> = Function { it.length + 1 }
    println(expected.apply("abc"))
    println(Function { s: String -> s.reversed() }.apply("abc"))
    println(Function<String, String>(::shout).apply("abc"))
    println(run(Function { it.length }) + run(Function<String, Int> { it.length * 10 }))
    println(Stream.of("a", "bb").map(Function<String, Int> { it.length }).toList())
    println(listOf("a", "bb").map(Function<String, Int> { it.length }::apply))
    println(Supplier<Int> { 1 }.get())

    println(kotlinType { 1 })
    println(isKotlinFunction(f))
    println(isKotlinFunction({ 1 }))
    println(Function::class == kotlin.Function::class)

    val a = Annotation("x")
    println(a.value)
    println(isKotlinAnnotation(a))
    val make: (Any?) -> java.text.Annotation = ::Annotation
    println(make("y").value)
    println(Scope().call())
}
