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

// TestJavaAnnotationArgNames checks, as kotlinc 2.5.0 reports them, the
// positional arguments of a Java annotation: one past its parameters is
// only TOO_MANY_ARGUMENTS, named arguments before it or not.
func TestJavaAnnotationArgNames(t *testing.T) {
	src := `
import java.lang.annotation.RetentionPolicy
@java.lang.annotation.Retention(value = RetentionPolicy.RUNTIME, RetentionPolicy.CLASS) annotation class Q
@java.lang.annotation.Retention(RetentionPolicy.RUNTIME, RetentionPolicy.CLASS) annotation class R
@java.lang.Deprecated(x) fun a() {}
`
	want := []string{
		"3:TOO_MANY_ARGUMENTS",
		"4:TOO_MANY_ARGUMENTS",
		"5:POSITIONED_VALUE_ARGUMENT_FOR_JAVA_ANNOTATION", "5:UNRESOLVED_REFERENCE",
	}
	if got := checkErrorNames(t, src); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestNamelessParamArgNames checks, as kotlinc 2.5.0 reports them, a call
// that names a parameter that syntax recovery left without a name, which
// has none to K2 (mappingWithEmptyParameter.kt).
func TestNamelessParamArgNames(t *testing.T) {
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
	src := "fun normalParams(first: Int, , third: Char) {}\n" +
		"fun useSite() {\n" +
		"    normalParams(first = 42, `<no name provided>` = \"str\", third = 'c')\n" +
		"}\n"
	f, _, errs := lower.FileRecovering(psi.Parse("t.kt", src))
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	ds, err := CheckOptions(context.Background(), []*syntax.File{f}, NewLibrary(cp), 1, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range ds {
		if !d.IsWarning() {
			got = append(got, fmt.Sprintf("%d:%s", d.Pos.Line, d.Name))
		}
	}
	slices.Sort(got)
	if want := "3:NAMED_PARAMETER_NOT_FOUND 3:NO_VALUE_FOR_PARAMETER"; !strings.Contains(strings.Join(got, " "), want) || slices.Contains(got, "3:TOO_MANY_ARGUMENTS") {
		t.Errorf("got %v, want %s", got, want)
	}
}
