// JSR-305's nicknames of its @Nonnull leave platform types, and give them
// the nullability kotlinc's warnings judge them by.

var topN = J.staticN

fun results(j: J) {
    j.maybe().length // WARNING RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    j.maybe()?.length
    j.never().length
    j.never()?.length // WARNING UNNECESSARY_SAFE_CALL
    j.never()!!.length // WARNING UNNECESSARY_NOT_NULL_ASSERTION
    j.plain().length
    j.plain()!!.length
    j.strict().length
    j.field.length // WARNING RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    val s: String = j.maybe() // WARNING TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    val t: String? = j.maybe()
    val m = j.maybe()
    m.length // WARNING RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    if (m != null) {
        m.length
    }
}

fun arithmetic() {
    topN + 1 // WARNING RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    1 + topN // WARNING TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    -topN // WARNING RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    topN += 1 // WARNING RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
}

fun arguments(j: J, n: J?) {
    j.take(n, n, n) // WARNING TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    j.take(null, null, null) // WARNING TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    j.take(j, null, null)
    j.take(J.staticJ, J.staticJ, J.staticJ)
    J(n) // WARNING TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    J.staticNN = null // WARNING TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    J.staticNN = J.staticJ
    takeJ(J.staticNN)
    takeInt(J.staticN) // WARNING TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    takeAny(J.staticN)
    listOf(J.staticN)
}

fun takeJ(j: J) {}
fun takeInt(i: Int) {}
fun takeAny(a: Any?) {}

@Suppress("RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS")
fun suppressed(j: J) = j.maybe().length

// A lambda's result gives the type argument it infers the nullability it
// warns by (jsr305/nullabilityWarnings/fromPlatformTypes/kt6829.kt).
fun mapped(js: Collection<J>) {
    val mapped = js.map { it.maybe() }
    mapped[0].length // WARNING RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    mapped.get(0).length // WARNING RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
    val never = js.map { it.never() }
    never[0].length
    val plain = js.map { it.plain() }
    plain[0].length
}
