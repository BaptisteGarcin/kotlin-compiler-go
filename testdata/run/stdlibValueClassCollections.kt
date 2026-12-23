// Collections of value classes: a class's members that Java declares with
// Object parameters, as contains(Object), take the underlying value and
// have mangled names, as kotlinc's, and their bridges unbox the argument.
@JvmInline value class S(val s: String)
@JvmInline value class I(val i: Int)
abstract class C1 : Collection<S>
abstract class C1I : Collection<I>
abstract class C1N : Collection<I?>
abstract class C1R : Collection<Result<Int>>
abstract class C2<T : S> : Collection<T>
abstract class C3 : List<S>
abstract class C4 : Set<I>
abstract class C5 : Map<S, I>
abstract class C6 : MutableCollection<S>
abstract class C7 : MutableList<I>
abstract class C8<K : S, V : I> : MutableMap<K, V>
abstract class C9 : Map.Entry<S, I>
abstract class C10 : MutableMap.MutableEntry<S, I>
class A1(val l: List<S>) : AbstractList<S>() { override val size: Int get() = l.size; override fun get(index: Int): S = l[index] }
class A2(val l: List<I>) : AbstractCollection<I>() { override val size: Int get() = l.size; override fun iterator() = l.iterator() }
class A3 : ArrayList<S>()
class A4 : HashMap<S, I>()
class A5 : LinkedHashSet<I>()
class A6(val l: MutableList<I>) : AbstractMutableList<I>() { override val size: Int get() = l.size; override fun get(index: Int): I = l[index]; override fun set(index: Int, element: I): I = l.set(index, element); override fun add(index: Int, element: I) = l.add(index, element); override fun removeAt(index: Int): I = l.removeAt(index) }
class A7(val m: Map<S, I>) : AbstractMap<S, I>() { override val entries get() = m.entries }
class A8<T : S>(val l: List<T>) : AbstractList<T>() { override val size: Int get() = l.size; override fun get(index: Int): T = l[index] }
class A9<K : S, V : I> : HashMap<K, V>()
class D1(l: List<S>) : List<S> by l
class D2(l: MutableMap<S, I>) : MutableMap<S, I> by l
class D3(l: MutableList<I>) : MutableList<I> by l
class O1(val l: List<S>) : Collection<S> { override val size: Int get() = l.size; override fun isEmpty() = false; override fun iterator() = l.iterator(); override fun contains(element: S): Boolean = l.contains(element); override fun containsAll(elements: Collection<S>): Boolean = true }
class R1 : AbstractList<Result<Int>>() { override val size: Int get() = 1; override fun get(index: Int): Result<Int> = Result.success(1) }
class Dq : java.util.ArrayDeque<S>()
class E1(val l: MutableList<Int>) : AbstractMutableCollection<Int>() { override val size get() = l.size; override fun iterator() = l.iterator(); override fun add(element: Int) = l.add(element); override fun remove(element: Int): Boolean { println("remove $element"); return l.remove(element) } }
class E2(val l: MutableList<I>) : AbstractMutableCollection<I>() { override val size get() = l.size; override fun iterator() = l.iterator(); override fun add(element: I) = l.add(element); override fun remove(element: I): Boolean { println("remove $element"); return l.remove(element) } }
class E3(val l: MutableList<Int>) : MutableCollection<Int> by l { override fun remove(element: Int): Boolean { println("remove $element"); return l.remove(element) } }
class E4<T : I>(val l: MutableList<T>) : AbstractMutableCollection<T>() { override val size get() = l.size; override fun iterator() = l.iterator(); override fun add(element: T) = l.add(element); override fun remove(element: T): Boolean { println("remove $element"); return l.remove(element) } }
fun <E> removeFrom(c: MutableCollection<E>, e: E): Boolean = c.remove(e)
fun main() {
  val s = S("a"); val i = I(1); val l = listOf(S("z"), s)
  val a1 = A1(l); println("${a1.contains(s)} ${a1.indexOf(s)} ${a1.lastIndexOf(s)} ${(a1 as List<S>).contains(s)} ${(a1 as Collection<Any?>).contains("a")} ${s in a1}")
  val a2 = A2(listOf(i)); println("${a2.contains(i)} ${(a2 as Collection<I>).contains(i)} ${a2.contains(I(2))}")
  val a3 = A3(); a3.add(s); a3 += l; println("${a3.contains(s)} ${a3.indexOf(s)} ${a3.lastIndexOf(s)} ${a3.remove(s)} $a3 ${(a3 as MutableList<S>).remove(s)} $a3")
  val a4 = A4(); a4[s] = i; println("${a4[s]} ${a4.containsKey(s)} ${a4.containsValue(i)} ${a4.get(S("q"))} ${a4.getOrDefault(S("q"), I(7))} ${a4.remove(s)} $a4 ${(a4 as MutableMap<S, I>).remove(s)}")
  val a5 = A5(); a5.add(i); println("${a5.contains(i)} ${a5.remove(i)} $a5")
  val a6 = A6(mutableListOf(i, I(2))); println("${a6.contains(i)} ${a6.indexOf(I(2))} ${a6.remove(i)} $a6 ${a6.removeAt(0)} ${a6.add(i)} $a6 ${a6.set(0, I(5))} $a6")
  val a7 = A7(mapOf(s to i)); println("${a7[s]} ${a7.containsKey(s)} ${a7.containsValue(i)} ${a7.getOrDefault(S("q"), I(7))}")
  val a8 = A8(l); println("${a8.contains(s)} ${a8.indexOf(s)} ${(a8 as List<S>).lastIndexOf(s)}")
  val a9 = A9<S, I>(); a9[s] = i; println("${a9[s]} ${a9.containsKey(s)} ${a9.containsValue(i)} ${a9.remove(s)}")
  val d1 = D1(l); println("${d1.contains(s)} ${d1.indexOf(s)} ${d1[0]} ${(d1 as List<S>).contains(s)}")
  val d2 = D2(mutableMapOf(s to i)); println("${d2[s]} ${d2.containsKey(s)} ${d2.containsValue(i)} ${d2.put(s, I(2))} ${d2.remove(s)} ${d2.size}")
  val d3 = D3(mutableListOf(i)); println("${d3.contains(i)} ${d3.indexOf(i)} ${d3.add(i)} ${d3.remove(i)} ${d3.set(0, I(3))} ${d3.toList()}")
  val o1 = O1(l); println("${o1.contains(s)} ${(o1 as Collection<S>).contains(s)} ${(o1 as Collection<Any?>).contains(3)}")
  val r = R1(); println("${r.contains(Result.success(1))} ${r.indexOf(Result.success(1))}")
  val q = Dq(); q.add(s); println("${q.contains(s)} ${q.remove(s)}")
  println("${removeFrom(E1(mutableListOf(1)), 1)} ${E1(mutableListOf(1)).remove(1)} ${removeFrom(E2(mutableListOf(i)), i)} ${E2(mutableListOf(i)).remove(i)}")
  println("${removeFrom(E3(mutableListOf(1)), 1)} ${E3(mutableListOf(1)).remove(1)} ${E4(mutableListOf(i)).remove(i)}")
}
