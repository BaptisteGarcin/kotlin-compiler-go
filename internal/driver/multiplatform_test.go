package driver

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/check"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// TestFragmentArgs checks how kotlinc's fragment flags make fragments.
func TestFragmentArgs(t *testing.T) {
	var a FragmentArgs
	for _, err := range []error{a.Names("common,jvm"), a.Sources("common:src/./c.kt,jvm:j.kt"), a.Refines("jvm:common")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := a.Fragments()
	if err != nil {
		t.Fatal(err)
	}
	want := []check.Fragment{{Name: "common", Paths: []string{"src/c.kt"}}, {Name: "jvm", Paths: []string{"j.kt"}, Refines: []string{"common"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("fragments = %+v, want %+v", got, want)
	}

	var c FragmentArgs
	if err := c.Common("c.kt"); err != nil {
		t.Fatal(err)
	}
	got, err = c.Fragments()
	if err != nil {
		t.Fatal(err)
	}
	want = []check.Fragment{{Name: "common", Paths: []string{"c.kt"}}, {Name: "platform", Refines: []string{"common"}, Rest: true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("common sources = %+v, want %+v", got, want)
	}

	for _, set := range []func(*FragmentArgs) error{
		func(a *FragmentArgs) error { return a.Sources("nocolon") },
		func(a *FragmentArgs) error { return a.Refines("jvm:") },
		func(a *FragmentArgs) error {
			a.Names("jvm")
			a.Refines("jvm:common")
			_, err := a.Fragments()
			return err
		},
		func(a *FragmentArgs) error { a.Sources("jvm:j.kt"); _, err := a.Fragments(); return err },
	} {
		if set(&FragmentArgs{}) == nil {
			t.Errorf("no error for a bad flag")
		}
	}
}

// TestFragments compiles a multiplatform module of two fragments: the
// common one's expect declarations are matched with the platform's actual
// ones, and its files see only the expect declarations.
func TestFragments(t *testing.T) {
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
	compile := func(common, platform string) error {
		c, p := write("common.kt", common), write("platform.kt", platform)
		fs := []check.Fragment{{Name: "common", Paths: []string{c}}, {Name: "jvm", Paths: []string{p}, Refines: []string{"common"}}}
		return Compile([]string{c, p}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}, MultiPlatform: true, Fragments: fs})
	}
	common := `expect class C() {
    fun o(): String
}
expect fun k(): String
fun ok() = C().o() + k()
`
	if err := compile(common, `actual class C {
    actual fun o() = "O"
    fun platformOnly() = 1
}
actual fun k() = "K"
`); err != nil {
		t.Fatalf("compile: %v", err)
	}

	for _, tc := range []struct{ common, platform, want string }{
		// The common fragment doesn't see the platform's members.
		{common + "fun bad() = C().platformOnly()\n", `actual class C {
    actual fun o() = "O"
    fun platformOnly() = 1
}
actual fun k() = "K"
`, "common.kt:6:17: unresolved reference: platformOnly"},
		{common, `actual class C {
    actual fun o() = "O"
}
actual fun k() = "K"
actual fun extra() = 1
`, "platform.kt:5:12: actual function 'extra' has no corresponding 'expect' declaration"},
		{common, `actual class C {
    actual fun o() = "O"
}
actual fun k() = 1
`, "platform.kt:4:12: the return type of actual function 'k' is different"},
		{common, `actual class C {
    actual fun o() = "O"
}
`, "common.kt:4:1: expected 'k' has no actual declaration"},
	} {
		err := compile(tc.common, tc.platform)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("platform:\n%s\nerror %v, want %q", tc.platform, err, tc.want)
		}
	}
}

// TestExpectActualClassesInBeta checks that each fragment's expect and
// actual classes are warned of as in Beta, as kotlinc does, unless
// -Xexpect-actual-classes is given.
func TestExpectActualClassesInBeta(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	tmp := t.TempDir()
	c, p := filepath.Join(tmp, "common.kt"), filepath.Join(tmp, "platform.kt")
	os.WriteFile(c, []byte("expect class C {\n    class Nested\n}\nexpect class A\nexpect fun f()\n"), 0o644)
	os.WriteFile(p, []byte("actual class C {\n    actual class Nested\n}\nactual typealias A = Impl\nclass Impl\nactual fun f() {}\n"), 0o644)
	fs := []check.Fragment{{Name: "common", Paths: []string{c}}, {Name: "jvm", Paths: []string{p}, Refines: []string{"common"}}}
	for _, stable := range []bool{false, true} {
		var warns []*syntax.Error
		err := compile([]string{c, p}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}, MultiPlatform: true, Fragments: fs, ExpectActualClasses: stable}, &warns)
		if err != nil {
			t.Fatalf("compile: %v", err)
		}
		var got []string
		for _, w := range warns {
			if w.Name == "EXPECT_ACTUAL_CLASSIFIERS_ARE_IN_BETA_WARNING" {
				got = append(got, fmt.Sprintf("%s:%d:%d", filepath.Base(w.File), w.Pos.Line, w.Pos.Col))
			}
		}
		slices.Sort(got)
		want := []string{"common.kt:1:1", "common.kt:2:11", "common.kt:4:1", "platform.kt:1:1", "platform.kt:2:5", "platform.kt:4:1"}
		if stable {
			want = nil
		}
		if !slices.Equal(got, want) {
			t.Errorf("-Xexpect-actual-classes %v: warnings at %v, want %v", stable, got, want)
		}
	}
}

