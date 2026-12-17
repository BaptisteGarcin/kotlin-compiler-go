package check

import (
	"fmt"
	"maps"
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// dropContracts removes the contract { } calls that start the bodies of
// the checkers' functions, as kotlinc compiles them to nothing: the
// effects they describe, as callsInPlace(block), aren't uses of block,
// which an inline function may only invoke for its lambda to be
// inlined. The files must import kotlin.contracts.contract, or call it
// by its full name. It reports the contracts that don't describe
// effects kotlinc can read.
func dropContracts(checkers []*Checker) {
	for _, c := range checkers {
		f := c.file
		imported := importsContract(f)
		var decls func(ds []syntax.Decl, cls *syntax.ClassDecl)
		decls = func(ds []syntax.Decl, cls *syntax.ClassDecl) {
			for _, d := range ds {
				switch d := d.(type) {
				case *syntax.FunDecl:
					o := contractOwner{fn: d, name: d.Name, recv: d.Recv != nil, params: d.Params, contexts: d.Contexts, tparams: typeParamNames(d.TypeParams)}
					if cls != nil {
						o.class, o.outer = cls.Name, classTypeParamNames(cls)
					}
					o.notAllowed = contractNotAllowed(&d.Modifiers, cls)
					if d.Modifiers.Operator && forbiddenOperators[d.Name] {
						o.notAllowed = "contracts are not allowed for operator " + d.Name
					}
					d.Once, d.InPlace, d.AtLeastOnce, d.Implies, d.Calls, d.ContractConds = c.dropContract(d.Body, imported, o)
					c.misplacedContracts(d.Body, d.ExprBody, imported)
				case *syntax.PropDecl:
					o := contractOwner{name: d.Name, recv: d.Recv != nil, contexts: d.Contexts, outer: typeParamNames(d.TypeParams)}
					if cls != nil {
						o.class, o.outer = cls.Name, append(o.outer, classTypeParamNames(cls)...)
					}
					o.notAllowed = contractNotAllowed(&d.Modifiers, cls)
					c.contractsIn(d.Init, imported, false)
					for _, acc := range []*syntax.FunDecl{d.Getter, d.Setter} {
						if acc == nil {
							continue
						}
						ao := o
						ao.fn, ao.params, ao.accessor = acc, acc.Params, d
						acc.Once, acc.InPlace, acc.AtLeastOnce, acc.Implies, acc.Calls, acc.ContractConds = c.dropContract(acc.Body, imported, ao)
						c.misplacedContracts(acc.Body, acc.ExprBody, imported)
					}
				case *syntax.ClassDecl:
					decls(d.Members, d)
				}
			}
		}
		decls(f.Decls, nil)
	}
}

// misplacedContracts reports the contract { } calls left in a function's
// body, or its expression body, once dropContract took the one that may
// start it (CONTRACT_NOT_ALLOWED): one that isn't the body's first
// statement, an expression body, and any in a local function or a member
// of a local class or object.
func (c *Checker) misplacedContracts(body *syntax.Block, exprBody syntax.Expr, imported bool) {
	if call, ok := exprBody.(*syntax.Call); ok && c.contractCall(call, imported) {
		c.errorf(call.Fun.Pos(), "CONTRACT_NOT_ALLOWED", "contracts are only allowed in function body blocks")
		exprBody = nil
		for _, a := range call.Args {
			c.contractsIn(a, imported, false)
		}
	}
	c.contractsIn(body, imported, false)
	c.contractsIn(exprBody, imported, false)
}

// contractsIn reports the contract { } calls in code n, in a local
// declaration if local.
func (c *Checker) contractsIn(n any, imported, local bool) {
	members := func(d *syntax.ClassDecl) {
		for _, m := range d.Members {
			switch m := m.(type) {
			case *syntax.FunDecl:
				c.contractsIn(m.Body, imported, true)
				c.contractsIn(m.ExprBody, imported, true)
			case *syntax.PropDecl:
				for _, acc := range []*syntax.FunDecl{m.Getter, m.Setter} {
					if acc != nil {
						c.contractsIn(acc.Body, imported, true)
						c.contractsIn(acc.ExprBody, imported, true)
					}
				}
			}
		}
	}
	var anon map[*syntax.Call]bool
	syntax.Inspect(n, func(x any) bool {
		switch x := x.(type) {
		case *syntax.Lambda:
			// fun(x: T) { contract { … } }: of an anonymous function.
			if x.Anon && x.Body != nil && len(x.Body.Stmts) > 0 {
				var first any = x.Body.Stmts[0]
				if s, ok := first.(*syntax.ExprStmt); ok {
					first = s.X
				}
				if call, ok := first.(*syntax.Call); ok && c.contractCall(call, imported) {
					c.errorf(call.Fun.Pos(), "CONTRACT_NOT_ALLOWED", "contracts are not allowed for anonymous functions")
					if anon == nil {
						anon = map[*syntax.Call]bool{}
					}
					anon[call] = true
				}
			}
		case *syntax.LocalFun:
			c.contractsIn(x.Decl.Body, imported, true)
			c.contractsIn(x.Decl.ExprBody, imported, true)
			return false
		case *syntax.LocalClass:
			members(x.Decl)
			return false
		case *syntax.ObjectExpr:
			members(x.Decl)
		case *syntax.Call:
			if !anon[x] && c.contractCall(x, imported) {
				if local {
					c.errorf(x.Fun.Pos(), "CONTRACT_NOT_ALLOWED", "contracts are not allowed for local functions")
				} else {
					c.errorf(x.Fun.Pos(), "CONTRACT_NOT_ALLOWED", "contract should be the first statement")
				}
			}
		}
		return true
	})
}

// contractCall reports whether call is contract { }.
func (c *Checker) contractCall(call *syntax.Call, imported bool) bool {
	if len(call.Args) != 1 || !isContractFun(call.Fun, imported) {
		return false
	}
	l, ok := call.Args[0].(*syntax.Lambda)
	return ok && !l.Anon
}

func importsContract(f *syntax.File) bool {
	for _, imp := range f.Imports {
		if imp.Path == "kotlin.contracts.contract" && (imp.Alias == "" || imp.Alias == "contract") || imp.Star && imp.Path == "kotlin.contracts" {
			return true
		}
	}
	return false
}

// isContractFun says whether fun, called with a lambda that starts a
// body, is kotlin.contracts.contract.
func isContractFun(fun syntax.Expr, imported bool) bool {
	switch f := fun.(type) {
	case *syntax.Ident:
		return imported && f.Name == "contract"
	case *syntax.Member:
		return f.Name == "contract" && qualifiedName(f.X) == "kotlin.contracts"
	}
	return false
}

// qualifiedName returns a.b.c for the expression a.b.c of identifiers,
// or "".
func qualifiedName(x syntax.Expr) string {
	switch x := x.(type) {
	case *syntax.Ident:
		return x.Name
	case *syntax.Member:
		if q := qualifiedName(x.X); q != "" && !x.Safe {
			return q + "." + x.Name
		}
	}
	return ""
}

// contractBuilders are the functions of kotlin.contracts' ContractBuilder
// and its effects that a contract's lambda calls.
var contractBuilders = map[string]bool{"returns": true, "returnsNotNull": true, "callsInPlace": true, "holdsIn": true, "implies": true}

// contractBuilderCalls records the calls of contractBuilders in contract
// lambda l, taken out of body b, for optInErrors.
func (c *Checker) contractBuilderCalls(b *syntax.Block, l *syntax.Lambda) {
	syntax.Inspect(l.Body, func(n any) bool {
		x, ok := n.(*syntax.Call)
		if !ok {
			return true
		}
		switch f := x.Fun.(type) {
		case *syntax.Ident:
			if contractBuilders[f.Name] && f.Name != "implies" {
				c.addContractCall(b, f.P)
			}
		case *syntax.Member:
			// holdsIn called with a dot too, cond.holdsIn(block).
			if x.Infix && f.Name == "implies" || f.Name == "holdsIn" {
				c.addContractCall(b, f.P)
			}
			if f.Name == "holdsIn" || x.Infix && f.Name == "implies" && !isEffectCall(f.X) {
				// cond holdsIn block and cond implies returns() are
				// @ExperimentalExtendedContracts.
				if c.extContractCalls == nil {
					c.extContractCalls = map[*syntax.Block][]syntax.Pos{}
				}
				c.extContractCalls[b] = append(c.extContractCalls[b], f.P)
			}
		}
		return true
	})
}

// isEffectCall reports whether x is a call of returns or returnsNotNull.
func isEffectCall(x syntax.Expr) bool {
	call, ok := x.(*syntax.Call)
	if !ok {
		return false
	}
	id, ok := call.Fun.(*syntax.Ident)
	return ok && (id.Name == "returns" || id.Name == "returnsNotNull")
}

func (c *Checker) addContractCall(b *syntax.Block, p syntax.Pos) {
	if c.contractCalls == nil {
		c.contractCalls = map[*syntax.Block][]syntax.Pos{}
	}
	c.contractCalls[b] = append(c.contractCalls[b], p)
}

// dropContract removes a block's first statement if it is contract { },
// and returns the names of the parameters it says the function calls
// exactly once, callsInPlace(f, InvocationKind.EXACTLY_ONCE), and in
// place, callsInPlace(f, kind) of any kind, and its returns(value) implies (p != null) and (p is T) effects. imported says
// whether contract may be called by its simple name.
func (c *Checker) dropContract(b *syntax.Block, imported bool, o contractOwner) (once, inPlace, atLeast map[string]bool, implies []syntax.Implies, calls []syntax.CallsEffect, conds []syntax.Expr) {
	if b == nil || len(b.Stmts) == 0 {
		return nil, nil, nil, nil, nil, nil
	}
	var x syntax.Expr
	switch s := b.Stmts[0].(type) {
	case *syntax.ExprStmt:
		x = s.X
	case syntax.Expr:
		x = s
	}
	call, ok := x.(*syntax.Call)
	if !ok || len(call.Args) != 1 || !isContractFun(call.Fun, imported) {
		return nil, nil, nil, nil, nil, nil
	}
	l, ok := call.Args[0].(*syntax.Lambda)
	if !ok || l.Anon {
		if ok {
			// contract(fun ContractBuilder.() { … }): of an anonymous
			// function, which kotlinc reads no effects of.
			c.errorf(call.Fun.Pos(), "CONTRACT_NOT_ALLOWED", "contracts are not allowed for anonymous functions")
			c.errorf(call.P, "ERROR_IN_CONTRACT_DESCRIPTION", "error in contract description: the contract's argument must be a lambda")
		} else {
			c.errorf(call.Fun.Pos(), "CONTRACT_NOT_ALLOWED", "contract should be the first statement")
		}
		return nil, nil, nil, nil, nil, nil
	}
	var dropped map[syntax.Expr]bool
	if o.notAllowed != "" {
		// As kotlinc, which checks the description no further, but
		// reads the effects all the same.
		c.errorf(call.Fun.Pos(), "CONTRACT_NOT_ALLOWED", "%s", o.notAllowed)
	} else {
		dropped = c.contractDescription(b, call, l, o)
	}
	if c.file != nil && c.file.Annotated != nil {
		syntax.Inspect(l.Body, func(n any) bool {
			for _, a := range c.file.Annotated[n] {
				c.errorf(a.P, "ANNOTATION_IN_CONTRACT_ERROR", "annotations are prohibited inside contracts")
			}
			if x, ok := n.(syntax.Expr); ok && syntax.IsInvalid(x) {
				// Of nothing, which syntax errors leave out: kotlinc
				// resolves them, @unresolved (see allAnnotations).
				c.contractAnnots = append(c.contractAnnots, c.file.Annotated[n]...)
			}
			// As kotlinc, they suppress what they name all the same.
			if as, ok := c.file.Annotated[n]; ok {
				c.contractSuppress = annotationsRange(c.contractSuppress, as, nodePos(n), nodeEnd(n))
			}
			return true
		})
		for _, n := range []any{b.Stmts[0], x} {
			if as, ok := c.file.Annotated[n]; ok {
				c.contractSuppress = annotationsRange(c.contractSuppress, as, nodePos(n), nodeEnd(n))
			}
		}
	}
	b.Stmts = b.Stmts[1:]
	if c.contractAt == nil {
		c.contractAt = map[*syntax.Block]syntax.Pos{}
	}
	c.contractAt[b] = call.Fun.Pos()
	c.contractBuilderCalls(b, l)
	this := c
	syntax.Inspect(l.Body, func(n any) bool {
		c, ok := n.(*syntax.Call)
		if !ok {
			return true
		}
		if dropped[c] {
			return false
		}
		if m, ok := c.Fun.(*syntax.Member); ok && m.Name == "implies" && len(c.Args) == 1 {
			switch {
			case o.simpleEffect(m.X) && o.condition(c.Args[0]):
				conds = append(conds, c.Args[0])
			case o.condition(m.X) && o.simpleEffect(c.Args[0]):
				conds = append(conds, m.X)
			case o.simpleEffect(m.X) && builderNullCheck(c.Args[0]):
				// this != null: not a condition, but checked as one.
				conds = append(conds, c.Args[0])
			}
		}
		if ims, ok := contractImplies(c); ok {
			implies = append(implies, ims...)
			return false
		}
		if im, ok := condReturns(c); ok && o.fn != nil {
			o.fn.CondReturns = append(o.fn.CondReturns, im)
			return false
		}
		if h, ok := holdsIn(c); ok && o.fn != nil {
			o.fn.HoldsIn = append(o.fn.HoldsIn, h)
			return false
		}
		if len(c.Args) != 1 && len(c.Args) != 2 {
			return true
		}
		fn, ok1 := c.Fun.(*syntax.Ident)
		p, ok2 := c.Args[0].(*syntax.Ident)
		kind, ok3 := &syntax.Member{Name: "UNKNOWN"}, true
		if len(c.Args) == 2 {
			kind, ok3 = c.Args[1].(*syntax.Member)
		}
		if ok1 && len(c.Args) == 1 && (fn.Name == "returnsResultOf" || fn.Name == "returnsParameter") && o.value(c.Args[0]) {
			// What the return value checker reads: the parameter, by
			// name, or "this", the receiver.
			name := "this"
			if ok2 {
				name = p.Name
			}
			if this.u.rvContracts == nil {
				this.u.rvContracts = map[*syntax.Block]*rvContract{}
			}
			rc := this.u.rvContracts[b]
			if rc == nil {
				rc = &rvContract{}
				this.u.rvContracts[b] = rc
			}
			if fn.Name == "returnsResultOf" {
				rc.resultOf = append(rc.resultOf, name)
			} else {
				rc.returned = append(rc.returned, name)
			}
			return true
		}
		if ok1 && ok2 && ok3 && fn.Name == "callsInPlace" {
			calls = append(calls, syntax.CallsEffect{P: syntax.StartPos(c), Param: p.Name, Kind: kind.Name})
			if inPlace == nil {
				inPlace = map[string]bool{}
			}
			inPlace[p.Name] = true
			if kind.Name == "EXACTLY_ONCE" {
				if once == nil {
					once = map[string]bool{}
				}
				once[p.Name] = true
			}
			if kind.Name == "AT_LEAST_ONCE" {
				if atLeast == nil {
					atLeast = map[string]bool{}
				}
				atLeast[p.Name] = true
			}
		}
		return true
	})
	return once, inPlace, atLeast, implies, calls, conds
}

// rvContract is what a function's contract says that the return value
// checker reads: the parameters, by name, or "this", of its
// returnsResultOf(f) and returnsParameter(p) effects.
type rvContract struct {
	resultOf, returned []string
}

// rvContractParams returns the indices in params of names, -1 for "this".
func rvContractParams(names []string, params []*syntax.Param) []int {
	var out []int
	for _, n := range names {
		if n == "this" {
			out = append(out, -1)
			continue
		}
		for i, p := range params {
			if p.Name == n {
				out = append(out, i)
			}
		}
	}
	return out
}

// contractImplies reads returns(value), for true, false or null,
// implies (p != null), (p is T) or
// (p), for a Boolean p, or a conjunction of them, and returnsNotNull()
// implies them, (x is Int && y is
// String), each of which holds when the function returns the value.
func contractImplies(c *syntax.Call) ([]syntax.Implies, bool) {
	var im syntax.Implies
	m, ok := c.Fun.(*syntax.Member)
	if !ok || m.Name != "implies" || len(c.Args) != 1 {
		return nil, false
	}
	r, ok := returnsValue(m.X)
	if !ok {
		return nil, false
	}
	im.Returns = r
	var out []syntax.Implies
	var conj func(x syntax.Expr) bool
	conj = func(x syntax.Expr) bool {
		if l, r, ok := conjunction(x); ok {
			return conj(l) && conj(r)
		}
		if alts, ok := disjunctionOf(im, x); ok {
			out = append(out, syntax.Implies{Returns: im.Returns, Or: alts})
			return true
		}
		one, ok := impliedCondition(im, x)
		if ok {
			out = append(out, one)
		}
		return ok
	}
	if !conj(c.Args[0]) {
		return nil, false
	}
	return out, true
}

// returnsValue reads a returns effect: -1 for returns(), 0 for
// returns(false), 1 for returns(true), 2 for returnsNotNull() and 3 for
// returns(null).
func returnsValue(x syntax.Expr) (int, bool) {
	ret, ok := x.(*syntax.Call)
	if !ok || len(ret.Args) > 1 {
		return 0, false
	}
	id, ok := ret.Fun.(*syntax.Ident)
	if !ok || id.Name != "returns" && id.Name != "returnsNotNull" {
		return 0, false
	}
	if id.Name == "returnsNotNull" {
		return 2, len(ret.Args) == 0
	}
	if len(ret.Args) == 0 {
		return -1, true
	}
	switch v := ret.Args[0].(type) {
	case *syntax.BoolLit:
		if v.Val {
			return 1, true
		}
		return 0, true
	case *syntax.NullLit:
		return 3, true
	}
	return 0, false
}

// condReturns reads cond implies returns(value), whose condition is a
// single null or is check of a parameter, as kotlinc reads it
// (ConditionImpliesReturnsContracts).
func condReturns(c *syntax.Call) (syntax.Implies, bool) {
	m, ok := c.Fun.(*syntax.Member)
	if !ok || m.Name != "implies" || len(c.Args) != 1 {
		return syntax.Implies{}, false
	}
	r, ok := returnsValue(c.Args[0])
	if !ok {
		return syntax.Implies{}, false
	}
	im, ok := impliedCondition(syntax.Implies{Returns: r}, m.X)
	if !ok || im.Holds {
		return im, false
	}
	return im, true
}

// holdsIn reads cond holdsIn lambda, of a conjunction of the conditions
// impliedCondition reads (HoldsInContracts).
func holdsIn(c *syntax.Call) (syntax.HoldsIn, bool) {
	m, ok := c.Fun.(*syntax.Member)
	if !ok || m.Name != "holdsIn" || len(c.Args) != 1 {
		return syntax.HoldsIn{}, false
	}
	l, ok := c.Args[0].(*syntax.Ident)
	if !ok {
		return syntax.HoldsIn{}, false
	}
	h := syntax.HoldsIn{Lambda: l.Name}
	var conj func(x syntax.Expr) bool
	conj = func(x syntax.Expr) bool {
		if l, r, ok := conjunction(x); ok {
			return conj(l) && conj(r)
		}
		if b, ok := x.(*syntax.BoolLit); ok && b.Val {
			return true
		}
		im, ok := impliedCondition(syntax.Implies{Returns: -1}, x)
		if ok {
			h.Conds = append(h.Conds, im)
		}
		return ok
	}
	if !conj(m.X) {
		return syntax.HoldsIn{}, false
	}
	return h, true
}

// impliedCondition reads one condition of a contract's implies, im with
// its Returns set: p != null, p == null, p is T or p.
func impliedCondition(im syntax.Implies, cond syntax.Expr) (syntax.Implies, bool) {
	var p syntax.Expr
	switch x := cond.(type) {
	case *syntax.Binary:
		_, null := x.Y.(*syntax.NullLit)
		switch {
		case !null:
			return im, false
		case x.Op == syntax.EQ || x.Op == syntax.EQ_EQ_EQ:
			im.Null = true // p == null
		case x.Op != syntax.NE && x.Op != syntax.NOT_EQ_EQ:
			return im, false
		}
		p = x.X
	case *syntax.Is:
		p, im.Is, im.Not = x.X, x.Ref, x.Not
	case *syntax.As:
		p, im.Is = x.X, x.Ref // p as T: p is T, as kotlinc reads it
	case *syntax.Call:
		// p.not(), as !p.
		op, l, _ := boolCall(x)
		if op != "not" {
			return im, false
		}
		return impliedCondition(im, &syntax.Unary{Op: syntax.NOT, X: l})
	case *syntax.Ident:
		p, im.Holds = x, true
	case *syntax.This:
		p, im.Holds = x, true // this@f holdsIn block
	case *syntax.Unary:
		if x.Op != syntax.NOT {
			return im, false
		}
		// !(p == null) is p != null, !p is p being false, and !(p is T)
		// is p !is T.
		in, ok := impliedCondition(im, x.X)
		if !ok {
			return im, false
		}
		switch {
		case in.Holds:
			in.Negated = !in.Negated
		case in.Is != nil:
			in.Not = !in.Not
		default:
			in.Null = !in.Null
		}
		return in, true
	default:
		return im, false
	}
	switch p := p.(type) {
	case *syntax.Ident:
		im.Param = p.Name
	case *syntax.This:
		// this, or this@f.
		im.Param = "this"
	default:
		return im, false
	}
	return im, true
}

// boolCall returns the operation of x if it is a call of Boolean's and,
// or or not, which kotlinc's contracts read as &&, || and !: "and" or
// "or" with its receiver l and argument r, written infix or not, or
// "not" with its receiver l.
func boolCall(x *syntax.Call) (op string, l, r syntax.Expr) {
	m, ok := x.Fun.(*syntax.Member)
	if !ok || m.Safe || len(x.TypeArgs) > 0 {
		return "", nil, nil
	}
	switch {
	case (m.Name == "and" || m.Name == "or") && len(x.Args) == 1:
		if _, isLambda := x.Args[0].(*syntax.Lambda); !isLambda {
			return m.Name, m.X, x.Args[0]
		}
	case m.Name == "not" && len(x.Args) == 0 && !x.Infix:
		return "not", m.X, nil
	}
	return "", nil, nil
}

// disjunctionOf reads x, a || b or a or b, written with or without
// parentheses around its operands, as the alternatives of a
// disjunction, im with its Returns set: each operand is a condition
// impliedCondition reads, another disjunction, whose alternatives it
// takes, or a conjunction (see conjunctionOf), (a && b) || c.
func disjunctionOf(im syntax.Implies, x syntax.Expr) ([]syntax.Implies, bool) {
	var l, r syntax.Expr
	switch x := x.(type) {
	case *syntax.Binary:
		if x.Op != syntax.OR {
			return nil, false
		}
		l, r = x.X, x.Y
	case *syntax.Call:
		op, a, b := boolCall(x)
		if op != "or" {
			return nil, false
		}
		l, r = a, b
	default:
		return nil, false
	}
	var out []syntax.Implies
	for _, y := range []syntax.Expr{l, r} {
		if alts, ok := disjunctionOf(im, y); ok {
			out = append(out, alts...)
			continue
		}
		if parts, ok := conjunctionOf(im, y); ok {
			out = append(out, syntax.Implies{Returns: im.Returns, And: parts})
			continue
		}
		one, ok := impliedCondition(im, y)
		if !ok {
			return nil, false
		}
		out = append(out, one)
	}
	return out, true
}

// conjunctionOf reads x, a && b or a and b, an alternative of a
// disjunction, as the parts of a conjunction, im with its Returns set:
// each operand is a condition impliedCondition reads, another
// conjunction, whose parts it takes, or a disjunction (see
// disjunctionOf), (a && (b || c)) || d.
func conjunctionOf(im syntax.Implies, x syntax.Expr) ([]syntax.Implies, bool) {
	l, r, ok := conjunction(x)
	if !ok {
		return nil, false
	}
	var out []syntax.Implies
	for _, y := range []syntax.Expr{l, r} {
		if parts, ok := conjunctionOf(im, y); ok {
			out = append(out, parts...)
			continue
		}
		if alts, ok := disjunctionOf(im, y); ok {
			out = append(out, syntax.Implies{Returns: im.Returns, Or: alts})
			continue
		}
		one, ok := impliedCondition(im, y)
		if !ok {
			return nil, false
		}
		out = append(out, one)
	}
	return out, true
}

// conjunction returns the operands of x if it is a && b or a and b.
func conjunction(x syntax.Expr) (l, r syntax.Expr, ok bool) {
	switch x := x.(type) {
	case *syntax.Binary:
		if x.Op == syntax.AND {
			return x.X, x.Y, true
		}
	case *syntax.Call:
		if op, l, r := boolCall(x); op == "and" {
			return l, r, true
		}
	}
	return nil, nil, false
}

// contractEffects sets the effects of function d's contract on its
// symbol, once its parameters are declared.
func (c *Checker) contractEffects(d *syntax.FunDecl, sym *types.FunSym) {
	c.contractEffectsOf(d, sym, d.Recv != nil, false)
}

// accessorEffects sets the effects of the contracts of property d's
// accessors on their symbols (AllowContractsOnPropertyAccessors), once
// the property's receiver is resolved: this@p is the receiver, the
// extension receiver or the class's instance.
func (c *Checker) accessorEffects(d *syntax.PropDecl) {
	for _, acc := range []*syntax.FunDecl{d.Getter, d.Setter} {
		if acc != nil && acc.Sym != nil && (len(acc.Implies) > 0 || len(acc.CondReturns) > 0 || len(acc.HoldsIn) > 0 || len(acc.ContractConds) > 0) {
			if acc.Sym.Recv.K == types.Invalid && acc.Sym.Owner != nil {
				defer func(f *types.FunSym) { f.Recv = types.Type{} }(acc.Sym)
				acc.Sym.Recv = acc.Sym.Owner.This() // for this@C is T
			}
			c.contractEffectsOf(acc, acc.Sym, true, true)
		}
	}
}

// contractEffect resolves effect im of the contract of function d, or an
// accessor, whose this is a receiver if recv: its parameter, by its index
// in sym, and the type of its is check.
func (c *Checker) contractEffect(im syntax.Implies, d *syntax.FunDecl, sym *types.FunSym, recv, accessor bool) (types.Effect, bool) {
	if len(im.Or) > 0 || len(im.And) > 0 {
		// A disjunction, or a conjunction among its alternatives: all
		// its conditions must resolve.
		e := types.Effect{Returns: im.Returns, Param: -2}
		for _, alt := range im.Or {
			a, ok := c.contractEffect(alt, d, sym, recv, accessor)
			if !ok {
				return e, false
			}
			e.Or = append(e.Or, a)
		}
		for _, part := range im.And {
			a, ok := c.contractEffect(part, d, sym, recv, accessor)
			if !ok {
				return e, false
			}
			e.And = append(e.And, a)
		}
		return e, true
	}
	e := types.Effect{Returns: im.Returns, Param: -2, Holds: im.Holds, Negated: im.Negated, Null: im.Null, Not: im.Not}
	if im.Param == "this" {
		if recv {
			e.Param = -1
		}
	} else {
		e.Param = contractParam(d, im.Param)
	}
	if e.Param == -2 {
		return e, false
	}
	if im.Is != nil {
		// As in x is T, T's type arguments may be left out where
		// x's type gives them: this@bind is Either.Right.
		c.bareRef, c.bareSubject = im.Is, sym.Recv
		if e.Param >= len(sym.Params) {
			if i := e.Param - len(sym.Params); i < len(sym.Contexts) {
				c.bareSubject = sym.Contexts[i].Type
			}
		} else if e.Param >= 0 {
			c.bareSubject = sym.Params[e.Param].Type
		}
		t := c.resolveType(im.Is)
		c.bareRef = nil
		if t.K == types.Invalid {
			return e, false
		}
		if t.IsParam() && (accessor || !slices.Contains(sym.TypeParams, t.Param())) {
			// Not the owner's: ERROR_IN_CONTRACT_DESCRIPTION (see
			// contractDescription).
			return e, false
		}
		e.Is = &t
		if !im.Not {
			c.impossibleIs(im.Is.P, c.bareSubject, c.bareSubject, t, false)
		}
	}
	return e, true
}

// contractParam returns the index of d's parameter name, as in metadata,
// where a context parameter's follows the value parameters', or -2.
func contractParam(d *syntax.FunDecl, name string) int {
	for i, p := range d.Params {
		if p.Name == name {
			return i
		}
	}
	for i, p := range d.Contexts {
		if p.Name == name && p.Name != "_" {
			return len(d.Params) + i
		}
	}
	return -2
}

func (c *Checker) contractEffectsOf(d *syntax.FunDecl, sym *types.FunSym, recv, accessor bool) {
	for _, im := range d.Implies {
		if e, ok := c.contractEffect(im, d, sym, recv, accessor); ok {
			sym.Implies = append(sym.Implies, e)
		}
	}
	for _, im := range d.CondReturns {
		if e, ok := c.contractEffect(im, d, sym, recv, accessor); ok {
			sym.CondReturns = append(sym.CondReturns, e)
		}
	}
	for _, h := range d.HoldsIn {
		l := contractParam(d, h.Lambda)
		if l < 0 || l >= len(d.Params) {
			continue
		}
		eh := types.HoldsIn{Lambda: l}
		ok := true
		for _, im := range h.Conds {
			e, good := c.contractEffect(im, d, sym, recv, accessor)
			ok = ok && good
			eh.Conds = append(eh.Conds, e)
		}
		if ok && len(eh.Conds) > 0 {
			sym.HoldsIn = append(sym.HoldsIn, eh)
		}
	}
	if len(d.ContractConds) > 0 {
		env := map[string]types.Type{}
		for i, p := range d.Params {
			if i < len(sym.Params) {
				env[p.Name] = sym.Params[i].Type
			}
		}
		for _, cond := range d.ContractConds {
			c.contractCondWarnings(cond, env, sym)
		}
	}
}

// contractCondWarnings reports the checks in contract condition x, made
// of parameters, null comparisons, is checks, !, && and ||, that the
// parameters' types, env, decide, as kotlinc checks the condition as
// an expression: SENSELESS_COMPARISON and USELESS_IS_CHECK. x && y sees
// what x being true tells of the parameters, and x || y what x being
// false does. It returns what x being true, and being false, tells.
func (c *Checker) contractCondWarnings(x syntax.Expr, env map[string]types.Type, sym *types.FunSym) (onTrue, onFalse map[string]types.Type) {
	with := func(env, more map[string]types.Type) map[string]types.Type {
		if len(more) == 0 {
			return env
		}
		m := make(map[string]types.Type, len(env)+len(more))
		maps.Copy(m, env)
		maps.Copy(m, more)
		return m
	}
	switch x := x.(type) {
	case *syntax.Unary:
		if x.Op == syntax.NOT {
			t, f := c.contractCondWarnings(x.X, env, sym)
			return f, t
		}
	case *syntax.Binary:
		switch x.Op {
		case syntax.AND:
			lt, _ := c.contractCondWarnings(x.X, env, sym)
			rt, _ := c.contractCondWarnings(x.Y, with(env, lt), sym)
			return with(lt, rt), nil
		case syntax.OR:
			_, lf := c.contractCondWarnings(x.X, env, sym)
			_, rf := c.contractCondWarnings(x.Y, with(env, lf), sym)
			return nil, with(lf, rf)
		case syntax.EQ, syntax.NE, syntax.EQ_EQ_EQ, syntax.NOT_EQ_EQ:
			if builderNullCheck(x) {
				// The builder, never null.
				c.warnf(x.X.Pos(), "SENSELESS_COMPARISON", "condition is always '%v'", x.Op == syntax.NE || x.Op == syntax.NOT_EQ_EQ)
				return nil, nil
			}
			eq := x.Op == syntax.EQ || x.Op == syntax.EQ_EQ_EQ
			if isNullLit(x.X) && isNullLit(x.Y) {
				c.warnf(x.X.Pos(), "SENSELESS_COMPARISON", "condition is always '%v'", eq)
				return nil, nil
			}
			id, ok := x.X.(*syntax.Ident)
			if _, null := x.Y.(*syntax.NullLit); !ok || !null {
				return nil, nil
			}
			t, ok := env[id.Name]
			if !ok {
				return nil, nil
			}
			if definitelyNonNull(t) {
				c.warnf(x.X.Pos(), "SENSELESS_COMPARISON", "condition is always '%v'", !eq)
				return nil, nil
			}
			nonNull := map[string]types.Type{id.Name: t.NonNull()}
			if eq {
				return nil, nonNull
			}
			return nonNull, nil
		}
	case *syntax.Is:
		id, ok := x.X.(*syntax.Ident)
		if !ok || x.Ref == nil {
			return nil, nil
		}
		t, ok := env[id.Name]
		if !ok || !certainCastType(t) || t.K == types.Nothing || t.K == types.Null {
			return nil, nil
		}
		c.bareRef, c.bareSubject = x.Ref, t
		target := c.resolveTypeQuiet(x.Ref)
		c.bareRef = nil
		if !certainCastType(target) {
			return nil, nil
		}
		if c.subtype(t, target) {
			c.warnf(syntax.StartPos(x), "USELESS_IS_CHECK", "check for instance is always '%v'", !x.Not)
			return nil, nil
		}
		if !c.subtype(target, t) {
			return nil, nil
		}
		narrowed := map[string]types.Type{id.Name: target}
		if x.Not {
			return nil, narrowed
		}
		return narrowed, nil
	}
	return nil, nil
}

// builderNullCheck reports whether x compares an unlabeled this with
// null in a contract: this is the ContractBuilder there, which kotlinc
// reports the comparison of as senseless.
func builderNullCheck(x syntax.Expr) bool {
	b, ok := x.(*syntax.Binary)
	if !ok {
		return false
	}
	switch b.Op {
	case syntax.EQ, syntax.NE, syntax.EQ_EQ_EQ, syntax.NOT_EQ_EQ:
	default:
		return false
	}
	th, ok := b.X.(*syntax.This)
	_, null := b.Y.(*syntax.NullLit)
	return ok && null && th.Label == ""
}

// contractOwner is the function, or property accessor, a contract
// describes.
type contractOwner struct {
	fn       *syntax.FunDecl // the function, or the accessor
	name     string          // the function's, or the property's
	class    string          // the name of the class it is a member of, or ""
	recv     bool            // it is an extension
	params   []*syntax.Param
	contexts []*syntax.Param
	// accessor is the property of an accessor's contract.
	accessor *syntax.PropDecl
	// tparams are the names of the owner's type parameters, and outer
	// those of the type parameters in scope that aren't its own: its
	// class's, or an accessor's property's.
	tparams, outer []string
	// notAllowed, if set, is why the owner may not have a contract, as
	// kotlinc's FirContractChecker reports it (CONTRACT_NOT_ALLOWED).
	notAllowed string
}

// forbiddenOperators are the operators that may not have contracts,
// where AllowContractsOnSomeOperators allows the others.
var forbiddenOperators = map[string]bool{
	"equals": true, "compareTo": true, "getValue": true, "setValue": true, "provideDelegate": true,
	"get": true, "set": true, "plus": true, "minus": true, "times": true, "div": true, "rem": true,
	"plusAssign": true, "minusAssign": true, "timesAssign": true, "divAssign": true, "remAssign": true, "of": true,
}

// contractNotAllowed returns why a member, with modifiers mods, of class
// cls (nil at top level) may not have a contract, or "": it is open,
// abstract or an override, or an interface's.
func contractNotAllowed(mods *syntax.Modifiers, cls *syntax.ClassDecl) string {
	open := mods.Open || mods.Abstract || mods.Override
	if cls != nil && cls.Interface && mods.Visibility != syntax.Private {
		open = true
	}
	if open {
		return "contracts are not allowed for open or override functions"
	}
	return ""
}

func typeParamNames(tps []*syntax.TypeParam) []string {
	var out []string
	for _, tp := range tps {
		out = append(out, tp.Name)
	}
	return out
}

func classTypeParamNames(d *syntax.ClassDecl) []string {
	return typeParamNames(d.TypeParams)
}

// contractDescription reports the statements of the lambda of contract
// call that aren't effects that kotlinc can read, as kotlinc's
// ConeEffectExtractor does: returns(), returns(true, false or null),
// returnsNotNull() and callsInPlace(p, kind), the first two of which may
// imply a condition made of parameters, this@owner, true, false, is
// checks, comparisons with null, !, && and ||.
func (c *Checker) contractDescription(b *syntax.Block, call *syntax.Call, l *syntax.Lambda, o contractOwner) (dropped map[syntax.Expr]bool) {
	var bad []syntax.Stmt
	if len(l.Body.Stmts) == 0 {
		c.errorf(call.P, "ERROR_IN_CONTRACT_DESCRIPTION", "error in contract description: the contract is empty")
		return nil
	}
	for _, s := range l.Body.Stmts {
		var x syntax.Expr
		switch s := s.(type) {
		case *syntax.ExprStmt:
			x = s.X
		case syntax.Expr:
			x = s
		}
		if x != nil && syntax.IsInvalid(x) {
			continue // what syntax errors left out, which psi reports
		}
		if p, ok := o.contextCallsInPlace(x); ok && o.accessor == nil {
			// Of an accessor, kotlinc reports nothing (KT-79025).
			// As kotlinc, at the contract call.
			c.errorf(call.P, "ERROR_IN_CONTRACT_DESCRIPTION", "error in contract description: callsInPlace contract cannot be applied to context parameter '%s' because context arguments can never be lambdas", p)
			continue
		}
		if x != nil && o.effect(x) {
			if c.badEffect(x, call, o) {
				if dropped == nil {
					dropped = map[syntax.Expr]bool{}
				}
				dropped[x] = true
			}
			continue
		}
		p := l.P
		switch s := s.(type) {
		case *syntax.VarStmt:
			p = s.P
		case *syntax.Assign:
			p = s.P
		case *syntax.While:
			p = s.P
		case *syntax.For:
			p = s.P
		case *syntax.Destructure:
			p = s.P
		}
		if x != nil {
			p = x.Pos()
		}
		c.errorf(p, "ERROR_IN_CONTRACT_DESCRIPTION", "error in contract description: not an effect that a contract can declare")
		bad = append(bad, s)
		if x != nil {
			// Looked up once the declarations are (see
			// contractInferenceErrors).
			c.contractReads = append(c.contractReads, contractRead{x, o})
		}
		c.nullNullWarnings(x)
	}
	if len(bad) > 0 {
		body := *l.Body
		body.Stmts = bad
		lam := *l
		lam.Body = &body
		cc := *call
		cc.Args = []syntax.Expr{&lam}
		if c.contractStmts == nil {
			c.contractStmts = map[*syntax.Block]*syntax.Call{}
		}
		c.contractStmts[b] = &cc
	}
	return dropped
}

// checkContractStmts checks, as code, the statements of body b's contract
// that aren't effects (see contractStmts), as K2 resolves the contract's
// lambda: a call of the builder's functions without its arguments, an
// extension called on a receiver it doesn't take. Only their errors are
// kept, but for the uses of inline parameters.
func (c *Checker) checkContractStmts(b *syntax.Block) {
	call := c.contractStmts[b]
	if call == nil {
		return
	}
	n, nw := len(c.errs), len(c.warns)
	c.expr(call, noWant)
	// An inline parameter the contract names, holdsIn block, isn't a use
	// of it.
	c.errs = append(c.errs[:n], slices.DeleteFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Name == "USAGE_IS_NOT_INLINABLE" })...)
	for _, w := range c.warns[nw:] {
		delete(c.warned, warnKey{w.Pos, w.Name, w.Msg})
	}
	c.warns = c.warns[:nw]
}

