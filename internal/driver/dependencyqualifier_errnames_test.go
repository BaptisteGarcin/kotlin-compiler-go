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

// TestDependencyQualifierErrorNames checks a qualified type whose first
// part names both the module's own class and a dependency's class of the
// package: as K2, where the rest doesn't resolve in the module's class,
// C.Companion of a C without a companion, it resolves in the
// dependency's, private or not, without an error; the value C is the
// module's, which has no companion
// (typealias/privateInFileInDifferentModule.kt).
func TestDependencyQualifierErrorNames(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	dir := t.TempDir()
	write := func(name, src string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	dep := t.TempDir()
	if err := Compile([]string{write("dep.kt", "package p\nprivate class C {\n    companion object\n    class N\n}\n")},
		Options{OutDir: dep, Jobs: 1, ClassPath: []string{lib}, ModuleName: "dep"}); err != nil {
		t.Fatal(err)
	}
	main := write("main.kt", `package p
private val a: C.Companion = C
private val b: C.N? = null
private val c: C.Missing? = null
private class C
`)
	err := Compile([]string{main}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib, dep}, ModuleName: "main"})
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
		got = append(got, fmt.Sprintf("%d:%s", se.Pos.Line, se.Name))
	}
	slices.Sort(got)
	want := []string{"2:INITIALIZER_TYPE_MISMATCH", "2:NO_COMPANION_OBJECT", "4:UNRESOLVED_REFERENCE"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("errors %v, want %v", got, want)
	}
}
