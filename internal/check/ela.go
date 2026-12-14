package check

import (
	"maps"
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// eagerLambdaAnalysis reports whether overloads are chosen by their
// lambdas' results first, as K2 does with EagerLambdaAnalysis (KT-51107).
func (c *Checker) eagerLambdaAnalysis() bool {
	return c.u.features.On(langfeat.EagerLambdaAnalysis)
}

// elaLambda is a lambda that eagerLambdas checked to choose a candidate:
// its result type, and the errors its check reported, which are taken
// back until the candidate is known (see elaSettle).
type elaLambda struct {
	l    *syntax.Lambda
	i    int // its argument
	bt   types.Type
	errs []*syntax.Error
	lit  bool // its result is an integer literal, of the type expected
	// lits are its results if they are all collection literals, which
	// stay postponed (see clOnlyResults).
	lits []*syntax.Call
	// inline is set if it was checked as inlined, as every candidate
	// inlines it.
	inline bool
	// suspend is set if it was checked as a suspend lambda.
	suspend bool
}

// elaResult is what eagerLambdas leaves: the candidates its lambdas fit,
// those whose lambdas' results are coerced to Unit, and the lambdas.
type elaResult struct {
	// partial is set when the call is an argument of another, inferred
	// with it (K2's PARTIAL completion).
	partial bool
	match   []*candidate
	coerced map[*candidate]bool
	lambdas []elaLambda
}

// eagerLambdas filters the applicable candidates match of call x by its
// lambdas, as K2's EagerLambdaAnalysis does before it compares them: in
// the order of the arguments, a lambda that every candidate takes as a
// function type (a fun interface's, if converted) with as many
// parameters, whose types are the same once fixed in each candidate's
// system, is checked once, without an expected result, and the
// candidates whose result type it doesn't fit are dropped. That is
// repeated while more than one candidate is left. If none is left, the
// first is, against which its lambda is checked again, as K2 reports its
// errors. Not where a candidate has a contract, which the lambda's check
// would need. If partial, the call is an argument of another, inferred
// with it, and a variable its result has isn't fixed to check a lambda.
func (c *Checker) eagerLambdas(x *syntax.Call, match []*candidate, partial bool) elaResult {
	res := elaResult{match: match, partial: partial}
	if len(match) < 2 || !hasLambda(x.Args) || c.delegCall == x {
		return res
	}
	for _, cd := range match {
		if anyContract(cd.f) {
			return res
		}
	}
	// The first lambda ready to check is checked, then the first of the
	// others, again from the first argument: a lambda whose input types
	// another one's result gives waits for it, { it } of
	// foo({ it }) { "" } for foo(a: (T) -> String, b: () -> T).
	analyzed := map[int]bool{}
	for progress := true; progress && len(res.match) > 1; {
		progress = false
		for i, a := range x.Args {
			l, ok := a.(*syntax.Lambda)
			if !ok || l.Ref != nil || analyzed[i] {
				continue
			}
			next, ok := c.elaLambdaStep(x, i, l, &res)
			if !ok {
				continue
			}
			analyzed[i] = true
			if len(next) == 0 {
				// None fits: the first candidate is chosen, and its
				// lambda checked again against it.
				res.match = res.match[:1]
				res.lambdas[len(res.lambdas)-1].bt = types.InvalidType
				return res
			}
			res.match, progress = next, true
			break
		}
	}
	return res
}

// elaCheckLambda checks lambda l against w, which expects no result, as
// eagerLambdas does. As in K2, whose lambda's result type is a variable
// that all its results constrain, a generic call that it ends with and
// that can't be inferred on its own takes the type of its other results:
// listOf() of flatMap { if (b) return@flatMap listOf(it); listOf() }.
// (Without EagerLambdaAnalysis, the call is inferred with the system of
// the call the lambda is passed to: see checkTail.) A call that can be
// inferred on its own is, before the other results that can't, as
// [] of flatMap { if (b) return@flatMap []; sequenceOf(it) }.
func (c *Checker) elaCheckLambda(l *syntax.Lambda, w lambdaWant) types.Type {
	if l.Ref != nil || !endsWithCall(l.Body) || !labeledReturn(l.Body) || !c.elaTailUninferred(l, w) {
		_, bt, _ := c.checkLambda(l, w)
		return bt
	}
	tail := newSystem(c)
	savedBlock, savedSink, savedWant := c.tailBlock, c.tailSink, c.tailWant
	c.tailBlock, c.tailSink, c.tailWant = l.Body, tail, tailWant{}
	_, bt, _ := c.checkLambda(l, w)
	c.tailBlock, c.tailSink, c.tailWant = savedBlock, savedSink, savedWant
	if len(tail.vars) == 0 && len(tail.fixups) == 0 && len(tail.clAtoms) == 0 {
		return bt
	}
	tail.finish()
	return tail.final(bt)
}

// elaTailUninferred reports whether lambda l, which returns from itself
// and ends with a call, checked against w on its own, can't infer that
// call: a copy of it is checked, whose objects and local classes aren't
// the program's.
func (c *Checker) elaTailUninferred(l *syntax.Lambda, w lambdaWant) bool {
	lc := cloneTree(l)
	n, a, checked, classes, anons := len(c.errs), c.ambiguities, c.checked, c.classes, c.file.Anon
	anon, named, objs := maps.Clone(c.anonCount), maps.Clone(c.file.Named), maps.Clone(c.samObjs)
	c.checked = maps.Clone(checked)
	c.checkLambda(lc, w)
	at := syntax.StartPos(lc.Body.Stmts[len(lc.Body.Stmts)-1].(*syntax.ExprStmt).X)
	failed := returnsTo(lc) && slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool {
		return e.Name == "CANNOT_INFER_PARAMETER_TYPE" && !e.Pos.Before(at)
	})
	c.errs, c.ambiguities, c.checked, c.classes, c.file.Anon = c.errs[:n], a, checked, classes, anons[:len(anons):len(anons)]
	c.anonCount, c.file.Named, c.samObjs = anon, named, objs
	return failed
}

