class Outer<T> {
    class Middle<B, A> {
        inner class Inner<C> {
            fun mem() {}
        }
    }
}

fun Outer.Middle<String, Int>.Inner<Char>.foo() {}
fun Any.anyExt() {}

fun test() {
    Outer<Int>.Middle<String>.Inner<Char>::foo // ERROR unresolved reference: foo, which needs a receiver
    Outer<Int>.Middle<String>.Inner<Char>::mem // ERROR type arguments are only allowed on an outer class
    Outer<Int>.Middle<String>.Inner<Char>::nothere // ERROR unresolved reference: nothere
    Outer<Int>.Middle<String>.Inner<Char>::anyExt // ERROR type arguments are only allowed on an outer class
}
