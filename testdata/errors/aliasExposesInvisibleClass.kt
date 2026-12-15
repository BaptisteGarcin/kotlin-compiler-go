open class Holder {
    typealias IC = java.lang.Integer.IntegerCache // ERROR exposes its 'private-in-class' expanded type
    typealias GItr<T> = java.util.ArrayList<T>.Itr // ERROR class ArrayList.Itr is not public

    protected class Prot<T>
    typealias PA<T> = Prot<T> // ERROR exposes its 'protected' expanded type
    fun f(x: PA<Class>) {} // ERROR exposes its 'protected' parameter type
}
