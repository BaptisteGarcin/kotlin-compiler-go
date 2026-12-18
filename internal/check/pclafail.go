package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// pclaFailedCall follows K2's shared constraint system of a builder's
// lambda once a call has failed it. x is a call just checked, of type
// t, in a builder's lambda whose variables are unfixed; the type of the
// call is returned.
//
// A call fails the system if it is of a generic extension on an
// unresolved receiver, whose type parameter it can't infer, and takes a
// lambda or the lambda's this: Unresolved().apply { } and
// Unresolved().bar(this) for fun <V, Y> V.bar(y: Y). K2 adds such a
// call, which it postpones, to the system with its error. Another
// call on an unresolved receiver, Unresolved().bar(1), is completed on
// its own and leaves the system alone.
//
// Every call after it that K2 resolves on that system, one that takes a
// lambda or whose receiver or arguments have a type with one of the
// builder's variables, is then inapplicable: K2 reports each of its
// arguments, the type parameters it can't infer, and for an extension
// its receiver. The builder's variables stay uninferred (see
// stubInference).
func (c *Checker) pclaFailedCall(x *syntax.Call, t types.Type) types.Type {
	r := c.pclaRun()
	if r == nil {
		return t
	}
	lambda := slices.ContainsFunc(x.Args, func(a syntax.Expr) bool { _, ok := a.(*syntax.Lambda); return ok })
	m, member := x.Fun.(*syntax.Member)
	cannot := func(p syntax.Pos, v *types.TypeParamSym) {
		msg := "cannot infer type for type parameter '" + v.Name + "'. Specify it explicitly."
		if !c.hasErrorAt(p, msg) {
			c.errorf(p, "CANNOT_INFER_PARAMETER_TYPE", "%s", msg)
		}
	}
	rigid := func(f *types.FunSym, t types.Type) types.Type {
		if !t.Has(func(u types.Type) bool { return u.K == types.TypeParam && slices.Contains(f.TypeParams, u.Param()) }) {
			return types.InvalidType
		}
		return t
	}
	if member && m.X.Type().K == types.Invalid {
		// The call that fails the system.
		this := slices.ContainsFunc(x.Args, func(a syntax.Expr) bool {
			t, ok := a.(*syntax.This)
			return ok && t.Label == ""
		})
		if !lambda && !this {
			return t
		}
		for _, cl := range c.extCalleesFor(m.Name, types.Type{K: types.Any}.Nullable(), nil) {
			f := cl.f
			if f.Recv.K != types.TypeParam {
				continue
			}
			for _, o := range c.pclaRuns {
				if o.failed.Line == 0 {
					o.failed = x.Fun.Pos()
				}
			}
			for _, v := range f.TypeParams {
				cannot(x.Fun.Pos(), v)
			}
			// And the parameters of its lambdas that are the
			// receiver's type.
			for i, a := range x.Args {
				l, ok := a.(*syntax.Lambda)
				if !ok || i >= len(f.Params) {
					continue
				}
				ft := f.Params[i].Type
				ps, _, ok := funcParts(ft)
				if !ok {
					continue
				}
				for j, q := range ps {
					switch {
					case q != f.Recv:
					case j == 0 && ft.IsExtFunc():
						c.errorf(l.P, "CANNOT_INFER_RECEIVER_PARAMETER_TYPE", "cannot infer type for receiver parameter. Specify it explicitly.")
						c.pclaFailedThis(l)
					default:
						cannot(l.P, q.Param())
					}
				}
			}
			if t.K == types.Invalid && f.Ret.K == types.TypeParam {
				// As K2, the call's type is the parameter that
				// nothing inferred: no member of it resolves.
				if c.pclaRigid == nil {
					c.pclaRigid = map[*types.TypeParamSym]bool{}
				}
				c.pclaRigid[f.Ret.Param()] = true
				return rigid(f, f.Ret)
			}
			return t
		}
		return t
	}
	f := x.Sym
	if r.failed.Line == 0 || f == nil || x.Fun.Pos() == r.failed || len(x.Args) == 0 {
		return t
	}
	uses := lambda || member && c.hasStub(m.X.Type())
	for _, a := range x.Args {
		uses = uses || c.hasStub(a.Type())
	}
	if !uses {
		return t
	}
	p := x.Fun.Pos()
	if f.Ext && member && lambda {
		for _, v := range f.TypeParams {
			if !f.Recv.Has(func(u types.Type) bool { return u.K == types.TypeParam && u.Param() == v }) {
				cannot(p, v)
			}
		}
		if msg := "candidate '" + f.Name + "' is inapplicable because of a receiver type mismatch"; !c.hasErrorAt(p, msg) {
			c.errorf(p, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "%s", msg)
		}
		return types.InvalidType
	}
	if lambda {
		for _, v := range f.TypeParams {
			cannot(p, v)
		}
	}
	reported := false
	for i, a := range x.Args {
		pi := i
		if x.ArgMap != nil {
			pi = x.ArgMap[i]
		}
		at := a.Type()
		if at.K == types.Invalid || pi < 0 || pi >= len(f.Params) {
			continue
		}
		reported = true
		if !c.hasErrorAt(a.Pos(), "type mismatch: inferred type is ") {
			c.errorf(a.Pos(), "ARGUMENT_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", at, f.Params[pi].Type)
		}
	}
	if msg := "inapplicable candidate '" + f.Name + "': the type arguments of the builder it is in can't be inferred"; !reported && !c.hasErrorAt(p, msg) {
		c.errorf(p, "INAPPLICABLE_CANDIDATE", "%s", msg)
	}
	if lambda && len(f.TypeParams) > 0 {
		return rigid(f, f.Ret)
	}
	return t
}

