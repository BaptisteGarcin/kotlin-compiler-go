package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The forms of destructuring declarations that the language features of
// name-based destructuring change, as kotlinc's
// FirDestructuringDeclarationChecker judges them.

// shortFormMsg is kotlinc's message for (x = p) without
// EnableNameBasedDestructuringShortForm.
const shortFormMsg = "the feature \"enable name based destructuring short form\" is experimental and should be enabled explicitly. This can be done by supplying the compiler argument '-Xname-based-destructuring=complete', but note that no stability guarantees are provided"

// destructuringForm settles the form that destructuring declaration s is
// written in by the language features. The short form in parentheses,
// (a, b), is name-based with EnableNameBasedDestructuringShortForm (its
// Form is then Short, made here if the parser kept none), and positional
// without it, where an entry that renames, (x = p), is
// UNSUPPORTED_FEATURE (its Form is then neither Short, Full nor in
// brackets). The forms of NameBasedDestructuring, in square brackets and
// the full form, are UNSUPPORTED_FEATURE where it is off. It may run more
// than once for s, as a lambda may be checked more than once.
func (c *Checker) destructuringForm(s *syntax.Destructure) {
	f := s.Form
	if f == nil || !f.Full && f.Bracket.Line == 0 {
		short := c.u.features.On(langfeat.EnableNameBasedDestructuringShortForm)
		if f == nil {
			if !short {
				return
			}
			f = &syntax.DestructForm{}
			for i := range s.Names {
				var e syntax.DestructEntry
				if i < len(s.NamesP) {
					e.P = s.NamesP[i]
				} else {
					e.P = s.P
				}
				f.Entries = append(f.Entries, e)
			}
			s.Form = f
		}
		f.Short = short || f.Value
		if !f.Short {
			for _, e := range f.Entries {
				if e.Eq.Line != 0 {
					c.errorf(e.Eq, "UNSUPPORTED_FEATURE", "%s", shortFormMsg)
				}
			}
		}
		return
	}
	if c.u.features.On(langfeat.NameBasedDestructuring) {
		return
	}
	const msg = "the feature \"name based destructuring\" is disabled"
	if f.Bracket.Line != 0 {
		c.errorf(f.Bracket, "UNSUPPORTED_FEATURE", msg)
		return
	}
	for _, e := range f.Entries {
		if e.Kw.Line != 0 {
			c.errorf(e.Kw, "UNSUPPORTED_FEATURE", msg)
		}
	}
}

// ofFullValue reports whether a value of type t is of a full value class:
// its class, or a bound of a type parameter or an intersection, is one.
func (c *Checker) ofFullValue(t types.Type) bool {
	t = t.Flex().NonNull()
	switch {
	case t.K == types.Class:
		return t.C != nil && t.C.FullValue
	case t.K == types.TypeParam || t.IsIntersection():
		return slices.ContainsFunc(t.Param().Bounds, c.ofFullValue)
	}
	return false
}

// fullValueShortForm makes destructuring declaration s, in the short form
// in parentheses, name-based, as kotlinc reads a full value class's
// properties.
func (c *Checker) fullValueShortForm(s *syntax.Destructure) {
	f := s.Form
	if f == nil {
		f = &syntax.DestructForm{}
		for i := range s.Names {
			var e syntax.DestructEntry
			if i < len(s.NamesP) {
				e.P = s.NamesP[i]
			} else {
				e.P = s.P
			}
			f.Entries = append(f.Entries, e)
		}
		s.Form = f
	}
	f.Short, f.Value = true, true
}

