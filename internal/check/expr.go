package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// value checks an expression whose value is used.
func (c *Checker) value(x syntax.Expr, want types.Type) types.Type {
	t := c.expr(x, want)
	switch t.K {
	case types.Range:
		c.errorf(x.Pos(), "", "ranges are only supported in 'for' loops and 'in' checks")
		return types.InvalidType
	case types.Unit:
		if want.K != types.Unit {
			t = c.safeUnit(x, t)
		}
	}
	return t
}

// safeUnit returns the type of x, of type t, as a value: a safe call of a
// Unit function, x?.f(), is the Unit object or null, a Unit?.
func (c *Checker) safeUnit(x syntax.Expr, t types.Type) types.Type {
	if u := c.u.ext.class("kotlin/Unit"); t.K == types.Unit && !t.N && u != nil && safeCallOf(x) {
		t = types.ClassType(u).Nullable()
		x.SetType(t)
	}
	return t
}

// returnValue checks x, the value a function returns, expecting want: a
// safe call of a Unit function, x?.f(), is a Unit? there, which kotlinc
// doesn't coerce to a Unit return type: fun f(): Unit = c?.close().
func (c *Checker) returnValue(x syntax.Expr, want types.Type) types.Type {
	defer func(r syntax.Expr) { c.returned = r }(c.returned)
	c.returned = x
	t := c.value(x, want)
	c.unitResultReturn(x, want)
	if want.K == types.Unit && !want.N {
		t = c.safeUnit(x, t)
	}
	return t
}

// unitResultReturn reports x, the value a function returns, if it is a
// lambda whose results, Unit, mismatch the result type of want, as a
// whole too, as K2 does: its type is then a function type that returns
// Unit, which isn't want: { println() } returned for a () -> Int.
func (c *Checker) unitResultReturn(x syntax.Expr, want types.Type) {
	l, ok := x.(*syntax.Lambda)
	if !ok || !c.unitResultLambdas[l] {
		return
	}
	ps, _, ok := funcParts(want.Flex())
	if !ok {
		return
	}
	c.errorf(syntax.StartPos(x), "RETURN_TYPE_MISMATCH", "return type mismatch: expected '%s', actual '%s'", want, c.lambdaType(l, ps, types.UnitType))
}

// safeUnitCall reports whether x, of type t, is a safe call of a Unit
// function, whose value is a Unit?.
func safeUnitCall(x syntax.Expr, t types.Type) bool {
	return safeCallOf(x) && t.K == types.Class && t.N && t.C.Name == "kotlin/Unit"
}

// rangeExpr checks an expression in a position where ranges are allowed.
func (c *Checker) rangeExpr(x syntax.Expr) types.Type {
	c.allowRange = !c.explaining // power-assert shows its value
	return c.expr(c.standalone(x), noWant)
}

func (c *Checker) wantBool(x syntax.Expr) {
	// A subtype of Boolean too: a T : Boolean, or a smart cast to one.
	if t := x.Type().Flex(); t != types.BoolType && t.K != types.Invalid && t.K != types.Nothing && !c.subtype(t, types.BoolType) {
		c.errorf(x.Pos(), "CONDITION_TYPE_MISMATCH", "type mismatch: inferred type is %s but Boolean was expected", t)
	}
}

func (c *Checker) expr(x syntax.Expr, want types.Type) types.Type {
	if c.file.Annotated != nil {
		c.annotatedExpr(x)
	}
	allowRange, sink := c.allowRange, c.sink
	c.allowRange, c.sink = false, nil
	nerrs := len(c.errs)
	t := c.expr1(x, want, allowRange, sink)
	if p, ok := c.file.PropTypeArgs[x]; ok && c.propTypeArgs(x, p, nerrs) {
		// A qualifier of type Unit, as kotlinc has it (uselessPropTypeArgs).
		t = types.UnitType
		x.SetType(t)
	}
	if p := c.u.probe; p != nil && c.file == p.File {
		c.probeAt(x, want)
	}
	switch x := x.(type) {
	case *syntax.Ident:
		c.propShadowed(x)
		c.dslProp(x)
		c.genericLocalRead(x)
		t = c.contextRead(x, t, want)
		if g := readCall(x); g != nil {
			t = c.condReturnsType(g, t)
		}
	case *syntax.Member:
		t = c.contextRead(x, t, want)
		if g := readCall(x); g != nil {
			was := t
			if t = c.condReturnsType(g, t); t != was && isNameRef(x.X) {
				if c.getterRefined == nil {
					c.getterRefined = map[syntax.Expr]types.Type{}
				}
				c.getterRefined[x] = was
			}
		}
	case *syntax.Call:
		t = c.condReturnsType(x, t)
		if m, ok := x.Fun.(*syntax.Member); ok && m.ErrorSafe {
			t = c.errorSafeResult(m, t)
		}
	}
	if m, ok := x.(*syntax.Member); ok && m.ErrorSafe {
		t = c.errorSafeResult(m, t)
	}
	if obj := objectNamed(x); obj != nil && c.objectSyms[obj] != nil && t == types.ClassType(obj) {
		// An object smart cast to a type parameter, Some after Some is T,
		// as K2's stable object value.
		if nt := c.scope.narrowed(c.objectSyms[obj]); nt.IsParam() {
			t = nt
		}
	}
	x.SetType(t)
	c.composeRead(x)
	if c.u.lookups != nil {
		c.noteExpr(x, t)
	}
	return t
}