// labeledReturn reports whether block b has a return@label, outside the
// functions and classes it declares.
func labeledReturn(b *syntax.Block) bool {
	found := false
	syntax.Inspect(b, func(n any) bool {
		switch n := n.(type) {
		case *syntax.Jump:
			if n.Kind == syntax.RETURN && n.Label != "" {
				found = true
			}
		case *syntax.LocalFun, *syntax.LocalClass, *syntax.ObjectExpr:
			return false
		}
		return !found
	})
	return found
}

// elaLambdaStep checks lambda l, argument i, for the candidates of res,
// and returns those it fits, with their systems with its input types
// fixed, or false if it can't be checked for all of them alike.
func (c *Checker) elaLambdaStep(x *syntax.Call, i int, l *syntax.Lambda, res *elaResult) ([]*candidate, bool) {
	match := res.match
	var params []types.Type
	fixed := make([]*system, len(match))
	fts := make([]types.Type, len(match))
	for k, cd := range match {
		sys, ps, ft, ok := c.lambdaInputs(cd, i, c.elaRefs(x, cd), res.partial)
		if !ok {
			return nil, false
		}
		if k == 0 {
			params = ps
		} else if len(ps) != len(params) || !slices.Equal(ps, params) {
			return nil, false
		}
		fixed[k], fts[k] = sys, ft
	}
	// The lambda is checked as inlined only if every candidate inlines
	// it: one that doesn't, chosen, has it checked again (see elaSettle).
	inl := !slices.ContainsFunc(match, func(cd *candidate) bool { return !c.inlinesArg(x, &cd.callee, i) })
	l.Inline, l.Crossinline = false, false
	if inl {
		c.markArgInline(x, &match[0].callee, i, l)
	}
	ft0 := fts[0]
	// It is checked as suspend if a candidate takes a suspend function:
	// K2 reports its suspend calls by the candidate chosen, and one that
	// doesn't has it checked again (see elaSettle).
	susp := slices.ContainsFunc(fts, isSuspendFunc)
	var lits []*syntax.Call
	if c.clOn() {
		lits = clOnlyResults(l) // before checking it changes them
	}
	n := len(c.errs)
	bt := c.elaCheckLambda(l, lambdaWant{params: params, known: true, recv: ft0.Flex().E, ctx: ft0.Flex().Contexts(),
		suspend: susp, composable: isComposableFunc(ft0), sam: !match[0].params[i].NonNull().IsFunc(), ret: noWant})
	errs := slices.Clone(c.errs[n:])
	c.errs = c.errs[:n]
	if bt.K == types.Nothing && !bt.N && endsInLoop(l) {
		// A lambda that ends in a loop, { while (true) {} }, returns
		// Unit to K2, though its end isn't reached: only a candidate
		// whose function type returns Unit takes it (UnitSam over a Sam
		// that returns a value).
		bt = types.UnitType
	}
	el := elaLambda{l: l, i: i, bt: bt, errs: errs, inline: inl, suspend: susp, lits: lits}
	if bt.K == types.Invalid && resultPostponed(l) == nil {
		// Its body can't be checked: nothing to choose by, and it isn't
		// checked again.
		res.lambdas = append(res.lambdas, el)
		return match, true
	}
	tries := make([]*candidate, len(match))
	rs := make([]types.Type, len(match))
	for k, cd := range match {
		try := &candidate{callee: cd.callee, sub: cd.sub, params: cd.params, sys: fixed[k].clone(), sams: cd.sams, susps: cd.susps, explicit: cd.explicit}
		if res.coerced[cd] {
			res.coerced[try] = true
		}
		_, r, _ := funcParts(fts[k])
		tries[k], rs[k] = try, try.sys.apply(r)
	}
	fit, recheck := c.elaFit(l, bt, tries, rs, res, lits != nil)
	el.lit = recheck
	res.lambdas = append(res.lambdas, el)
	return fit, true
}

