package driver

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// The destructuring declarations of Kotlin 2.5 (LanguageFeature
// NameBasedDestructuring): in square brackets, val [a, b] = e and [val a,
// var b] = e, which call componentN(), and the full form, (val a, var b =
// p) = e, which reads properties by name, in statements, for loops and
// lambdas' parameters. nameBasedDestructuringOut is what kotlinc
// 2.5.0 compiled nameBasedDestructuringSrc to print.

const nameBasedDestructuringSrc = `data class Person(val name: String, var age: Int)

class Box<T>(val item: T) {
    val size: Int get() = 1
}

class Lazy {
    val computed: String by lazy { "lazy" }
    var counter = 0
    val next: Int get() = ++counter
}

open class Base(val id: Int)
class Derived(id: Int, val extra: String) : Base(id)

val Person.initial: Char get() = name[0]

inline fun person(name: String) = Person(name, 42)

fun describe(b: Base): String {
    if (b is Derived) {
        (val extra) = b
        return "derived $extra"
    }
    return "base"
}

fun main() {
    val p = Person("Ann", 30)

    (val age, val name) = p
    println("$name $age")

    (var years = age, val who = name, val first = initial) = p
    years += 1
    println("$who $years $first")

    (val item: String) = Box("boxed")
    println(item)

    (val size, val i = item) = Box(7)
    println(size + i)

    val l = Lazy()
    (val computed, val _ = next, val n = next) = l
    println("$computed $n ${l.counter}")

    val [a, b] = p
    println("$a $b")

    var [c, d] = person("Bob")
    d += 1
    println("$c $d")

    [val e, var f: Int] = p
    f *= 2
    println("$e $f")

    val [_, onlyAge] = p
    println(onlyAge)

    val people = listOf(Person("Cy", 1), Person("Di", 2))
    for ((val name, val age) in people) print("$name=$age ")
    println()
    for ((val index, val who = value) in people.withIndex()) print("$index:${who.name} ")
    println()
    for ([x, y] in people) print("$x$y ")
    println()
    for ([val x, val y] in people) print("$y$x ")
    println()

    println(people.map { (val age) -> age * 10 })
    println(people.map { (val n = name, val age) -> "$n$age" })
    println(people.map { [nm, ag] -> "$ag$nm" })
    println(people.map { [val nm] -> nm.lowercase() })
    println(people.mapIndexed { i, (val name) -> "$i$name" })

    println(describe(Derived(1, "x")) + " " + describe(Base(2)))

    val m = mapOf("k" to 1)
    for ((val key, val value) in m) println("$key->$value")
}
`

const nameBasedDestructuringOut = `Ann 30
Ann 31 A
boxed
8
lazy 2 2
Ann 30
Bob 43
Ann 60
30
Cy=1 Di=2 
0:Cy 1:Di 
Cy1 Di2 
1Cy 2Di 
[10, 20]
[Cy1, Di2]
[1Cy, 2Di]
[cy, di]
[0Cy, 1Di]
derived x base
k->1
`

// TestNameBasedDestructuring compiles and runs nameBasedDestructuringSrc
// with both frontends.
func TestNameBasedDestructuring(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	src := filepath.Join(t.TempDir(), "nbd.kt")
	if err := os.WriteFile(src, []byte(nameBasedDestructuringSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	// kc's parser parses the forms itself, rather than leaving them to
	// psi's.
	if _, errs := syntax.ParseAll(src, nameBasedDestructuringSrc); len(errs) > 0 {
		t.Errorf("kc's parser: %v", errs[0])
	}
	for _, fe := range []string{"syntax", "psi"} {
		t.Run(fe, func(t *testing.T) {
			out := t.TempDir()
			opts := Options{Frontend: fe, OutDir: out, Jobs: 1, ClassPath: []string{lib}}
			if err := Compile([]string{src}, opts); err != nil {
				t.Fatalf("compile: %v", err)
			}
			checkLines(t, out)
			cmd := exec.Command(java, "-XX:-UsePerfData", "-Xverify:all", "-cp", out+string(os.PathListSeparator)+lib, "NbdKt")
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("java: %v\n%s", err, stderr.String())
			}
			if got := stdout.String(); got != nameBasedDestructuringOut {
				t.Errorf("output mismatch\n%s", diff(nameBasedDestructuringOut, got))
			}
		})
	}
}

// diagnosticsOf compiles src with opts and returns its errors as
// "line:col NAME", sorted.
func diagnosticsOf(t *testing.T, src string, opts Options) []string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.kt")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	opts.OutDir = t.TempDir()
	err := Compile([]string{path}, opts)
	var errs []error
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		errs = j.Unwrap()
	} else if err != nil {
		errs = []error{err}
	}
	var got []string
	for _, e := range errs {
		var se *syntax.Error
		if !errors.As(e, &se) {
			t.Fatalf("not a diagnostic: %v", e)
		}
		got = append(got, fmt.Sprintf("%d:%d %s", se.Pos.Line, se.Pos.Col, se.Name))
	}
	slices.Sort(got)
	return got
}

