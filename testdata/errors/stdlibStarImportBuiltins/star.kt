package star

import java.util.function.*

// The type Function is kotlin.Function, whatever the star imports: only a
// call goes past it to java.util.function.Function.

fun type(f: Function<String, Int>) {} // ERROR type argument

fun call() = Function<String, Int> { it.length }

fun mismatch(): Function<Int> = Function<String, Int> { it.length } // ERROR type mismatch

fun static() = Function.identity<String>() // ERROR unresolved reference

fun args() = Function<Int> { 1 } // ERROR type argument

val ref = ::Function // ERROR Java SAM interface constructor references are prohibited
