// Of the properties that the types of a value declare, K2 reads the first
// var, even if a val's type is narrower, and intersects only vals'.
interface VarN { var foo: String? }
interface ValS { val foo: String }
interface VarC { var foo: CharSequence }

fun s(s: String) {}

fun <T> bound(a: T) where T : VarN, T : ValS {
    s(a.foo) // ERROR inferred type is String? but String was expected
}

fun <T> later(a: T) where T : ValS, T : VarC {
    s(a.foo) // ERROR inferred type is CharSequence but String was expected
}

fun cast(a: Any) {
    if (a is VarN && a is ValS) {
        s(a.foo) // ERROR inferred type is String? but String was expected
    }
    if (a is ValS && a is VarC) {
        s(a.foo) // ERROR inferred type is CharSequence but String was expected
    }
}
