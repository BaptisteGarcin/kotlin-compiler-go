package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// deferredBranch is a branch of a when checked after the others (see
// clDeep): its index among the branches' types, that of its exit, and
// the smart casts its conditions and the branches before give.
type deferredBranch struct {
	at, exit int
	narrows  []narrow
}

// bareEmpty reports whether b is an empty branch without braces.
func bareEmpty(b *syntax.Block) bool {
	return len(b.Stmts) == 0 && b.End == (syntax.Pos{})
}

// missingBranch reports whether b is the branch of an if that the
// lowering of a syntax error keeps for one that is missing, if (c) at the
// end of a block, of no type: K2 doesn't report the if.
func missingBranch(b *syntax.Block) bool {
	if len(b.Stmts) != 1 {
		return false
	}
	s, ok := b.Stmts[0].(*syntax.ExprStmt)
	return ok && syntax.IsInvalid(s.X)
}

// unitReturned reports whether x is the value of a function or a return
// for a Unit result (see Checker.returned).
func (c *Checker) unitReturned(x syntax.Expr, want types.Type) bool {
	return want.K == types.Unit && !want.N && c.returned != nil && c.returned == x
}

func (c *Checker) ifExpr(x *syntax.If, want types.Type, valueUsed bool) types.Type {
	sink := c.takeBranchSink()
	outer := c.takeCLOuter()
	defer c.sinkLambdas(sink != nil && c.branchArg)()
	c.value(x.Cond, types.BoolType)
	c.wantBool(x.Cond)
	whenTrue, whenFalse := c.narrowing(x.Cond)
	if valueUsed && !c.tailIfs[x] && x.Else != nil && (bareEmpty(x.Then) || bareEmpty(x.Else)) {
		// if (c) else x, or if (c) x else;, as kotlinc's
		// INVALID_IF_AS_EXPRESSION: an empty branch without braces is no
		// value, where {} is Unit.
		c.errorf(x.P, "INVALID_IF_AS_EXPRESSION", "'if' must have both main and 'else' branches if used as an expression")
	}

	// The vars the branches assign have the join of their types at the
	// ends of the branches after the if. So have the values the condition
	// narrows, when there is an else: ktor's prev, a Node after (if (prev
	// === this) findHead() else (prev as Node)).
	vars := c.watchedVars(x.Then, x.Else)
	if x.Else != nil {
		for _, n := range append(whenTrue[:len(whenTrue):len(whenTrue)], whenFalse...) {
			if n.recv == nil && n.sym != nil && narrowable(n.sym.Type) && !slices.Contains(vars, n.sym) {
				vars = append(vars, n.sym)
			}
		}
	}
	var exits []*branchExit
	defer func() { c.merge(vars, exits) }()
	// A generic call that can't be of want's class is inferred from the
	// join of the branches, which are completed without want; the other
	// branches still expect it (see contradictingBranch).
	branchWant := func(b *syntax.Block) types.Type { return want }
	clWant := want
	if valueUsed && sink == nil && x.Else != nil && (c.contradictingBranch(x.Then, want) || c.contradictingBranch(x.Else, want)) {
		orig := want
		branchWant = func(b *syntax.Block) types.Type {
			if c.contradictingBranch(b, orig) {
				return types.InvalidType
			}
			return orig
		}
		want = types.InvalidType
	}
	var pending []pendingBranch
	// A collection literal without an expected type takes its class from
	// the other branch's type, which is checked first, and from those of
	// the ifs and whens this one is a branch of: so do the literals of an
	// if or a when that is a branch (see clDeep).
	clOK := clWant.K == types.Invalid && sink == nil && x.Else != nil
	thenDeep, elseDeep := clOK && c.clDeep(x.Then), clOK && c.clDeep(x.Else)
	// Of two literals, one that nothing infers the elements of, as [[]],
	// is checked second: if (c) [[]] else [[1]] is a List<List<Int>>.
	deferThen := thenDeep && (!elseDeep || c.clVacant(x.Then) && !c.clVacant(x.Else))
	elselessValue := x.Else == nil && valueUsed && !c.tailIfs[x] && !missingBranch(x.Then) && !c.unitReturned(x, want)
	thenT := types.NothingType
	var thenExit *branchExit
	if deferThen {
		exits = append(exits, nil)
	} else {
		c.push()
		c.scope.narrows = whenTrue
		exits = append(exits, c.watchExit(vars))
		if thenDeep {
			c.clBranchFor(x.Then, outer)
		}
		thenWant := branchWant(x.Then)
		if elselessValue {
			// K2 types an if without else used as a value by its branch,
			// which then mismatches an expected type as a whole:
			// val u: Unit = if (c) 42 is INITIALIZER_TYPE_MISMATCH too.
			thenWant = types.InvalidType
		}
		thenT = c.ifBranch(x.Then, thenWant, valueUsed, sink == nil, &pending)
		c.clOuter = nil
		c.pop()
	}
	if x.Else == nil {
		exits = append(exits, c.startExit(vars, whenFalse))
		if len(c.pclaRuns) > 0 && (valueUsed || c.pclaLambdaTail(x)) {
			c.pclaFailedBranches(x.P, x.Then)
		}
		if valueUsed && !c.tailIfs[x] {
			c.markElseless(x)
		}
		if valueUsed && !c.tailIfs[x] && !missingBranch(x.Then) {
			c.errorf(x.P, "INVALID_IF_AS_EXPRESSION", "'if' must have both main and 'else' branches if used as an expression")
			if elselessValue {
				if t := c.completeBranches(pending, thenT, noWant, true, false); t.K != types.Invalid && t.K != types.Nothing {
					return t
				}
				return types.InvalidType
			}
			return types.InvalidType
		}
		c.completeBranches(pending, types.NothingType, noWant, false, false)
		return types.UnitType
	}
	c.push()
	c.scope.narrows = whenFalse
	exits = append(exits, c.watchExit(vars))
	done := c.csrBranch(x.Else, valueUsed, thenT)
	if elseDeep {
		ts := outer
		if !thenDeep {
			ts = append([]types.Type{pendingType(pending, x.Then, thenT)}, outer...)
		}
		c.clBranchFor(x.Else, ts)
	}
	elseT := c.ifBranch(x.Else, lambdaBranchWant(x.Else, thenT, branchWant(x.Else), valueUsed), valueUsed, sink == nil, &pending)
	c.clOuter = nil
	done()
	c.pop()
	if deferThen {
		c.push()
		c.scope.narrows = whenTrue
		thenExit = c.watchExit(vars)
		exits[0] = thenExit
		c.clBranchFor(x.Then, append([]types.Type{pendingType(pending, x.Else, elseT)}, outer...))
		thenWant := branchWant(x.Then)
		if elselessValue {
			// K2 types an if without else used as a value by its branch,
			// which then mismatches an expected type as a whole:
			// val u: Unit = if (c) 42 is INITIALIZER_TYPE_MISMATCH too.
			thenWant = types.InvalidType
		}
		thenT = c.ifBranch(x.Then, thenWant, valueUsed, sink == nil, &pending)
		c.clOuter = nil
		c.pop()
	}
	if len(c.pclaRuns) > 0 && (valueUsed || c.pclaLambdaTail(x)) {
		c.pclaFailedBranches(x.P, x.Then, x.Else)
	}
	jumps := jumped(pending, []types.Type{thenT, elseT}, []*syntax.Block{x.Then, x.Else})
	if !valueUsed {
		c.selectBound(pending, x.Then, x.Else)
		inters := c.statementInters(pending, x.Then, x.Else)
		c.completeBranches(pending, c.unusedJoin(types.NothingType, x.Then, x.Else), noWant, false, jumps)
		inters()
		c.noteBranchJoin(x, c.statementJoin(x.Then, x.Else))
		thenT, elseT = inferredJump(thenT, x.Then), inferredJump(elseT, x.Else)
		if thenT.K == types.Nothing && elseT.K == types.Nothing {
			return types.NothingType
		}
		return types.UnitType
	}
	t, ok := c.joinBranches(thenT, elseT, want, x.P)
	if !ok {
		c.errorf(x.P, "", "type mismatch: 'if' branches have incompatible types %s and %s", thenT, elseT)
		return types.InvalidType
	}
	if sink != nil {
		return c.sinkBranches(sink, pending, t)
	}
	t = c.completeBranches(pending, t, want, true, jumps)
	if want.K == types.Invalid {
		c.noteBranchJoin(x, t)
		c.refLambdaBranches(pending, x.Then, x.Else)
	}
	return t
}

