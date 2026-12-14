// An integer literal decides between the overloads of a reference:
// doSomething(Char) can't take 42, so the Unit overload is chosen.
fun <T> myForEach(c: Collection<T>, f: (T) -> Unit) { for (e in c) f(e); println("unit") }
@JvmName("myForEachLong")
fun <T> myForEach(c: Collection<T>, f: (T) -> Long) { for (e in c) println(f(e)); println("long") }
fun doSomething(x: Int) { println("int " + x) }
fun doSomething(x: Char): Long = x.code.toLong()

fun main() {
    myForEach(setOf(42), ::doSomething)
    myForEach(setOf('a'), ::doSomething)
}
