package driver

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// The warnings Kotlin 2.5 reports of what becomes an error in 2.6, which
// kotlinc compiles with them: positional arguments of Java annotations
// (KTLC-418) and SAM conversions to interfaces with a supertype missing
// from the class path (KT-81075).

// migrationDir returns a temporary directory and a function that writes
// a file into it, creating its directories, and returns its path.
func migrationDir(t *testing.T) (string, func(name, text string) string) {
	dir := t.TempDir()
	return dir, func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
}

// warningsNamed returns the warnings of ws named name, as file:line:col.
func warningsNamed(ws []*syntax.Error, name string) []string {
	var got []string
	for _, w := range ws {
		if w.Name == name {
			got = append(got, fmt.Sprintf("%s:%d:%d", filepath.Base(w.File), w.Pos.Line, w.Pos.Col))
		}
	}
	slices.Sort(got)
	return got
}

const testAnnJava = `import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;

@Retention(RetentionPolicy.RUNTIME)
public @interface TestAnn {
    String message();
}
`

// TestPositionalJavaAnnotationArgs checks where kotlinc 2.5 only warns
// of a positional argument of a Java annotation that isn't its value
// method's (POSITIONED_VALUE_ARGUMENT_FOR_JAVA_ANNOTATION_WARNING):
// through a typealias, with the use-site targets get, set and setparam,
// and in an instantiation; and where it is still an error.
func TestPositionalJavaAnnotationArgs(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	_, write := migrationDir(t)
	ann := write("TestAnn.java", testAnnJava)
	// The lines and columns kotlinc 2.5.0 warns at.
	ok := write("ok.kt", `typealias MyAlias = TestAnn
typealias MyAlias2 = MyAlias

class A {
    @get:TestAnn("message")
    val x: Int = 10
    fun test() = TestAnn("message")
    @setparam:TestAnn("m") @set:TestAnn("m") var y: Int = 1
    @get:[TestAnn("m")] val w = 1
    @get:TestAnn(message = "m") val v = 1
}
@MyAlias("message")
class B(@param:MyAlias("a") val p: Int) {
    @get:MyAlias("message")
    val x: Int = 10
    fun test() = MyAlias("message")
    @MyAlias2("m") fun g2() {}
    fun h(@MyAlias("m") q: Int) = @MyAlias("m") 1
    val k = MyAlias2("m")
    @property:MyAlias("b") @field:MyAlias("c") val z: Int = 10
}
`)
	ws, err := CompileWarnings([]string{ok, ann}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"ok.kt:12:10", "ok.kt:13:24", "ok.kt:14:18", "ok.kt:16:26", "ok.kt:17:15", "ok.kt:18:20", "ok.kt:18:44",
		"ok.kt:19:22", "ok.kt:20:23", "ok.kt:20:43", "ok.kt:5:18", "ok.kt:7:26", "ok.kt:8:23", "ok.kt:8:41", "ok.kt:9:19",
	}
	if got := warningsNamed(ws, "POSITIONED_VALUE_ARGUMENT_FOR_JAVA_ANNOTATION_WARNING"); !slices.Equal(got, want) {
		t.Errorf("warnings:\ngot  %v\nwant %v", got, want)
	}

	// Still errors: no use-site target, other targets, an annotation of
	// an accessor, and a positional argument after a named one.
	bad := write("bad.kt", `@TestAnn("m")
class C {
    @property:TestAnn("m") @field:TestAnn("m") val x = 1
    var z: Int = 1
        @TestAnn("m") get
        set(@TestAnn("m") v) {}
}
class D(@param:TestAnn("m") val p: Int)
`)
	err = Compile([]string{bad, ann}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}})
	if err == nil {
		t.Fatal("bad.kt: compiled without errors")
	}
	var got []string
	for _, line := range strings.Split(err.Error(), "\n") {
		if strings.Contains(line, "only named arguments are available for Java annotations") {
			parts := strings.SplitN(line, ":", 4)
			got = append(got, filepath.Base(parts[0])+":"+parts[1]+":"+parts[2])
		}
	}
	slices.Sort(got)
	wantErrs := []string{"bad.kt:1:10", "bad.kt:3:23", "bad.kt:3:43", "bad.kt:5:18", "bad.kt:6:22", "bad.kt:8:24"}
	if !slices.Equal(got, wantErrs) {
		t.Errorf("errors:\ngot  %v\nwant %v\n%v", got, wantErrs, err)
	}
}