// refLambdaBranches renames the errors of the branches of an if or a
// when without an expected type, of which pending are those left to be
// completed, as K2 reports them where lambdas without their parameters'
// types and callable references of several functions are branches: a
// lambda's function type with variables for its parameters' types is
// the one expected of the references, which none of their candidates
// fits (NONE_APPLICABLE, not OVERLOAD_RESOLUTION_AMBIGUITY), and each
// parameter of the lambdas that has no type is also an
// EXPECTED_PARAMETER_TYPE_MISMATCH: ResultSet::getString and
// { rs, column -> ... } in callableReferenceHangsInFixationFinder.kt.
// A lambda without parameters leaves the ambiguity, and so does one of
// an if or a when nested in a branch, K2's synthetic call of its own.
func (c *Checker) refLambdaBranches(pending []pendingBranch, bodies ...*syntax.Block) {
	params := map[syntax.Pos]bool{}
	for _, p := range pending {
		if !p.lambda || p.sunk {
			continue
		}
		for _, q := range lastExpr(p.body).(*syntax.Lambda).Params {
			if q.Type == nil {
				params[q.P] = true
			}
		}
	}
	if len(params) == 0 {
		return
	}
	refs := map[syntax.Pos]bool{}
	for _, b := range bodies {
		if l, ok := lastExpr(b).(*syntax.Lambda); ok && l.Ref != nil {
			refs[l.P] = true
		}
	}
	if len(refs) == 0 {
		return
	}
	var mismatches []syntax.Pos
	renamed := false
	for _, e := range c.errs {
		switch {
		case e.Name == "OVERLOAD_RESOLUTION_AMBIGUITY" && refs[e.Pos]:
			e.Name, renamed = "NONE_APPLICABLE", true
			e.Msg = "none of the candidates is applicable: the lambda of the other branch gives no types to the parameters they take"
		case e.Name == "CANNOT_INFER_VALUE_PARAMETER_TYPE" && params[e.Pos]:
			mismatches = append(mismatches, e.Pos)
		}
	}
	if !renamed {
		return // a reference of one function, whose type is the lambda's
	}
	for _, p := range mismatches {
		c.errorf(p, "EXPECTED_PARAMETER_TYPE_MISMATCH", "parameter type mismatch: its type is unknown, as the type expected of it")
	}
}

