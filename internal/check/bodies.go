package check

import (
	"reflect"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// checkBodies checks everything not already checked during inference.
func (c *Checker) checkBodies() {
	c.keepSubsts = true
	defer func() {
		c.keepSubsts, c.substs = false, nil
		for l, r := range c.pclaKept {
			if slices.ContainsFunc(r.checks, func(k pclaCheck) bool { return k.l == l }) {
				c.errorf(l.P, "", "internal error: the check of a builder's lambda was never committed")
			}
		}
	}()
	c.allAnnotations()
	c.exprTypeAliases()
	if c.u.kotlinPackage && (c.file.Package == "kotlin" || strings.HasPrefix(c.file.Package, "kotlin.")) {
		c.errorf(c.file.PackageP, "KOTLIN_PACKAGE_USAGE", "only the Kotlin standard library is allowed to use the 'kotlin' package")
	}
	done := c.u.ctx.Done()
	for _, d := range c.file.Decls {
		if cancelled(done) {
			return
		}
		switch d := d.(type) {
		case *syntax.FunDecl:
			c.checkDefaults(d.Params, nil, d.Sym)
			if !c.done[d] && (d.Body != nil || d.ExprBody != nil) {
				c.checkFun(d, nil)
			}
		case *syntax.PropDecl:
			c.checkProp(d, nil)
		}
		// Those outside blocks: val l: Labeler = { ... }.
		c.placeSAMObjects(reflect.ValueOf(d))
	}
	c.fileAssignment(c.file.Decls)
	for _, d := range c.classes {
		if cancelled(done) {
			return
		}
		c.checkClass(d)
		c.placeSAMObjects(reflect.ValueOf(d))
	}
	c.unplacedSAMObjects()
	c.settleSAMImpls()
	c.propRefs()
	c.inlineFileChecks()
	c.inlinedLambdaAnnotations()
	c.indyLambdaAnnotations()
	c.serializableLambdaAnnotations()
	c.typeAnnotations()
	c.metroIntrinsics()
}

// inlinedLambdaAnnotations reports the annotations of lambdas passed to
// inline functions' inline parameters that are kept in class files,
// where an inlined lambda has none of its own to keep them in.
func (c *Checker) inlinedLambdaAnnotations() {
	for n, as := range c.file.Annotated {
		l, ok := n.(*syntax.Lambda)
		if !ok || l.Ref != nil || l.Anon || !l.InlineArg {
			continue
		}
		for i := range as {
			if typeUseAnnotations(as[i:i+1]) == nil {
				continue // Compose's @Composable, which its plugin reads
			}
			if cls := c.lookupClass(as[i].Name); cls != nil && cls.Annotation && cls.Retention != types.RetentionSource {
				c.errorf(as[i].P, "NON_SOURCE_ANNOTATION_ON_INLINED_LAMBDA_EXPRESSION", "the lambda expression here is an inlined argument, so this annotation cannot be stored anywhere")
			}
		}
	}
}

// checkSignatures is checkBodies for Options.Signatures: the annotations
// of the file, its declarations and the types they name, and the
// annotation classes, whose parameters' default values are part of what
// they declare.
func (c *Checker) checkSignatures() {
	c.annotations(c.file.Annotations, nil, fileSite)
	for _, d := range c.file.Decls {
		c.declAnnotations(d, nil)
	}
	for _, d := range c.classes {
		if d.Sym != nil && d.Sym.Outer == nil {
			continue
		}
		c.declAnnotations(d, d.Sym.Outer)
	}
	for _, d := range c.classes {
		if d.Annotation {
			c.checkClass(d)
		}
	}
	for _, d := range c.file.Decls {
		c.localDeclAnnotations(d, nil)
	}
	for _, d := range c.classes {
		for _, m := range d.Members {
			c.localDeclAnnotations(m, d.Sym)
		}
	}
	c.typeAnnotations()
}

// localDeclAnnotations checks, for checkSignatures, the annotations of
// the local declarations written directly in the body of function,
// constructor or property d, a member of class owner (nil at top level),
// and resolves the local variables' written types: what an Analysis API
// client lists as its declarations.
func (c *Checker) localDeclAnnotations(d syntax.Decl, owner *types.ClassSym) {
	switch d := d.(type) {
	case *syntax.FunDecl:
		c.localStmtAnnotations(d.Body, d.Sym, owner)
	case *syntax.SecondaryCtor:
		c.localStmtAnnotations(d.Body, d.Sym, owner)
	case *syntax.PropDecl:
		for _, a := range []*syntax.FunDecl{d.Getter, d.Setter} {
			if a != nil {
				c.localStmtAnnotations(a.Body, a.Sym, owner)
			}
		}
	}
}

// localStmtAnnotations checks the annotations of the local variables,
// functions and classes among the statements of body, function f's (if
// known) of class owner, and resolves the variables' written types where
// the body wasn't checked. They are resolved where the function is, with
// the local classes declared before them, and a class's own annotations
// with it, in scope: each a symbol with only its name, which is what a
// class literal or a type needs of it.
func (c *Checker) localStmtAnnotations(body *syntax.Block, f *types.FunSym, owner *types.ClassSym) {
	if body == nil {
		return
	}
	var tparams []*types.TypeParamSym
	if f != nil {
		tparams = funTypeParams(f, owner)
	} else if owner != nil {
		tparams = owner.TypeParams
	}
	var classes []*types.ClassSym
	for _, s := range body.Stmts {
		if lc, ok := s.(*syntax.LocalClass); ok && lc.Decl.Sym == nil {
			d := lc.Decl
			classes = append(classes, &types.ClassSym{Name: d.Name, Decl: d, Local: true, Final: true,
				Interface: d.Interface, Object: d.Object, Annotation: d.Annotation, File: c.file.Class()})
		}
		c.state = state{scope: &scope{classes: slices.Clip(classes)}, cls: owner, tparams: tparams}
		switch s := s.(type) {
		case *syntax.VarStmt:
			c.annotatedNode(s, localVarSite)
			if s.Sym == nil && s.Type != nil {
				c.resolveType(s.Type)
			}
		case *syntax.Destructure:
			c.annotatedNode(s, localVarSite)
			for _, as := range s.Annotations {
				c.localAnnotations(as, localVarSite)
			}
			if s.Stmts == nil {
				for _, t := range s.Types {
					if t != nil {
						c.resolveType(t)
					}
				}
			}
		case *syntax.LocalFun:
			c.localAnnotations(s.Decl.Annotations, localFunSite)
		case *syntax.LocalClass:
			c.localAnnotations(s.Annotations, classSite(s.Decl))
		}
	}
}

// checkClass checks a class's code: its constructors' calls, property
// initializers, init blocks and members' bodies.
func (c *Checker) checkClass(d *syntax.ClassDecl) {
	{
		c.checkInheritance(d)
		if c.pclaRun() != nil && pclaOpenClass(d) {
			// The bridges its members need are decided from their
			// types: again once they are inferred. The errors are those
			// of the types as written, as in K2, which checks an
			// override before the builder's variables are fixed.
			c.pclaDefer(func(types.Subst) {
				n := len(c.errs)
				pclaResetBridges(d)
				c.checkInheritance(d)
				c.errs = c.errs[:n]
			})
		}
		c.equalityBoundOverrides(d)
		c.classRules(d)
		c.copyVisibilityWillChange(d)
		c.copyVisibilityAnnotations(d)
		c.openMembers(d)
		if d.Interface {
			c.methodsOfAny(d)
		}
		if d.Fun {
			c.checkFunInterface(d)
		}
		for _, e := range d.Entries {
			if e.Body != nil {
				continue // its class's superclass constructor call
			}
			// An entry calls the enum's constructor. Its arguments see the
			// enum's nested classes and entries, but not this. Codegen
			// evaluates them first if they have a try.
			c.state = state{scope: &scope{}, tparams: d.Sym.TypeParams, staticCls: d.Sym}
			c.lookupCls = d.Sym
			e.Call.Ctor = d.Sym
			var cands []callee
			for _, f := range userCtors(d.Sym) {
				cands = append(cands, callee{f: f})
			}
			c.delegCall = e.Call
			c.resolve(e.Call, cands, noWant, nil)
			c.lookupCls = nil
		}
		params := make([]*syntax.Param, len(d.CtorParams))
		for i, cp := range d.CtorParams {
			params[i] = &cp.Param
		}
		if d.Ctor != nil {
			c.checkDefaults(params, d.Sym, d.Ctor)
		}
		if d.SuperCall == nil && d.HasPrimary && c.errorSupers[d] {
			c.errorSuperArgs(d)
		}
		if c.noPrimaryCalls[d] != nil {
			c.noPrimarySuperArgs(d)
		}
		if d.SuperCall != nil {
			c.superCtor(d)
		}
		c.checkDelegates(d)
		c.checkSecondaries(d)
		for _, m := range d.Members {
			switch m := m.(type) {
			case *syntax.FunDecl:
				c.checkDefaults(m.Params, d.Sym, m.Sym)
				c.tailrecOnVirtual(m, d.Sym)
				if !c.done[m] && (m.Body != nil || m.ExprBody != nil) {
					c.checkFun(m, d.Sym)
				}
			case *syntax.PropDecl:
				c.checkProp(m, d.Sym)
			case *syntax.InitBlock:
				if d.Interface {
					c.errorf(m.P, "ANONYMOUS_INITIALIZER_IN_INTERFACE", "anonymous initializers are not allowed in interfaces")
				}
				c.state = state{scope: c.initScope(d.Sym), cls: d.Sym, this: newThis(d.Sym), tparams: d.Sym.TypeParams, init: true}
				c.inAnon(d.Sym)
				c.block(m.Body, noWant, false)
			}
		}
		c.checkCompanionBlocks(d)
		c.checkOfOverloads(d)
		for _, dl := range d.Delegated {
			if dl.Fun != nil {
				c.checkFun(dl.Fun, d.Sym) // a composable's: see composableDelegated
			}
		}
		c.classAssignment(d)
		c.blockAssignment(d)
		c.initBeforeDecl(d)
	}
}

// checkDefaults checks the default values of a function's or a
// constructor's parameters. Each can use the parameters before it; in a
// method, it can use the class's members too.
func (c *Checker) checkDefaults(params []*syntax.Param, cls *types.ClassSym, f *types.FunSym) {
	s := &scope{}
	ctor := f.Name == "<init>"
	c.state = state{scope: s, tparams: funTypeParams(f, cls), defaultsOf: f}
	if f.CompanionBlock {
		defer c.enterStatic(cls, f.TypeParams)()
	} else if f.CompanionRecv != nil {
		defer c.enterCompanionExt(f.CompanionRecv, f.TypeParams)()
	} else if ctor {
		// A constructor's default values see the class's nested classes
		// and companion, but not this.
		c.staticCls, c.lookupCls = cls, cls
		defer func() { c.lookupCls = nil }()
	} else {
		c.cls, c.this = cls, newThis(cls)
	}
	if d, ok := f.Decl.(*syntax.FunDecl); ok {
		c.recvs, c.ctxs = extRecvs(d), funContexts(d)
		declareNamedContexts(s, d)
	}
	c.inAnon(cls)
	// Those of a default value an object expression's function is in.
	outerUninit := c.uninitParams
	for i, p := range params {
		if p.Default != nil {
			c.defaultParam, c.uninitParams = i, append(slices.Clip(params[i:]), outerUninit...)
			before := len(c.errs)
			c.annotDefault = ctor && cls != nil && cls.Annotation
			c.assignable(c.value(p.Default, p.Sym.Type), p.Sym.Type, mismatchPos(p.Default), "INITIALIZER_TYPE_MISMATCH")
			c.annotDefault = false
			// As K2, past a mismatch of the type too, but for a bare
			// callable reference's: Int = [{}] and Int = s(), not Array<String> = ::skip.
			// So is a literal that doesn't resolve: Int = [].
			// And, with CollectionLiteralsBasedAnnotationResolution, past
			// the errors of a literal's elements that leave its call
			// resolved: an element of a primitive array, which
			// intArrayOf takes or not, IntArray = [{}], and a reference
			// no function takes, [::skip] (not Array<String> = [{}],
			// whose arrayOf<T> doesn't resolve).
			elemErr := func(e *syntax.Error) bool {
				lit, ok := p.Default.(*syntax.Call)
				if !ok || !lit.Literal || !c.clAnnotationResolution() {
					return false
				}
				for _, a := range lit.Args {
					if isRefAt(a, e.Pos) && e.Name == "INAPPLICABLE_CANDIDATE" {
						return true
					}
					if e.Pos == a.Pos() && e.Name == "ARGUMENT_TYPE_MISMATCH" && p.Sym.Type.IsArray() && p.Sym.Type.C != types.ArrayClass {
						return true
					}
				}
				return false
			}
			mismatch := len(c.errs) > before && !isRef(p.Default) && !slices.ContainsFunc(c.errs[before:], func(e *syntax.Error) bool {
				return e.Name != "INITIALIZER_TYPE_MISMATCH" && e.Name != "UNRESOLVED_COLLECTION_LITERAL" && !elemErr(e)
			})
			// Not of a literal inside an array literal, [[]] for an
			// Array<String>, which kotlinc doesn't report as not
			// constant, but inside an annotation's call, Bar([[]]).
			lit := isArrayLiteral(p.Default)
			unresolved := slices.ContainsFunc(c.errs[before:], func(e *syntax.Error) bool {
				return e.Name == "UNRESOLVED_COLLECTION_LITERAL" && (!lit || e.Pos == p.Default.Pos())
			})
			// A this, [this] or this.toString(), whose instance isn't
			// there yet, is never constant (defaultValuesWithConstantsInAnnotation.kt).
			this := slices.ContainsFunc(c.errs[before:], func(e *syntax.Error) bool { return e.Name == "INSTANCE_ACCESS_BEFORE_SUPER_CALL" })
			if ctor && cls != nil && cls.Annotation && (len(c.errs) == before || mismatch || this) && (unresolved || this || c.nonConst(p.Default) != nil) {
				c.errorf(p.Default.Pos(), "ANNOTATION_PARAMETER_DEFAULT_VALUE_MUST_BE_CONSTANT", "default value of annotation parameter must be a compile-time constant")
			}
			c.uninitParams = outerUninit
		}
		s.declare(p.Sym)
	}
}
