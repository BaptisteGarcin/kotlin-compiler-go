import kotlin.reflect.KClass

annotation class Special(val why: KClass<*>)

class Outer {
    @Special(Outer.Nested) // ERROR type mismatch: inferred type is Unit but KClass<*> was expected
    class Nested
}

fun f(k: KClass<*>) {}

fun g() {
    f(kotlin) // ERROR type mismatch: inferred type is Unit but KClass<*> was expected
    f(kotlin.collections) // ERROR type mismatch: inferred type is Unit but KClass<*> was expected
    val a: Int = Outer.Nested // ERROR type mismatch: inferred type is Unit but Int was expected
    val c = Outer.Nested // ERROR cannot be used as a value
    val d: String = c // ERROR type mismatch: inferred type is Unit but String was expected
}
