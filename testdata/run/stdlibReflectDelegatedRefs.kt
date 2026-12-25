// kotlin-reflect's getDelegate of properties delegated to property
// references, which kotlinc compiles without delegates: it calls the
// getX$delegate method their metadata names, which makes the reference.

import kotlin.reflect.KProperty0
import kotlin.reflect.KProperty1
import kotlin.reflect.jvm.isAccessible

open class Src(var y: Int)

object Obj {
    var p = 2
}

var top = 3

class Holder(s0: Src) {
    val s = Src(1)
    val a by s::y
    var b by s::y
    val c by Obj::p
    var d by ::top
    val e by s0::y
}

val topA by Obj::p
var topB by ::top
val topC by Src(5)::y

fun show(p: KProperty1<Holder, *>, h: Holder) {
    p.isAccessible = true
    val d = p.getDelegate(h) as KProperty0<*>
    println("${p.name}: ${d.name} = ${d.get()}")
}

fun show(p: KProperty0<*>) {
    p.isAccessible = true
    val d = p.getDelegate() as KProperty0<*>
    println("${p.name}: ${d.name} = ${d.get()}")
}

fun main() {
    val h = Holder(Src(4))
    for (p in listOf(Holder::a, Holder::b, Holder::c, Holder::d, Holder::e)) show(p, h)
    show(::topA)
    show(::topB)
    show(::topC)
}
