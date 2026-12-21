package mp

import kotlin.jvm.JvmInline

// In common sources, the metadata of a value class's synthesized members
// gives their instance methods, not the static -impl ones.
@JvmInline value class V(val x: Int)

@JvmInline value class S(val s: String) {
    override fun toString() = s
}

data class D(val a: Int)
