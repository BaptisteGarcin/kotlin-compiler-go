package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Strict equality (StrictEquals, off by default in Kotlin 2.5, and
// test-only in kotlinc): @EqualityBound(X::class) on the parameter of an
// equals that overrides Any's bounds the values it can be equal to. The
// parameter is an X in the body, a == b being true makes b an X, and a
// comparison of values outside each other's bounds is warned of. A
// class's equals without the annotation inherits the bounds of those it
// overrides, and a data or value class's generated equals is bounded by
// the class. kc ports kotlinc's FirTypeResolveTransformer (the bound),
// FirStatusResolver (inheriting it), FirExplicitEqualityBoundAnnotation-
// Checker, FirEqualityBoundOverrideChecker, the equality bound part of
// FirEqualityCompatibilityChecker, and the data flow's smart casts.

// strictEqualsOn reports whether StrictEquals is on.
func (c *Checker) strictEqualsOn() bool {
	return c.u.features.On(langfeat.StrictEquals)
}

// isEqualsFun reports whether f is an equals that overrides Any's: a
// member equals(Any?): Boolean without a receiver or context parameters.
func isEqualsFun(f *types.FunSym) bool {
	if f == nil || f.Name != "equals" || f.Ext || f.Static || f.Owner == nil || len(f.Params) != 1 || len(f.Contexts) > 0 {
		return false
	}
	t := f.Params[0].Type
	return t.K == types.Any && (t.N || t.P) || t.K == types.Class && t.C.Name == "java/lang/Object"
}

// equalityBoundAnnotation returns the @EqualityBound of parameter p, if
// it has one, and whether its name is a typealias of it, which kotlinc
// recognizes only after it resolves the bound's type
// (UNRESOLVED_EQUALITY_BOUND_ARGUMENT).
func (c *Checker) equalityBoundAnnotation(p *syntax.Param) (*syntax.Annotation, bool) {
	for i := range p.Annotations {
		a := &p.Annotations[i]
		if a.Target != "" && a.Target != "param" {
			continue
		}
		cls := c.lookupClass(a.Name)
		if cls == nil || cls.Name != "kotlin/EqualityBound" {
			continue
		}
		al := c.lookupAlias(a.Name)
		if d, ok := aliasDecl(al); ok && d.Actual && c.inCommon {
			// An expect annotation class in a common file, which its
			// platform's actual typealias doesn't make an @EqualityBound
			// there.
			continue
		}
		return a, al != nil
	}
	return nil, false
}

// boundDiag is a declaration error of an @EqualityBound, which its
// annotation's checks report.
type boundDiag struct {
	p        syntax.Pos
	name     string
	msg      string
	notSuper bool // EQUALITY_BOUND_NOT_SUPERTYPE_OF_CONTAINING_CLASS, checked once supertypes are known
}

// declareEqualityBound resolves the @EqualityBound of the parameter of
// d, a function of class owner, if d is an equals that overrides Any's
// and StrictEquals is on, as kotlinc's types phase does: the class the
// argument X::class names, star-projected, or what the typealias it
// names expands to. One that doesn't resolve is an error type.
func (c *Checker) declareEqualityBound(d *syntax.FunDecl, owner *types.ClassSym) {
	// Its return type isn't resolved yet; an equals of another is an error
	// of its own.
	if !c.strictEqualsOn() || owner == nil || d.Name != "equals" || d.Recv != nil || len(d.Params) != 1 || len(d.Contexts) > 0 {
		return
	}
	p := d.Params[0]
	if p.Sym == nil || p.Sym.Type != types.AnyType.Nullable() || p.Sym.EqualityBound != nil {
		return
	}
	a, aliased := c.equalityBoundAnnotation(p)
	if a == nil {
		return
	}
	bound := types.InvalidType
	defer func() { p.Sym.EqualityBound = &bound }()
	if aliased {
		c.boundDiags(a, boundDiag{p: boundArgPos(a), name: "UNRESOLVED_EQUALITY_BOUND_ARGUMENT", msg: "Equality bound argument was not resolved during type resolution."})
		return
	}
	var arg *syntax.AnnotationArg
	for i := range a.Args {
		if a.Args[i].Name == "" || a.Args[i].Name == "bound" {
			arg = &a.Args[i]
			break
		}
	}
	if arg == nil {
		return
	}
	toks := arg.Toks
	n := len(toks)
	if n < 3 || toks[n-2].Kind != syntax.COLON_COLON || toks[n-1].Text != "class" {
		return
	}
	lhs := toks[:n-2]
	// The type arguments written on the class, A<*>::class: kotlinc's
	// types phase reads them, its body phase, which gives the class
	// literal's type, doesn't.
	var targs []syntax.Token
	if i := slices.IndexFunc(lhs, func(t syntax.Token) bool { return t.Kind == syntax.LT }); i >= 0 {
		lhs, targs = lhs[:i], lhs[i:]
	}
	var name strings.Builder
	for _, t := range lhs {
		if t.Kind != syntax.IDENT && t.Kind != syntax.DOT {
			return
		}
		name.WriteString(t.Text)
	}
	pos := toks[0].Pos
	if al := c.lookupAlias(name.String()); al != nil {
		c.resolveAlias(al)
		t := al.Type
		if t.K != types.Class || t.C == nil {
			return
		}
		stars := types.Subst{}
		for _, tp := range al.TypeParams {
			stars[tp] = types.Arg{V: types.Star}
		}
		t = stars.Apply(t)
		bound = t.NonNull()
		if t.A != nil && slices.ContainsFunc(t.A.List, func(a types.Arg) bool { return a.V != types.Star }) {
			c.boundDiags(a, boundDiag{p: pos, name: "EQUALITY_BOUND_ARGUMENT_EXPANDS_TO_NON_STAR_PROJECTED",
				msg: "Equality bound argument must be a star-projected type, but expands to '" + t.String() + "'."})
			return
		}
	} else {
		if cls, vals, ok := c.starClasses(name.String()); ok && len(targs) == 0 && len(lhs) == 1 {
			// A name star imports give several classes of: the class
			// literal's, the body phase's, is the one that is a value,
			// if one is, and the types phase finds them all (KT-88044).
			// If none is, it is the class literal's NONE_APPLICABLE.
			if len(vals) == 1 {
				var names []string
				for _, k := range cls {
					names = append(names, starProjected(k).String())
				}
				c.boundDiags(a, boundDiag{p: pos, name: "AMBIGUOUSLY_RESOLVED_EQUALITY_BOUND_ARGUMENT",
					msg: "Equality bound argument is ambiguous between following candidates: " + strings.Join(names, ", ") + "."})
			}
			return
		}
		cls := c.classRef(qualifiedExpr(name.String(), pos))
		if cls == nil {
			if name.String() != "Any" && name.String() != "kotlin.Any" {
				return
			}
			bound = types.AnyType
		} else {
			cls.Ensure()
			bound = starProjected(cls)
		}
		if typ := c.typePhaseClass(lhs); cls != nil && typ != nil && typ != cls {
			// A.B where A first names a hidden nested class: the types
			// phase resolves the chain from it, the body phase from the
			// class past it.
			bound = starProjected(typ)
			c.boundDiags(a, boundDiag{p: pos, name: "AMBIGUOUSLY_RESOLVED_EQUALITY_BOUND_ARGUMENT",
				msg: "Equality bound argument is ambiguous between following candidates: " + bound.String() + ", " + starProjected(cls).String() + "."})
			return
		}
		if len(targs) > 0 && !starTokens(targs) {
			// B<String>::class: the types phase's B<String> isn't the
			// body phase's B<*>.
			c.boundDiags(a, boundDiag{p: pos, name: "AMBIGUOUSLY_RESOLVED_EQUALITY_BOUND_ARGUMENT",
				msg: "Equality bound argument is ambiguous between following candidates: " + bound.String() + "."})
			bound = types.InvalidType
			return
		}
	}
	c.boundDiags(a, boundDiag{p: pos, notSuper: true})
}

// typePhaseClass returns the class that qualified name lhs, A.B, names
// when its first name is of a nested class deprecated with level HIDDEN,
// as kotlinc's types phase resolves it: from that class, which its body
// phase, as classRef, passes over. It is nil if the first name names no
// such class.
func (c *Checker) typePhaseClass(lhs []syntax.Token) *types.ClassSym {
	if len(lhs) < 3 || lhs[0].Kind != syntax.IDENT {
		return nil
	}
	cls := c.nestedClassifier(lhs[0].Text).cls
	if !hiddenClass(cls) {
		return nil
	}
	for i := 2; cls != nil && i < len(lhs); i += 2 {
		cls = c.nestedOf(cls, lhs[i].Text)
	}
	return cls
}

// starTokens reports whether the type argument tokens ts are <*, ..., *>.
func starTokens(ts []syntax.Token) bool {
	for i, t := range ts {
		switch {
		case i == 0 && t.Kind == syntax.LT, i == len(ts)-1 && t.Kind == syntax.GT:
		case i%2 == 1 && t.Kind == syntax.STAR, i%2 == 0 && t.Kind == syntax.COMMA:
		default:
			return false
		}
	}
	return len(ts) >= 3
}

// boundArgPos returns the position of the argument of @EqualityBound a.
func boundArgPos(a *syntax.Annotation) syntax.Pos {
	if len(a.Args) > 0 && len(a.Args[0].Toks) > 0 {
		return a.Args[0].Toks[0].Pos
	}
	return a.P
}

// boundDiags records d for annotation a, reported by its checks.
func (c *Checker) boundDiags(a *syntax.Annotation, d boundDiag) {
	c.u.eqBoundDiags.Store(a, d)
}

// starProjected returns cls's type with its type arguments star-projected.
func starProjected(cls *types.ClassSym) types.Type {
	if len(cls.TypeParams) == 0 {
		return types.ClassType(cls)
	}
	args := make([]types.Arg, len(cls.TypeParams))
	for i := range args {
		args[i] = types.Arg{V: types.Star}
	}
	return types.GenericType(cls, args)
}

// checkEqualityBound reports the errors of @EqualityBound a on the
// parameter of equals d, of class owner, with StrictEquals on, as
// FirExplicitEqualityBoundAnnotationChecker: its argument resolved
// differently by the types and body phases, or to a type that isn't
// star-projected or a supertype of the class.
func (c *Checker) checkEqualityBound(d *syntax.FunDecl, owner *types.ClassSym, a *syntax.Annotation) {
	v, ok := c.u.eqBoundDiags.Load(a)
	if !ok {
		return
	}
	bd := v.(boundDiag)
	if !bd.notSuper {
		c.errorf(bd.p, bd.name, "%s", bd.msg)
		return
	}
	b := d.Params[0].Sym.EqualityBound
	if b == nil || b.K == types.Invalid {
		return
	}
	self := starProjected(owner)
	if !c.subtype(self, *b) {
		c.errorf(bd.p, "EQUALITY_BOUND_NOT_SUPERTYPE_OF_CONTAINING_CLASS", "Equality bound type '%s' is not a supertype of the containing class '%s'.", *b, self)
	}
}

// noBound is a class's equality bound when it has none.
var noBound = types.InvalidType

// classEqualityBound returns the equality bound of the equals of cls's
// instances, if it has one: its own equals's, or else that of the equals
// it inherits; Invalid if none. A bound that doesn't resolve is reported
// as none.
func (c *Checker) classEqualityBound(cls *types.ClassSym) (types.Type, bool) {
	t, _ := c.classBound(cls, 0)
	return t, t.K != types.Invalid
}

// eqBound is a class's equality bound, as classBound computes it.
type eqBound struct {
	t types.Type
	// own is the equals the class declares, or nil.
	own *types.FunSym
}

// classBound returns the equality bound of cls's equals, Invalid if it
// has none, and the equals cls declares, if any.
func (c *Checker) classBound(cls *types.ClassSym, depth int) (types.Type, *types.FunSym) {
	if cls == nil || depth > 50 {
		return noBound, nil
	}
	if v, ok := c.u.eqBounds.Load(cls); ok {
		b := v.(eqBound)
		return b.t, b.own
	}
	cls.Ensure()
	var own *types.FunSym
	for _, f := range cls.Methods["equals"] {
		if _, deleg := f.Decl.(*syntax.Delegated); f.Owner == cls && isEqualsFun(f) && !f.Synthesized && !deleg {
			own = f
			break
		}
	}
	t := noBound
	switch {
	case own != nil && own.Params[0].EqualityBound != nil:
		t = *own.Params[0].EqualityBound
	case own != nil:
		// An override without the annotation: the intersection of the
		// bounds of those it overrides.
		var bs []types.Type
		for _, s := range directSupers(cls) {
			if b, _ := c.classBound(s, depth+1); b.K != types.Invalid {
				bs = append(bs, b)
			}
		}
		if len(bs) > 0 {
			t = c.intersect(bs)
		}
	case (cls.Data || cls.Value || cls.FullValue && cls.Final) && !cls.Interface && !c.finalSuperEquals(cls):
		// The generated equals.
		t = starProjected(cls)
	default:
		t = c.inheritedBound(cls, depth)
	}
	c.u.eqBounds.Store(cls, eqBound{t, own})
	return t, own
}

// inheritedBound returns the bound of the equals that cls, which doesn't
// declare one, inherits from its supertypes: the one bound that is a
// subtype of the others, as kotlinc's intersection override picks, or
// else their intersection.
func (c *Checker) inheritedBound(cls *types.ClassSym, depth int) types.Type {
	var bs []types.Type
	for _, s := range directSupers(cls) {
		if b, _ := c.classBound(s, depth+1); b.K != types.Invalid && !slices.Contains(bs, b) {
			bs = append(bs, b)
		}
	}
	switch len(bs) {
	case 0:
		return noBound
	case 1:
		return bs[0]
	}
	for _, b := range bs {
		if !slices.ContainsFunc(bs, func(o types.Type) bool { return !c.subtype(b, o) }) {
			return b
		}
	}
	return c.intersect(bs)
}

// finalSuperEquals reports whether a superclass of cls declares a final
// equals, which a data class doesn't generate its own over.
func (c *Checker) finalSuperEquals(cls *types.ClassSym) bool {
	for k := cls.Super; k != nil; k = k.Super {
		k.Ensure()
		for _, f := range k.Methods["equals"] {
			if f.Owner == k && isEqualsFun(f) && f.Final {
				return true
			}
		}
	}
	return false
}

// equalityBoundOf returns the equality bound of values of type t, as
// kotlinc's calculateEqualityBoundType: that of the equals of t's class,
// of the bounds of a type parameter, or of an intersection's components
// (as inheritedBound picks), nullable if t is.
func (c *Checker) equalityBoundOf(t types.Type) (types.Type, bool) {
	b, ok := c.equalityBoundOf1(t.Flex().NonNull(), 0)
	if !ok {
		return noBound, false
	}
	if types.MayBeNull(t) {
		b = b.Nullable()
	}
	return b, true
}

func (c *Checker) equalityBoundOf1(t types.Type, depth int) (types.Type, bool) {
	if depth > 10 {
		return noBound, false
	}
	switch {
	case t.K == types.Class && t.C != nil:
		return c.classEqualityBound(t.C)
	case t.IsParam() || t.IsIntersection():
		var bs []types.Type
		for _, u := range t.Param().Bounds {
			if b, ok := c.equalityBoundOf1(u.Flex().NonNull(), depth+1); ok && !slices.Contains(bs, b) {
				bs = append(bs, b)
			}
		}
		switch len(bs) {
		case 0:
			return noBound, false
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
	return noBound, false
}

// equalsBodyBound returns the bound that the parameter of d, an equals
// of class cls, has in d's body, if any.
func (c *Checker) equalsBodyBound(d *syntax.FunDecl, cls *types.ClassSym) (types.Type, bool) {
	if !c.strictEqualsOn() || cls == nil || d.Sym == nil || !isEqualsFun(d.Sym) || d.Sym.Owner != cls {
		return noBound, false
	}
	if b := d.Sym.Params[0].EqualityBound; b != nil {
		return *b, b.K != types.Invalid
	}
	t, own := c.classBound(cls, 0)
	if own != d.Sym {
		return noBound, false
	}
	return t, t.K != types.Invalid
}

// equalityBoundNarrows returns the smart cast that a == b being true
// gives b, a stable value, as kotlinc's data flow: b is of the equality
// bound of a's type.
func (c *Checker) equalityBoundNarrows(x *syntax.Binary) []narrow {
	if !c.strictEqualsOn() || x.Op != syntax.EQ && x.Op != syntax.NE {
		return nil
	}
	b, ok := c.equalityBoundOf(x.X.Type())
	if !ok {
		return nil
	}
	return c.boundNarrow(x.Y, b)
}

// boundNarrow returns the smart cast of e, if it is a stable value, to
// bound b.
func (c *Checker) boundNarrow(e syntax.Expr, b types.Type) []narrow {
	k, ok := c.narrowKeyOf(e)
	if !ok || k.t.K == types.Invalid || c.subtype(k.t, b) {
		return nil
	}
	k.t = c.narrowedTo(k.t, b, false)
	return []narrow{k}
}

// equalsCallNarrows returns the smart cast that a.equals(b), or
// a?.equals(b), returning true gives b: the equality bound of the
// called equals.
func (c *Checker) equalsCallNarrows(call *syntax.Call) []narrow {
	if !c.strictEqualsOn() || len(call.Args) != 1 {
		return nil
	}
	m, ok := call.Fun.(*syntax.Member)
	if !ok || m.Name != "equals" || call.Sym == nil || !isEqualsFun(call.Sym) {
		return nil
	}
	b, ok := c.equalityBoundOf(m.X.Type().NonNull())
	if !ok {
		return nil
	}
	return c.boundNarrow(call.Args[0], b)
}

// Use-site checks.

// boundApplicability is how a comparison of two values fares by their
// equality bounds.
type boundApplicability int

const (
	boundsOK    boundApplicability = iota
	boundsLeft                     // the right side and the left's bound are incompatible
	boundsRight                    // the left side and the right's bound are incompatible
	boundsWeak                     // neither side is within the other's bound
)

// boundsApplicability is FirEqualityCompatibilityChecker's
// checkEqualityApplicabilityByEqualityBounds for values of types l and r.
func (c *Checker) boundsApplicability(l, r types.Type) boundApplicability {
	lb, lok := c.equalityBoundOf(l)
	rb, rok := c.equalityBoundOf(r)
	switch {
	case lok && c.rules1Types(lb, r):
		return boundsLeft
	case rok && c.rules1Types(l, rb):
		return boundsRight
	case lok && rok && !c.subtype(l.Flex().NonNull(), rb.NonNull()) && !c.subtype(r.Flex().NonNull(), lb.NonNull()):
		return boundsWeak
	}
	return boundsOK
}

// rules1Types reports whether values of types l and r can't be the same
// object by RULES1 (see rules1).
func (c *Checker) rules1Types(l, r types.Type) bool {
	li, ok1 := c.castInfo(l.Flex(), 0)
	ri, ok2 := c.castInfo(r.Flex(), 0)
	return ok1 && ok2 && c.rules1(li, ri)
}

// equalityBoundWarnings warns of x, a == b or a != b that the checks of
// the operands' types left alone, whose operands are outside each other's
// equality bounds: as declared, or as smart cast, where the smart cast
// may make a weak mismatch go away.
func (c *Checker) equalityBoundWarnings(x *syntax.Binary) {
	if !c.strictEqualsOn() || x.Op != syntax.EQ && x.Op != syntax.NE {
		return
	}
	lt, rt := x.X.Type(), x.Y.Type()
	if lt.K == types.Invalid || rt.K == types.Invalid {
		return
	}
	c.boundWarnings(syntax.StartPos(x), originalType(x.X, lt), originalType(x.Y, rt), lt, rt)
}

// boundWarnings reports the comparison at p of operands of types lt and
// rt, of types lo and ro without their smart casts, if their equality
// bounds make it inapplicable, as kotlinc's
// checkEqualityApplicabilityByEqualityBounds: the weak form not where
// only the smart casts make it so.
func (c *Checker) boundWarnings(p syntax.Pos, lo, ro, lt, rt types.Type) {
	cast := lo != lt || ro != rt
	switch a := c.boundsApplicability(lo, ro); {
	case a == boundsOK:
	case a == boundsWeak && cast:
	default:
		c.boundWarning(p, a, lt, rt)
		return
	}
	if !cast {
		return
	}
	if a := c.boundsApplicability(lt, rt); a != boundsOK {
		c.boundWarning(p, a, lt, rt)
	}
}

// boundWarning reports the comparison at p, of operands of types l and
// r, inapplicable by their equality bounds as a says.
func (c *Checker) boundWarning(p syntax.Pos, a boundApplicability, l, r types.Type) {
	bound := func(t types.Type) types.Type {
		if b, ok := c.equalityBoundOf(t); ok {
			return b
		}
		return types.AnyType.Nullable()
	}
	switch a {
	case boundsLeft:
		c.warnf(p, "EQUALITY_NOT_APPLICABLE_BY_EQUALITY_BOUNDS", "Equality operator is not applicable: equality bound type of left-hand side '%s' and type of right-hand side '%s' are incompatible.", bound(l), r)
	case boundsRight:
		c.warnf(p, "EQUALITY_NOT_APPLICABLE_BY_EQUALITY_BOUNDS", "Equality operator is not applicable: type of left-hand side '%s' and equality bound type of right-hand side '%s' are incompatible.", l, bound(r))
	case boundsWeak:
		c.warnf(p, "EQUALITY_SUSPICIOUS_BY_EQUALITY_BOUNDS", "Suspicious equality: '%s' is not a subtype of '%s' and '%s' is not a subtype of '%s'.", l, bound(r), r, bound(l))
	}
}

// Declaration-site checks of inherited bounds.

// superEquals is the equals a class inherits from one of its direct
// supertypes, as equalityBoundOverrides compares them.
type superEquals struct {
	decl      *types.ClassSym // the class that declares it; nil for Any's
	bound     types.Type      // Invalid if none
	abstract  bool
	delegated bool // implemented by delegation to an interface
}

// effectiveEquals returns the equals that values of class s have, and
// whether it is one (an interface that doesn't declare one has Any's,
// which every other subsumes).
func (c *Checker) effectiveEquals(s *types.ClassSym) (superEquals, bool) {
	if s.Name == "java/lang/Object" || s.Name == "kotlin/Any" {
		return superEquals{bound: noBound}, true
	}
	b, own := c.classBound(s, 0)
	if own != nil {
		return superEquals{decl: s, bound: b, abstract: own.Abstract}, true
	}
	if (s.Data || s.Value || s.FullValue && s.Final) && !s.Interface && b.K != types.Invalid {
		return superEquals{decl: s, bound: b}, true // generated
	}
	if s.Interface {
		if b.K == types.Invalid {
			return superEquals{}, false
		}
		decl := s
		for _, i := range s.Interfaces {
			if e, ok := c.effectiveEquals(i); ok && e.decl != nil {
				decl = e.decl
				break
			}
		}
		return superEquals{decl: decl, bound: b, abstract: true}, true
	}
	if s.Super != nil {
		if e, ok := c.effectiveEquals(s.Super); ok && e.decl != nil {
			e.bound = b
			return e, true
		}
	}
	return superEquals{bound: b}, true // Any's
}

// equalityBoundOverrides reports the equality bounds of class d's equals
// that don't fit those it inherits, with StrictEquals on, as kotlinc's
// FirEqualityBoundOverrideChecker: its own equals's bound must be a
// subtype of those of the equals it overrides
// (EQUALITY_BOUND_MISMATCH_ON_INHERITANCE), its bound mustn't be an
// intersection of unrelated inherited ones
// (INHERITED_INTERSECTION_EQUALITY_BOUND), and an equals it inherits
// from one supertype and that implements another's must fit that one
// (reported on the class, ..._BY_DELEGATION if delegation implements
// it).
func (c *Checker) equalityBoundOverrides(d *syntax.ClassDecl) {
	cls := d.Sym
	if !c.strictEqualsOn() || cls == nil {
		return
	}
	bound, own := c.classBound(cls, 0)
	var fd *syntax.FunDecl
	if own != nil {
		fd, _ = own.Decl.(*syntax.FunDecl)
	}
	pos := d.P
	if fd != nil {
		pos = fd.P
	}
	sig := func(k *types.ClassSym) string {
		return "'fun equals(other: Any?): Boolean' defined in '" + k.DisplayName() + "'"
	}
	if fd != nil {
		if bound.K == types.Invalid && own.Params[0].EqualityBound != nil {
			return // unresolved
		}
		for _, s := range directSupers(cls) {
			sb, _ := c.classBound(s, 0)
			if sb.K == types.Invalid || bound.K != types.Invalid && c.subtype(bound, sb) {
				continue
			}
			decl := s
			if e, ok := c.effectiveEquals(s); ok && e.decl != nil {
				decl = e.decl
			}
			c.errorf(pos, "EQUALITY_BOUND_MISMATCH_ON_INHERITANCE", "%s clashes with %s: equality bounds are incompatible.", sig(cls), sig(decl))
			return
		}
	}
	generated := (cls.Data || cls.Value || cls.FullValue && cls.Final) && !cls.Interface && !c.finalSuperEquals(cls)
	if own == nil && !generated && c.implBoundMismatch(d, pos, sig, !bound.IsIntersection()) {
		return
	}
	if bound.IsIntersection() {
		c.errorf(pos, "INHERITED_INTERSECTION_EQUALITY_BOUND", "Equality bound of '%s' is inferred to intersection type '%s'. Specify explicit equality bound.", "equals", bound)
	}
}

// implBoundMismatch checks the equals that the class of d, which
// declares none, inherits from an intersection of its supertypes': the
// one implementation, if there is one, against the others; viaJava, also
// those a Java superclass, declaring none, inherits. It reports whether
// it found a mismatch.
func (c *Checker) implBoundMismatch(d *syntax.ClassDecl, pos syntax.Pos, sig func(*types.ClassSym) string, viaJava bool) bool {
	cls := d.Sym
	delegated := delegatedIfaces(d)
	var es []superEquals
	var add func(supers []*types.ClassSym, depth int)
	add = func(supers []*types.ClassSym, depth int) {
		for _, s := range supers {
			if _, own := c.classBound(s, 0); viaJava && own == nil && isJavaClass(s) && s.Name != "java/lang/Object" && depth < 50 {
				// A Java class's equals is the intersection of those it
				// inherits, which Java doesn't check: an inheritor does
				// when it isn't an intersection type, which is an error of
				// its own.
				add(directSupers(s), depth+1)
				continue
			}
			e, ok := c.effectiveEquals(s)
			if !ok {
				continue
			}
			if depth == 0 && slices.Contains(delegated, s) && e.decl != nil {
				e.abstract, e.delegated = false, true
			}
			es = append(es, e)
		}
	}
	add(directSupers(cls), 0)
	var live []superEquals
	for i, e := range es {
		subsumed := slices.ContainsFunc(es, func(o superEquals) bool {
			if o.decl == e.decl || o.decl == nil {
				return false
			}
			return e.decl == nil || o.decl != e.decl && c.isSubclass(types.ClassType(o.decl), e.decl)
		})
		if !subsumed && !slices.ContainsFunc(live, func(o superEquals) bool { return o.decl == e.decl }) {
			live = append(live, es[i])
		}
	}
	var impl *superEquals
	for i := range live {
		if !live[i].abstract {
			if impl != nil {
				return false
			}
			impl = &live[i]
		}
	}
	if impl == nil {
		return false
	}
	for _, o := range live {
		if &o == impl || o.decl == impl.decl || o.bound.K == types.Invalid {
			continue
		}
		if impl.bound.K != types.Invalid && c.subtype(impl.bound, o.bound) {
			continue
		}
		name, of := "EQUALITY_BOUND_MISMATCH_ON_INHERITANCE", impl.decl
		if impl.delegated {
			name, of = "EQUALITY_BOUND_MISMATCH_BY_DELEGATION", cls
		}
		what := "%s clashes with %s: equality bounds are incompatible."
		if impl.delegated {
			what = "%s clashes with %s from delegation: equality bounds are incompatible."
		}
		declOf := o.decl
		if of == nil {
			of = cls
		}
		c.errorf(pos, name, what, sig(of), sig(declOf))
		return true
	}
	return false
}

// aliasDecl returns the declaration of typealias al, if it is the
// program's.
func aliasDecl(al *types.AliasSym) (*syntax.TypeAliasDecl, bool) {
	if al == nil {
		return nil, false
	}
	d, ok := al.Decl.(*syntax.TypeAliasDecl)
	return d, ok
}
