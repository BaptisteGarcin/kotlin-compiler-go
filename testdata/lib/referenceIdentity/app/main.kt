import lib.*

fun check(name: String, a: Any, b: Any) = println("$name ${a == b} ${b == a} ${a.hashCode() == b.hashCode()}")

fun main() {
    val name: (Item) -> String = Item::name
    val size: (Item) -> Int = Item::size
    val label: (Item) -> String = Item::label
    val short: (Item) -> String = Item::short
    val long: (Item) -> String = Item::long
    val upper: (String) -> String = String::uppercase
    val plus: (Int, Int) -> Int = Int::plus
    val print: (Any?) -> Unit = ::println
    val ignore: (String) -> Unit = ::ignored
    val doWork: suspend (String) -> Unit = ::work
    check("name", Refs.name, name)
    check("size", Refs.size, size)
    check("label", Refs.label, label)
    check("short", Refs.short, short)
    check("long", Refs.long, long)
    check("uppercase", Refs.upper, upper)
    check("plus", Refs.plus, plus)
    check("println", Refs.print, print)
    check("ignored", Refs.ignored, ignore)
    check("work", Refs.work, doWork)
    check("inline", inlineName(), name)
    val item = Item("a", 1)
    check("bound", item.byName(), item::name)
    check("bound function", item.labeller(), item::label)
    val l = Listeners()
    l.add(Item::name)
    l.add(Item::label)
    println("${l.remove(Item::name)} ${l.remove(Item::size)} ${l.count}")
}
