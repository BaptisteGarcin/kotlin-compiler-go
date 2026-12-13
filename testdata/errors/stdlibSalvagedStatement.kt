// A statement that recovery leaves out still has the expressions in it
// that lower on their own checked, as kotlinc's FIR resolves the parts of
// broken code around its error expressions: of text.mapp Any?::toString,
// the mapp of text.mapp. Not code that runs only if the statement's
// other parts do: x!! in the loop's body doesn't smart cast x after it.
fun foo(text: List<Any>, x: Int?) {
    text.mapp Any?::toString // ERROR unresolved reference: mapp
    while () { // ERROR Expecting an expression
        x!!
    }
    val y: Int = x // ERROR type mismatch
}

fun bar(l: List<String>) {
    l.zip(l).forEach { left, right // ERROR Expecting '->'
    }
}