// uninferredValue reports whether t, the type of init, a local
// variable's initializer, has a type argument that the call init
// couldn't infer: the checks of init reported the errors after the
// first n, one of them that a type parameter of the call's function
// can't be inferred, where the call is, and the call takes a lambda, as
// a builder's, or such a variable (see uninferredArg). A type with
// another error, as of an argument, isn't one kotlinc reports the uses
// of.
func (c *Checker) uninferredValue(init syntax.Expr, t types.Type, n int) bool {
	x, ok := init.(*syntax.Call)
	invalid := func(u types.Type) bool { return u.K == types.Invalid }
	if !ok || x.Sym == nil || t.K == types.Invalid || !t.Has(invalid) {
		return false
	}
	if c.uninferredCall == x {
		return true
	}
	if !slices.ContainsFunc(x.Args, func(a syntax.Expr) bool { _, ok := a.(*syntax.Lambda); return ok }) {
		return false
	}
	return slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool {
		return e.Pos.Line == x.Fun.Pos().Line && slices.ContainsFunc(x.Sym.TypeParams, func(v *types.TypeParamSym) bool {
			return e.Msg == "cannot infer type for type parameter '"+v.Name+"'. Specify it explicitly."
		})
	})
}

// uninferredArg reports generic call x if an argument for a parameter
// with one of its type parameters is a local variable whose type has a
// type argument that nothing inferred, buildee of val buildee = build { }:
// as kotlinc, whose type for it has an error no type equals, the call
// can't infer the type parameter either, id(buildee) and
// id<Buildee<String>>(buildee). The error is at the type argument, if
// it is written.
func (c *Checker) uninferredArg(x *syntax.Call) {
	f := x.Sym
	if f == nil || len(f.TypeParams) == 0 {
		return
	}
	for i, a := range x.Args {
		id, ok := a.(*syntax.Ident)
		if !ok || id.Sym == nil || !c.uninferred[id.Sym] {
			continue
		}
		pi := i
		if x.ArgMap != nil {
			pi = x.ArgMap[i]
		}
		if pi < 0 || pi >= len(f.Params) {
			continue
		}
		for j, v := range f.TypeParams {
			if !f.Params[pi].Type.Has(func(u types.Type) bool { return u.K == types.TypeParam && u.Param() == v }) {
				continue
			}
			p := x.Fun.Pos()
			if j < len(x.TypeArgs) && !x.TypeArgs[j].Underscore {
				p = x.TypeArgs[j].P
			}
			msg := "cannot infer type for type parameter '" + v.Name + "'. Specify it explicitly."
			if !c.hasErrorAt(p, msg) {
				c.errorf(p, "CANNOT_INFER_PARAMETER_TYPE", "%s", msg)
			}
			c.uninferredCall = x
			return
		}
	}
}