// lastExpr returns the expression that block b ends with, or nil.
func lastExpr(b *syntax.Block) syntax.Expr {
	if b == nil || len(b.Stmts) == 0 {
		return nil
	}
	if es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok {
		return es.X
	}
	return nil
}

// starArgs reports whether t is a class type with a star projection
// among its type arguments: Promise<*>.
func starArgs(t types.Type) bool {
	return t.K == types.Class && t.A != nil && slices.ContainsFunc(t.A.List, func(a types.Arg) bool { return a.V == types.Star })
}

// nestedBranches reports whether the value of branch b, its last
// statement, is an if or a when.
func nestedBranches(b *syntax.Block) bool {
	if b == nil || len(b.Stmts) == 0 {
		return false
	}
	es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt)
	if !ok {
		return false
	}
	switch x := es.X.(type) {
	case *syntax.If:
		return x.Else != nil
	case *syntax.When:
		return true
	}
	return false
}

// joinBranches joins the type of a branch of an if or when, bt, with the
// result of the branches before it, as joinBranch. A Unit and a null give
// a Unit?, kotlin.Unit's class: when { b -> foo() else -> null }.
func (c *Checker) joinBranches(result, bt, want types.Type, p syntax.Pos) (types.Type, bool) {
	if u := c.unitOrNull(result, bt); u.K != types.Invalid {
		return u, true
	}
	return c.joinBranch(result, bt, want, p)
}

// unitOrNull returns Unit?, kotlin.Unit's class, if one of a and b is a
// Unit and the other null, or Invalid.
func (c *Checker) unitOrNull(a, b types.Type) types.Type {
	if a.K == types.Null {
		a, b = b, a
	}
	if a.K != types.Unit || a.N || b.K != types.Null {
		return types.InvalidType
	}
	if u := c.u.ext.class("kotlin/Unit"); u != nil {
		return types.ClassType(u).Nullable()
	}
	return types.InvalidType
}

// lambdaBranch reports whether x is an if or a when with a branch that is
// a lambda which takes its parameters' types from what is expected of it.
func lambdaBranch(x syntax.Expr) bool {
	takes := func(b *syntax.Block) bool {
		if l := blockLambda(b); l != nil {
			return !l.Anon && !l.SuspendMod && untypedParams(l)
		}
		return b != nil && len(b.Stmts) == 1 && lambdaBranch(lastExpr(b))
	}
	switch x := x.(type) {
	case *syntax.If:
		return x.Else != nil && (takes(x.Then) || takes(x.Else))
	case *syntax.When:
		return slices.ContainsFunc(x.Branches, func(b *syntax.WhenBranch) bool { return takes(b.Body) })
	}
	return false
}

