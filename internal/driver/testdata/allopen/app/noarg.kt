// Classes the no-arg plugin gives a constructor without parameters, by its jpa preset.
package app

import jakarta.persistence.*

@Entity class E1(@Id var id: Long, val name: String, var o: Int = 4) {
    var w = "w"
    val k = mutableListOf<String>()
    init { println("init $w") }
}
@Entity data class E2(@Id val id: Long, val n: String?)
@Entity class AllDefaults(@Id var id: Long = 0, var n: String = "")
@MappedSuperclass abstract class Base(var c: Int)
@Entity class E4(@Id var id: Long, c: Int) : Base(c) { val li = listOf(1) }
open class Defaults(val a: Int = 1, val b: String = "b")
@Entity class E5(@Id var id: Long) : Defaults()
@Entity class Secondary { @Id var id: Long = 0; constructor(x: Long) { id = x } }
@Embeddable class Em(val a: Int, val b: Int)
sealed class SealedBase(val q: Int = 1)
@Entity class E7(@Id var id: Long) : SealedBase(3)
class Child(id: Long) : Parent(id)
@Entity open class Parent(@Id var id: Long)
@Entity class PrivateCtor private constructor(@Id var id: Long)
@Entity class Vararg(vararg val xs: Int)