// TestActualIgnorability checks that an actual declaration whose return
// value status doesn't match its expect declaration's is warned of, as
// kotlinc does: on the member, or on the class for an inherited one.
func TestActualIgnorability(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	tmp := t.TempDir()
	c, p := filepath.Join(tmp, "common.kt"), filepath.Join(tmp, "platform.kt")
	os.WriteFile(c, []byte(`@file:MustUseReturnValues
expect class C() {
    fun x(): String
    fun u()
}
expect class D() {
    fun y(): String
}
expect fun f(): String
@IgnorableReturnValue expect fun g(): String
`), 0o644)
	os.WriteFile(p, []byte(`@MustUseReturnValues
actual class C actual constructor() {
    @IgnorableReturnValue actual fun x(): String = ""
    @IgnorableReturnValue actual fun u() {}
}
@MustUseReturnValues
open class Base {
    @IgnorableReturnValue fun y(): String = ""
}
@MustUseReturnValues
actual class D : Base()
actual fun f(): String = ""
actual fun g(): String = ""
`), 0o644)
	fs := []check.Fragment{{Name: "common", Paths: []string{c}}, {Name: "jvm", Paths: []string{p}, Refines: []string{"common"}}}
	var warns []*syntax.Error
	if err := compile([]string{c, p}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}, MultiPlatform: true, Fragments: fs, ExpectActualClasses: true, ReturnValues: check.ReturnValueCheck}, &warns); err != nil {
		t.Fatalf("compile: %v", err)
	}
	var got []string
	for _, w := range warns {
		if w.Name == "ACTUAL_IGNORABILITY_NOT_MATCH_EXPECT" {
			got = append(got, fmt.Sprintf("%s:%d:%d", filepath.Base(w.File), w.Pos.Line, w.Pos.Col))
		}
	}
	slices.Sort(got)
	// x is ignorable for a must-use expect, as is D's inherited y, and f
	// is unspecified; u returns Unit, and g may be unspecified.
	want := []string{"platform.kt:11:14", "platform.kt:12:12", "platform.kt:3:38"}
	if !slices.Equal(got, want) {
		t.Errorf("warnings at %v, want %v", got, want)
	}
}

