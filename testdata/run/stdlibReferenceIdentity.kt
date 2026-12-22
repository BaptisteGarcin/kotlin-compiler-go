// Callable references are objects that equal the references to the same
// property or function, whatever their expected type: of a function type
// too, also to a function the standard library or a built-in class has.
import kotlin.reflect.KCallable
import kotlin.reflect.KMutableProperty0
import kotlin.reflect.KMutableProperty1
import kotlin.reflect.KProperty0
import kotlin.reflect.KProperty1

open class Base(val x: Int, var y: Int) {
    fun m() = x
    fun viaThis(): () -> Int = this::x
    fun implied(): () -> Int = ::x
    fun impliedFun(): () -> Int = ::m
    fun string(): () -> String = ::toString
    inner class Inner(val n: Int) {
        fun outer(): () -> Int = ::x
        fun outerFun(): () -> Int = ::m
        fun make(): (Int) -> Inner = ::Inner
    }
    companion object {
        val c = 7
        fun f() = 8
    }
    fun companionProp(): () -> Int = ::c
    fun companionFun(): () -> Int = ::f
}

class Sub(x: Int) : Base(x, x)

val top = 1
var topVar = 2
fun ext(b: Base) = b.x
fun Base.e() = "Base"
fun Sub.e() = "Sub"
val Base.p get() = "Base"
val Sub.p get() = "Sub"

fun ignored(a: Any): Int = a.hashCode()
fun defaults(a: Int, b: Int = 1) = a + b
fun numbers(vararg xs: Int) = xs.sum()

@JvmInline
value class Id(val s: String) {
    val size get() = s.length
    fun twice() = s + s
}

fun same(name: String, a: Any, b: Any) {
    println("$name: ${a == b} ${a.hashCode() == b.hashCode()}")
}

fun show(name: String, a: Any) {
    println("$name: $a ${(a as? KCallable<*>)?.name}")
}

fun <T, R> pass(f: (T) -> R): (T) -> R = f
fun ofSub(f: (Sub) -> String) = f(Sub(1))
inline fun ofSubInline(f: (Sub) -> String) = f(Sub(1))

fun properties() {
    val f: (Base) -> Int = Base::x
    val g: (Base) -> Int = Base::x
    same("x", f, g)
    same("KProperty1", f, Base::x)
    same("y", f, Base::y)
    show("x", f)
    println("${f is KProperty1<*, *>} ${f is KMutableProperty1<*, *>}")
    val v: (Base) -> Int = Base::y
    println("${v is KProperty1<*, *>} ${v is KMutableProperty1<*, *>}")
    val b = Base(1, 2)
    @Suppress("UNCHECKED_CAST")
    (v as KMutableProperty1<Base, Int>).set(b, 5)
    println("${v(b)} ${b.y}")

    val bound: () -> Int = b::x
    same("bound", bound, b::x)
    same("another", bound, Base(1, 2)::x)
    same("this", bound, b.viaThis())
    same("implied this", bound, b.implied())
    same("outer", bound, b.Inner(1).outer())
    same("with", bound, with(b) { pass0(::x) })
    val setter: () -> Int = b::y
    println("${setter is KProperty0<*>} ${setter is KMutableProperty0<*>}")

    val t: () -> Int = ::top
    same("top", t, ::top)
    val tv: () -> Int = ::topVar
    println("${t is KMutableProperty0<*>} ${tv is KMutableProperty0<*>}")
    same("passed", pass(Base::x), f)
    same("returned", listOf<(Base) -> Int>(Base::x, Base::y)[0], f)
    println(setOf<(Base) -> Int>(Base::x, Base::x, Base::y).size)
    val length: (String) -> Int = String::length
    same("length", length, String::length)
    val code: (Char) -> Int = Char::code
    same("code", code, Char::code)
    println(listOf("a", "bb").map(String::length))
}

fun pass0(f: () -> Int): () -> Int = f

