package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// wrongRecvFuns returns the extension functions named name that a call
// could have chosen but for its receiver: the local ones, the program's,
// and those of the file's explicit and star imports. Not the standard
// library's default imports: kotlinc's tests without WITH_STDLIB have a
// standard library without most of those kc has.
func (c *Checker) wrongRecvFuns(name string) []*types.FunSym {
	var out []*types.FunSym
	seen := map[*types.FunSym]bool{}
	add := func(fs []*types.FunSym) {
		for _, f := range fs {
			if f.Ext && !seen[f] && !c.hiddenFun(f) && !deprecatedHidden(f) {
				seen[f] = true
				out = append(out, f)
			}
		}
	}
	if c.scope != nil {
		add(c.localExts(name))
	}
	// The implicit receivers' member extensions, which K2 takes as
	// candidates first: 1.ext() in a class C with fun String.ext().
	for _, t := range c.implicitRecvTypes() {
		if cls := c.classOf(t.NonNull()); cls != nil {
			add(memberExtMethods(cls, name))
		}
	}
	add(c.userFuns[name])
	add(c.funImports[name])
	add(c.funsOf(c.pkg, name))
	for _, p := range c.userStars {
		add(c.funsOf(p, name))
	}
	if c.u.ext.kotlin {
		for _, r := range c.starPkgs() {
			if !c.renamedAway(r.name, name) {
				add(c.u.ext.pkgFunsWhereIn(r, name, false, extFuns, nil))
			}
		}
	}
	return out
}

// wrongRecvProps is wrongRecvFuns for extension properties: their
// getters.
func (c *Checker) wrongRecvProps(name string) []*types.FunSym {
	var out []*types.FunSym
	seen := map[*types.FunSym]bool{}
	add := func(gs []*types.FunSym) {
		for _, g := range gs {
			if !seen[g] && !deprecatedHidden(g) {
				seen[g] = true
				out = append(out, g)
			}
		}
	}
	add(c.userExtProps[name])
	for _, mi := range c.memberImportsOf(name) {
		if mi.owner.Object && !mi.star {
			add(memberExtProps(mi.owner, mi.name)) // import Obj.ext
		}
	}
	add(c.pkg.ExtProps[name])
	for _, p := range c.userStars {
		add(p.ExtProps[name])
	}
	if c.u.ext.kotlin {
		for _, r := range c.starPkgs() {
			if !c.renamedAway(r.name, name) {
				add(c.u.ext.pkgExtPropsIn(r, name))
			}
		}
	}
	return out
}

// intersectionWrongRecv reports the call (or, with prop, the read) of
// name on an explicit receiver of an intersection type rt, A & B, that
// no function of the name takes, as K2 does: it counts as candidates
// the extensions of the standard library's default imports too, which
// it doesn't for other receivers (x.count() of an Any x is just
// unresolved): NONE_APPLICABLE for z.count() of the
// Comparable<*> & Serializable that if (b) "" else 1 is.
func (c *Checker) intersectionWrongRecv(p syntax.Pos, name string, rt types.Type, prop bool) bool {
	if rt.K == types.Invalid || !rt.NonNull().IsIntersection() {
		return false
	}
	return c.wrongReceiver1(p, name, false, func(name string) []*types.FunSym {
		var out []*types.FunSym
		if prop {
			out = c.wrongRecvProps(name)
		} else {
			out = c.wrongRecvFuns(name)
		}
		seen := map[*types.FunSym]bool{}
		for _, f := range out {
			seen[f] = true
		}
		for _, r := range c.u.ext.defaultRefs() {
			var fs []*types.FunSym
			if prop {
				fs = c.u.ext.pkgExtPropsIn(r, name)
			} else {
				fs = c.u.ext.pkgFunsWhereIn(r, name, false, extFuns, nil)
			}
			for _, f := range fs {
				if !seen[f] && (prop || f.Ext) && !c.hiddenFun(f) && !deprecatedHidden(f) {
					seen[f] = true
					out = append(out, f)
				}
			}
		}
		return out
	})
}

// deprecatedHidden reports whether f is deprecated with level HIDDEN,
// which no call chooses.
func deprecatedHidden(f *types.FunSym) bool {
	return f.Hidden || f.Deprecated != nil && f.Deprecated.Level == "HIDDEN"
}

