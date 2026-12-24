// A member of a value of several types, by smart casts, a type
// parameter's bounds or a common supertype, has the intersection of the
// types its declarations give it, as in K2's intersection scope.
interface A {
    val n: Int
    val part: A
    fun self(): A
    fun next(k: Int): A?
}
interface B {
    val m: String
    val part: B
    fun self(): B
    fun next(k: Int): B?
}
interface G<T> { fun get(): T }
class AB(override val n: Int, override val m: String) : A, B {
    override val part: AB get() = AB(n * 10, "p$m")
    override fun self(): AB = this
    override fun next(k: Int): AB? = if (k > 0) AB(n + k, m + k) else null
}
class AC(override val n: Int, override val m: String) : A, B {
    override val part: AC get() = this
    override fun self(): AC = AC(-n, m)
    override fun next(k: Int): AC? = this
}

fun a(x: A) = println("A ${x.n}")
fun b(x: B) = println("B ${x.m}")

fun cast(x: Any) {
    if (x is A && x is B) {
        println(x.self().n + x.self().m.length)
        val y = x.self()
        a(y)
        b(y)
        a(x.self())
        b(x.self())
        println(y.self().self().m + y.self().n)
        println("${x.part.n} ${x.part.m}")
        val z = x.next(1)
        println("${z?.n} ${z?.m} ${x.next(0)?.m}")
    }
}

fun one(x: A): String = if (x is B) x.self().m + x.self().n else "no"

fun <T> bounds(x: T): String where T : A, T : B = x.self().m + x.self().n + x.part.m + x.part.n

fun <T> generic(x: T): String where T : G<AB>, T : A = x.get().m + x.self().n

suspend fun main() {
    cast(AB(1, "one"))
    cast(AC(2, "two"))
    println(one(AB(3, "three")))
    println(bounds(AC(4, "four")))
    for (y in listOf(AB(5, "five"), AC(6, "six")).map { it.self() }) println("${y.n} ${y.m}")
    println((if (Math.abs(-1) == 1) AB(7, "seven") else AC(8, "eight")).self().m)
    println(strings<FI>(FI()))
    strings(FI() as Any)
    safe(FI(), AB(9, "nine"))
    safe(null, null)
    suspended(SI())
    suspended(null)
}

interface FC { fun f(): CharSequence; val v: CharSequence? }
interface FS { fun f(): String?; val v: Any }
class FI : FC, FS { override fun f() = "abc"; override val v = "de" }

// Results of which none is a subtype of the other: a String, not null.
fun <T> strings(x: T): String where T : FC, T : FS = x.f().uppercase() + x.v.length
fun strings(x: Any) {
    if (x is FS && x is FC) {
        val s: String = x.f()
        val v: CharSequence = x.v
        println(s + v)
    }
}

fun safe(x: Any?, y: Any?) {
    if ((x is FS? && x is FC?) && (y is A? && y is B?)) {
        println(x?.f()?.length)
        println(x?.v?.length)
        val z = y?.self()
        println("${z?.n} ${z?.m}")
    }
}

interface SC { suspend fun go(): CharSequence; val q: List<CharSequence> }
interface SS { suspend fun go(): String?; val q: Collection<CharSequence> }
class SI : SC, SS { override suspend fun go() = "suspended"; override val q = listOf("q", "r") }

suspend fun suspended(x: Any?) {
    if (x is SS && x is SC) println(x.go().uppercase() + x.q[1].length)
    if (x is SC? && x is SS?) println(x?.go()?.length)
}