// TestJavaSourceAnnotationInstances runs instances of an annotation of
// the program's Java sources, J(x), which kotlinc creates as a Kotlin
// annotation's, with the output of kotlinc 2.5.0's build.
func TestJavaSourceAnnotationInstances(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	javac, err := exec.LookPath("javac")
	if err != nil {
		t.Skip("javac not found on PATH")
	}
	_, write := migrationDir(t)
	j := write("p/J.java", `package p;

import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;

@Retention(RetentionPolicy.RUNTIME)
public @interface J {
    int a() default 1;
    String value();
    Class<?> k() default Object.class;
    String[] tags() default {};
}
`)
	main := write("main.kt", `import p.J

@J("x", a = 2, k = String::class, tags = ["t"])
class Annotated

fun main() {
    val j = J("x", 2, String::class, arrayOf("t"))
    println(j)
    println(j.a + 1)
    println(j.k)
    println(j.tags.toList())
    println(j == Annotated::class.java.getAnnotation(J::class.java))
    println(Annotated::class.java.getAnnotation(J::class.java) == j)
    println(j.hashCode() == Annotated::class.java.getAnnotation(J::class.java).hashCode())
    println(j == J(value = "y", a = 2, k = String::class, tags = arrayOf("t")))
}
`)
	out := t.TempDir()
	ws, err := CompileWarnings([]string{main, j}, Options{OutDir: out, Jobs: 1, ClassPath: []string{lib}})
	if err != nil {
		t.Fatal(err)
	}
	// J("x", 2, ...): the value method's argument, and then three that
	// kotlinc 2.5.0 warns of.
	if got, want := warningsNamed(ws, "POSITIONED_VALUE_ARGUMENT_FOR_JAVA_ANNOTATION_WARNING"), []string{"main.kt:7:20", "main.kt:7:23", "main.kt:7:38"}; !slices.Equal(got, want) {
		t.Errorf("warnings: got %v, want %v", got, want)
	}
	cp := out + string(os.PathListSeparator) + lib
	if b, err := exec.Command(javac, "-cp", cp, "-d", out, j).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, b)
	}
	cmd := exec.Command(java, "-XX:-UsePerfData", "-Xverify:all", "-cp", cp, "MainKt")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("java: %v\n%s", err, stderr.String())
	}
	// kotlinc's: the members in the order of J's methods.
	want := `@p.J(a=2, value=x, k=class java.lang.String, tags=[t])
3
class java.lang.String (Kotlin reflection is not available)
[t]
true
true
true
false
`
	if got := stdout.String(); got != want {
		t.Errorf("output mismatch\n%s", diff(want, got))
	}
}

