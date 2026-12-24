package driver

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// TestJavaModules checks the Java module system as kotlinc's command line
// sets it up: a named module's module-info.java, of its Java sources,
// says which modules of its class path and the JDK it reads, and the
// unnamed module reads the modules of -Xmodule-path that -Xadd-modules
// adds. The uses of classes the code's module may not use are
// JAVA_MODULE_DOES_NOT_DEPEND_ON_MODULE, JAVA_MODULE_DOES_NOT_READ_UNNAMED_MODULE
// and JAVA_MODULE_DOES_NOT_EXPORT_PACKAGE, at type references,
// qualifiers and members' names, as kotlinc 2.5.0 reports them; a JDK
// module the named module doesn't read isn't seen.
func TestJavaModules(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	javac, err := exec.LookPath("javac")
	if err != nil {
		t.Skip("javac not found on PATH")
	}
	tmp := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(tmp, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	compileJava := func(out string, args []string, srcs ...string) string {
		out = filepath.Join(tmp, out)
		cmd := exec.Command(javac, append(append([]string{"-d", out}, args...), srcs...)...)
		cmd.Env = append(os.Environ(), "JAVA_TOOL_OPTIONS=", "_JAVA_OPTIONS=")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("javac: %v\n%s", err, b)
		}
		return out
	}
	// The unnamed module's classes, and modules modA, which reads java.sql
	// transitively and doesn't export a.impl, and modB, which reads modA
	// transitively.
	unnamed := compileJava("u", nil, write("u/p1/U.java", "package p1; public class U { public static int f() { return 1; } }\n"))
	modA := compileJava("a", nil,
		write("a/module-info.java", "module modA { exports a; exports a.friend to main; requires transitive java.sql; }\n"),
		write("a/a/A.java", "package a; public class A { public static int g() { return 1; } public static int h; }\n"),
		write("a/a/impl/I.java", "package a.impl; public class I { public static int f() { return 1; } }\n"),
		write("a/a/friend/F.java", "package a.friend; public class F {}\n"))
	modB := compileJava("b", []string{"--module-path", modA},
		write("b/module-info.java", "module modB { requires transitive modA; exports b; }\n"),
		write("b/b/B.java", "package b; public class B {}\n"))

	type diag struct {
		line int
		name string
	}
	compile := func(t *testing.T, opts Options, files map[string]string) ([]diag, error) {
		t.Helper()
		dir := t.TempDir()
		var srcs []string
		for name, text := range files {
			p := filepath.Join(dir, name)
			if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			if strings.HasSuffix(name, ".java") {
				opts.JavaSourceRoots = []string{dir}
			} else {
				srcs = append(srcs, p)
			}
		}
		opts.OutDir, opts.Jobs = t.TempDir(), 1
		err := Compile(srcs, opts)
		var got []diag
		var errs interface{ Unwrap() []error }
		if errors.As(err, &errs) {
			for _, e := range errs.Unwrap() {
				var se *syntax.Error
				if errors.As(e, &se) {
					got = append(got, diag{se.Pos.Line, se.Name})
				}
			}
		}
		slices.SortFunc(got, func(a, b diag) int {
			if a.line != b.line {
				return a.line - b.line
			}
			return strings.Compare(a.name, b.name)
		})
		return got, err
	}
	const (
		notDepend   = "JAVA_MODULE_DOES_NOT_DEPEND_ON_MODULE"
		notUnnamed  = "JAVA_MODULE_DOES_NOT_READ_UNNAMED_MODULE"
		notExported = "JAVA_MODULE_DOES_NOT_EXPORT_PACKAGE"
		unresolved  = "UNRESOLVED_REFERENCE"
	)
	main := `import a.A
import p1.U

fun main() {
    val x: A? = null
    A.g()
    U.f()
    val y: U? = null
    val s: java.sql.Connection? = null
    val l: java.util.logging.Logger? = null
    println(listOf(x, y, s, l, A.h))
}
`
	for _, tc := range []struct {
		name  string
		opts  Options
		files map[string]string
		want  []diag
		err   string // a problem of the module graph
	}{{
		// main reads neither modA nor the unnamed module: a type, a
		// qualifier and a member are each reported, and java.sql, which
		// modA reads, isn't in the graph.
		name:  "named",
		opts:  Options{ClassPath: []string{lib, modA, unnamed}},
		files: map[string]string{"module-info.java": "module main { requires kotlin.stdlib; }\n", "main.kt": main},
		want: []diag{{5, notDepend}, {6, notDepend}, {6, notDepend}, {7, notUnnamed}, {7, notUnnamed}, {8, notUnnamed},
			{9, unresolved}, {10, unresolved}, {11, notDepend}, {11, notDepend}},
	}, {
		// Through modB, main reads modA and java.sql, transitively; it
		// sees what modA exports to it, but not a.impl.
		name: "transitive",
		opts: Options{ClassPath: []string{lib, modA, modB}},
		files: map[string]string{"module-info.java": "module main { requires kotlin.stdlib; requires modB; requires java.logging; }\n", "main.kt": `import a.A
import a.impl.I

fun main() {
    val x: A? = null
    val i: I? = null
    I.f()
    val s: java.sql.Connection? = null
    val f: a.friend.F? = null
    val l: java.util.logging.Logger? = null
    println(listOf(x, i, s, f, l, A.g()))
}
`},
		want: []diag{{6, notExported}, {7, notExported}, {7, notExported}},
	}, {
		// The unnamed module of a module path whose modules aren't added
		// doesn't see them.
		name:  "unnamed not added",
		opts:  Options{ClassPath: []string{lib}, ModulePath: []string{modA}},
		files: map[string]string{"main.kt": "fun main() {\n    val x: a.A? = null\n    println(x)\n}\n"},
		want:  []diag{{2, unresolved}},
	}, {
		// Added, they are read; their unexported packages aren't usable.
		name: "unnamed added",
		opts: Options{ClassPath: []string{lib}, ModulePath: []string{modA}, AddModules: []string{"modA"}},
		files: map[string]string{"main.kt": `fun main() {
    val x: a.A? = null
    a.impl.I.f()
    val s: java.sql.Connection? = null
    val f: a.friend.F? = null
    println(listOf(x, s, f))
}
`},
		want: []diag{{3, notExported}, {3, notExported}, {5, notExported}},
	}, {
		name: "all module path",
		opts: Options{ClassPath: []string{lib}, ModulePath: []string{modB, modA}, AddModules: []string{"ALL-MODULE-PATH"}},
		files: map[string]string{"main.kt": `fun main() {
    val x: a.A? = null
    val i: a.impl.I? = null
    println(listOf(x, i, b.B()))
}
`},
		want: []diag{{3, notExported}},
	}, {
		name:  "missing module",
		opts:  Options{ClassPath: []string{lib, modA}},
		files: map[string]string{"module-info.java": "module main { requires kotlin.stdlib; requires nonexistent.mod; }\n", "main.kt": "fun main() {}\n"},
		err:   "error: module nonexistent.mod cannot be found in the module graph",
	}, {
		name:  "missing stdlib",
		opts:  Options{ClassPath: []string{lib, modA}},
		files: map[string]string{"module-info.java": "module main { requires modA; }\n", "main.kt": "fun main() {}\n"},
		err:   "module-info.java: error: the Kotlin standard library is not found in the module graph",
	}} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := compile(t, tc.opts, tc.files)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("error %v, want %q", err, tc.err)
				}
				return
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got  %v\nwant %v\n%v", got, tc.want, err)
			}
			if len(tc.want) == 0 && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}
