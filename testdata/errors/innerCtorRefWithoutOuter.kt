class A {
    inner class Inner
    fun ok() = ::Inner
    companion object {
        val g = ::Inner // ERROR unresolved reference: Inner
    }
}

typealias TI = A.Inner

fun top() {
    val a = ::TI // ERROR unresolved reference: TI
}
