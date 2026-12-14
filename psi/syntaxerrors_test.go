package psi

import "testing"

// TestHasSyntaxErrors checks which declarations end in a syntax error,
// as kotlinc's hasSyntaxErrors judges them: through their last child
// that isn't a token, at any depth, so a function's closing brace
// doesn't hide its last statement's error.
func TestHasSyntaxErrors(t *testing.T) {
	src := "fun a(x: Int): Int {\n    for (e in 1..x)\n        x +=\n}\n" +
		"fun b(): Int {\n    val y = 1 +\n    ;\n    return y\n}\n" +
		"fun c(): Int {\n    return 1\n}\n" +
		"class D : A<\n"
	s := Parse("a.kt", src)
	lines := map[int]bool{}
	for _, d := range s.Diagnostics() {
		line, _, _ := s.Position(d.Range.Start)
		lines[line] = true
	}
	if !lines[3] || !lines[6] && !lines[7] {
		t.Fatalf("syntax errors on lines %v, want a's and b's", lines)
	}
	got := map[string]bool{}
	WalkNodes(s.RootNode(), func(n NodeRef) bool {
		switch n.NumericKind() {
		case KindFUN, KindCLASS:
			got[n.Name()] = HasSyntaxErrors(n)
		case KindSUPER_TYPE_ENTRY:
			got["A<"] = HasSyntaxErrors(n)
		}
		return true
	})
	want := map[string]bool{"a": true, "b": false, "c": false, "D": true, "A<": true}
	for k, w := range want {
		if g, ok := got[k]; !ok || g != w {
			t.Errorf("HasSyntaxErrors(%s) = %v (found %v), want %v", k, g, ok, w)
		}
	}
}
