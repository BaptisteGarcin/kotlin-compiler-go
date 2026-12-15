package check

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classpath"
	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/lower"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/psi"
)

// TestGenericQualifierOnConstructorCall checks, as kotlinc 2.5.0 reports
// them, a nested class's constructor called through a qualifier with type
// arguments, which kc's parser doesn't take but the psi lowering does: an
// error since 2.5, a warning with
// -XXLanguage:-ProhibitGenericQualifiersOnConstructorCalls. An inner
// class's is the call's missing receiver either way.
func TestGenericQualifierOnConstructorCall(t *testing.T) {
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
class Generic<T> {
    class Nested
    inner class Inner
}
fun test() {
    Generic<Int>.Nested()
    Generic<_>.Nested()
    Generic.Nested()
    Generic<String>.Inner()
}
`
	for _, tc := range []struct {
		on   bool
		want string
	}{
		{true, "10:INNER_CLASS_CONSTRUCTOR_NO_RECEIVER 7:GENERIC_QUALIFIER_ON_CONSTRUCTOR_CALL_ERROR 8:GENERIC_QUALIFIER_ON_CONSTRUCTOR_CALL_ERROR"},
		{false, "10:INNER_CLASS_CONSTRUCTOR_NO_RECEIVER 7:GENERIC_QUALIFIER_ON_CONSTRUCTOR_CALL_WARNING 8:GENERIC_QUALIFIER_ON_CONSTRUCTOR_CALL_WARNING"},
	} {
		f, _, errs := lower.File(psi.Parse("t.kt", src))
		if len(errs) > 0 {
			t.Fatal(errs[0])
		}
		opts := Options{Warnings: true, Features: langfeat.Set(0).With(langfeat.ProhibitGenericQualifiersOnConstructorCalls, tc.on)}
		ds, err := CheckOptions(context.Background(), []*syntax.File{f}, NewLibrary(cp), 1, nil, opts)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range ds {
			got = append(got, fmt.Sprintf("%d:%s", d.Pos.Line, d.Name))
		}
		slices.Sort(got)
		if strings.Join(got, " ") != tc.want {
			t.Errorf("feature on %v: got %s, want %s", tc.on, strings.Join(got, " "), tc.want)
		}
	}
}
