// kotlinc: -Xcallable-references-to-contextual -opt-in=kotlin.ExperimentalContextParameters
// References to declarations with context parameters
// (CallableReferencesToContextual): the context arguments in scope are
// bound into the reference, whose type doesn't take them, and which
// compares equal to another with the same values.
import kotlin.jvm.internal.CallableReference
import kotlin.reflect.KMutableProperty0
import kotlin.reflect.KProperty1

class Logger(val name: String) {
    override fun equals(other: Any?) = other is Logger && other.name == name
    override fun hashCode() = name.hashCode()
    override fun toString() = "Logger($name)"
}

context(logger: Logger)
fun info(s: String) = "${logger.name}: $s"

context(logger: Logger, n: Int)
fun repeat(s: String) = "${logger.name}: " + s.repeat(n)

context(logger: Logger)
fun withDefault(s: String, suffix: String = "!") = "${logger.name}: $s$suffix"

context(logger: Logger)
fun count(vararg xs: Int) = "${logger.name}: ${xs.size}"

context(logger: Logger)
val label: String get() = "label of ${logger.name}"

var store = mutableMapOf<String, Int>()

context(logger: Logger)
var counter: Int
    get() = store[logger.name] ?: 0
    set(v) { store[logger.name] = v }

class Box(val v: Int) {
    context(logger: Logger)
    fun show(prefix: String) = "${logger.name}: $prefix$v"

    context(logger: Logger)
    val shown: String get() = "${logger.name} sees $v"
}

context(logger: Logger)
fun String.shout() = "${logger.name}: ${uppercase()}"

object Registry {
    context(logger: Logger)
    @JvmStatic
    var entry: String
        get() = "entry of ${logger.name}"
        set(v) { println("set entry $v by ${logger.name}") }
}

fun interface Action {
    fun run(s: String): String
}

fun apply(a: Action, s: String) = a.run(s)

fun call(f: (String) -> Unit, s: String) = f(s)

context(logger: Logger)
fun noted(s: String) { println("noted ${logger.name}: $s") }

fun main() {
    with(Logger("a")) {
        val f = ::info
        println(f("hello"))
        println(f.name)
        with(3) {
            val r = ::repeat
            println(r("ab"))
            println((r as CallableReference).boundContextArguments.toList())
        }
        val d: (String) -> String = ::withDefault
        println(d("default"))
        val v: () -> String = ::count
        println(v())
        val v2: (Int, Int) -> String = ::count
        println(v2(1, 2))
        println(::label.get())
        println(::label.name)
        val c: KMutableProperty0<Int> = ::counter
        c.set(c.get() + 5)
        println(c.get())
        println(counter)
        val b = Box(7)
        println(b::show.invoke("v="))
        println(Box::show.invoke(Box(8), "w="))
        val s: KProperty1<Box, String> = Box::shown
        println(s.get(b))
        println(b::shown.get())
        println("x"::shout.invoke())
        println(String::shout.invoke("y"))
        println(Registry::entry.get())
        Registry::entry.set("e")
        println(apply(::info, "via fun interface"))
        call(::noted, "unit")
        val g = ::info
        println(f == g)
        println(f.hashCode() == g.hashCode())
        with(Logger("a")) {
            println(f == ::info)
        }
        with(Logger("b")) {
            println(f == ::info)
            println(::info.invoke("in b"))
            println((::info as CallableReference).boundContextArguments.toList())
        }
    }
}
