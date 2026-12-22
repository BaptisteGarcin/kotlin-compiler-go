// An annotation that omits a vararg argument with a default value has the
// default value, and an empty array without one.

@Retention(AnnotationRetention.RUNTIME)
annotation class D(vararg val value: String = ["a", "b"])

@Retention(AnnotationRetention.RUNTIME)
annotation class E(vararg val value: String)

@Retention(AnnotationRetention.RUNTIME)
annotation class N(val d: D, val e: E)

@D @E @N(D(), E()) class Omitted
@D("x") @E("y") @N(D("x"), E("y")) class Passed
@D(*[]) class Empty

fun show(a: Array<out String>) {
    var s = "" + a.size
    for (x in a) s += " " + x
    println(s)
}

fun main() {
    for (c in arrayOf(Omitted::class.java, Passed::class.java)) {
        show(c.getAnnotation(D::class.java).value)
        show(c.getAnnotation(E::class.java).value)
        show(c.getAnnotation(N::class.java).d.value)
        show(c.getAnnotation(N::class.java).e.value)
    }
    show(Empty::class.java.getAnnotation(D::class.java).value)
}
