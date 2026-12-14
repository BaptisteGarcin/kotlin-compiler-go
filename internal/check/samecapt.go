package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// kc has no captured types: a member's parameter whose type a receiver's
// projection captures takes Nothing (see docs/unsupported.md). K2 captures
// the projections of a stable receiver once, though, so a value read from
// the same receiver is of the same captured type and fits:
// a.set(0, a.get(0)) for an a: Array<*>, l.add(l[0]) for a
// MutableList<*>. sameCaptureArg tells those arguments apart.

// captRecv returns the stable local value that the receiver expression
// x reads, a parameter, a local val or var, or this, for which K2 reuses
// one captured type for its projections; nil if it isn't one.
func (c *Checker) captRecv(x syntax.Expr) *types.VarSym {
	switch x := x.(type) {
	case *syntax.Ident:
		if x.Member != nil || x.Sym == nil || x.Sym.Kind != types.Local && x.Sym.Kind != types.Param {
			return nil
		}
	case *syntax.This:
	default:
		return nil
	}
	return c.narrowSym(x)
}

// readOf returns the receiver of a, a member call, property read,
// indexed read or inner class constructor call, with the member's declared type and owner; a nil receiver
// if a is none of those.
func readOf(a syntax.Expr) (syntax.Expr, types.Type, *types.ClassSym) {
	if ix, ok := a.(*syntax.Index); ok && ix.Call != nil {
		a = ix.Call
	}
	if id, ok := a.(*syntax.Ident); ok && id.Member != nil {
		a = id.Member
	}
	switch a := a.(type) {
	case *syntax.Call:
		m, ok := a.Fun.(*syntax.Member)
		if !ok || m.Safe {
			return nil, types.Type{}, nil
		}
		// outer.Inner(), an inner class's constructor called on an
		// instance of its outer class, is of the inner class's type as
		// a member of the outer class, without type parameters of its
		// own: its outer ones are the outer class's.
		if k := a.Ctor; k != nil && k.Inner && k.Outer != nil {
			if len(k.TypeParams) != k.OuterParams {
				return nil, types.Type{}, nil
			}
			return m.X, k.This(), k.Outer
		}
		if a.Sym == nil || a.Sym.Owner == nil {
			return nil, types.Type{}, nil
		}
		return m.X, a.Sym.Ret, a.Sym.Owner
	case *syntax.Member:
		if a.Safe || a.Prop == nil || a.Prop.Owner == nil {
			return nil, types.Type{}, nil
		}
		return a.X, a.Prop.Type, a.Prop.Owner
	}
	return nil, types.Type{}, nil
}

// capturedType returns rt with its star and out projections replaced by
// fresh type parameters, which stand for their captures, and whether it
// had any.
func capturedType(rt types.Type) (types.Type, bool) {
	if rt.K != types.Class || rt.A == nil {
		return rt, false
	}
	args := slices.Clone(rt.A.List)
	changed := false
	for k, a := range args {
		if a.V == types.Star || a.V == types.Out {
			args[k] = types.Arg{T: types.ParamType(&types.TypeParamSym{Name: "Captured(" + a.String() + ")", Var: types.Inv})}
			changed = true
		}
	}
	return types.GenericType(rt.C, args), changed
}

// isCapture reports whether t is one of capt's captures (see
// capturedType).
func isCapture(t, capt types.Type) bool {
	return t.K == types.TypeParam && slices.ContainsFunc(capt.A.List, func(a types.Arg) bool { return a.T.IsParam() && a.T.Param() == t.Param() })
}

// assignedIn reports whether the var v is assigned in one of xs.
func assignedIn(v *types.VarSym, xs []syntax.Expr) bool {
	assigned := false
	for _, x := range xs {
		syntax.Inspect(x, func(n any) bool {
			if as, ok := n.(*syntax.Assign); ok {
				if id, ok := as.Target.(*syntax.Ident); ok && id.Sym == v {
					assigned = true
				}
			}
			return !assigned
		})
	}
	return assigned
}

// sameCaptureArg reports whether argument i of the member call x, passed
// for a parameter that a projection of the receiver's type makes Nothing,
// reads the same projection of the same stable receiver, which K2 captures
// once: a.set(0, a.get(0)) for an Array<*> a. For a parameter of the
// callee's own type parameter, see sameCaptureGenericArg.
func (c *Checker) sameCaptureArg(x *syntax.Call, cl *callee, i int) bool {
	if i >= len(x.Args) || cl == nil || cl.f == nil {
		return false
	}
	p := cl.param(i)
	if p == nil || p.Vararg {
		return false
	}
	if p.Type.IsParam() && slices.Contains(cl.f.TypeParams, p.Type.Param()) {
		return c.sameCaptureGenericArg(x, cl, i)
	}
	if cl.f.Owner == nil || !p.Type.IsParam() || p.Type.N && !p.Type.P {
		return false
	}
	m, ok := x.Fun.(*syntax.Member)
	if !ok || m.Safe {
		return false
	}
	r := c.captRecv(m.X)
	if r == nil {
		return false
	}
	ar, decl, owner := readOf(x.Args[i])
	if ar == nil || !decl.IsParam() || decl.N && !decl.P || c.captRecv(ar) != r {
		return false
	}
	// A var assigned before the argument is read may be another value.
	if isVar(r) && assignedIn(r, x.Args[:i+1]) {
		return false
	}
	rt := m.X.Type().NonNull()
	if !c.sameType(rt, ar.Type().NonNull()) {
		return false
	}
	capt, ok := capturedType(rt)
	if !ok {
		return false
	}
	want := c.memberSubst(capt, cl.f.Owner).Apply(p.Type)
	got := c.memberSubst(capt, owner).Apply(decl)
	return isCapture(want, capt) && got.K == types.TypeParam && got.Param() == want.Param()
}

