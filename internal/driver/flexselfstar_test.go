package driver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// TestFlexibleVariableAndSelfType checks a call's variable equal to a
// Java method's flexible one and to a variable bounded by a self type, as
// kotlinc's incorporation/insideOtherConstraintsWithFlexibleTypes.kt and
// insideOtherConstraintsWithFlexibleTypesOriginal.kt (KT-73434): the self
// type's variable is fixed first, to its captured star, which K2 finds
// out of its bound through the flexible variable, the outer call's
// TYPE_MISMATCH; a Java variable's declared bound is the others' too.
func TestFlexibleVariableAndSelfType(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	for _, tc := range []struct {
		name, java, kt string
		want           []string
	}{
		{"unbounded", `public interface JavaHelper {
    static <E1> InterfaceA<E1> createInterfaceA() { return null; }
}
`, `interface InterfaceA<AT>
interface InterfaceB<BT>
fun <E1> createInterfaceAKotlin(): InterfaceA<E1> = TODO()
fun <E2 : Enum<E2>> defaultB(): InterfaceB<E2> = TODO()
fun <R> funA(intA: InterfaceA<R>, intB: InterfaceB<R>) {}
fun <E3 : Enum<E3>> funB() {
    funA(createInterfaceAKotlin(), defaultB())
    funA(JavaHelper.createInterfaceA(), defaultB())
    funA<E3>(createInterfaceAKotlin(), defaultB())
    funA<E3>(JavaHelper.createInterfaceA(), defaultB())
}
`, []string{"8:5 TYPE_MISMATCH"}},
		{"bounded", `public interface JavaHelper {
    static <E extends InterfaceC> InterfaceA<E> createInterfaceA() { return null; }
}
`, `interface InterfaceB<E> {
    companion object {
        fun <E : Enum<E>> default() = object : InterfaceB<E> {}
    }
}
interface InterfaceA<T>
interface InterfaceC
fun <E : InterfaceC> createInterfaceAKotlin(): InterfaceA<E> = TODO()
fun <E : Any> funA(intA: InterfaceA<E>, intB: InterfaceB<E>) {}
fun <E> funB() where E : Enum<E>, E : InterfaceC {
    funA(JavaHelper.createInterfaceA(), InterfaceB.default())
    funA<E>(JavaHelper.createInterfaceA(), InterfaceB.default())
    funA(createInterfaceAKotlin(), InterfaceB.default())
    funA<E>(createInterfaceAKotlin(), InterfaceB.default())
}
`, []string{"11:5 TYPE_MISMATCH", "11:52 UPPER_BOUND_VIOLATED", "13:47 UPPER_BOUND_VIOLATED", "13:5 TYPE_MISMATCH"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			kt, java := filepath.Join(dir, "main.kt"), filepath.Join(dir, "JavaHelper.java")
			if err := os.WriteFile(kt, []byte(tc.kt), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(java, []byte(tc.java), 0o644); err != nil {
				t.Fatal(err)
			}
			err := Compile([]string{kt, java}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}})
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
				got = append(got, fmt.Sprintf("%d:%d %s", se.Pos.Line, se.Pos.Col, se.Name))
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}
