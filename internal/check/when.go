package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// whenNullType returns the type of subj, a when's subject of type st
// that is a property that isn't stable, as the null conditions of the
// branch after those whose failed conditions imply later see it: as K2,
// which tests the subject's value, only those make it non-null or null,
// not the smart casts made before the when, which don't apply to the
// property.
func whenNullType(later []narrow, subj narrow, st types.Type) types.Type {
	for i := len(later) - 1; i >= 0; i-- {
		if n := later[i]; n.sym == subj.sym && n.recv == subj.recv && !n.onlyNot {
			return n.t
		}
	}
	return st
}

// noWhenBranchThrower is the facade of the standard library's
// throwNoWhenBranchMatchedException(subject), new in Kotlin 2.5. As a
// When's NoMatch, it has the code generator call that function with the
// subject.
const noWhenBranchThrower = "kotlin/internal/ThrowNoWhenBranchMatchedExceptionKt"

func (c *Checker) whenExpr(x *syntax.When, want types.Type, valueUsed bool) types.Type {
	sink := c.takeBranchSink()
	outer := c.takeCLOuter()
	defer c.sinkLambdas(sink != nil && c.branchArg)()
	// As an if's: a branch's generic call that can't be of want's class
	// is inferred from the join of the branches, completed without want
	// (see contradictingBranch).
	branchWant := func(b *syntax.Block) types.Type { return want }
	clWant := want
	if valueUsed && sink == nil && slices.ContainsFunc(x.Branches, func(b *syntax.WhenBranch) bool { return c.contradictingBranch(b.Body, want) }) {
		orig := want
		branchWant = func(b *syntax.Block) types.Type {
			if c.contradictingBranch(b, orig) {
				return types.InvalidType
			}
			return orig
		}
		want = types.InvalidType
	}
	// A when without a subject or an else used as a value is never
	// exhaustive: K2 types it by its branches, which then mismatch an
	// expected type as a whole, val u: Unit = when { c -> 42 } (see
	// NO_ELSE_IN_WHEN below).
	elselessValue := valueUsed && !x.Soft && sink == nil && x.Subject == nil && !c.unitReturned(x, want) &&
		!slices.ContainsFunc(x.Branches, func(b *syntax.WhenBranch) bool { return b.Else })
	if elselessValue {
		branchWant = func(*syntax.Block) types.Type { return types.InvalidType }
		want = types.InvalidType
	}
	var pending []pendingBranch
	softFail := false
	// As after an if, the vars the branches assign have the join of their
	// types: merged in the enclosing scope, after the pop below.
	vars := c.watchedVars(x)
	var exits []*branchExit
	defer func() { c.merge(vars, exits) }()
	var st types.Type
	// subj is the stable value that conditions on the subject smart cast:
	// the subject's variable, a variable or a stable property.
	var subj narrow
	hasSubj := false
	// unstableSubj is set for a subject that is a property that isn't
	// stable (see shadowKeyOf), which the smart casts made outside the
	// when don't make non-null or null: see whenNullType.
	unstableSubj := false
	subjType := func() types.Type { return c.scope.narrowedMember(subj.recv, subj.sym, subj.t) }
	// afterNull is what the code after the when learns if its null
	// branch jumps: the subject isn't null, as t after
	// when (t?.tier) { A -> 1; null -> return }.
	var afterNull []narrow
	defer func() { c.scope.narrows = append(c.scope.narrows, afterNull...) }()
	c.push() // the subject variable's scope
	defer c.pop()
	if x.Subject != nil {
		st, subj, hasSubj, unstableSubj = c.whenSubject(x)
	}
	hasElse := false
	var cov coverage
	result := types.NothingType
	seed := true // result is no branch's yet
	allJump := true
	unused := types.NothingType     // the join of the branches, whose value isn't used: see unusedJoin
	var later []narrow              // what the failed conditions of the branches so far imply
	nullFirst := true               // no branch so far matches null
	funcBranch := types.InvalidType // see lambdaBranchWant
	var bts []types.Type            // the branches' types
	var bodies []*syntax.Block      // and their bodies, as far as bts
	anyJump := false                // a branch that isn't pending jumps
	var deep []deferredBranch       // the branches checked after the others (see clDeep)
	// join adds the type of a branch, bt, to the when's result. It
	// reports false if the branches' types are incompatible.
	join := func(body *syntax.Block, bt types.Type) bool {
		if !valueUsed {
			unused = c.unusedJoin(unused, body)
		}
		if valueUsed && !softFail {
			if x.Soft {
				if t, ok := c.join(result, bt); ok {
					result = t
				} else {
					softFail = true // a statement, unless exhaustive
				}
				return true
			}
			if seed && bt.K == types.Invalid {
				// Not Nothing, which joinBranch would leave the error type
				// for: an error type is the first branch's.
				result, seed = bt, false
				return true
			}
			seed = false
			t, ok := c.joinBranches(result, bt, want, x.P)
			if !ok {
				c.errorf(body.P, "", "type mismatch: 'when' branches have incompatible types %s and %s", result, bt)
				return false
			}
			result = t
		}
		return true
	}
	for i, br := range x.Branches {
		if br.Else && br.Guard == nil { // else if guard -> can be anywhere
			if i != len(x.Branches)-1 {
				c.errorf(br.P, "ELSE_MISPLACED_IN_WHEN", "'else' must be the last branch")
			}
			hasElse = true
		}
		c.push()
		c.scope.narrows = append([]narrow(nil), later...)
		var whenTrue []narrow
		single := len(br.Conds) == 1
		// A guarded branch can fail when its conditions hold: they cover
		// nothing, and later branches learn nothing from them.
		saved := cov
		if br.Guard != nil {
			cov = coverage{}
		}
		laterLen := len(later)
		nonNulls := 0
		for j := range br.Conds {
			cond := &br.Conds[j]
			if cond.Confusing {
				// a && b of a subject that isn't a Boolean is meant as a
				// guard, as K2 sees it: a if b.
				if b := st.Flex().NonNull(); hasSubj && b.K != types.Invalid && b != types.BoolType {
					c.errorf(cond.X.Pos(), "WRONG_CONDITION_SUGGEST_GUARD", "use a guard (if) in place of '&&' in a 'when' with a subject")
				} else {
					c.errorf(syntax.StartPos(cond.X), "CONFUSING_BRANCH_CONDITION_ERROR", syntax.ConfusingCondMsg)
				}
			}
			switch {
			case cond.Is || cond.NotIs:
				if x.Subject == nil {
					c.errorf(cond.P, "EXPECTED_CONDITION", "'is' conditions need a 'when' subject")
					c.resolveType(cond.Type) // as K2, an unresolved type is reported too
					continue
				}
				// As the branches before smart cast it: is T of a T?
				// after null -> checks for null only, as in K2.
				var known []types.Type
				if nt := subjType(); hasSubj && nt.K != types.Invalid {
					known = []types.Type{nt}
				}
				cond.Target = c.checkTarget(cond.Type, st, known, true)
				c.whenIsCheck(x, cond, st)
				if cond.Is && cond.Target.K == types.Class {
					cov.classes = append(cov.classes, cond.Target.C)
				}
				switch {
				case cond.Is && cond.Target.K != types.Invalid:
					cov.types = append(cov.types, cond.Target)
				case cond.NotIs && cond.Target.K == types.Class && !cond.Target.N:
					cov.not = append(cov.not, cond.Target.C)
				}
				if hasSubj && cond.Is {
					// What the subject is in the branches after one it
					// isn't: null after is Any.
					if t, ok := c.notIsNarrowed(subjType(), st, cond.Target); ok {
						n := narrow{recv: subj.recv, sym: subj.sym, t: t}
						later = append(later, n)
						if t.K != types.Null && t.K != types.Nothing {
							later = append(later, c.impliedBy(n)...)
						}
					}
				}
				if hasSubj && single && cond.Target.K != types.Invalid {
					n := narrow{recv: subj.recv, sym: subj.sym, t: c.isNarrowed(subjType(), cond.Target)}
					if cond.Is {
						// And what it implies, as an if does: x.data of
						// val y = x.data, when (y) { is String -> }.
						whenTrue = append(append(whenTrue, n), c.impliedBy(n)...)
						if !types.MayBeNull(cond.Target) {
							// Nor are the receivers of its safe calls null,
							// also of a subject that isn't stable: e of
							// when (e?.kind) { is K -> }.
							whenTrue = append(whenTrue, c.safeReceivers(x.Subject)...)
						}
					} else {
						later = append(append(later, n), c.impliedBy(n)...)
					}
				}
			case cond.In || cond.NotIn:
				if x.Subject == nil {
					c.errorf(cond.X.Pos(), "EXPECTED_CONDITION", "'in' conditions need a 'when' subject")
					c.value(cond.X, noWant)
					break
				}
				// The subject as the branches before smart cast it: not
				// null after null ->, in when (d) { null -> 0; in r -> 1 }.
				st := st
				if nt := subjType(); hasSubj && nt.K != types.Invalid {
					st = nt
				}
				r, ok := cond.X.(*syntax.Binary)
				var rt types.Type
				if ok && isRangeOp(r.Op) && r.Op != syntax.STEP {
					if rt = c.rangeExpr(cond.X); rt.K != types.Range && rt.K != types.Invalid {
						cond.X = checked(cond.X, rt) // a range of another type
						ok = false
					} else if c.nullableIn(st, rt) {
						cond.X, ok = c.rangeAsValue(r), false
					}
				}
				if ok && r.Op == syntax.STEP && c.u.ext.kotlin {
					// A progression of the standard library's, a value,
					// as for in 9 downTo 0 step 3 ->.
					ok = false
				}
				if !ok || !isRangeOp(r.Op) {
					// X.contains(subject)
					id := &syntax.Ident{Name: x.SubjSym.Name, Sym: x.SubjSym}
					id.P, id.T = cond.X.Pos(), st
					m := &syntax.Member{X: cond.X, Name: "contains"}
					m.P = cond.X.Pos()
					call := &syntax.Call{Fun: m, Args: []syntax.Expr{checked(id, st)}, Operator: true}
					call.P = cond.X.Pos()
					cond.Call = call
					if t := c.expr(call, types.BoolType); t.K != types.Invalid && t.Flex() != types.BoolType {
						c.errorf(cond.X.Pos(), "CONDITION_TYPE_MISMATCH", "'contains' must return Boolean, not %s", t)
					}
					break
				} else if r.Op == syntax.STEP {
					c.errorf(cond.X.Pos(), "", "'in' is only supported with ranges written in place, without 'step'")
					rt = c.rangeExpr(cond.X)
				}
				if e := rt.RangeElem(); st.IsIntersection() && slices.Contains(st.Param().Bounds, e) {
					// A T smart cast to Char, a Char & T, as a Char.
					st = e
				}
				if w := rt.RangeElem(); !(isIntOrLong(st) && isIntOrLong(w)) {
					// At the condition, in 1..10, which takes the subject
					// as its argument.
					if t := st.Flex(); t != w && t.K != types.Invalid && w.K != types.Invalid {
						c.errorf(cond.P, "ARGUMENT_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", t, w)
					}
				}
			case x.Subject != nil:
				cw := st
				litArg := c.clArgOfCall(cond.X)
				if c.clArg(cond.X) != nil || litArg {
					// A collection literal compared is listOf's, as with
					// ==, and so is a call that takes one, id([]).
					cw = noWant
				}
				n := len(c.errs)
				ct := c.csrCompared(cond.X, cw)
				if litArg && slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Name == "CANNOT_INFER_PARAMETER_TYPE" }) {
					// id([]): K2 reports the literal that infers nothing,
					// not the call, and the call as a condition that
					// isn't a Boolean.
					c.errs = append(c.errs[:n], slices.DeleteFunc(c.errs[n:], func(e *syntax.Error) bool {
						return e.Name == "CANNOT_INFER_PARAMETER_TYPE" && e.Pos == cond.X.Pos()
					})...)
					c.errorf(syntax.StartPos(cond.X), "CONDITION_TYPE_MISMATCH", "type mismatch: inferred type is %s but Boolean was expected", ct)
				}
				c.csrAmbiguity(cond.X, st)
				cond.OpType = types.InvalidType
				if nt := subjType(); hasSubj && floatOf(st).K == types.Invalid && floatOf(ct).K != types.Invalid && (nt.K == types.Double || nt.K == types.Float) {
					// The subject smart cast to a number by the branches
					// before: when (y) { !is Double -> ...; 0.0 -> ... }
					// compares Doubles as IEEE 754 says, a Float and a
					// Double as Doubles.
					cond.SubjType = nt
					if nt != floatOf(ct) && !types.MayBeNull(ct) {
						cond.OpType = types.DoubleType
					} else if nt == floatOf(ct) {
						cond.OpType = c.equality(cond.X.Pos(), syntax.EQ, nt, ct)
					} else {
						cond.SubjType = types.Type{}
					}
				}
				if cond.OpType.K == types.Invalid {
					n := len(c.errs)
					cond.OpType = c.equality(cond.X.Pos(), syntax.EQ, st, ct)
					incompatibleCond(c.errs[n:])
					if cond.OpType.K != types.Invalid && len(c.errs) == n && c.strictEqualsOn() {
						// subject == condition, by the equality bounds.
						c.boundWarnings(syntax.StartPos(cond.X), st, ct, st, ct)
					}
					if dt, ok := declaredOf(x.Subject); ok && cond.OpType.K == types.Invalid {
						// A smart-cast subject, compared with a value its
						// declared type may be equal to: as kotlinc, only
						// a warning (see whenEnumWarnings).
						m := len(c.errs)
						if t := c.equality(cond.X.Pos(), syntax.EQ, dt, ct); t.K != types.Invalid {
							c.errs, cond.OpType = c.errs[:n], t
						} else {
							c.errs = c.errs[:m]
						}
					}
				}
				cov.add(cond.X)
				if single && x.SubjVar == "" {
					// when (true) { c -> }, when (c) { true -> }: c's.
					eq := &syntax.Binary{Op: syntax.EQ, X: x.Subject, Y: cond.X}
					if t, f, ok := c.boolEquality(eq); ok {
						whenTrue, later = append(whenTrue, t...), append(later, f...)
					}
					// As subject == y: of a final class without its own
					// equals, y is of its type (see identNarrows).
					whenTrue = append(whenTrue, c.identNarrows(eq)...)
				}
				// Since Kotlin 2.5 (ProhibitNotNullSmartCastsBasedOnFlexibleComponentsInEqualities)
				// a value of a platform type doesn't count: when
				// (r?.action) { File.separator -> } smart casts neither
				// r nor its action to non-null, though identNarrows
				// gives the subject the platform type.
				if nonNull(ct) {
					nonNulls++
				}
				if nonNulls == len(br.Conds) {
					// Equal to a value that isn't null, or to one of
					// several: neither the subject nor the receivers of
					// its safe calls are.
					if hasSubj && types.MayBeNull(subjType()) {
						n := narrow{recv: subj.recv, sym: subj.sym, t: subjType().NonNull()}
						whenTrue = append(append(whenTrue, n), c.impliedBy(n)...)
					}
					whenTrue = append(whenTrue, c.safeReceivers(x.Subject)...)
				}
				if _, ok := cond.X.(*syntax.NullLit); ok {
					if hasSubj && st.K != types.Null && !definitelyNonNull(st) {
						// The branches before left it null alone, or
						// ruled null out.
						nt := subjType()
						if unstableSubj {
							nt = whenNullType(later, subj, st)
						}
						if nt.K == types.Null || definitelyNonNull(nt) {
							if c.nullConds == nil {
								c.nullConds = map[*syntax.WhenCond]bool{}
							}
							c.nullConds[cond] = nt.K == types.Null
						}
					}
					// Later branches see a non-null subject, and this one
					// a null one, of type Nothing?.
					if hasSubj && types.MayBeNull(subjType()) {
						n := narrow{recv: subj.recv, sym: subj.sym, t: subjType().NonNull()}
						later = append(append(later, n), c.impliedBy(n)...)
						if single {
							whenTrue = append(whenTrue, narrow{recv: subj.recv, sym: subj.sym, t: types.NullType})
						}
					}
				}
			default:
				c.value(cond.X, types.BoolType)
				c.wantBool(cond.X)
				if single {
					t, f := c.narrowing(cond.X)
					whenTrue = append(whenTrue, t...)
					later = append(later, f...)
				}
			}
		}
		if hasSubj && !single {
			// is A, is B -> the common supertype of A and B, and, of a
			// sealed type, none of its other subclasses: a when over it
			// in the branch needs only is A and is B.
			n := narrow{recv: subj.recv, sym: subj.sym, t: subjType(), onlyNot: true}
			if t, ok := c.joinIs(br.Conds); ok && !c.subtype(subjType(), t) && c.subtype(t, subjType()) {
				n.t, n.onlyNot = c.isNarrowed(subjType(), t), false
			} else if t, ok := c.joinIsNarrowed(subjType(), br.Conds); ok {
				n.t, n.onlyNot = t, false
			}
			if others := c.sealedOthers(subjType(), br.Conds); others != nil {
				n.not = &coverage{null: true, classes: others}
			}
			if !n.onlyNot || n.not != nil {
				whenTrue = append(whenTrue, n)
			}
		}
		if br.Guard != nil {
			cov = saved
			// The branch isn't taken where its condition fails or its
			// guard does: later branches learn what both say, as K2's
			// smart casts after it. A guard that can't fail leaves the
			// condition's: x is an Int after !is Int if x !== null, for
			// an x that isn't null.
			condFalse := slices.Clone(later[laterLen:])
			later = later[:laterLen]
			switch {
			case x.Subject == nil:
				c.errorf(br.Guard.Pos(), "WHEN_GUARD_WITHOUT_SUBJECT", "guard conditions are only allowed in 'when' with a subject")
			case len(br.Conds) > 1:
				c.errorf(br.Guard.Pos(), "COMMA_IN_WHEN_CONDITION_WITH_WHEN_GUARD", "a guard condition is not allowed after several conditions separated by commas")
			}
			condTrue := whenTrue
			c.push()
			c.scope.narrows = append(c.scope.narrows, whenTrue...)
			c.value(br.Guard, types.BoolType)
			c.wantBool(br.Guard)
			t, f := c.narrowing(br.Guard)
			c.pop()
			if x.Subject != nil && single && len(condFalse) > 0 {
				if neverFalse(br.Guard) {
					later = append(later, condFalse...)
				} else {
					later = append(later, c.eitherNarrows(condFalse, condTrue, f)...)
				}
			}
			whenTrue = append(whenTrue, t...)
		}
		if clWant.K == types.Invalid && sink == nil && c.clDeep(br.Body) {
			// A collection literal, or an if or a when of them, takes
			// its class from the other branches, as in ifExpr: it is
			// checked after them.
			deep = append(deep, deferredBranch{at: len(bts), exit: len(exits), narrows: append(slices.Clone(c.scope.narrows), whenTrue...)})
			exits = append(exits, nil)
			bts = append(bts, types.NothingType)
			bodies = append(bodies, br.Body)
			c.pop()
			allJump = false
			if x.Subject != nil && nullFirst && !br.Else {
				_, null := br.Conds[0].X.(*syntax.NullLit)
				nullFirst = !(single && null && br.Guard == nil) && !matchesNull(br.Conds)
			}
			continue
		}
		c.push()
		c.scope.narrows = whenTrue
		exits = append(exits, c.watchExit(vars))
		npending := len(pending)
		done := c.csrBranch(br.Body, valueUsed, bts...)
		bt := c.ifBranch(br.Body, lambdaBranchWant(br.Body, funcBranch, branchWant(br.Body), valueUsed), valueUsed, sink == nil, &pending)
		done()
		funcBranch = firstFuncBranch(funcBranch, bt)
		bts = append(bts, bt)
		bodies = append(bodies, br.Body)
		c.pop()
		c.pop()
		// A branch whose check is pending, as 2 of null -> 2, has type
		// Nothing until then, but doesn't jump.
		jumped := bt.K == types.Nothing && len(pending) == npending
		anyJump = anyJump || jumped
		if !jumped {
			allJump = false
		}
		if x.Subject != nil && nullFirst && !br.Else {
			if _, null := br.Conds[0].X.(*syntax.NullLit); single && null && br.Guard == nil {
				nullFirst = false
				if jumped {
					if hasSubj && types.MayBeNull(subjType()) {
						n := narrow{recv: subj.recv, sym: subj.sym, t: subjType().NonNull()}
						afterNull = append(append(afterNull, n), c.impliedBy(n)...)
					}
					afterNull = append(afterNull, c.safeReceivers(x.Subject)...)
				}
			} else {
				nullFirst = !matchesNull(br.Conds)
			}
		}
		if !join(br.Body, bt) {
			return types.InvalidType
		}
	}
	for _, d := range deep {
		// The deferred branches, by the types of the others and of the
		// ifs and whens this one is a branch of.
		var ts []types.Type
		for i, t := range bts {
			if !slices.ContainsFunc(deep, func(e deferredBranch) bool { return e.at == i }) {
				ts = append(ts, pendingType(pending, bodies[i], t))
			}
		}
		ts = append(ts, outer...)
		body := bodies[d.at]
		c.push()
		c.scope.narrows = d.narrows
		exits[d.exit] = c.watchExit(vars)
		c.clBranchFor(body, ts)
		bt := c.ifBranch(body, lambdaBranchWant(body, funcBranch, branchWant(body), valueUsed), valueUsed, true, &pending)
		c.clOuter = nil
		c.pop()
		bts[d.at] = bt
		if !join(body, bt) {
			return types.InvalidType
		}
	}
	if len(c.pclaRuns) > 0 && (valueUsed || c.pclaLambdaTail(x)) {
		bodies := make([]*syntax.Block, len(x.Branches))
		for i, br := range x.Branches {
			bodies[i] = br.Body
		}
		c.pclaFailedBranches(x.P, bodies...)
	}
	if hasSubj && x.SubjVar == "" {
		// Nor values the subject is known not to be: E.A after
		// if (e == E.A) return.
		base := subj.sym
		if subj.recv != nil {
			base = subj.recv
		}
		if not := c.scope.excluded(subj.recv, subj.sym); not != nil && (base == nil || c.varUntouched(base)) {
			cov.merge(not)
		}
		// Or that a value it holds the value of is (see alias): those
		// of x in if (x == E.A) return; val y = x; when (y), as in K2.
		if base != nil && c.varUntouched(base) {
			for _, p := range c.sameAs[flowKey{subj.recv, subj.sym}] {
				pb := p.sym
				if p.recv != nil {
					pb = p.recv
				}
				if not := c.scope.excluded(p.recv, p.sym); not != nil && c.varUntouched(pb) {
					cov.merge(not)
				}
			}
		}
	}
	covered := x.Subject != nil && c.covers(st, &cov)
	exhaustive := hasElse || covered
	// The subject or the first condition, which is always evaluated,
	// jumps: when (x) { return "" if g -> {} } returns, as in kotlinc.
	jumps := x.Subject != nil && x.Subject.Type().K == types.Nothing
	if len(x.Branches) > 0 && len(x.Branches[0].Conds) > 0 {
		if cx := x.Branches[0].Conds[0].X; cx != nil && cx.Type().K == types.Nothing {
			jumps = true
		}
	}
	if !exhaustive {
		if valueUsed && !x.Soft {
			c.markElseless(x)
		}
		exits = append(exits, c.startExit(vars, later)) // no branch matched
	}
	if x.Soft && (!exhaustive || softFail) {
		// The last statement of a lambda, which then returns Unit. Its
		// branches were checked as values.
		x.Soft = false
		valueUsed = false
		c.completeBranches(pending, result, want, true, anyJump)
		pending = nil
	}
	if c.recorder() != nil {
		c.recorder().When(x, covered, valueUsed)
	}
	if c.coveredWhens == nil {
		c.coveredWhens = map[*syntax.When]bool{}
	}
	c.coveredWhens[x] = covered
	c.noteRedundantElse(x, st, &cov, hasElse, covered)
	if !exhaustive {
		// As of Kotlin 1.7, a when statement over a Boolean, an enum or a
		// sealed class must be exhaustive too.
		if valueUsed || x.Subject != nil && enumerable(st) {
			c.errorf(x.P, "NO_ELSE_IN_WHEN", "'when' expression must be exhaustive, add necessary 'else' branch")
			if len(x.Branches) == 0 {
				return types.UnitType // as kotlinc types it, which mismatches
			}
			if elselessValue && valueUsed {
				if t := c.completeBranches(pending, result, noWant, true, anyJump); t.K != types.Invalid && t.K != types.Nothing {
					return t
				}
			}
			return types.InvalidType
		}
		c.completeBranches(pending, types.NothingType, noWant, false, false)
		if jumps {
			return types.NothingType
		}
		return types.UnitType
	}
	if !hasElse {
		// Exhaustive without else: see setNoMatch.
		c.setNoMatch(x)
	}
	if !valueUsed {
		bodies := make([]*syntax.Block, len(x.Branches))
		for i, br := range x.Branches {
			bodies[i] = br.Body
		}
		c.selectBound(pending, bodies...)
		inters := c.statementInters(pending, bodies...)
		c.completeBranches(pending, unused, noWant, false, anyJump)
		inters()
		c.noteBranchJoin(x, c.statementJoin(bodies...))
		if !allJump {
			allJump = true
			for i, br := range x.Branches {
				allJump = allJump && inferredJump(bts[i], br.Body).K == types.Nothing
			}
		}
		if allJump || jumps {
			return types.NothingType
		}
		return types.UnitType
	}
	if len(x.Branches) == 0 {
		return types.UnitType // when (n) {} of an n: Nothing, as kotlinc types it
	}
	if sink != nil {
		return c.sinkBranches(sink, pending, result)
	}
	result = c.completeBranches(pending, result, want, true, anyJump)
	if want.K == types.Invalid {
		c.noteBranchJoin(x, result)
		bodies := make([]*syntax.Block, len(x.Branches))
		for i, br := range x.Branches {
			bodies[i] = br.Body
		}
		c.refLambdaBranches(pending, bodies...)
	}
	return result
}

