package lib

open class Item(val name: String, var size: Int) {
    fun label() = "$name $size"
    fun byName(): () -> String = ::name
    fun labeller(): () -> String = ::label
}

val Item.short get() = name.take(1)
fun Item.long() = "$name$name"
fun ignored(s: String): Int = s.length
suspend fun work(s: String): Int = s.length

// References made in the library, which equal the app's to the same.
object Refs {
    val name: (Item) -> String = Item::name
    val size: (Item) -> Int = Item::size
    val label: (Item) -> String = Item::label
    val short: (Item) -> String = Item::short
    val long: (Item) -> String = Item::long
    val upper: (String) -> String = String::uppercase
    val plus: (Int, Int) -> Int = Int::plus
    val print: (Any?) -> Unit = ::println
    val ignored: (String) -> Unit = ::ignored
    val work: suspend (String) -> Unit = ::work
}

class Listeners {
    private val all = mutableListOf<(Item) -> Any>()
    fun add(f: (Item) -> Any) { all += f }
    fun remove(f: (Item) -> Any) = all.remove(f)
    val count get() = all.size
}

inline fun inlineName(): (Item) -> String = Item::name
