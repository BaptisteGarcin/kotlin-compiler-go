package v1
import lib.*
class Mine : Base("m1") { fun all(x: Any) = blk { member<String>(x)() + plain(x)() + obj(x).go()() } }
suspend fun many(x: Any): String { var s = ""; for (k in 0..1) { s += deep<String>(x)() }; s += deep<Any>(x)(); return s + pair<String, Any>(x)() }
inline fun <reified W> local(x: Any): suspend () -> String = pair<W, String>(x)
fun test(): String {
    val out = ArrayList<String>(); val fs = ArrayList<Any>()
    fin<String>("x", fs); fin<Any>("x", fs)
    @Suppress("UNCHECKED_CAST") val r = fs.map { f -> blk { (f as suspend () -> Boolean)() } }
    return blk { mk(1).go()() + mks(1).go()() + mkSink(1, out).go()() + rtask<String>().go()() + rtask<Any>().go()() } +
        blk { many("s") + many(1) + local<Any>(1)() + local<String>(1)() + ref<String>()(5) } + blk { inObj<String>(1).go()() + inObj<Any>(1).go()() + plainObj(1).go()() + 5.acc() + "q".acc() } + r + Mine().all(1) + Impl("i").own()
}
fun sources(): String {
    val n = 1
    val out = ArrayList<String>()
    val src = of<Any>("s", 1, 2L)
    blk { val s = sinkOf<String>(out); s.emit("s"); s.emit(1); s.emit(2L) }
    val t = with(Box("b1")) { src.tagged { "$it$n" }.list() }
    return src.trans<Any, String> { emit("$it-$n") }.list().toString() + blk { isA<String>()("s").toString() + isA<String>()(1) } + out + src.only<String>().list() + t
}
