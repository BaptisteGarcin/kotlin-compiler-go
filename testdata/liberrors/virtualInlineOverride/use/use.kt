import lib.Box
import lib.Walker

class MyBox : Box() {
    override fun map(f: (Int) -> Int): Int = f(2) // ERROR accidental override
}

class MyWalker : Walker {
    override fun walk(each: (Int) -> Unit) = each(2) // ERROR accidental override
}
