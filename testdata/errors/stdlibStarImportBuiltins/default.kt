package default

fun type(f: Function<Int>) {}

fun call() = Function<String, Int> { 1 } // ERROR cannot create an instance of Function

fun untyped() = Function { 1 } // ERROR cannot create an instance of Function
