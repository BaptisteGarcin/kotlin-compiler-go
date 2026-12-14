// kotlinc: -Xcallable-references-to-contextual
// References to declarations with context parameters, which bind the
// context arguments in scope (CallableReferencesToContextual).
class Logger(val name: String)
class Other

context(logger: Logger)
fun info(s: String) {}

context(logger: Logger)
val label: String get() = logger.name

context(a: Logger)
val p: Int get() = 1

context(b: Other)
val p: Int get() = 2

context(a: Logger)
val q: () -> Int get() = { 1 }

val q: context(Logger) () -> Int get() = { 2 }

fun <T> accept(t: T) {}

fun noLogger() {
    val r = ::info // ERROR no context argument for 'logger: Logger' found
    val l = ::label // ERROR no context argument for 'logger: Logger' found
    val s = ::p // ERROR none of the 2 candidates for ::p is applicable
}

context(logger: Logger)
fun withLogger() {
    val r: (String) -> Unit = ::info
    val l = ::label
    accept<context(Logger) (String) -> Unit>(::info) // ERROR no function 'info' takes 2 arguments
    val s = ::p
    val qs = ::q // ERROR overload resolution ambiguity
    val q1: () -> (() -> Int) = ::q
    val q2: () -> (context(Logger) () -> Int) = ::q
}
