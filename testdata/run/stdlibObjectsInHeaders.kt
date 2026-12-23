// Object expressions in a superclass's arguments and in a delegate: their
// classes' names and enclosing methods.
interface G { fun n(): Any? }
abstract class Base(val g: Any?)
fun plain(x: Int): Base = object : Base(object : G { override fun n() = x }) { val k = object : G { override fun n() = 1 } }
fun named(): Base { val v = object : Base(object : G { override fun n() = 1 }) {}; return v }
fun local(): Base { class L : Base(object : G { override fun n() = 1 }); return L() }
fun deleg(x: Int): G = object : G by object : G { override fun n() = x } {}
class C : Base(object : G { override fun n() = 1 }) { val p = object : Base(object : G { override fun n() = 2 }) {}
  fun f() = object : Base(object : G { override fun n() = 2 }) {} }
fun main() {
  val ds = object : Base(object : G { override fun n() = 2 }) {}
  for (o in listOf(plain(1), named(), local(), C(), C().p, C().f(), ds)) { val c = o.g!!.javaClass; println("${o.javaClass.name}: ${c.name} ${c.enclosingClass} ${c.enclosingMethod} ${c.enclosingConstructor}") }
}
