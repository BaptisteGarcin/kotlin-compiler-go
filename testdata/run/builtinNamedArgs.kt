// Named arguments of the built-in types' members, which kc compiles
// itself: passed by their names, in the order written.
var order = ""

fun at(i: Int): Int {
    order += i
    return i
}

fun main() {
    println("abcdef".substring(endIndex = 4, startIndex = 1))
    println("abcdef".substring(endIndex = at(5), startIndex = at(2)))
    println(order)
    println("abcdef".substring(startIndex = 2))
    println("abcdef".substring(1, endIndex = 3))
    println(10.minus(other = 3))
    println(1.shl(bitCount = 3))
    println("abc".get(index = 1))
    println("ab".plus(other = 1))
    println(true.and(other = false))
}