// lambdaInputs returns sys, a copy of candidate cd's system, with the
// input types of the lambda it takes as argument li fixed, as K2 fixes
// them before it checks the lambda, the types, and the function type the
// lambda is checked against: a fun interface's, if the lambda is
// converted to one. Not if a type can't be known before the lambda's
// body is checked, nor, if partial, one with a variable of the call's
// result.
func (c *Checker) lambdaInputs(cd *candidate, li int, sys *system, partial bool) (*system, []types.Type, types.Type, bool) {
	ft := sys.apply(cd.params[li])
	if partial {
		// As K2 with CallCompletionRefinementsFor25, which doesn't fix the
		// variables of a call's result where the call is an argument of
		// another: foo1(x.debounce { 6 }) for debounce's Inv<T> is
		// ambiguous.
		ret := cd.f.Ret
		if cd.f.Name == "<init>" && cd.f.Owner != nil {
			ret = cd.f.Owner.This()
		}
		ret = sys.apply(cd.sub.Apply(ret))
		ps, _, _ := funcParts(ft)
		for _, p := range ps {
			if sys.apply(p).Has(func(u types.Type) bool {
				return u.K == types.TypeVar && sys.byVar[u.Param()] != nil && ret.Has(func(r types.Type) bool { return r == u })
			}) {
				return nil, nil, types.InvalidType, false
			}
		}
	}
	if !ft.NonNull().IsFunc() && samInterface(ft.NonNull()) {
		m, sft := c.samTarget(ft)
		if m == nil {
			return nil, nil, types.InvalidType, false
		}
		ft = sys.apply(sft)
	}
	ps, _, ok := funcParts(ft)
	if !ok {
		return nil, nil, types.InvalidType, false
	}
	n := len(sys.errs)
	semi := map[int]bool{}
	for i, p := range ps {
		if tv := c.varLowersOnly(sys, p); tv != nil {
			// As in K2, a variable whose lower bounds are only other
			// variables, of no type yet, has no type to check the lambda
			// with, unless a variable bounds it from above, which it is
			// semi-fixed to.
			up := slices.IndexFunc(tv.upper, func(b types.Type) bool { return sys.isVar(b) || c.stub(b.Flex()) != nil })
			if up < 0 || sys.apply(p) != types.VarType(tv.v) {
				return nil, nil, types.InvalidType, false
			}
			ps[i], semi[i] = tv.upper[up], true
			continue
		}
		sys.fixVarsIn(p)
	}
	if len(sys.errs) > n {
		return nil, nil, types.InvalidType, false
	}
	for i := range ps {
		if semi[i] {
			continue
		}
		if ps[i] = sys.final(ps[i]); ps[i].K == types.Invalid {
			return nil, nil, types.InvalidType, false
		}
	}
	return sys, ps, ft, true
}