// whenSubject checks the subject of when (x) or when (val y = x) and
// declares its variable. It returns the subject's type, the stable value
// whose smart casts the conditions make, whether there is one, and
// whether it is a property that isn't stable (see shadowKeyOf).
func (c *Checker) whenSubject(x *syntax.When) (st types.Type, subj narrow, hasSubj, unstableSubj bool) {
	if x.SubjVar != "" {
		if x.SubjType != nil {
			declared := c.resolveType(x.SubjType)
			c.assignable(c.value(x.Subject, declared), declared, x.Subject.Pos(), "INITIALIZER_TYPE_MISMATCH")
			st = declared
		} else {
			st = c.value(c.standalone(x.Subject), noWant)
		}
		// when (val y: Any), recovered: as kotlinc, y has no value.
		x.SubjSym = &types.VarSym{Name: x.SubjVar, Type: st, Kind: types.Local, Deferred: syntax.IsInvalid(x.Subject)}
		if x.SubjSym.Deferred {
			c.deferred++
		}
		c.scope.declare(x.SubjSym)
		c.bindValue(x.SubjSym, x.Subject, x.SubjType != nil)
		subj, hasSubj = narrow{sym: x.SubjSym, t: st}, true
	} else {
		st = c.value(c.standalone(x.Subject), noWant)
		x.SubjSym = &types.VarSym{Name: "<subject>", Type: st, Kind: types.Local}
		subj, hasSubj = c.narrowKeyOf(x.Subject)
		if sk, ok := c.shadowKeyOf(x.Subject); !hasSubj && ok {
			// A property that isn't stable, whose smart casts only
			// report its reads (see shadowKeyOf): ctx.doJob(2) in
			// when (ctx) { is CtxImpl -> } of an open val ctx.
			subj, hasSubj, unstableSubj = sk, true, true
		}
		if !hasSubj {
			// Not a stable value, but the subject's own value, which the
			// conditions test, is: not null after null -> in
			// when (getDateOrNull()) { null -> 0; in a..b -> 1 }.
			subj, hasSubj = narrow{sym: x.SubjSym, t: st}, true
		}
	}
	return st, subj, hasSubj, unstableSubj
}

