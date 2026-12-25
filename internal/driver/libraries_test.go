package driver

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/check"
	"github.com/barteo/kotlin-compiler-go/internal/classpath"
)

// TestLibrariesShare checks which compiles Libraries gives the same class
// path: those of the same jars and settings, but not of a directory.
func TestLibrariesShare(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	ls := &Libraries{Max: 2}
	defer ls.Close()
	get := func(opts Options) (*classpath.Path, bool) {
		t.Helper()
		cp, l, done, shared, err := ls.get(opts)
		if err != nil {
			t.Fatal(err)
		}
		if l.Module != opts.ModuleName {
			t.Errorf("library of module %q, want %q", l.Module, opts.ModuleName)
		}
		done()
		return cp, shared
	}
	jars := Options{ClassPath: []string{lib}, ModuleName: "a"}
	first, shared := get(jars)
	if !shared {
		t.Fatal("a class path of jars isn't shared")
	}
	other := jars
	other.ModuleName = "b" // each compile's own
	if again, _ := get(other); again != first {
		t.Error("compiles of other modules don't share the class path")
	}
	compose := jars
	compose.Compose = true
	if c, _ := get(compose); c == first {
		t.Error("compiles with and without -compose share the class path")
	}
	// Max is 2: a third configuration evicts the least recently used
	// that no compile uses.
	parcelize := jars
	parcelize.Parcelize = true
	get(parcelize)
	if again, _ := get(jars); again == first {
		t.Error("the least recently used class path wasn't evicted")
	}
	cp, _, done, _, err := ls.get(compose)
	if err != nil {
		t.Fatal(err)
	}
	noDefault := jars
	noDefault.NoJVMDefault = true
	get(jars)
	get(parcelize)
	get(noDefault) // three idle: one is evicted, but not compose's
	if again, _ := get(compose); again != cp {
		t.Error("a class path in use was evicted")
	}
	done()
	base, _ := get(jars)
	// A directory after the jars is a layer over their shared class path.
	dir := jars
	dir.ClassPath = append(dir.ClassPath, t.TempDir())
	if layer, shared := get(dir); !shared || layer == base || !layer.Has("kotlin/Unit") {
		t.Errorf("a class path of jars and a directory: shared %t, the jars' own path %t", shared, layer == base)
	}
	// A directory first isn't.
	first2 := jars
	first2.ClassPath = []string{t.TempDir(), lib}
	if _, shared := get(first2); shared {
		t.Error("a class path that starts with a directory is shared")
	}
}

// TestLibrariesPrograms compiles programs that declare the same classes
// differently against one shared library, as kc -serve does for test
// after test: each must see its own classes, and compile as it does
// alone.
func TestLibrariesPrograms(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	progs := []struct{ src, err string }{
		{"class A { fun f() = 1 }\nval x: Int = A().f()\nval l = listOf(1).map { it + 1 }\n", ""},
		{"class A { fun f() = \"s\" }\nval x: String = A().f()\nval l = listOf(\"a\").map { it.length }\n", ""},
		{"class A { fun f() = \"s\" }\nval x: Int = A().f()\n", "type mismatch"},
		{"open class A\nclass B : A()\nval a: A = B()\nval m = mapOf(1 to B())\n", ""},
		// A class of the class path's name takes its place in the class
		// path's signatures, but only in its own compile.
		{"package java.util.function\ninterface Supplier<T> { fun extra(): Int }\nfun f(o: java.util.Optional<String>, s: Supplier<String>) = o.orElseGet(s)\n", ""},
		{"val s = java.util.function.Supplier { \"a\" }\nval x: String = s.get()\nfun f(o: java.util.Optional<String>) = o.orElseGet(s)\n", ""},
	}
	compile := func(src string, libs *Libraries) (map[string][]byte, error) {
		dir := t.TempDir()
		path := filepath.Join(dir, "a.kt")
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(dir, "out")
		err := Compile([]string{path}, Options{OutDir: out, Jobs: 1, ClassPath: []string{lib}, Libraries: libs})
		classes := map[string][]byte{}
		filepath.WalkDir(out, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				b, _ := os.ReadFile(p)
				rel, _ := filepath.Rel(out, p)
				classes[rel] = b
			}
			return nil
		})
		return classes, err
	}
	ls := &Libraries{}
	defer ls.Close()
	for round := range 2 {
		for i, p := range progs {
			alone, aloneErr := compile(p.src, nil)
			shared, sharedErr := compile(p.src, ls)
			if (sharedErr == nil) != (p.err == "") || p.err != "" && !strings.Contains(sharedErr.Error(), p.err) {
				t.Fatalf("round %d, program %d: error %v, want %q", round, i, sharedErr, p.err)
			}
			if (aloneErr == nil) != (sharedErr == nil) {
				t.Fatalf("round %d, program %d: alone: %v; shared: %v", round, i, aloneErr, sharedErr)
			}
			if len(alone) != len(shared) {
				t.Errorf("round %d, program %d: %d files alone, %d shared", round, i, len(alone), len(shared))
			}
			for name, b := range alone {
				if !bytes.Equal(b, shared[name]) {
					t.Errorf("round %d, program %d: %s differs from the one compiled alone", round, i, name)
				}
			}
		}
	}
}