// elaRefs returns a copy of candidate cd's system with the constraints
// of the callable references call x passes that have their types before
// the variables are fixed, as the call's completion adds them once it is
// chosen: K2 resolves them before the lambdas whose input types they
// constrain, K of i.debounce(::foo) { value -> 0 } for (L) -> K.
func (c *Checker) elaRefs(x *syntax.Call, cd *candidate) *system {
	sys := cd.sys.clone()
	done := map[int]bool{}
	// The references to the only function of their names first, whose
	// types are known: then those whose types others' give, ::foo of
	// cr2: (L) -> K once ::bar of cr3: () -> L gives L.
	for pass := 0; pass < 2; pass++ {
		for j, a := range x.Args {
			l, ok := a.(*syntax.Lambda)
			if !ok || l.Ref == nil || j >= len(cd.params) || done[j] {
				continue
			}
			p := cd.params[j]
			ft, eager := c.eagerRefType(l)
			switch {
			case eager:
				done[j] = true
				if trial := sys.clone(); trialSub(trial, ft, p) {
					sys = trial
				}
			case pass == 0:
			default:
				if trial := c.onlyRefFit(sys, l, p); trial != nil {
					sys = trial
				} else if trial := c.refArgFit(sys, l, p); trial != nil {
					sys = trial
				} else if trial := c.thisRefFit(sys, l, p); trial != nil {
					sys = trial
				}
			}
		}
	}
	return sys
}

// trialSub adds a <: b to sys, and reports whether it holds.
func trialSub(sys *system, a, b types.Type) bool {
	sys.sub(a, b)
	return sys.ok
}

// elaSettle settles the lambdas eagerLambdas checked once candidate best
// of call x is chosen, or none is (best nil): a lambda checked against
// best's own function type keeps its check, and its errors; one whose
// result best coerces to Unit, or takes as a literal of its type, or
// that fit no candidate, or that best inlines and the check didn't, or
// the other way round, is checked again against best.
func (c *Checker) elaSettle(x *syntax.Call, res elaResult, best *candidate) {
	for _, el := range res.lambdas {
		if best == nil {
			// As K2, the lambda keeps its eager analysis: its errors, but
			// those of its results that stay postponed, the literals of
			// flatMap { [] }, which aren't inferred.
			for _, e := range el.errs {
				if !slices.ContainsFunc(el.lits, func(lit *syntax.Call) bool { return e.Pos == lit.P }) {
					c.errs = append(c.errs, e)
				}
			}
			c.checked[el.l] = el.bt
			continue
		}
		if el.bt.K == types.Invalid || el.lit {
			el.l.Inline, el.l.Crossinline = false, false
			continue
		}
		ft := best.sys.apply(best.params[el.i])
		_, r, ok := funcParts(ft)
		if !ok && samInterface(best.params[el.i].NonNull()) {
			if m, sft := c.samTarget(best.params[el.i]); m != nil {
				ft = best.sys.apply(sft)
				_, r, ok = funcParts(ft)
			}
		}
		if !ok || r.K == types.Unit && !r.N && el.bt.K != types.Unit || el.inline != c.inlinesArg(x, &best.callee, el.i) ||
			el.suspend != isSuspendFunc(ft) {
			// Checked again, as best inlines it or not (see inlineCall).
			el.l.Inline, el.l.Crossinline = false, false
			continue
		}
		c.errs = append(c.errs, el.errs...)
		c.checked[el.l] = el.bt
	}
}

// elaPrefer applies the discrimination EagerLambdaAnalysis adds to the
// candidates left: those that coerce no lambda's result to Unit, if any
// do and others don't.
func elaPrefer(res elaResult) []*candidate {
	if len(res.coerced) == 0 {
		return res.match
	}
	var plain []*candidate
	for _, cd := range res.match {
		if !res.coerced[cd] {
			plain = append(plain, cd)
		}
	}
	if len(plain) == 0 {
		return res.match
	}
	return plain
}

// anyContract reports whether f has a contract, of any effect: K2
// doesn't choose such a candidate by its lambdas' results.
func anyContract(f *types.FunSym) bool {
	return len(f.Once) > 0 || len(f.InPlace) > 0 || len(f.ResultOf) > 0 || len(f.Returned) > 0 || len(f.AtLeastOnce) > 0 ||
		len(f.AtMostOnce) > 0 || len(f.Implies) > 0 || len(f.CondReturns) > 0 || len(f.HoldsIn) > 0
}

