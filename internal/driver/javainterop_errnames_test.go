package driver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// javaErrorNames compiles files, Kotlin and Java sources by path, and
// returns kc's errors as "file:line:NAME", sorted.
func javaErrorNames(t *testing.T, files map[string]string) []string {
	t.Helper()
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	tmp := t.TempDir()
	var srcs []string
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for k := range files {
			if !yield(k) {
				return
			}
		}
	}) {
		p := filepath.Join(tmp, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(files[name]), 0o644); err != nil {
			t.Fatal(err)
		}
		srcs = append(srcs, p)
	}
	err := Compile(srcs, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}})
	var errs []error
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		errs = j.Unwrap()
	} else if err != nil {
		errs = []error{err}
	}
	var got []string
	for _, e := range errs {
		var se *syntax.Error
		if !errors.As(e, &se) {
			t.Fatalf("not a diagnostic: %v", e)
		}
		got = append(got, fmt.Sprintf("%s:%d:%s", filepath.Base(se.File), se.Pos.Line, se.Name))
	}
	slices.Sort(got)
	return got
}

// TestJavaInteropErrorNames checks the names K2 gives errors about Java
// members Kotlin code can't see.
func TestJavaInteropErrorNames(t *testing.T) {
	base := `package base;
public abstract class Base extends Root {
    public void foo() { a(); }
    abstract void a();
    void b() {}
    protected abstract void prot();
}
`
	root := `package base;
public abstract class Root {
    abstract void r();
}
`
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{
			// A Java method package-private to another package can't be
			// implemented: INVISIBLE_ABSTRACT_MEMBER_FROM_SUPER_ERROR,
			// besides the visible members' ABSTRACT_CLASS_MEMBER_NOT_IMPLEMENTED
			// (visibility/abstractInvisibleMemberFromJava.kt).
			name: "invisible abstract",
			files: map[string]string{"base/Base.java": base, "base/Root.java": root, "impl.kt": `package impl
import base.*
class Impl : Base()
object O : Base() { override fun prot() {} }
abstract class A : Base()
class B : A() { override fun prot() {} }
`},
			want: []string{
				"impl.kt:3:ABSTRACT_CLASS_MEMBER_NOT_IMPLEMENTED",
				"impl.kt:3:INVISIBLE_ABSTRACT_MEMBER_FROM_SUPER_ERROR",
				"impl.kt:4:INVISIBLE_ABSTRACT_MEMBER_FROM_SUPER_ERROR",
				"impl.kt:6:INVISIBLE_ABSTRACT_MEMBER_FROM_SUPER_ERROR",
			},
		},
		{
			// Named arguments of a Java method are NAMED_ARGUMENTS_NOT_ALLOWED,
			// but K2 maps them all the same, of one method, by a Java
			// source's names or p0, p1 of a class file:
			// NAMED_PARAMETER_NOT_FOUND and NO_VALUE_FOR_PARAMETER where
			// they don't fit (namedArguments/disallowForJavaMethods.kt).
			name: "named arguments of a Java method",
			files: map[string]string{"J.java": `public class J {
    public void foo(int javaName) {}
    public void more(int first, long second, String third) {}
}
`, "k.kt": `fun a() = J().foo(javaName = 1)
fun b() = J().foo(nonexistentName = 4)
fun c() = J().more(first = 1, x = 2L, third = "3")
fun d() = java.util.ArrayList<String>().ensureCapacity(minCapacity = 1)
`},
			want: []string{
				"k.kt:1:NAMED_ARGUMENTS_NOT_ALLOWED",
				"k.kt:2:NAMED_ARGUMENTS_NOT_ALLOWED",
				"k.kt:2:NAMED_PARAMETER_NOT_FOUND",
				"k.kt:2:NO_VALUE_FOR_PARAMETER",
				"k.kt:3:NAMED_ARGUMENTS_NOT_ALLOWED",
				"k.kt:3:NAMED_ARGUMENTS_NOT_ALLOWED",
				"k.kt:3:NAMED_ARGUMENTS_NOT_ALLOWED",
				"k.kt:3:NAMED_PARAMETER_NOT_FOUND",
				"k.kt:3:NO_VALUE_FOR_PARAMETER",
				"k.kt:4:NAMED_ARGUMENTS_NOT_ALLOWED",
				"k.kt:4:NAMED_PARAMETER_NOT_FOUND",
				"k.kt:4:NO_VALUE_FOR_PARAMETER",
			},
		},
		{
			// In the Java class's package, the members are visible.
			name: "same package",
			files: map[string]string{"base/Base.java": base, "base/Root.java": root, "impl.kt": `package base
class Impl : Base()
class Ok : Base() {
    override fun a() {}
    override fun r() {}
    override fun prot() {}
}
`},
			want: []string{"impl.kt:2:ABSTRACT_CLASS_MEMBER_NOT_IMPLEMENTED"},
		},
		{
			// An override of a package-private method of another package
			// is CANNOT_OVERRIDE_INVISIBLE_MEMBER, not NOTHING_TO_OVERRIDE.
			name: "override invisible",
			files: map[string]string{"base/Base.java": base, "base/Root.java": root, "impl.kt": `package impl
import base.*
abstract class C : Base() {
    override fun b() {}
    override fun a() {}
    override fun zz() {}
}
`},
			want: []string{
				"impl.kt:4:CANNOT_OVERRIDE_INVISIBLE_MEMBER",
				"impl.kt:5:CANNOT_OVERRIDE_INVISIBLE_MEMBER",
				"impl.kt:6:NOTHING_TO_OVERRIDE",
			},
		},
		{
			// Delegation to a class still delegates its abstract members,
			// and each package-private one of another package is
			// CANNOT_OVERRIDE_INVISIBLE_MEMBER on the class
			// (delegation/kt40510.kt).
			name: "delegation to a class",
			files: map[string]string{"base/Base.java": base, "base/Root.java": root, "impl.kt": `package impl
import base.*
class D(val x: Base) : Base by x
`},
			want: []string{
				"impl.kt:3:CANNOT_OVERRIDE_INVISIBLE_MEMBER",
				"impl.kt:3:CANNOT_OVERRIDE_INVISIBLE_MEMBER",
				"impl.kt:3:DELEGATION_NOT_TO_INTERFACE",
				"impl.kt:3:SUPERTYPE_NOT_INITIALIZED",
			},
		},
		{
			// A static field deprecated with level HIDDEN is unresolved,
			// and not a variable to assign
			// (j+k/deprecations/javaWithHiddenDeprecation.kt).
			name: "hidden static field",
			files: map[string]string{"J.java": `public class J {
    @kotlin.Deprecated(message = "field", level = kotlin.DeprecationLevel.HIDDEN)
    public static int field = 0;
}
`, "a.kt": `fun f() {
    J.field = 1
    J.field++
    J.nothing = 1
    val x = J.field
}
`},
			want: []string{
				"a.kt:2:UNRESOLVED_REFERENCE",
				"a.kt:2:VARIABLE_EXPECTED",
				"a.kt:3:UNRESOLVED_REFERENCE",
				"a.kt:3:VARIABLE_EXPECTED",
				"a.kt:4:UNRESOLVED_REFERENCE",
				"a.kt:5:UNRESOLVED_REFERENCE",
			},
		},
		{
			// A public class nested in a package-private Java class is
			// invisible outside its package, and as visible as the
			// package-private class to the exposure checks
			// (javac/imports/PackagePrivateAndPublicNested.kt).
			name: "public nested in package-private",
			files: map[string]string{"p/Foo.java": `package p;
class Foo {
    public static class Nested {}
}
`, "a.kt": `package a
import p.Foo.Nested
class Bar {
    protected fun foo(): Nested? = null
    internal fun bar(): Nested? = null
}
fun top(): Nested? = null
private fun priv(): Nested? = null
`},
			want: []string{
				"a.kt:2:INVISIBLE_REFERENCE",
				"a.kt:4:EXPOSED_FUNCTION_RETURN_TYPE",
				"a.kt:4:INVISIBLE_REFERENCE",
				"a.kt:5:INVISIBLE_REFERENCE",
				"a.kt:7:EXPOSED_FUNCTION_RETURN_TYPE",
				"a.kt:7:INVISIBLE_REFERENCE",
				"a.kt:8:INVISIBLE_REFERENCE",
			},
		},
		{
			// x is A || x is B doesn't smart cast x to their common
			// supertype, a package-private interface of another
			// package, which the code can't see: x stays an Any
			// (smartCasts/smartcastToInvisibleType_java.kt).
			name: "smart cast to an invisible type",
			files: map[string]string{
				"foo/PackagePrivateInterface.java": "package foo;\ninterface PackagePrivateInterface {\n    default void foo() {}\n}\n",
				"foo/A.java":                       "package foo;\npublic class A implements PackagePrivateInterface {}\n",
				"foo/B.java":                       "package foo;\npublic class B implements PackagePrivateInterface {}\n",
				"bar.kt": `package bar
import foo.A
import foo.B
fun f(x: Any) {
    if (x is A || x is B) {
        x.foo()
        x.hashCode()
    }
    when (x) {
        is A, is B -> x.foo()
    }
}
`,
				"same.kt": `package foo
fun g(x: Any) {
    if (x is A || x is B) {
        x.foo()
    }
}
`},
			want: []string{
				"bar.kt:10:UNRESOLVED_REFERENCE",
				"bar.kt:6:UNRESOLVED_REFERENCE",
			},
		},
		{
			// A setter of a vararg parameter doesn't make the property a
			// var (syntheticExtensions/javaProperties/FalseSetters.kt).
			name: "vararg setter",
			files: map[string]string{"J.java": `public class J {
    public int[] getSomething() { return null; }
    public void setSomething(int... value) { }
    public int[] getOther() { return null; }
    public void setOther(int[] value) { }
}
`, "a.kt": `fun f(j: J) {
    j.something = null
    j.something = intArrayOf()
    j.other = intArrayOf()
}
`},
			want: []string{
				"a.kt:2:VAL_REASSIGNMENT",
				"a.kt:3:VAL_REASSIGNMENT",
			},
		},
		{
			// An interface method with a body but not default, which
			// javac rejects, is abstract to Kotlin's Java model, and the
			// interface a SAM type (platformTypes/noAnnotationInClassPath.kt).
			name: "interface method with a body",
			files: map[string]string{"I.java": `public interface I {
    public boolean foo(String s) { return true; }
    private void p() {}
    static void s() {}
    default void d() {}
}
`, "k.kt": `class K : I
fun t() { val i = I { it.length > 0 } }
`},
			want: []string{"k.kt:1:ABSTRACT_MEMBER_NOT_IMPLEMENTED"},
		},
		{
			// W.E() of a nested class E and a static method E(), which
			// both take no arguments, is OVERLOAD_RESOLUTION_AMBIGUITY,
			// and its members unresolved; W.F(""), of a class F(int)
			// and a static F(String), the method's (problems/javaQualifier.kt).
			name: "nested class and static method",
			files: map[string]string{"W.java": `public class W {
    public static class E {
        public static String w = "";
    }
    public static String E() { return ""; }
    public static final String E = "";
    public static class F { public F(int x) {} }
    public static String F(String s) { return ""; }
}
`, "main.kt": `fun main() {
    W.E().length
    W.E.length
    W.E.w
    W.F(1)
    W.F("").length
}
`},
			want: []string{
				"main.kt:2:OVERLOAD_RESOLUTION_AMBIGUITY",
				"main.kt:2:UNRESOLVED_REFERENCE",
				"main.kt:3:UNRESOLVED_REFERENCE",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := javaErrorNames(t, tc.files)
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("errors\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}