// TestJavaAnnotationDefaults runs instances of Java annotations, J(x),
// that omit arguments whose default values are class literals and
// annotations: of annotations of the program's Java sources, of the class
// path, and in the default values of a Kotlin library's annotation. The
// output is kotlinc 2.5.0's build's.
func TestJavaAnnotationDefaults(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	javac, err := exec.LookPath("javac")
	if err != nil {
		t.Skip("javac not found on PATH")
	}
	dir, write := migrationDir(t)
	javas := []string{
		write("p/J.java", `package p;

import java.lang.annotation.*;
import java.util.Map;

@Retention(RetentionPolicy.RUNTIME)
public @interface J {
    String value();
    Class<?> k() default String.class;
    Class<?> prim() default int.class;
    Class<?> v() default void.class;
    Class<?> arr() default Map.Entry[][].class;
    Class<?> fq() default java.util.List.class;
    Class<?>[] ks() default {String.class, long.class};
    Class<?>[] one() default Object.class;
    Inner in() default @Inner(value = 1 + 2, s = "z");
    Inner[] ins() default {@Inner(1), @Inner(2)};
    Mark m() default @Mark;
    @interface Mark {}
}
`),
		write("p/Inner.java", `package p;

import java.lang.annotation.*;

@Retention(RetentionPolicy.RUNTIME)
public @interface Inner {
    int value();
    String s() default "d";
    Class<?> c() default Inner.class;
    int[] a() default {4, 5};
}
`),
		write("p/V.java", `package p;

import java.lang.annotation.*;

@Retention(RetentionPolicy.RUNTIME)
public @interface V {
    String[] value() default {"a", "b"};
    Nest n() default @Nest(in = @Inner(9));
    @interface Nest {
        Inner in() default @Inner(8);
        Class<?> c() default Nest.class;
    }
}
`),
	}
	main := write("main.kt", `import p.*
import kotlin.reflect.KClass

@J("x") class T
@Inner(1) class T2
@V class T3
annotation class S(val i: Inner = Inner(3), val n: V.Nest = V.Nest(), val k: KClass<*> = Int::class)

fun main() {
    val j = J("x")
    println(j)
    println(j.v)
    println(j.ks.toList())
    println(Inner(1) == T2::class.java.getAnnotation(Inner::class.java))
    println(Inner(1).hashCode() == T2::class.java.getAnnotation(Inner::class.java).hashCode())
    println(V())
    println(V() == T3::class.java.getAnnotation(V::class.java))
    println(V.Nest())
    println(S())
}
`)
	want := `@p.J(value=x, k=class java.lang.String, prim=int, v=class kotlin.Unit, arr=class [[Ljava.util.Map$Entry;, fq=interface java.util.List, ks=[class java.lang.String, long], one=[class java.lang.Object], in=@p.Inner(value=3, s=z, c=interface p.Inner, a=[4, 5]), ins=[@p.Inner(value=1, s=d, c=interface p.Inner, a=[4, 5]), @p.Inner(value=2, s=d, c=interface p.Inner, a=[4, 5])], m=@p.J.Mark())
class kotlin.Unit (Kotlin reflection is not available)
[class java.lang.String (Kotlin reflection is not available), long (Kotlin reflection is not available)]
true
true
@p.V(value=[a, b], n=@p.V.Nest(in=@p.Inner(value=9, s=d, c=interface p.Inner, a=[4, 5]), c=interface p.V$Nest))
true
@p.V.Nest(in=@p.Inner(value=8, s=d, c=interface p.Inner, a=[4, 5]), c=interface p.V$Nest)
@S(i=@p.Inner(value=3, s=d, c=interface p.Inner, a=[4, 5]), n=@p.V.Nest(in=@p.Inner(value=8, s=d, c=interface p.Inner, a=[4, 5]), c=interface p.V$Nest), k=int)
`
	classes := filepath.Join(dir, "classes")
	if err := os.Mkdir(classes, 0o755); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(javac, append([]string{"-d", classes}, javas...)...).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, b)
	}
	compile := func(srcs []string, cp ...string) string {
		t.Helper()
		out := t.TempDir()
		if err := Compile(srcs, Options{OutDir: out, Jobs: 1, ClassPath: append([]string{lib}, cp...)}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	run := func(name, class, want string, cp ...string) {
		t.Helper()
		cmd := exec.Command(java, "-XX:-UsePerfData", "-Xverify:all", "-cp", strings.Join(append(cp, classes, lib), string(os.PathListSeparator)), class)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("%s: java: %v\n%s", name, err, stderr.String())
		}
		if got := stdout.String(); got != want {
			t.Errorf("%s: output mismatch\n%s", name, diff(want, got))
		}
	}
	run("sources", "MainKt", want, compile(append([]string{main}, javas...)))
	run("class path", "MainKt", want, compile([]string{main}, classes))

	ka := write("ka.kt", `package lib

import p.*

annotation class KA(val x: Int, val i: Inner = Inner(3), val a: Array<Inner> = [Inner(1), Inner(2, s = "q")])
`)
	use := write("use.kt", `import lib.*

@KA(1) class T

fun main() {
    println(KA(1))
    println(KA(1) == T::class.java.getAnnotation(KA::class.java))
}
`)
	kaOut := compile([]string{ka}, classes)
	run("library", "UseKt", `@lib.KA(x=1, i=@p.Inner(value=3, s=d, c=interface p.Inner, a=[4, 5]), a=[@p.Inner(value=1, s=d, c=interface p.Inner, a=[4, 5]), @p.Inner(value=2, s=q, c=interface p.Inner, a=[4, 5])])
true
`, compile([]string{use}, classes, kaOut), kaOut)

	// kc doesn't know the elements of the program's Kotlin annotations
	// where it reads the Java sources, nor a class it doesn't resolve.
	kann := write("kann.kt", "annotation class K(val x: Int)\nval j = Q()\n")
	q := write("Q.java", "public @interface Q {\n    K k() default @K(x = 1);\n}\n")
	err = Compile([]string{kann, q}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}})
	if err == nil || !strings.Contains(err.Error(), "kann.kt:2:9: omitting arguments of an annotation of the program's Java sources is not supported: pass k") {
		t.Errorf("a Kotlin annotation in a default value: got %v", err)
	}
}