// setNoMatch sets what an exhaustive when without else throws if no
// branch matches: falling through the branches can't happen, but the JVM
// needs code there.
func (c *Checker) setNoMatch(x *syntax.When) {
	x.NoMatch = "java/lang/IllegalStateException"
	if c.u.ext.kotlin {
		x.NoMatch = "kotlin/NoWhenBranchMatchedException"
		// Kotlin 2.5 (NoWhenBranchMatchedExceptionWithMessage)
		// passes the subject to the standard library's function,
		// which names it in the message, from API version 2.5.
		if x.Subject != nil && !c.newerThanAPI("2.5") {
			x.NoMatch = noWhenBranchThrower
		}
	}
}

// joinIs returns the common supertype of the types of a when branch's
// conditions if they are all is T.
func (c *Checker) joinIs(conds []syntax.WhenCond) (types.Type, bool) {
	var t types.Type
	for i, cond := range conds {
		if !cond.Is || cond.Target.K != types.Class {
			return types.InvalidType, false
		}
		if i == 0 {
			t = cond.Target
			continue
		}
		j, ok := c.join(t, cond.Target)
		// Not to a supertype the code can't see, as x is A || x is B
		// (see eitherNarrows).
		if !ok || j.K != types.Class || c.invisibleSmartCast(j) {
			return types.InvalidType, false
		}
		t = j
	}
	return t, true
}

