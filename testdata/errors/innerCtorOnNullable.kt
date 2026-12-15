open class A {
    inner class B(x: Int)

    inner open class G<Y> {
        inner class C<Z> {
            fun foo() {}
        }
    }

    val ref = G.C<Int>?::foo // ERROR bound callable reference cannot be created on nullable receiver of type 'A.G.C?'
}

object O : A()
typealias E<K> = O

fun test(a: A?) {
    a.B(1) // ERROR only safe (?.) or non-null asserted (!!.) calls are allowed on a nullable receiver of type A?
    A?::B // ERROR bound callable reference cannot be created on nullable receiver of type 'A?'
    E<*>?::B // ERROR bound callable reference cannot be created on nullable receiver of type 'O?'
}
