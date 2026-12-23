// An interface that overrides a generic interface's member has a bridge
// with the erased descriptor, also without JVM default methods, and so has
// a class that inherits the override, suspend members too.

interface Takes<T> { fun take(t: T): T; val got: T; var set: T }
fun interface TakesInt : Takes0<Int> { override fun take(t: Int): Int }
interface Takes0<T> { fun take(t: T): T }
interface TakesText : Takes<String> { override fun take(t: String): String; override val got: String; override var set: String }
interface TakesLong : Takes<Long> { override fun take(t: Long): Long = t; override val got: Long get() = 1 }
abstract class LongTaker : TakesLong
interface TakesMore : TakesLong { override fun take(t: Long): Long = t + 1 }
abstract class MoreTaker : TakesMore

interface Suspends<T> { suspend fun s(t: T): T; suspend fun u(t: T) }
interface SuspendsInt : Suspends<Int> { override suspend fun s(t: Int): Int = t; override suspend fun u(t: Int) {} }
class IntSuspender : SuspendsInt
interface SuspendsText : Suspends<String> { override suspend fun s(t: String): String = t }
abstract class TextSuspender : SuspendsText
interface Narrow { fun n(): Any; val w: Any? }
interface Narrower : Narrow { override fun n(): String = ""; override val w: Int get() = 1 }
abstract class Narrowed : Narrower
interface Ordered : Comparable<Ordered> { override fun compareTo(other: Ordered): Int = 0 }
abstract class InOrder : Ordered
@JvmInline value class Meters(val m: Int)
interface TakesMeters : Takes<Meters> { override fun take(t: Meters): Meters = t; override val got: Meters get() = Meters(1) }
abstract class MeterTaker : TakesMeters