// contractRead is a statement of owner o's contract that isn't an effect.
type contractRead struct {
	x syntax.Expr
	o contractOwner
}

// contractInferenceErrors reports the reads of the contract statements
// that aren't effects, once the declarations are resolved.
func (c *Checker) contractInferenceErrors() {
	for _, r := range c.contractReads {
		c.implicitTypeReads(r.x, r.o)
		c.contractReflectionWarnings(r.x)
	}
	c.contractReads = nil
}

// implicitTypeReads reports, as kotlinc does, the reads in x, a statement
// of owner o's contract that isn't an effect, of properties declared in
// source whose type is inferred from their initializers or getters: K2
// resolves the contract before the bodies those types come from, and the
// read's type is an error (INFERENCE_ERROR). The contract isn't checked,
// so only reads of a property of this@owner or of an object named are
// looked up: this@Result.p, or SampleObject.p, of a val p = run { 10 }.
func (c *Checker) implicitTypeReads(x syntax.Expr, o contractOwner) {
	if x == nil || c.pkg == nil {
		return
	}
	recvClass := func(e syntax.Expr) *types.ClassSym {
		switch e := e.(type) {
		case *syntax.This:
			switch {
			case o.class != "" && (e.Label == o.class || e.Label == "" && !o.recv):
				return c.lookupClass(o.class)
			case o.recv && (e.Label == o.name || e.Label == "") && o.fn != nil && o.fn.Sym != nil:
				return c.classOf(o.fn.Sym.Recv)
			}
		case *syntax.Ident:
			if cls := c.lookupClass(e.Name); cls != nil && cls.Object {
				return cls
			}
		}
		return nil
	}
	syntax.Inspect(x, func(n any) bool {
		m, ok := n.(*syntax.Member)
		if !ok {
			return true
		}
		cls := recvClass(m.X)
		if cls == nil || cls.External {
			return true
		}
		if p := c.memberProp(cls, m.Name); p != nil {
			if d, ok := p.Decl.(*syntax.PropDecl); ok && d.Type == nil && (d.Init != nil || d.Getter != nil) {
				c.errorf(syntax.StartPos(m), "INFERENCE_ERROR", "cannot infer the type of '%s' while resolving the contract", m.Name)
				return false
			}
		}
		return true
	})
}

