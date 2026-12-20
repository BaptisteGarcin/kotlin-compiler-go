package check

import (
	"archive/zip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classpath"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// TestBuiltinsOnlyReflect checks a class path whose standard library has
// kotlin.reflect only as built-ins, in reflect.kotlin_builtins, as the
// minimal standard library of kotlinc's tests does: its classes are the
// built-ins', with less than their class files, as kotlinc 2.5.0 reads
// them. KCallable has no call(), so ::foo.call(...) calls the program's
// extension (inference/nothingType/kt34335.kt).
func TestBuiltinsOnlyReflect(t *testing.T) {
	lib, err := classpath.FindStdlib()
	if err != nil {
		t.Skip(err)
	}
	jdk, err := classpath.FindJDK()
	if err != nil {
		t.Skip(err)
	}
	jar := filepath.Join(t.TempDir(), "stdlib.jar")
	if err := withoutReflectClasses(lib, jar); err != nil {
		t.Fatal(err)
	}
	cp, err := classpath.Open(jdk, []string{jar})
	if err != nil {
		t.Fatal(err)
	}
	f, errs := syntax.Parse("t.kt", `import kotlin.reflect.*
fun <R> Any.call(vararg args: Any?): R = TODO()
fun foo(action: (Int) -> Unit) {}
class C(val p: Int) { fun m() {} }
val q = 1
fun t1() { ::foo.call<Unit>(1) }
fun t2() = ::foo.name
fun t3(k: KClass<*>) = k.simpleName
fun t4() = C::p.get(C(1))
fun t5() = ::q.get()
fun t6(x: Any) = x::class
fun t7(k: KCallable<Int>) = k.call<Int>()
fun t8(k: KProperty1<C, Int>) = k.getter
fun t9(t: KType) = t.arguments
fun t10() = C::m.parameters
fun t11(v: KVariance) = v == KVariance.IN
fun t12(f: KFunction<Int>) = f.isSuspend
fun t13() { ::foo.call(1) }
`)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	ds, err := CheckOptions(context.Background(), []*syntax.File{f}, NewLibrary(cp), 1, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range ds {
		if !d.IsWarning() {
			got = append(got, fmt.Sprintf("%d:%s", d.Pos.Line, d.Name))
		}
	}
	slices.Sort(got)
	want := []string{"13:UNRESOLVED_REFERENCE", "15:UNRESOLVED_REFERENCE", "17:UNRESOLVED_REFERENCE", "18:CANNOT_INFER_PARAMETER_TYPE"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

// withoutReflectClasses copies the jar src to dst without the class
// files of package kotlin.reflect.
func withoutReflectClasses(src, dst string) error {
	z, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer z.Close()
	w, err := os.Create(dst)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(w)
	for _, f := range z.File {
		rest, ok := strings.CutPrefix(f.Name, "kotlin/reflect/")
		if ok && strings.HasSuffix(rest, ".class") && !strings.Contains(rest, "/") {
			continue
		}
		var err error
		if strings.HasSuffix(f.Name, "/") {
			_, err = zw.Create(f.Name) // a directory, whose empty data Copy can't write
		} else {
			err = zw.Copy(f)
		}
		if err != nil {
			w.Close()
			return err
		}
	}
	if err := zw.Close(); err != nil {
		w.Close()
		return err
	}
	return w.Close()
}
