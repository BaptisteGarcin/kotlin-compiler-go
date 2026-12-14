// A call of a callable reference without parentheses, ::foo(x), is
// syntax kotlinc's parser reserves: it reports it, keeps the reference,
// and FIR still resolves the arguments. So do type arguments on the
// reference, Foo::bar<Int>.
val lam = { "lam" }

class Foo {
    fun <T> bar(x: Int) = x
}

fun refs() {
    ::lam(missing) // ERROR unresolved reference: missing
    ::lam(::lam) // ERROR This syntax is reserved for future use
    Foo::bar < Int > (2 + 2) // ERROR not enough information to infer type arguments of Foo::bar
}

// The call of an expression that isn't a name or a constant, of a type
// with no invoke, is K2's unresolved invoke on it.
fun invokes(s: String) {
    String::class(1) // ERROR unresolved reference 'invoke' on receiver of type 'KClass<String>'
    s.uppercase()(1) // ERROR unresolved reference 'invoke' on receiver of type 'String'
    "abc"(1) // ERROR expression of type String cannot be invoked as a function
}
