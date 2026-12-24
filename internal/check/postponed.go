package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Postponed arguments: lambdas whose expected type is an inference
// variable.

// funcUpper returns a function type that variable tv is below through
// the variables it is below, if it has no proper bound of its own: T of
// listOf(id { a -> }) for an expected List<(String) -> Unit> is below
// listOf's E, which is below (String) -> Unit. As in Kotlin, a lambda
// passed for T takes its parameter types from it, or from a declared
// bound, as A's of fun <A : (Int) -> Unit> take(x: A). If the function
// type is another argument's, a lower bound of a variable tv is below,
// only its inputs are tv's: see openResult. For a callable reference l
// that may name several functions, those lower bounds must all take the
// same inputs, as their common supertype otherwise takes others: ::foo4
// of select(id(::foo4), id { x: A -> }, id { x: B -> }) is ambiguous for
// an (A & B) -> Unit.
func (s *system) funcUpper(tv *tvar, l *syntax.Lambda) (types.Type, bool) {
	if slices.ContainsFunc(tv.lower, s.proper) || slices.ContainsFunc(tv.upper, s.proper) {
		return types.InvalidType, false
	}
	type bound struct {
		t     types.Type
		lower bool
	}
	seen := map[*tvar]bool{tv: true}
	queue := []*tvar{tv}
	overloaded := l != nil && l.Ref != nil && len(s.c.refShapes(l)) > 1
	var first types.Type // the first lower bound, for an overloaded reference
	for len(queue) > 0 {
		v := queue[0]
		queue = queue[1:]
		var bounds []bound
		for _, u := range slices.Concat(v.upper, v.v.Bounds) {
			bounds = append(bounds, bound{u, false})
		}
		if v != tv {
			// Or a function type another argument is: { this } of
			// select(id { this }, fun Int.() = this) is an Int.() -> R.
			for _, u := range v.lower {
				bounds = append(bounds, bound{u, true})
			}
		}
		for _, b := range bounds {
			u := s.apply(b.t)
			if w := s.unfixedVar(u); w != nil {
				if !seen[w] {
					seen[w] = true
					queue = append(queue, w)
				}
				continue
			}
			if !u.HasVars() && u.Flex().IsFunc() {
				switch {
				case first.K != types.Invalid:
					if b.lower && !s.c.sameInputs(first.Flex(), u.Flex()) {
						return types.InvalidType, false
					}
					continue
				case b.lower && overloaded:
					first = u
					continue
				case b.lower:
					u = s.openResult(u.Flex(), tv.pos)
				}
				return u, true
			}
		}
	}
	if first.K != types.Invalid {
		return s.openResult(first.Flex(), tv.pos), true
	}
	return types.InvalidType, false
}

// openResult returns function type t with a new variable for its result.
// As in Kotlin, a lambda passed for a variable whose bounds relate it to
// another argument's function type takes its receiver and parameter types
// from it, but has a result of its own: the second id's T of
// select(id { B() }, id { C() }) is a () -> C, and select's K a () -> A,
// for B and C both A, not the () -> B the second lambda would fail.
func (s *system) openResult(t types.Type, pos syntax.Pos) types.Type {
	n := len(t.A.List) - 1
	if n < 0 {
		return t
	}
	r := &types.TypeParamSym{Name: "R"}
	sub := s.fresh([]*types.TypeParamSym{r}, nil, pos)
	s.byVar[sub[r].T.Param()].synth = true
	args := slices.Clone(t.A.List)
	args[n] = types.Arg{T: sub[r].T}
	t.A = types.MakeArgs(args)
	return t
}

// openVar reports whether t is an unfixed variable without proper
// bounds.
func (s *system) openVar(t types.Type) bool {
	tv := s.unfixedVar(s.apply(t).Flex())
	return tv != nil && !s.fixable(tv)
}

// untypedParams reports whether lambda l takes its parameter types from
// its expected type: it declares a parameter without a type, or may take
// it. A callable reference or an anonymous function whose parameters
// have types has a type of its own.
func untypedParams(l *syntax.Lambda) bool {
	if l.Ref != nil {
		return false
	}
	if !l.Arrow && !l.Anon {
		return true
	}
	return slices.ContainsFunc(l.Params, func(p *syntax.LambdaParam) bool { return p.Type == nil })
}

// Delegate expressions: kotlinc infers the type arguments of the calls
// an if, a try or an elvis that is a property's delegate ends in with the
// delegate's operators, as the arguments of a synthetic call: String by
// if (c) list.getElement(0) else list.getElement(1) infers both E's.

