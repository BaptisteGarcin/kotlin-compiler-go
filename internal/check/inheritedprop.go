package check

import (
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// inheritedPropImpl reports the property of supertype s, p, implemented
// in class cls, declared by d, by q, a concrete property cls inherits
// from another supertype, if q can't: a val can't implement a var, and
// q's type must be a subtype of p's.
func (c *Checker) inheritedPropImpl(d *syntax.ClassDecl, cls, s *types.ClassSym, p, q *types.VarSym) {
	if q == nil || q.Abstract || q.Owner == nil || q.Owner == cls || q.Owner.IsSubclassOf(s) {
		return
	}
	if sup := cls.Super; sup != nil && !sup.External && sup.IsSubclassOf(s) && (sup == q.Owner || sup.IsSubclassOf(q.Owner)) {
		// The program's superclass inherits both, and is where K2 reports
		// them: class C : BaseStr() of an abstract BaseStr with the error.
		return
	}
	this := cls.This()
	pt, qt := c.memberSubst(this, s).Apply(p.Type), c.memberSubst(this, q.Owner).Apply(q.Type)
	if pt.K == types.Invalid || qt.K == types.Invalid {
		return
	}
	switch {
	case p.Mutable && !q.Mutable:
		c.varByInheritedVal(d, p, q)
	case p.Mutable && pt != qt && !(c.subtype(pt, qt) && c.subtype(qt, pt)):
		c.errorf(d.P, "VAR_TYPE_MISMATCH_ON_INHERITANCE", "the types of the inherited var '%s' of %s and %s don't match: %s and %s", p.Name, s.Name, q.Owner.Name, pt, qt)
	case !c.subtype(qt, pt):
		c.errorf(d.P, "PROPERTY_TYPE_MISMATCH_ON_INHERITANCE", "the types of the inherited property '%s' of %s and %s don't match: %s isn't a subtype of %s", p.Name, s.Name, q.Owner.Name, qt, pt)
	}
}

// varByInheritedVal reports that class d's abstract var p, of an
// interface, is implemented by val v that it inherits from a superclass.
func (c *Checker) varByInheritedVal(d *syntax.ClassDecl, p, v *types.VarSym) {
	what := "class '" + d.Sym.DisplayName() + "'"
	if d.Sym.Anonymous {
		what = "object"
	}
	c.errorf(d.P, "VAR_IMPLEMENTED_BY_INHERITED_VAL_ERROR", "%s overrides 'var' property '%s' of %s with inherited 'val' property '%s' of %s",
		what, p.Name, p.Owner.DisplayName(), v.Name, v.Owner.DisplayName())
	// As K2, the val's type is judged as a var's too, which must be the
	// same: val y: Any for a var y: Number
	// (explicitBackingFieldAndMultipleIntersectionWithVar.kt).
	this := d.Sym.This()
	pt, vt := c.memberSubst(this, p.Owner).Apply(p.Type), c.memberSubst(this, v.Owner).Apply(v.Type)
	if pt.K != types.Invalid && vt.K != types.Invalid && pt != vt && !(c.subtype(pt, vt) && c.subtype(vt, pt)) {
		c.errorf(d.P, "VAR_TYPE_MISMATCH_ON_INHERITANCE", "the types of the inherited var '%s' of %s and %s don't match: %s and %s", p.Name, p.Owner.Name, v.Owner.Name, pt, vt)
	}
}

// inheritedVal returns the val of a superclass of cls that isn't
// abstract and has the name and context parameters of abstract var p.
func inheritedVal(cls *types.ClassSym, p *types.VarSym) *types.VarSym {
	if !p.Mutable || p.Owner == nil || !p.Owner.Interface || len(p.Contexts) > 0 {
		return nil
	}
	for sc := cls.Super; sc != nil; sc = sc.Super {
		if sc.External {
			return nil
		}
		if v := sc.Prop(p.Name); v != nil && v.Owner == sc {
			if v.Abstract || v.Mutable || v.Private || len(v.Contexts) > 0 {
				return nil
			}
			return v
		}
	}
	return nil
}
