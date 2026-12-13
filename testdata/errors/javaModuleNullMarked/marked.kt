// A Java module annotated @NullMarked in its module-info.java: the code
// of its classes is null-marked, but where a class or a package is
// @NullUnmarked, as K2 reads it. Both, conflicting, leave it to the module.

import mod.*

fun f(m: MM, u: UM, c: CM) {
    m.put(null) // ERROR inferred type is Nothing? but
    u.put(null)
    val a: Int = m.s() // ERROR type mismatch: inferred type is String but Int was expected
    val b: Int = u.s() // ERROR type mismatch: inferred type is String! but Int was expected
    val e: Int = c.s() // ERROR type mismatch: inferred type is String but Int was expected
}
