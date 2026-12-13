package app

import androidx.compose.runtime.Composable
import lib.BaseStyled
import lib.Box
import lib.Decorated
import lib.Runs
import lib.Styled
import lib.Text

// An open class whose composables have default values, which read the
// object and the extension receiver.
open class Badge(val name: String) {
    @Composable
    open fun Show(label: String, mark: String = name, times: Int = 2) {
        Runs.hit("badge $name")
        Text(label + mark.repeat(times))
    }

    @Composable
    open fun String.tagged(prefix: String = "$this:", suffix: String = name): String = prefix + this + suffix
}

class Loud(name: String) : Badge(name) {
    @Composable
    override fun Show(label: String, mark: String, times: Int) {
        Text("LOUD " + label + mark.repeat(times))
    }
}

// An interface whose composable has a default value, which kotlinc's
// code implements.
interface Tile {
    @Composable
    fun Draw(n: Int, unit: String = "px")
}

// The program's override of the library's open composable.
class Plain : BaseStyled() {
    @Composable
    override fun Note(text: String, n: Int) {
        Text("plain $text $n")
    }
}

@Composable
fun Badges(b: Badge, s: Styled, t: Tile, x: Int) {
    b.Show("a")
    b.Show("b", times = x)
    Loud("l").Show("c", "!")
    Text(with(b) { "s".tagged() })
    Text(with(b) { "s".tagged(suffix = "?") })
    s.Chip("chip")
    s.Chip("chip", suffix = "]")
    Text(with(s) { "d".decorated() })
    Plain().Note("p")
    BaseStyled().Note("q", 3)
    t.Draw(x)
}

// Lambdas converted to a fun interface whose method is composable: objects
// whose composable overrides have their bodies.
@Composable
fun Decorations(n: Int) {
    Decorated("plain", null)
    Decorated("boxed", decorator = { inner -> Box("deco $n") { inner() } })
    Decorated("twice") { inner ->
        Runs.hit("twice")
        inner()
        inner()
    }
    Labels("labels").Show(n)
    Placed("placed").Show(n)
    Destructured(n)
    Named("named").Show(n)
    Inferred(n)
    Referenced(n)
    Widened(n)
}

// Fun interfaces whose composable methods return a value, or are
// extensions.
fun interface Labeler {
    @Composable
    fun label(n: Int): String
}

fun interface Shower {
    @Composable
    fun String.show(n: Int)
}

@Composable
fun Labeled(labeler: Labeler, n: Int) {
    Text(labeler.label(n))
}

@Composable
fun Shown(shower: Shower, n: Int) {
    with(shower) { "shown".show(n) }
}

// Lambdas converted to them, whose this is the object's around them, or
// the method's receiver, and that return from the lambda, as kotlinc's
// plugin compiles them.
class Labels(val name: String) {
    @Composable
    fun Show(n: Int) {
        Labeled({ k -> Runs.hit("labeled"); "$name ${this.name} $k" }, n)
        Labeled(Labeler { k -> if (k > 1) return@Labeler "big $name"; "small $k" }, n)
        Labeled({ k -> with(k * 10) { "$this ${this@Labels.name}" } }, n)
        Decorated("$name deco") { inner ->
            Text("from $name")
            if (n > 1) return@Decorated
            inner()
        }
        Shown({ k -> Text("$this $k ${this@Shown.length} ${this@Labels.name}") }, n)
    }
}

// Lambdas converted to them anywhere else: the initializers of vals and
// vars, functions' results, an elvis's value, an assignment's, and
// arguments of generic functions. They are objects too.
val topLabeler: Labeler = { k -> Runs.hit("top"); "top $k" }

fun prefixed(prefix: String): Labeler = { k -> "$prefix $k" }

fun suffixed(suffix: String): Labeler {
    if (suffix.isEmpty()) return Labeler { k -> "bare $k" }
    return { k -> "$k $suffix" }
}

@Composable
fun <T> LabeledValue(value: T, labeler: Labeler) {
    Text("$value: ${labeler.label(1)}")
}

class Placed(val name: String) {
    val member: Labeler = { k -> "member $name $k" }

    @Composable
    fun Show(n: Int) {
        val local: Labeler = { k -> Runs.hit("local"); "local $name $k" }
        Labeled(local, n)
        Labeled(topLabeler, n)
        Labeled(member, n)
        Labeled(prefixed(name), n)
        Labeled(suffixed(""), n)
        Labeled(suffixed("!"), n)
        val maybe: Labeler? = if (n > 1) local else null
        val chosen: Labeler = maybe ?: { k -> "default $k" }
        Labeled(chosen, n)
        var changing: Labeler = { k -> "first $k" }
        if (n > 1) changing = { k -> "second $k $name" }
        Labeled(changing, n)
        Box("$name box") {
            val boxed: Labeler = { k -> "boxed $k $n ${changing.label(0)}" }
            Labeled(boxed, n)
        }
        val ctor = Labeler { k -> "ctor $k" }
        Labeled(ctor, n)
        val shower: Shower = { k -> Text("$this $k $name") }
        Shown(shower, n)
        LabeledValue(n) { k -> "generic $k" }
        listOf(Labeler { k -> "listed $k $n" }).forEach { Labeled(it, n) }
    }
}

// Lambdas converted to them that destructure their parameters, or name
// one _: the method's parameters, whose components the body declares.
data class Cell(val row: Int, val col: String)

