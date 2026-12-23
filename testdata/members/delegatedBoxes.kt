// The members that class delegation and DefaultImpls classes implement
// return a box, as an override does, where a member they override returns
// a type parameter that is a primitive type there.

interface Boxes<T> { fun f(): T; val p: T; val String.e: T; var v: T; fun String.x(): T }
interface IntBoxes : Boxes<Int> {
    override fun f(): Int
    override val p: Int
    override val String.e: Int
    override var v: Int
    override fun String.x(): Int
}
class ByGeneric(b: Boxes<Int>) : Boxes<Int> by b
class ByOverride(b: IntBoxes) : IntBoxes by b
open class OpenBy(b: Boxes<Long>) : Boxes<Long> by b
class OverBy(b: Boxes<Long>) : OpenBy(b) { override fun f(): Long = 1; override val p: Long get() = 2 }
interface PlainInt { fun f(): Int; val p: Int }
class ByPlain(b: PlainInt) : PlainInt by b

interface BoxBodies<T> { fun one(): T; val two: T; val String.three: T; fun String.four(): T; fun same(t: T): T = t; val T.self: T get() = this }
interface IntBodies : BoxBodies<Int> {
    override fun one(): Int = 1
    override val two: Int get() = 2
    override val String.three: Int get() = 3
    override fun String.four(): Int = 4
}
class WithBodies : IntBodies
abstract class SomeBodies : BoxBodies<Long> { override fun one(): Long = 1; override val String.three: Long get() = 3 }
interface TextBodies : BoxBodies<String> { override fun one() = "1"; override val two get() = "2" }
abstract class WithText : TextBodies
