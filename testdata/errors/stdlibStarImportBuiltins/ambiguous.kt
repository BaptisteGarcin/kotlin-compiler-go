package ambiguous

import java.awt.*
import java.util.*

// Two star imports' List are ambiguous, so the call is the standard
// library's function.

fun function() = List(3) { it }

fun none() = List(3) // ERROR no function 'List' takes 1 arguments