// sealedOthers returns, for a subject of sealed type t and when branch
// conditions that are all is checks, the subclasses of t's class that none
// of the checks' classes is or is in: the classes the subject isn't when
// one of the checks holds. It returns nil for other subjects or
// conditions.
func (c *Checker) sealedOthers(t types.Type, conds []syntax.WhenCond) []*types.ClassSym {
	t = t.Flex().NonNull()
	if t.K != types.Class || !t.C.Sealed {
		return nil
	}
	var targets []*types.ClassSym
	for _, cond := range conds {
		if !cond.Is || cond.Target.K != types.Class {
			return nil
		}
		targets = append(targets, cond.Target.C)
	}
	var out []*types.ClassSym
	var walk func(cls *types.ClassSym)
	walk = func(cls *types.ClassSym) {
		for _, s := range cls.Subclasses {
			switch {
			case slices.ContainsFunc(targets, func(k *types.ClassSym) bool { return s.IsSubclassOf(k) }):
			case s.Sealed:
				walk(s)
			case !slices.ContainsFunc(targets, func(k *types.ClassSym) bool { return k.IsSubclassOf(s) }):
				out = append(out, s)
			}
		}
	}
	walk(t.C)
	if out == nil {
		out = []*types.ClassSym{}
	}
	return out
}

