interface I {
    var a: Int = 0; private set // ERROR private setters are not allowed for open properties
    var b: Int = 0 // ERROR property in an interface cannot have a backing field
        set(v) { field = v }
    val c: Int = 0 // ERROR property initializers are not allowed in interfaces
}
