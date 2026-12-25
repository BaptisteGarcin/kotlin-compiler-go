// A value class has static methods for the members with bodies that it
// inherits from Kotlin interfaces, functions, property accessors and
// member extensions, which callers holding its value call, and instance
// methods that implement the interfaces' (in DefaultImpls with
// -jvm-default=disable). CharSequence's get and length, implemented by
// delegation or overridden, are get and getLength, and charAt() and
// length() bridges to them.
package valueinherited

interface ViBase {
    fun base(): Int = 1
}

interface ViFace : ViBase {
    fun greet(): String = "hi" + id()
    fun id(): Int
    val p: Int get() = 7
    var v: Int
        get() = 2
        set(value) {}
    fun Int.ext(): Int = this + 1
    fun String.sized(n: Int): Int = length + n
    val Int.twice: Int get() = this * 2
    fun withDefault(n: Int = 3): Int = n
}

interface ViOver : ViFace {
    override fun greet(): String = "over"
}

@JvmInline value class ViInt(val x: Int) : ViFace {
    override fun id() = x
}

@JvmInline value class ViLong(val x: Long) : ViOver {
    override fun id() = x.toInt()
}

@JvmInline value class ViStr(val s: String) : ViFace, CharSequence by s {
    override fun id() = s.length
}

@JvmInline value class ViChars(val s: String) : CharSequence {
    override val length: Int get() = s.length
    override fun get(index: Int): Char = s[index]
    override fun subSequence(startIndex: Int, endIndex: Int): CharSequence = s.subSequence(startIndex, endIndex)
}

class ViDelegating(val s: String) : CharSequence by s

abstract class ViNumber : Number() {
    override fun toByte(): Byte = 1
    override fun toShort(): Short = 1
    override fun toInt(): Int = 1
    override fun toLong(): Long = 1
    override fun toFloat(): Float = 1f
    override fun toDouble(): Double = 1.0
}