// takesFun reports whether candidates cs all take a function for
// argument i, a fun interface or a value of a type the call infers, which
// may be one.
func takesFun(cs []*candidate, i int) bool {
	return !slices.ContainsFunc(cs, func(cd *candidate) bool {
		if i >= len(cd.params) {
			return true
		}
		p := cd.params[i].Flex()
		return p.K != types.TypeVar && !p.IsFunc() && !samInterface(p.NonNull())
	})
}

// blockLambda returns the lambda that a branch's block is, or nil.
func blockLambda(b *syntax.Block) *syntax.Lambda {
	if b == nil || len(b.Stmts) != 1 {
		return nil
	}
	if s, ok := b.Stmts[0].(*syntax.ExprStmt); ok {
		l, _ := s.X.(*syntax.Lambda)
		return l
	}
	return nil
}

// pendingBranch is a branch of an if or when whose value is a generic
// call that can't be inferred on its own, as listOf() in
// if (c) listOf(x) else listOf().
type pendingBranch struct {
	sys  *system
	t    types.Type
	body *syntax.Block
	lit  syntax.Expr // an integer literal's value, as 0 in if (c) 1L else 0
	// lambda is set for a branch that is only a lambda without its
	// parameters' types, which, as K2's postponed argument, takes them
	// from the others' function type: when { a -> {{ x -> }} b -> f }.
	lambda bool
	// sunk is set for a lambda branch postponed with the call the if or
	// when is an argument of.
	sunk bool
	// open is set when the call needs the other branches' types: it has
	// no lambdas, or they don't give their parameter types. See openLast.
	open bool
	// unused is set when the branch's value isn't used: its block's type
	// stays the statement's.
	unused bool
	// scope is the branch's block's, with its locals and smart casts,
	// which its lambdas see.
	scope *scope
	// free is the builder's run the call's variables are related to, if
	// nothing constrained that run's variables yet when the branch was
	// checked (see freeStubRun).
	free   *stubRun
	freeAt int // the number of free's constraints then
}

// branch checks a branch of an if or when. Without a known expected
// type, or with Any, a branch that is a single generic call is left
// incomplete if it can't be inferred on its own: Kotlin infers the
// branches together, so the others' types complete it, as Success's in
// if (c) closed(cause) else success(x) for an Any?, and build {}'s in
// if (c) build { yield(x) } else build {}, also unused. It is then seen as
// Nothing, which the join ignores, until completeBranches.
func (c *Checker) branch(b *syntax.Block, want types.Type, valueUsed bool, pending *[]pendingBranch) types.Type {
	return c.ifBranch(b, want, valueUsed, false, pending)
}