// contextCallsInPlace returns the name of the context parameter x is a
// callsInPlace of, if it is one.
func (o contractOwner) contextCallsInPlace(x syntax.Expr) (string, bool) {
	call, ok := x.(*syntax.Call)
	if !ok || len(call.Args) == 0 {
		return "", false
	}
	if f, ok := call.Fun.(*syntax.Ident); !ok || f.Name != "callsInPlace" {
		return "", false
	}
	id, ok := call.Args[0].(*syntax.Ident)
	if !ok {
		return "", false
	}
	for _, p := range o.contexts {
		if p.Name == id.Name {
			return id.Name, true
		}
	}
	return "", false
}

// effect says whether x declares an effect.
func (o contractOwner) effect(x syntax.Expr) bool {
	call, ok := x.(*syntax.Call)
	if !ok {
		return false
	}
	switch f := call.Fun.(type) {
	case *syntax.Ident:
		switch f.Name {
		case "callsInPlace":
			return (len(call.Args) == 1 || len(call.Args) == 2 && invocationKind(call.Args[1])) && o.value(call.Args[0])
		case "returnsResultOf", "returnsParameter":
			return len(call.Args) == 1 && o.value(call.Args[0])
		}
		return o.simpleEffect(x)
	case *syntax.Member:
		if len(call.Args) != 1 {
			return false
		}
		switch f.Name {
		case "implies":
			// returns() implies cond, or cond implies returns().
			return o.simpleEffect(f.X) && o.condition(call.Args[0]) || o.condition(f.X) && o.simpleEffect(call.Args[0])
		case "holdsIn":
			return o.condition(f.X) && o.value(call.Args[0])
		}
	}
	return false
}

