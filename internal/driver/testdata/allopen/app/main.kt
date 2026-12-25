import app.*

// main creates each entity as a JPA provider does, and prints its fields.
fun main() {
    for (c in listOf(E1::class, E2::class, AllDefaults::class, E4::class, E5::class, Secondary::class, Em::class, E7::class,
        Child::class, Parent::class, PrivateCtor::class, Vararg::class).map { it.java }) {
        val o = c.getConstructor().newInstance()
        val fields = generateSequence<Class<*>>(c) { it.superclass }.flatMap { it.declaredFields.toList() }
        println(c.simpleName + fields.map { it.isAccessible = true; it.name + "=" + it.get(o) }.sorted().joinToString(prefix = " "))
    }
}