// shortFormWarnings reports the entries of destructuring declaration s, if
// it is in the short form in parentheses and positional, whose meaning
// the name-based short form would change, with
// DeprecateNameMismatchInShortDestructuringWithParentheses on and
// EnableNameBasedDestructuringShortForm off, as kotlinc's
// checkChangingMeaningOfShortSyntax: an entry _, one whose name isn't
// that of the data class's property it reads (or Map.Entry's key or
// value), the first of a class that isn't a data class, and one of a
// data class's componentN that no property of its primary constructor
// gives.
func (c *Checker) shortFormWarnings(s *syntax.Destructure) {
	fs := c.u.features
	if !fs.On(langfeat.DeprecateNameMismatchInShortDestructuringWithParentheses) || fs.On(langfeat.EnableNameBasedDestructuringShortForm) {
		return
	}
	if f := s.Form; f != nil && (f.Full || f.Short || f.Bracket.Line != 0) {
		return
	}
	if len(s.Stmts) == 0 || s.Stmts[0].Sym == nil {
		return
	}
	t := s.Stmts[0].Sym.Type
	if t.K != types.Class || t.C == nil || t.IsFunc() {
		return
	}
	var props []string
	mapEntry := false
	switch {
	case t.C.Data:
		props = dataProps(t.C)
	case isMapEntry(t.C):
		props, mapEntry = []string{"key", "value"}, true
	}
	for i, name := range s.Names {
		p := s.P
		if i < len(s.NamesP) {
			p = s.NamesP[i]
		}
		if s.Form.Unnamed(s.Names, i) {
			c.warnf(p, "DESTRUCTURING_SHORT_FORM_UNDERSCORE", "this syntax will be used for name-based destructuring in a future release, and an underscore without renaming will become an error.\nUse name-based destructuring syntax '(val x, ...)' and drop the unused entry, or use the new positional destructuring syntax '[_, ...]'.\nSee https://kotl.in/name-based-destructuring for more information")
			continue
		}
		var prop string
		if i < len(props) {
			prop = props[i]
		}
		switch {
		case !t.C.Data && !mapEntry:
			if i == 0 {
				c.warnf(p, "DESTRUCTURING_SHORT_FORM_OF_NON_DATA_CLASS", "this syntax will be used for name-based destructuring in a future release which will stop compiling or change its meaning for non-data class '%s'.\nUse the new positional destructuring syntax '[%s, ...]' to prepare for the transition.\nSee https://kotl.in/name-based-destructuring for more information", t, name)
			}
		case prop == "" && t.C.Data:
			c.warnf(p, "DESTRUCTURING_SHORT_FORM_OF_NON_DATA_CLASS", "this syntax will be used for name-based destructuring in a future release which will stop compiling or change its meaning for custom component operators of data class '%s'.\nUse the new positional destructuring syntax '[%s, ...]' to prepare for the transition.\nSee https://kotl.in/name-based-destructuring for more information", t, name)
		case prop != "" && prop != name:
			c.warnf(p, "DESTRUCTURING_SHORT_FORM_NAME_MISMATCH", "variable name '%s' differs from accessed property name '%s'. This syntax will be used for name-based destructuring in a future release, and this code will change its meaning.\nUse the full name-based destructuring syntax '(val %s = %s, ...)', the new positional destructuring syntax '[%s, ...]', or align the names to prepare for the transition.\nSee https://kotl.in/name-based-destructuring for more information", name, prop, name, prop, name)
		}
	}
}

// dataProps returns the names of the properties of data class cls's
// primary constructor, in order: the parameters of the copy() it gets.
func dataProps(cls *types.ClassSym) []string {
	cls.Ensure()
	for _, f := range cls.Methods["copy"] {
		if f.Owner != cls || len(f.Params) == 0 || len(f.TypeParams) > 0 {
			continue
		}
		all := true
		for _, p := range f.Params {
			all = all && p.Default
		}
		if !all {
			continue
		}
		names := make([]string, len(f.Params))
		for i, p := range f.Params {
			names[i] = p.Name
		}
		return names
	}
	if f := cls.HiddenPrimary; f != nil {
		names := make([]string, len(f.Params))
		for i, p := range f.Params {
			names[i] = p.Name
		}
		return names
	}
	return nil
}

// isMapEntry reports whether cls is kotlin.collections.Map.Entry.
func isMapEntry(cls *types.ClassSym) bool {
	return cls.DisplayName() == "Map.Entry"
}

// shadowParamEntry declares v in place of the variable of its name that
// an entry of a lambda's destructured parameter declared in the same
// scope, the lambda's body, which v shadows as it would the parameter
// itself, and reports whether there was one.
func (c *Checker) shadowParamEntry(v *types.VarSym) bool {
	for i, w := range c.scope.vars {
		if w.Name == v.Name && c.paramEntries[w] {
			v.Shadowed = true
			c.scope.vars[i] = v
			return true
		}
	}
	return false
}
