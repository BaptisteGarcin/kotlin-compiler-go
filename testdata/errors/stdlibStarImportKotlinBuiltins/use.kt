package use

import lib.*

// The types and the qualifiers are the built-in classes.

fun list(l: List) {} // ERROR type argument

fun function(f: Function<String, Int>) {} // ERROR type argument

fun throwable(t: Throwable) = t.own // ERROR unresolved reference

fun companion() = List.of() // ERROR unresolved reference

fun entry() = Annotation.A // ERROR unresolved reference

fun member() = Iterator.own // ERROR unresolved reference

fun nested() = Cloneable.Nested(1) // ERROR unresolved reference

fun ok(l: List<String>, f: Function<Int>, n: Cloneable.Nested) = List("").own + l.size + n.i
