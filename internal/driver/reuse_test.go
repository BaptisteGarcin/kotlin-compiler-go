package driver

import (
	"bytes"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/lower"
	"github.com/barteo/kotlin-compiler-go/psi"
)

// reuseModule is a module of source files, by name, for the tests of
// compiles that reuse the last one.
type reuseModule struct {
	t   *testing.T
	dir string
	cp  []string
	ls  *Libraries
}

// compile writes the sources and compiles them, with m's Libraries or
// alone, and returns the class files, the warnings and errors, and
// whether the compile reused the last one.
func (m *reuseModule) compile(srcs map[string]string, alone bool) (classes map[string][]byte, diags string, reused bool) {
	m.t.Helper()
	var paths []string
	for _, name := range slices.Sorted(maps.Keys(srcs)) {
		p := filepath.Join(m.dir, "src", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			m.t.Fatal(err)
		}
		if old, err := os.ReadFile(p); err != nil || string(old) != srcs[name] {
			if err := os.WriteFile(p, []byte(srcs[name]), 0o644); err != nil {
				m.t.Fatal(err)
			}
		}
		paths = append(paths, p)
	}
	out, err := os.MkdirTemp(m.dir, "out")
	if err != nil {
		m.t.Fatal(err)
	}
	defer os.RemoveAll(out)
	var timing bytes.Buffer
	opts := Options{OutDir: out, Jobs: 2, JavaTypes: true, ClassPath: m.cp, Libraries: m.ls, Timing: &timing}
	if alone {
		opts.Libraries = nil
	}
	warnings, err := CompileWarnings(paths, opts)
	var b strings.Builder
	for _, w := range warnings {
		fmt.Fprintln(&b, w)
	}
	if err != nil {
		fmt.Fprintln(&b, err)
	}
	classes = map[string][]byte{}
	filepath.WalkDir(out, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			data, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(out, p)
			classes[filepath.ToSlash(rel)] = data
		}
		return nil
	})
	return classes, b.String(), strings.Contains(timing.String(), "\nagain ")
}

// same compiles srcs with m's Libraries and alone, reports a difference,
// and returns whether the compile reused the last one.
func (m *reuseModule) same(what string, srcs map[string]string) bool {
	m.t.Helper()
	got, gotDiags, reused := m.compile(srcs, false)
	want, wantDiags, _ := m.compile(srcs, true)
	if gotDiags != wantDiags {
		m.t.Errorf("%s (reused: %t): got diagnostics\n%swant\n%s", what, reused, gotDiags, wantDiags)
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if b, ok := got[name]; !ok {
			m.t.Errorf("%s (reused: %t): no %s", what, reused, name)
		} else if !bytes.Equal(b, want[name]) {
			m.t.Errorf("%s (reused: %t): %s differs", what, reused, name)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			m.t.Errorf("%s (reused: %t): %s is extra", what, reused, name)
		}
	}
	return reused
}

