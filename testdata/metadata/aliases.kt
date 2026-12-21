// Types written with typealiases, whose abbreviations kotlinc keeps in
// metadata at every level of the type, and annotations written on types
// and type parameters: see TestMetadataDump.
package aliases

@Target(AnnotationTarget.TYPE) annotation class TA(val v: String = "")
@Target(AnnotationTarget.TYPE_PARAMETER) annotation class TP
@Target(AnnotationTarget.TYPE_PARAMETER) @Retention(AnnotationRetention.SOURCE) annotation class SourceTP

typealias Id = String
typealias IdAlias = Id
typealias Ids = List<Id>
typealias P2<T> = Pair<T, T>
typealias LP<T> = List<P2<T>>
typealias Fn = (Int) -> Id
typealias Handler<E> = suspend (E, Id) -> Unit
typealias MapOf<K, V> = Map<K, List<V>>
typealias Annotated = @TA("rhs") Id
typealias NId = Id?
typealias Star = List<*>
typealias Out<T> = List<out T>
typealias Nested<T> = Map<Id, LP<T>>
typealias Ctx = context(Id) Id.(Int) -> Id

class Holder {
    typealias Inner = Map<Id, Id>
    fun inner(): Inner = emptyMap()
}

interface I<T>
abstract class Base<T>(t: T)
class Impl(x: Id) : Base<P2<Id>>(x to x), I<LP<Int>>

class C<@TP Q : Id>(val n: Id, val l: List<Id?>) : I<Ids> {
    fun f(x: P2<Int>, y: Fn?): IdAlias = ""
    fun e(): Exception = Exception()
    fun a(): ArrayList<Id> = ArrayList()
    val p: @TA List<@TA String> = emptyList()
    fun Id.ext() {}
}

fun top(n: Ids?): Id? = null
val tp: Map<Id, Fn> = emptyMap()
fun lp(a: LP<Id>, b: Nested<Long>?, vararg c: Id, d: Handler<Id>, e: MapOf<Id, P2<Int>>): Annotated = ""
fun nid(): NId = null
fun star(s: Star, o: Out<Id>): List<@TA Id> = emptyList()
fun <@SourceTP T : Id, R> T.gen(r: R) where R : Comparable<Id> = Unit
val Id.ext: P2<Id> get() = this to this
fun ctx(c: Ctx, f: (@TA("p") Id) -> @TA("r") Id, s: suspend Id.() -> P2<Id>) {}
context(i: Id) fun withCtx(): Id = i
var mutable: Id = ""
    set(v: Id) { field = v }
fun arr(a: Array<out Id>, ia: Array<P2<Id>>) {}
fun exc(e: RuntimeException, m: HashMap<Id, kotlin.collections.ArrayList<Id>>, c: Comparator<Id>) {}

// A data class's componentN and copy keep its properties' aliases.
data class Data(val id: Id, val ids: Ids?, val p: P2<Id>, val a: @TA("data") Id)