// ifBranch checks a branch of an if, a when or a try, as branch. With
// together, which the branches' own inference (not a call's they are an
// argument of) sets, a used branch's call whose variables only their
// upper bounds would fix is left incomplete too: K2's synthetic call
// fixes the result's variable first, from the other branches' types, and
// then the call's below it, as T of <T : Marker> get(key) in
// if (c) get(key, T::class.java) else get(key) is the other branch's T,
// not Marker.
func (c *Checker) ifBranch(b *syntax.Block, want types.Type, valueUsed, together bool, pending *[]pendingBranch) types.Type {
	if valueUsed && starArgs(want) && nestedBranches(b) {
		// An if or a when that is a branch's value is a synthetic call
		// of K2's nested in this one's, whose variable a star of the
		// expected type doesn't bound: its generic calls are inferred
		// from its other branches, as without an expected type. Of
		// if (x) p1 else if (y) materialize() else p2, for an expected
		// Promise<*>, materialize's T is p2's, where of
		// if (x) p1 else materialize() it can't be inferred.
		want = types.InvalidType
	}
	if c.lambdaSink && valueUsed && want.K == types.Invalid && len(b.Stmts) == 1 {
		// A lambda of an if or a when that is a call's argument is, as
		// K2's synthetic call's, postponed with the call's: { -> } of
		// Foo(if (b) { -> } else null) for an expected Foo<suspend ()
		// -> Unit> is a suspend lambda (see sinkBranches).
		if es, ok := b.Stmts[0].(*syntax.ExprStmt); ok {
			if l, ok := es.X.(*syntax.Lambda); ok && (l.Arrow && len(l.Params) == 0 && l.Ref == nil || c.funSink && (l.Ref != nil || untypedParams(l))) && !l.Anon && !l.SuspendMod {
				*pending = append(*pending, pendingBranch{body: b, lambda: true, sunk: true, scope: c.scope})
				return types.NothingType
			}
			if c.funSink && lambdaBranch(es.X) {
				// if (a) { ... } else if (b) { ... } else { ... }
				inner := newSystem(c)
				c.branchSink, c.branchArg, c.branchFun = inner, true, true
				t := c.block(b, want, valueUsed)
				c.branchSink, c.branchArg, c.branchFun = nil, false, false
				*pending = append(*pending, pendingBranch{sys: inner, t: t, body: b, scope: c.scope})
				return types.NothingType
			}
		}
	}
	if n := len(b.Stmts); n > 0 && want.Flex().E {
		if es, ok := b.Stmts[n-1].(*syntax.ExprStmt); ok {
			if l, ok := es.X.(*syntax.Lambda); ok && l.Arrow && !l.Anon {
				c.markRecvParam(l)
			}
		}
	}
	if want.K != types.Invalid && want.K != types.Any && !want.HasVars() || len(b.Stmts) == 0 {
		t := c.block(b, want, valueUsed)
		c.lambdaBranchMismatch(b, t, want, valueUsed)
		return t
	}
	es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt)
	if !ok {
		return c.block(b, want, valueUsed)
	}
	if l, ok := es.X.(*syntax.Lambda); ok && valueUsed && len(b.Stmts) == 1 && l.Arrow && len(l.Params) > 0 && untypedParams(l) && want.K == types.Invalid {
		*pending = append(*pending, pendingBranch{body: b, lambda: true, scope: c.scope})
		return types.NothingType
	}
	if valueUsed && literalArith(es.X) {
		// An integer literal takes the type of the other branches if it
		// can: 0 is a Long in if (c) 1L else 0.
		t := c.block(b, want, valueUsed)
		*pending = append(*pending, pendingBranch{t: t, body: b, lit: es.X})
		return types.NothingType
	}
	if _, call := es.X.(*syntax.Call); !call {
		return c.block(b, want, valueUsed)
	}
	// The call is the branch's last statement, which the system infers:
	// the statements before it are checked as usual.
	inner := newSystem(c)
	if len(b.Stmts) == 1 {
		c.sink = inner
	} else {
		c.tailBlock, c.tailSink = b, inner
	}
	bt := c.block(b, want, valueUsed)
	c.sink, c.tailBlock, c.tailSink = nil, nil, nil
	t := bt
	if !valueUsed {
		t = es.X.Type() // the call's, which the others' constrain
	}
	if len(inner.vars) == 0 && len(inner.fixups) == 0 {
		return bt
	}
	if len(inner.lambdas) == 0 && inner.selfInferable(t) && !(together && valueUsed && !want.HasVars() && inner.upperOnly(t)) {
		inner.finish()
		if !valueUsed {
			return bt
		}
		t = inner.final(t)
		b.T = t
		return t
	}
	free, freeAt := c.freeStubRun(inner), 0
	if free != nil {
		freeAt = len(free.cons)
	}
	*pending = append(*pending, pendingBranch{sys: inner, t: t, body: b, scope: c.blockScope, unused: !valueUsed, free: free, freeAt: freeAt})
	if !valueUsed {
		return bt
	}
	return types.NothingType
}

// lambdaBranchMismatch reports branch b of type t, which ends in a lambda,
// where the expected type want of the if or the when isn't a function
// type the lambda's is a subtype of: K2's synthetic call checks the
// lambda against its parameter, and reports its ARGUMENT_TYPE_MISMATCH
// too, besides the mismatch of the whole.
func (c *Checker) lambdaBranchMismatch(b *syntax.Block, t, want types.Type, valueUsed bool) {
	if !valueUsed || len(b.Stmts) == 0 || want.K == types.Invalid || want.K == types.Any || want.HasVars() || want.HasParams() || want.Flex().IsFunc() || t.K == types.Invalid {
		return
	}
	es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt)
	if !ok {
		return
	}
	l, ok := es.X.(*syntax.Lambda)
	if !ok || l.Anon || l.Ref != nil || !t.Flex().IsFunc() || c.subtype(t, want) {
		return
	}
	c.errorf(l.P, "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is '%s', but '%s' was expected", t, want)
}

