interface Greeter {
    fun greet(name: String): String
}

abstract class Base(val n: Int)

fun main() {
    val a = object : Greeter {} // ERROR object is not abstract and does not implement abstract member 'greet'
    val b = object : Greeter {
        override fun greet(name: String) = this@Missing.toString() // ERROR unresolved label: Missing
    }
    val c = object : Base() {} // ERROR no function '<init>' takes 0 arguments
    val d = object {
        constructor() // ERROR constructors are not allowed for objects
    }
    while (true) {
        val e = object : Runnable {
            override fun run() {
                break // ERROR 'break' crosses a function boundary
            }
        }
    }
}
