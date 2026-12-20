package check

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classpath"
	"github.com/barteo/kotlin-compiler-go/internal/lower"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/psi"
)

// TestProjectionsWithoutCall checks, as kotlinc 2.5.0 reports them,
// projections among the type arguments of no call, which kc's parser
// doesn't take but the psi lowering does: of a property access, of a
// member of an unresolved receiver, of an unresolved expression's invoke
// and of an unresolved name before ::, K2 checks them all the same
// (checkers/invalidLhsOfClassLiteral.kt,
// qualifiedExpression/calleeExpressionAsCallExpression.kt).
func TestProjectionsWithoutCall(t *testing.T) {
	lib, err := classpath.FindStdlib()
	if err != nil {
		t.Skip(err)
	}
	jdk, err := classpath.FindJDK()
	if err != nil {
		t.Skip(err)
	}
	cp, err := classpath.Open(jdk, []string{lib})
	if err != nil {
		t.Fatal(err)
	}
	src := `
val a = listOf(1).size<*>
fun b() = foo().Wrapper<*>::class
val c = sdf()()<out Any>::unwrap
val d = sdf<out Any>::unwrap
`
	want := "2:EXPLICIT_TYPE_ARGUMENTS_IN_PROPERTY_ACCESS 2:PROJECTION_ON_NON_CLASS_TYPE_ARGUMENT " +
		"3:PROJECTION_ON_NON_CLASS_TYPE_ARGUMENT 3:UNRESOLVED_REFERENCE " +
		"4:PROJECTION_ON_NON_CLASS_TYPE_ARGUMENT 4:UNRESOLVED_REFERENCE " +
		"5:PROJECTION_ON_NON_CLASS_TYPE_ARGUMENT 5:UNRESOLVED_REFERENCE"
	f, _, errs := lower.File(psi.Parse("t.kt", src))
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	ds, err := CheckOptions(context.Background(), []*syntax.File{f}, NewLibrary(cp), 1, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range ds {
		got = append(got, fmt.Sprintf("%d:%s", d.Pos.Line, d.Name))
	}
	slices.Sort(got)
	if strings.Join(got, " ") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, " "), want)
	}
}
