class A {
    operator fun get(x: Int): Int = x
    fun set(x: Int, y: Int) {}
}

object O {
    object contains {
        operator fun invoke(x: Int): O = O
    }
}

class B {
    fun f() {
        this++ // ERROR operator '++' cannot be applied to B
    }
}

fun main(exec: (String.() -> Unit)?) {
    val a = A()
    a[1]++ // ERROR 'operator' modifier is required on 'set'
    a[1] += 3 // ERROR unresolved reference: plusAssign
    1 !in O // ERROR unresolved reference: not
    "".exec<Int>() // ERROR no type arguments expected for 'invoke'
}
