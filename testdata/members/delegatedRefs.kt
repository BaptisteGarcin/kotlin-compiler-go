// A property delegated to a property reference, val x by s::p, has no
// delegate's field, as kotlinc's PropertyReferenceDelegationLowering
// compiles it: its accessors read and write p, a field x$receiver keeps
// a receiver they can't evaluate again, and a private static
// getX$delegate makes the reference for reflection.
package delegatedrefs

open class DrSrc(var y: Int) {
    open val z = "z"
    val self: DrSrc get() = this
}

object DrObj {
    var p = 2
    val s = DrSrc(1)
    val a by s::y
    val kept by DrSrc(2)::y
    @JvmStatic val st by s::y
}

var drTop = 3
const val drConst = 4

class DrClass(s0: DrSrc) {
    val s = DrSrc(5)
    val a by s::y
    var b by s::y
    val c by DrObj::p
    var d by ::drTop
    val e by s0::y
    val f by s.self::y
    val g by this::s
    val h by ::s
    val i by s::z
    val k by ::drConst
    private val priv by s::y
    fun priv() = priv
    companion object {
        val cs = DrSrc(6)
        val ca by cs::y
    }
}

class DrGeneric<T : Number, U : List<T>>(val t: T, val u: U) {
    val a by ::t
    val l by "abc"::length
}

class DrOuter(val o: Int) {
    inner class In {
        val a by this@DrOuter::o
    }
}

interface DrHasY { val yy: Int }

class DrOverride(val s: DrSrc) : DrHasY {
    override val yy by s::y
}

val drA by DrObj::p
var drB by ::drTop
val drC by DrSrc(7)::y
