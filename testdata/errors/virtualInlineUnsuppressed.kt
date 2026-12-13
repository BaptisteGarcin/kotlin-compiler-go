// An inline member that can be overridden is an error, unless a @Suppress
// silences it (see virtualInline.kt).
open class Open {
    inline open fun plain(f: () -> Unit) = f() // ERROR 'inline' modifier is not allowed on virtual members
    inline open val p: Int get() = 1 // ERROR 'inline' modifier is not allowed on virtual members
}

interface Iface {
    inline fun each(f: () -> Unit) = f() // ERROR 'inline' modifier is not allowed on virtual members
    private inline fun own(f: () -> Unit) = f()
}
