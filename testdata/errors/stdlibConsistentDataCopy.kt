// kotlinc: -Xconsistent-data-class-copy-visibility
// With kotlinc's -Xconsistent-data-class-copy-visibility, a data class's
// copy() has the visibility of its primary constructor, unless
// @ExposedCopyVisibility says it is to stay public.
data class Priv private constructor(val x: Int) {
    fun member() = copy()
    inline fun huh() = copy() // ERROR non-public-API function
    inline fun each(o: Priv) = listOf(o).map { it.copy() } // ERROR non-public-API function

    companion object {
        fun of() = Priv(1).copy()
    }
}

data class Prot protected constructor(val x: Int) {
    inline fun huh() = copy() // ERROR protected function call from public-API inline function is prohibited
    private inline fun quiet() = copy()
}

data class Mod internal constructor(val x: Int, internal val y: Int, val z: Int) {
    inline fun ref() = this::copy // ERROR non-public-API function
    internal inline fun quiet() = copy()
    inline fun parts(o: Mod): Int {
        val (a, b) = o // ERROR non-public-API function
        return a + b + o.component2() + o.component3() // ERROR non-public-API function
    }
}

@ExposedCopyVisibility
data class Exposed private constructor(val x: Int)

data class Public(val x: Int)

fun use(p: Priv, q: Prot, m: Mod, e: Exposed, o: Public) {
    p.copy() // ERROR 'copy'
    q.copy() // ERROR 'copy'
    val r = p::copy // ERROR 'copy'
    m.copy()
    e.copy()
    o.copy()
}

fun Priv.ext() = copy() // ERROR 'copy'
