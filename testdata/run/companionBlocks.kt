// kotlinc: -Xcompanion-blocks-and-extensions
// Companion blocks, whose members are statics of their class, and
// companion extensions, statics of their file without a receiver.
var log = ""

fun trace(s: String): String {
    log += s
    return s
}

open class Counter {
    var instance = 0

    companion {
        val start = trace("A")
        var count = 0
        private var secret = "s"
        const val LIMIT = 3
        lateinit var name: String

        fun next(step: Int = 1): Int {
            count += step
            return count
        }

        inline fun twice(f: () -> Int): Int = f() + f()

        fun secretLength() = Nested().read()

        fun named() = if (::name.isInitialized) name else "none"
    }

    companion object {
        val middle = trace("B")
        init { trace("I") }
    }

    companion {
        val end = trace("C")
    }

    class Nested {
        fun read() = secret.length + count
    }

    fun bump() {
        count++
        instance++
    }
}

class Sub : Counter() {
    fun fromSub() = next(10)
}

interface Shape {
    fun area(): Int

    companion {
        private var made = 0
        val unit = trace("U")

        fun square(side: Int): Shape {
            made++
            return object : Shape {
                override fun area() = side * side
            }
        }

        fun made() = made

        // A static method of the interface, whose name$default calls it
        // with an InterfaceMethodref.
        fun rect(w: Int, h: Int = w + 1) = w * h
    }
}

enum class Level(val weight: Int) {
    LOW(1), HIGH(5);

    companion {
        fun heaviest() = if (HIGH.weight > LOW.weight) HIGH else LOW
        operator fun invoke(name: String) = valueOf(name)
    }
}

open class Items {
    open fun show() = ""
}

class MutableItems : Items() {
    var all = ""
    fun add(s: String) {
        all += s
    }
    override fun show() = all
}

class Registry {
    companion {
        val items: Items
            field = MutableItems()

        fun add(s: String) {
            items.add(s)
        }
    }
}

class Greeter

companion fun Greeter.greet(who: String) = "hello, $who"

companion val Greeter.greeting: String get() = greet("world")

companion var Greeter.times = 0

companion lateinit var Greeter.last: String

class Prefix(val p: String)

context(prefix: Prefix)
companion val Greeter.prefixed: String get() = prefix.p + greeting

fun <T> use(t: T, block: T.() -> Unit) = t.block()

// A value class's block members are name-impl statics, beside the
// underlying property's getter of the same name.
@JvmInline
value class Meters(val value: Int) {
    companion {
        val value get() = 0
        var made = 0
        fun of(n: Int): Meters { made++; return Meters(n) }
    }
}

// A generic class's block member is referenced without type arguments.
class Box<T>(val t: T) {
    companion {
        fun <T> of(t: T) = Box(t)
    }
}

fun main() {
    println(log.isEmpty())
    println(Counter.start + " " + log)
    println(Counter.next() + Counter.next(2))
    println(Counter.twice { Counter.next() })
    println(Counter.LIMIT)
    println(Counter.named())
    Counter.name = "set"
    println(Counter.named())
    println(Counter.secretLength())
    val c = Counter()
    c.bump()
    println("" + Counter.count + " " + c.instance)
    println(Sub().fromSub())
    println(Counter.Companion.middle + Counter.end)

    println(Shape.square(4).area() + Shape.square(2).area())
    println(Shape.made())
    println(Shape.unit + " " + log)

    println(Level.heaviest())
    println(Level("LOW").weight)

    Registry.add("a")
    Registry.add("b")
    println(Registry.items.show())

    println(Greeter.greet("kc"))
    println(Greeter.greeting)
    Greeter.times += 2
    Greeter.times++
    println(Greeter.times)
    println(Greeter::last.isInitialized)
    Greeter.last = "done"
    println(Greeter::last.isInitialized)
    use(Prefix("> ")) { println(Greeter.prefixed) }

    val next: (Int) -> Int = Counter::next
    println(next(100))
    val greet: (String) -> String = Greeter::greet
    println(greet("ref"))
    val prop: () -> Int = Counter::count
    println(prop())
    println((Greeter::greeting)())

    println(Meters.of(5).value + Meters.of(2).value + Meters.value)
    println(Meters.made)
    val box: (String) -> Box<String> = Box::of
    println(box("boxed").t)
    println(Shape.rect(2) + Shape.rect(2, 5))
}
