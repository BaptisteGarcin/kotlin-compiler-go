// An inline member that can be overridden, whose error a @Suppress
// silences (see virtualInlineUnsuppressed.kt): its method still takes
// calls that copy its body, so kotlinc's JVM back end reports an override
// of it, of the same signature, as an accidental override.
open class Open {
    @Suppress("DECLARATION_CANT_BE_INLINED")
    inline open fun suppressed(f: () -> Unit) = f()

    @Suppress("DECLARATION_CANT_BE_INLINED")
    inline open val p: Int get() = 1
}

class Overrides : Open() {
    override fun suppressed(f: () -> Unit) = f() // ERROR accidental override
    override val p: Int get() = 2 // ERROR accidental override
}

interface Iface {
    @Suppress("DECLARATION_CANT_BE_INLINED")
    inline fun each(f: () -> Unit) = f()
}

class Implements : Iface {
    override fun each(f: () -> Unit) = f() // ERROR accidental override
}

class Inherits : Open(), Iface