// TestLibrariesLayers compiles a module against the class directory of
// another, which changes between compiles, as kc -serve does for a
// build's modules one after another: the jars' library is shared, and
// each compile must see the other module's classes as they are then, and
// compile as it does alone.
func TestLibrariesLayers(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	// err is the error the compile of b must have, unless any: then it
	// must only have the error, or none, that it has alone.
	type step struct {
		a, b, err string
		any       bool
	}
	steps := []step{
		{a: "package a\nclass A { fun f() = 1 }\nfun top() = \"x\"\ntypealias T = Int\n",
			b: "package b\nimport a.*\nval x: Int = A().f()\nval y: String = top()\nval z: T = 3\nval l = listOf(A()).map { it.f() }\n"},
		// The next compile sees A's new members, not the last compile's.
		{a: "package a\nclass A { fun f() = \"s\" }\nfun top() = 1\ntypealias T = String\n",
			b: "package b\nimport a.*\nval x: Int = A().f()\n", err: "type mismatch"},
		{a: "package a\nclass A { fun f() = \"s\" }\nfun top() = 1\ntypealias T = String\n",
			b: "package b\nimport a.*\nval x: String = A().f()\nval y: Int = top()\nval z: T = \"t\"\n"},
		// A module of a package the jars have is read with a library of
		// its own.
		{a: "package kotlin.sequences\nclass Extra { fun f() = 2 }\n",
			b: "package b\nval x: Int = kotlin.sequences.Extra().f() + sequenceOf(1).first()\n"},
		// A module whose class the jars also have: the first on the
		// class path wins, the module's if it comes first.
		{a: "package kotlin.text\nclass Regex(val s: String) { fun g() = 5 }\n",
			b: "package b\nval x: Int = kotlin.text.Regex(\"x\").g()\n", any: true},
	}
	write := func(dir, src string) string {
		path := filepath.Join(dir, "a.kt")
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	classes := func(out string) map[string][]byte {
		m := map[string][]byte{}
		filepath.WalkDir(out, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				b, _ := os.ReadFile(p)
				rel, _ := filepath.Rel(out, p)
				m[rel] = b
			}
			return nil
		})
		return m
	}
	jar := func(dir, path string) {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(f)
		for rel, data := range classes(dir) {
			w, _ := zw.Create(filepath.ToSlash(rel))
			w.Write(data)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	// Module a is a directory after the jars, as a test's; or a jar
	// before them that BuildClassPath names, as a Gradle build's.
	for _, mode := range []string{"dir", "jar"} {
		ls := &Libraries{}
		// Every round writes module a to the same place, as a build does.
		tmp := t.TempDir()
		aOut, aJar := filepath.Join(tmp, "a"), filepath.Join(tmp, "a.jar")
		for round := range 2 {
			for i, s := range steps {
				where := fmt.Sprintf("%s, round %d, step %d", mode, round, i)
				os.RemoveAll(aOut)
				dir := t.TempDir()
				if err := Compile([]string{write(dir, s.a)}, Options{OutDir: aOut, Jobs: 1, ClassPath: []string{lib}, ModuleName: "a", AllowKotlinPackage: true}); err != nil {
					t.Fatalf("%s: module a: %v", where, err)
				}
				bSrc := write(t.TempDir(), s.b)
				opts := Options{Jobs: 2, ClassPath: []string{lib, aOut}, ModuleName: "b"}
				if mode == "jar" {
					jar(aOut, aJar)
					opts.ClassPath = []string{aJar, lib}
					opts.BuildClassPath = []string{aJar}
				}
				alone, shared := opts, opts
				alone.OutDir, shared.OutDir = filepath.Join(dir, "alone"), filepath.Join(dir, "shared")
				shared.Libraries = ls
				aloneErr := Compile([]string{bSrc}, alone)
				sharedErr := Compile([]string{bSrc}, shared)
				if !s.any && ((sharedErr == nil) != (s.err == "") || s.err != "" && !strings.Contains(sharedErr.Error(), s.err)) {
					t.Fatalf("%s: error %v, want %q", where, sharedErr, s.err)
				}
				if (aloneErr == nil) != (sharedErr == nil) {
					t.Fatalf("%s: alone: %v; shared: %v", where, aloneErr, sharedErr)
				}
				a, b := classes(alone.OutDir), classes(shared.OutDir)
				if len(a) != len(b) {
					t.Errorf("%s: %d files alone, %d shared", where, len(a), len(b))
				}
				for name, data := range a {
					if !bytes.Equal(data, b[name]) {
						t.Errorf("%s: %s differs from the one compiled alone", where, name)
					}
				}
			}
		}
		// The layered compiles shared one library, of the jars.
		if len(ls.list) != 1 {
			t.Errorf("%s: %d shared libraries, want 1", mode, len(ls.list))
		}
		ls.Close()
	}
}

// TestLibrariesJavaSources compiles modules of Java and Kotlin sources
// with shared Libraries: a Java class that names a Kotlin class of the
// module sees that module's, not the last one's or none, and the jars'
// library is shared.
func TestLibrariesJavaSources(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	ls := &Libraries{}
	defer ls.Close()
	for i, s := range []struct{ java, kotlin, err string }{
		{"public class J extends K { public static <V> Mono<V> of(Mono<? extends V> m) { return null; } }",
			"interface Mono<E>\nopen class K { open fun f(m: Mono<String>) = 1 }\nval x: Int = J().f(J.of<String>(null))\nfun g(m: Mono<Int>): Mono<Int> = J.of(m)\n", ""},
		{"public class J extends K { }", "open class K { fun f() = \"s\" }\nval x: String = J().f()\n", ""},
		{"public class J extends K { }", "open class K { fun f() = 1 }\nval x: String = J().f()\n", "mismatch"},
		{"public class J { }", "class K\nval x = J().f()\n", "unresolved"},
	} {
		dir := t.TempDir()
		java, kotlin := filepath.Join(dir, "J.java"), filepath.Join(dir, "k.kt")
		if err := errors.Join(os.WriteFile(java, []byte(s.java), 0o644), os.WriteFile(kotlin, []byte(s.kotlin), 0o644)); err != nil {
			t.Fatal(err)
		}
		err := Compile([]string{kotlin, java}, Options{OutDir: filepath.Join(dir, "out"), Jobs: 2, ClassPath: []string{lib}, Libraries: ls})
		if (err == nil) != (s.err == "") || err != nil && !strings.Contains(err.Error(), s.err) {
			t.Errorf("module %d: error %v, want %q", i, err, s.err)
		}
	}
	if len(ls.list) != 1 {
		t.Errorf("%d shared libraries, want 1", len(ls.list))
	}
}

// TestLibraryKeySettings checks that the settings a library reads its
// classes by, -api-version's, -Xjsr305's and -Xjspecify-annotations',
// are part of its key, and
// that kotlinc's defaults spelled out are as if left out.
func TestLibraryKeySettings(t *testing.T) {
	strict, _, _ := check.ParseJSR305([]string{"strict"})
	warn, _, _ := check.ParseJSR305([]string{"warn"})
	base := libraryKey(Options{NoJDK: true}, nil)
	for _, opts := range []Options{{NoJDK: true, APIVersion: "2.3"}, {NoJDK: true, JSR305: strict}, {NoJDK: true, JSpecify: check.LevelWarn}, {NoJDK: true, JSpecify: check.LevelIgnore}} {
		if libraryKey(opts, nil) == base {
			t.Errorf("%+v: same key as the defaults", opts)
		}
	}
	if libraryKey(Options{NoJDK: true, JSR305: warn}, nil) != base {
		t.Error("-Xjsr305=warn: not the defaults' key")
	}
	if libraryKey(Options{NoJDK: true, JSpecify: check.LevelStrict}, nil) != base {
		t.Error("-Xjspecify-annotations=strict: not the defaults' key")
	}
}
