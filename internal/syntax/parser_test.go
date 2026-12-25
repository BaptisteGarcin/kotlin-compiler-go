package syntax

import (
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/types"
)

func TestParseValid(t *testing.T) {
	tests := []struct{ name, src string }{
		{"empty", ""},
		{"fun block", "fun f() { }"},
		{"fun expr", "fun f(x: Int): Int = x * 2"},
		{"brace on next line", "fun f()\n{\n}"},
		{"params trailing comma", "fun f(a: Int, b: String?,) {}"},
		{"top-level props", "val a = 1\nvar b: Long = 2L\nprivate val c = \"x\""},
		{"class", "class P(val x: Int, var y: Double, z: String) {\n init { println(z) }\n fun m() = x\n}"},
		{"class without body", "class E(val v: Int)"},
		{"semicolons", "fun f() { val a = 1; val b = 2; println(a + b) }"},
		{"if else on new line", "fun f(c: Boolean) {\n if (c) println(1)\n else println(2)\n}"},
		{"if expression", "fun f(c: Boolean) = if (c) 1 else 2"},
		{"when subject", "fun f(x: Int) = when (x) {\n 1, 2 -> \"a\"\n in 3..4 -> \"b\"\n !in 0..9 -> \"c\"\n else -> \"d\"\n}"},
		{"definitely non-nullable type", "fun <T> f(x: T & Any, l: List<T & Any>?): (T & Any) -> T = { it }"},
		{"local extension function", "fun f() { fun Int.g() = 1 }"},
		{"local function with expression body and semicolons", "fun f() { fun a() = 1; ; println(a()); fun b() { }; println(b()); fun c() = 2; }\nfun g() = 1; fun h() = 2"},
		{"anonymous function", "fun f() = fun(x: Int) = x"},
		{"labels in backticks", "fun f(p: Int) {\n `yield`@ p\n `a b`@ for (i in 1..2) { break@`a b` }\n}"},
		{"type arguments of a call's result", "val a = f()<String>(1)\nval b = g()<Int>() { }"},
		{"type arguments of a literal", "val a = \"a\"<Int>()\nval b = 1<List<String>>()\nval c = (x)<Int>(1) { }\nval d = \"a\" < \"b\""},
		{"anonymous function on next line", "val f =\n    fun (x: Int): Int { return x }"},
		{"anonymous extension function", "fun f(x: Int) = when (x) {\n 0 -> null\n else -> fun Int.() { }\n}"},
		{"when guard", "fun f(x: Int) = when (x) { 1 if x > 0 -> 1\n else if x < 0 -> 2\n else -> 0 }"},
		{"when no subject", "fun f(x: Int) = when {\n x < 0 -> 1\n else -> 2\n}"},
		{"loops", "fun f() {\n for (i in 0 until 10 step 2) { continue }\n while (true) break\n}"},
		{"ranges", "fun f() { for (i in 10 downTo 1) {}; for (i in 0..<3) {} }"},
		{"safe calls and elvis", "fun f(s: String?) = s?.length ?: -1"},
		{"chain across lines", "fun f(s: String) = s\n  .uppercase()\n  .lowercase()"},
		{"elvis on next line", "fun f(s: String?) = s\n  ?: \"default\""},
		{"logic across lines", "fun f(a: Boolean, b: Boolean) = a\n  && b\n  || !a"},
		{"newlines in parens", "fun f() = g(\n  1,\n  2\n)"},
		{"templates", "fun f(n: Int) = \"n=$n sq=${n * n} esc=\\$n\""},
		{"not null", "fun f(s: String?) = s!!.length"},
		{"postfix inc", "fun f() { var i = 0; i++; i-- }"},
		{"compound assign", "fun f() { var i = 0; i += 1; i -= 1; i *= 2; i /= 2; i %= 2 }"},
		{"return forms", "fun f(x: Int?): Int {\n val y = x ?: return 0\n return y\n}"},
		{"comments", "/* block /* nested */ */ fun f() { // line\n}"},
		{"literals", "val a = 0x1F\nval b = 0b101\nval c = 1_000L\nval d = 1.5e3\nval e = null\nval f = true"},
		{"imports", "import java.util.Random\nimport java.util.*; import java.math.BigInteger as Big\n\nfun f() {}"},
		{"qualified types", "fun f(r: java.util.Random?): java.lang.StringBuilder = java.lang.StringBuilder()"},
		{"generic class", "class Box<out T : Any, in U, V>(val v: T) {\n fun <W : Comparable<W>> m(w: W): Box<T, *, out W>? = null\n}"},
		{"type args", "fun f(m: java.util.HashMap<String, java.util.ArrayList<Int?>>?) {}"},
		{"call type args", "fun f() = g<Int, Box<String>>(1).h<Long>()"},
		{"comparisons", "fun f(a: Int, b: Int) = a < b && b > a"},
		{"function types", "fun f(g: (Int, String?) -> Unit, h: () -> (Int) -> Int, k: ((Int) -> Int)?, n: (x: Int) -> Int) {}"},
		{"function type args", "val m: java.util.HashMap<String, (Int) -> Int>? = null\nfun f() = g<(Int) -> Int>(h)"},
		{"function types with receivers", "fun f(g: String.() -> Unit, h: Int.(String) -> Int, k: (String.() -> Unit)?, m: List<Int>?.(x: Int) -> Unit) {}"},
		{"qualified this", "class A { fun f() = g { this@A.h(this@g) } }"},
		{"lambdas", "val a = { }\nval b = { x: Int, y -> x + y }\nval c = { -> 1 }\nval d = {\n  it\n}\nval e = { _, x -> x }"},
		{"trailing lambdas", "fun f() {\n g { it }\n h(1) { x -> x }\n o.m { }\n k<Int> { 1 }(2)\n}"},
		{"labeled trailing lambda after type arguments", "fun f() = k<Int> sc@{ return@sc 1 }"},
		{"labeled return", "fun f() = g { if (it) return@g 1\n return@g\n}"},
		{"labeled loops", "fun f() {\n outer@ for (i in 0..1) { inner@ while (true) { break@outer; continue@inner } }\n l@ do { continue@l } while (false)\n}"},
		{"labeled lambdas", "fun f() {\n xs.forEach lit@{ return@lit }\n g(1) l@{ }\n val h = l@{ x: Int -> return@l x }\n}"},
		{"delegated properties", "val a by lazy { 1 }\nclass C {\n private var b: Int by\n  d()\n private set\n}\nfun f() { val c: Int by m }"},
		{"object expressions", "fun f() = object { val x = 1 }\nfun g() = h(object : A(1), I {\n override fun m() = 2\n}, 3)\nval r = object\n : Runnable { override fun run() {} }"},
		{"do-while", "fun f() {\n do { val x = 1 } while (x < 1)\n do x++\n while (x < 5)\n}"},
		{"lambda statements", "fun f() = g {\n val x = 1; println(x)\n x\n}"},
		{"conditions before braces", "fun f(a: Int, b: Int) {\n if (a < b) { }\n while (a > b) { }\n when (a) { 1 -> {}; else -> {} }\n}"},
		{"raw strings", "val a = \"\"\"x\n  \"q\" \\n $a ${a + 1}\"\"\"\nval b = \"\"\"\"\"\"\"\""},
		{"strings in templates", "fun f(m: Map<String, Int>) = \"${m[\"a\"]} ${if (m.isEmpty()) \"}\" else \"{\"} ${\"${1}\"}\""},
		{"non-ASCII names", "val π = 3.14\nfun größe(ä: Int) = ä + π"},
		{"negation of is-names", "fun f(s: String) = !s.isEmpty() && !isOk(s)"},
		{"modifier names", "fun f(value: Int, data: Int, open: Int) = value + data + open"},
		{"private constructor", "class A private constructor(val x: Int)\nclass B internal constructor() {}"},
		{"secondary constructors", "class A(val x: Int) {\n constructor(s: String, k: Int = 1) : this(s.length * k) {\n  println(s)\n }\n private constructor() : this(0)\n}\nclass B : E {\n constructor(m: String) : super(m)\n constructor()\n {\n }\n @Inject constructor(x: Int)\n  : this(x.toString())\n}"},
		{"local functions", "fun f(open: Int) {\n fun g(x: Int = 1): Int = x\n fun <T> h(t: T) { println(t) }\n infix fun k(y: Int) = 0\n open + 1\n private fun p() {}\n}"},
		{"class delegation", "class A(b: I, val c: J) : B(), I by b, J by c\nclass C : I by f(1) {\n fun g() {}\n}\nclass D : I by run({ x })"},
		{"identity equality", "fun f(a: Any, b: Any?) = a === b || b !== null"},
		{"callable references", "fun f(x: Any) = listOf(::g, String::length, x::m, this::n, a.b.C::d, Box<*>::get, ::C)"},
		{"class literals", "fun f(x: Any) = listOf(A::class, a.b.C::class.java, Map.Entry<*, *>::class, x::class, this::class.java)"},
		{"annotations", "@file:Suppress(\"X\")\npackage a\n@Deprecated(\"x\", level = DeprecationLevel.HIDDEN)\n@JvmName(\"g\") public fun f(@Ann x: @Ann2 Int): Int {\n  @Suppress(\"UNCHECKED_CAST\")\n  val y = @Ann3 x\n  return y\n}\nclass A @Inject constructor(@param:Named(\"n\") val n: Int) {\n  @Volatile\n  var v = 1\n  @[A B] fun g() {}\n}"},
		{"annotation classes", "annotation class A\n@Target(AnnotationTarget.CLASS) annotation class B(val x: Int, vararg val ys: String)\nclass C { annotation class D }"},
		{"unsigned literals", "val a = 1u + 0xFFu + 1uL + 18446744073709551615u"},
		{"variables assigned later", "fun f(c: Boolean) {\n val x: Int\n var y: String\n if (c) x = 1 else x = 2\n}"},
		{"reified type parameters", "inline fun <reified T : Any, reified U> f(x: Any) = x is T && U::class == T::class"},
		{"inline functions", "inline fun f(noinline g: () -> Unit, crossinline h: () -> Unit) { g(); h() }"},
		{"value classes", "@JvmInline\nvalue class A(val x: Int)\n@kotlin.jvm.JvmInline internal value class B(override val y: String) : I\nfun f(value: Int) = value"},
		{"accessor annotations on their own lines", "class A {\n val a: Int\n  @JvmName(\"n\")\n  get() = 1\n var b = 1\n  @Ann\n  private set\n val c = 2\n  @get:Ann get\n}"},
		{"return types on the next line", "fun f(x: Int)\n : Int = x\nfun <T> g()\n        : List<T> {\n return listOf()\n}\nfun h():\n  Int = 1"},
		{"by on the next line", "object A : I\nby b()\nval x: Int\n by lazy { 1 }"},
		{"bounds on the next line", "class A<E, B\n: C<E>>\nfun <\n T,\n R : Any,\n> f() {}"},
		{"if and parenthesis on different lines", "fun f(c: Boolean) = if\n (c) 1 else 2"},
		{"function type arrow on the next line", "fun f(g: (Int)\n -> Int): (Int, Int)\n  -> Int = h"},
		{"annotated expression bodies", "fun f() =\n @Suppress(\"x\")\n when (x) { else -> 1 }"},
		{"trailing comma in when", "fun f(x: Int) = when (x) {\n 1,\n 2,\n -> 3\n else -> 4\n}"},
		{"lambdas as branch bodies", "fun f(c: Boolean) = if (c) { x -> x } else { y: Int -> y }\nfun g(x: Int) = when (x) {\n 0 -> { a, b -> a }\n else -> { -> 1 }\n}"},
		{"else on the next line in a when branch", "fun f(x: Int?) {\n when (x) {\n  null -> if (c) return\n  else -> g()\n }\n}"},
		{"lambda arrow on the next line", "fun f() = g { x\n -> x }"},
		{"type arguments and lambda on the next line", "fun f() = xs\n .fold<Int, Int>\n { a, b -> a + b }"},
		{"lambda on the next line is trailing", "fun f() {\n g()\n { 1 }\n}"},
		{"callable reference on a nullable type", "val f = String?::plus"},
		{"types of inner classes of generic classes", "fun f(x: Outer<*>.Inner, y: A<Int>.B.C<String>?) = x as Outer<Int>.Inner"},
		{"named function type parameters in type arguments", "val a = ArrayList<(call: Call, id: String) -> Unit>()"},
		{"receiver in parentheses", "fun f(g: (List<*>).() -> Int) {}"},
		{"trailing comma in an index", "fun f() = m[\n 1,\n 2,\n]"},
		{"empty loop body", "fun f() { while (g());\n }"},
		{"annotations on catch parameters and type parameters", "fun <@A T> f() {\n try { } catch (@Suppress(\"x\") e: E) { }\n}"},
		{"annotated primary constructor on the next line", "class A<S>\n@Inject\ninternal constructor(val s: S)"},
		{"typealiases", "typealias A = Int\nprivate typealias F<T> = (T) -> Unit\nactual typealias L = java.util.ArrayList<String>\nclass C {\n typealias N = String\n}"},
		{"setters", "class A {\n var a = 1\n  set(value) { field = value }\n var b = 2\n  private set(v: Int) = g(v)\n var c: Int\n  get() = 1\n  set(x,) {}\n}"},
		{"lateinit and tailrec", "class A { lateinit var a: String }\nlateinit var b: String\nfun f() {\n lateinit var c: String\n tailrec fun g(n: Int): Int = if (n == 0) 0 else g(n - 1)\n}\ntailrec fun h(n: Int) {}"},
		{"local classes", "fun f() {\n class A(val x: Int)\n data class P(val a: Int)\n open class B { fun g() = 1 }\n}"},
		{"expect and actual", "expect fun f(): Int\nactual fun f(): Int = 1\nexpect class A(x: Int) { fun g() }\nactual class A actual constructor(x: Int) {\n actual fun g() {}\n}\nactual class B\n  actual constructor()"},
		{"redundant nullable types", "val a: Int?? = null\nval b: (Int?)? = null\nval c: Int? ? = null\nval d = String ? ? :: length\nfun f(g: (@A C)?.() -> C) {}"},
		{"empty if branches", "fun f(a: Boolean, b: Int) {\n val x = if (a) else b\n if (true) return else return\n}"},
		{"float literals out of range", "val a = 1e999\nval b = 1e-999f\nval c = 3.4e39f"},
		{"labeled declarations", "fun f() {\n L@ val x = 1\n M@ fun g() { return@M }\n}"},
		{"annotated reified type parameters", "inline fun <reified @A T, @B reified U> f() {}"},
		{"annotation arguments before a declaration", "@A (1) typealias T = Int\n@B (\"x\") fun f() {}"},
		{"trailing commas in lambda and catch parameters", "val g = { x: Int, -> x }\nfun f() {\n try { } catch (e: Exception,) { }\n}"},
		// As in kotlinc, declarations need no separator but after a
		// property.
		{"declarations on one line", "class A { fun a() {} fun b() {} }\nclass A2 { fun a() {} val x = 1 }\nfun a() {} fun b() {}\n" +
			"class A3 { fun a() = 1 fun b() {} }\nclass B fun f() {}\ntypealias T = Int fun g() {}\n" +
			"class A4 { init {} class B {} object O {} fun f() {} }\nclass A5(val x: Int) { constructor() : this(1) {} fun f() {} }\n" +
			"interface I { fun a() fun b() }\nenum class E { X, Y; fun a() {} fun b() {} }\nval o = object { fun a() {} fun b() {} }"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, errs := Parse("t.kt", tt.src); len(errs) > 0 {
				t.Fatalf("unexpected error: %v", errs[0])
			}
		})
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct{ src, pos, msg string }{
		{"fun f() { 1 + }", "1:15", "expected expression"},
		{"fun f(\n  x\n) {}", "2:4", "a type annotation is required on a value parameter"},
		{"fun f(x, y: Int) {}", "1:8", "a type annotation is required on a value parameter"},
		{"fun f() { val a = 1 val b = 2 }", "1:21", "expected newline or ';'"},
		{"val c = 'a", "1:9", "unterminated character literal"},
		{"val s = \"\"\"abc", "1:9", "unterminated string literal"},
		{"fun f(g: (Int, Int)) {}", "1:20", "expected '->'"},
		{"val x: Box<Int = 1", "1:16", "expected '>'"},
		{"fun f() {}\nimport a.B", "2:1", "imports must come before declarations"},
		{"import a.*.b", "1:11", "expected newline or ';'"},
		{"import a.B as", "1:14", "expected identifier"},
		{"fun ((@receiver:A Int) -> Unit).f() {}", "1:7", "this annotation is not applicable to target 'type usage' and use-site target '@receiver'"},
		{"val s = \"abc", "1:9", "unterminated string literal"},
		{"fun f() { try { } }", "1:11", "'try' must have at least one 'catch' or 'finally' block"},
		{"fun <T> f() where U : Any {}", "1:19", "'U' does not refer to a type parameter of this declaration"},
		{"context(Int) fun f() = 1", "1:9", "context parameters must be named"},
		{"context() fun f() = 1", "1:9", "expected a context parameter"},
		{"fun f(g: context() () -> Unit) {}", "1:18", "expected a context parameter type"},
		{"context(_: Any?) package p", "1:1", "context parameters are unsupported in this position"},
		{"class C {\n  context(a: A)\n}", "2:3", "expected a declaration after the context parameters"},
		{"context(a: A)", "1:1", "expected a declaration after the context parameters"},
		{"fun f() { fun a() = 1; println(a()) }", "1:24", "Unexpected tokens (use ';' to separate expressions on the same line)"},
		{"fun f() {\n  fun a() = 1\n  ; println(a())\n}", "3:5", "Unexpected tokens (use ';' to separate expressions on the same line)"},
		{"fun f() { run { fun a() = 1; println(a()) } }", "1:30", "Unexpected tokens (use ';' to separate expressions on the same line)"},
		{"fun f() { println(1);; }", "1:21", "expected newline or ';', found ';;'"},
		{"val x = 1;;", "1:10", "expected newline or ';', found ';;'"},
		{"class A3 { val x = 1 fun b() {} }", "1:22", "expected newline or ';'"},
		{"class A { val x: Int get() { return 1 } fun b() {} }", "1:41", "expected newline or ';'"},
		{"val y by lazy { 1 } fun f() {}", "1:21", "expected newline or ';'"},
		{"fun f() { fun g() {} val x = 1 }", "1:22", "expected newline or ';'"},
		{"fun f() { val l = { fun g() {} val x = 1 } }", "1:32", "expected newline or ';'"},
		{"class C { fun a() = 1 2 }", "1:23", "expected member declaration"},
		// Modifiers before an anonymous function only at a statement's
		// start, as kotlinc's grammar: elsewhere suspend is a name
		// (diagnostics/suspendAnonymousFunction.kt).
		{"fun f() { take(suspend fun() {}) }", "1:16", "expecting ','"},
		{"val t = tailrec fun() {}", "1:9", "expecting ','"},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			_, errs := Parse("t.kt", tt.src)
			if len(errs) == 0 {
				t.Fatal("expected an error")
			}
			e := errs[0]
			if e.Pos.String() != tt.pos || !strings.Contains(e.Msg, tt.msg) {
				t.Errorf("got %s: %s, want %s: %s", e.Pos, e.Msg, tt.pos, tt.msg)
			}
		})
	}
}