// branchLambda checks pending branch p, a lambda (see pendingBranch),
// with the others' type, result, if it is a function type, or want.
func (c *Checker) branchLambda(p pendingBranch, result, want types.Type) types.Type {
	target := result
	if !target.Flex().IsFunc() || target.HasVars() {
		target = want
	}
	saved, savedLambda := c.scope, c.untypedBranch
	c.scope = p.scope
	if target.K == types.Invalid {
		// Its parameters' types are unknown for good, which K2's are
		// error types of: their members are unresolved, rs.getTimestamp
		// of { rs, column -> rs.getTimestamp(column) } in
		// callableReferenceHangsInFixationFinder.kt.
		c.untypedBranch, _ = lastExpr(p.body).(*syntax.Lambda)
	}
	defer func() { c.scope, c.untypedBranch = saved, savedLambda }()
	return c.block(p.body, target, true)
}

// unknownParamType reports whether t is the function type of a lambda
// with a parameter whose type isn't known.
func unknownParamType(t types.Type) bool {
	return t.IsFunc() && slices.ContainsFunc(funcParams(t), func(p types.Type) bool { return p.K == types.Invalid })
}

// completeBranches completes the pending branches with the type of the
// others, result, or the expected type, and returns the type of all. If
// the value isn't used, only the open ones take the others' type.
//
// jumps is set when one of the other branches is Nothing, as a jump: as
// K2's synthetic call's K, which a Nothing or a null fixes when nothing
// else does, a call's variables are then Nothing, or Nothing? with a
// null: T of make() in if (c) make() else TODO().
func (c *Checker) completeBranches(pending []pendingBranch, result, want types.Type, valueUsed, jumps bool) types.Type {
	c.openLast(pending)
	done := types.NothingType // the completed pending branches' type
	for _, p := range pending {
		if p.lambda {
			bt := c.branchLambda(p, result, want)
			if unknownParamType(bt) {
				// A lambda whose parameters' types nothing infers is an
				// error type to K2, which its common supertype leaves out:
				// when { a -> { x -> x } else -> error("") } is Nothing,
				// and if (b) { x -> x } else { y -> y } is an error type.
				if result.K == types.Nothing && !jumps {
					result = types.InvalidType
				}
				continue
			}
			if j, ok := c.join(result, bt); ok {
				result = j
			}
			continue
		}
		if p.lit != nil {
			bt := p.t
			switch r := result.Flex().NonNull(); r {
			case types.LongType, types.ShortType, types.ByteType:
				bt = c.expr(p.lit, r)
			}
			p.body.T = bt
			if j, ok := c.join(result, bt); ok {
				result = j
			}
			continue
		}
		target := result
		if p.unused && len(p.sys.lambdas) > 0 {
			// A builder's takes only the other builders' types: see
			// unusedJoin.
			target = done
		}
		if target.K == types.Nothing || target.K == types.Null || target.K == types.Invalid || target.HasVars() {
			// Nothing, or null's Nothing?, which the branches join with.
			target = want
		}
		jumpTarget := false
		if target.K == types.Invalid && (jumps && result.K == types.Nothing || result.K == types.Null) && len(p.sys.lambdas) == 0 {
			target, jumpTarget = result, true
			if target.K == types.Nothing && p.t.N {
				// A nullable branch joins a jump as Nothing?: M of
				// if (b) make() else TODO(), for fun <M> make(): M?.
				target = types.NullType
			}
		}
		forced := false
		if target.K != types.Invalid && !target.HasVars() && (valueUsed || p.open) {
			if trial := c.branchTrial(p.sys, p.t, target); trial != nil { // see expected.go
				p.sys = trial
			} else if !jumpTarget {
				// Not the Unit that a lambda's unused last statement is
				// coerced to: put("a", listOf(1)) at the end of buildMap's
				// lambda doesn't make V? a Unit.
				forced = p.free != nil && !(p.unused && target.K == types.Unit)
			}
		}
		if c.hasStub(target) && (valueUsed || p.open) {
			// A builder's variable, as Z of x = if (c) listOf() else
			// emptySet() in buildBox { } for a Box<Z>'s var x: the
			// branch's call joins the builder's run, as a call with
			// the variable expected does (see stubConstraint).
			trial := p.sys.clone()
			if trial.sub(p.t, target); trial.ok {
				p.sys.sub(p.t, target)
			}
		}
		// The branch's lambdas, as sequence { yield(1) }'s in
		// if (c) sequence { yield(1) } else seq, in its scope.
		saved := c.scope
		if p.scope != nil {
			c.scope = p.scope
		}
		var untargeted []*syntax.Ident
		if want.K == types.Invalid && target.K != types.Invalid && c.csrOn() {
			// See csrBranchTails.
			untargeted = csrBranchTails(p.body)
			for _, id := range untargeted {
				if c.csrUntargeted == nil {
					c.csrUntargeted = map[*syntax.Ident]bool{}
				}
				c.csrUntargeted[id] = true
			}
		}
		c.runLambdas(p.sys, false)
		for _, id := range untargeted {
			delete(c.csrUntargeted, id)
		}
		c.scope = saved
		p.sys.finish()
		if forced && slices.Contains(p.free.joined, p.sys) {
			// K2 infers the call with the builder's variables, which
			// nothing bounded when the branch was checked: the join of
			// the branches is its upper bound whatever the lambda does
			// after, as add(42) after removeLast() in an if's branches
			// is a mismatch for its Boolean.
			p.free.force(p.freeAt, p.t, target)
		}
		bt := p.sys.final(p.t)
		if !p.unused {
			p.body.T = bt
		}
		if j, ok := c.join(result, bt); ok {
			result = j
		}
		if j, ok := c.join(done, bt); ok {
			done = j
		}
	}
	return result
}

