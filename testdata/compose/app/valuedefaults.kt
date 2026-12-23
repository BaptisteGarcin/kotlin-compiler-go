package app

import androidx.compose.runtime.Composable
import lib.LibInt
import lib.LibNum
import lib.LibOpen
import lib.LibPlain
import lib.LibStr
import lib.Num
import lib.Opt
import lib.Runs
import lib.Str
import lib.Text
import lib.libValue

@Composable fun <T : Int> AppInt(t: T, u: T = t) { Text("$t $u") }
@Composable fun <T : Int, U : T> AppChain(t: U, u: T): Int = t + u
@Composable fun <T : Num> AppNum(t: T, u: T = t) { Text("$t $u") }
@Composable fun <T : Str> AppStr(t: T, u: T = t) { Text("$t $u") }
@Composable fun <T : Opt> AppOpt(t: T, u: T = t) { Text("$t $u") }
@Composable fun AppPlain(a: Num = Num(1), b: Str = Str("b"), c: Opt = Opt(null), d: Result<Int> = Result.success(2), e: Opt? = null) { Text("$a $b $c $d $e") }
@Composable fun AppValue(b: Str = Str("v"), c: Opt = Opt(b.s)): Opt = Opt(b.s + c.s)
@Composable inline fun AppInline(c: Opt = Opt("in"), content: @Composable (Opt) -> Unit) { content(c) }

// Skipped if its arguments stay the same, by the default values too.
@Composable fun AppCounted(n: Int, c: Opt = Opt("c"), d: Opt = Opt("d$n")) { Runs.hit("counted $c $d"); Text("$n $c $d") }

open class AppOpen(val n: Int) {
    @Composable open fun One(a: Num = Num(n)) { Text("open $a") }
    @Composable open fun Many(s: Str, a: Opt = Opt(s.s), b: Str = Str("b$n")) { Text("open $s $a $b") }
    @Composable open fun <T : Int> Bound(t: T, u: T = t) { Text("open $t $u") }
    @Composable open fun String.made(a: Opt = Opt(this)): Num = Num(length + (a.s?.length ?: 0))
    @Composable fun Closed(a: Opt = Opt("closed$n"), b: Str = Str("b")) { Text("$a $b") }
}
interface AppFace { @Composable fun Face(a: Opt = Opt("face"), b: Num = Num(3)) }
@JvmInline value class AppClass(val n: Int) { @Composable fun Shown(a: Opt = Opt("in$n"), b: Str = Str("b")) { Text("$n $a $b") } }

class AppOver(n: Int) : LibOpen(n) {
    @Composable override fun One(a: Num) { Text("over $a") }
    @Composable override fun Many(s: Str, a: Opt, b: Str) { super.Many(s, b = a.s?.let { Str(it) } ?: Str("none"), a = Opt(b.s)) }
    @Composable override fun String.made(a: Opt): Num = Num(a.s?.length ?: -1)
}
class AppFaced : AppFace { @Composable override fun Face(a: Opt, b: Num) { Text("$a $b") } }

@Composable fun ValueDefaults(n: Int) {
    LibInt(n); LibInt(1, n)
    LibNum(Num(n)); LibNum(Num(1), Num(n))
    LibStr(Str("s$n")); LibStr(Str("s"), Str("t$n"))
    LibPlain(); LibPlain(Num(n), Str("x"), Opt("o$n"), Result.success(n), Opt(null)); LibPlain(c = Opt("c"), e = Opt("e"))
    Text("${libValue()} ${libValue(Str("w"))} ${libValue(c = Opt("$n"))}")
    AppInt(n); AppInt(1, n)
    AppNum(Num(n)); AppNum(Num(1), Num(n))
    AppStr(Str("s$n")); AppStr(Str("s"), Str("t$n"))
    AppPlain(); AppPlain(Num(n), Str("x"), Opt("o$n"), Result.success(n), Opt(null)); AppPlain(c = Opt("c"), e = Opt("e"))
    Text("${AppValue()} ${AppValue(Str("w"))} ${AppValue(c = Opt("$n"))}")
    Text("${AppChain(1, 2)} ${AppChain(n, 2)}")
    AppOpt(Opt(null)); AppOpt(Opt("a"), Opt("b$n"))
    AppInline { Text("inline $it") }; AppInline(Opt("n$n")) { Text("inline $it") }
    AppCounted(1); AppCounted(1, Opt(null)); AppCounted(1, d = Opt("same")); AppCounted(n)
    AppOpen(n).Closed(); AppOpen(n).Closed(Opt(null), Str("$n"))
    AppClass(n).Shown(); AppClass(n).Shown(Opt(null)); AppClass(1).Shown(b = Str("$n"))
    val o = LibOpen(n); val v: LibOpen = AppOver(n); val a = AppOpen(n); val f: AppFace = AppFaced()
    o.One(); o.One(Num(7)); o.Many(Str("m$n")); o.Many(Str("m"), Opt(null)); o.Many(Str("m"), b = Str("z")); o.Bound(n); o.Bound(1, n)
    Text("${with(o) { "abc".made() }} ${with(o) { "abc".made(Opt(null)) }}")
    v.One(); v.One(Num(7)); v.Many(Str("m$n")); v.Many(Str("m"), Opt(null)); v.Many(Str("m"), b = Str("z")); v.Bound(n); v.Bound(1, n)
    Text("${with(v) { "abc".made() }} ${with(v) { "abc".made(Opt(null)) }}")
    a.One(); a.One(Num(7)); a.Many(Str("m$n")); a.Many(Str("m"), Opt(null)); a.Many(Str("m"), b = Str("z")); a.Bound(n); a.Bound(1, n)
    Text("${with(a) { "abc".made() }} ${with(a) { "abc".made(Opt(null)) }}")
    f.Face(); f.Face(Opt(null)); f.Face(b = Num(n))
    @Composable fun Local(a: Opt = Opt("local$n"), b: Str = Str("b")) { Text("$a $b") }
    Local(); Local(Opt(null)); Local(Opt("a"), Str("$n"))
    val ref: @Composable (Num, Str, Opt, Result<Int>, Opt?) -> Unit = ::AppPlain
    ref(Num(1), Str("r"), Opt(null), Result.success(n), null)
}
