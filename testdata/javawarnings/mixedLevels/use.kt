// kotlinc: -Xnullability-annotations=@org.eclipse.jdt.annotation:warn
// Eclipse's annotations only warn, RxJava's make types: a type argument
// that one only warns by makes nullable gives that nullability to the
// values read from it, inside or around one RxJava's makes nullable
// (foreignAnnotationsTests/tests/errorArgumentOfWarningAfter.kt).

fun main3() {
    val list = A1.warningWarningError()
    val element = list.get(0) // WARNING RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    element.get(0) // WARNING RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    element!!.get(0)?.length
}

fun main4() {
    val list = A1.warningErrorWarning()
    val element = list.get(0) // WARNING RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    element?.get(0)
    element!!.get(0).length // WARNING RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    element[0].length // WARNING RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
}

fun main5() {
    val list = A1.warningPlatformError()
    val element = list.get(0) // WARNING RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    element.get(0)
    element!!.get(0)?.length
}