// selectBound marks the variables that are the types of the calls of
// pending, unused branches among bodies, the branches of an if with an
// else or an exhaustive when whose value isn't used, as bounded by the
// others: K2 infers the branches as the arguments of a synthetic call,
// whose result's variable R a branch that doesn't jump gives a lower
// bound, Unit or other, and which is then an upper bound of the call's
// T, not only its declared bounds: T of <T : A> get(): T in
// if (c) get() else Unit is A, where alone it can't be inferred. Not
// a List<T>, which isn't a subtype of R's Unit.
func (c *Checker) selectBound(pending []pendingBranch, bodies ...*syntax.Block) {
	other := false
	for _, b := range bodies {
		if b != nil && b.T.K != types.Nothing && !slices.ContainsFunc(pending, func(p pendingBranch) bool { return p.body == b }) {
			other = true
		}
	}
	if !other {
		return
	}
	for _, p := range pending {
		if p.sys == nil || !p.unused || len(p.sys.lambdas) > 0 {
			continue
		}
		if tv := p.sys.varOf(p.t.Flex()); tv != nil {
			tv.selectUp = true
		}
	}
}

// jumped reports whether one of bodies, the branches of an if or when of
// types ts, isn't pending and is Nothing: it jumps.
func jumped(pending []pendingBranch, ts []types.Type, bodies []*syntax.Block) bool {
	for i, b := range bodies {
		if b != nil && ts[i].K == types.Nothing && !slices.ContainsFunc(pending, func(p pendingBranch) bool { return p.body == b }) {
			return true
		}
	}
	return false
}

// incompatibleCond renames errs, the errors of a when's condition
// compared with its subject, as kotlinc's INCOMPATIBLE_TYPES, where an ==
// is EQUALITY_NOT_APPLICABLE: when (a) { true -> } for an a of an
// interface type A has incompatible types A and Boolean.
func incompatibleCond(errs []*syntax.Error) {
	const eq = "operator '==' cannot be applied to "
	for _, e := range errs {
		if rest, ok := strings.CutPrefix(e.Msg, eq); ok && e.Name == "EQUALITY_NOT_APPLICABLE" {
			e.Msg, e.Name = "incompatible types "+rest, "INCOMPATIBLE_TYPES"
		}
	}
}

// noteBranchJoin records t, the join of the types of the branches of
// the if or when x, which no expected type gave a type, for the warnings
// about it (see inferredInvisibleBranches).
func (c *Checker) noteBranchJoin(x syntax.Expr, t types.Type) {
	if t.K == types.Invalid {
		return
	}
	if c.branchJoins == nil {
		c.branchJoins = map[syntax.Expr]types.Type{}
	}
	c.branchJoins[x] = t
}

// statementJoin returns the join of the values of bodies, the branches of
// an if or when whose value isn't used, or InvalidType unless each that
// doesn't jump ends with an expression of a type that isn't Unit.
func (c *Checker) statementJoin(bodies ...*syntax.Block) types.Type {
	result := types.NothingType
	for _, b := range bodies {
		if b == nil || len(b.Stmts) == 0 {
			return types.InvalidType
		}
		if b.T.K == types.Nothing {
			continue
		}
		es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt)
		if !ok {
			return types.InvalidType
		}
		bt := es.X.Type()
		switch {
		case bt.K == types.Invalid || bt.K == types.Unit || bt.HasVars():
			return types.InvalidType
		case bt.K == types.Nothing:
		case result.K == types.Nothing:
			result = bt
		default:
			j, ok := c.join(result, bt)
			if !ok {
				return types.InvalidType
			}
			result = j
		}
	}
	return result
}