func TestActualAnnotationsNotMatchExpect(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	tmp := t.TempDir()
	c, p := filepath.Join(tmp, "common.kt"), filepath.Join(tmp, "platform.kt")
	os.WriteFile(c, []byte(`annotation class Ann(val s: String = "")
@Ann expect class Same
@Ann expect class Missing
@Ann("1" + "2") expect fun folded()
@Ann("a") expect fun differs()
expect class Members {
    @Ann fun m()
}
@Ann expect class ViaAlias
@Deprecated("x") expect fun skipped()
expect fun param(@Ann x: Int)
`), 0o644)
	os.WriteFile(p, []byte(`@Ann actual class Same
actual class Missing
@Ann("12") actual fun folded() {}
@Ann("b") actual fun differs() {}
actual class Members {
    actual fun m() {}
}
class Impl
actual typealias ViaAlias = Impl
actual fun skipped() {}
actual fun param(x: Int) {}
`), 0o644)
	fs := []check.Fragment{{Name: "common", Paths: []string{c}}, {Name: "jvm", Paths: []string{p}, Refines: []string{"common"}}}
	var warns []*syntax.Error
	if err := compile([]string{c, p}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}, MultiPlatform: true, Fragments: fs, ExpectActualClasses: true}, &warns); err != nil {
		t.Fatalf("compile: %v", err)
	}
	var got []string
	for _, w := range warns {
		if w.Name == "ACTUAL_ANNOTATIONS_NOT_MATCH_EXPECT" {
			got = append(got, fmt.Sprintf("%s:%d:%d", filepath.Base(w.File), w.Pos.Line, w.Pos.Col))
		}
	}
	slices.Sort(got)
	want := []string{"platform.kt:11:1", "platform.kt:2:1", "platform.kt:4:11", "platform.kt:6:5", "platform.kt:9:1"}
	if !slices.Equal(got, want) {
		t.Errorf("warnings at %v, want %v", got, want)
	}
}

// TestActualAnnotationsOfJavaAlias checks the arguments of the
// annotations of a Java class that an actual typealias names against the
// expect class's, as K2 does: a different constant is
// ACTUAL_ANNOTATIONS_NOT_MATCH_EXPECT, the same one, a folded one or an
// array's elements aren't
// (multiplatform/actualAnnotationsNotMatchExpect/typealiasToJavaWithAnnotationArgument.kt).
func TestActualAnnotationsOfJavaAlias(t *testing.T) {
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
	c := write("common.kt", `expect annotation class Ann(val p: Int)
annotation class Arr(vararg val v: String)
@Ann(p = 1) expect class Differs
@Ann(p = 3) expect class Same
@Arr("a", "b") expect class SameArray
@Arr("a") expect class OtherArray
`)
	p := write("platform.kt", `actual annotation class Ann actual constructor(actual val p: Int)
actual typealias Differs = DiffersImpl
actual typealias Same = SameImpl
actual typealias SameArray = SameArrayImpl
actual typealias OtherArray = OtherArrayImpl
`)
	js := []string{
		write("DiffersImpl.java", "@Ann(p = 2) public class DiffersImpl {}\n"),
		write("SameImpl.java", "@Ann(p = 1 + 2) public class SameImpl {}\n"),
		write("SameArrayImpl.java", "@Arr(v = {\"a\", \"b\"}) public class SameArrayImpl {}\n"),
		write("OtherArrayImpl.java", "@Arr(v = \"b\") public class OtherArrayImpl {}\n"),
	}
	fs := []check.Fragment{{Name: "common", Paths: []string{c}}, {Name: "jvm", Paths: []string{p}, Refines: []string{"common"}}}
	var warns []*syntax.Error
	if err := compile(append([]string{c, p}, js...), Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}, MultiPlatform: true, Fragments: fs, ExpectActualClasses: true}, &warns); err != nil {
		t.Fatalf("compile: %v", err)
	}
	var got []string
	for _, w := range warns {
		if w.Name == "ACTUAL_ANNOTATIONS_NOT_MATCH_EXPECT" {
			got = append(got, fmt.Sprintf("%s:%d:%d", filepath.Base(w.File), w.Pos.Line, w.Pos.Col))
		}
	}
	slices.Sort(got)
	if want := []string{"platform.kt:2:1", "platform.kt:5:1"}; !slices.Equal(got, want) {
		t.Errorf("warnings at %v, want %v", got, want)
	}
}

