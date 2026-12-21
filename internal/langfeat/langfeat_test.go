package langfeat

import (
	"slices"
	"testing"
)

func TestDefaults(t *testing.T) {
	var s Set
	for f, want := range map[Feature]bool{
		NameBasedDestructuring: true,
		DeprecateNameMismatchInShortDestructuringWithParentheses: false,
		EnableNameBasedDestructuringShortForm:                    false,
		ExplicitContextArguments:                                 false,
		ContextSensitiveResolutionUsingExpectedType:              false,
		EagerLambdaAnalysis:                                      false,
		InferThrowableTypeParameterToUpperBound:                  false,
		RichErrors:                                               false,
	} {
		if got := s.On(f); got != want {
			t.Errorf("%s: on = %v, want %v", f, got, want)
		}
	}
	if fs := s.Flags(); fs != nil {
		t.Errorf("Flags() = %v, want none", fs)
	}
}

// TestArgs checks how the flags combine: -XXLanguage after the other
// flags, as kotlinc applies them, whatever their order.
func TestArgs(t *testing.T) {
	var a Args
	a.XXLanguage("-EnableNameBasedDestructuringShortForm")
	a.NameBasedDestructuringMode("complete")
	a.ExplicitContextArgumentsFlag()
	a.XXLanguage("+ContextParameters") // its default: no change
	s := a.Set()
	if len(a.Errors) > 0 {
		t.Fatalf("errors: %v", a.Errors)
	}
	for f, want := range map[Feature]bool{
		NameBasedDestructuring: true,
		DeprecateNameMismatchInShortDestructuringWithParentheses: true,
		EnableNameBasedDestructuringShortForm:                    false,
		ExplicitContextArguments:                                 true,
	} {
		if got := s.On(f); got != want {
			t.Errorf("%s: on = %v, want %v", f, got, want)
		}
	}
	want := []string{"-XXLanguage:+DeprecateNameMismatchInShortDestructuringWithParentheses", "-XXLanguage:+ExplicitContextArguments"}
	if got := s.Flags(); !slices.Equal(got, want) {
		t.Errorf("Flags() = %v, want %v", got, want)
	}
	if len(a.Warnings) != 1 {
		t.Errorf("warnings: %q, want the one of unsafe arguments", a.Warnings)
	}

	var b Args
	b.NameBasedDestructuringMode("only-syntax")
	b.XXLanguage("-NameBasedDestructuring")
	if s := b.Set(); s.On(NameBasedDestructuring) || !slices.Equal(s.Flags(), []string{"-XXLanguage:-NameBasedDestructuring"}) {
		t.Errorf("-NameBasedDestructuring: %v", s.Flags())
	}
}

func TestArgsErrors(t *testing.T) {
	for _, tc := range []struct {
		v           string
		warns, errs int
	}{
		{"+NameBasedDestructuring", 1, 0},
		{"NameBasedDestructuring", 1, 0},
		{"", 1, 0},
		{"+Unknown", 1, 0},
		{"+CompanionBlocks", 1, 0},
		{"+CompanionExtensions", 2, 0}, // and pre-release binaries
		{"-CompanionBlocks", 1, 0},     // off already
		{"+StrictEquals", 1, 0},
		{"+StrictEqualsForStructuralClasses", 1, 1},
		{"+ExpectRefinement", 1, 1},
		{"+FullValueClasses", 2, 0}, // and pre-release binaries
		{"+CallableReferencesToContextual", 1, 0},
		{"+LocalTypeAliases", 2, 0}, // and pre-release binaries
		{"-ContextParameters", 1, 1},
	} {
		var a Args
		a.XXLanguage(tc.v)
		a.Set()
		if len(a.Warnings) != tc.warns || len(a.Errors) != tc.errs {
			t.Errorf("%q: warnings %q, errors %q", tc.v, a.Warnings, a.Errors)
		}
	}
}

func TestKnown(t *testing.T) {
	for f := Feature(0); f < numFeatures; f++ {
		if _, ok := Known(f.String()); !ok {
			t.Errorf("%s isn't a feature of Kotlin 2.5", f)
		}
	}
}