// wrongReceiver reports a call of name, which no function takes with
// its receiver, as K2 does if extensions of the name take other
// receivers: UNRESOLVED_REFERENCE_WRONG_RECEIVER for one, NONE_APPLICABLE
// for several. A call without an explicit receiver, bare, is reported so
// only where there is an implicit one. It reports whether there are such
// extensions.
func (c *Checker) wrongReceiver(p syntax.Pos, name string, bare bool) bool {
	n := len(c.errs)
	if !c.wrongReceiver1(p, name, bare, c.wrongRecvFuns) {
		return false
	}
	c.wrongRecvInfer(p, name, n, c.wrongRecvFuns)
	return true
}

// wrongRecvInfer reports, as kotlinc does, the type parameters of the one
// function of name whose receiver the call at p doesn't fit, cands', if
// wrongReceiver1 reported it as the n-th error: nothing infers them
// without the call's type arguments, 1.a() of a <R> List<R>.a(). K2
// stops resolving the candidate at its receiver, before it maps its
// arguments: 1.two(1) of a <A, B> String.two(a: A) infers neither.
func (c *Checker) wrongRecvInfer(p syntax.Pos, name string, n int, cands func(string) []*types.FunSym) {
	if x := c.wrongRecvCall; x != nil && len(x.TypeArgs) == 0 && len(c.errs) == n+1 && c.errs[n].Name == "UNRESOLVED_REFERENCE_WRONG_RECEIVER" {
		if fs := cands(name); len(fs) == 1 && calleePos(x) == p {
			for _, tp := range fs[0].TypeParams {
				c.errorf(p, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", tp.Name)
			}
		}
	}
}

// wrongReceiverOf is wrongReceiver for a call on a receiver of type rt.
// On a type parameter's value, the standard library's default imports'
// extensions are candidates too, whose receivers don't use their own
// type parameters, as K2, which can't rule them out by the receiver's
// class: r[1] of a T is MatchGroupCollection.get's wrong receiver, and
// of that get's type, MatchGroup?.
func (c *Checker) wrongReceiverOf(p syntax.Pos, name string, rt types.Type) bool {
	return c.wrongReceiverOn(p, name, rt, nil)
}

// wrongReceiverOn is wrongReceiverOf for a call on receiver x, if
// known: a read of a property of a type parameter that x's receiver
// projects, c.x of a C<*>, is a value of K2's captured type, which can't
// rule the default imports' extensions out by class either.
func (c *Checker) wrongReceiverOn(p syntax.Pos, name string, rt types.Type, x syntax.Expr) bool {
	if x != nil && capturedRead(x) {
		return c.wrongReceiver1(p, name, false, c.wrongRecvParamFuns)
	}
	if nn := rt.NonNull(); nn.K != types.TypeParam || c.stub(nn) != nil {
		return c.wrongReceiver(p, name, false)
	}
	n := len(c.errs)
	if !c.wrongReceiver1(p, name, false, c.wrongRecvParamFuns) {
		return false
	}
	c.wrongRecvInfer(p, name, n, c.wrongRecvParamFuns)
	return true
}

// wrongRecvParamFuns is wrongRecvFuns with the extensions of the default
// imports whose receivers don't use their type parameters.
func (c *Checker) wrongRecvParamFuns(name string) []*types.FunSym {
	out := c.wrongRecvFuns(name)
	if name == "plus" && !slices.ContainsFunc(out, func(f *types.FunSym) bool { return f.Recv == types.StringType.Nullable() }) {
		// The built-in String?.plus(Any?), which kotlinc's built-ins
		// declare where the class path doesn't.
		out = append(out, nullableStringPlus)
	}
	if !c.u.ext.kotlin {
		return out
	}
	for _, r := range c.u.ext.defaultRefs() {
		if c.renamedAway(r.name, name) {
			continue
		}
		for _, f := range c.u.ext.pkgFunsWhereIn(r, name, false, extFuns, nil) {
			own := f.Recv.Has(func(u types.Type) bool { return u.IsParam() && slices.Contains(f.TypeParams, u.Param()) })
			if f.Ext && !own && !slices.Contains(out, f) && !c.hiddenFun(f) && !deprecatedHidden(f) {
				out = append(out, f)
			}
		}
	}
	return out
}

// wrongReceiverProp is wrongReceiver for the read of a property.
func (c *Checker) wrongReceiverProp(p syntax.Pos, name string, bare bool) bool {
	return c.wrongReceiver1(p, name, bare, c.wrongRecvProps)
}

func (c *Checker) wrongReceiver1(p syntax.Pos, name string, bare bool, cands func(string) []*types.FunSym) bool {
	if bare && c.this == nil && len(c.recvs) == 0 {
		return false
	}
	fs := cands(name)
	c.wrongRecvRet, c.wrongRecvRecv = types.InvalidType, types.InvalidType
	switch len(fs) {
	case 0:
		return false
	case 1:
		c.wrongRecvRecv = fs[0].Recv
		if f := fs[0]; !f.Ret.Has(func(u types.Type) bool { return u.IsParam() && slices.Contains(f.TypeParams, u.Param()) }) {
			c.wrongRecvRet = f.Ret
		}
		c.errorf(p, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "unresolved reference: %s, which needs a receiver of type %s", name, fs[0].Recv)
	default:
		c.errorf(p, "NONE_APPLICABLE", "none of the %d candidates for '%s' takes the receiver", len(fs), name)
	}
	return true
}

// implicitRecvTypes returns the types of the implicit receivers: the
// extension receivers of the lambdas and functions around, then this.
func (c *Checker) implicitRecvTypes() []types.Type {
	var recvs []types.Type
	for _, r := range c.recvs {
		recvs = append(recvs, r.sym.Type)
	}
	if c.this != nil {
		recvs = append(recvs, c.this.Type)
	}
	return recvs
}

// wrongMemberExt reports a call (if call is set) or the read of name,
// without an explicit receiver, as K2 does if the implicit receivers'
// classes declare extensions of the name, which come before the
// top-level ones, and none of the receivers fits theirs: a member
// extension property val D.x of C, read or called in a lambda with a
// receiver C but no D. UNRESOLVED_REFERENCE_WRONG_RECEIVER for one,
// NONE_APPLICABLE for several, the top-level ones counted. It reports
// whether there are such member extensions.
func (c *Checker) wrongMemberExt(p syntax.Pos, name string, call bool) bool {
	recvs := c.implicitRecvTypes()
	var fs []*types.FunSym
	seen := map[*types.FunSym]bool{}
	add := func(gs []*types.FunSym) {
		for _, f := range gs {
			if !seen[f] && !deprecatedHidden(f) {
				seen[f] = true
				fs = append(fs, f)
			}
		}
	}
	for _, t := range recvs {
		cls := c.classOf(t.NonNull())
		if cls == nil {
			continue
		}
		if call {
			add(memberExtMethods(cls, name))
		}
		add(memberExtProps(cls, name))
	}
	if len(fs) == 0 {
		return false
	}
	// The top-level ones are candidates too, as in K2: f() in a class
	// with a fun M.f(), and a top-level fun M.f(), is NONE_APPLICABLE.
	if call {
		add(c.wrongRecvFuns(name))
	} else {
		add(c.wrongRecvProps(name))
	}
	switch len(fs) {
	case 1:
		c.errorf(p, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "unresolved reference: %s, which needs a receiver of type %s", name, fs[0].Recv)
	default:
		c.errorf(p, "NONE_APPLICABLE", "none of the %d candidates for '%s' takes the receiver", len(fs), name)
	}
	return true
}

// wrongInvokeReceiver reports, at p, a variable of type t called by its
// name in call x, whose type has no invoke, if extension functions named invoke
// take other receivers only, as K2 does: UNRESOLVED_REFERENCE_WRONG_RECEIVER
// for one, NONE_APPLICABLE for several. It reports whether there are
// such functions.
func (c *Checker) wrongInvokeReceiver(x *syntax.Call, p syntax.Pos, t types.Type) bool {
	fs := c.wrongRecvFuns("invoke")
	for _, f := range fs {
		if c.recvFits(t, f.Recv) {
			return false
		}
	}
	switch len(fs) {
	case 0:
		return false
	case 1:
		c.errorf(p, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "unresolved reference: invoke, which needs a receiver of type %s", fs[0].Recv)
		if len(x.TypeArgs) == 0 {
			// As wrongRecvInfer: K2 stops resolving the candidate at its
			// receiver, so nothing infers its type parameters, reported
			// at the call, 8 { } of an operator fun <T> String.invoke(t: T).
			for _, tp := range fs[0].TypeParams {
				c.errorf(syntax.StartPos(x), "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", tp.Name)
			}
		}
	default:
		c.errorf(p, "NONE_APPLICABLE", "none of the %d candidates for 'invoke' takes the receiver", len(fs))
	}
	return true
}

// recvOutOfBounds marks the variables of s in want, the type of the
// receiver a call's candidate takes, that the receiver's constraint gives
// a type out of one of their proper bounds: K2 doesn't take the receiver,
// a candidate it throws out, as 1.c() of <T : A> T.c(), or
// getOrNull() of an Optional<Any?> for <T : Any> Optional<out T>.getOrNull().
func (c *Checker) recvOutOfBounds(s *system, want types.Type) {
	for _, tv := range s.vars {
		if tv.fixed || tv.proj || !want.Has(func(u types.Type) bool { return u.K == types.TypeVar && u.Param() == tv.v }) {
			// A captured projection is within the bounds (see tvar.proj):
			// x.boo1() of a Foo<out Number?> for <T : Any> Foo<T>.boo1().
			continue
		}
		for _, b := range tv.v.Bounds {
			if b.HasVars() || b.HasParams() {
				continue
			}
			for _, l := range tv.lower {
				if certainType(l) && !c.subtype(l, b) {
					tv.recvOut = true
				}
			}
		}
	}
}

// recvOutOf reports whether a receiver of type rt gives a type parameter
// of generic extension f a type out of its proper bounds (see
// recvOutOfBounds): Closeable?'s T of use for a List<Int>.
func (c *Checker) recvOutOf(f *types.FunSym, rt types.Type, p syntax.Pos) bool {
	if f.Recv.K == types.Invalid || len(f.TypeParams) == 0 || rt.K == types.Invalid {
		return false
	}
	s := newSystem(c)
	want := s.fresh(f.TypeParams, nil, p).Apply(f.Recv)
	rt, ok := c.stubsFree(s, rt, p)
	if !ok {
		return false
	}
	s.sub(rt, want)
	c.recvOutOfBounds(s, want)
	return slices.ContainsFunc(s.vars, func(tv *tvar) bool { return tv.recvOut })
}

// recvNullableCapture marks the variables of s that a receiver of type
// recv, of the class of want, the type of the receiver the candidate
// takes, gives the capture of an out projection for T? as an invariant
// type argument: as K2, for which T? can't be the capture, the receiver
// doesn't fit, a.filterNotNull() of an Array<out Int?> for
// <T : Any> Array<T?>.filterNotNull().
func recvNullableCapture(s *system, recv, want types.Type) {
	recv = recv.Flex().NonNull()
	if recv.K != types.Class || want.K != types.Class || recv.C != want.C || want.A.Len() == 0 || recv.A.Len() != want.A.Len() || len(want.C.TypeParams) != want.A.Len() {
		return
	}
	for i, wa := range want.A.List {
		ra := recv.A.List[i]
		if ra.V != types.Out || wa.V != types.Inv || want.C.TypeParams[i].Var != types.Inv || wa.T.K != types.TypeVar || !wa.T.N || wa.T.P {
			continue
		}
		if tv := s.byVar[wa.T.Param()]; tv != nil && !tv.fixed {
			tv.recvOut, tv.recvNullCapt = true, true
		}
	}
}

// recvOutReported reports call x of candidate best, whose system s is
// solved, as no candidate taking its receiver if the receiver gives a
// type argument out of its bounds (see recvOutOfBounds), and whether it
// does.
func (c *Checker) recvOutReported(x *syntax.Call, best *candidate, s *system) bool {
	out := false
	for _, tp := range best.tparams {
		if a := best.sub[tp].T; a.K == types.TypeVar {
			if tv := s.byVar[a.Param()]; tv != nil && tv.recvOut {
				out = true
			}
		}
	}
	if !out {
		return false
	}
	// The candidates K2 throws out: the extensions of the name, the
	// default imports' too, as List<T>.getOrNull(index) next to
	// Optional<out T>.getOrNull().
	name := best.f.Name
	fs := c.wrongRecvFuns(name)
	if c.u.ext.kotlin {
		for _, r := range c.u.ext.defaultRefs() {
			for _, f := range c.u.ext.pkgFunsWhereIn(r, name, false, extFuns, nil) {
				if f.Ext && !slices.Contains(fs, f) && !c.hiddenFun(f) && !deprecatedHidden(f) {
					fs = append(fs, f)
				}
			}
		}
	}
	if len(fs) > 1 {
		c.errorf(calleePos(x), "NONE_APPLICABLE", "none of the %d candidates for '%s' takes the receiver", len(fs), name)
	} else {
		c.errorf(calleePos(x), "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "unresolved reference: %s, which needs a receiver of type %s within its bounds", name, best.f.Recv)
	}
	return true
}

// recvContradicts reports whether generic extension f can't take a
// receiver of type rt whatever its type arguments: the constraint of the
// receiver alone, with the type parameters' bounds, is contradictory, as
// K2 finds before it looks at the arguments (its
// INAPPLICABLE_WRONG_RECEIVER). It also reports whether the receiver
// leaves some type parameter without a proper constraint.
func (c *Checker) recvContradicts(f *types.FunSym, rt types.Type, p syntax.Pos) (bad, unconstrained bool) {
	if f.Recv.K == types.Invalid || len(f.TypeParams) == 0 || rt.K == types.Invalid {
		return false, false
	}
	s := newSystem(c)
	sub := s.fresh(f.TypeParams, nil, p)
	rt, ok := c.stubsFree(s, rt, p)
	if !ok {
		return false, false
	}
	s.sub(rt, sub.Apply(f.Recv))
	if s.ok {
		s.complete()
	}
	if s.ok && !slices.ContainsFunc(s.errs, func(e inferError) bool { return !strings.HasPrefix(e.name, "CANNOT_INFER") }) {
		// Variables the receiver doesn't constrain aren't its fault.
		return false, false
	}
	for _, tv := range s.vars[:len(f.TypeParams)] {
		if len(tv.lower) == 0 && len(tv.upper) == 0 {
			unconstrained = true
		}
	}
	return true, unconstrained
}

// stubsFree returns receiver type rt with the builders' variables it
// mentions (see hasStub) as fresh variables of s, which nothing else
// constrains, and whether it mentions no other variable: a List<R> of
// a builder's R is never a Closeable?, whatever R is.
func (c *Checker) stubsFree(s *system, rt types.Type, p syntax.Pos) (types.Type, bool) {
	var ps []*types.TypeParamSym
	other := false
	rt.Has(func(u types.Type) bool {
		if u.K == types.TypeVar {
			if c.stubs[u.Param()] == nil {
				other = true
			} else if !slices.Contains(ps, u.Param()) {
				ps = append(ps, u.Param())
			}
		}
		return false
	})
	if other || len(ps) == 0 {
		return rt, !other
	}
	return s.fresh(ps, nil, p).Apply(rt), true
}

// contradictoryRecv reports, for call x of generic extension f with an
// explicit receiver of type rt, already in error, a receiver that f can't
// take whatever its type arguments (see recvContradicts): K2's candidate
// is inapplicable because of its receiver, UNRESOLVED_REFERENCE_WRONG_RECEIVER,
// which replaces the errors of its arguments, and of its type parameters
// but those the receiver leaves without a constraint.
func (c *Checker) contradictoryRecv(x *syntax.Call, f *types.FunSym, rt types.Type) bool {
	p := x.Fun.Pos()
	at := map[syntax.Pos]bool{p: true, x.P: true}
	for _, a := range x.Args {
		at[syntax.StartPos(a)] = true
	}
	if !slices.ContainsFunc(c.errs, func(e *syntax.Error) bool { return at[e.Pos] }) {
		return false
	}
	bad, unconstrained := c.recvContradicts(f, rt, p)
	if !bad {
		return false
	}
	c.errs = slices.DeleteFunc(c.errs, func(e *syntax.Error) bool {
		return at[e.Pos] && (e.Name == "ARGUMENT_TYPE_MISMATCH" || e.Name == "CANNOT_INFER_PARAMETER_TYPE" && !unconstrained)
	})
	c.errorf(p, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "unresolved reference: %s, which needs a receiver of type %s", f.Name, f.Recv)
	return true
}

// capturedRead reports whether x reads a member property whose declared
// type is a type parameter of its class that the receiver's type
// projects, a star or an out projection: c.x of a C<*>, whose type is
// K2's captured type, which kc approximates by its bound.
func capturedRead(x syntax.Expr) bool {
	for {
		ch, ok := x.(*syntax.Checked)
		if !ok {
			break
		}
		x = ch.X
	}
	m, ok := x.(*syntax.Member)
	if !ok {
		return false
	}
	var owner *types.ClassSym
	var dt types.Type
	switch {
	case m.Prop != nil && m.Prop.Kind == types.Prop:
		owner, dt = m.Prop.Owner, m.Prop.Type
	case m.Getter != nil && !m.Getter.Ext:
		owner, dt = m.Getter.Owner, m.Getter.Ret // a property of the class path
	default:
		return false
	}
	if owner == nil || dt.K != types.TypeParam {
		return false
	}
	i := slices.Index(owner.TypeParams, dt.Param())
	rt := m.X.Type().NonNull()
	if i < 0 || rt.K != types.Class || rt.C != owner || rt.A == nil || i >= rt.A.Len() {
		return false
	}
	v := rt.A.Get(i).V
	return v == types.Star || v == types.Out
}

// nullableStringPlus is the built-in extension String?.plus(Any?), as a
// candidate of a call whose receiver it doesn't take.
var nullableStringPlus = &types.FunSym{Name: "plus", Ext: true, Recv: types.StringType.Nullable(), Builtin: types.StrPlus,
	Params: []*types.VarSym{{Name: "other", Type: types.AnyType.Nullable(), Kind: types.Param}}, Ret: types.StringType}
