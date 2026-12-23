// kotlinc: -jvm-default=disable
// Members that class delegation and interfaces' bodies implement, called
// through each of the interfaces that declare them: a T member that is an
// Int there returns the box.
interface I<T> { fun f(): T; val p: T; val String.e: T; var v: T }
interface J : I<Int> { override fun f(): Int; override val p: Int; override val String.e: Int; override var v: Int }
class JI : J { override fun f() = 1; override val p = 2; override val String.e get() = length; override var v = 4 }
class X(j: J) : J by j
class XI(j: I<Int>) : I<Int> by j
interface D : I<Int> { override fun f() = 7; override val p get() = 8; override val String.e get() = 9 }
class DC : D { override var v = 5 }
interface GI<T> { val t: T; fun g(): T }
interface GS : GI<String> { override val t get() = "t"; override fun g() = "g" }
class GC : GS
fun <T> use(name: String, i: I<T>) {
    fun t(n: String, b: () -> Any?) = println("$name.$n " + try { b().toString() } catch (e: Throwable) { e.javaClass.simpleName })
    t("f") { i.f() }; t("p") { i.p }; t("e") { with(i) { "abc".e } }; t("v") { i.v = i.v; i.v }
}
fun useJ(name: String, i: J) {
    fun t(n: String, b: () -> Any?) = println("$name.J.$n " + try { b().toString() } catch (e: Throwable) { e.javaClass.simpleName })
    t("f") { i.f() + 1 }; t("p") { i.p + 1 }; t("e") { with(i) { "abc".e + 1 } }; t("v") { i.v += 1; i.v }
}
fun <T> useG(i: GI<T>) { println(try { "${i.t} ${i.g()}" } catch (e: Throwable) { e.javaClass.simpleName }) }
fun main() {
    use("X", X(JI())); useJ("X", X(JI())); use("XI", XI(JI())); use("DC", DC())
    val o = object : J by JI() {}
    use("o", o); useJ("o", o); useG(GC())
}
