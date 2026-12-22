package v2
import lib.*
class Mine : Base("m2") { fun all(x: Any) = blk { member<Int>(x)() + plain(x)() + obj(x).go()() } }
suspend fun many(x: Any): String { var s = ""; for (k in 0..1) { s += deep<Int>(x)() }; s += deep<Any>(x)(); return s + pair<Int, Any>(x)() }
inline fun <reified W> local(x: Any): suspend () -> String = pair<W, Int>(x)
fun test(): String {
    val out = ArrayList<String>(); val fs = ArrayList<Any>()
    fin<Int>("x", fs); fin<Any>("x", fs)
    @Suppress("UNCHECKED_CAST") val r = fs.map { f -> blk { (f as suspend () -> Boolean)() } }
    return blk { mk(2).go()() + mks(2).go()() + mkSink(2, out).go()() + rtask<Int>().go()() + rtask<Any>().go()() } +
        blk { many("s") + many(1) + local<Any>(1)() + local<String>(1)() + ref<Int>()(5) } + blk { inObj<Int>(1).go()() + inObj<Any>(1).go()() + plainObj(2).go()() + 5.acc() + "q".acc() } + r + Mine().all(1) + Impl("i").own()
}
fun sources(): String {
    val n = 2
    val out = ArrayList<String>()
    val src = of<Any>("s", 1, 2L)
    blk { val s = sinkOf<Int>(out); s.emit("s"); s.emit(1); s.emit(2L) }
    val t = with(Box("b2")) { src.tagged { "$it$n" }.list() }
    return src.trans<Any, String> { emit("$it-$n") }.list().toString() + blk { isA<Int>()("s").toString() + isA<Int>()(1) } + out + src.only<Int>().list() + t
}
