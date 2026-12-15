class A(val x: (String.() -> Unit)?)

class C {
    companion object {
        operator fun invoke(x: Any) = x
    }
}

typealias CA = C

fun test(a: A) {
    with("") {
        a.x() // ERROR no function 'invoke' takes 0 arguments
    }
    C("")
    C(null) // ERROR inferred type is Nothing? but Any was expected
    CA(null) // ERROR inferred type is Nothing? but Any was expected
}