// TestOptionalExpectationAcrossModules compiles a multiplatform module
// whose common code declares annotation classes marked
// @OptionalExpectation, one without an actual class, and then a module
// whose common code uses that one: kc writes it in the first module's
// .kotlin_module file, as kotlinc does, and reads it from there.
func TestOptionalExpectationAcrossModules(t *testing.T) {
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
	c := write("expected.kt", `package a

@OptionalExpectation
expect annotation class A(val x: Int)

@OptionalExpectation
expect annotation class B(val s: String) {
    @OptionalExpectation
    annotation class C(val a: Boolean)
}
`)
	l := write("library.kt", "package a\n\nactual annotation class A(actual val x: Int)\n")
	libOut := t.TempDir()
	fs := []check.Fragment{{Name: "common", Paths: []string{c}}, {Name: "jvm", Paths: []string{l}, Refines: []string{"common"}}}
	if err := Compile([]string{c, l}, Options{OutDir: libOut, Jobs: 1, ClassPath: []string{lib}, MultiPlatform: true, Fragments: fs,
		ModuleName: "library", OptIns: []string{"kotlin.ExperimentalMultiplatform"}}); err != nil {
		t.Fatalf("compile library: %v", err)
	}
	if _, err := os.Stat(filepath.Join(libOut, "a", "B.class")); err == nil {
		t.Errorf("a/B.class written for an optional expectation without an actual class")
	}
	use := func(annotation string) error {
		c2 := write("common2.kt", "package usage\n\nimport a.B\n\n"+annotation+"\nfun ok() = \"OK\"\n")
		m := write("main.kt", "package usage\n\nimport a.A\n\n@A(42)\nfun box(): String = ok()\n")
		fs := []check.Fragment{{Name: "common2", Paths: []string{c2}}, {Name: "main", Paths: []string{m}, Refines: []string{"common2"}}}
		return Compile([]string{c2, m}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib, libOut}, MultiPlatform: true, Fragments: fs})
	}
	if err := use("@B(\"OK\")\n@B.C(true)"); err != nil {
		t.Fatalf("compile the module that uses it: %v", err)
	}
	if err := use("@Unknown(\"OK\")"); err == nil || !strings.Contains(err.Error(), "unresolved reference: Unknown") {
		t.Errorf("an unknown annotation: error %v, want unresolved reference", err)
	}
}

// TestHiddenActual checks that an actual function deprecated with level
// HIDDEN, whose expect function isn't, is visible to common code, which
// calls the expect function in K2, and not to the platform's.
func TestHiddenActual(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	tmp := t.TempDir()
	c, p := filepath.Join(tmp, "common.kt"), filepath.Join(tmp, "platform.kt")
	os.WriteFile(c, []byte("expect fun warn(): String\nexpect fun error(): String\nexpect fun hidden(): String\nfun common() = warn() + error() + hidden()\n"), 0o644)
	actuals := `@Deprecated("", level = DeprecationLevel.WARNING)
actual fun warn(): String = "O"
@Deprecated("", level = DeprecationLevel.ERROR)
actual fun error(): String = "K"
@Deprecated("", level = DeprecationLevel.HIDDEN)
actual fun hidden(): String = ""
`
	fs := []check.Fragment{{Name: "common", Paths: []string{c}}, {Name: "jvm", Paths: []string{p}, Refines: []string{"common"}}}
	for _, tc := range []struct{ platform, want string }{
		{actuals + "fun box() = common()\n", ""},
		{actuals + "fun box() = hidden()\n", "platform.kt:7:13: unresolved reference: hidden"},
	} {
		os.WriteFile(p, []byte(tc.platform), 0o644)
		var warns []*syntax.Error
		err := compile([]string{c, p}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}, MultiPlatform: true, Fragments: fs}, &warns)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("compile: %v", err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("error %v, want %q", err, tc.want)
		}
		for _, w := range warns {
			if strings.HasPrefix(w.Name, "DEPRECATION") && filepath.Base(w.File) == "common.kt" {
				t.Errorf("warning in common code: %v", w)
			}
		}
	}
}

// TestExpectSupertypeEquals checks that a == b doesn't smart cast b in
// common code where a's class extends an expect class, whose actual class
// may override equals, as K2 has it.
func TestExpectSupertypeEquals(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	tmp := t.TempDir()
	c, p := filepath.Join(tmp, "common.kt"), filepath.Join(tmp, "platform.kt")
	os.WriteFile(c, []byte(`expect open class A()
class C : A() {
    fun c() = Unit
}
fun test(a: C, x: Any?) {
    if (a == x) {
        x.c()
    }
}
`), 0o644)
	os.WriteFile(p, []byte("actual open class A actual constructor()\n"), 0o644)
	fs := []check.Fragment{{Name: "common", Paths: []string{c}}, {Name: "jvm", Paths: []string{p}, Refines: []string{"common"}}}
	err := Compile([]string{c, p}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}, MultiPlatform: true, Fragments: fs})
	if want := "common.kt:7:11: unresolved reference: c"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error %v, want %q", err, want)
	}
}

