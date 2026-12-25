// The variables of Java's generic calls take the bounds of the
// parameters they are passed for, T! <: T : Any.
import java.util.Collections
import java.util.Optional

fun <T : Any> any(o: Optional<T>): String = "any ${o.isPresent}"
fun <T : CharSequence> chars(o: Optional<T>): String = "chars ${o.isPresent}"
fun <T : Any> same(o: Optional<T>): Optional<T> = o

class Matchers {
    fun <T : Any> attribute(name: String, m: Optional<T>) = "$name matcher"
    fun attribute(name: String, m: Any) = "$name value"
}

class Box<T>(val v: T?)
fun <T> box(): Box<T> = Box(null)
fun <T : Any> nullable(b: Box<T?>): String = "nullable ${b.v}"

fun main() {
    println(any(Optional.empty()))
    println(chars(Optional.empty()))
    println(any(same(Optional.empty())))
    println(any(Optional.ofNullable(null)))
    println(Matchers().attribute("owner", Optional.empty()))
    println(Matchers().attribute("owner", "x"))
    println(nullable(box()))
    println(Collections.emptyList<String>().size)
}
