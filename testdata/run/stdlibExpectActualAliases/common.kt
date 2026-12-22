package a.q

expect open class Link() {
    val next: Link
    fun add(node: Link?, m: Int): String
    fun all(): List<Link>
    inline fun each(block: (Link) -> Unit)
}

expect fun same(n: Link, s: String): Link

expect interface Frame {
    val callerFrame: Frame?
    fun getStackTraceElement(): Element?
}

expect class Element
