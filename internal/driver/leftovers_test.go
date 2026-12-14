package driver

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/check"
	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// TestLeftoverWarnings checks the warnings of code from the diagnostics
// conformance leftovers that needs the driver, multiplatform fragments
// or recovery from kotlinc's grammar, against kotlinc 2.5.0's.
func TestLeftoverWarnings(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	for _, tc := range []struct {
		name  string
		files map[string]string // by name; common.kt is the common fragment's
		opts  Options
		watch string // the warning compared, by line
		want  []string
	}{
		// An expect class may have subclasses, as its actual class may
		// be open: a bound of it isn't FINAL_UPPER_BOUND.
		{"expect class as an upper bound", map[string]string{
			"common.kt": "expect class Foo\nexpect fun getFoo(): Foo\nfun <T : Foo> bar() {}\n",
			"jvm.kt":    "actual open class Foo\nclass Bar : Foo()\nactual fun getFoo(): Foo = Bar()\n",
		}, Options{MultiPlatform: true, ExpectActualClasses: true}, "FINAL_UPPER_BOUND", nil},
		// (@Ann val x) = y, which kotlinc's grammar parses and kc's
		// doesn't, is a wrapped left-hand side, also where the line has
		// errors.
		{"annotated val in parentheses assigned", map[string]string{
			"a.kt": `@Target(AnnotationTarget.LOCAL_VARIABLE)
annotation class Ann
data class Person(val fullName: String)
fun annSimpleNegative(person: Person) {
    (@Ann val fullName) = person
}
`,
		}, Options{Features: langfeat.Set(0).With(langfeat.NameBasedDestructuring, true)}, "WRAPPED_LHS_IN_ASSIGNMENT_WARNING", []string{"a.kt:5"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			var paths []string
			for name, src := range tc.files {
				path := filepath.Join(dir, name)
				if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
					t.Fatal(err)
				}
				paths = append(paths, path)
			}
			slices.Sort(paths)
			opts := tc.opts
			opts.OutDir, opts.Jobs, opts.ClassPath = t.TempDir(), 1, []string{lib}
			if _, ok := tc.files["common.kt"]; ok {
				opts.Fragments = []check.Fragment{{Name: "common", Paths: []string{filepath.Join(dir, "common.kt")}}, {Name: "platform", Refines: []string{"common"}, Rest: true}}
			}
			ws, _ := CompileWarnings(paths, opts)
			var got []string
			for _, w := range ws {
				if w.Name == tc.watch {
					got = append(got, fmt.Sprintf("%s:%d", filepath.Base(w.File), w.Pos.Line))
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("%s at %v, want %v", tc.watch, got, tc.want)
			}
		})
	}
}
