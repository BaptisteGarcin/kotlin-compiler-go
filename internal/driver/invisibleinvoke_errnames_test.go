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

// TestInvisibleInvokeErrorNames checks the members of another module's
// internal class, as K2 (KSP's internalOfFriends): its invoke isn't a
// candidate, so h() is the variable unresolved, of an error type, and
// h.invoke() and h.equals(h) are INVISIBLE_REFERENCE, but h.toString()
// and h.hashCode() are Any's. A friend module's internal class is as
// visible as the code's own.
func TestInvisibleInvokeErrorNames(t *testing.T) {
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
	regular, friend := t.TempDir(), t.TempDir()
	if err := Compile([]string{write("regular.kt", "internal class HasInvoke1 {\n    operator fun invoke() = 1\n}\n")},
		Options{OutDir: regular, Jobs: 1, ClassPath: []string{lib}, ModuleName: "regular"}); err != nil {
		t.Fatal(err)
	}
	if err := Compile([]string{write("friend.kt", "internal class HasInvoke2 {\n    operator fun invoke() = 2\n}\n")},
		Options{OutDir: friend, Jobs: 1, ClassPath: []string{lib}, ModuleName: "friend"}); err != nil {
		t.Fatal(err)
	}
	main := write("main.kt", `private fun f1(h: HasInvoke1) = h()
private fun f2(h: HasInvoke1) = h.invoke()
private fun f3(h: HasInvoke1) = h.toString() + h.hashCode()
private fun f4(h: HasInvoke1) = h.equals(h)
private fun f5(h: HasInvoke2): Int = h()
`)
	err := Compile([]string{main}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib, regular, friend}, FriendPaths: []string{friend}, ModuleName: "main"})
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
		got = append(got, fmt.Sprintf("%d:%d:%s", se.Pos.Line, se.Pos.Col, se.Name))
	}
	slices.Sort(got)
	want := []string{
		"1:19:INVISIBLE_REFERENCE", "1:33:UNRESOLVED_REFERENCE",
		"2:19:INVISIBLE_REFERENCE", "2:35:INVISIBLE_REFERENCE",
		"3:19:INVISIBLE_REFERENCE",
		"4:19:INVISIBLE_REFERENCE", "4:35:INVISIBLE_REFERENCE",
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("errors %v, want %v", got, want)
	}
}
