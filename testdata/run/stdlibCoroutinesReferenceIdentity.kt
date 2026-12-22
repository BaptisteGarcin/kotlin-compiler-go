// References of suspend function types whose invoke is a state machine:
// those that ignore the function's result, those to inline suspend
// functions, and those to ones that return a value class over a
// reference. They are reference objects too, equal to those to the same
// function.
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.flowOf
import kotlinx.coroutines.flow.onEach
import kotlinx.coroutines.flow.toList
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.yield
import kotlin.reflect.KCallable

@JvmInline
value class Name(val s: String)

class Box(val n: Int) {
    suspend fun add(x: Int): Int {
        yield()
        println("add $x")
        return n + x
    }

    suspend fun name(): Name {
        yield()
        return Name("box$n")
    }

    suspend inline fun times(x: Int): Int {
        yield()
        delay(1)
        return n * x
    }

    fun implied(): suspend (Int) -> Unit = ::add
}

suspend fun count(s: String, extra: Int = 1): Int {
    yield()
    println("count $s")
    return s.length + extra
}

suspend fun named(s: String): Name {
    yield()
    return Name(s)
}

suspend fun result(n: Int): Result<Int> {
    yield()
    return Result.success(n)
}

suspend fun maybe(s: String?): Name? {
    yield()
    return s?.let(::Name)
}

suspend inline fun twice(x: Int): Int {
    yield()
    val y = x * 2
    yield()
    return y
}

suspend fun fails(): Int {
    yield()
    throw IllegalStateException("failed")
}

suspend fun sum(vararg xs: Int): Int {
    yield()
    println("sum ${xs.sum()}")
    return xs.sum()
}

fun same(name: String, a: Any, b: Any) {
    println("$name: ${a == b} ${a.hashCode() == b.hashCode()} $a ${(a as? KCallable<*>)?.name}")
}

suspend fun runUnit(f: suspend () -> Unit) = f()

fun main() = runBlocking {
    val a: suspend (String) -> Unit = ::count
    val b: suspend (String) -> Unit = ::count
    same("count", a, b)
    println(a("x"))
    val v: suspend (Int, Int) -> Unit = ::sum
    val v2: suspend (Int, Int) -> Unit = ::sum
    same("sum", v, v2)
    v(1, 2)

    val n: suspend (String) -> Name = ::named
    val n2: suspend (String) -> Name = ::named
    same("named", n, n2)
    println("${n("n")} ${n("n").s}")
    val r: suspend (Int) -> Result<Int> = ::result
    println("${r(1)} ${r(2).getOrNull()}")
    val m: suspend (String?) -> Name? = ::maybe
    println("${m("m")} ${m(null)}")

    val t: suspend (Int) -> Int = ::twice
    val t2: suspend (Int) -> Int = ::twice
    same("twice", t, t2)
    println(t(4) + t2(5))

    val box = Box(10)
    val add: suspend (Int) -> Unit = box::add
    same("add", add, box.implied())
    println(add == Box(10).implied())
    add(1)
    val any: suspend (Box, Int) -> Unit = Box::add
    any(box, 2)
    val name: suspend () -> Name = box::name
    println(name().s)
    val times: suspend (Int) -> Int = box::times
    same("times", times, box::times)
    println(times(3))

    try {
        runUnit(::fails)
    } catch (e: IllegalStateException) {
        println(e.message)
    }
    println(flowOf(1, 2).onEach(box::add).toList())
}
