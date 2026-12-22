package a.q

import b.r.*
import b.r.Text as T

private typealias Node = Link

actual open class Link {
    actual val next: PublicNode get() = this
    actual fun add(node: Node?, m: Number32): String = "add ${node === this} $m"
    actual fun all(): List<Node> = listOf(this, this)
    actual inline fun each(block: (Node) -> Unit) { all().forEach(block) }
}

actual fun same(n: PublicNode, s: T): Node = n.also { println(s) }

actual typealias Frame = kotlin.coroutines.jvm.internal.CoroutineStackFrame

actual typealias Element = java.lang.StackTraceElement