// TestExpectGetOfCharSequence checks the matching of an expect function
// get(index: Int): Char with an actual class that inherits a Java class's
// own get(int) and charAt(int), CharSequence's get: AMBIGUOUS_ACTUALS, or
// for an override ACCIDENTAL_OVERRIDE_CLASH_BY_JVM_SIGNATURE, as kotlinc
// reports; and with one that inherits only charAt, or a Kotlin override
// of get, which match.
func TestExpectGetOfCharSequence(t *testing.T) {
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
	a := write("A.java", `abstract public class A implements CharSequence {
    public final int length() { return 0; }
    public char charAt(int index) { return ' '; }
    public char get(int index) { return 'X'; }
}
`)
	j := write("J.java", `abstract public class J implements CharSequence {
    public final int length() { return 0; }
    public char charAt(int index) { return ' '; }
}
`)
	for _, tc := range []struct{ common, platform, want string }{
		{"expect abstract class B() {\n    fun get(index: Int): Char\n}\n", "actual abstract class B : A()\n",
			"common.kt:2:9: 'get' has several compatible actual declarations"},
		{"expect abstract class B() {\n    open fun get(index: Int): Char\n}\nexpect abstract class KA : B {\n    override fun get(index: Int): Char\n}\n",
			"actual abstract class B : A()\nactual abstract class KA : B()\n",
			"common.kt:5:18: this function accidentally overrides both 'get' defined in 'A' and a renamed function 'charAt' defined in 'A'"},
		{"expect abstract class B() {\n    fun get(index: Int): Char\n}\n", "actual abstract class B : J()\n", ""},
		{"expect abstract class B() {\n    fun get(index: Int): Char\n}\n",
			"abstract class K : CharSequence {\n    override fun get(index: Int): Char = ' '\n}\nactual abstract class B : K()\n", ""},
	} {
		c, p := write("common.kt", tc.common), write("platform.kt", tc.platform)
		fs := []check.Fragment{{Name: "common", Paths: []string{c}}, {Name: "jvm", Paths: []string{p}, Refines: []string{"common"}}}
		err := Compile([]string{c, p, a, j}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}, MultiPlatform: true, Fragments: fs})
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("platform:\n%s\ncompile: %v", tc.platform, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("platform:\n%s\nerror %v, want %q", tc.platform, err, tc.want)
		}
	}
}

// TestNestedAliasesAndSyntaxErrors checks that an expect member's type
// written as a nested typealias matches the actual's expanded type, and
// that a module with a syntax error is still matched expect against
// actual, as kotlinc does.
func TestNestedAliasesAndSyntaxErrors(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	tmp := t.TempDir()
	c, b, p := filepath.Join(tmp, "common.kt"), filepath.Join(tmp, "broken.kt"), filepath.Join(tmp, "platform.kt")
	os.WriteFile(c, []byte(`open class IBase {
    typealias A = String
    open fun foo(a: A) {}
}
expect class Base : IBase {
    override fun foo(a: IBase.A)
}
expect class E {
    class I
}
`), 0o644)
	os.WriteFile(p, []byte(`actual class Base : IBase() {
    actual override fun foo(a: String) {}
}
class K {
    typealias I = Int
}
actual typealias E = K
`), 0o644)
	os.WriteFile(b, []byte("fun broken() {\n"), 0o644)
	for _, tc := range []struct {
		common []string
		want   []string
	}{
		{[]string{c}, []string{"platform.kt:7:8: actual typealias 'E' has a nested typealias"}},
		{[]string{c, b}, []string{"broken.kt:", "platform.kt:7:8: actual typealias 'E' has a nested typealias"}},
	} {
		fs := []check.Fragment{{Name: "common", Paths: tc.common}, {Name: "jvm", Paths: []string{p}, Refines: []string{"common"}}}
		err := Compile(append(tc.common, p), Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}, MultiPlatform: true, Fragments: fs})
		if err == nil {
			t.Errorf("%v: no error", tc.common)
			continue
		}
		t.Logf("%v", err)
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("error %v, want %q", err, w)
			}
		}
		if strings.Count(err.Error(), "platform.kt") != 1 {
			t.Errorf("error %v, want one error in platform.kt", err)
		}
	}
}

