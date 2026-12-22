// As in javaFirstSuperParams, where the supertypes, or the member, are generic: the
// parameters are compared as the class sees them, and the Java ones'
// platform types are those of the type arguments too.

abstract class DerivedOf : GBase<String> {
    override fun delete(s: String) {}
    override fun list(s: List<String>) {}
    override fun arr(s: Array<String>) {}
}

abstract class KotlinOf<T> {
    open fun delete(s: T) {}
    open fun list(s: List<T>) {}
    open fun arr(s: Array<String>) {}
}

abstract class KotlinMember {
    open fun <V : Comparable<V>> put(u: V, s: String) {}
}

open class JavaFirst : GBase<String>, DerivedOf()
class Inherited : JavaFirst()
class BothGeneric<E : Any> : GBase<E>, KotlinOf<E>()
class GenericMember : GMember, KotlinMember()

class KotlinFirst : DerivedOf(), GBase<String>
class GenericKotlinFirst : KotlinOf<String>(), GBase<String>
class MemberKotlinFirst : KotlinMember(), GMember
class KotlinOnly : DerivedOf()

fun ok(a: JavaFirst, b: Inherited, c: BothGeneric<String>, d: GenericMember, s: String?, l: List<String?>, r: Array<String?>?) {
    a.delete(s)
    a.list(l)
    a.arr(r)
    b.delete(s)
    b.list(l)
    c.delete(s)
    c.list(l)
    d.put(1, s)
}

fun bad(a: KotlinFirst, b: GenericKotlinFirst, c: MemberKotlinFirst, d: KotlinOnly, s: String?, l: List<String?>) {
    a.delete(s) // ERROR type mismatch
    a.list(l) // ERROR type mismatch
    b.delete(s) // ERROR type mismatch
    c.put(1, s) // ERROR type mismatch
    d.delete(s) // ERROR type mismatch
}

fun wrong(a: JavaFirst, l: List<Int>) {
    a.delete(1) // ERROR type mismatch
    a.list(l) // ERROR type mismatch
}
