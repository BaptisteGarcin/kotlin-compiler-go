// Java's class literal, which kotlinc's grammar doesn't have: its
// recovery takes the declaration after it into the argument list.
@Suppress(names = String.class) // ERROR Name expected
fun classLiteral() {} // ERROR Expecting ')'
