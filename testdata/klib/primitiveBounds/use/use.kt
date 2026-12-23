class UseBase : Base<Int>(7) { override fun more(t: Int, u: Int): Int = super.more(t, u) + 1 }
class UseGenericBase<T : Int>(a: T) : Base<T>(a, a) { override fun member(t: T, u: T): T = super.member(u, t) }
class UseBounded : Bounded<Int>(8) { override fun f(t: Int): Int = super.f(t) + t }
class UseFace : Face<Int> { override fun go(t: Int): Int = t + 1 }
class UseBoundedFace<T : Int> : Face<T> { override fun go(t: T): T = t }

fun main() {
    println("${appSame(1)} ${appDefaults(1)} | ${appDefaults(1, 2)} | ${appDefaults(1, n = 3)} | ${appDefaults(1, l = 4)}")
    println("${appInlined(1) { it }} ${appInlined(1, 2) { it }} ${appCast<Int>(3)}")
    println("${value(1)} ${unvalue(value(1))} ${unvalue(Value(1), value(2))}")
    println("${UseBase().call(9)} | ${UseGenericBase(3).call(1)} | ${Base(1).call(4)} | ${Fixed(1).call(4)} ${Fixed(1).member(3)} ${Fixed(1).a}")
    println("${callErased(UseBounded(), 2)} ${callErased(Bounded(3), 1)}")
    println("${AppData(1, null, 2)} ${AppData(1, 2, 3).copy(a = 4)} ${AppData(1, 2, 3).copy(b = null, l = 5)}")
    println("${callFace(UseFace(), 1)} ${callFace(UseBoundedFace(), 2)} ${callFace(By(UseFace()), 3)}")
    run { println("${plainSuspending(1)} ${plainSuspending(1, 2)}") }
}
