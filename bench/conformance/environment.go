package main

import (
	"archive/zip"
	"fmt"
	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/kmeta"
)

// minimalStdlibNames are the top-level functions and properties of the
// minimal standard library that kotlinc's test infrastructure compiles the
// tests without WITH_STDLIB against (libraries/stdlib/jvm-minimal-for-test:
// Standard.kt, Library.kt, the array factories and intrinsics, contracts,
// contextOf, enumEntries, its atomics' updates and its Throwable
// extensions).
var minimalStdlibNames = map[string]bool{
	"run": true, "let": true, "also": true, "apply": true, "with": true,
	"takeIf": true, "takeUnless": true, "repeat": true, "TODO": true,
	"toString": true, "plus": true, "arrayOf": true, "arrayOfNulls": true,
	"emptyArray": true, "doubleArrayOf": true, "floatArrayOf": true,
	"longArrayOf": true, "intArrayOf": true, "charArrayOf": true,
	"shortArrayOf": true, "byteArrayOf": true, "booleanArrayOf": true,
	"enumEntries": true, "contract": true, "contextOf": true, "context": true,
	"printStackTrace": true, "stackTraceToString": true, "addSuppressed": true,
	"suppressedExceptions": true, "update": true, "fetchAndUpdate": true,
	"updateAndFetch": true, "updateAt": true, "fetchAndUpdateAt": true,
	"updateAndFetchAt": true,
}

// minimalStdlibPackages are the packages of the built-in declarations and
// the minimal standard library (see minimalStdlibNames): a test without
// WITH_STDLIB can import from these with kotlinc, but not from the full
// standard library's others, such as kotlin.math.
var minimalStdlibPackages = map[string]bool{
	"kotlin": true, "kotlin.annotation": true, "kotlin.collections": true,
	"kotlin.coroutines": true, "kotlin.coroutines.intrinsics": true,
	"kotlin.internal": true, "kotlin.ranges": true, "kotlin.reflect": true,
	"kotlin.jvm": true, "kotlin.jvm.functions": true, "kotlin.jvm.internal": true,
	"kotlin.contracts": true, "kotlin.enums": true, "kotlin.concurrent.atomics": true,
}

// mockJDKMissing are the packages of the JDK that the test
// infrastructure's mock JDK (compiler/testData/mockJDK), which a test
// without FULL_JDK compiles against, doesn't have: those Java 8 added.
var mockJDKMissing = map[string]bool{"java.util.function": true, "java.util.stream": true, "java.time": true}

// mockJDKClasses are the classes of the mock JDK that a test without
// FULL_JDK sees otherwise than the JDK's: java.lang.Deprecated, whose
// elements since and forRemoval Java 9 added, so that an argument of
// @java.lang.Deprecated(x) is one too many, as the tests expect
// (annotations/AmbigiousAnnotationConstructor.kt). writeMockJDKClasses
// copies them out of the mock JDK, before the JDK on such a test's class
// path.
var mockJDKClasses = []string{"java/lang/Deprecated"}

// mockJDKJar is the mock JDK of the test infrastructure, in the
// checkout of JetBrains/kotlin.
const mockJDKJar = "third-party/mockJDKs/mockJDK/jre/lib/rt.jar"

