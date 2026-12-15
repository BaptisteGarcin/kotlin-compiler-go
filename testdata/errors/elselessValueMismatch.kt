fun idUnit(x: Unit) = x
fun <T> id(x: T) = x

val a: Unit = if (true) 42 // ERROR inferred type is Int but Unit was expected
val b = idUnit(when { true -> 42 }) // ERROR inferred type is Int but Unit was expected
val c = id(if (true) 42) // ERROR 'if' must have both main and 'else' branches
fun f(): Unit = if (true) 42 // ERROR 'if' must have both main and 'else' branches

sealed class S { object O : S() }
class R

val g: S.() -> R? = {
    when (this) {} // ERROR inferred type is Unit but R? was expected
}
