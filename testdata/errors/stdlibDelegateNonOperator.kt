import kotlin.reflect.KProperty

class D {
    fun getValue(thisRef: Any?, p: KProperty<*>) = 1
}

class E

fun E.getValue(thisRef: Any?, p: KProperty<*>) = 1

fun test() {
    val v by D() // ERROR 'operator' modifier is required on 'getValue'
    val w by E() // ERROR 'operator' modifier is required on 'getValue'
}