// TestCommonErrorsOfPlatformView checks that the platform view's errors
// in common code, which resolves against the actual declarations there
// and against the expect ones in K2, are left out where the module has
// another error, and stay where they would be its only ones, which code
// generation can't do without.
func TestCommonErrorsOfPlatformView(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	tmp := t.TempDir()
	c, p := filepath.Join(tmp, "common.kt"), filepath.Join(tmp, "platform.kt")
	os.WriteFile(c, []byte("expect fun f(a: Int)\nfun g() = f(a = 1)\n"), 0o644)
	fs := []check.Fragment{{Name: "common", Paths: []string{c}}, {Name: "jvm", Paths: []string{p}, Refines: []string{"common"}}}
	for _, tc := range []struct {
		platform     string
		want, absent string
	}{
		{"actual fun f(b: Int) {}\n", "common.kt:2:17: cannot find a parameter with this name: a", ""},
		{"actual fun f(b: Int) {}\nval x: Int = \"\"\n", "type mismatch: inferred type is String", "common.kt"},
	} {
		os.WriteFile(p, []byte(tc.platform), 0o644)
		err := Compile([]string{c, p}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}, MultiPlatform: true, Fragments: fs})
		switch {
		case err == nil || !strings.Contains(err.Error(), tc.want):
			t.Errorf("error %v, want %q", err, tc.want)
		case tc.absent != "" && strings.Contains(err.Error(), tc.absent):
			t.Errorf("error %v, want none in %s", err, tc.absent)
		}
	}
}

// TestExpectBackingField checks that an expect property's explicit
// backing field is reported on its expect modifier, as kotlinc reports it.
func TestExpectBackingField(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	c := filepath.Join(t.TempDir(), "common.kt")
	os.WriteFile(c, []byte("expect val numbers: List<Int>\n    field = mutableListOf()\n"), 0o644)
	err := Compile([]string{c}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}, MultiPlatform: true})
	if want := "common.kt:1:1: an expect property cannot have an explicit backing field"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error %v, want %q", err, want)
	}
}

// TestSeparateKmpMissingSupertype checks that under
// -Xseparate-kmp-compilation the classes of a declaration's receiver,
// parameters and result whose supertypes the class path lacks are
// MISSING_DEPENDENCY_SUPERCLASS, as K2 reports them in the separate
// scheme's platform compilation, and not without it.
func TestSeparateKmpMissingSupertype(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	tmp := t.TempDir()
	write := func(name, src string) string {
		p := filepath.Join(tmp, name)
		os.WriteFile(p, []byte(src), 0o644)
		return p
	}
	baseOut, libOut := filepath.Join(tmp, "base"), filepath.Join(tmp, "lib")
	if err := Compile([]string{write("base.kt", "interface Base\n")}, Options{OutDir: baseOut, Jobs: 1, ClassPath: []string{lib}}); err != nil {
		t.Fatal(err)
	}
	if err := Compile([]string{write("lib.kt", "interface Visible\nclass Lib : Visible, Base\n")}, Options{OutDir: libOut, Jobs: 1, ClassPath: []string{lib, baseOut}}); err != nil {
		t.Fatal(err)
	}
	app := write("app.kt", "fun Lib.use(lib: Lib): Lib = lib\n")
	if err := Compile([]string{app}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib, libOut}, MultiPlatform: true}); err != nil {
		t.Errorf("without -Xseparate-kmp-compilation: %v", err)
	}
	err := Compile([]string{app}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib, libOut}, MultiPlatform: true, SeparateKmp: true})
	for _, want := range []string{"app.kt:1:5: cannot access 'Base'", "app.kt:1:13: cannot access 'Base'", "app.kt:1:24: cannot access 'Base'"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error %v, want %q", err, want)
		}
	}
}

