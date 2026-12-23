package lib

import androidx.compose.runtime.Composable

// Composables whose parameters with default values are of value classes, or
// of type parameters bounded by one or by a primitive type: the plugin
// takes them as nullable, boxed where that isn't the underlying value.
@JvmInline value class Num(val i: Int)
@JvmInline value class Str(val s: String)
@JvmInline value class Opt(val s: String?)

@Composable fun <T : Int> LibInt(t: T, u: T = t) { Text("$t $u") }
@Composable fun <T : Num> LibNum(t: T, u: T = t) { Text("$t $u") }
@Composable fun <T : Str> LibStr(t: T, u: T = t) { Text("$t $u") }
@Composable fun LibPlain(a: Num = Num(1), b: Str = Str("b"), c: Opt = Opt(null), d: Result<Int> = Result.success(2), e: Opt? = null) { Text("$a $b $c $d $e") }
@Composable fun libValue(b: Str = Str("v"), c: Opt = Opt(b.s)): Opt = Opt(b.s + c.s)

open class LibOpen(val n: Int) {
    @Composable open fun One(a: Num = Num(n)) { Text("open $a") }
    @Composable open fun Many(s: Str, a: Opt = Opt(s.s), b: Str = Str("b$n")) { Text("open $s $a $b") }
    @Composable open fun <T : Int> Bound(t: T, u: T = t) { Text("open $t $u") }
    @Composable open fun String.made(a: Opt = Opt(this)): Num = Num(length + (a.s?.length ?: 0))
}