// errorRecvCall reports, for call x of a member on fn.X, a receiver of
// the error type, what K2 reports where x takes a lambda and its name is
// that of exactly one generic extension taking as many arguments: as K2
// adds the call to the system with the error type for its receiver,
// none of the extension's type parameters is inferred, nor the lambda's
// parameters of their types. x.flatMap { y -> } for an unresolved x and
// fun <X, Y> Flow<X>.flatMap(f: (X) -> Flow<Y>): X and Y at flatMap, and
// y. A call that could be of several, or without a lambda, says
// nothing.
func (c *Checker) errorRecvCall(x *syntax.Call, fn *syntax.Member) {
	if !slices.ContainsFunc(x.Args, func(a syntax.Expr) bool { l, ok := a.(*syntax.Lambda); return ok && l.Ref == nil }) {
		return
	}
	var f *types.FunSym
	for _, cl := range c.extCalleesFor(fn.Name, types.NothingType, nil) {
		g := cl.f
		if len(g.Params) != len(x.Args) || slices.ContainsFunc(g.Params, func(p *types.VarSym) bool { return p.Vararg || p.Default }) {
			continue
		}
		if f != nil {
			return
		}
		f = g
	}
	if f == nil || len(f.TypeParams) == 0 {
		return
	}
	given := lambdaGiven(x, f)
	lambdas := func(visit func(l *syntax.Lambda, ps []types.Type)) {
		forLambdas(x, f, visit)
	}
	cannot := func(p syntax.Pos, v *types.TypeParamSym) {
		msg := "cannot infer type for type parameter '" + v.Name + "'. Specify it explicitly."
		if !given[v] && !c.hasErrorAt(p, msg) {
			c.errorf(p, "CANNOT_INFER_PARAMETER_TYPE", "%s", msg)
		}
	}
	for _, v := range f.TypeParams {
		cannot(fn.P, v)
	}
	// The first of the type parameters in t, if any.
	own := func(t types.Type) *types.TypeParamSym {
		var v *types.TypeParamSym
		t.Has(func(u types.Type) bool {
			if u.K == types.TypeParam && slices.Contains(f.TypeParams, u.Param()) {
				v = u.Param()
			}
			return v != nil
		})
		return v
	}
	lambdas(func(l *syntax.Lambda, ps []types.Type) {
		switch {
		case !l.Arrow && len(ps) == 1:
			if v := own(ps[0]); v != nil {
				cannot(l.P, v)
			}
		case l.Arrow && len(l.Params) == len(ps):
			for j, p := range l.Params {
				if v := own(ps[j]); v != nil && p.Type == nil && p.Names == nil {
					cannot(p.P, v)
				}
			}
		}
	})
}

// pclaWrongReceiver follows K2 where call x, at p, of an extension named
// name that no candidate takes the receiver of, is on the receiver of a
// builder's lambda whose variables are unfixed: recv, an unlabelled
// this, or, for nil, the lambda's implicit receiver. K2 reports the
// receiver as an argument whose type doesn't fit, and the call leaves
// the shared system failed for the if and when expressions and the
// equality operators after it, whose operands K2 adds to it as the
// arguments of synthetic calls (see pclaFailedBranches and
// pclaFailedEquality, KT-87881): not those of && and ||, which K2 checks
// on their own, nor elvis's. Unlike pclaFailedCall's, the builder's
// variables are still inferred.
func (c *Checker) pclaWrongReceiver(x *syntax.Call, recv syntax.Expr, p syntax.Pos, name string) {
	if c.pclaRun() == nil {
		return
	}
	var rt types.Type
	at := syntax.StartPos(x)
	if recv == nil {
		if len(c.recvs) == 0 {
			return
		}
		rt = c.recvs[len(c.recvs)-1].sym.Type
	} else {
		// An explicit receiver of a builder's variable that kc fixed on
		// demand (see fixedRecvs) contradicts the variable's constraints
		// in K2, as this does.
		th, ok := recv.(*syntax.This)
		if !c.fixedRecvs[recv] && (!ok || th.Label != "") {
			return
		}
		rt, at = recv.Type(), syntax.StartPos(recv)
	}
	if !c.hasStub(rt) && !c.fixedRecvs[recv] {
		return
	}
	fs := c.wrongRecvFuns(name)
	if len(fs) != 1 {
		return
	}
	for _, o := range c.pclaRuns {
		if o.opsFailed.Line == 0 {
			o.opsFailed = p
		}
	}
	if !c.hasErrorAt(at, "type mismatch: inferred type is ") {
		c.errorf(at, "ARGUMENT_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", rt, fs[0].Recv)
	}
}

// pclaOpsFailed reports whether code at p is after a call that failed
// the shared system of the builder's lambda it is in for synthetic calls
// (see pclaWrongReceiver).
func (c *Checker) pclaOpsFailed(p syntax.Pos) bool {
	r := c.pclaRun()
	return r != nil && r.opsFailed.Line > 0 && posBefore(r.opsFailed, p)
}

