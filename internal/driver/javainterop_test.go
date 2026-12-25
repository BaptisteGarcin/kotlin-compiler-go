package driver

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// interopJava are Java sources as real libraries have them: jSpecify's
// null-marked code, a getter without a setter, generic methods.
var interopJava = map[string]string{
	"org/jspecify/annotations/NullMarked.java": "package org.jspecify.annotations;\nimport java.lang.annotation.*;\n@Retention(RetentionPolicy.RUNTIME) public @interface NullMarked {}\n",
	"org/jspecify/annotations/Nullable.java": `package org.jspecify.annotations;
import java.lang.annotation.*;
@Target(ElementType.TYPE_USE) @Retention(RetentionPolicy.RUNTIME) public @interface Nullable {}
`,
	"j/Marked.java": `package j;
import org.jspecify.annotations.*;
@NullMarked public abstract class Marked {
  public abstract String[] names();
  public abstract Class<?> @Nullable [] classes();
  public String join(String[] a) { return String.join("+", a); }
}
`,
	"j/Ordered.java": "package j;\npublic interface Ordered { int getOrder(); }\n",
	"j/Mocks.java": `package j;
public class Mocks {
  public static <T> String mock(Class<T> c) { return c.getSimpleName(); }
  public static <T> String mock(Class<T> c, String name) { return name; }
  public static <T> String mock(String name) { return name; }
}
`,
}

const interopKotlin = `import j.*
import kotlin.reflect.*

class Outs : Marked() {
    override fun names(): Array<out String> = arrayOf("a", "b")
    override fun classes(): Array<out Class<*>>? = arrayOf(String::class.java)
    override fun join(a: Array<out String>) = "out " + super.join(arrayOf(*a))
}

class Invs : Marked() {
    override fun names(): Array<String> = arrayOf("c")
    override fun classes(): Array<Class<*>>? = null
    override fun join(a: Array<String>) = "inv " + super.join(a)
}

class Bean : Ordered {
    private var order = 1
    override fun getOrder(): Int = this.order
    fun setOrder(order: Int) { this.order = order * 10 }
}

class City(val name: String)
fun interface Next<P, N> { fun get(o: P): N? }
class Path<P>(val p: P) { fun <N> then(next: Next<P, N>): N? = next.get(p) }
fun <P : Any, N : Any> Path<P>.then(next: KProperty1<P, N?>): String = "extension"

inline fun <T> named(crossinline f: () -> T): Any = object { override fun toString() = "" + f() + " " + javaClass.name }
class Names {
    val init = named { 1 }
    val getter get() = named { 2 }
    fun function() = named { 3 }
}
val String.ext get() = named { this }

fun main() {
    for (m in listOf(Outs(), Invs())) println(m.names().joinToString() + " " + m.classes()?.size + " " + m.join(arrayOf("x", "y")))
    val b = Bean().apply { order = 2 }
    b.order += 1
    println(b.order)
    println(Path(City("Lyon")).then(City::name))
    println(Mocks.mock<String?>(String::class.java))
    val c: Class<String?> = String::class.java
    println(c.simpleName)
    val n = Names()
    println(n.init); println(n.getter); println(n.function()); println("e".ext)
}
`

const interopOut = `a, b 1 out x+y
c null inv x+y
210
Lyon
String
String
1 Names$special$$inlined$named$1
2 Names$special$$inlined$named$2
3 Names$function$$inlined$named$1
e MainKt$special$$inlined$named$1
`

// TestJavaInterop compiles and runs uses of Java that kotlinc takes and
// that real projects, Spring's, have: the output is kotlinc's. Those that
// it doesn't take are errors.
func TestJavaInterop(t *testing.T) {
	javac, err := exec.LookPath("javac")
	if err != nil {
		t.Skip("javac not found on PATH")
	}
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	dir, classes, out := t.TempDir(), t.TempDir(), t.TempDir()
	args := []string{"-d", classes}
	for name, src := range interopJava {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		args = append(args, p)
	}
	if out, err := exec.Command(javac, args...).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, out)
	}
	compile := func(src, out string) error {
		p := filepath.Join(t.TempDir(), "main.kt")
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		return Compile([]string{p}, Options{OutDir: out, Jobs: runtime.NumCPU(), JavaTypes: true, ClassPath: []string{lib, classes}})
	}
	if err := compile(interopKotlin, out); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("java", "-XX:-UsePerfData", "-Xverify:all", "-cp", strings.Join([]string{out, classes, lib}, string(os.PathListSeparator)), "MainKt")
	got, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("java: %v\n%s", err, got)
	}
	if s := strings.ReplaceAll(string(got), "\r\n", "\n"); s != interopOut {
		t.Errorf("output mismatch\n%s", diff(interopOut, s))
	}
	for name, src := range map[string]string{
		"nullable result of a non-null one": "abstract class C : j.Marked() { override fun names(): Array<out String>? = null }",
		"Class<String> variable":            "val s = String::class.java\nval c: Class<String?> = s",
		"Class of a supertype":              "val c: Class<CharSequence?> = String::class.java",
		"private setter":                    "class B : j.Ordered { override fun getOrder() = 1; private fun setOrder(order: Int) {} }\nfun f() { B().order = 2 }",
	} {
		if err := compile(src+"\n", t.TempDir()); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// TestSerializableCompanion compiles a generic @Serializable class with a
// companion object of its own, whose generated members use internal API
// that the program doesn't opt in to.
func TestSerializableCompanion(t *testing.T) {
	jars := serializationJars()
	lib := stdlib()
	if jars == nil || lib == "" {
		t.Skip("kotlinx.serialization or kotlin-stdlib.jar not found")
	}
	p := filepath.Join(t.TempDir(), "a.kt")
	src := "@kotlinx.serialization.Serializable\ndata class R<T>(val code: Int, val data: T) { companion object { val x = 1 } }\n"
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Compile([]string{p}, Options{OutDir: t.TempDir(), Serialization: true, ClassPath: append([]string{lib}, jars...)}); err != nil {
		t.Error(err)
	}
}
