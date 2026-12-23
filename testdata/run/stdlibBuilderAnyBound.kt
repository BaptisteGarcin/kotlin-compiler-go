// A builder's variable whose only bound is Any?, that a parameter, a
// declared type, an assignment, a type argument or a result type gives, is
// inferred as Any?, or as its declared bound. Another bound decides, if
// there is one.
open class Ctl<T> {
    val xs = mutableListOf<T>()
    fun yield(t: T) { xs.add(t) }
    fun get(): T = xs[0]
    fun orNull(): T? = xs.firstOrNull()
}

class NonNull<T : Any> {
    val xs = mutableListOf<T>()
    fun get(): T = xs[0]
}

@Suppress("UNCHECKED_CAST")
fun <T> build(f: Ctl<T>.() -> Unit): Ctl<T> = Ctl<T>().also { it.xs.add("x" as T); it.f() }

@Suppress("UNCHECKED_CAST")
fun <T : Any> buildNonNull(f: NonNull<T>.() -> Unit): NonNull<T> =
    NonNull<T>().also { it.xs.add("n" as T); it.f() }

fun consume(x: Any?) = println("consume $x")
fun consume2(x: Any?, y: Int) = println("consume $x $y")
fun <E> id(x: E): E = x

fun main() {
    val param: Ctl<Any?> = build { consume(get()) }.also { println(it.xs) }
    val inferred = build { consume(get()) }
    inferred.yield(null) // of a Ctl<Any?>
    println(inferred.xs)
    println(param.xs + 1)

    val declared = build { val x: Any? = get(); println(x) }
    declared.yield(1)
    println(declared.xs)
    val nullable = build { consume(orNull()) }
    nullable.yield(null)
    println(nullable.xs)
    val local = build { val y = get(); consume2(y, 2) }
    local.yield(2)
    println(local.xs)
    val assigned = build { var x: Any? = null; consume(x); x = get(); consume(x) }
    assigned.yield(3)
    println(assigned.xs)
    val typeArg = build { println(listOf<Any?>(get())) }
    typeArg.yield(4)
    println(typeArg.xs)
    val branch = build { consume(if (xs.size > 3) null else get()) }
    branch.yield(5)
    println(branch.xs)
    val nested = build { consume(id(get())); val x: Any? = id(get()); println(x) }
    nested.yield(6)
    println(nested.xs)
    val result = build { val f: () -> Any? = { get() }; println(f()) }
    result.yield(7)
    println(result.xs)
    val onDemand = build { consume(get()); println(get().toString().length) }
    onDemand.yield(8)
    println(onDemand.xs)

    // Not a bound where the builder is smart cast, but one outside it.
    val before = build { consume(get()); if (this is Runnable) println("runs") }
    before.yield(9)
    println(before.xs)
    val nestedBuilders = build { val o = this; build { consume(get()); consume(o.xs.size) }; consume(get()) }
    nestedBuilders.yield(10)
    println(nestedBuilders.xs)

    val bounded: NonNull<Any> = buildNonNull { consume(get()) }
    println(bounded.xs)

    val list = buildList { val x: Any? = firstOrNull(); println(x) }
    println(list + null)
    val set: Set<Any?> = buildSet { consume(firstOrNull()) }
    println(set)

    // The others decide.
    val strings = build { consume(get()); yield("s"); val x: Any? = get(); println(x) }
    println(strings.xs.map { it.length })
    val map = buildMap { consume(this["a"]); put("a", 1) }
    println(map.getValue("a") + 1)
}
