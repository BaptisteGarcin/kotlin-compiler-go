val a by a // ERROR recursion in implicit types

val c by d // ERROR must be initialized
val d by c // ERROR recursion in implicit types

object O {
    val x = ++x // ERROR specify the type of 'x'
    val y = y++ // ERROR recursion in implicit types
}