// TestLaterErrors checks errors the parser reports and parses on after.
func TestLaterErrors(t *testing.T) {
	tests := []struct{ src, pos, msg string }{
		{"fun f() { val x }", "1:15", "this variable must either have an explicit type or be initialized"},
		{"fun f() { enum class E { A } }", "1:16", "local enum classes are not allowed"},
		{"interface I<in in T>", "1:16", "repeated 'in'"},
		{"interface I<in out T>", "1:13", "modifier 'in' is incompatible with 'out'"},
		{"enum class E { public A }", "1:16", "modifier 'public' is not applicable to 'enum entry'"},
		{"class C { constructor(val x: Int) }", "1:23", "'val' on secondary constructor parameter is not allowed"},
		{"fun f(var x: Int) {}", "1:7", "'var' on function parameter is not allowed"},
		{"val f: suspend (() -> Unit)? = null", "1:8", "modifier 'suspend' is not applicable to 'nullable type'"},
		{"val c = ''", "1:9", "empty character literal"},
		{"val c = '\\q'", "1:9", "illegal escape"},
		{"val c = '\U0001F600'", "1:9", "too many characters in a character literal"},
		{"vararg fun f() {}", "1:1", "modifier 'vararg' is only allowed on parameters"},
		{"class C { public init {} }", "1:11", "modifier 'public' is not applicable to 'initializer'"},
		{"val x by d\n get() = 1", "2:2", "delegated property cannot have accessors with non-default implementations"},
		{"val x = 1\n set", "2:2", "a 'val'-property cannot have a setter"},
		{"class A private (x: Int)", "1:9", "use the 'constructor' keyword"},
		{"class A<_>", "1:9", "are reserved in Kotlin"},
		{"class _", "1:7", "are reserved in Kotlin"},
		{"fun f() { for (val i in r) {} }", "1:16", "'val' on loop parameter is not allowed"},
		{"fun f() { for (var [a, b] in r) {} }", "1:16", "'var' on loop parameter is not allowed"},
		{"fun __() {}", "1:5", "are reserved in Kotlin"},
		{"val Int._: String get() = \"\"", "1:9", "are reserved in Kotlin"},
		{"typealias __ = Int", "1:11", "are reserved in Kotlin"},
		{"import a.B as ___", "1:15", "are reserved in Kotlin"},
		{"class A(val _: Int)", "1:13", "are reserved in Kotlin"},
		{"fun f() { val __ = 1 }", "1:15", "are reserved in Kotlin"},
		{"val f = { __: Int -> }", "1:11", "are reserved in Kotlin"},
		{"val f = fun(__: Int) {}", "1:13", "are reserved in Kotlin"},
		{"fun f() { val [a, __] = p }", "1:19", "are reserved in Kotlin"},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			f, errs := Parse("t.kt", tt.src)
			if len(errs) > 0 {
				t.Fatalf("unexpected error: %v", errs[0])
			}
			if len(f.Errors) == 0 {
				t.Fatal("expected an error")
			}
			if e := f.Errors[0]; e.Pos.String() != tt.pos || !strings.Contains(e.Msg, tt.msg) {
				t.Errorf("got %s: %s, want %s: %s", e.Pos, e.Msg, tt.pos, tt.msg)
			}
		})
	}
}

