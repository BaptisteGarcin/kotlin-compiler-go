package two

import lib.*
import other.*

fun call() = Function<String, Int>("") // ERROR cannot create an instance of Function

fun type(f: Function<Int>) = f