// delegateValue checks x, a property's delegate, whose generic calls'
// variables go to s.
func (c *Checker) delegateValue(x syntax.Expr, s *system) types.Type {
	c.sink = s
	switch y := x.(type) {
	case *syntax.If, *syntax.Try:
		c.branchSink = s
	case *syntax.Binary:
		if y.Op == syntax.ELVIS {
			c.branchSink = s
		}
	}
	t := c.delegateValueOf(x, noWant)
	c.branchSink = nil
	return t
}

// delegateValueOf checks x, a delegate, expecting want. A classifier
// named by x is a value, not a receiver of getValue: as K2, a classifier
// further out with a companion object, past one without, as X of val d
// by X for a local class X.
func (c *Checker) delegateValueOf(x syntax.Expr, want types.Type) types.Type {
	saved := c.delegateExpr
	c.delegateExpr = x
	defer func() { c.delegateExpr = saved }()
	return c.value(x, want)
}

// takeBranchSink returns the system an if, a try or an elvis that is a
// delegate ends its calls' inference in, or nil, which only it takes.
func (c *Checker) takeBranchSink() *system {
	s := c.branchSink
	c.branchSink = nil
	return s
}

// sinkBranches takes the pending branches of an if into sink, as
// completeBranches completes them, and returns the type of all: that of
// the first, which the others' are below, or of the others, result.
func (c *Checker) sinkBranches(sink *system, pending []pendingBranch, result types.Type) types.Type {
	var lambdas types.Type // the variable of the lambda branches
	for _, p := range pending {
		bt := p.t
		if p.sunk {
			first := lambdas.K == types.Invalid
			if lambdas = c.sinkLambda(sink, p, lambdas); !first {
				continue
			}
			bt = lambdas
		} else if p.lambda {
			bt = c.branchLambda(p, result, noWant)
		} else if p.sys != nil {
			sink.merge(p.sys)
			body, t := p.body, p.t
			sink.fixups = append(sink.fixups, func(s *system) { body.T = s.final(t) })
		} else {
			p.body.T = bt
		}
		switch {
		case (result.K == types.Null || result.K == types.Nothing && result.N) && p.sunk:
			result = bt.Nullable() // if (b) { -> } else null
		case result.K == types.Nothing || result.K == types.Invalid:
			result = bt
		case result.HasVars() || bt.HasVars():
			trial := sink.clone()
			trial.sub(bt, result)
			if trial.ok {
				*sink = *trial
			}
		default:
			if j, ok := c.join(result, bt); ok {
				result = j
			}
		}
	}
	return result
}

// sinkTail has the last statement of block b, if it is a call, infer its
// variables in sink.
func (c *Checker) sinkTail(b *syntax.Block, sink *system) {
	if sink == nil || len(b.Stmts) == 0 {
		return
	}
	if es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok {
		if _, call := es.X.(*syntax.Call); call {
			c.tailBlock, c.tailSink = b, sink
			sink.fixups = append(sink.fixups, func(s *system) { b.T = s.final(b.T) })
		}
	}
}

// readyFirst moves the lambdas whose parameter types are known before
// the others, as Kotlin analyzes them first: T of codec({ x + it },
// { y }) for decode: ReadContext.() -> T? is the String the second
// returns, which the first's it then has.
func (c *Checker) readyFirst(s *system) {
	if len(s.lambdas) < 2 {
		return
	}
	var ready, rest, late, noInfer []pendingLambda
	waits := func(pl pendingLambda) bool {
		// A deferred lambda waits for one written before it whose
		// variable is fixed first (see nestedInputs).
		return pl.deferred && slices.ContainsFunc(s.lambdas, func(o pendingLambda) bool {
			return !o.deferred && before(o.l.Pos(), pl.l.Pos()) && untypedParams(o.l) && c.boundFirst(s, o)
		})
	}
	for _, pl := range s.lambdas {
		// An anonymous function whose parameters have types has a type
		// of its own, which the others passed for its variable then take:
		// select(id { this }, fun Int.() = this).
		// Not one that the function type its variable is below types.
		tv := s.unfixedVar(s.apply(pl.p))
		ok := tv == nil || pl.l.Anon && !untypedParams(pl.l) && s.funcShape(tv, pl.p) == pl.p
		for _, p := range c.inputs(s, pl) {
			ok = ok && s.known(p)
		}
		if c.isNoInferLambda(pl.l) {
			// A @NoInfer parameter's lambda is checked against what the
			// others infer (see noInferLambdas).
			noInfer = append(noInfer, pl)
		} else if c.returnedInputsOpen(s, pl) {
			late = append(late, pl)
		} else if ok && !waits(pl) {
			ready = append(ready, pl)
		} else {
			rest = append(rest, pl)
		}
	}
	if slices.ContainsFunc(rest, waits) {
		// A nested call's lambda waits for those written before it.
		slices.SortStableFunc(rest, func(a, b pendingLambda) int {
			switch {
			case before(a.l.Pos(), b.l.Pos()):
				return -1
			case before(b.l.Pos(), a.l.Pos()):
				return 1
			}
			return 0
		})
	}
	s.lambdas = slices.Concat(ready, rest, late, noInfer)
}

