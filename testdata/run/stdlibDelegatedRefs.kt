// Properties delegated to property references, which kotlinc compiles
// without delegates (see testdata/members/delegatedRefs.kt): the
// receiver is evaluated once, where the property is initialized, kept if
// the accessors can't evaluate it again, and the accessors read and
// write the property.

var made = 0

open class Src(var y: Int) {
    open val z: String get() = "z$y"
}

fun make(y: Int): Src {
    made++
    println("make $y")
    return Src(y)
}

object Registry {
    init { println("Registry init") }
    var p = 2
}

var top = 3

class Holder(s0: Src) {
    val s = Src(5)
    val a by s::y
    var b by s::y
    val c by Registry::p
    var d by ::top
    val e by s0::y
    val f by make(6)::y
    val i by s::z
    companion object {
        val cs = Src(7)
        val ca by cs::y
    }
}

object Single {
    val s = Src(8)
    val a by s::y
    val kept by make(9)::y
    @JvmStatic var st by s::y
}

class Outer(val o: Int) {
    inner class In {
        val a by this@Outer::o
    }
}

val topA by Registry::p
var topB by ::top
val topC by make(10)::y

fun main() {
    println("start")
    val h = Holder(Src(4))
    println("${h.a} ${h.b} ${h.c} ${h.d} ${h.e} ${h.f} ${h.f} ${h.i} ${Holder.ca} made=$made")
    h.b = 11
    h.d = 12
    h.s.y = 13
    println("${h.a} ${h.b} ${h.d} $top ${h.i}")
    println("${Single.a} ${Single.kept} ${Single.st} made=$made")
    Single.st = 14
    println("${Single.a} ${Single.s.y}")
    println("${Outer(15).In().a}")
    println("$topA $topB $topC made=$made")
    topB = 16
    Registry.p = 17
    println("$top $topA ${h.c}")
    val local = object {
        val s = Src(18)
        val a by s::y
    }
    println(local.a)
}