// pclaFailedBranches reports the values of bodies, the branches of an if,
// a when or a try at p used as a value, after a call that failed the builder's
// system (see pclaWrongReceiver): K2 reports each, the argument of the
// synthetic call of the if, when or try, as not of the type of its
// variable K.
func (c *Checker) pclaFailedBranches(p syntax.Pos, bodies ...*syntax.Block) {
	if !c.pclaOpsFailed(p) {
		return
	}
	for _, b := range bodies {
		if b == nil || len(b.Stmts) == 0 {
			continue
		}
		if s, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok {
			c.pclaFailedOperand(s.X, "K")
		}
	}
}

// pclaFailedEquality reports the operands of equality x after a call
// that failed the builder's system (see pclaWrongReceiver), where one of
// them is an if or a when, which K2 resolves with the comparison: each
// as not an Any?, equals' parameter, and a variable compared, which K2
// smart casts to the if's or when's variable, with
// SMARTCAST_TO_TYPE_VARIABLE.
func (c *Checker) pclaFailedEquality(x *syntax.Binary) {
	if !c.pclaOpsFailed(x.P) || !branching(x.X) && !branching(x.Y) {
		return
	}
	for _, e := range []syntax.Expr{x.X, x.Y} {
		c.pclaFailedOperand(e, "Any?")
		if id, ok := e.(*syntax.Ident); ok && id.Sym != nil && !branching(e) {
			c.warnf(syntax.StartPos(e), "SMARTCAST_TO_TYPE_VARIABLE", "unfixed type variable applied via smart cast. If this is the only error, please report an issue to https://kotl.in/issue")
		}
	}
}

// branching reports whether x is an if or a when.
func branching(x syntax.Expr) bool {
	switch x.(type) {
	case *syntax.If, *syntax.When:
		return true
	}
	return false
}

// pclaFailedOperand reports x, the argument of a synthetic call after a
// call that failed the builder's system, as not of type want, unless its
// type is an error or Nothing, or it was reported so already.
func (c *Checker) pclaFailedOperand(x syntax.Expr, want string) {
	t := x.Type()
	if t.K == types.Invalid || t.K == types.Nothing {
		return
	}
	p := syntax.StartPos(x)
	if c.hasErrorAt(p, "type mismatch: inferred type is ") {
		return
	}
	c.errorf(p, "ARGUMENT_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", t, want)
}

// pclaLambdaTail reports whether x ends the body of the builder's lambda
// being checked, whose last expression K2 resolves as its result
// whatever the lambda's return type, so an if, a when or a try there,
// even an if without else, is a synthetic call too.
func (c *Checker) pclaLambdaTail(x syntax.Expr) bool {
	r := c.pclaRun()
	if r == nil || len(r.checking) == 0 {
		return false
	}
	b := r.checking[len(r.checking)-1].Body
	if b == nil || len(b.Stmts) == 0 {
		return false
	}
	s, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt)
	return ok && s.X == x
}

// forLambdas calls visit with each lambda argument of call x of f that
// declares no receiver, for a parameter of a function type that isn't
// an extension's, and that type's parameter types.
func forLambdas(x *syntax.Call, f *types.FunSym, visit func(l *syntax.Lambda, ps []types.Type)) {
	for i, a := range x.Args {
		l, ok := a.(*syntax.Lambda)
		if !ok || l.Ref != nil || l.Recv != nil || i >= len(f.Params) || f.Params[i].Type.IsExtFunc() {
			continue
		}
		if ps, _, ok := funcParts(f.Params[i].Type.Flex().NonNull()); ok {
			visit(l, ps)
		}
	}
}

// lambdaGiven returns the type parameters of f that a lambda argument of
// call x gives with a parameter of the type parameter's type that it
// declares a type for: E of x.each { e: String -> }.
func lambdaGiven(x *syntax.Call, f *types.FunSym) map[*types.TypeParamSym]bool {
	given := map[*types.TypeParamSym]bool{}
	forLambdas(x, f, func(l *syntax.Lambda, ps []types.Type) {
		for j, p := range l.Params {
			if j < len(ps) && p.Type != nil && ps[j].K == types.TypeParam {
				given[ps[j].Param()] = true
			}
		}
	})
	return given
}