func (c *Checker) expr1(x syntax.Expr, want types.Type, allowRange bool, sink *system) types.Type {
	switch x := x.(type) {
	case *syntax.Ident:
		return c.ident(x, want)
	case *syntax.Checked:
		return x.T
	case *syntax.ClassLit:
		return c.classLit(x, false)
	case *syntax.Try:
		return c.tryExpr(x, want, true)
	case *syntax.Is:
		return c.isExpr(x)
	case *syntax.As:
		return c.asExpr(x)
	case *syntax.Super:
		c.errorf(x.P, "SUPER_IS_NOT_AN_EXPRESSION", "'super' is not an expression, it can only be used on the left-hand side of a dot ('.')")
		return types.InvalidType
	case *syntax.This:
		return c.thisExpr(x)
	case *syntax.IntLit:
		if x.Unsigned {
			return c.unsignedLit(x, want)
		}
		return intLit(x, x.Val, want)
	case *syntax.DoubleLit:
		return types.DoubleType
	case *syntax.FloatLit:
		return types.FloatType
	case *syntax.CharLit:
		return types.CharType
	case *syntax.BoolLit:
		return types.BoolType
	case *syntax.NullLit:
		return types.NullType
	case *syntax.PropRef:
		return c.propRef(x)
	case *syntax.ObjectExpr:
		t := c.objectExpr(x)
		c.scope.narrows = append(c.scope.narrows, c.superArgNarrows(x)...)
		return t
	case *syntax.StringLit:
		for _, p := range x.Parts {
			if p.X != nil {
				c.value(c.standalone(p.X), noWant)
			}
		}
		return types.StringType
	case *syntax.Unary:
		return c.unary(x, want)
	case *syntax.Binary:
		return c.binaryExpr(x, want, allowRange, sink)
	case *syntax.Member:
		return c.member(x)
	case *syntax.Call:
		return c.callExpr(x, want, sink)
	case *syntax.Index:
		return c.index(x, "get", x.Args, want)
	case *syntax.NotNull:
		return c.notNullExpr(x, want, sink)
	case *syntax.Spread:
		return c.spreadExpr(x, want, sink)
	case *syntax.If:
		return c.ifExpr(x, want, true)
	case *syntax.When:
		t := c.whenExpr(x, want, true)
		c.lambdaBranchInters(x)
		return t
	case *syntax.Jump:
		c.jump(x)
		return types.NothingType
	case *syntax.Lambda:
		if x.AnonNamed {
			// fun f() {} as an expression: K2's raw FIR keeps the
			// function as a declaration in an error expression
			// (ANONYMOUS_FUNCTION_WITH_NAME), whose type is an error
			// whose members K2 reports.
			c.lambda(x, noWant)
			return errorNotNull
		}
		return c.lambda(x, want)
	}
	c.errorf(x.Pos(), "", "unsupported expression")
	return types.InvalidType
}

