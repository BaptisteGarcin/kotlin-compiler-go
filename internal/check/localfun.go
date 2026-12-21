package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// localCall is a call of a local function: the lambdas and local
// functions between the function's declaration and the call must capture
// what the function captures, since the call passes it along.
type localCall struct {
	frame *syntax.Lambda   // the callee's
	chain []*syntax.Lambda // the frames the call is in, below the declaration
}

// localFun checks a local function's declaration. Its body is checked
// like a lambda's, in a frame of its own on the lambda stack, so that the
// locals and the this it uses from the enclosing code are recorded as its
// captures. return returns from it, and break and continue can't leave
// it.
func (c *Checker) localFun(s *syntax.LocalFun) {
	d := s.Decl
	c.localAnnotations(d.Annotations, localFunSite)
	n := len(c.errs)
	c.synchronized(&d.Modifiers, nil, "", d.Inline, d.Suspend)
	c.dropRepeatedErrors(n)
	c.localTypeParamAnnotations(d.TypeParams)
	for _, p := range d.Params {
		c.localAnnotations(p.Annotations, paramSite)
	}
	sym := &types.FunSym{Name: d.Name, Decl: s, Operator: d.Operator, Infix: d.Infix}
	sym.Suspend = d.Suspend && c.coroutines(d.P)
	d.Sym = sym
	// Suppressed, the error leaves a local inline function, which kotlinc
	// then compiles, as a plain local function.
	suppressInline := c.suppressLocalInline || suppresses(d.Annotations, "NOT_YET_SUPPORTED_LOCAL_INLINE_FUNCTION")
	switch {
	case d.Open, d.Abstract, d.Override, d.Final:
		c.errorf(d.P, "WRONG_MODIFIER_TARGET", "modifiers open, abstract, override and final are not applicable to local functions")
	case d.Inline && suppressInline:
		d.Inline = false
	case d.Inline:
		c.errorf(d.P, "NOT_YET_SUPPORTED_LOCAL_INLINE_FUNCTION", "local inline functions are not yet supported")
		if c.inInlineFun {
			c.errorf(d.P, "NOT_YET_SUPPORTED_IN_INLINE", "local functions are not yet supported in inline functions")
		}
	case c.inInlineFun:
		c.errorf(d.P, "NOT_YET_SUPPORTED_IN_INLINE", "local functions are not yet supported in inline functions")
	}
	c.composeFun(d, nil)
	if d.External {
		// A native method of the enclosing class, as kotlinc writes it:
		// without a body, it captures nothing. An interface can't have
		// native methods, though kotlinc writes one there, which the JVM
		// refuses to load.
		bodyless := d.Body == nil && d.ExprBody == nil
		if c.cls != nil && c.cls.Interface && c.cls.JVMDefault {
			c.unsupported(d.ExternalP, "local external function in interface", "local external functions in interfaces are not supported")
		} else {
			sym.External = c.external(d, nil, false, d.P) && bodyless
		}
	}
	if c.localCalls == nil {
		c.localCalls = new([]localCall)
	}
	saved := c.state
	c.suppressLocalInline = suppressInline
	sym.TypeParams = c.declareTypeParams(d.TypeParams, sym, false)
	s.Outer = saved.tparams
	c.tparams = append(slices.Clone(sym.TypeParams), saved.tparams...)
	c.resolveBounds(d.TypeParams)
	if d.Recv != nil {
		c.declareRecv(d) // a local extension function
	}
	c.declareContexts(d, sym)
	c.paramClashes(d.Contexts, d.Params)
	for _, p := range d.Params {
		p.Sym = c.paramSym(p, c.resolveType(p.Type), p)
		sym.Params = append(sym.Params, p.Sym)
	}
	c.inlineDecl(d, true)
	c.checkVarargs(d.Params)
	switch {
	case d.Ret != nil:
		sym.Ret, sym.Resolved = c.resolveType(d.Ret), true
	case d.ExprBody == nil:
		sym.Ret, sym.Resolved = types.UnitType, true
	default:
		sym.Ret = types.InvalidType // inferred from the body, below
	}
	// Declared before its body, so that it can call itself.
	if other := declareLocalFun(saved.scope, sym); other != nil {
		od := other.Decl.(*syntax.LocalFun).Decl
		if !c.done[od] {
			c.done[od] = true // reported once
			c.errorf(od.P, "CONFLICTING_OVERLOADS", "conflicting overloads: %s", d.Name)
		}
		c.errorf(d.P, "CONFLICTING_OVERLOADS", "conflicting overloads: %s", d.Name)
	} else {
		c.localCtorConflicts(sym, d, saved.scope)
		c.localShadowing(saved.scope, sym, d)
	}

	frame := &syntax.Lambda{}
	frame.P = d.P
	s.Frame = frame
	if c.frameNodes == nil {
		c.frameNodes = map[*syntax.Lambda]any{}
	}
	c.frameNodes[frame] = s
	c.lambdas = append(c.lambdas[:len(c.lambdas):len(c.lambdas)], frame)
	c.lrets = append(c.lrets[:len(c.lrets):len(c.lrets)], &lambdaResult{})
	c.base = len(c.lambdas)
	c.scope = &scope{parent: saved.scope, depth: len(c.lambdas)}
	switch {
	case saved.fnName != "":
		c.fnName = saved.fnName + "$" + d.Name
	case saved.fn != nil && saved.fn.Name != "" && !strings.HasPrefix(saved.fn.Name, "<"):
		c.fnName = saved.fn.Name + "$" + d.Name
	default:
		c.fnName = d.Name
	}
	c.outerSuspend = c.inCoroutine()
	c.fn, c.retType, c.retAllowed = sym, sym.Ret, sym.Resolved
	c.declName = ""
	declareNamedContexts(c.scope, d)
	c.pushContexts(sym.Contexts, d) // the receiver is nearer
	if d.RecvSym != nil {
		c.recvs = append(c.recvs[:len(c.recvs):len(c.recvs)], implicitRecv{sym: d.RecvSym, label: d.Name, depth: len(c.lambdas), owner: d})
	}
	if sym.Suspend {
		d.Continuation = c.anonName()
	}
	c.loopsOutside = c.loopsOutside || len(c.loops) > 0
	c.loops, c.ctorArgs, c.allowRange = nil, false, false
	// A default value can use the parameters before it, and what the
	// enclosing code can.
	// Nor those of a default value it is in, nor the ones after it.
	outerUninit := c.uninitParams
	for i, p := range d.Params {
		if p.Default != nil {
			c.uninitParams = append(slices.Clip(d.Params[i:]), outerUninit...)
			c.assignable(c.value(p.Default, p.Sym.Type), p.Sym.Type, mismatchPos(p.Default), "INITIALIZER_TYPE_MISMATCH")
			c.uninitParams = outerUninit
		}
		c.scope.shadow(p.Sym)
		c.scope.declare(p.Sym)
	}
	switch {
	case d.Body == nil && d.ExprBody == nil:
		// external
	case d.Body != nil:
		t := c.block(d.Body, noWant, false)
		if sym.Ret.K != types.Unit && (sym.Ret.K != types.Invalid || placeholderRet(d)) && t.K != types.Nothing {
			c.errorf(closing(d.Body), "NO_RETURN_IN_FUNCTION_WITH_BLOCK_BODY", "missing return statement in function '%s'", d.Name)
		}
	case sym.Resolved:
		c.assignable(c.checkedValue(d.ExprBody, "RETURN_TYPE_MISMATCH", func() types.Type { return c.returnValue(d.ExprBody, sym.Ret) }), sym.Ret, syntax.StartPos(d.ExprBody), "RETURN_TYPE_MISMATCH")
	default:
		sym.InProgress = true
		rets := []exprRet{}
		c.exprRets = &rets
		t := c.safeUnit(d.ExprBody, types.ApproxFlexNothing(c.expr(d.ExprBody, noWant)))
		defer c.checkExprReturns(rets, t)
		if t.K == types.Range {
			c.errorf(d.ExprBody.Pos(), "", "ranges are only supported in 'for' loops and 'in' checks")
			t = types.InvalidType
		}
		sym.Ret, sym.Resolved, sym.InProgress = t, true, false
		c.implicitNothingRet(d)
	}
	if d.Tailrec {
		c.tailCalls(d)
	}
	if sym.Composable {
		c.composeFunFlow(d)
	}
	c.state = saved
	if a := d.Find("", "JvmExposeBoxed"); a != nil {
		// Which can't expose it, and may be useless besides.
		e := exposedFun{ret: sym.Ret, contexts: sym.Contexts}
		for _, p := range sym.Params {
			e.params = append(e.params, p.Type)
		}
		if sym.Ext {
			e.recv = sym.Recv
		}
		c.uselessExposeBoxed(a, e)
	}
	c.propagateCaptures()
}

