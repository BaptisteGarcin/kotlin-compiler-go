// kotlinc: -Xmulti-platform -Xcommon-sources=stdlibExpectActualAliases/common.kt
// Actual declarations whose types are written with typealiases, private to
// the file, of the package or imported, match expect ones of the types they
// stand for, and a library's Kotlin properties an expect class's.

import a.q.*

class Top : Frame {
    override val callerFrame: Frame? get() = null
    override fun getStackTraceElement(): Element? = Element("C", "m", "f", 1)
}

fun main() {
    val l = Link()
    println(l.next === l)
    println(l.add(l, 3))
    l.each { println(it === same(l, "s")) }
    println(Top().getStackTraceElement()?.methodName)
}
