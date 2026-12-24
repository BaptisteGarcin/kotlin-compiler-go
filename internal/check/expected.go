package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Expected types that operators give a generic call's result when the
// call alone can't infer it.
//
// K2 completes a call that is the operand of as with the cast's type as
// its expected type, if the call's return type is its one type
// parameter, which its parameters don't have (see castExpectable): foo()
// as String infers foo's T as String. kc checks the
// operand without an expected type first, and only if that leaves a
// variable it can't infer checks it again expecting the cast's type, so
// code that infers on its own is checked as before.

// castOperand checks the operand of x as T or x as? T.
func (c *Checker) castOperand(x *syntax.As) types.Type {
	n := len(c.errs)
	t := c.value(c.standalone(x.X), noWant)
	if !c.cannotInferSince(n) || !retryableCall(x.X) || !castExpectable(x.X.(*syntax.Call).Sym) {
		return t
	}
	m := len(c.errs)
	want := c.resolveType(x.Ref)
	c.errs = c.errs[:m]
	if want.K == types.Invalid || want.K == types.Unit {
		return t
	}
	if m, ok := x.X.(*syntax.Call).Fun.(*syntax.Member); x.Safe || ok && m.Safe {
		want = want.Nullable() // x?.foo() as Int is foo's T Int, or null
	}
	c.errs = c.errs[:n]
	return c.value(x.X, want)
}

// castExpectable reports whether a call of f takes a cast's type as its
// expected type, as K2's isFunctionForExpectTypeFromCastFeature: f has
// one type parameter, which is its return type and isn't in its
// parameters' or receiver's types. id(foo()) as String doesn't infer
// id's V, which its parameter has, nor foo's T.
func castExpectable(f *types.FunSym) bool {
	if f == nil || len(f.TypeParams) != 1 || !f.Ret.IsParam() || f.Ret.Param() != f.TypeParams[0] {
		return false
	}
	tp := f.TypeParams[0]
	mentions := func(t types.Type) bool {
		return t.Has(func(u types.Type) bool { return u.IsParam() && u.Param() == tp })
	}
	if mentions(f.Recv) {
		return false
	}
	for _, p := range f.Params {
		if mentions(p.Type) {
			return false
		}
	}
	for _, p := range f.Contexts {
		if mentions(p.Type) {
			return false
		}
	}
	return true
}

// cannotInferSince reports whether one of the errors reported since the
// first n is that a type variable could not be inferred.
func (c *Checker) cannotInferSince(n int) bool {
	for _, e := range c.errs[n:] {
		if strings.HasPrefix(e.Msg, "cannot infer type for type parameter") {
			return true
		}
	}
	return false
}

// retryableCall reports whether e is a call that can be checked again: a
// call, a qualified or safe call, without lambda arguments.
func retryableCall(e syntax.Expr) bool {
	call, ok := e.(*syntax.Call)
	if !ok || len(call.TypeArgs) > 0 || hasLambda(call.Args) {
		return false
	}
	switch f := call.Fun.(type) {
	case *syntax.Ident:
		return true
	case *syntax.Member:
		return simpleExpr(f.X) || retryableCall(f.X)
	}
	return false
}

// retryableIndex reports whether e is an index of a simple receiver
// with simple arguments, as c["key"], whose generic get may be checked
// again with an expected type: T of operator fun <T> get(key: String):
// List<T>? is the right side's in c["key"] ?: emptyList<Int>().
func retryableIndex(e syntax.Expr) bool {
	x, ok := e.(*syntax.Index)
	return ok && simpleExpr(x.X) && !slices.ContainsFunc(x.Args, func(a syntax.Expr) bool {
		switch a.(type) {
		case *syntax.StringLit, *syntax.IntLit, *syntax.CharLit, *syntax.BoolLit:
			return false
		}
		return !simpleExpr(a)
	})
}

// elvisRight checks y, the right side of x ?: y, expecting want: the
// expected type of the elvis, or if it has none (hint), the left side's
// type xt without null. As K2's elvis(x: K?, y: K): K, which infers K from
// both sides, a want of the left side's is only a hint: a simple y that
// doesn't type-check with it, as nullable<Int>() ?: nullable(), whose T?
// can't be an Int, is checked again expecting the want's nullable, and
// then nothing. A generic call that can't infer its variables from an
// expected type of the elvis takes them from the left side's type, as
// myOut() in oNullable ?: myOut() expecting an Out<*>.
func (c *Checker) elvisRight(y syntax.Expr, want, xt types.Type, hint bool) types.Type {
	n := len(c.errs)
	if !hint {
		// The elvis's expected type.
		yt := c.value(y, want)
		if c.cannotInferSince(n) && retryableCall(y) && c.clArg(y) == nil && xt.K != types.Invalid && xt.NonNull() != want {
			c.errs = c.errs[:n]
			yt = c.value(y, xt.NonNull())
		}
		return yt
	}
	if want.K != types.Invalid && !types.MayBeNull(want) && c.nullableBranch(y, want) {
		want = want.Nullable()
	}
	yt := c.value(y, want)
	if lit := c.clArg(y); lit != nil && len(c.errs) > n {
		// A collection literal is of the left side's class, as
		// kotlinc's argument for elvis's K, whose lower bound it is:
		// mutableSetOf("!") of a ?: ["!"] for a MutableSet<Int>? a.
		c.errs = c.errs[:n]
		c.clBranchPlan(lit, want)
		return c.value(y, noWant)
	}
	if len(c.errs) == n || !simpleExpr(y) {
		return yt
	}
	if want.K != types.Invalid && !types.MayBeNull(want) {
		c.errs = c.errs[:n]
		if yt = c.value(y, want.Nullable()); len(c.errs) == n {
			return yt
		}
	}
	c.errs = c.errs[:n]
	return c.value(y, noWant)
}