// nameBasedDestructuringErrorsSrc has errors in the forms of
// nameBasedDestructuringSrc. Unlike kotlinc, kc reports the mismatched
// type of an entry that doesn't rename a property, (val first: Int), at
// its name, not at its type (17:17). The short form's renaming,
// val (a = first), is an experimental feature, off by default (see
// TestShortFormWarnings and testdata/run/stdlibNameBasedShortForm.kt).
const nameBasedDestructuringErrorsSrc = `data class D(val first: String, val second: Int) {
    fun fn() = 1
}

class N(val first: String) {
    private val priv = 1
}

fun f(d: D, n: N, nd: D?, ds: List<D>) {
    (val b, var second) = d
    (val c = third) = n
    (val fn) = d
    (val priv) = n
    (val first2 = first) = nd
    (val _) = d
    (val x: Int = first) = d
    (val first: Int) = d
    [val y, var z] = d
    var [y2, z2] = d
    second = 3
    b = ""
    y = ""
    for ([val i, val j] in ds) {}
    for ((val first3, val nope) in ds) {}
    ds.forEach { [k] -> }
    ds.forEach { (val k2 = first, val nope2) -> }
    val (a = first) = d
    public (val first4) = d
    if (true) { (val first5) }
}
`

// nameBasedDestructuringErrors are the errors of
// nameBasedDestructuringErrorsSrc as kotlinc 2.5.0 reports them, but
// for the one above.
var nameBasedDestructuringErrors = []string{
	"10:10 UNRESOLVED_REFERENCE", "11:14 UNRESOLVED_REFERENCE", "12:10 UNRESOLVED_REFERENCE", "13:10 INVISIBLE_REFERENCE",
	"14:19 UNSAFE_CALL", "15:10 NAME_BASED_DESTRUCTURING_UNDERSCORE_WITHOUT_RENAMING", "16:19 INITIALIZER_TYPE_MISMATCH", "17:10 INITIALIZER_TYPE_MISMATCH",
	"21:5 VAL_REASSIGNMENT", "22:5 VAL_REASSIGNMENT", "24:15 UNRESOLVED_REFERENCE", "24:27 UNRESOLVED_REFERENCE",
	"26:39 UNRESOLVED_REFERENCE", "27:12 UNSUPPORTED_FEATURE", "28:5 WRONG_MODIFIER_TARGET", "28:17 UNRESOLVED_REFERENCE",
	"29:17 INITIALIZER_REQUIRED_FOR_DESTRUCTURING_DECLARATION", "29:22 UNRESOLVED_REFERENCE",
}

