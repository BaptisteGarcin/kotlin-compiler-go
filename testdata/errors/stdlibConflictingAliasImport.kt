// Importing a class and a typealias of it by one name is a conflicting
// import, but the name is still the class where used, as in K2.
import kotlin.Throws // ERROR conflicting import
import kotlin.jvm.Throws // ERROR conflicting import

@Throws(Exception::class)
fun foo1() {}

fun foo5(x: Throws) {}