// unusedJoin joins the type of a branch of an if or when whose value
// isn't used into the others', result, which complete a generic call
// that can't be inferred on its own, as in K2, which infers the
// branches together: T of fun <T : S> isEqualTo(): T is the Path in
// if (c) path else e.isEqualTo(). Pending branches, of variables' types,
// and Unit ones don't count, and a builder's lambdas, not these types,
// give its variables, as without them.
func (c *Checker) unusedJoin(result types.Type, bodies ...*syntax.Block) types.Type {
	for _, b := range bodies {
		if b == nil || len(b.Stmts) == 0 || b.T.K == types.Nothing {
			continue
		}
		es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt)
		if !ok || es.X.Type().K == types.Invalid {
			continue
		}
		bt := es.X.Type()
		if bt.K == types.Invalid || bt.K == types.Unit || bt.K == types.Nothing || bt.HasVars() {
			continue
		}
		if result.K == types.Nothing {
			result = bt
		} else if j, ok := c.join(result, bt); ok {
			result = j
		}
	}
	return result
}

// openLast orders pending branches, when more than one is, so that the
// open ones come last and take the others' types. As in Kotlin, builder
// lambdas give their variables first: their constraint pass (see
// stubInference) runs before.
func (c *Checker) openLast(pending []pendingBranch) {
	if len(pending) < 2 {
		for i := range pending {
			pending[i].open = true
		}
		return
	}
	saved := c.scope
	for i := range pending {
		p := &pending[i]
		if p.sys == nil {
			continue
		}
		p.open = len(p.sys.lambdas) == 0
		for _, pl := range p.sys.lambdas {
			ft := p.sys.apply(pl.p)
			if !ft.Flex().IsFunc() {
				if m, f := c.samTarget(ft); m != nil {
					ft = f
				}
			}
			params, _, ok := funcParts(ft)
			if !ok {
				continue
			}
			c.scope = pl.scope
			c.stubInference(p.sys, pl.l, params, ft, false)
			p.open = p.open || !slices.ContainsFunc(params, p.sys.known)
		}
	}
	c.scope = saved
	slices.SortStableFunc(pending, func(a, b pendingBranch) int {
		switch {
		case a.open == b.open:
			return 0
		case a.open:
			return 1
		}
		return -1
	})
}

// contradictingBranch reports whether branch b's value is a call of a
// generic function whose result's class can't be a subtype of want's,
// a class type: mutableListOf() for an expected Set<*>. K2's synthetic
// call of the if or when then has a contradiction: the call's variables
// are inferred from the join of the branches, the others still expect
// the type, and only the declaration reports the mismatch. Of
// val _: Set<*> = when { c -> mutableListOf(); else -> [42] }
// mutableListOf's T is Int, of a Collection<Int>
// (trickyCases/upperAndLower.kt).
func (c *Checker) contradictingBranch(b *syntax.Block, want types.Type) bool {
	if b == nil || len(b.Stmts) == 0 {
		return false
	}
	es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt)
	if !ok {
		return false
	}
	call, ok := es.X.(*syntax.Call)
	if !ok || call.Literal || len(call.TypeArgs) > 0 {
		return false
	}
	id, ok := call.Fun.(*syntax.Ident)
	if !ok {
		return false
	}
	w := want.Flex().NonNull()
	if w.K != types.Class || w.C == nil {
		return false
	}
	if c.lookupClass(id.Name) != nil || c.cls != nil && c.hasCallable(c.cls, id.Name) || c.topVar(id.Name) != nil {
		return false
	}
	if _, _, ok := c.scope.lookup(id.Name); ok {
		return false
	}
	fs, _ := c.scope.findFuns(id.Name)
	if len(fs) == 0 {
		fs = c.topFuns(id.Name)
	}
	if len(fs) == 0 {
		fs = c.kotlinFuns(id.Name, false)
	}
	if len(fs) == 0 {
		return false
	}
	for _, f := range fs {
		peekFun(f)
		r := f.Ret.Flex().NonNull()
		if f.Ext || len(f.Contexts) > 0 || len(f.TypeParams) == 0 || r.K != types.Class || r.C == nil || !r.HasParams() {
			return false
		}
		if c.subtype(starProjected(r.C), starProjected(w.C)) {
			return false
		}
	}
	return true
}
