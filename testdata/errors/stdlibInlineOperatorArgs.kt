// Inline parameters passed to operators that don't inline them, or used
// where a variable of the name isn't in scope.
class B
operator fun B.plus(f: () -> Unit) = this
operator fun B.get(f: () -> Unit) = 1
operator fun B.set(i: Int, f: () -> Unit) {}
inline operator fun B.minus(noinline f: () -> Unit) = this
inline operator fun B.times(crossinline f: () -> Unit) = f()
inline fun a(block: () -> Unit) { B() + block } // ERROR illegal usage of inline-parameter 'block' in 'a'
inline fun b(block: () -> Unit) { B()[block] } // ERROR illegal usage of inline-parameter 'block' in 'b'
inline fun c(block: () -> Unit) { val b = B(); b[1] = block } // ERROR illegal usage of inline-parameter 'block' in 'c'
inline fun d(block: () -> Unit) { B() - block } // ERROR illegal usage of inline-parameter 'block' in 'd'
inline fun e(block: () -> Unit) { B() * block } // ERROR can't inline 'block' here: it may contain non-local returns
inline fun f(block: () -> Unit) { var x: Any; x = block } // ERROR illegal usage of inline-parameter 'block' in 'f'
inline fun g(block: () -> Unit) { val x = block == null } // ERROR illegal usage of inline-parameter 'block' in 'g'
inline fun h(block: () -> Unit) { val y = arrayOf(1); y[0] = 2; val block = block; println(block) } // ERROR illegal usage of inline-parameter 'block' in 'h'
inline fun i(block: () -> Unit) { block in listOf<Any>() } // ERROR illegal usage of inline-parameter 'block' in 'i'
inline fun j(block: () -> Unit) { if (true) { val block = 1 }; println(block) } // ERROR illegal usage of inline-parameter 'block' in 'j'
inline fun k(crossinline block: () -> Unit) { B() * block }
