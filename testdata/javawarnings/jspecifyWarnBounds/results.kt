// kotlinc: -Xjspecify-annotations=warn
// The type arguments of the results of null-marked Java methods and of
// Java fields, for warnings: a value of the type parameter's type that
// a member of such a result takes or gives is as its argument is.
fun <T> accept(arg: T) {}

fun results() {
    R.arg().consume(null) // WARNING TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    R.lowerResult().consume(null) // WARNING TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    accept<String>(R.nullableArg().produce()) // WARNING TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    accept<String>(R.arg().produce())
    accept<Any>(R.upper.produce()) // WARNING TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    accept<Any>(R.lower.produce()) // WARNING TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    accept<Any>(R.star.produce())
    accept<Any?>(R.upper.produce())
}
