// kotlinc: -jvm-default=disable
// Fun interfaces compiled without JVM default methods, whose bodies the
// objects of another module's lambdas call, and ones that narrow the
// method or property of a generic interface.
package lib

interface Named { val name: String get() = "named"; fun hi(who: String) = "$name: $who" }
fun interface Clock : Named { fun now(): Long; fun later(n: Long): Long = now() + n }
fun interface Mapper<T> { fun map(t: T): T; fun twice(t: T): T = map(map(t)); val T.mapped: T get() = map(this) }
fun interface Loader : Named { suspend fun load(k: String): Int }

fun interface ByLength : Comparator<String> { override fun compare(a: String, b: String): Int }
interface Steps<T> { fun step(t: T): T }
fun interface IntStep : Steps<Int> { override fun step(t: Int): Int }
fun interface TextStep : Steps<String> { override fun step(t: String): String }
fun interface Inherited : Steps<Long>
fun <T> steps(s: Steps<T>, t: T): T = s.step(t)

interface HasX { val x: Any }
interface One : HasX { override val x: Int get() = 1 }

inline fun clock(crossinline f: () -> Long): Clock = Clock { f() }
fun use(c: Clock) = c.later(1)