// simpleEffect says whether x is returns(), returns(constant) or
// returnsNotNull(), which may imply a condition.
func (o contractOwner) simpleEffect(x syntax.Expr) bool {
	call, ok := x.(*syntax.Call)
	if !ok {
		return false
	}
	f, ok := call.Fun.(*syntax.Ident)
	if !ok {
		return false
	}
	switch {
	case f.Name == "returns" && len(call.Args) == 0, f.Name == "returnsNotNull" && len(call.Args) == 0:
		return true
	case f.Name == "returns" && len(call.Args) == 1:
		switch call.Args[0].(type) {
		case *syntax.BoolLit, *syntax.NullLit:
			return true
		}
	}
	return false
}

// invocationKind says whether x names an InvocationKind entry.
func invocationKind(x syntax.Expr) bool {
	var name string
	switch x := x.(type) {
	case *syntax.Ident:
		name = x.Name
	case *syntax.Member:
		if q := qualifiedName(x.X); q != "InvocationKind" && q != "kotlin.contracts.InvocationKind" {
			return false
		}
		name = x.Name
	}
	switch name {
	case "EXACTLY_ONCE", "AT_LEAST_ONCE", "AT_MOST_ONCE", "UNKNOWN":
		return true
	}
	return false
}

// condition says whether x is a condition an effect may imply.
func (o contractOwner) condition(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.BoolLit:
		return true
	case *syntax.Ident, *syntax.This:
		return o.value(x)
	case *syntax.Is:
		return o.value(x.X)
	case *syntax.As:
		return o.value(x.X) // read as an is check, as by kotlinc
	case *syntax.Call:
		switch op, l, r := boolCall(x); op {
		case "and", "or":
			return o.condition(l) && o.condition(r)
		case "not":
			return o.condition(l)
		}
	case *syntax.Unary:
		return x.Op == syntax.NOT && o.condition(x.X)
	case *syntax.Binary:
		switch x.Op {
		case syntax.AND, syntax.OR:
			return o.condition(x.X) && o.condition(x.Y)
		case syntax.EQ, syntax.NE, syntax.EQ_EQ_EQ, syntax.NOT_EQ_EQ:
			_, null := x.Y.(*syntax.NullLit)
			return null && o.value(x.X)
		}
	}
	return false
}