// inlinesArg reports whether candidate cl of call x inlines the lambda
// that is its argument k.
func (c *Checker) inlinesArg(x *syntax.Call, cl *callee, k int) bool {
	i := cl.paramIndex(k)
	if d := syntax.SourceInline(cl.f); d != nil {
		return i >= 0 && i < len(d.Inlinable) && d.Inlinable[i]
	}
	b, err := inlineBody(cl.f, cl.omitted(len(x.Args)) > 0 && !cl.f.Composable)
	return err == nil && b != nil && inlinable(cl.f, b, i)
}

// markArgInline marks lambda l, argument k of call x, inlined by
// candidate cl, as inlineCall does once cl is chosen.
func (c *Checker) markArgInline(x *syntax.Call, cl *callee, k int, l *syntax.Lambda) {
	i := cl.paramIndex(k)
	if d := syntax.SourceInline(cl.f); d != nil {
		l.Inline = true
		j := c.jumps[l]
		j.callee, j.composable, j.suspends = cl.f.Name, cl.f.Composable, cl.f.Suspend
		j.crossinline = j.crossinline || d.Params[i].Crossinline
		l.Crossinline = j.crossinline
		c.jumps[l] = j
		return
	}
	b, _ := inlineBody(cl.f, cl.omitted(len(x.Args)) > 0 && !cl.f.Composable)
	c.markInline(l, cl.f, b, i)
}

// elaFit returns the candidates of match that lambda l, of type bt,
// fits, each with rs[k], the result type it takes for l, and whether l
// is to be checked again against the candidate chosen: a result that is
// an integer literal, of the type expected, or a lambda or callable
// reference. Those whose result is Unit fit, but coerce one that isn't.
func (c *Checker) elaFit(l *syntax.Lambda, bt types.Type, match []*candidate, rs []types.Type, res *elaResult, clOnly bool) ([]*candidate, bool) {
	lit := resultLit(l)
	post := resultPostponed(l)
	through := c.postponedThrough(l, bt)
	recheck := false
	var fit []*candidate
	var fitRs []types.Type
	for k, cd := range match {
		r := rs[k]
		switch {
		case through != nil && r.K == types.Unit && !r.N && len(match) > 1:
			// The lambda that ends the call that ends l, postponed with
			// the call's result, takes a Unit expected of l's as its own,
			// as K2 checks it eagerly among other candidates, which it
			// doesn't coerce: { 1 } of a { run { { 1 } } } for
			// a(block: () -> Unit) and a(block: Sam).
			c.errorf(through.P, "RETURN_TYPE_MISMATCH", "return type mismatch: expected 'Unit', actual '%s'", bt)
			if res.coerced == nil {
				res.coerced = map[*candidate]bool{}
			}
			res.coerced[cd] = true
		case r.K == types.Unit && !r.N:
			if post != nil || !c.subtype(bt, types.UnitType) {
				if res.coerced == nil {
					res.coerced = map[*candidate]bool{}
				}
				res.coerced[cd] = true
			}
		case post != nil:
			// A lambda or callable reference that is its result is a
			// postponed argument, as in K2: it fits a function type, to be
			// checked against the candidate chosen, { { "" } } for a
			// () -> (() -> String).
			recheck = true
			if r.K != types.TypeVar && !r.NonNull().IsFunc() {
				continue
			}
		case clOnly:
			// Its results are all collection literals, [it] of
			// flatMap { [it] }, which K2 leaves postponed: they fit
			// whatever result type.
			recheck = true
		case lit != nil && !r.HasVars() && fitsLit(lit, r):
			// An integer literal is of the type expected, if it fits:
			// { 1 } for a () -> Long.
			recheck = true
		default:
			cd.sys.sub(bt, r)
			if !cd.sys.ok || !c.withinBounds(cd) {
				continue
			}
		}
		fit, fitRs = append(fit, cd), append(fitRs, r)
	}
	if post != nil && post.Ref == nil && len(fit) > 1 {
		// The lambda that is its result is then the next one checked, as
		// in K2, if every candidate takes it for a function type with the
		// same input types: { { "" } } is a () -> String's, of
		// () -> (() -> Unit) and () -> (() -> String).
		fit = c.elaNested(post, fit, fitRs, res)
	}
	return fit, recheck
}