// TestCommonFileWarnings checks the warnings of common files: a modifier
// that another makes redundant on an expect declaration's member, which
// the fragment's view reports, and those of K2's platform checkers, which
// the whole module's view reports, where an expect class is its actual
// one: a call of an AtomicReference's compareAndSet with values without
// identity, through an expect class actualized by a typealias.
// TestCommonOverrideOfMustUseExpect checks that a common override of a
// member of a @MustUseReturnValues expect interface stays must-use in the
// platform module, whose actual interface isn't annotated, as K2 computes
// its status in the common module: b.foo() is RETURN_VALUE_NOT_USED in
// either, and b.bar(), the actual member, only in common code.
func TestCommonOverrideOfMustUseExpect(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	tmp := t.TempDir()
	c, p := filepath.Join(tmp, "common.kt"), filepath.Join(tmp, "platform.kt")
	os.WriteFile(c, []byte(`@MustUseReturnValues
expect interface A {
    fun foo(): String
    fun bar(): String
}
interface B : A {
    override fun foo(): String
}
`), 0o644)
	os.WriteFile(p, []byte(`actual interface A {
    actual fun foo(): String
    actual fun bar(): String
}
fun testPlatform(b: B) {
    b.foo()
    b.bar()
}
`), 0o644)
	fs := []check.Fragment{{Name: "common", Paths: []string{c}}, {Name: "jvm", Paths: []string{p}, Refines: []string{"common"}}}
	var warns []*syntax.Error
	if err := compile([]string{c, p}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}, MultiPlatform: true, Fragments: fs, ReturnValues: check.ReturnValueCheck}, &warns); err != nil {
		t.Fatalf("compile: %v", err)
	}
	var got []string
	for _, w := range warns {
		if w.Name == "RETURN_VALUE_NOT_USED" {
			got = append(got, fmt.Sprintf("%s:%d", filepath.Base(w.File), w.Pos.Line))
		}
	}
	if want := []string{"platform.kt:6"}; !slices.Equal(got, want) {
		t.Errorf("RETURN_VALUE_NOT_USED at %v, want %v", got, want)
	}
}

func TestCommonFileWarnings(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	tmp := t.TempDir()
	c, p := filepath.Join(tmp, "common.kt"), filepath.Join(tmp, "platform.kt")
	os.WriteFile(c, []byte(`expect interface E {
    open abstract fun x(): Int
}
expect class Ref<T>(value: T) {
    fun compareAndSet(expected: T, new: T): Boolean
}
fun use(r: Ref<Int>) = r.compareAndSet(1, 2)
`), 0o644)
	os.WriteFile(p, []byte(`actual interface E {
    actual fun x(): Int
}
actual typealias Ref<T> = java.util.concurrent.atomic.AtomicReference<T>
`), 0o644)
	fs := []check.Fragment{{Name: "common", Paths: []string{c}}, {Name: "jvm", Paths: []string{p}, Refines: []string{"common"}}}
	ws, err := CompileWarnings([]string{c, p}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}, MultiPlatform: true, Fragments: fs})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range ws {
		if filepath.Base(w.File) == "common.kt" && w.Name != "EXPECT_ACTUAL_CLASSIFIERS_ARE_IN_BETA_WARNING" {
			got = append(got, fmt.Sprintf("%d:%s", w.Pos.Line, w.Name))
		}
	}
	slices.Sort(got)
	got = slices.Compact(got)
	want := []string{"2:REDUNDANT_MODIFIER", "7:ATOMIC_REF_CALL_ARGUMENT_WITHOUT_CONSISTENT_IDENTITY", "7:ATOMIC_REF_WITHOUT_CONSISTENT_IDENTITY"}
	if !slices.Equal(got, want) {
		t.Errorf("warnings %v, want %v", got, want)
	}
}

