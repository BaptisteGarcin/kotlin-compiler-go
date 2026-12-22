// kotlin-reflect resolves callable references of function types to the
// properties and functions they name, the standard library's too.
import kotlin.reflect.KCallable
import kotlin.reflect.KFunction
import kotlin.reflect.KMutableProperty1
import kotlin.reflect.KProperty1
import kotlin.reflect.full.declaredMemberProperties
import kotlin.reflect.jvm.javaField
import kotlin.reflect.jvm.javaMethod

open class Person(val name: String, var age: Int) {
    fun greet(who: String) = "$name: $who"
}

class Child(name: String) : Person(name, 1)

@JvmInline
value class Id(val n: Int) {
    val double get() = n * 2
}

fun describe(f: Any) {
    f as KCallable<*>
    println("$f ${f.name} ${f.parameters.size} ${f.returnType}")
}

fun main() {
    val name: (Person) -> String = Person::name
    describe(name)
    println((name as KProperty1<*, *>).javaField)
    println(Person::class.declaredMemberProperties.first { it.name == "name" } == name)
    println(name.hashCode() == Person::name.hashCode())
    val age: (Person) -> Int = Person::age
    @Suppress("UNCHECKED_CAST")
    (age as KMutableProperty1<Person, Int>).setter.call(Person("a", 1), 2)
    describe(age)
    val inherited: (Child) -> String = Person::name
    println(inherited == name)
    describe(inherited)
    val length: (String) -> Int = String::length
    describe(length)

    val p = Person("b", 3)
    val greet: (String) -> String = p::greet
    describe(greet)
    println((greet as KFunction<*>).call("c"))
    val upper: (String) -> String = String::uppercase
    describe(upper)
    println((upper as KFunction<*>).javaMethod)
    val toInt: (String) -> Int = String::toInt
    describe(toInt)
    println((toInt as KFunction<*>).javaMethod)
    val double: (Id) -> Int = Id::double
    describe(double)
    val id: (Int) -> Id = ::Id
    describe(id)
}
