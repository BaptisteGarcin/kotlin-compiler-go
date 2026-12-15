class Function1Impl : (String) -> Unit {
    override fun invoke(myParamName: String) {}
}

class Op {
    operator fun invoke(a: String) {}
}

fun test(f: Function1Impl, o: Op) {
    f(p0 = "") // ERROR no value passed for parameter 'myParamName'
    o("", "") // ERROR no function 'invoke' takes 2 arguments
    o(b = "") // ERROR no value passed for parameter 'a'
}