// value says whether x is a parameter of the owner, or its receiver.
func (o contractOwner) value(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Ident:
		for _, p := range o.params {
			if p.Name == x.Name {
				return true
			}
		}
		for _, p := range o.contexts {
			if p.Name == x.Name && p.Name != "_" {
				return true
			}
		}
	case *syntax.This:
		// An unlabeled this is the ContractBuilder.
		return x.Label != "" && (x.Label == o.name || x.Label == o.class && !o.recv)
	}
	return false
}

// resolveTypeQuiet resolves type ref as resolveType does, but reports
// nothing: it returns the invalid type where resolveType reports an
// error.
func (c *Checker) resolveTypeQuiet(ref *syntax.TypeRef) types.Type {
	n := len(c.errs)
	t := c.resolveType(ref)
	if len(c.errs) > n {
		c.errs = c.errs[:n]
		return types.InvalidType
	}
	return t
}

// contractNamesTypeParams reports whether a contract's effect of f
// checks a value against a type that names f's type parameters, which
// a call's type arguments give (see callTypeArgs).
func contractNamesTypeParams(f *types.FunSym) bool {
	if len(f.TypeParams) == 0 {
		return false
	}
	var names func(es []types.Effect) bool
	names = func(es []types.Effect) bool {
		return slices.ContainsFunc(es, func(e types.Effect) bool { return e.Is != nil && e.Is.HasParams() || names(e.Or) || names(e.And) })
	}
	if names(f.Implies) || names(f.CondReturns) {
		return true
	}
	return slices.ContainsFunc(f.HoldsIn, func(h types.HoldsIn) bool { return names(h.Conds) })
}

