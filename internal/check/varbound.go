package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// propBound returns the type of receiver type t, or of one of the types
// of an intersection t, whose property x reads: the first that has it,
// or, for an assignment's target, the first whose property is a var, as
// K2's intersection scope has the var: a.foo = null for an a of C & B, C's
// foo a val String and B's a var String?.
func (c *Checker) propBound(x *syntax.Member, t types.Type) types.Type {
	has := func(cls *types.ClassSym) bool { return c.hasProp(cls, x.Name) }
	if c.varTarget == x {
		c.varTarget = nil
		if b := c.boundWith(t, func(cls *types.ClassSym) bool { return c.hasVarProp(cls, x.Name) }); b != t {
			return b
		}
	}
	if b := c.specificPropBound(t, x.Name); b.K != types.Invalid {
		return b
	}
	return c.boundWith(t, has)
}

// specificPropBound returns the component of t, an intersection or a type
// parameter with several bounds, whose property name, of a class of the
// program, K2's intersection scope reads: the first that is a var, even
// where a val's type is narrower, String? for B's var foo: String? and
// C's val foo: String, and of vals alone the one whose type is a subtype
// of the others'. It is invalid if that is the first with the property,
// which kc reads anyway, or there is none.
func (c *Checker) specificPropBound(t types.Type, name string) types.Type {
	if t.K != types.TypeParam || len(t.Param().Bounds) < 2 {
		return types.InvalidType
	}
	var bounds, ts []types.Type
	mutable := -1
	for _, b := range t.Param().Bounds {
		cls := c.classOf(b.NonNull())
		if cls == nil || cls.External {
			continue
		}
		p := c.userProp(cls, name)
		if p == nil || p.Owner == nil {
			continue
		}
		ensureVar(p)
		u := c.memberSubst(b.NonNull(), p.Owner).Apply(p.Type)
		if u.K == types.Invalid || u.HasVars() {
			return types.InvalidType
		}
		bounds, ts = append(bounds, b.NonNull()), append(ts, u)
		if p.Mutable && mutable < 0 {
			mutable = len(bounds) - 1
		}
	}
	if len(ts) < 2 || mutable == 0 {
		return types.InvalidType
	}
	if mutable > 0 {
		return bounds[mutable]
	}
	for i, u := range ts {
		if i == 0 {
			continue // the first is what kc reads anyway
		}
		if !slices.ContainsFunc(ts, func(o types.Type) bool { return !c.subtype(u, o) }) && !c.subtype(ts[0], u) {
			return bounds[i]
		}
	}
	return types.InvalidType
}

// hasVarProp reports whether class cls has a var property named name.
func (c *Checker) hasVarProp(cls *types.ClassSym, name string) bool {
	if p := c.userProp(cls, name); p != nil {
		return p.Mutable
	}
	found := false
	cls.Supertypes(func(s *types.ClassSym) bool {
		kp := s.KProps[name]
		found = kp != nil && kp.Setter != nil
		return kp == nil
	})
	return found
}