// elaNested checks lambda l, the result of a lambda checked for the
// candidates of match, which take it for function types rs, as
// elaLambdaStep does an argument.
func (c *Checker) elaNested(l *syntax.Lambda, match []*candidate, rs []types.Type, res *elaResult) []*candidate {
	var params []types.Type
	inner := make([]types.Type, len(match))
	for k, r := range rs {
		r = r.NonNull()
		ps, ir, ok := funcParts(r)
		if !ok || r.E || slices.ContainsFunc(ps, types.Type.HasVars) {
			return match
		}
		if k == 0 {
			params = ps
		} else if !slices.Equal(ps, params) {
			return match
		}
		inner[k] = ir
	}
	n := len(c.errs)
	bt := c.elaCheckLambda(l, lambdaWant{params: params, known: true, suspend: slices.ContainsFunc(rs, isSuspendFunc), ret: noWant})
	c.errs = c.errs[:n] // the outer lambda is checked again
	if bt.K == types.Invalid && resultPostponed(l) == nil {
		return match
	}
	fit, _ := c.elaFit(l, bt, match, inner, res, false)
	if len(fit) == 0 {
		return match[:1]
	}
	return fit
}

// postponedThrough returns the lambda that ends the only argument, a
// lambda, of the call that ends lambda l, if the call's value, l's result
// of type bt, is that lambda's: { 1 } of { run { { 1 } } }, which K2
// postpones with run's R until l's expected result is known.
func (c *Checker) postponedThrough(l *syntax.Lambda, bt types.Type) *syntax.Lambda {
	if !bt.Flex().NonNull().IsFunc() || len(l.Body.Stmts) == 0 {
		return nil
	}
	es, ok := l.Body.Stmts[len(l.Body.Stmts)-1].(*syntax.ExprStmt)
	if !ok {
		return nil
	}
	call, ok := es.X.(*syntax.Call)
	if !ok || len(call.Args) != 1 {
		return nil
	}
	inner, ok := call.Args[0].(*syntax.Lambda)
	if !ok || inner.Ref != nil || len(inner.Params) > 0 {
		return nil
	}
	// Of a function whose result is its lambda's, a type parameter: run.
	id, ok := call.Fun.(*syntax.Ident)
	if !ok {
		return nil
	}
	fs, _ := c.scope.findFuns(id.Name)
	if len(fs) == 0 {
		fs = c.topFuns(id.Name)
	}
	if len(fs) == 0 && c.u.ext.kotlin {
		fs = c.kotlinFuns(id.Name, false)
	}
	if len(fs) == 0 || slices.ContainsFunc(fs, func(f *types.FunSym) bool {
		if f.Ext || len(f.Params) != 1 || !f.Ret.IsParam() || !slices.Contains(f.TypeParams, f.Ret.Param()) {
			return true
		}
		_, r, ok := funcParts(f.Params[0].Type)
		return !ok || !r.IsParam() || r.Param() != f.Ret.Param()
	}) {
		return nil
	}
	post := resultPostponed(inner)
	if post == nil || post.Ref != nil {
		return nil
	}
	if ps, _, ok := funcParts(bt); !ok || len(ps) != len(post.Params) {
		return nil
	}
	return post
}

// resultPostponed returns the result of lambda l if it is a lambda or a
// callable reference, which K2 resolves only once the type expected of
// it is known, or nil.
func resultPostponed(l *syntax.Lambda) *syntax.Lambda {
	n := len(l.Body.Stmts)
	if n == 0 {
		return nil
	}
	es, ok := l.Body.Stmts[n-1].(*syntax.ExprStmt)
	if !ok {
		return nil
	}
	// A callable reference is parsed as a lambda (see Lambda.Ref).
	r, _ := es.X.(*syntax.Lambda)
	return r
}