// matchesNull reports whether a when branch's conditions on the subject
// may match null: those other than values that aren't null and is T for
// a T that isn't nullable.
func matchesNull(conds []syntax.WhenCond) bool {
	for _, cond := range conds {
		switch {
		case cond.NotIs:
			return true
		case cond.Is:
			if types.MayBeNull(cond.Target) {
				return true
			}
		case cond.In || cond.NotIn:
			return true
		default:
			if !nonNull(cond.X.Type()) {
				return true
			}
		}
	}
	return false
}

func (c *Checker) jump(x *syntax.Jump) {
	switch x.Kind {
	case syntax.RETURN:
		if x.Label != "" && c.labeledReturn(x) {
			return
		}
		switch {
		case c.fn == nil && c.fileAnnot:
			// In a file annotation's argument, which K2 resolves with
			// no declaration around it: only not a constant
			// (annotationWithReturn.kt).
			if x.X != nil {
				c.value(x.X, noWant)
			}
		case c.fn == nil:
			c.errorf(x.P, "RETURN_NOT_ALLOWED", "'return' is not allowed here")
			c.notAllowedReturn(x)
		case !c.leave(c.base, x):
			c.leftReturnValue(x)
		case !c.retAllowed && c.exprBodyReturn(x):
		case !c.retAllowed:
			c.errorf(x.P, "RETURN_IN_FUNCTION_WITH_EXPRESSION_BODY_AND_IMPLICIT_TYPE", "'return' needs an explicit return type on '%s'", c.fn.Name)
		case x.X != nil:
			c.assignableExpr(c.checkedValue(x.X, "RETURN_TYPE_MISMATCH", func() types.Type { return c.returnValue(x.X, c.retType) }), c.retType, x.X, syntax.StartPos(x.X), "RETURN_TYPE_MISMATCH")
		case c.retType.K != types.Unit && c.retType.K != types.Invalid:
			c.errorf(x.P, "RETURN_TYPE_MISMATCH", "this function must return a value of type %s", c.retType)
		}
	case syntax.THROW:
		c.throw(x)
	case syntax.BREAK, syntax.CONTINUE:
		if len(c.loops) == 0 {
			if c.loopsOutside {
				c.errorf(x.P, "BREAK_OR_CONTINUE_JUMPS_ACROSS_FUNCTION_BOUNDARY", "'%s' crosses a function boundary", x.Kind)
			} else {
				c.errorf(x.P, "BREAK_OR_CONTINUE_OUTSIDE_A_LOOP", "'%s' is not allowed outside a loop", x.Kind)
			}
			return
		}
		loop := c.loops[len(c.loops)-1]
		if x.Label != "" {
			i := len(c.loops) - 1
			for i >= 0 && c.loops[i].label != x.Label {
				i--
			}
			if i < 0 {
				c.errorf(x.P, "NOT_A_LOOP_LABEL", "unresolved label: %s", x.Label)
				return
			}
			loop = c.loops[i]
		}
		if !c.leave(loop.lambdas, x) {
			return
		}
		x.Loop = loop.node
		c.loopJump(slices.Index(c.loops, loop), x.Kind == syntax.BREAK)
		if x.Kind == syntax.BREAK {
			loop.hasBreak = true
		} else {
			loop.hasContinue = true
		}
	}
}

// leftReturnValue checks the value of x, a return from c.fn out of a
// lambda it can't leave, against the function's type all the same, as
// kotlinc does: return 2 in a lambda of fun f(): String.
func (c *Checker) leftReturnValue(x *syntax.Jump) {
	switch {
	case !c.fn.Resolved && x.Target != nil && x.Target.Sym == c.fn && c.notAllowedReturn(x):
		// Its type is inferred from its body: the value is checked
		// against it once it is.
	case !c.fn.Resolved:
		// Its type is inferred from its body: return needs it declared.
		if x.X != nil {
			c.value(x.X, noWant)
		}
	case x.X != nil:
		c.assignableExpr(c.checkedValue(x.X, "RETURN_TYPE_MISMATCH", func() types.Type { return c.returnValue(x.X, c.retType) }), c.retType, x.X, syntax.StartPos(x.X), "RETURN_TYPE_MISMATCH")
	case c.retType.K != types.Unit && c.retType.K != types.Invalid:
		c.errorf(x.P, "RETURN_TYPE_MISMATCH", "this function must return a value of type %s", c.retType)
	}
}