// callTypeArgs returns t, a type of f's contract, with f's type
// parameters replaced by call x's type arguments: value is R for its R.
func callTypeArgs(x *syntax.Call, f *types.FunSym, t types.Type) types.Type {
	targs := x.Reified
	if targs == nil {
		targs = x.ContractTypes
	}
	if !t.HasParams() || len(targs) != len(f.TypeParams) {
		return t
	}
	sub := types.Subst{}
	for i, tp := range f.TypeParams {
		sub[tp] = types.Arg{T: targs[i]}
	}
	return sub.Apply(t)
}

// iteratorNarrows returns the smart casts the contract of the iterator()
// a for loop calls says hold once it returns: returns() implies
// (this@iterator is Range) (AllowContractsOnSomeOperators).
func (c *Checker) iteratorNarrows(s *syntax.For) []narrow {
	switch {
	case s.Iter != nil && len(s.Iter.Implies) > 0:
		m := &syntax.Member{X: s.Range, Name: "iterator"}
		m.P = s.Range.Pos()
		call := &syntax.Call{Fun: m, Sym: s.Iter, Operator: true}
		call.P = m.P
		return c.contractNarrows(call, -1)
	case s.IterVar != nil:
		if call, ok := unchecked(s.IterVar.Init).(*syntax.Call); ok {
			return c.contractNarrows(call, -1)
		}
	}
	return nil
}