// TestReuse edits a module's files one after another: each compile must
// write and report what one alone does.
func TestReuse(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	dir := t.TempDir()
	classes := filepath.Join(dir, "classes")
	if err := os.Mkdir(classes, 0o755); err != nil {
		t.Fatal(err)
	}
	m := &reuseModule{t: t, dir: dir, cp: []string{lib, classes}, ls: &Libraries{}}
	defer m.ls.Close()
	srcs := map[string]string{
		"a.kt": `package a
open class A(val n: Int) {
    var log = ""
    init { log += "init" }
    constructor() : this(1) { log += "none" }
    open fun f(x: Int): Int { return x + n }
    protected fun hidden() { println(log) }
    val size: Int get() { return log.length }
}
fun top(l: List<Int>) = l.map { it + 1 }
const val C = 40 + 2
`,
		"b.kt": `package b
import a.A
import a.C
import a.top
import i.twice
class B : A(C) {
    override fun f(x: Int): Int { return super.f(x) + twice { top(listOf(x)).size } }
    fun g() = { hidden() }
}
@Deprecated("old") fun old() = 1
fun user() { val unused = 1; old() }
`,
		"i.kt": `package i
inline fun twice(f: () -> Int): Int {
    val a = f()
    return a + f()
}
inline val String.half: Int get() { return length / 2 }
fun plain(): Int { return "abcd".half }
`,
	}
	edit := func(what, file, old, new string, want bool) {
		t.Helper()
		if !strings.Contains(srcs[file], old) {
			t.Fatalf("%s: no %q in %s", what, old, file)
		}
		srcs[file] = strings.Replace(srcs[file], old, new, 1)
		if got := m.same(what, srcs); got != want {
			t.Errorf("%s: reused the last compile: %t, want %t", what, got, want)
		}
	}
	if m.same("first", srcs) {
		t.Error("the first compile reused one")
	}
	if !m.same("unchanged", srcs) {
		t.Error("a compile of the same sources didn't reuse the last one")
	}
	edit("a body", "a.kt", "return x + n", "val y = listOf(x).map { it * 2 }\n        return y.first() + n", true)
	edit("a body whose lines move", "b.kt", "return super.f(x)", "\n\n        return super.f(x)", true)
	edit("an initializer", "a.kt", `log += "init"`, `log += "start"`, true)
	edit("a constructor", "a.kt", `log += "none"`, `log = "no"`, true)
	edit("a getter", "a.kt", "return log.length", "return log.length + 1", true)
	edit("a body with a warning", "a.kt", "println(log)", "val unused = 2; println(log)", true)
	edit("an error", "a.kt", "return log.length + 1", "return log", true)
	edit("the error's fix", "a.kt", "return log }", "return 3 }", true)
	edit("an expression body of the same type", "a.kt", "l.map { it + 1 }", "l.map { it + 2 }", true)
	edit("an expression body of another type", "a.kt", "l.map { it + 2 }", "l.map { it.toString() }", true)
	edit("a constant", "a.kt", "40 + 2", "40 + 3", true)
	edit("an inline function", "i.kt", "return a + f()", "return a - f()", true)
	edit("a body in a file of inline functions", "i.kt", `return "abcd".half`, `return "ab".half`, true)
	edit("an annotation class, which moves inline functions", "i.kt", "package i\n", "package i\nannotation class N(val names: Array<String> = [\"a\"])\n", true)
	edit("an instance of it", "b.kt", "fun user() {", "fun made() = i.N()\nfun user() {", true)
	edit("its default value", "i.kt", `["a"]`, `["b"]`, true)
	edit("a body in its file's other class", "b.kt", "val unused = 1", "val made = i.N(); val unused = 1", true)
	edit("a signature", "b.kt", "fun user()", "fun user(x: Int = 1)", true)
	edit("a body after it", "b.kt", "val unused = 1", "val unused = 2", true)
	edit("a member an override doesn't override any more", "a.kt", "open fun f(x: Int): Int", "open fun f(x: Long): Int", false)
	edit("its fix", "a.kt", "open fun f(x: Long): Int", "open fun f(x: Int): Int", true)
	edit("an import", "b.kt", "import a.top\n", "import a.top\nimport kotlin.math.max\n", true)
	edit("a convention", "a.kt", "fun top(", "operator fun A.plus(o: A) = o\nfun top(", false)

	srcs["c.kt"] = "package c\nfun c() { b.user() }\n"
	if m.same("an added file", srcs) {
		t.Error("a compile of one more file reused the last one")
	}
	delete(srcs, "c.kt")
	m.same("a removed file", srcs)
	if err := os.WriteFile(filepath.Join(classes, "x.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if m.same("a changed class path", srcs) {
		t.Error("a compile with another class path reused the last one")
	}
}

// TestAffected checks which files edits of declarations affect.
func TestAffected(t *testing.T) {
	base := []string{
		"package p\nsealed class S\nclass A : S()\nopen class B(val x: Int) { open fun m() = 1; fun k(): Int = 2 }\n",
		"package p\nfun make(): B = B(1)\nval s: S = A()\n",
		"package p\nfun chain() = make()\n",
		"package p\nfun end() { chain().let { println(it) } }\n",
		"package p\nfun exhaustive() = when (s) { is A -> 1 }\n",
		"package p\nclass C : B(2)\n",
		"package p\nfun c() { C().k() }\n",
		"package p\nimport p.make as other\nfun o() = other()\n",
		"package p\nfun useO() { o() }\n",
		"package p\nfun apart() {}\n",
	}
	for _, tc := range []struct {
		what     string
		file     int
		old, new string
		want     string // the files affected
	}{
		{"a class's header", 0, "B(val x: Int)", "B(val x: Long)", "0 1 2 3 5 6 7 8"},
		{"a member", 0, "fun k(): Int", "fun k(): Long", "0 5 6"},
		{"a member's typed value", 0, "Int = 2", "Int = 3", "0"},
		{"a member's omitted type", 0, "m() = 1", "m() = 2L", "0 5"},
		{"a subclass of a sealed class", 0, "class A : S()", "class A : S()\nclass Z : S()", "0 1 4"},
		{"a function", 1, "fun make(): B", "fun make(): B?", "1 2 3 7 8"},
		{"a function nobody calls", 9, "fun apart()", "fun apart(x: Int)", "9"},
		{"comments", 0, "package p\n", "package p\n// some\n", "0"},
	} {
		srcs := slices.Clone(base)
		if !strings.Contains(srcs[tc.file], tc.old) {
			t.Fatalf("%s: no %q", tc.what, tc.old)
		}
		srcs[tc.file] = strings.Replace(srcs[tc.file], tc.old, tc.new, 1)
		paths := make([]string, len(srcs))
		for i := range paths {
			paths[i] = fmt.Sprintf("f%d.kt", i)
		}
		dirty, _, ok := affected(paths, base, srcs, func() ([]string, error) { return nil, nil }, true, 1)
		var got []string
		for i, d := range dirty {
			if d {
				got = append(got, fmt.Sprint(i))
			}
		}
		if g := strings.Join(got, " "); !ok || g != tc.want {
			t.Errorf("%s: affects %q (%t), want %q", tc.what, g, ok, tc.want)
		}
	}
}

// TestReuseCorpus edits bodies and declarations of each Kotlin file of the tests of
// several files under $KC_REUSE_CORPUS, as kotlinc's box tests, and
// compares the compile that reuses the last one with one alone.
func TestReuseCorpus(t *testing.T) {
	root := os.Getenv("KC_REUSE_CORPUS")
	lib := stdlib()
	if root == "" {
		t.Skip("set KC_REUSE_CORPUS to a directory of kotlinc's tests")
	}
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	marker := regexp.MustCompile(`(?m)^// FILE: *(\S+) *\n`)
	var tests []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".kt") {
			tests = append(tests, p)
		}
		return nil
	})
	// Edits of declarations: the first match of each is replaced.
	declarations := []struct {
		re  *regexp.Regexp
		new string
	}{
		{regexp.MustCompile(`(?m)^((?:import|package|class|open|interface|abstract|fun|val|inline|data|object)\b)`), "\n$1"}, // moves lines
		{regexp.MustCompile(`\bInt\b`), "Long"},
		{regexp.MustCompile(`\bString\b`), "Any"},
		{regexp.MustCompile(`\bfun (\w+)\(`), "fun $1(zz9: Int = 1"},
		{regexp.MustCompile(`\bfun (\w+)\((\w)`), "fun $1(zz9: Int = 1, $2"},
		{regexp.MustCompile(`(= *)(\d+|"\w*")`), "${1}2L"},
		{regexp.MustCompile(`(= *)"\w*"`), `${1}"zz9"`},
		{regexp.MustCompile(`\bval (\w+)`), "var $1"},
		{regexp.MustCompile(`(?m)^(sealed )?(class|interface) (\w+)`), "open class Zz9\n$1$2 $3"},
		{regexp.MustCompile(`\bopen `), ""},
		{regexp.MustCompile(`\bclass (\w+)`), "class $1<Zz9>"},
		{regexp.MustCompile(`(class \w+[^{\n]*\{)`), "$1\nfun zz9() = 1\nval zz8 = 2\n"},
		{regexp.MustCompile(`\binline fun`), "fun"},
		{regexp.MustCompile(`(?m)^fun`), "inline fun"},
	}
	var compiled, edits, reused atomic.Int64
	parallel(len(tests), runtime.GOMAXPROCS(0), func(i int) {
		text, err := os.ReadFile(tests[i])
		at := marker.FindAllSubmatchIndex(text, -1)
		if err != nil || len(at) < 2 || bytes.Contains(text, []byte("// MODULE:")) {
			return
		}
		srcs := map[string]string{}
		for j, m := range at {
			end := len(text)
			if j+1 < len(at) {
				end = at[j+1][0]
			}
			if name := string(text[m[2]:m[3]]); strings.HasSuffix(name, ".kt") || strings.HasSuffix(name, ".java") {
				srcs[name] = string(text[m[1]:end])
			}
		}
		dir, err := os.MkdirTemp("", "kcreuse")
		if err != nil {
			t.Error(err)
			return
		}
		defer os.RemoveAll(dir)
		m := &reuseModule{t: t, dir: dir, cp: []string{lib, filepath.Join(filepath.Dir(lib), "kotlin-test.jar")}, ls: &Libraries{}}
		defer m.ls.Close()
		if classes, _, _ := m.compile(srcs, false); len(classes) == 0 {
			return
		}
		compiled.Add(1)
		for _, name := range slices.Sorted(maps.Keys(srcs)) {
			src := srcs[name]
			if !strings.HasSuffix(name, ".kt") {
				continue
			}
			var bodies []int // the offsets after the bodies' braces
			s := psi.Parse(name, src)
			for id := psi.NodeID(1); int(id) <= s.NodeCount(); id++ {
				if n := s.Node(id); lower.SkippedBody(n) {
					bodies = append(bodies, n.FirstChild().Range().End)
				}
			}
			try := func(what, edited string) {
				srcs[name] = edited
				edits.Add(1)
				if m.same(tests[i]+" "+name+", "+what, srcs) {
					reused.Add(1)
				}
			}
			for k, b := range bodies {
				if k == 0 || k == len(bodies)-1 {
					try("a body", src[:b]+"\nval zz9 = listOf(1).map { it + 1 }\n"+src[b:])
				}
			}
			for _, d := range declarations {
				at := d.re.FindStringSubmatchIndex(src)
				if at == nil {
					continue
				}
				new := string(d.re.ExpandString(nil, d.new, src, at))
				try(fmt.Sprintf("%q to %q", src[at[0]:at[1]], new), src[:at[0]]+new+src[at[1]:])
			}
			srcs[name] = src
		}
	})
	t.Logf("%d of %d tests compile; %d edits, %d reused the last compile", compiled.Load(), len(tests), edits.Load(), reused.Load())
}
