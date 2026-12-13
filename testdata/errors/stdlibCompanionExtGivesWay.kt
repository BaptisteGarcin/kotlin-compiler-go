// A companion object's implicit receiver, or the class's this, whose only
// candidates are the standard library's use of a Closeable, gives way to
// a top-level function, as K2 drops those candidates.
fun use(x: Any?) {}

class G1 {
    init { use(1) }
    fun f() { use(2) }
    companion object
}

class G2 {
    fun f() { use { it } } // ERROR unresolved reference: it
    companion object
}

class G3 {
    fun f(r: java.io.StringReader) {
        with(r) { use { it.read() } } // the Closeable's use still
    }
    companion object
}
