package check

import (
	"cmp"
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// This file ports kotlinc's return value checker
// (-Xreturn-value-checker=check|full, check by default):
// FirUnusedReturnValueChecker's
// RETURN_VALUE_NOT_USED, of a statement whose value isn't used and that
// calls a must-use declaration, and RETURN_VALUE_NOT_USED_COERCION, of
// one whose value a lambda's or a callable reference's coercion to Unit
// drops; FirReturnValueOverrideChecker's
// OVERRIDING_IGNORABLE_WITH_MUST_USE.
//
// The statements judged are those UNUSED_EXPRESSION judges
// (warn_unused.go). As kotlinc, the walk goes into the branches of an if,
// when or try, both sides of ?:, the operand of !!, as, as? and is, and
// judges what is left: a call, a property's read, an operator, or another
// expression with an effect, which has no callee and is reported without a
// name. A call of a function whose contract says returnsResultOf(f), as
// the standard library's let, run, with and use, isn't judged itself if
// its lambdas' results are: the first of them, returned by return@f or
// last, that must be used is reported at the call, in its name. One whose
// contract says returnsParameter(p) isn't judged itself either, but what
// it passes for p is.

// rvCallee is what an expression whose value isn't used calls: the
// status of its callee, if it has one, and the name and the position the
// warning names.
type rvCallee struct {
	known  bool // it has a callee, whose status decides
	status types.ReturnValue
	// entry is set on the read of an enum entry, which kotlinc always
	// reports.
	entry bool
	name  string
	pos   syntax.Pos
}

// unusedReturnValue reports x, a statement of a block whose value isn't
// used, if it is a call of a must-use declaration. coerced is set if a
// lambda's coercion to Unit drops the value.
func (c *Checker) unusedReturnValue(u *unusedWarnings, x syntax.Expr, coerced bool) {
	switch x := unchecked(x).(type) {
	case *syntax.If:
		if coerced {
			u.coerced[x.Then] = true
			if x.Else != nil {
				u.coerced[x.Else] = true
			}
		}
		return
	case *syntax.When:
		if coerced {
			for _, br := range x.Branches {
				u.coerced[br.Body] = true
			}
		}
		return
	case *syntax.Try:
		if coerced {
			u.coerced[x.Body] = true
			for _, ct := range x.Catches {
				u.coerced[ct.Body] = true
			}
		}
		return
	case *syntax.Binary:
		if x.Op == syntax.ELVIS {
			c.unusedReturnValue(u, x.X, coerced)
			c.unusedReturnValue(u, x.Y, coerced)
			return
		}
	case *syntax.NotNull:
		c.unusedReturnValue(u, x.X, coerced)
		return
	case *syntax.As:
		c.unusedReturnValue(u, x.X, coerced)
		return
	case *syntax.Is:
		c.unusedReturnValue(u, x.X, coerced)
		return
	case *syntax.Jump, *syntax.Lambda, *syntax.This, *syntax.Super:
		return
	}
	x = unchecked(x)
	if rvIgnorableType(x.Type()) || pureExpr(x) {
		return
	}
	if call := rvCallExpr(x); call != nil {
		rets, ok := c.rvResultOf(call)
		switch {
		case ok && coerced:
			// kotlinc infers the call's type, its lambdas' result type,
			// to be Unit, and so the lambdas to be coerced to it.
			c.rvCoercedResults(u, call)
		case ok:
			if cl, ok := c.rvCalleeOf(x); ok {
				done := false
				for _, r := range rets {
					c.rvReturned(r, cl.pos, &done)
				}
			}
		}
		returned, isReturned := c.rvReturnedArgs(x, call)
		for _, a := range returned {
			c.unusedReturnValue(u, a, coerced)
		}
		if ok || isReturned {
			return
		}
	}
	cl, ok := c.rvCalleeOf(x)
	if !ok || cl.known && !cl.entry && cl.status != types.ReturnMustUse {
		return
	}
	c.reportUnusedReturnValue(cl, coerced)
}

// rvCoercedResults judges the last statements of the lambdas whose
// results call x, which is coerced to Unit, returns as its contract's
// returnsResultOf says: coerced to Unit too.
func (c *Checker) rvCoercedResults(u *unusedWarnings, x *syntax.Call) {
	params := c.resultOfParams(x)
	for i, a := range x.Args {
		j := i
		if x.ArgMap != nil && i < len(x.ArgMap) {
			j = x.ArgMap[i]
		}
		l, ok := unchecked(a).(*syntax.Lambda)
		if !ok || l.Ref != nil || l.Anon || l.Body == nil || len(l.Body.Stmts) == 0 || !slices.Contains(params, j) {
			continue
		}
		if es, ok := l.Body.Stmts[len(l.Body.Stmts)-1].(*syntax.ExprStmt); ok && es.X != nil {
			c.unusedReturnValue(u, es.X, true)
		}
	}
}

// rvReturnedArgs returns the arguments, and the explicit receiver, that
// call x, which expression e makes, passes for the parameters its
// callee returns, as its contract's returnsParameter(p) says, and whether
// it has such parameters: then the call isn't judged itself, but those
// arguments, as kotlinc's FirUnusedReturnValueChecker does.
func (c *Checker) rvReturnedArgs(e syntax.Expr, x *syntax.Call) ([]syntax.Expr, bool) {
	if x.Sym == nil || len(x.Sym.Returned) == 0 {
		return nil, false
	}
	params := x.Sym.Returned
	var out []syntax.Expr
	for i, a := range x.Args {
		j := i
		if x.ArgMap != nil && i < len(x.ArgMap) {
			j = x.ArgMap[i]
		}
		if slices.Contains(params, j) {
			out = append(out, a)
		}
	}
	if slices.Contains(params, -1) {
		if m, ok := e.(*syntax.Member); ok && m.X != nil {
			out = append(out, m.X)
		} else if m, ok := x.Fun.(*syntax.Member); ok && m.X != nil {
			out = append(out, m.X)
		}
	}
	return out, true
}

// rvCallExpr returns the call that x is, if any.
func rvCallExpr(x syntax.Expr) *syntax.Call {
	switch x := x.(type) {
	case *syntax.Call:
		return x
	case *syntax.Member:
		return x.Call
	case *syntax.Ident:
		return x.Call
	}
	return nil
}

// rvResultOf returns, of call x of a function whose contract says
// returnsResultOf(f), the results of the lambdas it passes for f: the
// values of their return@f, and their last statements. It returns false
// if the function has no such contract, or passes for f something but a
// lambda or a reference to a function whose value needn't be used, as
// kotlinc's hasContractAndCanBeIgnored.
func (c *Checker) rvResultOf(x *syntax.Call) ([]syntax.Expr, bool) {
	params := c.resultOfParams(x)
	if len(params) == 0 {
		return nil, false
	}
	var rets []syntax.Expr
	passed := false
	for i, a := range x.Args {
		j := i
		if x.ArgMap != nil && i < len(x.ArgMap) {
			j = x.ArgMap[i]
		}
		if !slices.Contains(params, j) {
			continue
		}
		passed = true
		l, ok := unchecked(a).(*syntax.Lambda)
		if !ok || l.Body == nil {
			return nil, false
		}
		if l.Ref != nil {
			cl, ret, found := c.rvRefTarget(l)
			if !found || !rvIgnorableType(ret) && (cl.entry || cl.status == types.ReturnMustUse) {
				return nil, false
			}
			continue
		}
		walkNode(l.Body, func(n any) bool {
			if j, ok := n.(*syntax.Jump); ok && j.Kind == syntax.RETURN && j.Lambda == l && j.X != nil {
				rets = append(rets, j.X)
			}
			return true
		})
		if n := len(l.Body.Stmts); !l.Anon && n > 0 {
			if es, ok := l.Body.Stmts[n-1].(*syntax.ExprStmt); ok && es.X != nil {
				rets = append(rets, es.X)
			}
		}
	}
	return rets, passed
}

// resultOfParams returns the parameters of x's callee whose lambdas'
// results it returns: see types.FunSym.ResultOf. That of a call kc makes
// as a built-in is the standard library's function of its name and
// number of parameters.
func (c *Checker) resultOfParams(x *syntax.Call) []int {
	if f := x.Sym; f != nil {
		return f.ResultOf
	}
	if x.Builtin == types.NotBuiltin {
		return nil
	}
	var name string
	switch f := x.Fun.(type) {
	case *syntax.Ident:
		name = f.Name
	case *syntax.Member:
		name = f.Name
	}
	for _, pkg := range []string{"kotlin", "kotlin.io"} {
		for _, f := range c.u.ext.pkgFuns(pkg, name) {
			if len(f.ResultOf) > 0 && len(f.Params) == len(x.Args) {
				return f.ResultOf
			}
		}
	}
	return nil
}

// rvReturned judges r, a result of a lambda that a call at pos returns as
// its contract's returnsResultOf says, as kotlinc's
// FirUnusedReturnValueChecker does a value used in such a return: it
// reports the first that must be used at pos, in its callee's name, and
// sets done.
func (c *Checker) rvReturned(r syntax.Expr, pos syntax.Pos, done *bool) {
	if *done {
		return
	}
	last := func(b *syntax.Block) {
		if b == nil || len(b.Stmts) == 0 {
			return
		}
		if es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok && es.X != nil {
			c.rvReturned(es.X, pos, done)
		}
	}
	switch x := unchecked(r).(type) {
	case *syntax.If:
		last(x.Then)
		last(x.Else)
		return
	case *syntax.When:
		for _, br := range x.Branches {
			last(br.Body)
		}
		return
	case *syntax.Try:
		last(x.Body)
		for _, ct := range x.Catches {
			last(ct.Body)
		}
		return
	case *syntax.Binary:
		if x.Op == syntax.ELVIS {
			c.rvReturned(x.X, pos, done)
			c.rvReturned(x.Y, pos, done)
			return
		}
	case *syntax.NotNull:
		c.rvReturned(x.X, pos, done)
		return
	case *syntax.As:
		c.rvReturned(x.X, pos, done)
		return
	case *syntax.Is:
		c.rvReturned(x.X, pos, done)
		return
	case *syntax.Jump, *syntax.Lambda, *syntax.This, *syntax.Super:
		return
	}
	x := unchecked(r)
	if rvIgnorableType(x.Type()) {
		return
	}
	if call := rvCallExpr(x); call != nil {
		rets, ok := c.rvResultOf(call)
		for _, r := range rets {
			c.rvReturned(r, pos, done)
		}
		returned, isReturned := c.rvReturnedArgs(x, call)
		for _, a := range returned {
			c.rvReturned(a, pos, done)
		}
		if ok || isReturned {
			return
		}
	}
	var cl rvCallee
	if pureExpr(x) {
		// A literal, which has no callee; a local value's read, whose
		// callee needn't be used.
		if _, ok := x.(*syntax.Ident); ok {
			return
		}
	} else {
		var ok bool
		if cl, ok = c.rvCalleeOf(x); !ok || cl.known && !cl.entry && cl.status != types.ReturnMustUse {
			return
		}
	}
	cl.pos = pos
	*done = true
	c.reportUnusedReturnValue(cl, false)
}

// reportUnusedReturnValue reports the unused value of a call of cl.
func (c *Checker) reportUnusedReturnValue(cl rvCallee, coerced bool) {
	of := ""
	if cl.name != "" {
		of = " of '" + cl.name + "'"
	}
	if coerced {
		c.warnf(cl.pos, "RETURN_VALUE_NOT_USED_COERCION", "unused return value%s. It was coerced to 'Unit' due to a functional parameter type", of)
		return
	}
	c.warnf(cl.pos, "RETURN_VALUE_NOT_USED", "unused return value%s", of)
}

// rvIgnorableType reports whether a value of type t needn't be used, as
// kotlinc's isIgnorableType judges it: Unit, Nothing, java.lang.Void, or
// an error type.
func rvIgnorableType(t types.Type) bool {
	switch t.K {
	case types.Invalid, types.Nothing, types.Null:
		return true
	case types.Unit:
		return !t.N || t.P
	case types.Class:
		return t.C != nil && t.C.Name == "java/lang/Void" && (!t.N || t.P)
	}
	return false
}

// The names of the operator functions of the binary and unary operators.
var (
	binaryOpNames = map[syntax.Kind]string{
		syntax.PLUS: "plus", syntax.MINUS: "minus", syntax.STAR: "times", syntax.SLASH: "div", syntax.PERCENT: "rem",
		syntax.RANGE: "rangeTo", syntax.RANGE_LT: "rangeUntil", syntax.IN: "contains",
	}
	unaryOpNames = map[syntax.Kind]string{syntax.MINUS: "unaryMinus", syntax.PLUS: "unaryPlus", syntax.NOT: "not"}
)

// rvCalleeOf returns what x calls, or false if it is an expression the
// checker doesn't judge.
func (c *Checker) rvCalleeOf(x syntax.Expr) (rvCallee, bool) {
	switch x := x.(type) {
	case *syntax.Call:
		return c.rvCall(x)
	case *syntax.Binary:
		switch x.Op {
		case syntax.AND, syntax.OR:
			// cond() || return, cond() && throw ...
			if rvIgnorableType(x.Y.Type()) {
				return rvCallee{}, false
			}
			return rvCallee{pos: x.P}, true
		case syntax.EQ, syntax.NE, syntax.EQ_EQ_EQ, syntax.NOT_EQ_EQ:
			// kotlinc doesn't judge an equality whose right side has an
			// integer literal type: x == 1, x != -1, u == 1u.
			if intLiteralTyped(x.Y) {
				return rvCallee{}, false
			}
			return rvCallee{pos: x.P}, true
		case syntax.LT, syntax.GT, syntax.LE, syntax.GE:
			return rvCallee{pos: x.P}, true
		case syntax.NOT_IN:
			return rvCallee{known: true, status: types.ReturnMustUse, name: "not", pos: x.P}, true
		}
		name, ok := binaryOpNames[x.Op]
		if !ok && (x.Op == syntax.UNTIL || x.Op == syntax.DOWN_TO || x.Op == syntax.STEP) {
			name, ok = x.Op.String(), true
		}
		if !ok {
			return rvCallee{}, false
		}
		cl := rvCallee{known: true, status: types.ReturnMustUse, name: name, pos: x.P}
		// kc calls IntRange's constructor for Int..Int.
		if x.Call != nil && x.Call.Sym != nil && x.Call.Sym.Name != "<init>" {
			cl.status, cl.name = c.returnValueOf(x.Call.Sym), x.Call.Sym.Name
		}
		return cl, true
	case *syntax.Unary:
		name, ok := unaryOpNames[x.Op]
		if !ok || x.Stmts != nil {
			return rvCallee{}, false
		}
		cl := rvCallee{known: true, status: types.ReturnMustUse, name: name, pos: x.P}
		if x.Call != nil && x.Call.Sym != nil {
			cl.status, cl.name = c.returnValueOf(x.Call.Sym), x.Call.Sym.Name
		}
		return cl, true
	case *syntax.Index:
		cl := rvCallee{known: true, status: types.ReturnMustUse, name: "get", pos: syntax.StartPos(x)}
		if x.Call != nil && x.Call.Sym != nil {
			cl.status, cl.name = c.returnValueOf(x.Call.Sym), x.Call.Sym.Name
		}
		return cl, true
	case *syntax.IntLit:
		// The parser folds -1L into a literal, which kotlinc calls
		// unaryMinus on: see pureExpr.
		return rvCallee{known: true, status: types.ReturnMustUse, name: "unaryMinus", pos: x.P}, true
	case *syntax.Member:
		if x.Call != nil {
			cl, ok := c.rvCall(x.Call)
			cl.pos = x.P
			return cl, ok
		}
		if x.Object != nil {
			return rvCallee{}, false
		}
		cl := rvCallee{known: true, name: x.Name, pos: x.P}
		switch {
		case x.Builtin == types.IsInitialized:
			cl.status = types.ReturnMustUse // the standard library's ::x.isInitialized
		case x.Prop != nil:
			cl.status, cl.entry = x.Prop.ReturnValue, rvEnumEntry(x.Prop)
		case x.Field != nil:
			cl.status, cl.entry = x.Field.ReturnValue, rvEnumEntry(x.Field)
		case x.Getter != nil:
			cl.status = c.returnValueOf(x.Getter)
			if x.Name == "entries" && x.Getter.Static && x.Getter.Owner != nil && x.Getter.Owner.Entries != nil {
				cl.status = types.ReturnMustUse // an enum's synthesized entries
			}
		case x.Builtin != types.NotBuiltin:
			cl.status = types.ReturnMustUse // a member of a built-in type
		default:
			return rvCallee{}, false
		}
		return cl, true
	case *syntax.Ident:
		if x.Call != nil {
			cl, ok := c.rvCall(x.Call)
			cl.pos = x.P
			return cl, ok
		}
		if x.Member != nil {
			cl, ok := c.rvCalleeOf(x.Member)
			cl.pos = x.P
			return cl, ok
		}
		cl := rvCallee{known: true, name: x.Name, pos: x.P}
		switch {
		case x.Getter != nil:
			cl.status = c.returnValueOf(x.Getter)
		case x.Sym != nil && (x.Sym.Kind == types.Global || x.Sym.Kind == types.Prop || x.Sym.Kind == types.Static):
			cl.status, cl.entry = x.Sym.ReturnValue, rvEnumEntry(x.Sym)
		default:
			return rvCallee{}, false
		}
		return cl, true
	case *syntax.StringLit:
		return rvCallee{pos: syntax.StartPos(x)}, true
	case *syntax.ObjectExpr:
		// An object literal, at object.
		return rvCallee{pos: x.P}, true
	case *syntax.ClassLit:
		// x::class of an expression with an effect.
		if x.X == nil {
			return rvCallee{}, false
		}
		return rvCallee{pos: syntax.StartPos(x.X)}, true
	}
	return rvCallee{}, false
}

// intLiteralTyped reports whether x has an integer literal type to
// kotlinc: it is an integer literal without an L suffix, or a sign or
// arithmetic of such literals.
func intLiteralTyped(x syntax.Expr) bool {
	switch x := unchecked(x).(type) {
	case *syntax.IntLit:
		return !x.Long || x.Unsigned
	case *syntax.Unary:
		return (x.Op == syntax.MINUS || x.Op == syntax.PLUS) && intLiteralTyped(x.X)
	case *syntax.Binary:
		switch x.Op {
		case syntax.PLUS, syntax.MINUS, syntax.STAR, syntax.SLASH, syntax.PERCENT:
			return intLiteralTyped(x.X) && intLiteralTyped(x.Y)
		}
	}
	return false
}

// rvEnumEntry reports whether v is an entry of an enum class.
func rvEnumEntry(v *types.VarSym) bool {
	return v.Kind == types.Static && v.Owner != nil && v.Owner.Entries != nil && slices.Contains(v.Owner.Entries, v.Name)
}

// rvCall returns what call x calls.
func (c *Checker) rvCall(x *syntax.Call) (rvCallee, bool) {
	if x.Value != nil {
		return rvCallee{}, false
	}
	cl := rvCallee{known: true, pos: syntax.StartPos(x)}
	switch f := x.Fun.(type) {
	case *syntax.Ident:
		cl.name, cl.pos = f.Name, f.P
	case *syntax.Member:
		cl.name, cl.pos = f.Name, f.P
	}
	f := x.Sym
	switch {
	case x.Invoke && (f == nil || f.Owner == nil || f.Owner.Func || f.Owner.KotlinName == ""):
		// A value of a function type, whose invoke is must-use.
		cl.name, cl.status = "invoke", types.ReturnMustUse
		if f != nil && f.Owner != nil && !f.Owner.Func && f.ReturnValue != types.ReturnUnspecified {
			cl.status = f.ReturnValue
		}
		return cl, true
	case x.Ctor != nil:
		cl.name = simpleName(x.Ctor)
		cl.status = c.returnValueOf(f)
		return cl, true
	case f != nil && f.Name == "invoke" && f.Owner != nil && f.Owner.Func:
		// f.invoke() of a value of a function type.
		cl.status = types.ReturnMustUse
		return cl, true
	case f != nil:
		if x.Invoke {
			cl.name = f.Name
		} else if cl.name == "" {
			cl.name = f.Name
		}
		cl.status = c.returnValueOf(f)
		if f.Builtin != types.NotBuiltin && f.Owner == nil && f.ReturnValue == types.ReturnUnspecified {
			cl.status = c.builtinReturnValue(cl.name)
		}
		return cl, true
	case x.Builtin != types.NotBuiltin:
		cl.status = c.builtinReturnValue(cl.name)
		return cl, true
	}
	return rvCallee{}, false
}

// builtinReturnValue returns the status of a function of the standard
// library that kc calls as a built-in, by its name: must-use but for
// those that return Unit or Nothing, which needn't be used anyway.
func (c *Checker) builtinReturnValue(name string) types.ReturnValue {
	for _, pkg := range []string{"kotlin", "kotlin.collections", "kotlin.text", "kotlin.io"} {
		for _, f := range c.u.ext.pkgFuns(pkg, name) {
			return f.ReturnValue
		}
	}
	return types.ReturnMustUse
}

// coercedReference reports a callable reference l whose function type
// returns Unit, where the function it names returns a value that must
// be used: RETURN_VALUE_NOT_USED_COERCION.
func (c *Checker) coercedReference(l *syntax.Lambda) {
	if l.Ref == nil || l.Body == nil {
		return
	}
	t := l.Type()
	if t.K != types.Class || t.C == nil || !t.C.Func && !isKFunction(t.C) || t.A == nil || len(t.A.List) == 0 {
		return
	}
	if r := t.A.List[len(t.A.List)-1].T; r.K != types.Unit || r.N {
		return
	}
	cl, ret, found := c.rvRefTarget(l)
	if !found || ret.K == types.Invalid || rvIgnorableType(ret) {
		return
	}
	if !cl.entry && cl.status != types.ReturnMustUse {
		return
	}
	cl.pos = l.P
	cl.pos.Col += 2 // the name, after ::
	c.reportUnusedReturnValue(cl, true)
}

// rvRefTarget returns what callable reference l calls, and its result type.
func (c *Checker) rvRefTarget(l *syntax.Lambda) (cl rvCallee, ret types.Type, found bool) {
	walkNode(l.Body, func(n any) bool {
		if found {
			return false
		}
		if call, ok := n.(*syntax.Call); ok && call.FromRef {
			cl, found = c.rvCall(call)
			if call.Sym != nil {
				ret = call.Sym.Ret
				if call.Ctor != nil {
					ret = types.ClassType(call.Ctor)
				}
			}
			if ret.K == types.Invalid {
				ret = call.Type() // a built-in's
			}
			return false
		}
		return true
	})
	return cl, ret, found
}

// isKFunction reports whether cls is kotlin.reflect.KFunctionN.
func isKFunction(cls *types.ClassSym) bool {
	n := cls.KotlinName
	if n == "" {
		n = cls.Name
	}
	return len(n) > len("kotlin/reflect/KFunction") && n[:len("kotlin/reflect/KFunction")] == "kotlin/reflect/KFunction"
}

// isKProperty reports whether cls is one of kotlin.reflect's property
// types, KProperty1 or KMutableProperty0.
func isKProperty(cls *types.ClassSym) bool {
	n := cls.KotlinName
	if n == "" {
		n = cls.Name
	}
	for _, p := range []string{"kotlin/reflect/KProperty", "kotlin/reflect/KMutableProperty"} {
		if len(n) > len(p) && n[:len(p)] == p {
			return true
		}
	}
	return false
}

// returnValueChecks warns, with the checker enabled and warn set, of
// the overrides of ignorable functions that are must-use
// (OVERRIDING_IGNORABLE_WITH_MUST_USE).
func (c *Checker) returnValueChecks(warn bool) {
	if c.u.returnValues == ReturnValueDisable || !warn {
		return
	}
	for _, d := range c.classes {
		c.ignorableOverrides(d)
	}
	walkCode(c.file.Decls, func(n any) bool {
		switch n := n.(type) {
		case *syntax.LocalClass:
			c.ignorableOverrides(n.Decl)
		case *syntax.ObjectExpr:
			c.ignorableOverrides(n.Decl)
		}
		return true
	})
}

// ignorableOverrides warns of the must-use overrides in class d of
// ignorable functions and properties of its supertypes.
func (c *Checker) ignorableOverrides(d *syntax.ClassDecl) {
	if d == nil || d.Sym == nil || c.u.rvDone[[2]any{"overrides", d}] {
		return
	}
	c.u.rvDone[[2]any{"overrides", d}] = true
	report := func(p syntax.Pos, name string, parent *types.ClassSym) {
		c.warnf(p, "OVERRIDING_IGNORABLE_WITH_MUST_USE",
			"method '%s' is located in a scope marked as '@MustUseReturnValues', but marked as '@IgnorableReturnValue' in parent type '%s' or its supertypes. Overriding ignorable methods with must-use methods is a semantically incorrect change. Consider marking '%s' as '@IgnorableReturnValue'",
			name, fqName(parent), name)
	}
	for _, m := range d.Members {
		switch m := m.(type) {
		case *syntax.FunDecl:
			f := m.Sym
			if !m.Override || f == nil || f.ReturnValue != types.ReturnMustUse || rvIgnorableType(f.Ret) {
				continue
			}
			for _, g := range c.overridden(d.Sym, f) {
				if c.returnValueOf(g) == types.ReturnIgnorable {
					report(cmp.Or(m.NameP, m.P), m.Name, g.Owner)
					break
				}
			}
		case *syntax.PropDecl:
			p := m.Sym
			if !m.Override || p == nil || p.ReturnValue != types.ReturnMustUse || rvIgnorableType(p.Type) {
				continue
			}
			for _, sp := range c.overriddenProps(d.Sym, p) {
				if sp.rv == types.ReturnIgnorable {
					report(cmp.Or(m.NameP, m.P), m.Name, sp.owner)
					break
				}
			}
		}
	}
}
