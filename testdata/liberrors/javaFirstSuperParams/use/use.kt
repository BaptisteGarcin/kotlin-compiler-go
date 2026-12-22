// A library's class has the parameter types of the first of its
// supertypes, as the program's (testdata/errors/javaFirstSuperParams).
class SubJava : JavaFirst()
class SubKotlin : KotlinFirst()

fun test(a: JavaFirst, b: SubJava, c: KotlinFirst, d: SubKotlin, s: String?) {
    a.delete(s)
    b.delete(s)
    c.delete(s) // ERROR type mismatch
    d.delete(s) // ERROR type mismatch
}
