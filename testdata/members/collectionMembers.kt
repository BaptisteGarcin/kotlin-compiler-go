// The members a class of a Kotlin collection type gets for the ones that
// Java declares with Object parameters.

class IntList : AbstractList<Int>() { override val size get() = 1; override fun get(index: Int) = 5 }
class TextList : AbstractList<String>() { override val size get() = 1; override fun get(index: Int) = "" }
class LongSet : AbstractMutableSet<Long>() {
    private val l = HashSet<Long>()
    override val size get() = l.size
    override fun iterator() = l.iterator()
    override fun add(element: Long) = l.add(element)
}
class IntSet : AbstractMutableSet<Int>() {
    private val l = HashSet<Int>()
    override val size get() = l.size
    override fun iterator() = l.iterator()
    override fun add(element: Int) = l.add(element)
}
class CharList : AbstractMutableList<Char>() {
    private val l = ArrayList<Char>()
    override val size get() = l.size
    override fun get(index: Int) = l[index]
    override fun add(index: Int, element: Char) { l.add(index, element) }
    override fun removeAt(index: Int) = l.removeAt(index)
    override fun set(index: Int, element: Char) = l.set(index, element)
}
class IntMap : AbstractMap<String, Int>() { override val entries get() = setOf<Map.Entry<String, Int>>() }
class LongJavaList : java.util.ArrayList<Long>()
class IntJavaList : java.util.ArrayList<Int>()
class LongJavaMap : java.util.HashMap<Long, Double>()
class JavaRead : java.util.AbstractList<Long>() { override val size get() = 1; override fun get(index: Int) = 5L }
abstract class LongMutable : MutableList<Long>
abstract class IntMutable : MutableList<Int>
abstract class IntMutableSet : MutableSet<Int>
abstract class LongMutableMap : MutableMap<Long, Int>
abstract class ReadMap : Map<Long, Int>
class IntJavaMap : java.util.HashMap<Int, Int>()
class TextJavaMap : java.util.TreeMap<String, String>()

class UnitMap : LinkedHashMap<String, Unit>()
