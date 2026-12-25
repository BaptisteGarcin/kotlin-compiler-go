// The errors that the all-open and no-arg plugins bring: kotlinc has one on the same lines.
import jakarta.persistence.*
import org.springframework.stereotype.*

@Component class A(val pub: String?) {
    fun f(): Int = if (pub != null) pub.length else 0 // ERROR smart cast to 'String' is impossible
    var ps = 1
        private set // ERROR private setters are not allowed for open properties
    @JvmField val jf = 1 // ERROR JvmField cannot be applied
    tailrec fun tr(n: Int): Int = if (n == 0) 0 else tr(n - 1) // ERROR tailrec is prohibited
    inline fun inl(f: () -> Int) = f() // ERROR 'inline' modifier is not allowed on virtual members
}
@Component class B : Final() // ERROR this type is final
class Final
@Entity class C(val a: Int) : NoZero(1) // ERROR zero-argument constructor was not found in the superclass
open class NoZero(val q: Int)
class Outer {
    @Entity inner class I(val a: Int) // ERROR not possible for inner classes
    fun f() { @Entity class L(val a: Int) } // ERROR not possible for local classes
}
@Entity class D(val a: Int)
fun mk() = D() // ERROR no function '<init>' takes 0 arguments
