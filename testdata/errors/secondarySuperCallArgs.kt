open class B

class A(val x: Int) : B() {
    constructor(x: Long) : super(x.toInt()) // ERROR takes 1 arguments
    constructor(s: String) : super(s.unresolved()) // ERROR unresolved reference: unresolved
}
