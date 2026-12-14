package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// TestSyntaxErrorAfterAnnotationAt checks that the error kc's parser
// stops at, at the end of a line that ends in @, is the one kotlinc's
// parser reports at the next token, on the next line, and not reported
// apart.
func TestSyntaxErrorAfterAnnotationAt(t *testing.T) {
	src := "package a\n\n@\n:Suppress(x = y\n"
	_, errs := syntax.Parse("a.kt", src)
	if len(errs) == 0 || errs[0].Pos.Line != 3 {
		t.Fatalf("kc's parser: got %v, want an error on line 3", errs)
	}
	out, soft := syntaxErrors("a.kt", src, nil, errs, nil)
	for _, e := range append(out, soft...) {
		if e.Pos.Line == 3 {
			t.Errorf("error on line 3, after @: %v", e)
		}
	}
	if len(out) == 0 || out[0].Pos.Line != 4 {
		t.Errorf("got %v, want psi's errors from line 4", out)
	}
}

func TestOnlySpaceBetween(t *testing.T) {
	src := "@\n  \n  :x y"
	for _, tc := range []struct {
		a, b syntax.Pos
		want bool
	}{
		{syntax.Pos{Line: 1, Col: 2}, syntax.Pos{Line: 3, Col: 3}, true},
		{syntax.Pos{Line: 1, Col: 1}, syntax.Pos{Line: 3, Col: 3}, false},
		{syntax.Pos{Line: 3, Col: 5}, syntax.Pos{Line: 3, Col: 6}, true},
		{syntax.Pos{Line: 3, Col: 3}, syntax.Pos{Line: 3, Col: 6}, false},
	} {
		if got := onlySpaceBetween(src, tc.a, tc.b); got != tc.want {
			t.Errorf("onlySpaceBetween(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

// TestSalvageAnnotationArguments checks that the arguments of an
// annotation that recovery leaves out are checked, as kotlinc's FIR
// resolves them: names that a named argument's = and an error
// element's = don't keep from being salvaged.
func TestSalvageAnnotationArguments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.kt")
	src := "fun f() {\n    @Suppress(names = missingA.class)\n    missingB(1) { return 0 }\n}\nfun g() = 1 +\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Compile([]string{path}, Options{OutDir: t.TempDir(), Jobs: 1})
	if err == nil {
		t.Fatal("compiled, want errors")
	}
	for _, w := range []string{"a.kt:2:23: unresolved reference: missingA", "a.kt:3:19: 'return' is not allowed here"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("errors %q, want %q", err, w)
		}
	}
}
