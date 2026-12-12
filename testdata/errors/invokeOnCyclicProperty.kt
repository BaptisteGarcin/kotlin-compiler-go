// A property whose inferred type a cycle leaves an error, called, gives
// way to a top-level function of its name, as in K2: bar is an Int, and
// bar() in test's initializer is unresolved.
fun test() = 3

class C {
    val bar = test()
    val test = bar() // ERROR unresolved reference
}

fun takeInt(i: Int) {}

fun use(c: C) {
    takeInt(c.bar)
}
