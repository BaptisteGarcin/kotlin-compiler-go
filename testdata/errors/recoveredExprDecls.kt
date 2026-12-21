// Declarations and assignments where an expression is expected, which
// kotlinc's FIR keeps, so the code around them is checked: an operation
// with a property or typealias operand, a typealias initializer, a named
// object expression, and an assignment, whose sides are checked.
annotation class Anno

fun c(arg: Any) { }

fun <T> bar(): T = null as T

fun operands() {
    val b = 0 + object C { } // ERROR An object expression cannot bind a name
    c(0 + typealias C = Anno) // ERROR The feature "local type aliases" is experimental
    val d = 0 && val D: Int = 5 // ERROR type mismatch: inferred type is Int but Boolean was expected
    val e = c(0) + var E: Any // ERROR unresolved reference: plus
    val f = @Anno typealias F = Anno // ERROR The feature "local type aliases" is experimental
}

class X {
    val prop = bar() = 2 // ERROR variable expected
}