// untypedDelegate reports whether p is a property without a type whose
// delegate's type arguments its getValue's thisRef may infer: R of
// val a by MyProperty() for getValue(thisRef: R, ...).
func untypedDelegate(p *syntax.PropDecl) bool {
	return p != nil && p.Sym != nil && p.Type == nil
}

// funcShape returns the function type, with variables, that variable tv
// is below, if it has no other bounds, or p: a lambda passed for tv has
// that type, whose result it constrains, and tv is then fixed to it:
// { materialize() } of run(select({ materialize() }, ...)) for an Int
// is a () -> R, R of run's, whose Int infers materialize's T. The
// variables of nested ifs' lambda branches (see tvar.branch) are below
// each other's.
func (s *system) funcShape(tv *tvar, p types.Type) types.Type {
	lower, upper := tv.lower, tv.upper
	if tv.branch {
		other := func(t types.Type) bool { u := s.unfixedVar(s.apply(t)); return u != nil && u.branch }
		lower = slices.DeleteFunc(slices.Clone(lower), other)
		upper = slices.DeleteFunc(slices.Clone(upper), other)
	}
	if len(lower) > 0 || len(upper) != 1 {
		return p
	}
	if u := s.apply(upper[0]); u.HasVars() && u.Flex().IsFunc() && s.unfixedVar(u) == nil {
		return u
	}
	return p
}

// untypedResult reports whether lambda l is an anonymous function
// without parameters whose result type is its expression body's, which
// takes the expected type: fun() = materialize(). One with parameters
// has their types to choose its call's overload with, as
// foo(1, id(fun(x: Int) = x)) does.
func untypedResult(l *syntax.Lambda) bool {
	return l.Anon && l.AnonRet == nil && !l.AnonUnit && len(l.Params) == 0 && l.AnonRecv == nil
}

// sinkLambda makes the lambda of branch p a postponed argument of sink,
// for v, the variable of the lambda branches before it, or a new one if it
// is the first, and returns the variable.
func (c *Checker) sinkLambda(sink *system, p pendingBranch, v types.Type) types.Type {
	l := p.body.Stmts[0].(*syntax.ExprStmt).X.(*syntax.Lambda)
	if v.K == types.Invalid {
		k := &types.TypeParamSym{Name: "K"}
		v = sink.fresh([]*types.TypeParamSym{k}, nil, l.P)[k].T
		sink.byVar[v.Param()].branch = true
	}
	sink.lambdas = append(sink.lambdas, pendingLambda{l, v, p.scope, true, false, false, false, slices.Clip(c.lambdas)})
	body := p.body
	sink.fixups = append(sink.fixups, func(s *system) { body.T = s.final(v) })
	return v
}

// returnedInputsOpen reports whether pending lambda pl returns a lambda it
// ends with for a result variable whose function-typed upper bound takes
// inputs that aren't known yet: as in Kotlin, the call's other lambdas,
// which may give them, go first. F of foo({ a(this) }, run { { g(this) } })
// for foo(a: Scope<F>.() -> Unit, b: Scope<F>.() -> Unit) is the type
// that a's body gives it.
func (c *Checker) returnedInputsOpen(s *system, pl pendingLambda) bool {
	if !endsInLambda(pl.l) {
		return false
	}
	_, r, ok := funcParts(s.apply(pl.p))
	if r = s.apply(r); !ok || r.K != types.TypeVar || s.byVar[r.Param()] == nil {
		return false
	}
	for _, u := range s.byVar[r.Param()].upper {
		if ps, _, ok := funcParts(s.apply(u).NonNull()); ok && slices.ContainsFunc(ps, func(p types.Type) bool { return !s.known(p) }) {
			return true
		}
	}
	return false
}