// TestSamMissingSupertype checks kotlinc 2.5's
// MISSING_DEPENDENCY_SUPERCLASS_WARNING of a SAM constructor and a SAM
// conversion to a fun interface or a Java interface whose supertype the
// class path doesn't have: a library's, of a module it depends on.
func TestSamMissingSupertype(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	dir, write := migrationDir(t)
	compile := func(name string, cp []string, srcs ...string) string {
		out := filepath.Join(dir, name+"-out")
		if err := Compile(srcs, Options{OutDir: out, Jobs: 1, ClassPath: append([]string{lib}, cp...), ModuleName: name}); err != nil {
			t.Fatalf("compile %s: %v", name, err)
		}
		return out
	}
	dep := compile("dep", nil, write("dep.kt", "package dep\n\ninterface Callback { fun foo() {} }\n"))
	klib := compile("lib", []string{dep}, write("lib.kt", `package lib

import dep.Callback

fun interface ThemeCallback : Callback { fun callback(isDark: Boolean) }
fun takeTheme(c: ThemeCallback) {}
`))
	// The lines and columns kotlinc 2.5.0 warns at, and no error.
	app := write("app.kt", `import lib.*

val themeCallback = ThemeCallback {}
val themeCallbackConversion: ThemeCallback = {}
val f: (Boolean) -> Unit = {}
val conv2: ThemeCallback = ThemeCallback(f)
fun box(): String {
    takeTheme {}
    takeTheme(f)
    takeTheme(::g)
    return "OK"
}
fun g(b: Boolean) {}
`)
	ws, err := CompileWarnings([]string{app}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib, klib}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"app.kt:10:17", "app.kt:3:21", "app.kt:4:46", "app.kt:6:28", "app.kt:8:15", "app.kt:9:15"}
	if got := warningsNamed(ws, "MISSING_DEPENDENCY_SUPERCLASS_WARNING"); !slices.Equal(got, want) {
		t.Errorf("Kotlin interface:\ngot  %v\nwant %v", got, want)
	}
	for _, w := range ws {
		if w.Name == "MISSING_DEPENDENCY_SUPERCLASS_WARNING" && !strings.Contains(w.Msg, "cannot access 'dep.Callback' which is a supertype of 'lib.ThemeCallback'. This may be forbidden soon.") {
			t.Errorf("message: %s", w.Msg)
		}
	}

	javac, err := exec.LookPath("javac")
	if err != nil {
		t.Skip("javac not found on PATH")
	}
	jdep := filepath.Join(dir, "jdep-out")
	jlib := filepath.Join(dir, "jlib-out")
	for _, c := range [][]string{
		{"-d", jdep, write("jdep/dep/Callback.java", "package dep;\n\npublic interface Callback { void foo(); }\n")},
		{"-cp", jdep, "-d", jlib, write("jlib/lib/JThemeCallback.java", "package lib;\n\npublic interface JThemeCallback extends dep.Callback { void callback(boolean isDark); }\n"),
			write("jlib/lib/Test.java", "package lib;\n\npublic class Test { public static void take(JThemeCallback c) {} }\n")},
	} {
		if b, err := exec.Command(javac, c...).CombinedOutput(); err != nil {
			t.Fatalf("javac: %v\n%s", err, b)
		}
	}
	japp := write("japp.kt", `import lib.*

class FrontendThemeManager {
    val nativeThemeCallback = JThemeCallback {}
    val nativeThemeCallbackConversion: JThemeCallback = {}
}
fun box(): String {
    Test.take {}
    return "OK"
}
`)
	ws, err = CompileWarnings([]string{japp}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib, jlib}})
	if err != nil {
		t.Fatal(err)
	}
	want = []string{"japp.kt:4:31", "japp.kt:5:57", "japp.kt:8:15"}
	if got := warningsNamed(ws, "MISSING_DEPENDENCY_SUPERCLASS_WARNING"); !slices.Equal(got, want) {
		t.Errorf("Java interface:\ngot  %v\nwant %v", got, want)
	}
}
