annotation class Ann

@param:Ann // ERROR '@param:' annotations could be applied only to primary constructor parameters
class SomeClass {
    @param:Ann // ERROR '@param:' annotations could be applied only to primary constructor parameters
    constructor(a: String)
}

enum class E {
    @param:Ann // ERROR '@param:' annotations could be applied only to primary constructor parameters
    X
}
