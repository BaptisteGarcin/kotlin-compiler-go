fun <T> foo() {}

fun main() {
    convTo<_>() // ERROR unknown error
    convTo<_> // ERROR unknown error
    foo<String, _>() // ERROR unknown error
}