// TestNameBasedDestructuringErrors checks the errors of
// nameBasedDestructuringErrorsSrc with both frontends.
func TestNameBasedDestructuringErrors(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	want := slices.Clone(nameBasedDestructuringErrors)
	slices.Sort(want)
	for _, fe := range []string{"syntax", "psi"} {
		t.Run(fe, func(t *testing.T) {
			opts := Options{Frontend: fe, Jobs: 1, ClassPath: []string{lib}}
			got := diagnosticsOf(t, nameBasedDestructuringErrorsSrc, opts)
			if !slices.Equal(got, want) {
				t.Errorf("got errors\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

// TestLambdaDestructuringEntries checks, with both frontends, that the
// annotations of a lambda's destructured entries are checked as those of
// local variables, and that a later entry of a name is the one a
// reference resolves to, as in kotlinc.
func TestLambdaDestructuringEntries(t *testing.T) {
	const src = `@Target(AnnotationTarget.VALUE_PARAMETER)
annotation class Ann
data class A(val x: Int, val y: String)
fun foo(block: (A) -> Unit) {}
fun takeString(s: String) {}
fun bar() {
    foo { [a, @Ann b] -> }
    foo { [c, c] -> takeString(c) }
}
`
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	want := []string{"7:15 WRONG_ANNOTATION_TARGET", "8:12 REDECLARATION", "8:15 REDECLARATION"}
	for _, fe := range []string{"syntax", "psi"} {
		t.Run(fe, func(t *testing.T) {
			got := diagnosticsOf(t, src, Options{Frontend: fe, Jobs: 1, ClassPath: []string{lib}})
			if !slices.Equal(got, want) {
				t.Errorf("got errors\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

// TestComponentProperty checks that a destructuring declaration whose
// componentN is a property, of a type with an invoke operator, is an
// error at each entry, as kotlinc reports it, in square brackets and, at
// the declaration, in parentheses.
func TestComponentProperty(t *testing.T) {
	const src = `class I
operator fun I.invoke(): E = E()
class E
val E.component1: I get() = I()
val E.component2: I get() = I()
fun f(e: E) {
    val [x, y] = e
    val (x2, y2) = e
}
`
	want := []string{
		"7:10 NOT_FUNCTION_AS_OPERATOR", "7:13 NOT_FUNCTION_AS_OPERATOR",
		"8:5 NOT_FUNCTION_AS_OPERATOR", "8:5 NOT_FUNCTION_AS_OPERATOR",
	}
	for _, fe := range []string{"syntax", "psi"} {
		t.Run(fe, func(t *testing.T) {
			got := diagnosticsOf(t, src, Options{Frontend: fe, Jobs: 1})
			if !slices.Equal(got, want) {
				t.Errorf("got errors\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

// shortFormWarningsSrc has destructuring declarations in the short form,
// val (a, b) = e, whose meaning name-based destructuring would change.
const shortFormWarningsSrc = `data class D(val first: String, val second: Int) {
    operator fun component3() = 3
}

class N(val first: String) {
    operator fun component1() = first
}

fun f(d: D, n: N, m: Map.Entry<String, Int>, ds: List<D>) {
    val (first, second) = d
    val (second2, first2) = d
    val (_, s) = d
    val (a, b, c) = d
    val (x) = n
    val (key, value) = m
    val (value2) = m
    for ((first, nope) in ds) {}
    ds.forEach { (f, second) -> }
    val [p, q] = d
    println("$first $second $second2 $first2 $s $a $b $c $x $key $value $value2 $p $q")
}
`

// TestShortFormWarnings checks the warnings of shortFormWarningsSrc with
// -Xname-based-destructuring=name-mismatch, at the lines and columns
// kotlinc 2.5.0 reports them, and that there are none by default.
func TestShortFormWarnings(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	want := []string{
		"11:10 DESTRUCTURING_SHORT_FORM_NAME_MISMATCH", "11:19 DESTRUCTURING_SHORT_FORM_NAME_MISMATCH",
		"12:10 DESTRUCTURING_SHORT_FORM_UNDERSCORE", "12:13 DESTRUCTURING_SHORT_FORM_NAME_MISMATCH",
		"13:10 DESTRUCTURING_SHORT_FORM_NAME_MISMATCH", "13:13 DESTRUCTURING_SHORT_FORM_NAME_MISMATCH",
		"13:16 DESTRUCTURING_SHORT_FORM_OF_NON_DATA_CLASS", "14:10 DESTRUCTURING_SHORT_FORM_OF_NON_DATA_CLASS",
		"16:10 DESTRUCTURING_SHORT_FORM_NAME_MISMATCH", "17:18 DESTRUCTURING_SHORT_FORM_NAME_MISMATCH",
		"18:19 DESTRUCTURING_SHORT_FORM_NAME_MISMATCH",
	}
	path := filepath.Join(t.TempDir(), "test.kt")
	if err := os.WriteFile(path, []byte(shortFormWarningsSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	var lang langfeat.Args
	lang.NameBasedDestructuringMode("name-mismatch")
	for _, features := range []langfeat.Set{lang.Set(), 0} {
		for _, fe := range []string{"syntax", "psi"} {
			opts := Options{Frontend: fe, Jobs: 1, ClassPath: []string{lib}, OutDir: t.TempDir(), Features: features}
			ws, err := CompileWarnings([]string{path}, opts)
			if err != nil {
				t.Fatalf("%s: %v", fe, err)
			}
			var got []string
			for _, w := range ws {
				if strings.HasPrefix(w.Name, "DESTRUCTURING_SHORT_FORM_") {
					got = append(got, fmt.Sprintf("%d:%d %s", w.Pos.Line, w.Pos.Col, w.Name))
				}
			}
			slices.Sort(got)
			exp := want
			if features == 0 {
				exp = nil
			}
			if !slices.Equal(got, exp) {
				t.Errorf("%s, %v: got warnings\n%s\nwant\n%s", fe, features.Flags(), strings.Join(got, "\n"), strings.Join(exp, "\n"))
			}
		}
	}
}
