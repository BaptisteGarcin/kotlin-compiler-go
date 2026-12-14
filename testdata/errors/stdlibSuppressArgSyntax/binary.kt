// A @Suppress whose argument doesn't parse: kotlinc reports the syntax
// error, though the checker doesn't read @Suppress's arguments.
@Suppress(1 +) // ERROR Expecting an element
fun binary() {}

@Suppress("UNUSED_VARIABLE", ) // a trailing comma is fine
fun trailing() {}

// An annotation the checker reads: psi's error, not the checker's too.
@Deprecated(1 +) // ERROR Expecting an element
fun deprecated() {}