// TestGenericAliasesInActuals checks that actual declarations whose types
// are written with typealiases that have type parameters match the expect
// ones written with what those stand for, and that others don't. The
// output is kotlinc's.
func TestGenericAliasesInActuals(t *testing.T) {
	java, err := exec.LookPath("java")
	lib := stdlib()
	if lib == "" || err != nil {
		t.Skip("java or kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	tmp := t.TempDir()
	write := func(name, src string) string {
		path := filepath.Join(tmp, name)
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	compile := func(out, common string, platform ...string) error {
		fs := []check.Fragment{{Name: "common", Paths: []string{common}}, {Name: "jvm", Paths: platform, Refines: []string{"common"}}}
		return Compile(append([]string{common}, platform...), Options{OutDir: out, Jobs: 1, ClassPath: []string{lib}, MultiPlatform: true, Fragments: fs})
	}
	out := t.TempDir()
	if err := compile(out, write("common.kt", `package p

class Box<T>(val v: T)
expect fun f(x: List<String>): Map<String, List<Int>>
expect class C {
    fun g(x: List<Int>): Box<String>
    fun <T> h(x: T, y: Box<List<T?>>): Map<T, Box<Box<T>>>
}
expect fun fn(x: (Int, List<String>) -> Unit, y: (suspend (Int) -> List<Int>)?): Int
expect fun star(x: List<*>, y: Map<String, List<*>>): Int
expect fun nullable(x: List<Int?>?, y: List<String>?): Int
expect fun <T> T.ext(x: List<T>): List<T>
expect fun nested(x: Map<Int, List<Int>>): Int
expect val <T> List<T>.p: Map<T, T>
expect fun box(b: Box<Box<Box<Box<Box<Box<Box<Box<Box<Box<Int>>>>>>>>>>): Int
`), write("q.kt", `package q

import p.Box

typealias T = Int
typealias Own<A> = Map<T, List<A>>
typealias B<T> = Box<T>
private typealias Hidden<X> = Box<X>
typealias ViaHidden<X> = Hidden<Hidden<X>>
class Outer { typealias N<A> = Own<A> }
`), write("jvm.kt", `package p

import q.*
import q.B as BB

typealias L<T> = List<T>
typealias M<V> = Map<String, L<V>>
typealias F<A, R> = (A, L<R>) -> Unit
typealias SF<A> = suspend (A) -> L<A>
typealias Swap<A, B> = Map<B, A>
typealias Q<T> = List<T?>

actual fun f(x: L<String>): M<Int> = mapOf("a" to listOf(x.size))
actual class C {
    actual fun g(x: L<Int>): BB<String> = Box(x.toString())
    actual fun <T> h(x: T, y: BB<Q<T>>): Swap<ViaHidden<T>, T> = mapOf(x to Box(Box(x)))
}
actual fun fn(x: F<Int, String>, y: SF<Int>?): Int { x(1, listOf("f")); return 2 }
actual fun star(x: L<*>, y: M<*>): Int = x.size + y.size
actual fun nullable(x: Q<Int>?, y: L<String>?): Int = (x?.size ?: 0) + (y?.size ?: 0)
actual fun <T> T.ext(x: L<T>): L<T> = x + this
actual fun nested(x: Outer.N<Int>): Int = x.size
actual val <T> L<T>.p: Swap<T, T> get() = associateWith { it }
actual fun box(b: BB<BB<BB<BB<BB<BB<BB<BB<BB<BB<Int>>>>>>>>>>): Int = 10

fun main() {
    println(f(listOf("q"))); println(C().g(listOf(1)).v); println(C().h(3, Box(listOf(null)))[3]!!.v.v)
    println(fn({ a, b -> println("$a $b") }, null)); println(star(listOf(1), mapOf())); println(nullable(null, listOf("")))
    println("a".ext(listOf("b"))); println(nested(mapOf())); println(listOf(1).p)
}
`)); err != nil {
		t.Fatal(err)
	}
	got, err := exec.Command(java, "-Xverify:all", "-cp", out+string(os.PathListSeparator)+lib, "p.JvmKt").Output()
	if err != nil {
		t.Fatal(err)
	}
	if want := "{a=[1]}\n[1]\n3\n1 [f]\n2\n1\n1\n[b, a]\n0\n{1=1}\n"; string(got) != want {
		t.Errorf("output %q, want %q", got, want)
	}

	common := write("c2.kt", "expect fun f(x: List<String>): Map<String, List<Int>>\nexpect fun g(x: Map<Int, String>)\nexpect fun h(x: List<Int?>)\n")
	err = compile(t.TempDir(), common, write("j2.kt", `typealias L<T> = List<T>
typealias Swap<A, B> = Map<B, A>
actual fun f(x: L<Int>): Map<String, L<Int>> = mapOf()
actual fun g(x: Swap<Int, String>) {}
actual fun h(x: L<Int>) {}
`))
	for _, w := range []string{"actual function 'f' has no", "actual function 'g' has no", "actual function 'h' has no"} {
		if err == nil || !strings.Contains(err.Error(), w) {
			t.Errorf("error %v, want %q", err, w)
		}
	}
}
