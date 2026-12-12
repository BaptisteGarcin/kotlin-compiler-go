package lower

import (
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/psi"
)

// TestDroppedMaps checks that a declaration or statement dropped on an
// error leaves nothing in the file's maps of nodes (Annotated,
// PropTypeArgs and the like): every key is a node of the tree.
func TestDroppedMaps(t *testing.T) {
	lowerings := []struct {
		name  string
		lower func(*psi.Snapshot) (*syntax.File, *Provenance, []*syntax.Error)
	}{{"File", File}, {"FileRecovering", FileRecovering}, {"Signatures", Signatures}}
	for _, src := range []string{
		"fun()=@`0`0",
		"fun () { @A val x = 1 }\n",
		"fun () { Unit<Int> }\n",
		"fun () { a.b<Int>.c }\n",
		"fun () { C<Int>.Companion }\n",
		// Dropped statements, recovering, after a lambda's statements
		// were kept.
		"fun f() { g({ @B val z = 2; Unit<Int> }, ::class) }\n",
		"fun f() { when (x) { 1 -> g({ @B val z = 2 }, ::class) } }\n",
		"fun f() { @A val x = 1 }\nval s = \"${ g({ @B val z = 2 }, ::class) }\"\nfun h() { @C val y = 1 }\n",
	} {
		for _, lw := range lowerings {
			f, _, _ := lw.lower(psi.Parse("A.kt", src))
			if f == nil {
				continue
			}
			if d := syntax.Diff(f, f, false); d != "" {
				t.Errorf("%s(%q): %s", lw.name, src, d)
			}
		}
	}
}

// TestDroppedTemplatePart checks that a string template part that fails
// to lower leaves the file's annotations as they were.
func TestDroppedTemplatePart(t *testing.T) {
	src := "fun f() { @A val x = 1 }\nval s = \"${ ::class }\"\nfun h() { @C val y = 1 }\n"
	for _, lower := range []func(*psi.Snapshot) (*syntax.File, *Provenance, []*syntax.Error){File, FileRecovering} {
		f, _, errs := lower(psi.Parse("A.kt", src))
		if len(errs) != 1 {
			t.Fatalf("got errors %v, want one", errs)
		}
		if len(f.Annotated) != 2 {
			t.Errorf("got %d annotated nodes, want 2 (x and y)", len(f.Annotated))
		}
		if d := syntax.Diff(f, f, false); d != "" {
			t.Error(d)
		}
	}
}
