fun <K> foo(x: K) {}

val a = foo<(Missing) -> Int> { 1 } // ERROR cannot infer type for value parameter 'it'
val b = foo<(Missing) -> Int> { p -> 1 } // ERROR cannot infer a type for this parameter