// sameCaptureTypeArg reports whether argument i of the member call x, of
// type from, passed for a parameter whose type holds a type parameter
// that a projection of the receiver's type captures, is of that type as
// read from the same stable receiver, which K2 captures once:
// outer.set(outer.bar()) for an outer: Outer<out String> with fun bar():
// Inner and fun set(inner: Inner) of an inner class Inner. The capture
// is then in the outer class's argument of the inner class's type, which
// sameCaptureArg doesn't see.
func (c *Checker) sameCaptureTypeArg(x *syntax.Call, cl *callee, i int, from, want types.Type) bool {
	if i >= len(x.Args) || cl == nil || cl.f == nil || cl.f.Owner == nil {
		return false
	}
	if !want.Has(func(u types.Type) bool { return u.K == types.Nothing }) || c.subtype(from, want) {
		return false
	}
	p := cl.param(i)
	if p == nil || p.Vararg || p.Type.IsParam() || !p.Type.HasParams() {
		return false
	}
	m, ok := x.Fun.(*syntax.Member)
	if !ok || m.Safe {
		return false
	}
	r := c.captRecv(m.X)
	if r == nil {
		return false
	}
	ar, decl, owner := readOf(x.Args[i])
	if ar == nil || decl.IsParam() || c.captRecv(ar) != r {
		return false
	}
	if isVar(r) && assignedIn(r, x.Args[:i+1]) {
		return false
	}
	rt := m.X.Type().NonNull()
	if !c.sameType(rt, ar.Type().NonNull()) {
		return false
	}
	capt, ok := capturedType(rt)
	if !ok {
		return false
	}
	pt := c.memberSubst(capt, cl.f.Owner).Apply(p.Type)
	got := c.memberSubst(capt, owner).Apply(decl)
	if !pt.Has(func(u types.Type) bool { return isCapture(u, capt) }) {
		return false
	}
	return c.sameType(pt, got)
}

// typeAt returns the part of at in the position of the type parameter tp
// in pt, through invariant type arguments.
func typeAt(pt, at types.Type, tp *types.TypeParamSym) (types.Type, bool) {
	if pt.IsParam() && pt.Param() == tp {
		return at, true
	}
	if pt.K != types.Class || at.K != types.Class || pt.C != at.C || pt.A == nil || at.A == nil || pt.A.Len() != at.A.Len() {
		return types.Type{}, false
	}
	for k := range pt.A.Len() {
		if pa, aa := pt.A.Get(k), at.A.Get(k); pa.V == types.Inv && aa.V == types.Inv {
			if t, ok := typeAt(pa.T, aa.T, tp); ok {
				return t, true
			}
		}
	}
	return types.Type{}, false
}

// sameCaptureGenericArg is sameCaptureArg for a parameter of the callee's
// own type parameter T, which another argument's projection captured:
// encodeToString(sv.serializer, sv.value) for an sv: S<*> with
// val serializer: Foo<T> and val value: T, of fun <T> encodeToString(
// serializer: Foo<T>, value: T): both read the same capture.
func (c *Checker) sameCaptureGenericArg(x *syntax.Call, cl *callee, i int) bool {
	tp := cl.param(i).Type.Param()
	ar, decl, owner := readOf(x.Args[i])
	if ar == nil || !decl.IsParam() || decl.N && !decl.P {
		return false
	}
	r := c.captRecv(ar)
	if r == nil || isVar(r) && assignedIn(r, x.Args) {
		return false
	}
	rt := ar.Type().NonNull()
	capt, ok := capturedType(rt)
	if !ok {
		return false
	}
	got := c.memberSubst(capt, owner).Apply(decl)
	if !isCapture(got, capt) {
		return false
	}
	for j := range x.Args {
		pj := cl.param(j)
		if j == i || pj == nil {
			continue
		}
		arj, declj, ownerj := readOf(x.Args[j])
		if arj == nil || c.captRecv(arj) != r || !c.sameType(arj.Type().NonNull(), rt) {
			continue
		}
		gj := c.memberSubst(capt, ownerj).Apply(declj)
		if t, ok := typeAt(pj.Type.NonNull(), gj.NonNull(), tp); ok && t.IsParam() && t.Param() == got.Param() {
			return true
		}
	}
	return false
}
