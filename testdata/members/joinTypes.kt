package members

import java.io.Serializable
import java.util.LinkedList

// Declarations of the join of two types with several common supertypes,
// an intersection type, which kotlinc declares as the bound of the type
// parameter it is inferred for, or as Any.

open class JtBase
interface JtI
class JtSer1 : JtBase(), Serializable
class JtSer2 : JtBase(), Serializable
class JtP : JtBase(), JtI
class JtQ : JtBase(), JtI

fun <T> jtId(a: T, b: T): T = b
fun <T : CharSequence> jtChars(a: T, b: T): T = b
fun <T : Appendable> jtAppendable(a: T, b: T): T = b
fun <T : JtBase> jtBase(a: T, b: T): T = b

val jtLists = jtId(ArrayList<Int>(), LinkedList<Int>())
val jtListOfLists = listOf(ArrayList<Int>(), LinkedList<Int>())
val jtSerializable = jtId(JtSer1(), JtSer2())
val jtIf = if (jtLists.hashCode() > 0) JtSer1() else JtSer2()
val jtStrings = jtId("a", StringBuilder())
val jtBounded = jtBase(JtP(), JtQ())

// StringBuilder and StringBuffer join to java.lang.AbstractStringBuilder,
// a package-private class.
val jtBuilders = jtId(StringBuilder("f"), StringBuffer("gh"))
val jtBuilderChars = jtChars(StringBuilder("f"), StringBuffer("gh"))
val jtBuilderList = listOf(StringBuilder("f"), StringBuffer("gh"))
fun jtBuilderFun() = jtAppendable(StringBuilder("f"), StringBuffer("gh"))
private fun jtPrivateFun() = jtId(JtP(), JtQ())
private val jtPrivateVal = jtChars(StringBuilder("f"), StringBuffer("gh"))

// Joins of builtin types, Comparable<*> & Serializable and
// Number & Comparable<*>, are Any, private ones too.
fun jtMix(b: Boolean) = if (b) 1 else ""
fun jtNums(b: Boolean, i: Int, l: Long) = if (b) i else l
private fun jtPrivateMix(b: Boolean) = if (b) 1 else ""
private fun jtPrivateNums(b: Boolean) = if (b) 1 else 2.5
private val jtPrivateMixVal = if (jtLists.hashCode() > 0) 'c' else "s"

class JtHolder {
    val builders = jtChars(StringBuilder("f"), StringBuffer("gh"))
    var lists = jtId(ArrayList<Int>(), LinkedList<Int>())
    private val bounded = jtBase(JtP(), JtQ())
    private val mixed = if (lists.hashCode() > 0) 1 else ""
    private fun nums(b: Boolean) = if (b) 1 else 2L

    fun use() = "" + jtPrivateFun() + jtPrivateVal + bounded + jtPrivateMix(true) + jtPrivateNums(false) + jtPrivateMixVal + mixed + nums(true)
}
