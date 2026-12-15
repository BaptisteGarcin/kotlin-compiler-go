interface WithCopy<T> {
    fun copy(str: T): WithCopy<T>
}

data class Test(val str: String) : WithCopy<String> { // ERROR overrides a function of a supertype
    override fun copy(str: String) = Test(str) // ERROR conflicting overloads
}