// hasContract reports whether f's contract has effects that a call's
// data flow reads.
func hasContract(f *types.FunSym) bool {
	return f != nil && (len(f.Implies) > 0 || len(f.CondReturns) > 0 || len(f.HoldsIn) > 0)
}

// getterOf returns the getter that reading property m calls, if known.
func getterOf(m *syntax.Member) *types.FunSym {
	switch {
	case m.Getter != nil:
		return m.Getter
	case m.Prop != nil:
		return m.Prop.Getter
	}
	return nil
}

// setterOf returns the setter that assigning property m calls, if known.
func setterOf(m *syntax.Member) *types.FunSym {
	switch {
	case m.Setter != nil:
		return m.Setter
	case m.Getter != nil && m.Getter.ExtSetter != nil:
		return m.Getter.ExtSetter
	case m.Prop != nil:
		return m.Prop.Setter
	}
	return nil
}

// getterCall returns the call of its getter that reading property m is,
// if the getter has a contract (AllowContractsOnPropertyAccessors): this
// of the contract is m's receiver.
func getterCall(m *syntax.Member) *syntax.Call {
	if m.Call != nil {
		// One with context parameters: the call of its getter.
		if hasContract(m.Call.Sym) && !m.Safe {
			return m.Call
		}
		return nil
	}
	g := getterOf(m)
	if !hasContract(g) || m.Safe {
		return nil
	}
	call := &syntax.Call{Fun: m, Sym: g}
	call.P = m.P
	return call
}

// setterCall returns the call of its setter that assignment s of a
// property is, if the setter has a contract: its parameter is the
// assigned value.
func setterCall(s *syntax.Assign) *syntax.Call {
	if s.Op != syntax.ASSIGN {
		return nil
	}
	var f *types.FunSym
	switch t := s.Target.(type) {
	case *syntax.Member:
		if t.Safe {
			return nil
		}
		f = setterOf(t)
	case *syntax.Ident:
		// p = v, of a property of this or a top-level one.
		switch {
		case t.Member != nil:
			if t.Member.Safe {
				return nil
			}
			f = setterOf(t.Member)
		case t.Sym != nil && (t.Sym.Kind == types.Global || t.Sym.Kind == types.Prop):
			f = t.Sym.Setter
		}
	default:
		return nil
	}
	if !hasContract(f) {
		return nil
	}
	call := &syntax.Call{Fun: s.Target, Sym: f, Args: []syntax.Expr{s.Value}}
	call.P = s.Target.Pos()
	return call
}

// holdsInNarrows returns the smart casts that the holdsIn effects of f's
// contract give in the lambda passed for its parameter param at call x,
// whose arguments go to the parameters of amap: cond holdsIn block
// (HoldsInContracts).
func (c *Checker) holdsInNarrows(x *syntax.Call, f *types.FunSym, amap []int, param int) []narrow {
	if f == nil || param < 0 {
		return nil
	}
	var out []narrow
	for _, h := range f.HoldsIn {
		if h.Lambda != param {
			continue
		}
		call := *x
		call.Sym, call.ArgMap = f, amap
		out = append(out, c.effectNarrows(&call, f, h.Conds, -1)...)
	}
	return out
}

// holdsInScope returns s, with the smart casts of holdsInNarrows.
func (c *Checker) holdsInScope(s *scope, x *syntax.Call, f *types.FunSym, amap []int, param int) *scope {
	ns := c.holdsInNarrows(x, f, amap, param)
	if ns == nil {
		return s
	}
	return &scope{parent: s, narrows: ns, depth: s.depth}
}

// condReturnsType returns t, the type of call x, as its contract's
// cond implies returnsNotNull() makes it where the arguments' types
// tell that cond holds: not nullable (ConditionImpliesReturnsContracts).
// Of a boxed primitive, Int? as Int, code generation unboxes the result.
func (c *Checker) condReturnsType(x *syntax.Call, t types.Type) types.Type {
	f := x.Sym
	if f == nil || len(f.CondReturns) == 0 || !types.MayBeNull(t) || t.HasVars() {
		return t
	}
	nn := t.NonNull()
	if nn.K == types.TypeParam || nn.K == types.Class && nn.C.Value {
		return t
	}
	if c.condReturnsNotNull(x) {
		return nn
	}
	return t
}

// condReturnsNotNull reports whether call x's contract's cond implies
// returnsNotNull() holds for its arguments, as they are once it returns:
// with what its returns() implies (this != null) tells.
func (c *Checker) condReturnsNotNull(x *syntax.Call) bool {
	f := x.Sym
	if f == nil || len(f.CondReturns) == 0 {
		return false
	}
	c.push()
	defer c.pop()
	c.scope.narrows = append(c.scope.narrows, c.contractNarrows(x, -1)...)
	for _, e := range f.CondReturns {
		if e.Returns == 2 && c.condHolds(x, f, e) {
			return true
		}
	}
	return false
}

// condHolds reports whether the types of call x's arguments tell that
// condition e of f's contract holds.
func (c *Checker) condHolds(x *syntax.Call, f *types.FunSym, e types.Effect) bool {
	arg := effectArg(x, f, e)
	if arg == nil || e.Holds {
		return false
	}
	at := arg.Type()
	if k, ok := c.narrowKeyOf(arg); ok {
		if isVar(k.sym) && len(c.nestedAssigns[k.sym]) > 0 {
			return false // a var a closure assigns: K2 tells nothing of it
		}
		at = k.t
	}
	if at.K == types.Invalid || at.HasVars() {
		return false
	}
	switch {
	case e.Null && !e.Not:
		return at.K == types.Null || at.K == types.Nothing && at.N
	case e.Is == nil:
		return !types.MayBeNull(at) || c.impliedNotNull(arg)
	}
	is := callTypeArgs(x, f, *e.Is)
	if is.HasParams() {
		return false
	}
	if !e.Not {
		return c.subtype(at, is)
	}
	// x !is T: of a type no T is, or known not to be one.
	if types.MayBeNull(at) && types.MayBeNull(is) {
		return false
	}
	nn, ist := at.NonNull(), is.NonNull()
	if nn.K == types.Null || nn.K == types.Nothing {
		return !types.MayBeNull(is) || nn.K == types.Nothing && !at.N
	}
	if k, ok := c.narrowKeyOf(arg); ok && ist.K == types.Class && c.knownNotIs(k, ist.C) {
		return true
	}
	if nn.K == types.Any || ist.K == types.Any || c.subtype(nn, ist) || c.subtype(ist, nn) {
		return false
	}
	// Unrelated types no value has both of: one of them final, or both
	// classes, not interfaces.
	final := func(t types.Type) bool { return t.K != types.Class || t.C.Final && !t.C.Interface }
	class := func(t types.Type) bool { return t.K != types.Class || !t.C.Interface }
	return final(nn) || final(ist) || class(nn) && class(ist)
}

