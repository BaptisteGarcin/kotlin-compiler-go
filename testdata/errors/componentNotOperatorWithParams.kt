class MyClass {
    fun component1(i: Int) {}
    operator fun component2() = 2
}

fun test(mc1: MyClass) {
    val (a, b) = mc1 // ERROR 'operator' modifier is required on 'component1'
}