// pclaInitLambda records x, the initializer of a local declared without
// a type in a builder's lambda, if it is a lambda that declares no
// parameters, for pclaItErrors.
func (c *Checker) pclaInitLambda(x syntax.Expr) {
	l, ok := x.(*syntax.Lambda)
	r := c.pclaRun()
	if !ok || l.Anon || l.Arrow || len(l.Params) > 0 || l.Body == nil || r == nil || len(r.checking) == 0 {
		return
	}
	if r.initLambdas == nil {
		r.initLambdas = map[*syntax.Lambda][]*syntax.Lambda{}
	}
	outer := r.checking[len(r.checking)-1]
	r.initLambdas[outer] = append(r.initLambdas[outer], l)
}

// pclaItErrors follows K2 where a lambda that pclaInitLambda recorded in
// l, a lambda of run r whose errors its commit settled, can't infer a
// call's type argument in its body, val foo = { first() } in
// buildList { }: K2 postpones the lambda with the builder's variables,
// whose parameters, an implicit it or none, it then can't infer either.
func (c *Checker) pclaItErrors(r *stubRun, l *syntax.Lambda) {
	for _, x := range r.initLambdas[l] {
		in := func(e *syntax.Error) bool {
			return e.Name == "CANNOT_INFER_PARAMETER_TYPE" && posBefore(x.P, e.Pos) && posBefore(e.Pos, x.Body.End)
		}
		if msg := "cannot infer type for implicit value parameter 'it'. Specify it explicitly."; slices.ContainsFunc(c.errs, in) && !c.hasErrorAt(x.P, msg) {
			c.errorf(x.P, "CANNOT_INFER_IT_PARAMETER_TYPE", "%s", msg)
		}
	}
	delete(r.initLambdas, l)
}

// pclaFixRigid follows K2 where the call of a function that takes
// another receiver, recv, is on x, a local variable whose type is the
// type parameter that the call that failed a builder's shared system
// gave it (see pclaFailedCall): K2 fixes the variable to recv, so the
// uses after it are of recv's members: references[1] of a
// MatchGroupCollection.get makes references a MatchGroupCollection, on
// which references[1] = v has no set.
func (c *Checker) pclaFixRigid(x syntax.Expr, recv types.Type) {
	id, ok := x.(*syntax.Ident)
	if !ok || id.Sym == nil || id.Sym.Kind != types.Local || recv.K != types.Class || recv.HasVars() ||
		recv.Has(func(u types.Type) bool { return u.IsParam() }) {
		return
	}
	if t := id.Sym.Type; t.K == types.TypeParam && !t.N && c.pclaRigid[t.Param()] {
		id.Sym.Type = recv
	}
}

// pclaFailedThis follows K2 in l, the lambda of the call that failed a
// builder's shared system, whose receiver it can't infer: each explicit
// this of l's receiver that a call is on is that receiver's error too,
// and the call's arguments aren't checked against a candidate's
// parameters. An index read, this[1], also leaves its V uninferred, of
// the Map<out K, V>.get that K2 resolves it to.
func (c *Checker) pclaFailedThis(l *syntax.Lambda) {
	if l.Recv == nil || l.Body == nil {
		return
	}
	ours := func(x syntax.Expr) (*syntax.This, bool) {
		t, ok := x.(*syntax.This)
		return t, ok && t.Recv == l.Recv && !t.Implicit
	}
	recvErr := func(t *syntax.This) {
		c.errorf(t.P, "CANNOT_INFER_RECEIVER_PARAMETER_TYPE", "cannot infer type for receiver parameter. Specify it explicitly.")
	}
	unchecked := func(xs ...syntax.Expr) {
		c.errs = slices.DeleteFunc(c.errs, func(e *syntax.Error) bool {
			return e.Name == "ARGUMENT_TYPE_MISMATCH" && slices.ContainsFunc(xs, func(x syntax.Expr) bool { return x != nil && syntax.StartPos(x) == e.Pos })
		})
	}
	set := map[*syntax.Index]bool{}
	syntax.Inspect(l.Body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.Assign:
			if ix, ok := n.Target.(*syntax.Index); ok && n.Op == syntax.ASSIGN {
				if t, ok := ours(ix.X); ok {
					set[ix] = true
					recvErr(t)
					unchecked(append(slices.Clone(ix.Args), n.Value)...)
				}
			}
		case *syntax.Index:
			if t, ok := ours(n.X); ok && !set[n] {
				recvErr(t)
				c.errorf(t.P, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter 'V'. Specify it explicitly.")
				unchecked(n.Args...)
			}
		case *syntax.Member:
			if t, ok := ours(n.X); ok {
				recvErr(t)
			}
		}
		return true
	})
}
