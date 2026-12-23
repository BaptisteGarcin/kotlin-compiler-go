import androidx.compose.runtime.Composable
import app.*
import lib.Num
import lib.Opt
import lib.Str
import lib.Text

// kotlinc's calls and overrides of the program's composables.
class UseOver(n: Int) : AppOpen(n) {
    @Composable override fun One(a: Num) { Text("over $a") }
    @Composable override fun Many(s: Str, a: Opt, b: Str) { super.Many(s, b = Str("$a"), a = Opt(b.s)) }
}
class UseFaced : AppFace { @Composable override fun Face(a: Opt, b: Num) { Text("$a $b") } }

@Composable fun UseValueDefaults(n: Int) {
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
    val a = AppOpen(n); val v: AppOpen = UseOver(n); val f: AppFace = UseFaced()
    a.One(); a.One(Num(7)); a.Many(Str("m$n")); a.Many(Str("m"), Opt(null)); a.Many(Str("m"), b = Str("z")); a.Bound(n); a.Bound(1, n)
    Text("${with(a) { "abc".made() }} ${with(a) { "abc".made(Opt(null)) }}")
    v.One(); v.One(Num(7)); v.Many(Str("m$n")); v.Many(Str("m"), Opt(null)); v.Many(Str("m"), b = Str("z")); v.Bound(n); v.Bound(1, n)
    Text("${with(v) { "abc".made() }} ${with(v) { "abc".made(Opt(null)) }}")
    f.Face(); f.Face(Opt(null)); f.Face(b = Num(n)); val g: AppFace = AppFaced(); g.Face(); g.Face(Opt("$n"))
}
