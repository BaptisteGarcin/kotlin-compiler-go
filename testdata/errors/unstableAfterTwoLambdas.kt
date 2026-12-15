fun run3(x: () -> Unit, y: () -> Unit) {}
inline fun inline3(x: () -> Unit, y: () -> Unit) { x(); y() }

fun later() {
    var z: Int?
    z = 42
    run3({ z = null }, {})
    z.plus(42) // ERROR smart cast to 'Int' is impossible, because 'z' is a local variable that is mutated in a capturing closure
}

fun inPlace() {
    var z: Int?
    z = 42
    inline3({ z = null }, {})
    z.plus(42) // ERROR only safe (?.) or non-null asserted (!!.) calls are allowed
}
