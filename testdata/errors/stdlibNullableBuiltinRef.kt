// X?::m of a built-in type X whose companion has an m: neither the
// reference bound to the companion nor the one that takes an X? fits.
fun take(f: (Int) -> Int) {}
fun pick(f: () -> String) {}
@JvmName("pickNullable") fun pick(f: (String?) -> String) {}

val ok: (String?) -> String = String?::toString
val a: (Int?) -> String = String?::toString // ERROR type mismatch: String::toString doesn't fit the type expected of it
val b: (String?, Int) -> String = String?::toString // ERROR type mismatch: String::toString doesn't fit the type expected of it
val c: () -> Int = String?::toString // ERROR type mismatch: inferred type is String but Int was expected
val d: (Int?) -> Int = String?::hashCode // ERROR type mismatch: String::hashCode doesn't fit the type expected of it

fun main() {
    take(String?::toString) // ERROR none of the 2 candidates for String::toString fits the type expected of it
    pick(String?::toString) // ERROR ambiguous call: 2 candidates for 'pick' take (lambda)
}
