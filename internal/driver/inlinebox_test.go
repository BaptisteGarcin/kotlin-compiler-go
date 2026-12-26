package driver

import (
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// TestInlineBoxing compiles testdata/run/stdlibInlineBoxing.kt with
// kotlinc and kc and compares, in each method, the boxing and unboxing
// of primitives (see describeBoxing). Where the standard library's inline functions pass a
// primitive to a lambda that takes it, or a lambda returns one that the
// body unboxes, kotlinc's inliner leaves both out, and so does kc.
func TestInlineBoxing(t *testing.T) {
	compareShapes(t, []string{"../../testdata/run/stdlibInlineBoxing.kt"}, "1.8", "inlinebox.golden", describeBoxing, nil)
}

// TestSourceInlineBoxing compares, as TestInlineBoxing does, the boxing in
// testdata/run/stdlibSourceInlineBoxing.kt, whose own inline functions kc copies
// from their syntax trees: where a primitive only goes between the caller,
// the inlined lambdas and the result, kotlinc's inliner leaves its boxes
// out, and so does kc (see codegen's srcWeb).
func TestSourceInlineBoxing(t *testing.T) {
	compareShapes(t, []string{"../../testdata/run/stdlibSourceInlineBoxing.kt"}, "1.8", "sourceinlinebox.golden", describeBoxing, nil)
}

// describeBoxing describes the boxing and unboxing of primitives: the box
// classes' valueOf, the coroutines' Boxing.box* calls, the xxxValue calls
// of their unboxing and the reads of Unit.INSTANCE.
func describeBoxing(_ string, in classfile.Insn) string {
	switch {
	case in.Op == classfile.INVOKESTATIC && in.Name == "valueOf" && strings.HasPrefix(in.Owner, "java/lang/") && in.Owner != "java/lang/String",
		in.Op == classfile.INVOKESTATIC && in.Owner == "kotlin/coroutines/jvm/internal/Boxing":
		return in.Owner + "." + in.Name + in.Desc
	case in.Op == classfile.INVOKEVIRTUAL && strings.HasPrefix(in.Owner, "java/lang/") && strings.HasSuffix(in.Name, "Value") && strings.HasPrefix(in.Desc, "()"):
		return in.Owner + "." + in.Name
	case in.Op == classfile.GETSTATIC && in.Owner == "kotlin/Unit":
		return "Unit"
	}
	return ""
}
