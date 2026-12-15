open class A {
    private val x: String? = null
    open class Nested : A() {
        private val y: String? = null
        fun test1(): String? = x // ERROR cannot access 'x': it is private in 'A'
        class NestedInNested : Nested() {
            fun test20(): String? = y // ERROR cannot access 'y': it is private in 'A.Nested'
        }
    }
    class Other {
        fun t(): String? = x // ERROR outer class 'A' of non-inner class cannot be used as receiver
    }
}
