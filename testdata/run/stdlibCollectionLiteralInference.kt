// kotlinc: -Xcollection-literals
// How collection literals resolve when inference decides their type.

fun <K> id(k: K) = k
fun <T : Set<*>> myInWithUB(b: T, a: Set<T>) = println(b::class.simpleName + " in " + a.size)
fun <K> select(vararg k: K) = k[0]
fun <T> materializeFromLambdaInputs(vararg t: (T) -> Unit): T = null!!

fun main() {
    // Of equally ready literals, the first in the source is resolved
    // first: [] by T's bound Set, then [s] by K <: Set<T>.
    myInWithUB([], id([mutableSetOf<Int>()]))

    // V of getOrPut, a builder's variable, is a MutableSet by
    // this[0] = mutableSet: so is [].
    val mutableSet: MutableSet<String> = mutableSetOf()
    val m = buildMap {
        this[0] = mutableSet
        getOrPut(42) { [] }.add("42")
    }
    println(m)

    // T of materializeFromLambdaInputs is MutableSet<String> & Set<Int>,
    // which joins select([])'s Set<E> as a Set<String>.
    val f = { select(select([]), materializeFromLambdaInputs({ it: MutableSet<String> -> }, { it: Set<Int> -> })) }
    println(f is () -> Any?)
}
