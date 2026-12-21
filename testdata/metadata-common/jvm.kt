package mp

// A value class of the platform's sources, whose metadata gives the
// static -impl methods.
@JvmInline value class P(val x: Int)

fun use(v: V, p: P) = v.x + p.x
