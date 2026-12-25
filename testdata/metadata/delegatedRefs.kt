// A property delegated to a property reference has no delegate's field:
// its metadata names getX$delegate, which makes the reference, as the
// delegate method of its JVM signature.
package delegatedrefs

open class Src(var y: Int)

object Obj {
    var p = 2
    val s = Src(4)
    @JvmStatic val st by s::y
}

var top = 3

class Holder<T>(s0: Src, val t: T) {
    val s = Src(1)
    val a by s::y
    var b by s::y
    val c by Obj::p
    val e by s0::y
    val g by ::t
    companion object {
        val cs = Src(2)
        val ca by cs::y
    }
}

val topA by Obj::p
var topB by ::top
val topC by Src(3)::y