// ident checks a simple name used as a value.
func (c *Checker) ident(x *syntax.Ident, want types.Type) types.Type {
	if x.Object != nil {
		return types.ClassType(x.Object) // an object, already resolved
	}
	if x.Name == "entries" && c.u.ext.kotlin {
		// As in Kotlin, an enum's entries in its own code, and its
		// nested classes', come before the scopes around it, as an
		// outer object's entries or a top-level entries, but not the
		// members of the classes in between, nor a local or a
		// parameter.
		if cls := c.entriesEnum(); cls != nil {
			if sym, _, _, ok := c.lookupVar(x.Name); !ok || sym.Kind != types.Local && sym.Kind != types.Param {
				m := &syntax.Member{X: &syntax.Ident{Name: cls.Name}, Name: x.Name}
				m.P = x.P
				t := c.enumEntries(m, cls)
				m.T = t
				x.Member = m
				return t
			}
		}
	}
	if len(c.recvs) > 0 {
		if v, _, local := c.scope.lookup(x.Name); !local || propParam(v) != nil {
			if t, ok := c.recvMember(x); ok {
				if p := x.Member.Prop; p == nil || !lowPriorityVar(p) || !c.lowPriorityLoses(x.Name) {
					return t
				}
				x.Member = nil
			}
		}
	}
	if c.cls == nil && c.staticCls != nil {
		// In a delegation call's arguments, the class's static scope
		// comes before its companion: C is the nested object C, not
		// the companion's val C.
		if _, _, local := c.scope.lookup(x.Name); !local {
			if cls := c.findClass(x.Name); cls != nil && cls.Outer == c.staticCls && cls.Object && cls != c.staticCls.Companion {
				return objectValue(x, cls)
			}
		}
	}
	sym, t, cast, ok := c.lookupVar(x.Name)
	if ok && sym.Kind == types.Global {
		// A parameter the default value can't use yet comes before a
		// top-level property: constructor(x: Int = x).
		if t, ok := c.uninitParam(x); ok {
			return t
		}
	}
	if ok {
		c.recursiveVarRef(sym, x.P)
		if c.lastUnstable.K != types.Invalid {
			if c.unstableCasts == nil {
				c.unstableCasts = map[*syntax.Ident]types.Type{}
			}
			c.unstableCasts[x] = c.lastUnstable
		}
	}
	if ok && sym.Kind == types.Global && (c.cls != nil || c.staticCls != nil) {
		// As in Kotlin, the implicit receivers come before the
		// top-level properties: a property of this, an extension
		// property of this, then a member of an object in scope.
		if t, ok := c.receiverProp(x); ok {
			return t
		}
		// So do the static fields the class inherits from Java
		// classes, before imported ones.
		if t, ok := c.inheritedStatic(x); ok {
			return t
		}
	}
	if ok && lowPriorityVar(sym) {
		// An object of the name comes before a property annotated
		// @LowPriorityInOverloadResolution.
		if obj := c.objectNamed(x.Name); obj != nil {
			return objectValue(x, obj)
		}
	}
	if ok && (sym.Ambiguous || c.starVarAmbiguous(x.Name, sym)) {
		c.errorf(x.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s", x.Name)
	}
	if ok {
		n := len(c.errs)
		c.checkTopVar(sym, x.P)
		if len(c.errs) > n && c.errs[len(c.errs)-1].Name == "INVISIBLE_REFERENCE" {
			// Another file's private property gives way to a name
			// resolved by the expected type (see csrInstead).
			if t, ok := c.csrInstead(x, want, t); ok {
				return t
			}
		}
		if sym.Kind == types.Prop && sym.Owner != nil && c.cls != nil && isJavaClass(sym.Owner) && c.memberProp(c.cls, x.Name) == sym {
			c.shadowedField(c.cls, sym, x.P) // a of this
		}
		if v, imported := c.userVars[x.Name]; imported && v == sym {
			c.importAmbiguity(x)
		}
	}
	if ok && sym.Kind == types.Prop && !cast {
		// A property of this, once a smart cast has changed this's
		// type, is the smart-cast type's: in when (this) { is W ->
		// value }, W's value.
		if _, narrowed := c.narrowedThis(); narrowed {
			if mt, ok := c.thisMember(x); ok && !c.sameType(mt, t) {
				return mt
			}
			x.Member = nil
		}
	}
	if !ok {
		return c.unresolvedIdent(x, want)
	}
	if t != sym.Type && sym.Type.IsParam() && want.K != types.Invalid && !want.HasVars() && !c.subtype(t, want) && c.subtype(sym.Type, want) {
		// A smart cast is an intersection with the declared type: x
		// of type T, smart-cast to Boolean or Nothing?, is still a T.
		t, cast = sym.Type, false
	} else if t != sym.Type && want.K == types.Class && !want.HasVars() && !c.subtype(t, want) {
		// As is a smart cast to an interface that the declared type
		// doesn't implement: step, smart-cast to Action, is still a
		// QuestionnaireStep.
		dt := sym.Type
		if !types.MayBeNull(t) {
			dt = dt.NonNull()
		}
		if c.subtype(dt, want) {
			t, cast = dt, false
		}
	}
	t, cast = c.identField(sym, t, cast, x.P)
	x.Sym, x.Cast = sym, cast
	if sym.UnitLocal() {
		x.Unit = true // a local of type Unit has no storage
	}
	if sym.Suspend {
		c.suspendPropRead(x.P, sym.Name)
	}
	return t
}

// unresolvedIdent checks a simple name that is no variable in scope:
// a property of an implicit receiver, an object, Unit, an enum's
// entries, a name resolved by its expected type, or else an error.
func (c *Checker) unresolvedIdent(x *syntax.Ident, want types.Type) types.Type {
	if t, ok := c.receiverProp(x); ok {
		return t
	}
	if t, ok := c.inheritedStatic(x); ok {
		return t
	}
	if t, ok := c.importedMember(x); ok {
		if t, ok := c.csrInstead(x, want, t); ok {
			return t
		}
		return t
	}
	if cls := c.enumInScope(); x.Name == "entries" && cls != nil && c.u.ext.kotlin {
		// An enum's entries in its members and its companion's.
		m := &syntax.Member{X: &syntax.Ident{Name: cls.Name}, Name: x.Name}
		m.P = x.P
		t := c.enumEntries(m, cls)
		m.T = t
		x.Member = m
		return t
	}
	if x.Name == "Unit" || c.unitAlias(x.Name) {
		x.Unit = true
		return types.UnitType
	}
	if obj := c.builtinCompanion(x.Name); obj != nil {
		return objectValue(x, obj) // Int in Int.MAX_VALUE
	}
	if obj := c.aliasCompanion(x); obj != nil {
		return objectValue(x, obj) // S, of typealias S = String
	}
	cls := c.findClass(x.Name)
	if cls != nil {
		// An object named as a function is the object: a value.
		if obj := objectOf(cls); obj != nil {
			recv := c.dotRecv != nil && c.dotRecv.X == syntax.Expr(x)
			if !recv && (!c.classVisible(obj) || c.hiddenObject(cls) || c.hiddenObject(obj)) {
				// An object the code can't see, or hidden, gives
				// way to a name resolved by its expected type
				// (see csrValue).
				if t, ok := c.csrValue(x, want); ok {
					return t
				}
			}
			if c.hiddenObject(cls) || c.hiddenObject(obj) && !recv {
				// Hidden (see valueObjectOf): another object
				// further out, or else this one, whose use is
				// an error. But a class that isn't hidden is
				// still the qualifier before a dot, whose
				// hidden companion has no members.
				if o := c.valueObjectPast(x.Name); o != nil {
					obj = o
				}
			}
			c.checkClassVisible(obj, x.P) // the class, or its private companion
			if !c.usable(obj, x.P) {
				return types.InvalidType // a library's internal companion
			}
			return objectValue(x, obj)
		}
		if obj := c.starObject(x.Name, cls); obj != nil {
			return objectValue(x, obj)
		}
		if c.delegateExpr == syntax.Expr(x) || cls == c.builtinClass(x.Name) && (c.dotRecv == nil || c.dotRecv.X != syntax.Expr(x)) {
			// See delegateValueOf. Or a built-in class, which is no
			// value: List is the companion of a star-imported class
			// List, but not in List.f().
			if obj := c.valueObjectPast(x.Name); obj != nil && c.usable(obj, x.P) {
				c.checkClassVisible(obj, x.P)
				return objectValue(x, obj)
			}
		}
	}
	if c.dotRecv == nil || c.dotRecv.X != syntax.Expr(x) {
		// A name that resolves to nothing, or to a class with no
		// companion object, by its expected type: RED of
		// val c: Color = RED (see csrValue).
		if t, ok := c.csrValue(x, want); ok {
			return t
		}
	}
	if fs := c.topFuns(x.Name); len(fs) > 0 {
		c.errorf(x.P, "FUNCTION_CALL_EXPECTED", "function invocation '%s()' expected; use ::%s for a reference", x.Name, x.Name)
		if len(fs) == 1 {
			if c.callExpected == nil {
				c.callExpected = map[*syntax.Ident]*types.FunSym{}
			}
			c.callExpected[x] = fs[0]
			// Of the type of the call K2 resolves it to: foo < 1 of a
			// Pair's foo has no compareTo.
			return c.callWithoutArgsErrors(x)
		}
	} else if cls != nil || x.Name == "Nothing" && c.lookupTypeParam(x.Name) == nil {
		// Nothing too is a class without a companion object to K2.
		if cls != nil {
			// A class the code can't see is INVISIBLE_REFERENCE too, as K2
			// resolves the name to it (visibility/privateSealedNested.kt).
			c.checkClassVisible(cls, x.P)
		}
		c.errorf(x.P, "NO_COMPANION_OBJECT", "class '%s' cannot be used as a value", x.Name)
		if c.classValues == nil {
			c.classValues = map[syntax.Expr]bool{}
		}
		c.classValues[x] = true
		return types.UnitType // as K2 types it: id(A) infers its T
	} else if rt, ok := c.nullableImplicit(x.Name, nil); ok {
		return c.unsafeImplicitProp(x, rt)
	} else if t, ok := c.inaccessibleOuterProp(x); ok {
		return t
	} else if c.headerInstance(x.Name, false) {
		c.errorf(x.P, "INSTANCE_ACCESS_BEFORE_SUPER_CALL", "cannot access '<this>' before the instance has been initialized")
		// The property it resolves to, which isn't const in an
		// annotation's argument either (see annotationElem).
		x.Sym = c.memberProp(c.headerCls(), x.Name)
	} else if t, ok := c.uninitParam(x); ok {
		return t
	} else if c.lookupTypeParam(x.Name) != nil {
		if m := c.dotRecv; m != nil && m.X == syntax.Expr(x) {
			// T.f(): K2 resolves nothing on a type parameter.
			c.errorf(x.P, "TYPE_PARAMETER_ON_LHS_OF_DOT", "type parameter '%s' cannot have or inherit a companion object, so it cannot be on the left-hand side of a dot", x.Name)
			c.errorf(m.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", m.Name)
		} else if n := countTypeParams(c.tparams, x.Name); n > 1 {
			// T of a fun <T> in a class C<T>, or of a fun <T, T>: K2's
			// candidates are each type parameter of the name, none of
			// which is an expression.
			c.errorf(x.P, "NONE_APPLICABLE", "none of the %d candidates for '%s' is applicable: type parameter '%s' is not an expression", n, x.Name, x.Name)
		} else {
			c.errorf(x.P, "TYPE_PARAMETER_IS_NOT_AN_EXPRESSION", "type parameter '%s' cannot be used as an expression", x.Name)
		}
	} else if (c.dotRecv == nil || c.dotRecv.X != syntax.Expr(x)) && c.packageName(x.Name) {
		c.errorf(x.P, "EXPRESSION_EXPECTED_PACKAGE_FOUND", "expression expected, but a package name found")
		return c.qualifierAsValue(x)
	} else if c.invisibleThisProp(x) || c.invisibleStarStatic(x) {
		return types.InvalidType
	} else if !c.unseenTop(x.P, x.Name, false) && !c.wrongMemberExt(x.P, x.Name, false) && !(c.staticScope() && c.companionWrongRecv(x.P, x.Name, false)) && !c.wrongReceiverProp(x.P, x.Name, true) {
		c.errorf(x.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", x.Name)
	}
	return types.InvalidType
}

// binaryExpr checks a binary expression with the operator, and for a
// generic call's argument the call's system, its operands' context.
func (c *Checker) binaryExpr(x *syntax.Binary, want types.Type, allowRange bool, sink *system) types.Type {
	if x.Op != syntax.ELVIS && x.Op != syntax.AND && x.Op != syntax.OR {
		// An elvis's and a condition's operands have the expected
		// type of their own.
		saved := c.operator
		c.operator = x
		defer func() { c.operator = saved }()
	}
	if sink != nil && binaryOpName(x.Op) != "" && x.Op != syntax.LT && x.Op != syntax.GT && x.Op != syntax.LE && x.Op != syntax.GE {
		saved := c.opSink
		c.opSink.x, c.opSink.s = x, sink
		defer func() { c.opSink = saved }()
	}
	return c.binary(x, want, allowRange)
}

// callExpr checks a call, a collection or array literal too.
func (c *Checker) callExpr(x *syntax.Call, want types.Type, sink *system) types.Type {
	if (x.Literal || x.CL) && c.clOn() && !c.annotDefault && c.annotArgs == 0 {
		c.clUnsupported(x)
		return c.collectionLiteral(x, want, sink)
	}
	c.arrayLiteralOutsideAnnotation(x)
	if x.Literal && !c.annotDefault && c.annotArgs == 0 {
		// As kotlinc, which resolves the literal outside an annotation
		// as an argument, or a lambda's result, without its expected
		// type, as arrayOf of its elements: an Array<Int> for an
		// IntArray parameter. [] with no expected type, a receiver
		// too, is an Array<Any>.
		if c.elaArg == syntax.Expr(x) || c.lambdaTail == syntax.Expr(x) {
			want, sink = noWant, nil
		}
		if len(x.Args) == 0 && want.K == types.Invalid && sink == nil {
			want = types.ArrayOf(types.AnyType)
		}
	}
	if w := want.Flex().NonNull(); x.Literal && c.annotDefault && c.clAnnotationResolution() &&
		w.K != types.Invalid && w.K != types.TypeVar && !w.IsArray() && !(w.K == types.Class && types.IsUnsignedArray(w.C)) {
		// [] as the default value of an annotation's parameter that
		// isn't an array, val x: Int = []: resolved by its expected
		// type, the literal resolves to nothing. Its elements are
		// left unanalyzed, as kotlinc reports nothing of them.
		n := len(c.errs)
		for _, a := range x.Args {
			c.value(a, noWant)
		}
		c.errs = c.errs[:n]
		c.errorf(x.P, "UNRESOLVED_COLLECTION_LITERAL", "collection literal cannot be resolved: no operator 'of' in '%s', and 'List' is not its subtype", want)
		x.T = want
		return want
	}
	if w := want.Flex().NonNull(); x.Literal && c.annotDefault && c.clAnnotationResolution() && w.IsArray() && (clBadNestedLiteral(x, w) || slices.ContainsFunc(x.Args, isRefElem) || c.clDefaultElemMismatch(x, w)) {
		// [[]] as the default value of an Array<String>: resolved by
		// the expected type, the elements are checked by its
		// element type, and the inner [] resolves to nothing. So is
		// [::skip], whose reference no function takes (see lambda).
		et := types.VarargElem(w)
		for _, a := range x.Args {
			t := c.value(a, et)
			if !isArrayLiteral(a) && !invalidCharLit(a) {
				c.assignable(t, et, a.Pos(), "ARGUMENT_TYPE_MISMATCH")
			}
		}
		x.T = want
		return want
	}
	primitive := false
	if w := want.Flex().NonNull(); x.Literal && w.K == types.Class && w.C.Array && w.C.Elem.IsPrimitive() {
		// [1, 2] where an IntArray is expected: intArrayOf(1, 2).
		name := strings.TrimPrefix(w.C.KotlinName, "kotlin/")
		x.Fun.(*syntax.Ident).Name = strings.ToLower(name[:1]) + name[1:] + "Of"
		primitive = true
	} else if x.Literal && w.K == types.Class && types.IsUnsignedArray(w.C) {
		// [1u, 2u] where a UIntArray is expected: uintArrayOf(1u, 2u).
		name := strings.TrimPrefix(w.C.Name, "kotlin/")
		x.Fun.(*syntax.Ident).Name = strings.ToLower(name[:2]) + name[2:] + "Of"
	}
	var t types.Type
	if id, ok := x.Fun.(*syntax.Ident); ok && x.Literal && arrayFuns[id.Name] != nil {
		// The literal calls the standard library's factory, as by
		// its qualified name in kotlinc's array literal resolution:
		// a declaration of the program named arrayOf doesn't take
		// its place.
		n := len(c.errs)
		t = c.arrayCall(x, arrayFuns[id.Name], want, sink)
		if primitive && !c.clOn() && !c.annotDefault && c.annotArgs == 0 {
			t = c.primitiveLiteralMismatch(x, t, n)
		}
		if x.Literal && !c.clOn() && slices.ContainsFunc(x.Args, func(a syntax.Expr) bool { return a.Type().K == types.Invalid }) {
			// As kotlinc, [a] of an unresolved a is an Array of an
			// error type, not one whose type it can't infer: an elvis
			// on it is still useless.
			c.errs = append(c.errs[:n:n], slices.DeleteFunc(slices.Clone(c.errs[n:]), func(e *syntax.Error) bool {
				return e.Pos == x.P && e.Name == "CANNOT_INFER_PARAMETER_TYPE"
			})...)
			if t.K == types.Invalid {
				t = types.GenericType(types.ArrayClass, []types.Arg{{T: types.InvalidType}})
				x.T = t
			}
		}
	} else {
		t = c.call(x, want, sink)
	}
	c.arrayNothingExpr(x, t)
	return t
}

// primitiveLiteralMismatch checks array literal x outside an annotation,
// checked as the primitive array factory call of its expected type, of
// type t, whose errors start at c.errs[n]. As kotlinc, an element that
// isn't of the array's element type makes the literal an Array of its
// elements' type, which the expected type reports, as
// INITIALIZER_TYPE_MISMATCH of val a: IntArray = [1.0], not the element.
func (c *Checker) primitiveLiteralMismatch(x *syntax.Call, t types.Type, n int) types.Type {
	ofElem := func(e *syntax.Error) bool {
		return e.Name == "ARGUMENT_TYPE_MISMATCH" && slices.ContainsFunc(x.Args, func(a syntax.Expr) bool { return e.Pos == syntax.StartPos(a) })
	}
	if !slices.ContainsFunc(c.errs[n:], ofElem) {
		return t
	}
	c.errs = append(c.errs[:n:n], slices.DeleteFunc(slices.Clone(c.errs[n:]), ofElem)...)
	elem := types.InvalidType
	for i, a := range x.Args {
		if i == 0 {
			elem = a.Type()
		} else {
			elem = c.lub(elem, a.Type())
		}
	}
	t = types.GenericType(types.ArrayClass, []types.Arg{{T: elem}})
	x.T = t
	return t
}

// notNullExpr checks x!!, which smart-casts x for the code after it.
func (c *Checker) notNullExpr(x *syntax.NotNull, want types.Type, sink *system) types.Type {
	// As kotlinc's checkNotNull(x: K?): K, x expects the expected
	// type's nullable: findObject(key)!! infers T.
	xw := noWant
	if want.K != types.Invalid && want.K != types.Unit && !want.HasVars() {
		xw = want.Nullable()
	}
	c.csrArgTail(x.X, true, true) // checkNotNull's argument
	if _, call := x.X.(*syntax.Call); call && sink != nil {
		// And a generic call's variables are the outer call's: x of
		// String by list.getElement(0)!! infers its E.
		n := len(sink.vars)
		c.sink = sink
		t := c.value(x.X, xw)
		c.noteMaybeNull(x, t)
		if len(sink.vars) > n {
			sink.fixups = append(sink.fixups, func(s *system) { x.SetType(s.final(t).NonNull()) })
		}
		return t.NonNull()
	}
	t := c.declaredIfNull(x.X, c.value(c.standalone(x.X), xw))
	c.noteMaybeNull(x, t)
	if t.K == types.Invalid {
		return t
	}
	if k, ok := c.narrowKeyOf(x.X); ok && types.MayBeNull(k.t) {
		// x!! smart-casts x for the code after it.
		k.t = c.assertedType(x.X, k.t)
		c.scope.narrows = append(append(c.scope.narrows, k), c.impliedBy(k)...)
	} else if sk, ok := c.shadowKeyOf(x.X); ok && types.MayBeNull(sk.t) {
		sk.t = sk.t.NonNull() // see shadowKeyOf
		c.scope.narrows = append(c.scope.narrows, sk)
	}
	c.scope.narrows = append(c.scope.narrows, c.notNullCast(x.X)...)
	return t.NonNull()
}

// spreadExpr checks *x, an argument for a vararg parameter.
func (c *Checker) spreadExpr(x *syntax.Spread, want types.Type, sink *system) types.Type {
	// An argument for a vararg parameter: resolve checks where it goes.
	var t types.Type
	n := len(c.errs)
	if lit := c.clArg(x.X); lit != nil && (want.K == types.Invalid || want.HasVars()) {
		// A collection literal spread for a vararg parameter whose type
		// the call infers is resolved by the parameter's class, Array,
		// as kotlinc's: arrayOf("a") of takeTs(*["a"]) for a
		// fun <T> takeTs(vararg ts: T).
		by := want
		if by.K == types.Invalid {
			by = types.VarargArray(types.AnyType.Nullable())
		}
		c.clPlan = &clPlan{x: lit, by: by}
		want = noWant
	}
	if _, call := x.X.(*syntax.Call); call && sink != nil {
		// A generic call's variables are the outer call's, as
		// unspread: T of Arrays.asList(*x.toArray(y)) for a
		// List<String>.
		n := len(sink.vars)
		c.sink = sink
		t = c.value(x.X, want)
		if len(sink.vars) > n {
			sink.fixups = append(sink.fixups, func(s *system) { x.SetType(s.final(t).Flex()) })
		}
	} else {
		t = c.value(x.X, want)
	}
	if t.IsIntersection() {
		// An array of an intersection, which a reference's parameter
		// may be, is its array's: IntArray of Array<Int> & IntArray for
		// a reference to f(vararg xs: Int).
		if a, ok := c.intersectionArray(t, want); ok {
			t = a
		}
	}
	switch {
	case t.K == types.Invalid:
		if !t.D && slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Name == "UNRESOLVED_REFERENCE" }) {
			// What doesn't resolve is of an error type, which K2 takes
			// as nullable.
			c.errorf(x.P, "SPREAD_OF_NULLABLE", "the spread operator cannot be applied to a nullable array: %s", t)
		}
	case !t.NonNull().IsArray() && !(t.K == types.Class && types.IsUnsignedArray(t.C)):
		c.errorf(x.P, "ARGUMENT_TYPE_MISMATCH", "the spread operator can only be applied to arrays, not to %s", t)
		return types.InvalidType
	case types.MayBeNull(t) && !t.P:
		c.errorf(x.P, "SPREAD_OF_NULLABLE", "the spread operator cannot be applied to a nullable array: %s", t)
		// The array is still passed, as in K2, which a Kotlin
		// vararg's array doesn't take: bar(2, *args) for an
		// Array<String>? args and bar(x: Int, vararg s: String).
	}
	return t.Flex()
}

// intersectionArray returns the array part of intersection t that
// fits want, an array type or no type, if any.
func (c *Checker) intersectionArray(t, want types.Type) (types.Type, bool) {
	for _, b := range t.Param().Bounds {
		if !b.IsArray() && !(b.K == types.Class && types.IsUnsignedArray(b.C)) {
			continue
		}
		if want.K == types.Invalid || want.HasVars() || c.subtype(b, want) {
			return b, true
		}
	}
	return types.InvalidType, false
}

// libraryCallable reports whether a simple name can call a function or
// constructor of the class path: a function of an import or a default
// import, or a class.
func (c *Checker) libraryCallable(name string) bool {
	return len(c.kotlinFuns(name, false)) > 0 || c.findClass(name) != nil
}

// receiverProp checks a name that is no local or property of the class as
// a property of an implicit receiver, in Kotlin's order: one inherited
// from a Java or Kotlin class, a member of this, an extension property of
// this, then a property of an object in scope, such as a companion. An
// extension property of this comes before the companion's members, as
// in kotlinc.
func (c *Checker) receiverProp(x *syntax.Ident) (types.Type, bool) {
	if c.ownCls() == nil && c.cls != nil {
		// A composable lambda's object's: the code around's, as the
		// objects in scope (see ownCls).
	} else if t, ok := c.inheritedGetter(x); ok {
		return t, true
	} else if t, ok := c.thisMember(x); ok {
		return t, true
	} else if t, ok := c.thisExtProp(x); ok {
		return t, true
	}
	if t, ok := c.blockProp(x); ok {
		return t, true
	}
	if t, ok := c.companionExtProp(x); ok {
		return t, true
	}
	if !c.objectHasProp(x.Name) {
		return types.InvalidType, false
	}
	t, ok := c.objectMember(x)
	if ok && x.Member != nil && x.Member.Prop != nil {
		c.companionProtectedProp(x.Member.Prop, x.P)
	}
	return t, ok
}

// lookupVar resolves a name to a variable: locals and parameters, then
// properties of the enclosing class, then top-level properties. It
// returns the variable's type, with smart casts, and whether a smart cast
// changes its class.
func (c *Checker) lookupVar(name string) (*types.VarSym, types.Type, bool, bool) {
	if sym, depth := c.scope.find(name); sym != nil {
		switch {
		case sym.Delegate != nil:
			c.capture(sym.Delegate, depth) // reading it calls getValue on that
		case sym.Kind == types.BackingField:
			// field is this's field, or a static one: a lambda captures this.
			if p := sym.Prop; p.Kind != types.Global && !p.StaticField() {
				if v := c.localField(sym); v != nil {
					sym = v
				} else {
					c.captureThis()
				}
			}
		case !sym.UnitLocal():
			c.capture(sym, depth)
		}
		t := c.scope.narrowed(sym)
		c.lastUnstable = types.Type{}
		if t != sym.Type && isVar(sym) && !c.varStable(sym, t) {
			c.lastUnstable, _ = c.unstableNarrowing(sym)
			t = sym.Type // a lambda may assign it
		} else if t == sym.Type && isVar(sym) {
			c.lastUnstable = c.scope.narrowedUnstable(sym)
		}
		return sym, t, needsCast(sym.Type, t), true
	}
	if e := c.enumEntryInScope(name); e != nil {
		return e, e.Type, false, true
	}
	if c.ownCls() != nil {
		if p := c.memberProp(c.cls, name); p != nil && (c.propVisible(p) || c.topVar(name) == nil) {
			// A superclass's private property gives way to a top-level
			// one; without one, the use is an error (see checkTopVar).
			c.captureThis()
			ensureVar(p)
			declared := c.memberSubst(c.cls.This(), p.Owner).Apply(p.Type)
			if t := c.scope.narrowed(p); t != p.Type {
				return p, t, needsCast(declared, t), true
			}
			return p, declared, false, true
		}
	}
	if v := c.topVar(name); v != nil {
		ensureVar(v)
		t := c.scope.narrowed(v)
		return v, t, needsCast(v.Type, t), true
	}
	return nil, types.Type{}, false, false
}

// castView returns the type of receiver x, of type t, that its member
// name is looked up in. A variable smart-cast to a type unrelated to its
// declared type has the members of both, as Kotlin's intersection type
// has: frame.realCaller() for a frame: CoroutineStackFrame after frame as
// Continuation<*>. If t has no member or extension name and the declared
// type has, x is seen with its declared type.
func (c *Checker) castView(x syntax.Expr, t types.Type, name string) types.Type {
	id, ok := x.(*syntax.Ident)
	if !ok || id.Sym == nil || !id.Cast {
		return t
	}
	declared := id.Sym.Type
	if types.MayBeNull(declared) && !types.MayBeNull(t) {
		declared = declared.NonNull()
	}
	if t.NonNull().K != types.Class || declared.NonNull().K != types.Class || c.subtype(t, declared) ||
		c.hasNamed(t, name) || !c.hasNamed(declared, name) {
		return t
	}
	id.Cast = false
	id.SetType(declared)
	return declared
}

// hasNamed reports whether a value of type t has a member or an extension
// function or property called name.
func (c *Checker) hasNamed(t types.Type, name string) bool {
	if cls := c.classOf(t.NonNull()); cls != nil {
		cls.Ensure()
		if len(c.javaMethods(cls, name)) > 0 || c.hasProp(cls, name) {
			return true
		}
	}
	if len(c.extCallees(name, t)) > 0 {
		return true
	}
	n := len(c.errs)
	_, found := c.extProp(&syntax.Member{Name: name}, t)
	c.errs = c.errs[:n]
	return found
}

// hasNamedFun reports whether type t has a member or extension function
// name.
func (c *Checker) hasNamedFun(t types.Type, name string) bool {
	if cls := c.classOf(t.NonNull()); cls != nil {
		cls.Ensure()
		if len(c.javaMethods(cls, name)) > 0 {
			return true
		}
	}
	return len(c.extCallees(name, t)) > 0
}

// nonInfixMember reports whether the member functions name of t that
// take n arguments are some and none is infix, nor an extension of the
// name for t.
func (c *Checker) nonInfixMember(t types.Type, name string, n int) bool {
	if builtinFun(t, name, n) {
		return !types.BitwiseOps[name]
	}
	cls := c.classOf(t)
	if cls == nil {
		return false
	}
	cls.Ensure()
	some := false
	for _, f := range c.javaMethods(cls, name) {
		if len(f.Params) == n {
			if f.Infix {
				return false
			}
			some = true
		}
	}
	return some && !slices.ContainsFunc(c.extCallees(name, t), func(e callee) bool { return e.f.Infix })
}

// lowPriorityVar reports whether property v of the program is annotated
// @LowPriorityInOverloadResolution, which a property or object of the
// same name in another scope wins over.
func lowPriorityVar(v *types.VarSym) bool {
	d, ok := v.Decl.(*syntax.PropDecl)
	return ok && lowPriorityMods(&d.Modifiers)
}

// lowPriorityLoses reports whether a low-priority member property name
// gives way to a top-level property that isn't low-priority, or to an
// object: in fun Foo.test(), bar is a top-level bar, not Foo's
// @LowPriorityInOverloadResolution one.
func (c *Checker) lowPriorityLoses(name string) bool {
	if c.objectNamed(name) != nil {
		return true
	}
	n := len(c.errs)
	sym, _, _, ok := c.lookupVar(name)
	c.errs = c.errs[:n]
	return ok && sym.Kind == types.Global && !lowPriorityVar(sym)
}

// objectNamed returns the object that name refers to as a value, if any.
func (c *Checker) objectNamed(name string) *types.ClassSym {
	if _, _, local := c.scope.lookup(name); local {
		return nil
	}
	cls := c.findClass(name)
	if cls == nil {
		return nil
	}
	if obj := objectOf(cls); obj != nil {
		return obj
	}
	return c.starObject(name, cls)
}

// primitiveCtor returns the primitive type that a call of name, a
// built-in type's name or a typealias of it, would construct, or "".
func (c *Checker) primitiveCtor(name string) string {
	t := types.InvalidType
	if a := c.lookupAlias(name); a != nil {
		c.resolveAlias(a)
		t = a.Type
	} else if !c.hidesBuiltin(name) && c.lookupClass(name) == nil {
		t = map[string]types.Type{"Int": types.IntType, "Long": types.LongType, "Short": types.ShortType, "Byte": types.ByteType,
			"Double": types.DoubleType, "Float": types.FloatType, "Boolean": types.BoolType, "Char": types.CharType}[name]
	}
	if t.N || types.PrimOf(t.K).Box == "" {
		return ""
	}
	return t.String()
}

// namedOnNonNull reports whether the non-null type of a nullable receiver
// of type t may have a function called name: a member, an extension, a
// property that can be invoked. It is true where kc can't tell, as for a
// type parameter's bounds or a built-in type's members.
func (c *Checker) namedOnNonNull(t types.Type, name string) bool {
	nn := t.NonNull()
	switch {
	case t.K == types.Null || anyMember[name]:
		return true
	case nn.K == types.Any, nn.K == types.Class && !nn.IsIntersection():
		return c.hasNamed(nn, name)
	case nn.K == types.TypeParam && c.stub(nn) == nil:
		// By its bounds, as K2 resolves a call on a T & Any: x.foo() of
		// a T, whose bound has no foo, is unresolved, not unsafe.
		return c.hasNamed(nn, name)
	}
	return true
}

// builtinNamed reports whether builtin type t, as Int or String, has a
// member or extension name.
func (c *Checker) builtinNamed(t types.Type, name string) bool {
	if name == "compareTo" {
		return true // all of them are Comparable
	}
	for n := range 4 {
		if builtinFun(t, name, n) {
			return true
		}
	}
	return c.hasNamed(t, name)
}

// entriesQualifier resolves x, the receiver of a member, to an enum's
// nested object named entries, if it is E.entries and E has one: as in
// Kotlin, a qualifier names a class before the enum's entries, which
// E.entries alone is. E.entries.toString() calls the object's.
func (c *Checker) entriesQualifier(x syntax.Expr) {
	m, ok := x.(*syntax.Member)
	if !ok || m.Name != "entries" || m.Object != nil || m.Safe {
		return
	}
	enum := c.classRef(m.X)
	if enum == nil || enum.Entries == nil || c.staticFieldOf(enum, m.Name) != nil {
		return
	}
	if cls := c.classRef(m); cls != nil {
		if obj := objectOf(cls); obj != nil && obj == cls {
			c.checkClassVisible(cls, m.P)
			objectValue(m, obj)
		}
	}
}

// ctorsFit reports whether call x constructs a class cls rather than
// calls one of the functions fs of the same name. If both take the
// arguments, their types decide: Compose's function BorderStroke(Dp,
// Color) next to the constructor BorderStroke(Dp, Brush).
func (c *Checker) ctorsFit(cls *types.ClassSym, fs []*types.FunSym, x *syntax.Call) bool {
	cls.Ensure()
	switch ctors, funs := c.anyMayTake(cls.Ctors, x), c.anyMayTake(fs, x); {
	case !ctors && funs:
		return false
	case ctors && funs:
		ts := c.argTypes(x)
		return c.takeTypes(cls.Ctors, x, ts) || !c.takeTypes(fs, x, ts)
	}
	return true
}

// sinkLambdas sets lambdaSink to on, and returns the function that
// restores it. branchArg is consumed.
func (c *Checker) sinkLambdas(on bool) func() {
	saved, savedFun := c.lambdaSink, c.funSink
	c.lambdaSink, c.funSink = on, on && c.branchFun
	c.branchArg, c.branchFun = false, false
	return func() { c.lambdaSink, c.funSink = saved, savedFun }
}

// starsBounded returns t, a value's type, with its star arguments of
// out parameters replaced by out projections of their bounds: K2
// captures the stars, so that E of Out<E> <: Out<*> is below the
// capture, which kc approximates by its bound.
func starsBounded(t types.Type) types.Type {
	n := t.NonNull()
	if n.K != types.Class || n.A == nil {
		return t
	}
	args := slices.Clone(n.A.List)
	changed := false
	for i, a := range args {
		if a.V == types.Star && i < len(n.C.TypeParams) && n.C.TypeParams[i].Var == types.Out {
			args[i] = types.Arg{V: types.Out, T: starArgBound(n, i)}
			changed = true
		}
	}
	if !changed {
		return t
	}
	n.A = types.MakeArgs(args)
	if t.N {
		n = n.Nullable()
	}
	return n
}

// headerInstance reports whether name, which nothing in scope has, is a
// member or an extension of the class whose header the code is in, a
// function if call is set: its instance doesn't exist yet, kotlinc's
// INSTANCE_ACCESS_BEFORE_SUPER_CALL, as a of class A(n: Int = a).
func (c *Checker) headerInstance(name string, call bool) bool {
	if c.inStaticMember {
		return false // a companion block member's, which has no instance
	}
	cls := c.headerCls()
	if cls == nil || cls.Object || cls.Interface {
		return false
	}
	cls.Ensure()
	t := cls.This()
	if call {
		return len(c.javaMethods(cls, name)) > 0 || len(c.extCallees(name, t)) > 0
	}
	if c.memberProp(cls, name) != nil {
		return true
	}
	n := len(c.errs)
	_, found := c.extProp(&syntax.Member{Name: name}, t)
	c.errs = c.errs[:n]
	return found
}

// headerCls returns the class whose header the code is in, whose
// instance doesn't exist yet: c.staticCls outside a class, or that of an
// object expression's members in such a header, as K2's header call
// checker sees them (this(object { fun bar() = foo() })).
func (c *Checker) headerCls() *types.ClassSym {
	k := c.cls
	if k == nil {
		return c.staticCls
	}
	for {
		ctx := c.anon[k]
		if ctx == nil || k.Outer != nil {
			return nil
		}
		if ctx.outer == nil {
			return ctx.staticCls
		}
		k = ctx.outer.Type.C
	}
}

// propTypeArgs resolves the type arguments at p of x, a name or member
// access written with type arguments but without a call, x<Int>, and
// reports them as kotlinc does, unless the name is unresolved: the errors
// of x are those after the first nerrs. It reports whether kotlinc only
// warns of them, taking x as a qualifier of type Unit
// (uselessPropTypeArgs).
func (c *Checker) propTypeArgs(x syntax.Expr, p syntax.Pos, nerrs int) bool {
	for _, a := range c.file.PropTypeArgLists[x] {
		if a.Type != nil && !a.Underscore {
			c.resolveType(a.Type)
		}
	}
	for _, e := range c.errs[nerrs:] {
		if e.Name == "UNRESOLVED_REFERENCE" && e.Pos == x.Pos() {
			c.unresolvedTypeArgs(c.file.PropTypeArgLists[x])
			return false
		}
	}
	if m, ok := x.(*syntax.Member); ok && m.X.Type().K == types.Invalid && !reportedError(m.X.Type()) && slices.ContainsFunc(c.errs[nerrs:], func(e *syntax.Error) bool {
		return e.Name == "UNRESOLVED_REFERENCE"
	}) {
		// foo().Wrapper<*> of an unresolved foo: K2 checks only the
		// projections, of a member it doesn't report
		// (checkers/invalidLhsOfClassLiteral.kt).
		c.unresolvedTypeArgs(c.file.PropTypeArgLists[x])
		return false
	}
	if c.uselessPropTypeArgs(x) {
		if c.uselessPropArgs == nil {
			c.uselessPropArgs = map[syntax.Expr]syntax.Pos{}
		}
		c.uselessPropArgs[x] = p
		// With ForbidUselessTypeArgumentsIn26, K2 resolves a typealias
		// of an object written with type arguments to the object, as
		// without them (KT-84281): val v by MyUnitT<Any> takes
		// MyUnit's getValue, not Unit's.
		return !c.u.features.On(langfeat.ForbidUselessTypeArgumentsIn26)
	}
	c.errorf(p, "EXPLICIT_TYPE_ARGUMENTS_IN_PROPERTY_ACCESS", "explicit type arguments are not allowed on a property access")
	// As K2, which checks the projections too: size<*>.
	c.typeArgProjections(c.file.PropTypeArgLists[x])
	return false
}

// unsafeOperatorName names the unsafe calls among errs, of call x of
// name on a nullable receiver, as kotlinc does where an infix call or a
// binary operator makes it: UNSAFE_INFIX_CALL for a plus 1 and
// UNSAFE_OPERATOR_CALL for a + 1, a += 1 or 1 in a. A unary operator's,
// -a, stays UNSAFE_CALL.
// resolvedUnsafeOp are the operators K2 resolves on a nullable
// receiver's non-null type, whose errors it reports with
// UNSAFE_OPERATOR_CALL: b + 1 for a B? b and a B.plus(b: B). Not the
// get and set of the desugared x[i] += v.
var resolvedUnsafeOp = map[string]bool{"plus": true, "minus": true, "times": true, "div": true, "rem": true, "rangeTo": true, "rangeUntil": true, "unaryPlus": true, "unaryMinus": true, "not": true}

func unsafeOperatorName(x *syntax.Call, name string, errs []*syntax.Error) {
	var n string
	switch {
	case x.Infix:
		n = "UNSAFE_INFIX_CALL"
	case x.Operator && len(x.Args) > 0 && name != "getValue" && name != "setValue" && name != "provideDelegate":
		n = "UNSAFE_OPERATOR_CALL"
	default:
		return
	}
	for _, e := range errs {
		if e.Name == "UNSAFE_CALL" {
			e.Name = n
		}
	}
}

// uninitParam reports x, a name of a parameter that the default value
// being checked can't use yet (state.uninitParams), and returns its type,
// which kotlinc gives it. It reports whether x is one.
func (c *Checker) uninitParam(x *syntax.Ident) (types.Type, bool) {
	i := slices.IndexFunc(c.uninitParams, func(p *syntax.Param) bool { return p.Name == x.Name && p.Sym != nil })
	if i < 0 {
		return types.InvalidType, false
	}
	c.errorf(x.P, "UNINITIALIZED_PARAMETER", "parameter '%s' is uninitialized here", x.Name)
	// It still resolves to the parameter, which the checks of default
	// values, as versionOverloads', look at.
	x.Sym = c.uninitParams[i].Sym
	return x.Sym.Type, true
}

// isRefElem reports whether x is a callable reference.
// clDefaultElemMismatch reports whether an element of x, the array
// literal default of an annotation's parameter of type w, an Array,
// doesn't fit w's element type, as kotlinc checks each one when it
// resolves the literal by its expected type: a value, checked quietly,
// or an anonymous function with a block body and no result type, whose
// result is Unit. Or whether one is a character literal that is a syntax
// error, which fits, as kotlinc's error expression: an empty one among
// the Strings of an Array<String>. The elements of a primitive array's literal are its
// factory's arguments, checked so already.
func (c *Checker) clDefaultElemMismatch(x *syntax.Call, w types.Type) bool {
	if w.K == types.Class && w.C.Array && w.C.Elem.IsPrimitive() {
		return false
	}
	et := types.VarargElem(w)
	if et.K == types.Invalid || et.HasVars() {
		return false
	}
	for _, a := range x.Args {
		if l, ok := a.(*syntax.Lambda); ok {
			if f := et.Flex().NonNull(); l.Anon && l.AnonUnit && f.IsFunc() && !f.IsSuspendFunc() {
				if r := f.A.Get(f.A.Len() - 1).T; r.K != types.Invalid && r.K != types.Unit && !r.HasVars() && !c.subtype(types.UnitType, r) {
					return true
				}
			}
			continue
		}
		simple := true
		syntax.Inspect(a, func(n any) bool {
			switch n := n.(type) {
			case *syntax.Lambda, *syntax.ObjectExpr, *syntax.Jump, *syntax.Assign:
				simple = false
			case *syntax.Call:
				simple = simple && !n.Literal
			}
			return simple
		})
		if invalidCharLit(a) {
			return true
		}
		if !simple {
			continue
		}
		mismatch := false
		c.quietly(func() {
			n := len(c.errs)
			t := c.value(a, et)
			if len(c.errs) == n {
				c.assignable(t, et, a.Pos(), "ARGUMENT_TYPE_MISMATCH")
				mismatch = len(c.errs) > n
			}
		})
		if mismatch {
			return true
		}
	}
	return false
}

// countTypeParams returns the number of type parameters of tps named
// name.
func countTypeParams(tps []*types.TypeParamSym, name string) int {
	n := 0
	for _, tp := range tps {
		if tp.Name == name {
			n++
		}
	}
	return n
}

// invalidCharLit reports whether x is a character literal that is a
// syntax error, an empty one: kotlinc's is an error expression, which
// fits any type.
func invalidCharLit(x syntax.Expr) bool {
	l, ok := x.(*syntax.CharLit)
	return ok && l.Invalid
}

func isRefElem(x syntax.Expr) bool {
	l, ok := x.(*syntax.Lambda)
	return ok && l.Ref != nil
}

// clArgOfCall reports whether x is a call, not a literal, with a
// collection literal among its arguments.
func (c *Checker) clArgOfCall(x syntax.Expr) bool {
	call, ok := x.(*syntax.Call)
	if !ok || call.Literal || call.CL || !c.clOn() {
		return false
	}
	return slices.ContainsFunc(call.Args, func(a syntax.Expr) bool { return c.clArg(a) != nil })
}