// nullableBranch reports whether y, an if, a when or a try, has a
// branch that is a generic call which can't infer its variables with want
// expected of it, but can with the nullable, as nullable() of
// nullable() ?: if (b) nullable() else "" with a String. It checks copies
// of y, and none in a builder's lambda, whose variables they'd constrain.
func (c *Checker) nullableBranch(y syntax.Expr, want types.Type) bool {
	if !callBranch(y) || len(c.pclaRuns) > 0 {
		return false
	}
	fails := func(want types.Type) bool {
		defer c.startTrial()()
		n := len(c.errs)
		c.value(cloneTreeAt(y), want)
		return c.cannotInferSince(n)
	}
	return fails(want) && !fails(want.Nullable())
}

// callBranch reports whether x is an if, a when or a try with a branch
// whose value is a call without type arguments.
func callBranch(x syntax.Expr) bool {
	calls := func(b *syntax.Block) bool {
		e := lastExpr(b)
		return e != nil && (retryableCall(e) || callBranch(e))
	}
	switch x := x.(type) {
	case *syntax.If:
		return x.Else != nil && (calls(x.Then) || calls(x.Else))
	case *syntax.When:
		return slices.ContainsFunc(x.Branches, func(b *syntax.WhenBranch) bool { return calls(b.Body) })
	case *syntax.Try:
		return calls(x.Body) || slices.ContainsFunc(x.Catches, func(k *syntax.Catch) bool { return calls(k.Body) })
	}
	return false
}

// branchTrial completes the pending branch t of an if or when, of system
// s, with the type of the others, target: the system if t is within it,
// or, as K2 takes the branches' common supertype, within one of target's
// generic supertypes, as R.Err(rest)'s V is the String of R<I, String>
// in when (r) { is R.Err -> R.Err(r.rest); is R.Val -> R.Val("", r.rest) }.
// A nullable t, as the T? of if (b) nullable() else "", is within target's
// nullable. It returns nil if t is within none.
func (c *Checker) branchTrial(s *system, t, target types.Type) *system {
	if t.N && !types.MayBeNull(target) {
		target = target.Nullable()
	}
	trial := s.clone()
	if trial.sub(t, target); trial.ok {
		return trial
	}
	at := s.apply(t)
	if at.K != types.Class || !at.HasVars() || target.K != types.Class {
		return nil
	}
	seen := map[*types.ClassSym]bool{}
	queue := []types.Type{target.NonNull()}
	for len(queue) > 0 && len(seen) < 32 {
		st := queue[0]
		queue = queue[1:]
		if st.K != types.Class || seen[st.C] {
			continue
		}
		seen[st.C] = true
		if st != target.NonNull() && len(st.C.TypeParams) > 0 {
			if target.N {
				st = st.Nullable()
			}
			trial := s.clone()
			if trial.sub(t, st); trial.ok {
				return trial
			}
		}
		queue = append(queue, c.directSupers(st)...)
	}
	return nil
}

// elvisRightFirst returns the type of y, the right side of an elvis whose
// left call can't infer its variables on its own, which K2's elvis(x: K?,
// y: K) fixes K from: a jump is Nothing, null Nothing?, and a simple
// expression is checked on trial. ok is false if y has no proper type of
// its own.
func (c *Checker) elvisRightFirst(y syntax.Expr) (types.Type, bool) {
	switch y.(type) {
	case *syntax.Jump:
		return types.NothingType, true
	case *syntax.NullLit:
		return types.NothingType.Nullable(), true
	case *syntax.StringLit, *syntax.IntLit, *syntax.DoubleLit, *syntax.FloatLit, *syntax.CharLit, *syntax.BoolLit:
		// A literal's type is its own: T of nullable() ?: "d" is a String.
	case *syntax.Call:
		if c.clArg(y) == nil && !simpleExpr(y) {
			return types.InvalidType, false
		}
	default:
		if !simpleExpr(y) {
			return types.InvalidType, false
		}
	}
	return c.trialType(y)
}

// trialType returns the type of y, which may be checked twice, on its
// own, if it has one, without reporting its errors.
func (c *Checker) trialType(y syntax.Expr) (types.Type, bool) {
	m := len(c.errs)
	t := c.value(y, noWant)
	ok := len(c.errs) == m && t.K != types.Invalid && !t.HasVars()
	c.errs = c.errs[:m]
	return t, ok
}
