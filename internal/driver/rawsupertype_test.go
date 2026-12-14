package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRawSupertypeInference checks that a Java class whose supertype is
// raw, implements B, gives a call's type variable B's parameter's
// erasure, as K2 reads a raw type: a Kotlin interface's declared bound,
// Any?, and a Java interface's flexible one, Any!.
func TestRawSupertypeInference(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	tmp := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(tmp, name)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	srcs := []string{
		write("J.java", "public class J implements B {\n    public Object foo(Object o) { return o; }\n}\n"),
		write("JB.java", "public interface JB<T> { T foo(T t); }\n"),
		write("JR.java", "public class JR implements JB {\n    public Object foo(Object o) { return o; }\n}\n"),
		write("a.kt", `interface B<T> { fun foo(t: T): T }
class Impl<T> : B<T> { override fun foo(t: T): T = t }
class Two<T>(val b: B<T>, val c: B<T>)
fun <T> g(b: B<T>): T = b.foo(null!!)
fun <T> h(b: JB<T>): T = b.foo(null!!)
fun test() {
    Two(Impl(), J())
    val a: Any? = g(J())
    val b: Any = g(J())
    val c: Any = h(JR())
    val d: String = h(JR())
}
`),
	}
	err := Compile(srcs, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}})
	if err == nil {
		t.Fatal("compiled, want errors")
	}
	msg := err.Error()
	for _, w := range []string{
		"a.kt:9:18: type mismatch: inferred type is Any? but Any was expected",
		"a.kt:11:21: type mismatch: inferred type is Any! but String was expected",
	} {
		if !strings.Contains(msg, w) {
			t.Errorf("errors %q, want %q", msg, w)
		}
	}
	if n := strings.Count(msg, "a.kt:"); n != 2 {
		t.Errorf("errors %q, want 2", msg)
	}
}