// callLocal checks a call of one of the local functions fs, declared in
// a scope at the given depth.
func (c *Checker) callLocal(x *syntax.Call, fs []*types.FunSym, depth int, want types.Type, sink *system) types.Type {
	// A function whose return type isn't known yet, as one that calls
	// itself, is an error only if it could take the call: fun foo() =
	// foo("K") calls another foo.
	var ok []*types.FunSym
	for _, f := range fs {
		if f.Resolved {
			ok = append(ok, f)
			continue
		}
		if _, fits := mapArgs(f, x); fits || len(fs) == 1 {
			c.errorf(x.P, "TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "type checking has run into a recursive problem: '%s' needs an explicit return type", f.Name)
			c.args(x, nil)
			return types.InvalidType
		}
	}
	t := c.resolve(x, methodCallees(ok, nil), want, sink)
	if x.Sym != nil {
		if lf, ok := x.Sym.Decl.(*syntax.LocalFun); ok && c.localCalls != nil {
			chain := slices.Clone(c.lambdas[min(depth, len(c.lambdas)):])
			c.addLocalCall(localCall{lf.Frame, chain})
		}
	}
	return t
}

// propagateCaptures makes the frames that local function calls are in
// capture what the called functions capture, until nothing changes: a
// function's captures can grow after a call of it, when it calls itself
// from a lambda or calls another local function that does.
func (c *Checker) propagateCaptures() {
	if c.localCalls == nil {
		return
	}
	for changed := true; changed; {
		changed = false
		for _, lc := range *c.localCalls {
			var outer *types.VarSym // the innermost object expression's, in its code
			for _, l := range lc.chain {
				if l.Outer != nil {
					outer = l.Outer
				}
				if l.Inline || l == lc.frame {
					continue
				}
				for _, v := range lc.frame.Captures {
					if !slices.Contains(l.Captures, v) {
						c.addCapture(l, v)
						changed = true
					}
				}
				if lc.frame.This && !l.This {
					c.setThis(l)
					changed = true
				}
				if lc.frame.This && outer != nil && !slices.Contains(l.Captures, outer) {
					// From an object expression's code: the enclosing
					// class's this is its capture, and its lambdas'.
					c.addCapture(l, outer)
					changed = true
				}
			}
		}
	}
}

// localExtCall records a call of local extension function lf, as
// callLocal records the others': the frames between its declaration and
// the call capture what it captures.
func (c *Checker) localExtCall(lf *syntax.LocalFun) {
	depth := -1
	for sc := c.scope; sc != nil && depth < 0; sc = sc.parent {
		for _, f := range sc.funs {
			if f == lf.Decl.Sym {
				depth = sc.depth
			}
		}
	}
	if depth < 0 {
		return // in its own body, before its scope has it
	}
	chain := slices.Clone(c.lambdas[min(depth, len(c.lambdas)):])
	c.addLocalCall(localCall{lf.Frame, chain})
}

// localExts returns the local extension functions named name in scope,
// innermost first.
func (c *Checker) localExts(name string) []*types.FunSym {
	var out []*types.FunSym
	for sc := c.scope; sc != nil; sc = sc.parent {
		for _, f := range sc.funs {
			if f.Ext && f.Name == name {
				out = append(out, f)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// localExtLevels returns the local extension functions named name in
// scope, by scope, the innermost first.
func (c *Checker) localExtLevels(name string) [][]*types.FunSym {
	var out [][]*types.FunSym
	for sc := c.scope; sc != nil; sc = sc.parent {
		var level []*types.FunSym
		for _, f := range sc.funs {
			if f.Ext && f.Name == name {
				level = append(level, f)
			}
		}
		if len(level) > 0 {
			out = append(out, level)
		}
	}
	return out
}

// declareLocalFun declares local function f in scope s, unless s has one
// with the same signature, which it returns: the same parameters, and
// the same receiver, as kotlinc tells local functions apart by it too.
// conflictReported keys c.done with a declaration reported as conflicting.
type conflictReported struct{ decl any }

// localCtorConflicts reports local function sym, declared by d, and the
// constructors of a local class of its name declared before it in scope
// s that have its signature: a call couldn't tell them apart.
func (c *Checker) localCtorConflicts(sym *types.FunSym, d *syntax.FunDecl, s *scope) {
	if sym.Ext {
		return
	}
	fo := funOverload(c, sym, d.P, d)
	reported := false
	for _, cls := range s.classes {
		cd, ok := cls.Decl.(*syntax.ClassDecl)
		if !ok || cd.Name != d.Name || !ctorScoped(cd) {
			continue
		}
		own, _ := localOwnParams(cls)
		for _, ctor := range userCtors(cls) {
			pos := cd.P
			if sc, ok := ctor.Decl.(*syntax.SecondaryCtor); ok {
				pos = sc.P
			}
			co := funOverload(c, ctor, pos, ctor.Decl)
			co.tparams = own
			if !sameSignature(&fo, &co) {
				continue
			}
			if k := (conflictReported{ctor.Decl}); !c.done[k] {
				c.done[k] = true
				c.errorf(pos, "CONFLICTING_OVERLOADS", "conflicting overloads: %s", d.Name)
			}
			if !reported {
				reported = true
				c.errorf(d.P, "CONFLICTING_OVERLOADS", "conflicting overloads: %s", d.Name)
			}
		}
	}
}

// localClassConflicts reports local class d and the local classes and
// typealiases of its name declared before it in scope s, as K2's
// REDECLARATION, and the constructors of such classes with the same
// signature as d's, as CONFLICTING_OVERLOADS.
func (c *Checker) localClassConflicts(d *syntax.ClassDecl, s *scope) {
	if d.Sym == nil || d.Name == noName {
		return
	}
	for _, a := range s.aliases {
		if a.Name == d.Name {
			c.localRedeclaration(d.P, d.Name)
			c.localRedeclaration(a.Decl.(*syntax.TypeAliasDecl).P, d.Name)
		}
	}
	ctorPos := func(cd *syntax.ClassDecl, ctor *types.FunSym) syntax.Pos {
		if sc, ok := ctor.Decl.(*syntax.SecondaryCtor); ok {
			return sc.P
		}
		return cd.P
	}
	for _, cls := range s.classes {
		od, ok := cls.Decl.(*syntax.ClassDecl)
		if !ok || cls == d.Sym || od.Name != d.Name {
			continue
		}
		c.localRedeclaration(d.P, d.Name)
		c.localRedeclaration(od.P, d.Name)
		if !ctorScoped(d) || !ctorScoped(od) {
			continue
		}
		ownA, _ := localOwnParams(d.Sym)
		ownB, _ := localOwnParams(cls)
		for _, a := range userCtors(d.Sym) {
			ao := funOverload(c, a, ctorPos(d, a), a.Decl)
			ao.tparams = ownA
			for _, b := range userCtors(cls) {
				bo := funOverload(c, b, ctorPos(od, b), b.Decl)
				bo.tparams = ownB
				if !sameSignature(&ao, &bo) {
					continue
				}
				for _, o := range []*overload{&ao, &bo} {
					if !c.hasErrorAt(o.pos, "conflicting overloads") {
						c.errorf(o.pos, "CONFLICTING_OVERLOADS", "conflicting overloads: %s", d.Name)
					}
				}
			}
		}
	}
}

func declareLocalFun(s *scope, f *types.FunSym) *types.FunSym {
	k := localKey(f)
	for _, g := range s.funs {
		if g.Name == f.Name && localKey(g) == k && sameReceiver(g, f) {
			return g
		}
	}
	s.funs = append(s.funs, f)
	return nil
}

// sameReceiver reports whether functions f and g are both extensions of
// the same type, or neither is, with their type parameters by position.
func sameReceiver(f, g *types.FunSym) bool {
	if f.Ext != g.Ext {
		return false
	}
	if !f.Ext {
		return true
	}
	if len(f.TypeParams) != len(g.TypeParams) {
		return false
	}
	s := types.Subst{}
	for i, p := range g.TypeParams {
		s[p] = types.Arg{T: types.ParamType(f.TypeParams[i])}
	}
	return f.Recv == s.Apply(g.Recv)
}

// placeholderRet reports whether d's return type is written as a
// placeholder, fun f(): _, which is reported and is an error type, but
// whose missing return FIR reports all the same.
func placeholderRet(d *syntax.FunDecl) bool {
	return d.Ret != nil && d.Ret.Placeholder
}
