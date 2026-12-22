// X?::m of a built-in type X, whose companion has an m too: as in kotlinc,
// the reference is bound to the companion, unless the expected type wants
// one that takes an X?.

fun p1(f: () -> String) = "bound"
fun p1(f: (Int) -> String) = "other"
fun p2(f: (Int) -> String) = "other"
@JvmName("p2Nullable") fun p2(f: (String?) -> String) = "unbound"
fun p3(f: () -> Int) = "bound"
fun p3(f: (Int?) -> String) = "unbound"
fun p4(f: (String?) -> Int) = "one"
fun p4(f: (String?, Int) -> Int) = "two"

fun take(f: (String?) -> String) = f(null)
fun <T> apply1(f: (T) -> String, x: T) = f(x)
fun make(): (Long?) -> String = Long?::toString

fun same(name: String, a: Any, b: Any) {
    println("$name ${a == b} ${a.hashCode() == b.hashCode()}")
}

fun main() {
    val a: (String?) -> String = String?::toString
    println("${a(null)} ${a("s")}")
    val b: (Int?) -> String = Int?::toString
    println("${b(null)} ${b(1)}")
    val c: (Boolean?) -> String = Boolean?::toString
    println("${c(null)} ${c(true)}")
    val d: (String?) -> Int = String?::hashCode
    println("${d(null)} ${d("s")}")
    val e: (Int?) -> Int = Int?::hashCode
    println("${e(null)} ${e(7)}")
    val f: (String) -> String = String?::toString
    println(f("x"))
    val g: String?.() -> String = String?::toString
    println("${null.g()} ${"y".g()}")
    val h: (String?) -> Any = String?::toString
    println(h(null))
    println("${make()(null)} ${make()(5L)}")

    println(listOf("a", null).map(String?::toString))
    println(listOf(1, null).map(Int?::hashCode))
    println(listOf("b", null).sortedBy(String?::toString))
    println(take(String?::toString))
    println(apply1(String?::toString, null))
    println("${p1(String?::toString)} ${p2(String?::toString)} ${p3(Int?::toString)} ${p3(Int?::hashCode)} ${p4(String?::hashCode)}")

    val a2: (String?) -> String = String?::toString
    same("String?::toString", a, a2)
    same("Any?::toString", a, Any?::toString)
    same("String?::hashCode", d, String?::hashCode)
    println(a)

    // Bound to the companion.
    val i: () -> String = String?::toString
    val j = String?::toString
    same("bound", i, j)
    println("${i() == String.toString()} ${j() == String.toString()}")
    println((Int?::hashCode)() == Int.hashCode())
}
