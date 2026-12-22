// An elvis whose left call has a lambda takes its variables from the right
// side, but not where Any is expected of it, an argument of println: K then
// has a bound, which is all the lambda knows of its parameter.

fun <T : Any> foo(f: (T) -> Unit): T? = null

fun argument() { println(foo { it.length } ?: "") } // ERROR cannot infer type
fun declared(): Any = foo { it.length } ?: "" // ERROR unresolved reference
fun other() = foo { it.length } ?: 1 // ERROR unresolved reference
fun member() { (foo { it.nothing } ?: "").length } // ERROR unresolved reference
