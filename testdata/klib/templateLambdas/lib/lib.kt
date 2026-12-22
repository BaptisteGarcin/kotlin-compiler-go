// A library's inline functions that capture their crossinline parameters
// in lambdas and objects of their own, templates: kotlinc's inliner, and
// kc's, regenerates the class at each call with the lambdas inlined.
package lib

inline fun <T> byKey(crossinline key: (T) -> Int): Comparator<T> = Comparator { a, b -> key(a) - key(b) }

interface Shape {
    fun area(): Int
    fun name(): String
}

inline fun shape(crossinline area: () -> Int, crossinline name: () -> String): Shape = object : Shape {
    override fun area() = area()
    override fun name() = "<" + name() + ">"
    override fun toString() = name() + "=" + area()
}

// A property of the object, initialized after its superclass's constructor.
inline fun counter(start: Int, crossinline step: (Int) -> Int): Iterator<Int> = object : Iterator<Int> {
    var cur = start
    override fun hasNext() = cur < 50
    override fun next(): Int {
        val c = cur
        cur = step(cur)
        return c
    }
}

// The lambda in a lambda of the object: kept an object.
inline fun deferred(crossinline f: () -> String): () -> () -> String = { { f() } }