// TestParseKeepsLaterErrors checks that a parse that stops returns the
// error it stopped at first, then those it went on after before it.
func TestParseKeepsLaterErrors(t *testing.T) {
	_, errs := Parse("t.kt", "val a = 1l\nfun f() { 1 + }")
	var got []string
	for _, e := range errs {
		got = append(got, e.Pos.String()+" "+e.Msg)
	}
	want := []string{"2:15 expected expression, found '}'", "1:9 use 'L' instead of 'l'"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestReservedAnnotationName(t *testing.T) {
	f, errs := Parse("t.kt", "@__(\"\") class C\n@`__` class D")
	if len(errs) > 0 {
		t.Fatalf("unexpected error: %v", errs[0])
	}
	if len(f.Errors) != 1 || f.Errors[0].Pos.String() != "1:2" || !strings.Contains(f.Errors[0].Msg, "only in back-ticks") {
		t.Fatalf("got %v, want one underscore-usage error at 1:2", f.Errors)
	}
}

func TestTokens(t *testing.T) {
	toks, errs := Tokenize("t.kt", "a as? B; !is; !isOk; x === y !== z; A::f; @Ann; loop@ for; return@f; return@`f g`; this@A; 'c'; 1f; 2uL; is as")
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	var kinds []string
	for _, tk := range toks {
		if tk.Kind == SEMI {
			continue
		}
		kinds = append(kinds, tk.Kind.String()+"("+tk.Text+")")
	}
	got := strings.Join(kinds, " ")
	want := "identifier(a) as?(as?) identifier(B) !is(!is) !(!) identifier(isOk) identifier(x) ===(===) identifier(y) !==(!==) identifier(z) " +
		"identifier(A) ::(::) identifier(f) @(@) identifier(Ann) label(loop) for(for) return(return@f) return(return@f g) this(this@A) " +
		"character literal('c') float literal(1f) unsigned literal(2uL) is(is) as(as) end of file()"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestRawString(t *testing.T) {
	toks, errs := Tokenize("t.kt", "\"\"\"a\n\\n$x${y}\"\"\"\"")
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	var parts []string
	for _, p := range toks[0].Parts {
		if p.IsExpr {
			parts = append(parts, "{"+p.Src+"}")
		} else {
			parts = append(parts, p.Lit)
		}
	}
	if got, want := strings.Join(parts, "|"), "a\n\\n|{x}|{y}|\""; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if toks[1].Kind != EOF {
		t.Errorf("got %s after the string, want end of file", toks[1].Kind)
	}
}

func TestMultiDollarString(t *testing.T) {
	tests := []struct{ src, want string }{
		{"\"$x $`a b` $$y $ $\"", "{x}| |{`a b`}| $|{y}| $ $"},
		{`$"$x"`, "{x}"},
		{`$$"$x $$x $$$x ${y} $${y} $$"`, "$x |{x}| $|{x}| ${y} |{y}| $$"},
		{`$$$$"$$$x$$$$x"`, "$$$x|{x}"},
		{`$$"""a $$b ${"$c"}"""`, `a |{b}| ${"$c"}`},
		{`"${$$"$$a"}"`, `{$$"$$a"}`},
	}
	for _, tt := range tests {
		toks, errs := Tokenize("t.kt", tt.src)
		if len(errs) > 0 {
			t.Errorf("%s: %v", tt.src, errs[0])
			continue
		}
		var parts []string
		for _, p := range toks[0].Parts {
			if p.IsExpr {
				parts = append(parts, "{"+p.Src+"}")
			} else {
				parts = append(parts, p.Lit)
			}
		}
		if got := strings.Join(parts, "|"); got != tt.want || toks[1].Kind != EOF {
			t.Errorf("%s: got %q then %s, want %q", tt.src, got, toks[1].Kind, tt.want)
		}
		// The token keeps its prefix and its source after it.
		prefix := len(tt.src) - len(strings.TrimLeft(tt.src, "$"))
		if tok := toks[0]; tok.Prefix != prefix || tok.Text != tt.src[prefix:] {
			t.Errorf("%s: prefix %d, text %q; want %d, %q", tt.src, tok.Prefix, tok.Text, prefix, tt.src[prefix:])
		}
	}
}

func TestNewlinesSuppressedInParens(t *testing.T) {
	toks, _ := Tokenize("t.kt", "f(\n1\n)\n{\nx\n}")
	var kinds []string
	for _, tk := range toks {
		kinds = append(kinds, tk.Kind.String())
	}
	got := strings.Join(kinds, " ")
	want := "identifier ( integer literal ) newline { newline identifier newline } end of file"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestImports(t *testing.T) {
	f, errs := Parse("t.kt", "import java.util.Random\nimport java.util.*\nimport java.math.BigInteger as Big")
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	want := []Import{
		{Path: "java.util.Random"},
		{Path: "java.util", Star: true},
		{Path: "java.math.BigInteger", Alias: "Big"},
	}
	if len(f.Imports) != len(want) {
		t.Fatalf("got %d imports, want %d", len(f.Imports), len(want))
	}
	for i, w := range want {
		g := *f.Imports[i]
		g.P, g.PathP = Pos{}, Pos{}
		if g != w {
			t.Errorf("import %d: got %+v, want %+v", i, g, w)
		}
	}
}

func TestFacadeName(t *testing.T) {
	for in, want := range map[string]string{
		"a/fizzBuzz.kt": "FizzBuzzKt",
		"Main.kt":       "MainKt",
		"my-file.kt":    "My_fileKt",
		"-Ext.kt":       "_ExtKt",
		"1st.kt":        "_1stKt",
		"_x.kt":         "_xKt",
	} {
		if got := FacadeName(in); got != want {
			t.Errorf("FacadeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGenericSyntax(t *testing.T) {
	f, errs := Parse("t.kt", "fun <T : Any> f(b: Box<out T, *>?) {\n g<Int>(1)\n a < b > (c)\n a < b\n}")
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	fd := f.Decls[0].(*FunDecl)
	if len(fd.TypeParams) != 1 || fd.TypeParams[0].Name != "T" || len(fd.TypeParams[0].Bounds) != 1 || fd.TypeParams[0].Bounds[0].Name != "Any" {
		t.Errorf("type parameters: %+v", fd.TypeParams)
	}
	pt := fd.Params[0].Type
	if !pt.Nullable || len(pt.Args) != 2 || pt.Args[0].Variance != types.Out || pt.Args[0].Type.Name != "T" || pt.Args[1].Variance != types.Star {
		t.Errorf("parameter type: %+v", pt)
	}
	stmts := fd.Body.Stmts
	if c, ok := stmts[0].(*ExprStmt).X.(*Call); !ok || len(c.TypeArgs) != 1 || c.TypeArgs[0].Type.Name != "Int" {
		t.Errorf("g<Int>(1) is not a call with type arguments")
	}
	// As in Kotlin, a < b > (c) is a call with a type argument.
	if c, ok := stmts[1].(*ExprStmt).X.(*Call); !ok || len(c.TypeArgs) != 1 {
		t.Errorf("a < b > (c) is not a call")
	}
	if b, ok := stmts[2].(*ExprStmt).X.(*Binary); !ok || b.Op != LT {
		t.Errorf("a < b is not a comparison")
	}
}

// A type argument _ is one the call infers; `_` names a class.
func TestUnderscoreTypeArgs(t *testing.T) {
	f, errs := Parse("t.kt", "fun f() {\n g<_, `_`, List<_>>()\n}")
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	c, ok := f.Decls[0].(*FunDecl).Body.Stmts[0].(*ExprStmt).X.(*Call)
	if !ok || len(c.TypeArgs) != 3 {
		t.Fatalf("g<_, `_`, List<_>>() is not a call with three type arguments")
	}
	if a := c.TypeArgs[0]; !a.Underscore || a.Type == nil || a.Type.Name != "_" {
		t.Errorf("_: %+v", a)
	}
	if a := c.TypeArgs[1]; a.Underscore || a.Type.Name != "_" {
		t.Errorf("`_`: %+v", a)
	}
	if a := c.TypeArgs[2]; a.Underscore || !a.Type.Args[0].Underscore {
		t.Errorf("List<_>: %+v", a)
	}
}

func TestParseAllRecovers(t *testing.T) {
	src := `@file:JvmName("X")
package a.b

import a.C

val (a, b) = 1 to 2

fun ok() = 1

class K {
  fun f() = x as String
  fun g() = 2
  companion object {
    fun h() {
      try { } finally { }
    }
  }
  val n: Int
    get() = 1
}

interface I {
  fun f()
}

fun ok2() {
  println("${ "}" }")
}
`
	f, errs := ParseAll("t.kt", src)
	var got []string
	for _, e := range errs {
		got = append(got, e.Pos.String()+" "+e.Msg)
	}
	want := []string{"6:5 Destructuring declarations are only allowed for local variables/values"}
	if strings.Join(got, ", ") != strings.Join(want, ", ") {
		t.Errorf("got  %s\nwant %s", strings.Join(got, ", "), strings.Join(want, ", "))
	}
	var names []string
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *FunDecl:
			names = append(names, d.Name)
		case *ClassDecl:
			names = append(names, d.Name)
			for _, m := range d.Members {
				if fd, ok := m.(*FunDecl); ok {
					names = append(names, d.Name+"."+fd.Name)
				}
			}
		}
	}
	if got, want := strings.Join(names, " "), "ok K K.f K.g I I.f ok2"; got != want {
		t.Errorf("parsed declarations: got %s, want %s", got, want)
	}
}

// TestMisplacedContexts checks the errors that parsing goes on after:
// context parameters where Kotlin doesn't allow them, and their modifiers
// and default values.
func TestMisplacedContexts(t *testing.T) {
	src := "context(c: A) class C context(c: A) constructor() {\n" +
		"  context(c: A)\n  constructor(x: Int)\n" +
		"  context(c: A) typealias T = Int\n" +
		"  context(c: A) init {}\n" +
		"}\n" +
		"enum class E {\n  context(c: A)\n  X\n}\n" +
		"val p: Int\n  context(c: A)\n  get() = 1\n" +
		"context(vararg a: A, b: B = b0) fun f() {}\n" +
		"context(private _: A) fun h() {}\n" +
		"context(noinline @Ann a: () -> Unit) fun g() {}\n"
	f, errs := Parse("t.kt", src)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	var got []string
	for _, e := range f.Errors {
		got = append(got, e.Pos.String()+" "+e.Msg)
	}
	want := []string{
		"1:1 context parameters on classes are unsupported",
		"1:23 context parameters on primary constructors are unsupported",
		"2:3 context parameters on constructors are unsupported",
		"4:3 context parameters on type aliases are unsupported",
		"5:3 context parameters on initializers are unsupported",
		"8:3 context parameters on enum entries are unsupported",
		"12:3 context parameters on property accessors are unsupported",
		"14:9 modifier 'vararg' is not applicable to 'context parameter'",
		"14:22 context parameters cannot have default values",
		"15:9 modifier 'private' is not applicable to 'context parameter'",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	g := f.Decls[len(f.Decls)-1].(*FunDecl)
	if p := g.Contexts[0]; !p.Noinline || len(p.Annotations) != 1 {
		t.Errorf("context parameter of g: noinline %v, %d annotations", p.Noinline, len(p.Annotations))
	}
}

func TestClassHeaderOnSeveralLines(t *testing.T) {
	f, errs := Parse("t.kt", "class A\nprivate constructor(val x: Int)\nclass B\nfun f() {}\nclass C\n(val y: Int) {\n}")
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	a, b, c := f.Decls[0].(*ClassDecl), f.Decls[1].(*ClassDecl), f.Decls[3].(*ClassDecl)
	if len(a.CtorParams) != 1 || len(b.CtorParams) != 0 || len(c.CtorParams) != 1 {
		t.Errorf("constructor parameters: A %d, B %d, C %d", len(a.CtorParams), len(b.CtorParams), len(c.CtorParams))
	}
	f, errs = Parse("t.kt", "class A(val x: Int)\n  : B(x),\n    I")
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	if a := f.Decls[0].(*ClassDecl); len(a.Supers) != 2 || a.Supers[0].Call == nil || a.Supers[1].Call != nil {
		t.Errorf("supertypes on the next lines: %+v", a.Supers)
	}
}

func TestPackage(t *testing.T) {
	f, errs := Parse("dir/util.kt", "@file:JvmName(\"Utils\")\n\npackage com.example.util\n\nimport a.B\nfun f() {}")
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	if f.Package != "com.example.util" || f.Facade != "com/example/util/Utils" || len(f.Imports) != 1 {
		t.Errorf("package %q, facade %q, %d imports", f.Package, f.Facade, len(f.Imports))
	}
	f, _ = Parse("main.kt", "package a\nfun main() {}")
	if f.Facade != "a/MainKt" {
		t.Errorf("facade %q, want a/MainKt", f.Facade)
	}
}

func TestInheritanceSyntax(t *testing.T) {
	src := `interface Shape : Named, Comparable<Shape> {
  val area: Double
  val label: String get() = "shape"
  fun scale(k: Double): Shape
  fun describe(): String { return label }
}
abstract class Base<T>(val x: T) : java.lang.Object(), Shape {
  abstract fun f(): Int
  open val y: Int = 1
  override final fun scale(k: Double): Shape = this
  var count = 0
    private set
}
open class Sub : Base<Int>(1) {
  override fun f() = super.f() + super<Shape>.hashCode()
  override val area: Double
    get() {
      return 1.0
    }
}`
	f, errs := Parse("t.kt", src)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	shape, base, sub := f.Decls[0].(*ClassDecl), f.Decls[1].(*ClassDecl), f.Decls[2].(*ClassDecl)
	if !shape.Interface || len(shape.Supers) != 2 || shape.Supers[1].Type.Args == nil {
		t.Errorf("interface: %+v", shape)
	}
	if fd := shape.Members[2].(*FunDecl); fd.Body != nil || fd.ExprBody != nil {
		t.Errorf("abstract function has a body")
	}
	if pd := shape.Members[1].(*PropDecl); pd.Getter == nil || pd.Getter.ExprBody == nil || pd.Init != nil {
		t.Errorf("getter: %+v", pd)
	}
	if !base.Abstract || base.Supers[0].Call == nil || base.Supers[0].Type.Name != "java.lang.Object" {
		t.Errorf("abstract class: %+v", base)
	}
	if fd := base.Members[2].(*FunDecl); !fd.Override || !fd.Final {
		t.Errorf("override final: %+v", fd.Modifiers)
	}
	if !sub.Open || sub.Supers[0].Call == nil || len(sub.Supers[0].Call.TypeArgs) != 1 {
		t.Errorf("open class: %+v", sub)
	}
	if pd := sub.Members[1].(*PropDecl); !pd.Override || pd.Getter == nil || pd.Getter.Body == nil {
		t.Errorf("override with getter: %+v", pd)
	}
}

func TestTypeChecks(t *testing.T) {
	f, errs := Parse("t.kt", `fun f(x: Any) {
  val a = x is String && x !is Int
  val b = -x as Int * 2
  val c = x
    as? String ?: ""
  when (val y = g(x)) {
    is String, !is Int -> 1
    null -> 2
    else -> 3
  }
}`)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	stmts := f.Decls[0].(*FunDecl).Body.Stmts
	and := stmts[0].(*VarStmt).Init.(*Binary)
	if is, ok := and.X.(*Is); !ok || is.Not || is.Ref.Name != "String" {
		t.Errorf("x is String: %#v", and.X)
	}
	if is, ok := and.Y.(*Is); !ok || !is.Not {
		t.Errorf("x !is Int: %#v", and.Y)
	}
	// as binds tighter than *, and looser than unary minus.
	mul := stmts[1].(*VarStmt).Init.(*Binary)
	if as, ok := mul.X.(*As); !ok || as.Safe {
		t.Errorf("-x as Int * 2: %#v", mul.X)
	} else if _, ok := as.X.(*Unary); !ok {
		t.Errorf("-x as Int: %#v", as.X)
	}
	elvis := stmts[2].(*VarStmt).Init.(*Binary)
	if as, ok := elvis.X.(*As); !ok || !as.Safe {
		t.Errorf("x as? String: %#v", elvis.X)
	}
	w := stmts[3].(*ExprStmt).X.(*When)
	if w.SubjVar != "y" || w.Subject == nil {
		t.Errorf("subject variable: %q", w.SubjVar)
	}
	if c := w.Branches[0].Conds; len(c) != 2 || !c[0].Is || !c[1].NotIs || c[1].Type.Name != "Int" {
		t.Errorf("is conditions: %+v", c)
	}
}

func TestTry(t *testing.T) {
	f, errs := Parse("t.kt", `fun f(): Int {
  val x = try {
    g()
  }
  catch (e: IllegalStateException) { 1 }
  catch (e: Exception) {
    throw RuntimeException("wrapped", e)
  } finally {
    done()
  }
  try { h() } finally { }
  return x ?: throw IllegalArgumentException()
}`)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	stmts := f.Decls[0].(*FunDecl).Body.Stmts
	x := stmts[0].(*VarStmt).Init.(*Try)
	if len(x.Catches) != 2 || x.Catches[1].Type.Name != "Exception" || x.Finally == nil {
		t.Errorf("try: %+v", x)
	}
	if th, ok := x.Catches[1].Body.Stmts[0].(*ExprStmt).X.(*Jump); !ok || th.Kind != THROW {
		t.Errorf("throw in catch: %+v", x.Catches[1].Body.Stmts[0])
	}
	if y := stmts[1].(*ExprStmt).X.(*Try); len(y.Catches) != 0 || y.Finally == nil {
		t.Errorf("try-finally: %+v", y)
	}
}

// A typealias in a block is a statement of its own, with its
// modifiers and annotations: the checker reports it without
// LocalTypeAliases.
func TestLocalTypeAlias(t *testing.T) {
	f, errs := Parse("t.kt", `fun <T> f() {
  typealias L = List<T>
  @A private typealias M<K> = Map<K, T>
  val x: L = listOf()
}`)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	stmts := f.Decls[0].(*FunDecl).Body.Stmts
	l, ok := stmts[0].(*LocalTypeAlias)
	if !ok || l.Decl.Name != "L" || l.Decl.Type.Name != "List" {
		t.Fatalf("typealias L: %#v", stmts[0])
	}
	m, ok := stmts[1].(*LocalTypeAlias)
	if !ok || m.Decl.Name != "M" || len(m.Decl.TypeParams) != 1 || m.Decl.Visibility != Private || len(m.Decl.Annotations) != 1 {
		t.Fatalf("typealias M: %#v", stmts[1])
	}
	if StmtPos(m) != m.Decl.P {
		t.Errorf("position %v, want %v", StmtPos(m), m.Decl.P)
	}
	if _, ok := stmts[2].(*VarStmt); !ok {
		t.Errorf("after the typealiases: %#v", stmts[2])
	}
}

func TestObjects(t *testing.T) {
	f, errs := Parse("t.kt", `object O : I {
  const val k = 1
}
class A {
  companion object {
    fun make() = A()
  }
  companion object Named
  class B
  interface C
  object D
}`)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	o, a := f.Decls[0].(*ClassDecl), f.Decls[1].(*ClassDecl)
	if !o.Object || o.Name != "O" || len(o.Supers) != 1 {
		t.Errorf("object: %+v", o)
	}
	var names []string
	for _, m := range a.Members {
		if cd, ok := m.(*ClassDecl); ok {
			n := cd.Name
			if cd.Companion {
				n = "companion " + n
			}
			names = append(names, n)
		}
	}
	if got := strings.Join(names, ", "); got != "companion Companion, companion Named, B, C, D" {
		t.Errorf("nested: %s", got)
	}
}

func TestDefaultsAndNamedArgs(t *testing.T) {
	f, errs := Parse("t.kt", "class P(val x: Int = 1, val y: Int = x + 1)\nfun f(a: Int, b: String = \"b\") = g(a, c = 2, d =\n 3) { it }")
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	p, fd := f.Decls[0].(*ClassDecl), f.Decls[1].(*FunDecl)
	if p.CtorParams[0].Default == nil || p.CtorParams[1].Default == nil || fd.Params[0].Default != nil || fd.Params[1].Default == nil {
		t.Errorf("defaults: %+v %+v", p.CtorParams, fd.Params)
	}
	c := fd.ExprBody.(*Call)
	if len(c.Args) != 4 || c.Name(0) != "" || c.Name(1) != "c" || c.Name(2) != "d" || c.Name(3) != "" {
		t.Errorf("names: %q", c.Names)
	}
}

func TestVarargAndSpread(t *testing.T) {
	f, errs := Parse("t.kt", "class A(vararg val xs: Int)\nfun f(a: Int, vararg b: String?) = g(1, *a, 2, c = *d)")
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	a, fd := f.Decls[0].(*ClassDecl), f.Decls[1].(*FunDecl)
	if !a.CtorParams[0].Param.Vararg || !a.CtorParams[0].IsProp || fd.Params[0].Vararg || !fd.Params[1].Vararg || !fd.Params[1].Type.Nullable {
		t.Errorf("vararg: %+v %+v", a.CtorParams[0], fd.Params)
	}
	c := fd.ExprBody.(*Call)
	_, s1 := c.Args[1].(*Spread)
	_, s3 := c.Args[3].(*Spread)
	if len(c.Args) != 4 || !s1 || !s3 || c.Name(3) != "c" {
		t.Errorf("spread: %+v", c.Args)
	}
	if _, ok := c.Args[1].(*Spread).X.(*Ident); !ok {
		t.Errorf("spread operand: %T", c.Args[1].(*Spread).X)
	}
}

func TestCharAndFloatLiterals(t *testing.T) {
	f, errs := Parse("t.kt", `val xs = listOf('a', '\n', '\'', '\\', '\u0041', 'é', 1f, 2.5F, 1_0.0f, 1e3f)`)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	args := f.Decls[0].(*PropDecl).Init.(*Call).Args
	for i, want := range []rune{'a', '\n', '\'', '\\', 'A', 'é'} {
		if c, ok := args[i].(*CharLit); !ok || c.Val != want {
			t.Errorf("arg %d: %#v, want %q", i, args[i], want)
		}
	}
	for i, want := range []float32{1, 2.5, 10, 1000} {
		if fl, ok := args[6+i].(*FloatLit); !ok || fl.Val != want {
			t.Errorf("arg %d: %#v, want %v", 6+i, args[6+i], want)
		}
	}
}

func TestDestructuring(t *testing.T) {
	f, errs := Parse("t.kt", "fun f() {\n val (a, _, c: Int) = g()\n for ((k, v) in m) { }\n}\ndata class P(val x: Int)\ndata object O")
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	stmts := f.Decls[0].(*FunDecl).Body.Stmts
	if d := stmts[0].(*Destructure); strings.Join(d.Names, ",") != "a,_,c" || d.Init == nil {
		t.Errorf("destructure: %+v", d)
	}
	if fr := stmts[1].(*For); strings.Join(fr.Names, ",") != "k,v" || fr.Var != "" {
		t.Errorf("for: %+v", fr)
	}
	if !f.Decls[1].(*ClassDecl).Data || !f.Decls[2].(*ClassDecl).Data || !f.Decls[2].(*ClassDecl).Object {
		t.Errorf("data class and object")
	}
}

func TestDestructuredLambdaParams(t *testing.T) {
	lambda := func(src string) *Lambda {
		t.Helper()
		f, errs := Parse("t.kt", "val f = "+src)
		if len(errs) > 0 {
			t.Fatal(errs[0])
		}
		return f.Decls[0].(*PropDecl).Init.(*Lambda)
	}
	params := func(l *Lambda) string {
		var ps []string
		for _, p := range l.Params {
			s := p.Name
			if p.Names != nil {
				s = "(" + strings.Join(p.Names, ",") + ")"
			}
			if p.Type != nil {
				s += ":" + p.Type.Name
			}
			ps = append(ps, s)
		}
		return strings.Join(ps, " ")
	}
	for src, want := range map[string]string{
		"{ (k, v) -> k }":                 "(k,v)",
		"{ (_, v) -> v }":                 "(_,v)",
		"{ i, (a, b) -> a }":              "i (a,b)",
		"{ (a, b), c -> a }":              "(a,b) c",
		"{ (a, b): Pair<Int, Int> -> a }": "(a,b):Pair",
		"{ (a)\n -> a }":                  "(a)",
		"{ (type, init) -> init }":        "(type,init)",
	} {
		if l := lambda(src); !l.Arrow || params(l) != want {
			t.Errorf("%q: params %q, want %q", src, params(l), want)
		}
	}
	// A body that starts with a parenthesized expression has no parameters.
	for _, src := range []string{"{ (1 + 2) * 3 }", "{ (x) }", "{ (a)(b) }"} {
		if l := lambda(src); l.Arrow || len(l.Params) != 0 || len(l.Body.Stmts) != 1 {
			t.Errorf("%q: arrow %v, %d params, %d statements", src, l.Arrow, len(l.Params), len(l.Body.Stmts))
		}
	}
}

// Annotations on lambdas: Compose's are recorded, also on a trailing
// lambda, before its label.
func TestLambdaAnnotations(t *testing.T) {
	for src, want := range map[string][2]bool{
		"val f = @Composable { }":                              {true, false},
		"val f = @DontMemoize { }":                             {false, true},
		"val f = @Suppress(\"x\") @DontMemoize { }":            {false, true},
		"fun f() { @androidx.compose.runtime.Composable { } }": {true, false},
		"val f = g @DontMemoize { }":                           {false, true},
		"val f = g(1) @Composable @DontMemoize l@{ }":          {true, true},
		"val f = a.g @DontMemoize { }":                         {false, true},
	} {
		f, errs := Parse("t.kt", src)
		if len(errs) > 0 {
			t.Errorf("%q: %v", src, errs[0])
			continue
		}
		var root any
		switch d := f.Decls[0].(type) {
		case *PropDecl:
			root = d.Init
		case *FunDecl:
			root = d.Body
		}
		var l *Lambda
		Inspect(root, func(n any) bool {
			if x, ok := n.(*Lambda); ok && l == nil {
				l = x
			}
			return true
		})
		if l == nil || [2]bool{l.Annotated, l.DontMemoize} != want {
			t.Errorf("%q: lambda %+v, want @Composable %v, @DontMemoize %v", src, l, want[0], want[1])
		}
	}
}

func TestEnums(t *testing.T) {
	f, errs := Parse("t.kt", `enum class Color(val rgb: Int) {
  @Deprecated("x") RED(0xff0000),
  GREEN(0x00ff00), BLUE(0x0000ff),
  ;
  fun hex() = rgb
}
enum class Dir { UP, DOWN }
enum class Empty { ; val x = 1 }
sealed interface Shape`)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	color, dir, empty := f.Decls[0].(*ClassDecl), f.Decls[1].(*ClassDecl), f.Decls[2].(*ClassDecl)
	if !color.Enum || len(color.Entries) != 3 || len(color.Entries[1].Call.Args) != 1 || len(color.Members) != 1 {
		t.Errorf("Color: %d entries, %d members", len(color.Entries), len(color.Members))
	}
	if len(dir.Entries) != 2 || dir.Entries[1].Name != "DOWN" || len(empty.Entries) != 0 || len(empty.Members) != 1 {
		t.Errorf("Dir, Empty: %+v %+v", dir.Entries, empty.Members)
	}
	if !f.Decls[3].(*ClassDecl).Sealed {
		t.Errorf("sealed interface")
	}
}

// TestReceiverType checks how a function type with a receiver is parsed.
func TestReceiverType(t *testing.T) {
	f, errs := Parse("t.kt", "fun f(g: List<Int>?.(Int) -> String, h: (A.() -> B)?) {}")
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	ps := f.Decls[0].(*FunDecl).Params
	g := ps[0].Type
	if g.Recv == nil || g.Recv.Name != "List" || !g.Recv.Nullable || len(g.Params) != 1 || g.Ret.Name != "String" {
		t.Errorf("g: %+v", g)
	}
	h := ps[1].Type
	if h.Recv == nil || h.Recv.Name != "A" || !h.Nullable || len(h.Params) != 0 || h.Ret.Name != "B" {
		t.Errorf("h: %+v", h)
	}
}

func TestExtensionDecls(t *testing.T) {
	tests := []struct {
		src, name, recv string
		nullable        bool
	}{
		{"fun String.f() {}", "f", "String", false},
		{"fun <T> List<T>.second(): T = this[1]", "second", "List", false},
		{"fun String?.orEmpty2() = this ?: \"\"", "orEmpty2", "String", true},
		{"fun java.lang.StringBuilder.f() = this", "f", "java.lang.StringBuilder", false},
		{"fun Map<String, List<Int>>?.f(x: Int) = x", "f", "Map", true},
		{"infix fun Int.pow(e: Int): Int = e", "pow", "Int", false},
		{"operator fun Vec.plus(o: Vec) = o", "plus", "Vec", false},
		{"fun (() -> Unit).twice() { this(); this() }", "twice", "", false},
		{"fun ((Int) -> Int)?.f() = 1", "f", "", true},
		{"fun Outer.Nested.f() = 1", "f", "Outer.Nested", false},
		{"fun <T> T.f() {}", "f", "T", false},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			f, errs := Parse("t.kt", tt.src)
			if len(errs) > 0 {
				t.Fatal(errs[0])
			}
			d := f.Decls[0].(*FunDecl)
			if d.Name != tt.name || d.Recv == nil || d.Recv.Name != tt.recv || d.Recv.Nullable != tt.nullable {
				t.Errorf("got name %q receiver %+v", d.Name, d.Recv)
			}
		})
	}

	props := []struct {
		src, name, recv string
		tparams         int
	}{
		{"val String.lastChar: Char get() = this[length - 1]", "lastChar", "String", 0},
		{"val String.lastChar: Char\n  get() = this[length - 1]", "lastChar", "String", 0},
		{"val String.n get() = 1", "n", "String", 0},
		{"val <T> List<T>.penultimate: T get() = this[size - 2]", "penultimate", "List", 1},
		{"val Int?.orZero = 1", "orZero", "Int", 0},
	}
	for _, tt := range props {
		t.Run(tt.src, func(t *testing.T) {
			f, errs := Parse("t.kt", tt.src)
			if len(errs) > 0 {
				t.Fatal(errs[0])
			}
			d := f.Decls[0].(*PropDecl)
			if d.Name != tt.name || d.Recv == nil || d.Recv.Name != tt.recv || len(d.TypeParams) != tt.tparams {
				t.Errorf("got name %q receiver %+v, %d type parameters", d.Name, d.Recv, len(d.TypeParams))
			}
		})
	}

	// Not extensions: the receiver scan must leave these alone.
	plain := []string{
		"fun f(x: Int) = x",
		"fun <T : Comparable<T>> max(a: T, b: T) = a",
		"val x: Map<String, Int>? = null",
		"val x = a < b",
		"var x = 1\n  get() = 2",
		"class A { val x get() = 1 }",
	}
	for _, src := range plain {
		f, errs := Parse("t.kt", src)
		if len(errs) > 0 {
			t.Errorf("%s: %v", src, errs[0])
			continue
		}
		switch d := f.Decls[0].(type) {
		case *FunDecl:
			if d.Recv != nil {
				t.Errorf("%s: unexpected receiver %+v", src, d.Recv)
			}
		case *PropDecl:
			if d.Recv != nil {
				t.Errorf("%s: unexpected receiver %+v", src, d.Recv)
			}
		}
	}
}

func TestOperatorInfixModifiers(t *testing.T) {
	f, errs := Parse("t.kt", "class V { operator fun plus(o: V) = o\n infix fun to(o: V) = o }\noperator fun V.minus(o: V) = o")
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	ms := f.Decls[0].(*ClassDecl).Members
	if d := ms[0].(*FunDecl); !d.Operator || d.Infix {
		t.Errorf("plus: %+v", d.Modifiers)
	}
	if d := ms[1].(*FunDecl); d.Operator || !d.Infix {
		t.Errorf("to: %+v", d.Modifiers)
	}
	if d := f.Decls[1].(*FunDecl); !d.Operator || d.Recv == nil {
		t.Errorf("minus: %+v", d)
	}
	// Soft keywords are still names.
	if _, errs := Parse("t.kt", "fun f(operator: Int, infix: Int) = operator + infix"); len(errs) > 0 {
		t.Error(errs[0])
	}
}

// TestExpects checks that expect declarations are kept apart from the
// program's declarations.
func TestExpects(t *testing.T) {
	f, errs := Parse("t.kt", "expect fun f(): Int\nactual fun f(): Int = 1\nexpect val x: Int\nexpect class A\nfun g() = 1")
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	if len(f.Expects) != 3 || len(f.Decls) != 2 {
		t.Fatalf("got %d expects and %d declarations, want 3 and 2", len(f.Expects), len(f.Decls))
	}
	if d := f.Decls[0].(*FunDecl); !d.Actual {
		t.Errorf("f is not actual")
	}
}

// TestWhereClauses checks that a where clause's bounds are added to the
// declaration's type parameters, after the ones declared with them.
func TestWhereClauses(t *testing.T) {
	src := "fun <T : A, U> f() where T : B,\n  U : C, T : D {}\n" +
		"class K<T>(x: T) : S() where T : A, T : B { }\n" +
		"val <T> T.p: Int\n  where T : A\n  get() = 1"
	f, errs := Parse("t.kt", src)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	names := func(tp *TypeParam) string {
		var out []string
		for _, b := range tp.Bounds {
			out = append(out, b.Name)
		}
		return strings.Join(out, ",")
	}
	fd, cd, pd := f.Decls[0].(*FunDecl), f.Decls[1].(*ClassDecl), f.Decls[2].(*PropDecl)
	for _, c := range []struct {
		tp   *TypeParam
		want string
	}{{fd.TypeParams[0], "A,B,D"}, {fd.TypeParams[1], "C"}, {cd.TypeParams[0], "A,B"}, {pd.TypeParams[0], "A"}} {
		if got := names(c.tp); got != c.want {
			t.Errorf("%s: bounds %s, want %s", c.tp.Name, got, c.want)
		}
	}
	if fd.Body == nil || pd.Getter == nil {
		t.Errorf("lost the body after the where clause")
	}
}

// TestInlineAccessors checks that inline get and inline set are ordinary
// accessors, marked inline.
func TestInlineAccessors(t *testing.T) {
	src := "val Int.s: Boolean\n  inline get() = this > 0\n" +
		"var x: Int\n  @A inline get() = 1\n  inline set(v) {}\n" +
		"val y: Int get() = 2"
	f, errs := Parse("t.kt", src)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	s, x, y := f.Decls[0].(*PropDecl), f.Decls[1].(*PropDecl), f.Decls[2].(*PropDecl)
	if !s.InlineGetter || s.Getter == nil || s.Getter.Inline {
		t.Errorf("s: inline getter %v, getter %+v", s.InlineGetter, s.Getter)
	}
	if !x.InlineGetter || !x.InlineSetter || x.Setter == nil {
		t.Errorf("x: inline getter %v, inline setter %v, setter %+v", x.InlineGetter, x.InlineSetter, x.Setter)
	}
	if y.InlineGetter || y.InlineSetter {
		t.Errorf("y is inline")
	}
}

// TestSuspend checks suspend functions and suspend function types.
func TestSuspend(t *testing.T) {
	src := "suspend fun f(g: suspend () -> Unit, h: suspend Int.(String) -> Int, k: (suspend () -> Int)?) {}\n" +
		"class A { override suspend fun m() { suspend fun local() = 1 } }\n" +
		"fun suspend(suspend: Int) = suspend { suspend }"
	f, errs := Parse("t.kt", src)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	d := f.Decls[0].(*FunDecl)
	if !d.Suspend {
		t.Errorf("f is not suspend")
	}
	g, h, k := d.Params[0].Type, d.Params[1].Type, d.Params[2].Type
	if !g.Suspend || g.Ret.Name != "Unit" || len(g.Params) != 0 {
		t.Errorf("g: %+v", g)
	}
	if !h.Suspend || h.Recv == nil || h.Recv.Name != "Int" || len(h.Params) != 1 {
		t.Errorf("h: %+v", h)
	}
	if !k.Suspend || !k.Nullable {
		t.Errorf("k: %+v", k)
	}
	m := f.Decls[1].(*ClassDecl).Members[0].(*FunDecl)
	if !m.Suspend || !m.Override {
		t.Errorf("m: %+v", m.Modifiers)
	}
	local := m.Body.Stmts[0].(*LocalFun).Decl
	if !local.Suspend {
		t.Errorf("local: %+v", local.Modifiers)
	}
	if f.Decls[2].(*FunDecl).Suspend {
		t.Errorf("suspend is a name")
	}
}

func TestContextParameters(t *testing.T) {
	src := "context(a: A, _: B<C>)\n@Ann public inline fun <T> T.f(g: context(A) () -> Unit, h: suspend context(A, B) Int.(String) -> T) {}\n" +
		"fun context(x: Int) = context(x) { }"
	f, errs := Parse("t.kt", src)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	d := f.Decls[0].(*FunDecl)
	if len(d.Contexts) != 2 || d.Contexts[0].Name != "a" || d.Contexts[1].Name != "_" || d.Contexts[1].Type.Name != "B" {
		t.Errorf("contexts: %+v", d.Contexts)
	}
	if !d.Inline || d.Visibility != Public || len(d.Annotations) != 1 || d.Recv == nil {
		t.Errorf("f: %+v", d.Modifiers)
	}
	g, h := d.Params[0].Type, d.Params[1].Type
	if len(g.Contexts) != 1 || g.Contexts[0].Name != "A" || g.Ret == nil || len(g.Params) != 0 {
		t.Errorf("g: %+v", g)
	}
	if !h.Suspend || len(h.Contexts) != 2 || h.Recv == nil || h.Recv.Name != "Int" || len(h.Params) != 1 {
		t.Errorf("h: %+v", h)
	}
	if d := f.Decls[1].(*FunDecl); d.Name != "context" || len(d.Contexts) != 0 {
		t.Errorf("context is a name: %+v", d)
	}

	// Members, properties, local and anonymous functions.
	src = "class C {\n  context(a: A)\n  fun f() = 1\n  context(a: A) var <T> p: T get() = a; set(v) {}\n}\n" +
		"fun g() {\n  context(a: A) fun h() = 1\n  val k = context(a: A) fun (x: Int) = a\n  context(a)\n}"
	f, errs = Parse("t.kt", src)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	c := f.Decls[0].(*ClassDecl)
	if m := c.Members[0].(*FunDecl); len(m.Contexts) != 1 {
		t.Errorf("member: %+v", m.Modifiers)
	}
	if p := c.Members[1].(*PropDecl); len(p.Contexts) != 1 || len(p.TypeParams) != 1 || p.Getter == nil || p.Setter == nil {
		t.Errorf("property: %+v", p)
	}
	body := f.Decls[1].(*FunDecl).Body.Stmts
	if lf, ok := body[0].(*LocalFun); !ok || len(lf.Decl.Contexts) != 1 {
		t.Errorf("local function: %#v", body[0])
	}
	if vs, ok := body[1].(*VarStmt); !ok || len(vs.Init.(*Lambda).AnonCtx) != 1 {
		t.Errorf("anonymous function: %#v", body[1])
	}
	if es, ok := body[2].(*ExprStmt); !ok {
		t.Errorf("context(a) is a call: %#v", body[2])
	} else if _, ok := es.X.(*Call); !ok {
		t.Errorf("context(a) is a call: %#v", es.X)
	}
}

// TestSurveyGaps checks the syntax trees of constructs the parser rejected
// in the wide survey.
func TestSurveyGaps(t *testing.T) {
	src := "class A {\n var size: Int = 0\n  @JvmName(\"count\")\n  get\n  @Ann\n  private set\n}\n" +
		"fun f(x: Outer<Int>.Inner<String>) {\n g()\n { 1 }\n}"
	f, errs := Parse("t.kt", src)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	pd := f.Decls[0].(*ClassDecl).Members[0].(*PropDecl)
	if pd.Find("get", "JvmName") == nil || pd.Find("set", "Ann") == nil || pd.SetterVis != Private {
		t.Errorf("accessor modifiers: %+v, setter %v", pd.Annotations, pd.SetterVis)
	}
	fd := f.Decls[1].(*FunDecl)
	if ty := fd.Params[0].Type; ty.Name != "Outer.Inner" || ty.Outer == nil || ty.Outer.Name != "Outer" || len(ty.Outer.Args) != 1 || len(ty.Args) != 1 {
		t.Errorf("inner class type: %+v", ty)
	}
	if len(fd.Body.Stmts) != 1 {
		t.Fatalf("a lambda on the next line is the call's trailing lambda: %d statements", len(fd.Body.Stmts))
	}
	if c, ok := fd.Body.Stmts[0].(*ExprStmt).X.(*Call); !ok || len(c.Args) != 1 {
		t.Errorf("trailing lambda: %#v", fd.Body.Stmts[0])
	}
}

// TestRecoverAfterReceiver checks that a declaration that fails in its
// receiver type is skipped cleanly: the parser restores the dot it
// borrows, and reports the error once.
func TestRecoverAfterReceiver(t *testing.T) {
	src := "@Deprecated(\"x\")\nfun <T> A<T & Any>.f() {}\nprivate val g =\n fun (x: Int) = x\nfun ok() {}\nclass B {\n var v = 1\n  private set(value) { field = value }\n fun ok2() {}\n}"
	f, errs := ParseAll("t.kt", src)
	var features []string
	for _, e := range errs {
		features = append(features, e.Feature)
	}
	if len(features) != 0 {
		t.Errorf("errors: %v", errs)
	}
	if n := len(f.Decls); n < 2 {
		t.Errorf("declarations after the errors: %d", n)
	}
}

// TestBackingFields checks explicit backing fields: on the property's line
// or the next, with a type, an initializer, or neither, among accessors.
func TestBackingFields(t *testing.T) {
	src := `class A {
    val a: List<Int> field = mutableListOf()
    val b: Number
        field: Int = 1
    val c: Any
        @Volatile internal field: String
    init { c = "" }
    val d: Int
        field = 1
        get() = 2
}
val e: Any field: Int = 1
`
	f, errs := Parse("t.kt", src)
	if len(errs) > 0 {
		t.Fatalf("unexpected error: %v", errs[0])
	}
	cd := f.Decls[0].(*ClassDecl)
	var props []*PropDecl
	for _, m := range cd.Members {
		if pd, ok := m.(*PropDecl); ok {
			props = append(props, pd)
		}
	}
	props = append(props, f.Decls[1].(*PropDecl))
	type want struct {
		typ        string
		init, mods bool
	}
	for i, w := range []want{{"", true, false}, {"Int", true, false}, {"String", false, true}, {"", true, false}, {"Int", true, false}} {
		bf := props[i].BackingField
		if bf == nil {
			t.Fatalf("%s: no backing field", props[i].Name)
		}
		if typ := ""; bf.Type != nil && bf.Type.Name != w.typ || bf.Type == nil && w.typ != typ {
			t.Errorf("%s: field type %+v, want %q", props[i].Name, bf.Type, w.typ)
		}
		if (bf.Init != nil) != w.init || (len(bf.Mods) > 0) != w.mods {
			t.Errorf("%s: field %+v", props[i].Name, bf)
		}
	}
	if props[2].Annotations[0].Target != "field" {
		t.Errorf("annotation target: %q", props[2].Annotations[0].Target)
	}
	if props[3].Getter == nil {
		t.Errorf("getter after the field")
	}
	if props[0].Init != nil || props[0].Type.Name != "List" {
		t.Errorf("property a: %+v", props[0])
	}
}

func TestCharValue(t *testing.T) {
	for _, c := range []struct {
		text string
		r    rune
		msg  string
	}{
		{`'a'`, 'a', ""},
		{`'\n'`, '\n', ""},
		{`'\''`, '\'', ""},
		{`'A'`, 'A', ""},
		{`''`, 0, "empty character literal"},
		{`'\x'`, 0, `illegal escape: \x`},
		{`'\u000z'`, 0, "invalid unicode escape"},
		{`'ab'`, 0, "too many characters in a character literal"},
		// Unterminated at the end of a line, as psi lexes it.
		{`'\'`, 0, `illegal escape: \`},
	} {
		if r, msg := CharValue(c.text); r != c.r || msg != c.msg {
			t.Errorf("CharValue(%s) = %q, %q; want %q, %q", c.text, r, msg, c.r, c.msg)
		}
	}
}

// TestSuspendModifierForms checks that suspend { }, with annotations and
// a label or without, is a lambda with the suspend modifier, and which
// calls are in the form of the modifier, which the checker looks for.
func TestSuspendModifierForms(t *testing.T) {
	stmt := func(t *testing.T, src string) Expr {
		t.Helper()
		f, errs := ParseAll("t.kt", "fun f() {\n"+src+"\n}")
		if len(errs) > 0 {
			t.Fatalf("%s: %v", src, errs[0])
		}
		s, ok := f.Decls[0].(*FunDecl).Body.Stmts[0].(*ExprStmt)
		if !ok {
			t.Fatalf("%s: not an expression statement", src)
		}
		return s.X
	}
	for _, tc := range []struct{ src, label string }{
		{"suspend { }", ""},
		{"suspend @A { }", ""},
		{"suspend l@{ }", "l"},
		{"suspend @A l@ { x: Int -> x }", "l"},
	} {
		l, ok := stmt(t, tc.src).(*Lambda)
		if !ok || !l.SuspendMod || l.Label != tc.label {
			t.Errorf("%s: got %#v, want a suspend lambda labeled %q", tc.src, stmt(t, tc.src), tc.label)
		}
	}
	for _, tc := range []struct {
		src  string
		form bool
	}{
		{"`suspend` { }", true},
		{"a.suspend { }", true},
		{"a suspend { }", true},
		{"a suspend @A { }", true},
		{"a suspend fun() { }", true},
		{"a suspend ({ })", false},
		{"a to ::b", false},
		{"suspend() { }", false},
		{"suspend({ })", false},
		{"a.suspend<Int> { }", false},
	} {
		c, ok := stmt(t, tc.src).(*Call)
		if !ok {
			t.Errorf("%s: got %T, want a call", tc.src, stmt(t, tc.src))
			continue
		}
		if c.ModifierForm != tc.form {
			t.Errorf("%s: ModifierForm = %v, want %v", tc.src, c.ModifierForm, tc.form)
		}
	}
}

// TestFileFlags checks NoLocals and NoIntroducedAt, which let checker
// passes skip files: they must be false whenever the file has a local
// declaration or an @IntroducedAt annotation, string templates included.
func TestFileFlags(t *testing.T) {
	for _, tt := range []struct {
		src                    string
		noLocals, noIntroduced bool
	}{
		{"fun f() = 1", true, true},
		{"fun f() { fun g() {} }", false, true},
		{"fun f() { class C }", false, true},
		{"val x = object {}", false, true},
		{"val s = \"${object {}}\"", false, true},
		{"val s = \"${{ fun g() {} }}\"", false, true},
		{"fun f(@IntroducedAt(\"2\") x: Int = 1) {}", true, false},
		{"val s = \"${{ @IntroducedAt(\"2\") val y = 1 }}\"", true, false},
	} {
		f, errs := Parse("t.kt", tt.src)
		if len(errs) > 0 {
			t.Fatalf("%s: %v", tt.src, errs[0])
		}
		if f.NoLocals != tt.noLocals || f.NoIntroducedAt != tt.noIntroduced {
			t.Errorf("%s: NoLocals %v NoIntroducedAt %v, want %v %v", tt.src, f.NoLocals, f.NoIntroducedAt, tt.noLocals, tt.noIntroduced)
		}
	}
}

// TestLabeledBodies checks that a control structure's body written as a
// labeled brace, while (c) a@ { ... }, is a block, as kotlinc's grammar
// reads it, not a lambda that is never invoked, but for one that starts
// with lambda parameters; and that of several labels on a for loop, which
// K2 doesn't report, the innermost is the loop's.
func TestLabeledBodies(t *testing.T) {
	body := func(t *testing.T, src string) *Block {
		t.Helper()
		f, errs := ParseAll("t.kt", "fun f() {\n"+src+"\n}")
		if len(errs) > 0 || len(f.Errors) > 0 {
			t.Fatalf("%s: %v %v", src, errs, f.Errors)
		}
		switch s := f.Decls[0].(*FunDecl).Body.Stmts[0].(type) {
		case *While:
			return s.Body
		case *For:
			return s.Body
		case *ExprStmt:
			if i, ok := s.X.(*If); ok {
				return i.Then
			}
		}
		t.Fatalf("%s: not a loop or an if", src)
		return nil
	}
	for _, src := range []string{
		"while (c) a@ { g() }",
		"do a@ { g() } while (c)",
		"for (x in xs) a@ { g() }",
		"if (c) a@ { g() } else b@ { h() }",
	} {
		b := body(t, src)
		if len(b.Stmts) != 1 {
			t.Fatalf("%s: got %d statements, want the block's 1", src, len(b.Stmts))
		}
		if s, ok := b.Stmts[0].(*ExprStmt); !ok || isLambda(s.X) {
			t.Errorf("%s: the body is a lambda, want a block", src)
		}
	}
	if s, ok := body(t, "while (c) a@ { x: Int -> g() }").Stmts[0].(*ExprStmt); !ok || !isLambda(s.X) {
		t.Errorf("a labeled brace with lambda parameters: want a lambda")
	}
	f, errs := ParseAll("t.kt", "fun f() {\nl1@ l2@ for (x in xs) { break@l2 }\n}")
	if len(errs) > 0 || len(f.Errors) > 0 {
		t.Fatalf("l1@ l2@ for: %v %v", errs, f.Errors)
	}
	if s, ok := f.Decls[0].(*FunDecl).Body.Stmts[0].(*For); !ok || s.Label != "l2" {
		t.Errorf("l1@ l2@ for: got %#v, want the for loop labeled l2", f.Decls[0].(*FunDecl).Body.Stmts[0])
	}
}

func isLambda(x Expr) bool {
	_, ok := x.(*Lambda)
	return ok
}
