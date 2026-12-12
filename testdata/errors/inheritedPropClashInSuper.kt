// A clash of inherited properties is reported on the class that inherits
// both, not again on its subclasses, as in K2.
interface IFooAny {
    val foo: Any
}

interface IFooStr : IFooAny {
    override val foo: String
}

abstract class BaseAny(override val foo: Any) : IFooAny

abstract class BaseStr : BaseAny(42), IFooStr // ERROR the types of the inherited property 'foo'

class C : BaseStr()