// deepFuncUpper returns a function type that variable v is below, whose
// result, where it is a variable, is replaced by the function type that
// variable is below, and so on, if that gives a proper type: as in
// Kotlin, the expected type of the lambdas a lambda returns. (B) -> (A)
// -> R for B2 <: (B) -> B1 and B1 <: (A) -> R, of { c -> { b -> { a ->
// f(a, b, c) } } } passed to product(Foo<(C) -> B2>).
func (s *system) deepFuncUpper(v types.Type, depth int) (types.Type, bool) {
	tv := s.byVar[v.Param()]
	if tv == nil || depth > 8 {
		return types.InvalidType, false
	}
	for _, u := range tv.upper {
		u = s.apply(u)
		ps, r, ok := funcParts(u.Flex())
		if !ok || slices.ContainsFunc(ps, types.Type.HasVars) {
			continue
		}
		if r.K == types.TypeVar && !r.N {
			if ru, ok := s.deepFuncUpper(r, depth+1); ok {
				f := u.Flex()
				args := slices.Clone(f.A.List)
				args[len(args)-1] = types.Arg{T: ru}
				f.A = types.MakeArgs(args)
				return f, true
			}
		}
		if !u.HasVars() {
			return u, true
		}
	}
	return types.InvalidType, false
}

// isNoInferLambda reports whether l is passed for a @NoInfer parameter
// (see noInferLambdas).
func (c *Checker) isNoInferLambda(l *syntax.Lambda) bool {
	_, ok := c.noInferLambdas[l]
	return ok
}

// relatedVars returns the unfixed variables that tv is related to through
// bounds that are variables, in either direction: select's T and both
// id's K of select(id { x: Int, y -> }, id { x, y: Number -> }).
func (s *system) relatedVars(tv *tvar) map[*tvar]bool {
	seen := map[*tvar]bool{tv: true}
	queue := []*tvar{tv}
	for len(queue) > 0 {
		v := queue[0]
		queue = queue[1:]
		for _, b := range slices.Concat(v.lower, v.upper) {
			if w := s.unfixedVar(s.apply(b).Flex()); w != nil && !seen[w] {
				seen[w] = true
				queue = append(queue, w)
			}
		}
	}
	return seen
}

// declaredShape returns, for pending lambda pl passed for variable tv,
// which nothing gives a function type, the one that the parameter types
// declared by the lambdas pending for tv and the variables related to it
// give, with a result of its own (see openResult): as in K2, both
// lambdas of select({ x: Int, y -> }, { x, y: Number -> }) take
// (Int, Number). Each parameter must be declared by one of them; where
// several declare it differently, it takes their intersection.
func (c *Checker) declaredShape(s *system, tv *tvar, pl pendingLambda) (types.Type, bool) {
	l := pl.l
	if l.Ref != nil || l.Anon || !l.Arrow || l.Suspend || l.Composable || !untypedParams(l) {
		return types.InvalidType, false
	}
	n := len(l.Params)
	decl := make([]types.Type, n)
	related := s.relatedVars(tv)
	saved := c.scope
	defer func() { c.scope = saved }()
	for _, q := range s.lambdas {
		if q.l.Ref != nil || q.l.Suspend || q.l.Composable || q.l.Recv != nil || len(q.l.Ctx) > 0 || !q.l.Arrow && !q.l.Anon ||
			q.l.Anon && q.l.AnonRecv != nil || len(q.l.Params) != n {
			continue
		}
		if qv := s.unfixedVar(s.apply(q.p).Flex()); qv == nil || !related[qv] {
			continue
		}
		c.scope = q.scope
		for i, p := range q.l.Params {
			if p.Type == nil || p.Names != nil {
				continue
			}
			errs := len(c.errs)
			t := c.resolveType(p.Type)
			if len(c.errs) > errs || t.K == types.Invalid {
				c.errs = c.errs[:errs] // reported when the lambda is checked
				return types.InvalidType, false
			}
			switch {
			case decl[i].K == types.Invalid:
				decl[i] = t
			case !c.sameType(decl[i], t):
				decl[i] = c.intersect([]types.Type{decl[i], t})
			}
		}
	}
	if slices.ContainsFunc(decl, func(t types.Type) bool { return t.K == types.Invalid }) {
		return types.InvalidType, false
	}
	c.useArity(n)
	return s.openResult(c.u.ext.funcs.Type(decl, types.AnyType.Nullable()), tv.pos), true
}
