package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSmallPlugins compiles with the sam-with-receiver and assignment
// plugins, whose annotations are on Java and Kotlin classes.
func TestSmallPlugins(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	dir := t.TempDir()
	java := filepath.Join(dir, "Action.java")
	if err := os.WriteFile(java, []byte("package p;\n@Receiver public interface Action<T> { void execute(T t); }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const common = `package p
annotation class Receiver
annotation class Container
@Container interface Base<T>
class Prop(var v: String) : Base<String> {
    fun assign(s: String) { v = s }
    fun assign(n: Int): Int = n
}
class Task(val name: Prop) {
    val own: Prop = Prop("")
    init { own = "a" }
}
fun configure(a: Action<Task>) = a.execute(Task(Prop("")))
`
	for _, tc := range []struct{ what, src, want string }{
		{"both", "fun f() = configure { name = \"b\"; own.v = \"c\" }", ""},
		{"a safe call", "fun f(t: Task?) { t?.name = \"b\" }", ""},
		{"no it", "fun f() = configure { it.name = \"b\" }", "unresolved reference: it"},
		{"a type assign doesn't take", "fun f(t: Task) { t.name = 1.5 }", "no applicable 'assign' function found for '=' overload"},
		{"an assign that returns a value", "fun f(t: Task) { t.name = 1 }", "function 'assign' used for '=' overload must return 'Unit'"},
		{"a local val", "fun f(p: Prop) { val q = p; q = p }", "val cannot be reassigned"},
	} {
		// The declaration of the assign that returns Int is an error itself.
		src := common
		if tc.what != "an assign that returns a value" {
			src = strings.Replace(src, "    fun assign(n: Int): Int = n\n", "", 1)
		}
		p := filepath.Join(dir, "a.kt")
		if err := os.WriteFile(p, []byte(src+tc.src+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		opts := Options{OutDir: filepath.Join(dir, "out"), Jobs: 1, ClassPath: []string{lib}, SamWithReceiver: []string{"p.Receiver"}, Assignment: []string{"p.Container"}}
		_, err := CompileWarnings([]string{p, java}, opts)
		if got := ""; err != nil {
			got = err.Error()
			if tc.want == "" || !strings.Contains(got, tc.want) {
				t.Errorf("%s: %s", tc.what, got)
			}
		} else if tc.want != "" {
			t.Errorf("%s: no error, want %q", tc.what, tc.want)
		}
	}
}
