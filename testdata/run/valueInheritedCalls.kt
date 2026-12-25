// Callers holding a value class's value call the members it inherits
// from Kotlin interfaces, and Any's toString and hashCode, through its
// static methods, as kotlinc does; TestValueClassInherited compares the
// calls with kotlinc's.

interface Greeter {
    fun greet(): String = "hi" + id()
    fun id(): Int
    val p: Int get() = 7
    var v: Int
        get() = total
        set(value) { total += value }
    fun Int.ext(): Int = this + 1
    fun String.sized(n: Int): Int = length + n
    val Int.twice: Int get() = this * 2
}

interface Loud : Greeter {
    override fun greet(): String = "HI" + id()
}

var total = 0

@JvmInline value class Small(val x: Int) : Greeter {
    override fun id() = x
    fun inner() = greet() + p + 1.ext() + "ab".sized(x) + 3.twice + hashCode() + toString()
    fun bump() {
        v = x
        v += 10
    }
}

@JvmInline value class Wide(val x: Long) : Loud {
    override fun id() = x.toInt()
}

@JvmInline value class Text(val s: String) : Greeter, CharSequence by s {
    override fun id() = s.length
}

@JvmInline value class Chars(val s: String) : CharSequence {
    override val length: Int get() = s.length
    override fun get(index: Int): Char = s[index]
    override fun subSequence(startIndex: Int, endIndex: Int): CharSequence = s.subSequence(startIndex, endIndex)
}

class Delegating(val s: String) : CharSequence by s

interface Defaults {
    fun pad(n: Int = 5): Int
}

// An override that inherits a default value, called with every argument
// on the value: its static method, without the box.
@JvmInline value class Padded(val x: Int) : Defaults {
    override fun pad(n: Int) = x + n
}

fun small(a: Small) = a.greet() + " " + a.p + " " + a.inner() + " " + a.hashCode() + " " + a.toString()

fun wide(w: Wide): String {
    w.v = 5
    w.v += 2
    w.v++
    return w.greet() + " " + w.p + " " + w.v + " " + w.hashCode() + " " + ("w=" + w.toString())
}

fun text(t: Text) = "" + t.greet() + t.length + t[1] + t.subSequence(0, 2) + t.hashCode() + t
fun chars(c: Chars) = "" + c.length + c[0] + c.hashCode() + c.toString()
fun nullable(a: Small?) = "" + a?.greet() + a?.p + a?.hashCode()
fun asSequence(c: CharSequence) = "" + c.length + c[0]
fun primitive(i: Int, l: Long, d: Double, b: Boolean, c: Char) = "" + i.hashCode() + l.hashCode() + d.hashCode() + b.hashCode() + c.hashCode()

fun main() {
    println(small(Small(4)))
    Small(9).bump()
    println(total)
    println(wide(Wide(3L)))
    println(total)
    println(text(Text("abc")))
    println(chars(Chars("xyz")))
    println(nullable(Small(1)) + " " + nullable(null))
    println(asSequence(Text("pq")) + asSequence(Chars("rs")) + asSequence(Delegating("tu")))
    val d = Delegating("hello")
    println("" + d.length + d[1] + d.subSequence(1, 3))
    println(primitive(7, 8L, 1.5, true, 'c'))
    val p = Padded(1)
    println("" + p.pad(2) + " " + p.pad())
}
