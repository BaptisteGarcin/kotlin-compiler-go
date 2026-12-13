// kotlinc: -Xnullability-annotations=@org.jetbrains.annotations.Unmodifiable:warn,@org.jetbrains.annotations.Mutable:warn
// The mutability, for warnings, of a value of a Java type parameter's
// type that captures *, by the parameter's bound, and of the parameter
// of a lambda converted to a Java functional interface, by the
// interface's type argument.
fun captured(b: Bounded<*>) {
    b.t.add("") // WARNING RECEIVER_MUTABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
}

fun lambdas() {
    Bounded.each { arg -> arg.add("") } // WARNING RECEIVER_MUTABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    Bounded.each { arg: MutableList<String> -> arg.add("") }
    Bounded.each { arg -> arg.size }
}