fun inherited() {
    val f: (Sub) -> Int = Base::x
    same("Base::x", f, Base::x)
    same("Sub::x", f, Sub::x)
    val g: (Sub) -> Int = Base::m
    same("Base::m", g, Base::m)
    same("Sub::m", g, Sub::m)
    // The members and extensions of the class written.
    println("${ofSub(Base::e)} ${ofSub(Sub::e)} ${ofSub(Base::p)} ${ofSub(Sub::p)}")
    println("${ofSubInline(Base::e)} ${ofSubInline(Sub::e)} ${ofSubInline(Base::p)}")
}

fun receivers() {
    val a = Base(1, 1)
    val b = Base(1, 1)
    same("m", a.impliedFun(), a::m)
    same("m of another", a.impliedFun(), b.impliedFun())
    same("outer m", a.Inner(1).outerFun(), a::m)
    same("toString", a.string(), a.string())
    same("toString of another", a.string(), b.string())
    same("Inner", a.Inner(1).make(), a::Inner)
    same("Inner of another", a.Inner(1).make(), b::Inner)
    println(a.Inner(1).make()(3).n)
    same("companion property", a.companionProp(), b.companionProp())
    same("companion function", a.companionFun(), Base::f)
}

fun library() {
    val upper: (String) -> String = String::uppercase
    val upper2: (String) -> String = String::uppercase
    same("uppercase", upper, upper2)
    show("uppercase", upper)
    println(upper("a"))
    val plus: (Int, Int) -> Int = Int::plus
    val plus2: (Int, Int) -> Int = Int::plus
    same("Int::plus", plus, plus2)
    show("Int::plus", plus)
    val toInt: (String) -> Int = String::toInt
    val toInt2: (String) -> Int = String::toInt
    same("toInt", toInt, toInt2)
    val get: (IntArray, Int) -> Int = IntArray::get
    val get2: (Array<Int>, Int) -> Int = Array<Int>::get
    show("get", get)
    println("${get(intArrayOf(4), 0)} ${get2(arrayOf(5), 0)}")
    val p1: (Any?) -> Unit = ::println
    val p2: (Any?) -> Unit = ::println
    same("println", p1, p2)
    val s1: (Any?) -> String = Any?::toString
    val s2: (Any?) -> String = Any?::toString
    same("toString", s1, s2)
    val req: (Boolean) -> Unit = ::require
    val req2: (Boolean) -> Unit = ::require
    same("require", req, req2)
    try {
        req(false)
    } catch (e: IllegalArgumentException) {
        println(e.message)
    }
    val h: (UInt) -> Int = UInt::hashCode
    show("UInt::hashCode", h)
    val array: (Int) -> IntArray = ::IntArray
    show("IntArray", array)
    println(array(2).size)
}

fun values() {
    val id: (String) -> Id = ::Id
    same("Id", id, ::Id)
    println(id("a"))
    val size: (Id) -> Int = Id::size
    same("size", size, Id::size)
    val twice: (Id) -> String = Id::twice
    println("${size(Id("abc"))} ${twice(Id("ab"))}")
}

fun <T> local(x: T): String {
    fun f(a: T): Int {
        return a.hashCode()
    }
    val g: (T) -> Unit = ::f
    g(x)
    return g.toString()
}

fun adapted() {
    val a: (String) -> Unit = ::ignored
    val b: (String) -> Unit = ::ignored
    same("ignored", a, b)
    println(a)
    val d: (Int) -> Int = ::defaults
    val d2: (Int) -> Int = ::defaults
    same("defaults", d, d2)
    println("$d ${d(1)}")
    val n: (Int, Int) -> Int = ::numbers
    val n2: (Int, Int, Int) -> Int = ::numbers
    same("numbers", n, n2)
    println("$n ${n(1, 2)}")
    println(local(1))
    val fs = mutableListOf<(Base) -> Int>(::ext, Base::x)
    println("${fs.remove(::ext)} ${fs.remove(Base::x)} ${fs.size}")
}

fun main() {
    properties()
    inherited()
    receivers()
    library()
    values()
    adapted()
}