// elaCtorOrFuns checks call x of a name that both class cls's constructor
// and functions fs may take, neither more specific by its parameters, as
// EagerLambdaAnalysis resolves them, as one level of scope's candidates
// together: by the results of the call's lambdas, which those that coerce
// them to Unit give way to, and ambiguous where both are left, as
// SecondaryConstructor { TODO() } of a constructor(block: () -> Unit) and
// a fun SecondaryConstructor(block: () -> String). Only plain lambdas
// without parameters, for function types of classes and functions
// without type parameters. It reports whether it checked the call.
func (c *Checker) elaCtorOrFuns(x *syntax.Call, cls *types.ClassSym, fs []*types.FunSym, p syntax.Pos, want types.Type, sink *system) (types.Type, bool) {
	if cls == nil || cls.External || len(cls.TypeParams) > 0 || !constructible(cls) || cls.Object || cls.Interface || cls.Entries != nil || !c.eagerLambdaAnalysis() || !hasLambda(x.Args) || x.Names != nil {
		return types.InvalidType, false
	}
	var ctor *types.FunSym
	for _, k := range c.visibleCtors(cls) {
		if c.mayTake(k, x) {
			if ctor != nil {
				return types.InvalidType, false
			}
			ctor = k
		}
	}
	var fit []*types.FunSym
	for _, f := range fs {
		if c.mayTake(f, x) {
			fit = append(fit, f)
		}
	}
	if ctor == nil || len(fit) == 0 {
		return types.InvalidType, false
	}
	cands := append([]*types.FunSym{ctor}, fit...)
	for _, f := range cands {
		if len(f.TypeParams) > 0 || anyContract(f) {
			return types.InvalidType, false
		}
		if f != ctor && (c.paramsMoreSpecific(ctor, f) || c.paramsMoreSpecific(f, ctor)) {
			return types.InvalidType, false
		}
	}
	// The result each candidate expects of each lambda, and whether it
	// fits or is coerced to Unit.
	left := slices.Repeat([]bool{true}, len(cands))
	coerced := make([]bool, len(cands))
	for i, a := range x.Args {
		l, ok := a.(*syntax.Lambda)
		if !ok {
			continue
		}
		if l.Ref != nil || len(l.Params) > 0 || resultPostponed(l) != nil || resultLit(l) != nil {
			return types.InvalidType, false
		}
		var rs []types.Type
		for _, f := range cands {
			amap, ok := mapArgs(f, x)
			if !ok {
				return types.InvalidType, false
			}
			q := mappedParam(f, amap, i)
			ps, r, ok := funcParts(q.Type)
			if !ok || len(ps) > 0 || r.HasParams() || q.Type.Flex().IsSuspendFunc() {
				return types.InvalidType, false
			}
			rs = append(rs, r)
		}
		n := len(c.errs)
		bt := c.elaCheckLambda(l, lambdaWant{known: true, ret: noWant})
		c.errs = c.errs[:n] // checked again with the candidate chosen
		delete(c.checked, l)
		if bt.K == types.Invalid {
			return types.InvalidType, false
		}
		for k, r := range rs {
			switch {
			case r.K == types.Unit && !r.N:
				if !c.subtype(bt, types.UnitType) {
					coerced[k] = true
				}
			case !c.subtype(bt, r):
				left[k] = false
			}
		}
	}
	var plain, all []int
	for k := range cands {
		if left[k] {
			all = append(all, k)
			if !coerced[k] {
				plain = append(plain, k)
			}
		}
	}
	if len(plain) > 0 {
		all = plain
	}
	switch {
	case len(all) == 0:
		return types.InvalidType, false
	case len(all) > 1:
		c.errorf(p, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s is a constructor and a function that take the lambdas", cls.Name)
		c.args(x, nil)
		return types.InvalidType, true
	case all[0] == 0:
		return c.construct(x, cls, p, want, sink), true
	}
	var chosen []*types.FunSym
	for _, k := range all {
		chosen = append(chosen, cands[k])
	}
	return c.resolve(x, methodCallees(chosen, nil), want, sink), true
}

// endsInLoop reports whether the last statement of lambda l's body is a
// loop statement.
func endsInLoop(l *syntax.Lambda) bool {
	if l.Body == nil || len(l.Body.Stmts) == 0 {
		return false
	}
	switch l.Body.Stmts[len(l.Body.Stmts)-1].(type) {
	case *syntax.While, *syntax.For:
		return true
	}
	return false
}
