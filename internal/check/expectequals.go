package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Under StrictEquals, K2 compares the equality bounds of the equals of an
// expect class and its actual class or typealias's class: the bounds of
// equals that both declare (EXPECT_ACTUAL_INCOMPATIBLE_EQUALITY_BOUNDS,
// reported on the actual one, which needn't be declared actual), or else
// of the equals the actual class inherits or generates, a data class's
// (EXPECT_ACTUAL_INCOMPATIBLE_CLASS_SCOPE, on the actual class or
// typealias).

// expectEqualityBounds reports the actual classes and typealiases of c's
// file whose equality bounds differ from their expect classes'.
func (c *Checker) expectEqualityBounds() {
	if !c.strictEqualsOn() {
		return
	}
	for _, p := range c.expectPairs {
		e, ok := p.e.(*syntax.ClassDecl)
		if !ok || e.Interface || e.Annotation {
			continue
		}
		var cls *types.ClassSym
		switch a := p.a.(type) {
		case *syntax.ClassDecl:
			cls = a.Sym
		case *syntax.TypeAliasDecl:
			if a.Sym != nil && a.Sym.Resolved && a.Sym.Type.K == types.Class {
				cls = a.Sym.Type.C
			}
		}
		if cls == nil || cls.Interface {
			continue
		}
		et, ok := c.expectClassBound(p.ec, e)
		if !ok {
			continue
		}
		at, own := c.classBound(cls, 0)
		if sameBound(et, at) {
			continue
		}
		if d, ok := ownEquals(own, p.a); ok {
			c.errorf(declNamePos(d), "EXPECT_ACTUAL_INCOMPATIBLE_EQUALITY_BOUNDS", "the equality bound of 'equals' of actual class '%s' is different from that of its expected declaration", cls.DisplayName())
			continue
		}
		kind := "class"
		if _, ok := p.a.(*syntax.TypeAliasDecl); ok {
			kind = "typealias"
		}
		c.errorf(declNamePos(p.a), "EXPECT_ACTUAL_INCOMPATIBLE_CLASS_SCOPE", "actual %s %s has a member 'equals' whose equality bound is different from that of its expected declaration", kind, declName(p.a))
	}
}

// ownEquals returns the declaration of own, the equals an actual class
// declares, if actual declaration a is that class.
func ownEquals(own *types.FunSym, a syntax.Decl) (*syntax.FunDecl, bool) {
	cd, ok := a.(*syntax.ClassDecl)
	if own == nil || !ok {
		return nil, false
	}
	d, ok := own.Decl.(*syntax.FunDecl)
	return d, ok && slices.Contains(cd.Members, syntax.Decl(d))
}

func sameBound(a, b types.Type) bool {
	if a.K == types.Invalid || b.K == types.Invalid {
		return a.K == b.K
	}
	return a.String() == b.String()
}

// expectClassBound returns the equality bound of the equals of expect
// class e, of ec's file, as classBound computes an actual class's: its
// equals's @EqualityBound, or else that of its supertypes' equals; Invalid
// if it has none. It returns false if that isn't known.
func (c *Checker) expectClassBound(ec *Checker, e *syntax.ClassDecl) (types.Type, bool) {
	for _, m := range e.Members {
		f, ok := m.(*syntax.FunDecl)
		if !ok || f.Name != "equals" || f.Recv != nil || len(f.Params) != 1 || len(f.Contexts) > 0 {
			continue
		}
		for _, r := range ec.resolveAnnotationsQuietly(f.Params[0].Annotations, nil) {
			if r.cls == nil || r.cls.Name != "kotlin/EqualityBound" || r.a.Target != "" && r.a.Target != "param" {
				continue
			}
			if !r.known || len(r.values) != 1 || len(r.values[0].Elems) != 1 {
				return types.Type{}, false
			}
			cl, ok := r.values[0].Elems[0].X.(*syntax.ClassLit)
			if !ok || cl.Class.K != types.Class || cl.Class.C == nil {
				return types.Type{}, false
			}
			return starProjected(cl.Class.C), true
		}
		break // an override without the annotation, bounded as an inherited one
	}
	var bs []types.Type
	for _, s := range e.Supers {
		if s.Type == nil {
			continue
		}
		var t types.Type
		ec.quietly(func() { t = ec.resolveType(s.Type) })
		if t.K != types.Class || t.C == nil {
			if t.K == types.Any {
				continue
			}
			return types.Type{}, false
		}
		if b, _ := c.classBound(t.C, 1); b.K != types.Invalid && !slices.ContainsFunc(bs, func(o types.Type) bool { return sameBound(o, b) }) {
			bs = append(bs, b)
		}
	}
	switch len(bs) {
	case 0:
		return noBound, true
	case 1:
		return bs[0], true
	}
	for _, b := range bs {
		if !slices.ContainsFunc(bs, func(o types.Type) bool { return !c.subtype(b, o) }) {
			return b, true
		}
	}
	return c.intersect(bs), true
}
