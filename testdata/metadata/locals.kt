package locals

interface I { fun f(): Int }

class C {
    // Object expressions' types are their anonymous classes.
    private val o = object : I { override fun f() = 1 }
    private fun g() = object { val x = 2 }
    fun use() = o.f() + g().x

    fun local(): Any {
        // Classes nested in a local class, at any depth, and inner types
        // of local classes, which have no outer type in metadata.
        class A { inner class B { inner class D; fun d() = D() } fun b() = B() }
        val a = object {
            inner class In
            fun mk() = In()
        }
        return A().b().d() to a.mk()
    }
}

private val top = object : I { override fun f() = 4 }
fun useTop() = top.f()
