// A typealias's expansion is checked for a CoroutineContext context
// parameter as written, as in K2: through another typealias, it isn't.
import kotlin.coroutines.CoroutineContext

typealias Direct = context(CoroutineContext) () -> Unit // ERROR context parameter of type 'kotlin.coroutines.CoroutineContext' is reserved for future use
typealias ViaAlias = context(MyContext) () -> Unit
typealias MyContext = CoroutineContext

fun local() {
    val f: context(MyContext) () -> Unit = {} // ERROR context parameter of type 'kotlin.coroutines.CoroutineContext' is reserved for future use
}