// impliedNotNull reports whether arg, a condition's argument, counts as
// not null for a cond implies returnsNotNull() effect as K2 counts it:
// a call, or a local val it initializes, whose function's
// returnsNotNull() implies conditions that all hold for its arguments,
// impliesReturn(returnNotNullImplies(x)) for a returnNotNullImplies(x)
// whose contract says x is String, of an x that is one.
func (c *Checker) impliedNotNull(arg syntax.Expr) bool {
	arg = unchecked(arg)
	if id, ok := arg.(*syntax.Ident); ok {
		v := id.Sym
		if v == nil || v.Kind != types.Local || v.Mutable {
			return false
		}
		d, ok := v.Decl.(*syntax.VarStmt)
		if !ok || d.Delegate != nil || d.Init == nil {
			return false
		}
		arg = unchecked(d.Init)
	}
	x, ok := arg.(*syntax.Call)
	if !ok || x.Sym == nil || c.impliesDepth > 8 {
		return false
	}
	c.impliesDepth++
	defer func() { c.impliesDepth-- }()
	c.push()
	defer c.pop()
	c.scope.narrows = append(c.scope.narrows, c.contractNarrows(x, -1)...)
	found := false
	for _, e := range x.Sym.Implies {
		if e.Returns != 2 {
			continue
		}
		if len(e.Or) > 0 || !c.condHolds(x, x.Sym, e) {
			return false
		}
		found = true
	}
	return found
}

// knownNotIs reports whether the value of narrowing key k is known not to
// be a cls, as after x !is Number for an Int.
func (c *Checker) knownNotIs(k narrow, cls *types.ClassSym) bool {
	for s := c.scope; s != nil; s = s.parent {
		for _, n := range s.narrows {
			if n.sym != k.sym || n.recv != k.recv || n.not == nil {
				continue
			}
			if slices.ContainsFunc(n.not.classes, func(e *types.ClassSym) bool { return cls.IsSubclassOf(e) }) {
				return true
			}
		}
	}
	return false
}

// effectArg returns the argument of call x of f that effect e is about,
// or nil.
func effectArg(x *syntax.Call, f *types.FunSym, e types.Effect) syntax.Expr {
	if e.Param < 0 {
		m, ok := x.Fun.(*syntax.Member)
		if !ok || m.Safe {
			return nil
		}
		if ch, ok := m.X.(*syntax.Checked); ok {
			return ch.X
		}
		return m.X
	}
	if i := e.Param - len(f.Params); i >= 0 {
		if i < len(x.Ctx) {
			return x.Ctx[i]
		}
		return nil
	}
	for k, a := range x.Args {
		i := k
		if k < len(x.ArgMap) {
			i = x.ArgMap[k]
		}
		if i == e.Param {
			return a
		}
	}
	return nil
}

// isNameRef reports whether x reads a variable or property by its name:
// x, this or a.x, not a literal or a call.
func isNameRef(x syntax.Expr) bool {
	switch x := unchecked(x).(type) {
	case *syntax.Ident, *syntax.This:
		return true
	case *syntax.Member:
		return isNameRef(x.X) || x.Prop != nil || x.Getter != nil
	}
	return false
}

// condReturnsAssigned narrows target, assigned the value of call, of a
// boxed primitive type that cond implies returnsNotNull() makes not
// nullable, to the primitive: x = x.inc(), or x++, of an Int? x (see
// condReturnsType). The var holds the boxed value.
func (c *Checker) condReturnsAssigned(target syntax.Expr, call *syntax.Call) {
	k, ok := c.narrowKeyOf(target)
	if !ok || !types.MayBeNull(k.t) || !k.t.NonNull().IsPrimitive() || !c.condReturnsNotNull(call) {
		return
	}
	k.t = k.t.NonNull()
	c.scope.narrows = append(c.scope.narrows, k)
}

// readCall returns the call of its getter that property read x is, if
// the getter has a contract: a.p, p of an implicit receiver, or a
// property with context parameters.
func readCall(x syntax.Expr) *syntax.Call {
	switch x := x.(type) {
	case *syntax.Member:
		return getterCall(x)
	case *syntax.Ident:
		if x.Call != nil {
			if hasContract(x.Call.Sym) {
				return x.Call
			}
			return nil
		}
		if x.Member != nil {
			return getterCall(x.Member)
		}
		if x.Sym != nil && x.Sym.Kind == types.Global {
			// A top-level property.
			g := x.Sym.Getter
			if g == nil {
				g = x.Sym.Contracts[0]
			}
			if hasContract(g) {
				call := &syntax.Call{Fun: x, Sym: g}
				call.P = x.P
				return call
			}
		}
	}
	return nil
}

// condContractNarrows returns the smart casts that the contract of call
// x, a condition, gives where it is true and where it is false: those
// of returns(true) and returns(false), and of returnsNotNull() and
// returns(), which hold wherever it returned.
func (c *Checker) condContractNarrows(x *syntax.Call) (whenTrue, whenFalse []narrow) {
	both := append(c.contractNarrows(x, 2), c.contractNarrows(x, -1)...)
	return append(c.contractNarrows(x, 1), both...), append(c.contractNarrows(x, 0), both...)
}

// badEffect reports effect x of a contract, which effect accepts, if
// kotlinc's FirContractChecker rejects it all the same
// (ERROR_IN_CONTRACT_DESCRIPTION): a cond implies returnsNotNull() whose
// cond isn't a single null or is check of a parameter, which kotlinc
// reports at the contract call; a condition p is T where T is a type
// parameter not the function's own, as its class's or, for an accessor,
// its property's, whose check is erased (NotSelfTypeParameter); and a
// condition that is a value of a type other than Boolean, as this@p of
// a Boolean? receiver.
func (c *Checker) badEffect(x syntax.Expr, call *syntax.Call, o contractOwner) bool {
	cl := x.(*syntax.Call)
	m, ok := cl.Fun.(*syntax.Member)
	if !ok {
		return false
	}
	cond := m.X
	switch {
	case m.Name == "holdsIn":
	case m.Name == "implies" && o.simpleEffect(cl.Args[0]):
		if _, ok := condReturns(cl); !ok {
			c.errorf(syntax.StartPos(call), "ERROR_IN_CONTRACT_DESCRIPTION", "error in contract description: only 'null' and 'is' checks, not arbitrary expressions, may be used in this contract")
			return true
		}
	default:
		cond = cl.Args[0]
	}
	bad := ""
	syntax.Inspect(cond, func(n any) bool {
		switch n := n.(type) {
		case *syntax.Is:
			if t := n.Ref; bad == "" && t != nil && len(t.Args) == 0 && t.Params == nil && slices.Contains(o.outer, t.Name) && !slices.Contains(o.tparams, t.Name) {
				bad = fmt.Sprintf("type parameter '%s' does not belong to contract owner", t.Name)
			}
			return false
		case *syntax.Binary:
			if n.Op != syntax.AND && n.Op != syntax.OR {
				return false
			}
		case *syntax.This:
			if bad == "" && o.nullableBoolRecv() {
				bad = fmt.Sprintf("'this@%s' is not a boolean expression", n.Label)
			}
		}
		return true
	})
	if bad != "" {
		c.errorf(syntax.StartPos(x), "ERROR_IN_CONTRACT_DESCRIPTION", "error in contract description: %s", bad)
		return true
	}
	return false
}

// nullableBoolRecv says whether the owner's extension receiver, as this@p
// in a condition, is Boolean?.
func (o contractOwner) nullableBoolRecv() bool {
	var r *syntax.TypeRef
	switch {
	case o.accessor != nil:
		r = o.accessor.Recv
	case o.fn != nil:
		r = o.fn.Recv
	}
	return r != nil && r.Nullable && (r.Name == "Boolean" || r.Name == "kotlin.Boolean")
}

// nullNullWarnings reports the comparisons of two null literals in x, a
// statement of a contract that isn't an effect, as kotlinc, which checks
// the contract's lambda as an expression: SENSELESS_COMPARISON.
func (c *Checker) nullNullWarnings(x syntax.Expr) {
	if x == nil {
		return
	}
	syntax.Inspect(x, func(n any) bool {
		if b, ok := n.(*syntax.Binary); ok && isNullLit(b.X) && isNullLit(b.Y) {
			switch b.Op {
			case syntax.EQ, syntax.NE, syntax.EQ_EQ_EQ, syntax.NOT_EQ_EQ:
				eq := b.Op == syntax.EQ || b.Op == syntax.EQ_EQ_EQ
				c.warnf(b.X.Pos(), "SENSELESS_COMPARISON", "condition is always '%v'", eq)
			}
		}
		return true
	})
}
