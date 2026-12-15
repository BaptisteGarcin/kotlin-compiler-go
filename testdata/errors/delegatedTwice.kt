interface Base1 {
    fun test() = "OK"
}

interface Base2

class Delegate1 : Base1

class Delegate2 : Base2

class A : // ERROR class 'A' must override 'test' because it inherits multiple implementations for it
    Base1 by Delegate1(),
    Base1 // ERROR a supertype appears twice
    by
    Delegate2() // ERROR type mismatch: inferred type is Delegate2 but Base1 was expected
