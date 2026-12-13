package driver

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/check"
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
