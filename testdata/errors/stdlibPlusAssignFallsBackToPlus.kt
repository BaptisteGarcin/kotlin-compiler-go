class M

fun test() {
    val l = ArrayList<M>()
    l += 1 // ERROR val cannot be reassigned
    var v = ArrayList<M>()
    v += 1 // ERROR inferred type is List<Any> but ArrayList<M> was expected
    val m = mutableListOf<M>()
    m += M()
    m += listOf(M())
}
