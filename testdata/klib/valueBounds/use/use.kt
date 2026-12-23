class UseBase : Base<Str>(Str("7")) { override fun more(t: Str, u: Str): String = super.more(t, u) + 1 }
class UseGenericBase<T : Str>(a: T) : Base<T>(a, a) { override fun member(t: T, u: T): T = super.member(u, t) }
class UseBounded : Bounded<Num>(Num(8)) { override fun f(t: Num): Num = Num(super.f(t).i + t.i) }
class UseFace : Face<Str> { override fun go(t: Str): Str = Str(t.s + 1) }
class UsePlainFace : AppPlainFace

fun main() {
    println("${appSame(Num(1))} ${appSameS(Str("a"))} ${appDefaults(Num(1))} | ${appDefaults(Num(1), Num(2))} | ${appDefaults(Num(1), n = Num(3))} | ${appDefaults(Num(1), l = 4)}")
    println("${appDefaultsSN(Opt(null))} | ${appDefaultsSN(Opt("a"), Opt(null))} | ${appDefaultsSN(Opt("a"), n = Opt("n"))}")
    println("${appPlain()} | ${appPlain(Opt("x"), Box(9))} | ${appPlain(c = Result.success(7), d = OptOpt(Opt("y")))} | ${appPlain(e = Num(4), f = Str("z"), g = Opt(null))}")
    println("${value(Num(1))} ${unvalue(value(Num(1)))} ${unvalue(Value(Num(1)), value(Num(2)))} ${AppDef()} ${AppDef(Opt(null))} ${AppDef().or()} ${AppDef().or(Opt(null))}")
    println("${UseBase().call(Str("9"))} | ${UseGenericBase(Str("3")).call(Str("1"))} | ${Base(Str("1")).call(Str("4"))} | ${Fixed(Str("1")).call(Str("4"))} ${Fixed(Str("1")).member(Str("3"))} ${Fixed(Str("1")).a}")
    println("${callErased(UseBounded(), Num(2))} ${callErased(Bounded(Num(3)), Num(1))} ${UseFace().twice(Str("a"))} ${UseFace().twice(Str("a"), Str("b"))}")
    println("${AppData(Str("a"), null, Num(2))} ${AppData(Str("a"), Str("b"), Num(3)).copy(a = Str("c"))} ${AppData(Str("a"), Str("b"), Num(3)).copy(b = null, j = Num(5))}")
    println("${AppPlainData(Opt(null), Result.success(1), Num(2))} ${AppPlainData(Opt("a"), Result.success(1), Num(2)).copy(r = Result.success(3))} ${AppPlainData(Opt("a"), Result.success(1), Num(2)).copy(a = Opt(null), w = Box(8))}")
    println("${UsePlainFace().d()} | ${UsePlainFace().d(Opt(null))} | ${AppPlainClass().a} ${AppPlainClass(Opt(null)).a} ${AppPlainClass(r = Result.success(3)).r} ${AppPlainClass(w = Box("v")).w}")
    run { println("${appSuspending(Num(1))} ${appSuspending(Num(1), Num(2))} ${appPlainSuspending()} ${appPlainSuspending(Opt(null))} ${appPlainSuspending(r = Result.success(6))}") }
}
