// Members that a value class inherits from an interface, called on its
// unboxed value: they take the box. A type parameter's bounds, T : Named,
// T : S, give it the interface's members too.
interface Named { fun name(): String = "named $this"; val p: String get() = "p $this"; var q: Int get() = 5; set(v) { println("q $v $this") }; operator fun plus(o: Int): String = "plus$o $this"; operator fun get(i: Int): String = "get$i $this"; fun d(a: Int = 3): String = "d$a"; operator fun component1(): Int = 11; operator fun iterator(): Iterator<Int> = listOf(1, 2).iterator(); operator fun contains(o: Int): Boolean = o == 3; operator fun compareTo(o: Int): Int = 1; operator fun invoke(x: Int): String = "inv$x" }
interface Other<X> { fun other(x: X): X = x }
@JvmInline value class S(val s: String) : Named, Other<Int> { val length get() = s.length; fun inside(): String { q = 9; q += 1; this.q = 2; return p + this.p + q + name() + this[1] + this(2) } }
@JvmInline value class I(val i: Int) : Named, Other<Int>
fun Named.ext() = "ext $this"
fun both(t: S): String { val (c) = t; var x = 0; for (i in t) x += i; t.q = 4; t.q += 1
  return "${t.name()} ${t.p} ${t.q} ${t + 1} ${t[2]} ${t.d()} ${t.d(4)} $c $x ${3 in t} ${t > 3} ${t(5)} ${t.ext()} ${t.s} ${t.length}" + (if ((t as Any) is S) t.inside() else "") }
fun bothI(t: I): String { val (c) = t; var x = 0; for (i in t) x += i; t.q = 4; t.q += 1
  return "${t.name()} ${t.p} ${t.q} ${t + 1} ${t[2]} ${t.d()} ${t.d(4)} $c $x ${3 in t} ${t > 3} ${t(5)} ${t.ext()} ${t.i}" }
fun nul(t: S?): String { val f = t?.let { it::other }; return "${t?.name()} ${t?.p} ${t?.q} ${t?.other(3)} ${f?.invoke(4)} ${t?.length} ${t?.d()}" }
fun nulI(t: I?): String { val f = t?.let { it::other }; return "${t?.name()} ${t?.p} ${t?.q} ${t?.other(3)} ${f?.invoke(4)} ${t?.d()}" }
fun one(t: S): String { val r = t::name; with(t) { return name() + p + length + d() + other(2) + r() } }
fun S.recv(): String = name() + p + length + d() + other(2) + s + this
fun I.recvI(): String = name() + p + d() + other(2) + i + this
fun nb(t: I?): String = "${t?.name()} ${t?.i} ${t == null} ${if (t != null) t.i else 0} $t ${t.hashCode()}"
fun nbS(t: S?): String = "${t?.name()} ${t?.s} ${t == null} ${if (t != null) t.s else 0} $t ${t is S}"
fun <T> several(t: T): String where T : Named, T : S { var x = 0; for (i in t) x += i; t.q = 4; t.q += 1
  return "${t.name()} ${t.p} ${t.q} ${t + 1} ${t[2]} ${t.d()} ${t.d(4)} $x ${3 in t} ${t > 3} ${t(5)} ${t.ext()} ${t.s} ${t.length}" }
fun <T> severalI(t: T): String where T : I, T : Named { var x = 0; for (i in t) x += i; t.q = 4; t.q += 1
  return "${t.name()} ${t.p} ${t.q} ${t + 1} ${t[2]} ${t.d()} ${t.d(4)} $x ${3 in t} ${t > 3} ${t(5)} ${t.ext()} ${t.i}" }
fun <T : S> T.receiver(): String = name() + p + length + d() + other(2) + s + this
fun <T : I> T.receiverI(): String = name() + p + d() + other(2) + i + this
fun <T : I?> nullable(t: T): String = "${t?.name()} ${t?.i} ${t == null} $t ${t.hashCode()}"
fun <T : S?> nullableS(t: T): String = "${t?.name()} ${t?.s} ${t == null} $t ${t is S}"
fun main() { println(several(S("a"))); println(severalI(I(1))); println(S("r").receiver() + I(3).receiverI()); println(nullable(I(1)) + nullable(null)); println(nullableS(S("a")) + nullableS(null)); println(both(S("a"))); println(bothI(I(1))); println(nul(S("a"))); println(nul(null)); println(nulI(I(1))); println(nulI(null)); println(one(S("o"))); println(S("r").recv() + I(3).recvI()); println(nb(I(1)) + nb(null)); println(nbS(S("a")) + nbS(null)) }
