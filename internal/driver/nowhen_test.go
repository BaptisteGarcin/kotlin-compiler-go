package driver

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestNoWhenBranchMessage checks Kotlin 2.5's NoWhenBranchMatchedExceptionWithMessage
// (KT-86518): an exhaustive when without else that no branch matches, as
// one compiled against an older sealed hierarchy does, calls the standard
// library's throwNoWhenBranchMatchedException with the subject, boxed,
// which names it in the exception's message.
func TestNoWhenBranchMessage(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	const v1 = `sealed interface S
class K : S
enum class E { A }
`
	const v2 = `sealed interface S
class K : S
class K2 : S { override fun toString() = "K2" }
enum class E { A, B }
`
	const app = `fun sealedExpr(s: S): String = when (s) { is K -> "K" }
fun sealedStmt(s: S) { when (s) { is K -> println("K") } }
fun nullable(s: S?): String = when (s) { is K -> "K"; null -> "null" }
fun enumExpr(e: E): String = when (e) { E.A -> "A" }
fun bound(s: S): String = when (val x = s) { is K -> x.toString() }
`
	const main = `fun attempt(name: String, f: () -> Any?) {
    try {
        f()
        println("$name: no exception")
    } catch (e: NoWhenBranchMatchedException) {
        println("$name: ${e.message}")
    }
}

fun main() {
    attempt("sealedExpr") { sealedExpr(K2()) }
    attempt("sealedStmt") { sealedStmt(K2()) }
    attempt("nullable") { nullable(K2()) }
    attempt("enumExpr") { enumExpr(E.B) }
    attempt("bound") { bound(K2()) }
}
`
	const want = `sealedExpr: No branch matched for subject: K2
sealedStmt: No branch matched for subject: K2
nullable: No branch matched for subject: K2
enumExpr: No branch matched for subject: B
bound: No branch matched for subject: K2
`
	dir := t.TempDir()
	// The app is compiled against v1 of S and E and runs with v2, which
	// has a K2 and a B its whens don't cover.
	out1, out2 := filepath.Join(dir, "v1"), filepath.Join(dir, "app")
	out3, out4 := filepath.Join(dir, "v2"), filepath.Join(dir, "main")
	compileSource(t, dir, "v1", map[string]string{"s.kt": v1}, out1, lib)
	compileSource(t, dir, "app", map[string]string{"app.kt": app}, out2, lib, out1)
	compileSource(t, dir, "v2", map[string]string{"s.kt": v2}, out3, lib)
	compileSource(t, dir, "main", map[string]string{"main.kt": main}, out4, lib, out3, out2)
	data, err := os.ReadFile(filepath.Join(out2, "AppKt.class"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("throwNoWhenBranchMatchedException")) {
		t.Error("AppKt doesn't call throwNoWhenBranchMatchedException")
	}
	cp := strings.Join([]string{out4, out3, out2, lib}, string(os.PathListSeparator))
	cmd := exec.Command(java, "-XX:-UsePerfData", "-Xverify:all", "-cp", cp, "MainKt")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("java: %v\n%s", err, stderr.String())
	}
	if got := stdout.String(); got != want {
		t.Errorf("output mismatch\n%s", diff(want, got))
	}
}

// TestTypeOfRecursiveBoundTerminates is a regression test: typeOf of a
// type with a type parameter whose bound is recursive, reached through
// reified type parameters of inline functions, which the checker doesn't
// see, recursed without end in the code generator.
func TestTypeOfRecursiveBoundTerminates(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	const src = `import kotlin.reflect.typeOf

inline fun <reified T> bar() { baz<T>() }
inline fun <reified T> baz() { typeOf<Set<T>>() }

fun <T : Comparable<T>> foo() {
    bar<List<T>>()
    baz<List<T>>()
}

fun <T : Comparable<U>, U : Comparable<T>> mutual() = typeOf<Pair<T, U>>()
`
	dir := t.TempDir()
	done := make(chan struct{})
	go func() {
		defer close(done)
		compileSource(t, dir, "src", map[string]string{"main.kt": src}, filepath.Join(dir, "out"), lib)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Minute):
		t.Fatal("compile didn't finish in 2 minutes")
	}
}

// compileSource writes files into dir/sub and compiles them to out
// against cp.
func compileSource(t *testing.T, dir, sub string, files map[string]string, out string, cp ...string) {
	t.Helper()
	src := filepath.Join(dir, "src-"+sub)
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Error(err)
		return
	}
	var srcs []string
	for name, text := range files {
		p := filepath.Join(src, name)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Error(err)
			return
		}
		srcs = append(srcs, p)
	}
	if err := Compile(srcs, Options{OutDir: out, ClassPath: cp, Jobs: runtime.NumCPU()}); err != nil {
		t.Errorf("compile %s: %v", sub, err)
	}
}