// writeMockJDKClasses writes the mockJDKClasses of the checkout kotlin's
// mock JDK into the directory out.
func writeMockJDKClasses(kotlin, out string) error {
	z, err := zip.OpenReader(filepath.Join(kotlin, mockJDKJar))
	if err != nil {
		return fmt.Errorf("the mock JDK: %w", err)
	}
	defer z.Close()
	for _, cls := range mockJDKClasses {
		r, err := z.Open(cls + ".class")
		if err != nil {
			return fmt.Errorf("the mock JDK: %w", err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			return err
		}
		p := filepath.Join(out, filepath.FromSlash(cls)+".class")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// mockJDKMissingMembers are the names of the members of the JDK's
// classes that the mock JDK doesn't have, as Kotlin reads them: those
// Java 8 added to classes it has, Method.getParameters() (parameters).
var mockJDKMissingMembers = map[string]bool{"parameters": true}

// stdlibOnlyNames returns the names of the top-level functions and
// properties of kotlin-stdlib.jar, read from its file facades' Kotlin
// metadata (inline-only ones, such as println, are private in their class
// files), less those of the minimal standard library
// (minimalStdlibNames): the top-level declarations a test without
// WITH_STDLIB doesn't have with kotlinc, but has with kc, which gets the
// full standard library. It also returns the packages of the standard
// library that the minimal one doesn't have (minimalStdlibPackages).
func stdlibOnlyNames(jar string) (map[string]bool, map[string]bool, error) {
	z, err := zip.OpenReader(jar)
	if err != nil {
		return nil, nil, err
	}
	defer z.Close()
	names, packages := map[string]bool{}, map[string]bool{}
	for _, f := range z.File {
		cls, ok := strings.CutSuffix(f.Name, ".class")
		if !ok || !strings.HasPrefix(cls, "kotlin/") {
			continue
		}
		if pkg := strings.ReplaceAll(cls[:strings.LastIndexByte(cls, '/')], "/", "."); !minimalStdlibPackages[pkg] {
			packages[pkg] = true
		}
		simple := cls[strings.LastIndexByte(cls, '/')+1:]
		if !strings.HasSuffix(simple, "Kt") && !strings.Contains(simple, "Kt__") {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return nil, nil, err
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			return nil, nil, err
		}
		info, err := classfile.Parse(data)
		if err != nil || info.Kotlin == nil {
			continue
		}
		p, err := kmeta.ReadPackage(info.Kotlin)
		if err != nil {
			continue
		}
		funcs, props, _ := p.Names()
		for _, n := range append(funcs, props...) {
			names[n] = true
		}
	}
	for n := range minimalStdlibNames {
		delete(names, n)
	}
	return names, packages, nil
}

// importedPrefix returns the path of the import on line up to and with
// its segment elem, kotlin.math of import kotlin.math.* and math, or "".
func importedPrefix(line, elem string) string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(line), "import ")
	if !ok {
		return ""
	}
	var path []string
	for _, seg := range strings.Split(strings.Fields(rest)[0], ".") {
		seg = strings.Trim(seg, "`;")
		path = append(path, seg)
		if seg == elem {
			return strings.Join(path, ".")
		}
	}
	return ""
}

// environment reports whether the expected error e, which kc didn't
// report on its line, is one that only the standard library kc gets
// keeps it from: the test has no WITH_STDLIB, which gives kotlinc the
// minimal standard library, and e is an unsigned literal, or an
// unresolved name the full standard library declares at the top level
// and the minimal one doesn't, such as println, listOf or Comparable's
// rangeTo (..), an index operator only the full one declares for its
// type (MutableMap.set), or an import of a package only it has. Or the
// test is compiled against the mock JDK, without FULL_JDK, and e is an
// import of a package the mock JDK doesn't have, or an unresolved name of
// a member it doesn't have.
func (dt *diagTest) environment(e mark) bool {
	if e.name == "UNRESOLVED_IMPORT" && dt.mockJDK && mockJDKMissing[e.imported] {
		return true
	}
	if e.name == "UNRESOLVED_REFERENCE" && dt.mockJDK && mockJDKMissingMembers[e.text] {
		return true
	}
	if dt.stdlibOnly == nil {
		return false
	}
	switch e.name {
	case "UNRESOLVED_IMPORT":
		return dt.stdlibOnlyPackages[e.imported]
	case "NO_GET_METHOD":
		return dt.stdlibOnly["get"]
	case "NO_SET_METHOD":
		return dt.stdlibOnly["set"]
	case "UNSIGNED_LITERAL_WITHOUT_DECLARATIONS_ON_CLASSPATH":
		return true
	case "UNRESOLVED_REFERENCE":
		name := e.text
		switch name {
		case "..":
			name = "rangeTo"
		case "..<":
			name = "rangeUntil"
		}
		return dt.stdlibOnly[name]
	}
	return false
}

// builtinsOnlyClass reports whether the class file cls (an internal
// name) is of a package whose classes the minimal standard library has
// only as built-ins, in its .kotlin_builtins files, without class files:
// kotlin.reflect, whose built-ins declare less than its class files do,
// such as KCallable without call(), as kotlinc reads them.
func builtinsOnlyClass(cls string) bool {
	rest, ok := strings.CutPrefix(cls, "kotlin/reflect/")
	return ok && !strings.Contains(rest, "/")
}

// nonMinimalClasses are the classes of the minimal standard library's
// packages that it doesn't have, beside the unsigned types
// (unsignedClass): Tuples.kt's, which kotlinc doesn't resolve without
// WITH_STDLIB (tests/topLevelDestructuring.kt's Pair).
var nonMinimalClasses = map[string]bool{"kotlin/Pair": true, "kotlin/Triple": true}

// unsignedClass reports whether the class file cls (an internal name) is
// one of the standard library's unsigned types, their arrays, ranges and
// functions, which the minimal standard library doesn't have.
func unsignedClass(cls string) bool {
	simple := cls[strings.LastIndexByte(cls, '/')+1:]
	switch {
	case strings.HasPrefix(cls, "kotlin/U") && !strings.Contains(cls[len("kotlin/"):], "/"):
		for _, u := range []string{"UByte", "UShort", "UInt", "ULong", "UnsignedKt"} {
			if strings.HasPrefix(simple, u) {
				return true
			}
		}
	case strings.HasPrefix(cls, "kotlin/ranges/U"):
		return true
	case strings.HasPrefix(cls, "kotlin/collections/unsigned/"), cls == "kotlin/collections/UArraySortingKt":
		return true
	}
	return false
}

// minimalStdlibClass reports whether the class file cls (an internal
// name) is in a package of the minimal standard library
// (minimalStdlibPackages), or in one of the runtime's that the code kc
// writes uses, kotlin.coroutines.jvm.internal. A class of another
// package, kotlin.properties.ReadOnlyProperty, would make the package
// one an import may name.
func minimalStdlibClass(cls string) bool {
	i := strings.LastIndexByte(cls, '/')
	if i < 0 || !strings.HasPrefix(cls, "kotlin/") {
		return true
	}
	pkg := cls[:i]
	return minimalStdlibPackages[strings.ReplaceAll(pkg, "/", ".")] || strings.Contains(pkg+"/", "/internal/")
}

// writeMinimalStdlib writes to out a copy of the standard library jar
// that stands for the minimal standard library kotlinc's test
// infrastructure compiles a test without WITH_STDLIB against
// (libraries/stdlib/jvm-minimal-for-test). That one has the built-in
// classes (its .kotlin_builtins are the full standard library's) and a few
// source files' top-level declarations: Standard.kt, the array factories,
// contracts, contextOf, enumEntries, its atomics' updates and its
// Throwable extensions (minimalStdlibNames). The copy keeps the classes
// but the unsigned types, which the minimal one doesn't declare, those
// of the packages it doesn't have (minimalStdlibClass) and those it has
// only as built-ins (builtinsOnlyClass), and of the file
// facades and multi-file parts only those whose public top-level
// functions and properties are all the minimal one's, and the multi-file
// facades of the parts it keeps, which its module files list
// (minimalModule). So a test resolves what kotlinc resolves: not listOf,
// nor the stdlib's extensions that would take the place of an
// inapplicable member, as Collection.containsAll or Map.get, nor an
// import of kotlin.math. It returns the facades and parts it kept.
func writeMinimalStdlib(jar, out string) ([]string, error) {
	z, err := zip.OpenReader(jar)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	type entry struct {
		f    *zip.File
		data []byte
		meta *classfile.KotlinMeta
	}
	var entries []entry
	keptParts := map[string]bool{} // multi-file facades with a kept part
	var kept []string
	for _, f := range z.File {
		e := entry{f: f}
		cls, isClass := strings.CutSuffix(f.Name, ".class")
		if isClass && (unsignedClass(cls) || nonMinimalClasses[cls] || builtinsOnlyClass(cls) || !minimalStdlibClass(cls)) {
			continue
		}
		if dir, ok := strings.CutSuffix(f.Name, "/"); ok && !minimalStdlibClass(dir+"/C") {
			continue
		}
		if isClass {
			r, err := f.Open()
			if err != nil {
				return nil, err
			}
			e.data, err = io.ReadAll(r)
			r.Close()
			if err != nil {
				return nil, err
			}
			if info, err := classfile.Parse(e.data); err == nil && info.Kotlin != nil {
				e.meta = info.Kotlin
			}
			if m := e.meta; m != nil && (m.K == 2 || m.K == 5) {
				if !minimalFacade(m) {
					continue
				}
				kept = append(kept, cls)
				if m.K == 5 {
					keptParts[m.XS] = true
				}
			}
		}
		entries = append(entries, e)
	}
	w, err := os.Create(out)
	if err != nil {
		return nil, err
	}
	zw := zip.NewWriter(w)
	for _, e := range entries {
		if e.meta != nil && e.meta.K == 4 && !keptParts[strings.TrimSuffix(e.f.Name, ".class")] {
			continue
		}
		if strings.HasSuffix(e.f.Name, "/") {
			// A directory, whose deflated empty data Copy can't write.
			if _, err := zw.Create(e.f.Name); err != nil {
				w.Close()
				return nil, err
			}
			continue
		}
		if strings.HasPrefix(e.f.Name, "META-INF/") && strings.HasSuffix(e.f.Name, ".kotlin_module") {
			data, err := minimalModule(e.f, kept)
			if err == nil {
				var fw io.Writer
				if fw, err = zw.Create(e.f.Name); err == nil {
					_, err = fw.Write(data)
				}
			}
			if err != nil {
				w.Close()
				return nil, err
			}
			continue
		}
		if e.data == nil {
			if err := zw.Copy(e.f); err != nil {
				w.Close()
				return nil, err
			}
			continue
		}
		fw, err := zw.Create(e.f.Name)
		if err == nil {
			_, err = fw.Write(e.data)
		}
		if err != nil {
			w.Close()
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		w.Close()
		return nil, err
	}
	return kept, w.Close()
}

// minimalModule returns the module file f of the standard library with
// only the file facades and multi-file parts kept lists, by internal
// name, and its packages that have one: the packages a module file
// lists are ones an import may name.
func minimalModule(f *zip.File, kept []string) ([]byte, error) {
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(r)
	r.Close()
	if err != nil {
		return nil, err
	}
	m, err := kmeta.ReadModule(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", f.Name, err)
	}
	simple := func(n string) string { return n[strings.LastIndexByte(n, '/')+1:] }
	keep := map[string]bool{}
	for _, k := range kept {
		keep[k] = true
	}
	parts := map[string][]kmeta.ModulePart{}
	for pkg, ps := range m.Packages {
		for _, p := range ps {
			// A part whose JVM package is the package's, as WriteModule
			// writes them.
			if !keep[p.Class] || p.Class[:max(strings.LastIndexByte(p.Class, '/'), 0)] != strings.ReplaceAll(pkg, ".", "/") {
				continue
			}
			mp := kmeta.ModulePart{Name: simple(p.Class)}
			if p.Facade != "" {
				mp.Facade = simple(p.Facade)
			}
			parts[pkg] = append(parts[pkg], mp)
		}
	}
	return kmeta.WriteModule(parts, m.OptionalAnnotations, langfeat.Latest), nil
}

// minimalFacade reports whether the file facade or multi-file part m
// declares only top-level functions and properties of the minimal
// standard library, as far as they are public: its private and internal
// helpers don't count.
func minimalFacade(m *classfile.KotlinMeta) bool {
	p, err := kmeta.ReadPackage(m)
	if err != nil {
		return false
	}
	funcs, props, _ := p.Names()
	for _, n := range funcs {
		if minimalStdlibNames[n] {
			continue
		}
		fs, err := p.Functions(n)
		if err != nil {
			return false
		}
		for _, f := range fs {
			if v := f.Flags.Visibility(); v == kmeta.Public || v == kmeta.Protected {
				return false
			}
		}
	}
	for _, n := range props {
		if minimalStdlibNames[n] {
			continue
		}
		ps, err := p.Properties(n)
		if err != nil {
			return false
		}
		for _, q := range ps {
			if v := q.Flags.Visibility(); v == kmeta.Public || v == kmeta.Protected {
				return false
			}
		}
	}
	return true
}
