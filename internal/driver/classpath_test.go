package driver

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestMissingDependencies compiles three modules, root, lib against
// root, and app against lib alone, and checks app's uses of lib's
// declarations that name root's classes: MISSING_DEPENDENCY_CLASS and
// MISSING_DEPENDENCY_SUPERCLASS, as kotlinc reports them.
func TestMissingDependencies(t *testing.T) {
	std := stdlib()
	if std == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	dir := t.TempDir()
	compile := func(name, src string, cp ...string) (string, error) {
		path := filepath.Join(dir, name+".kt")
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(dir, name)
		return out, Compile([]string{path}, Options{OutDir: out, Jobs: 1, ClassPath: append([]string{std}, cp...), ModuleName: name})
	}
	root, err := compile("root", "package r\n\ninterface Missed { fun foo() = 1 }\nclass Some\nclass Gen<T>\n@Target(AnnotationTarget.TYPE) annotation class Anno\n")
	if err != nil {
		t.Fatal(err)
	}
	lib, err := compile("lib", `package l

import r.*

interface Mid : Missed
class Impl : Mid {
    fun own() = 1
    val Mid.all: Missed? get() = null
}
open class Base {
    fun take(s: Some?) {}
    fun give(): Some? = null
    fun plain() = 1
}
fun same() = 1
typealias ToSome = Some
fun annotated(): @Anno String = ""
fun interface Sam { fun foo(x: @Anno String) }
class Box<B>
fun boxed(): Box<Gen<Any?>> = Box()
fun takeBoxed(b: Box<Gen<Any?>>) {}
`, root)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct{ src, want string }{
		{"fun f(b: l.Base) = b.plain()", ""},
		{"fun f(b: l.Base) = b.take(null)", "cannot access class 'r.Some'"},
		{"fun f(b: l.Base) = b.give()", "cannot access class 'r.Some'"},
		{"fun f() = l.Impl()", "cannot access 'r.Missed' which is a supertype of 'l.Impl'"},
		{"fun f(i: l.Impl) = i.own()", "cannot access 'r.Missed' which is a supertype of 'l.Impl'"},
		// Any?.hashCode() of the standard library, which stands for
		// Impl's own.
		{"fun f(i: l.Impl) = i.hashCode()", "cannot access 'r.Missed' which is a supertype of 'l.Impl'"},
		{"class C : l.Mid", "cannot access 'r.Missed' which is a supertype of 'a.C'"},
		// Both a missing class, all's type, and a missing supertype, of
		// its dispatch receiver's class, as K2 reports them.
		{"fun l.Impl.t() { val x = all }", "cannot access class 'r.Missed'"},
		{"fun l.Impl.t() { val x = all }", "cannot access 'r.Missed' which is a supertype of 'l.Impl'"},
		// ForbidTypeAliasWithMissingDependencyType: the alias's expansion.
		{"fun f(): l.ToSome? = null", "cannot access class 'r.Some?'"},
		// ForbidImplicitTypeAnnotationWithMissingDependency.
		{"fun f(): String = l.annotated()", ""},
		{"fun f() { val x = l.annotated() }", ""},
		{"fun f() = l.annotated()", "type annotation class 'Anno' of the inferred type is inaccessible"},
		{"val v = l.annotated()", "type annotation class 'Anno' of the inferred type is inaccessible"},
		{"fun f() { val s = l.Sam {} }", "type annotation class 'Anno' of the inferred type is inaccessible"},
		// A local's type with a missing class given type arguments, K2's
		// inconsistent type, is approximated to an out projection's
		// capture, which the parameter doesn't take
		// (multimodule/BoxedInaccessibleGenericTypeUsedByDependencies.kt).
		{"fun f() { val a = l.boxed(); l.takeBoxed(a) }", "app.kt:3:42: type mismatch: inferred type is Box<out Gen<Any?>> but Box<Gen<Any?>> was expected"},
	}
	for i, tt := range tests {
		_, err := compile("app", "package a\n\n"+tt.src+"\n", lib)
		switch {
		case tt.want == "" && err != nil:
			t.Errorf("%d: %s: %v", i, tt.src, err)
		case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
			t.Errorf("%d: %s: got %v, want an error with %q", i, tt.src, err, tt.want)
		}
	}
	// The same function of two modules on one class path is one
	// candidate, not an ambiguity.
	lib2, err := compile("lib2", "package l\n\nfun same() = 1\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := compile("app", "package a\n\nfun f() = l.same()\n", root, lib, lib2); err != nil {
		t.Errorf("same function of two modules: %v", err)
	}
	// A constructor call of a class with a missing supertype is an
	// error at the class's name, and nothing else is reported.
	path := filepath.Join(dir, "ctor.kt")
	if err := os.WriteFile(path, []byte("package a\n\nimport l.Impl\n\nfun f() = Impl()\nfun g() = l.Base()\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = Compile([]string{path}, Options{OutDir: filepath.Join(dir, "ctor"), Jobs: 1, ClassPath: []string{std, lib}})
	if err == nil || strings.Count(err.Error(), "\n") != 0 || !strings.Contains(err.Error(), "ctor.kt:5:11: cannot access 'r.Missed' which is a supertype of 'l.Impl'") {
		t.Errorf("constructor call: got %v", err)
	}

	// A Java class file whose supertype the class path doesn't have:
	// javac's lib against dep, and app against lib alone. The lines and
	// columns kotlinc 2.5.0 reports MISSING_DEPENDENCY_SUPERCLASS at.
	javac, err := exec.LookPath("javac")
	if err != nil {
		t.Skip("javac not found on PATH")
	}
	jsrc := func(name, src string) string {
		path := filepath.Join(dir, "java", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	jdep := filepath.Join(dir, "jdep")
	jlib := filepath.Join(dir, "jlib")
	for _, c := range [][]string{
		{"-d", jdep, jsrc("dep/Base.java", "package dep;\n\npublic class Base {}\n"),
			jsrc("dep/Callback.java", "package dep;\n\npublic interface Callback { default void foo() {} }\n")},
		{"-cp", jdep, "-d", jlib,
			jsrc("lib/Test.java", "package lib;\n\npublic class Test extends dep.Base {\n    public static void take(ThemeCallback c) {}\n    public void own() {}\n    public static Test make() { return new Test(); }\n}\n"),
			jsrc("lib/ThemeCallback.java", "package lib;\n\npublic interface ThemeCallback extends dep.Callback { void callback(boolean isDark); }\n")},
	} {
		if b, err := exec.Command(javac, c...).CombinedOutput(); err != nil {
			t.Fatalf("javac: %v\n%s", err, b)
		}
	}
	path = filepath.Join(dir, "japp.kt")
	if err := os.WriteFile(path, []byte(`package a

import lib.*

fun f(t2: ThemeCallback) {
    Test.take {}
    t2.callback(true)
    Test.make().own()
    Test().own()
}
class Sub : ThemeCallback {
    override fun callback(isDark: Boolean) {}
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	err = Compile([]string{path}, Options{OutDir: filepath.Join(dir, "japp"), Jobs: 1, ClassPath: []string{std, jlib}})
	if err == nil {
		t.Fatal("Java supertype: no error")
	}
	at := regexp.MustCompile(`japp\.kt:(\d+:\d+): (.*)`)
	var got []string
	for _, m := range at.FindAllStringSubmatch(err.Error(), -1) {
		got = append(got, m[1]+" "+m[2])
	}
	base := "cannot access 'dep.Base' which is a supertype of 'lib.Test'. Check your module classpath for missing or conflicting dependencies"
	callback := "cannot access 'dep.Callback' which is a supertype of 'lib.ThemeCallback'. Check your module classpath for missing or conflicting dependencies"
	want := []string{
		"6:10 " + base,
		"7:8 " + callback,
		"8:10 " + base,
		"8:17 " + base,
		"9:5 " + base,
		"9:12 " + base,
		"11:1 cannot access 'dep.Callback' which is a supertype of 'a.Sub'. Check your module classpath for missing or conflicting dependencies",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("Java supertype:\ngot  %q\nwant %q\n%v", got, want, err)
	}
	// With dep on the class path, nothing is missing.
	if err := Compile([]string{path}, Options{OutDir: filepath.Join(dir, "japp2"), Jobs: 1, ClassPath: []string{std, jlib, jdep}}); err != nil {
		t.Errorf("Java supertype on the class path: %v", err)
	}
}
