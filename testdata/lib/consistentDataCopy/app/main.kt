import java.lang.reflect.Modifier
import lib.*

// A function of the name copy that the generated one hides unless it
// isn't visible here.
fun Secret.copy(x: Int): String = "extension $x"
fun Inside.copy(x: Int): String = "extension $x"
fun Guarded.copy(x: Int): String = "extension $x"
fun Published.copy(x: Int): String = "extension $x"

fun copies(c: Class<*>) {
    for (m in c.declaredMethods.filter { it.name.startsWith("copy") }.sortedBy { it.name }) {
        println("${c.simpleName}: ${Modifier.toString(m.modifiers)} ${m.name}")
    }
}

fun main() {
    println(Secret.of(1).next())
    println(Secret.of(1).copy(2))
    println(again(Inside.of(3)))
    println(Inside.of(3).copy(4))
    println(Guarded.of(5).doubled())
    println(Guarded.of(5).copy(6))
    println(Published.of(7).copy(8))
    println(Open(1).copy(x = 2))
    println(Generic.of("a").with("b") { it.toString() + it.list.size })
    @Suppress("DATA_CLASS_INVISIBLE_COPY_USAGE_WARNING")
    println(Exposed.of(9).copy(10))
    for (c in listOf(Secret::class, Inside::class, Guarded::class, Published::class, Exposed::class, Open::class, Generic::class)) {
        copies(c.java)
    }
}
