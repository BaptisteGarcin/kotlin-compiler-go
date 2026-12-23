// Interfaces and classes whose T members return boxes where T is a
// primitive type, delegated to and overridden in another module.
package lib

interface Source<T> { fun next(): T; val last: T; val String.sized: T; var state: T }
interface IntSource : Source<Int> { override fun next(): Int; override val last: Int; override val String.sized: Int; override var state: Int }
interface Counting : Source<Int> { override fun next(): Int = 7; override val last: Int get() = 8; override val String.sized: Int get() = length }
class Counter : IntSource {
    private var n = 0
    override fun next() = ++n
    override val last get() = n
    override val String.sized get() = length + n
    override var state = 40
}
open class Wrapper(s: IntSource) : IntSource by s
class GenericWrapper(s: Source<Int>) : Source<Int> by s
fun interface Step : (Int) -> Int
fun interface IntStep : Steps<Int> { override fun step(t: Int): Int }
interface Steps<T> { fun step(t: T): T }
fun <T> steps(s: Steps<T>, t: T): T = s.step(t)
fun <T> drain(s: Source<T>): List<T> { s.state = s.next(); return listOf(s.next(), s.last, with(s) { "abc".sized }, s.state) }
