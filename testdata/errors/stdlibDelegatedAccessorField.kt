class D {
    operator fun getValue(t: Any?, p: Any?): String = ""
    operator fun setValue(t: Any?, p: Any?, v: String) {}
}

class My {
    var d: String by D()
        private set(arg) { field = arg } // ERROR unresolved reference: field
    val u: String by D()
        get() = field // ERROR unresolved reference: field
}
