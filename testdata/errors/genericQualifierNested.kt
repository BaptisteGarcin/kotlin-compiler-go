class Generic<T> {
    class Nested
    class N2<X>
    inner class Inner
}

fun test(
    n2: Generic<_>.Nested, // ERROR type arguments are inferred only in calls
    n3: Generic<_>.N2<Int, Int>, // ERROR type arguments are inferred only in calls
    i2: Generic<_>.Inner, // ERROR type arguments are inferred only in calls
) {
    Generic<Int>.Nested() // ERROR a qualifier with type arguments can't call the constructor
    Generic<String>.Inner() // ERROR constructor of inner class Generic.Inner can be called only with receiver
}
