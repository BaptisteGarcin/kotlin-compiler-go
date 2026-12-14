package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAssertionsWithMinimalStdlib checks that kc's built-in require,
// check, error and TODO stand for the standard library's without it, but
// not with a library that has its Standard.kt and not its
// Preconditions.kt, as kotlinc's minimal one for its tests: require is
// then unresolved, as with kotlinc, and TODO isn't.
func TestAssertionsWithMinimalStdlib(t *testing.T) {
	write := func(name, src string) string {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	lib := filepath.Join(t.TempDir(), "lib")
	std := write("Standard.kt", "package kotlin\n\npublic fun <R> runIt(block: () -> R): R = block()\n")
	if err := Compile([]string{std}, Options{OutDir: lib, Jobs: 1, ModuleName: "lib", AllowKotlinPackage: true}); err != nil {
		t.Fatalf("library: %v", err)
	}
	if _, err := os.Stat(filepath.Join(lib, "kotlin", "StandardKt.class")); err != nil {
		t.Fatalf("library: %v", err)
	}
	src := write("a.kt", "fun f(x: Int): Int {\n    require(x > 0)\n    return check(x)\n}\nfun g(): Int = TODO()\n")
	for _, tc := range []struct {
		name string
		cp   []string
		want []string
	}{
		{"no standard library", nil, []string{"a.kt:3:12"}},
		{"minimal standard library", []string{lib}, []string{"a.kt:2:5: unresolved reference: require", "a.kt:3:12: unresolved reference: check"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := Compile([]string{src}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: tc.cp})
			if err == nil {
				t.Fatal("compiled, want errors")
			}
			msg := err.Error()
			for _, w := range tc.want {
				if !strings.Contains(msg, w) {
					t.Errorf("errors %q, want %q", msg, w)
				}
			}
			if strings.Contains(msg, "TODO") || tc.cp == nil && strings.Contains(msg, "unresolved") {
				t.Errorf("errors %q", msg)
			}
		})
	}
}