fun interface CellLabeler {
    @Composable
    fun label(cell: Cell, at: Pair<Int, Int>?): String
}

@Composable
fun CellLabeled(labeler: CellLabeler, n: Int) {
    Text(labeler.label(Cell(n, "c$n"), if (n > 1) n to n * 2 else null))
}

val topCell: CellLabeler = { (row, col), at -> "top $row $col $at" }

@Composable
fun Destructured(n: Int) {
    CellLabeled({ (row, col), _ -> Runs.hit("destructured"); "$row $col" }, n)
    CellLabeled({ (_, col): Cell, at -> "$col ${at?.first}" }, n)
    CellLabeled({ cell, _ -> val (row) = cell; "only $row" }, n)
    CellLabeled({ _, _ -> "none" }, n)
    CellLabeled(topCell, n)
    val local: CellLabeler = { (row, col), at -> val row2 = row * 2; "local $row2 $col ${at?.second}" }
    CellLabeled(local, n)
}

// Lambdas converted to them whose bodies name the interface's members, or
// super: the code around's, as in the lambda, not the object's.
fun label(n: Int): String = "top label $n"

open class NamedBase {
    open fun greet() = "base greet"
    override fun toString() = "NamedBase"
}

class Named(val name: String) : NamedBase() {
    override fun toString() = "Named($name)"
    override fun greet() = "named greet"
    fun label(n: Int) = "member label $n"

    @Composable
    fun Show(n: Int) {
        Labeled({ k -> Runs.hit("named"); "${toString()} ${label(k)} ${equals(this)} ${hashCode() == this.hashCode()}" }, n)
        Labeled({ k -> "${super.greet()} ${super.toString()} ${greet()}" }, n)
        Labeled({ k -> val label = "local"; "$label $k" }, n)
        Labeled(topNamed(), n)
        Shown({ k -> Text("${toString()} ${this.length} $k ${this@Named}") }, n)
    }
}

fun topNamed(): Labeler = { k -> label(k + 1) }

// Lambdas converted to generic ones whose type arguments the lambdas
// give: P { 1 } is a Producer<Int>.
fun interface Producer<T> {
    @Composable
    fun produce(): T
}

fun interface Consumer<T> {
    @Composable
    fun consume(value: T): String
}

@Composable
fun <T> Produced(producer: Producer<T>): T = producer.produce()

@Composable
fun <T> Consumed(value: T, consumer: Consumer<T>) {
    Text(consumer.consume(value))
}

fun <T> producing(producer: Producer<T>): Producer<T> = producer

val topProducer = Producer { Runs.hit("top producer"); 40 + 2 }
val widened: Producer<Number> = Producer { 7 }

@Composable
fun Inferred(n: Int) {
    val local = Producer { "local $n" }
    Text(local.produce())
    Text("${topProducer.produce() + 1} ${widened.produce()}")
    Text(Produced { n * 3 }.toString())
    Text(Produced { listOf("a", "b").take(n) }.joinToString())
    Consumed(n) { v -> "consumed ${v + 1}" }
    Consumed("s$n") { v -> "consumed ${v.length}" }
    val ps = listOf(Producer { 1 }, Producer { 2 })
    Text(ps.map { it.produce() }.sum().toString())
    Text(producing { Producer { "nested $n" } }.produce().produce())
    Text(Producer<Long> { 5 }.produce().toString())
}

// References converted to them: kotlinc's plugin wraps the remembered
// composable reference in an object implementing the interface.
@Composable
fun SamRefLabel(n: Int): String {
    Runs.hit("ref label")
    return "ref $n"
}

@Composable
fun SamRefShow(s: String, n: Int) {
    Text("ref show $s $n")
}

@Composable
fun <T> SamRefConsume(value: T): String = "ref consumed $value"

@Composable
fun SamRefProduce(): Int = 6

class SamRefHolder(val name: String) {
    @Composable
    fun label(n: Int): String = "holder $name $n"
}

@Composable
fun Referenced(n: Int) {
    Labeled(::SamRefLabel, n)
    val h = SamRefHolder("h$n")
    Labeled(h::label, n)
    Labeled(SamRefHolder("fresh")::label, n)
    Shown(::SamRefShow, n)
    Consumed(n, ::SamRefConsume)
    Text(Produced(::SamRefProduce).toString())
}

// Lambdas converted to them that declare a parameter's type a supertype
// of the method's: kotlinc's plugin overrides the method with one that
// takes the declared types, and a bridge.
val topWidened: Labeler = { k: Number -> "top widened ${k.toLong()}" }

@Composable
fun Widened(n: Int) {
    Labeled({ k: Any -> Runs.hit("widened"); "widened $k" }, n)
    Labeled({ k: Number? -> "number ${k?.toDouble()}" }, n)
    Shown({ k: Any -> Text("$this widened $k") }, n)
    CellLabeled({ cell: Any, at: Pair<Int, Int>? -> "any $cell ${at?.first}" }, n)
    CellLabeled({ (row, col): Cell, at: Any? -> "mixed $row $col $at" }, n)
    val local: Labeler = { k: Comparable<Int> -> "local ${k.compareTo(1)}" }
    Labeled(local, n)
    Labeled(topWidened, n)
    Consumed(n) { v: Any -> "generic $v" }
}
