package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// index checks x[i] as a call of the operator get, or with name set,
// x[i] = v as a call of set.
func (c *Checker) index(x *syntax.Index, name string, args []syntax.Expr, want types.Type) types.Type {
	// The index of a safe call is of its chain: a?.b[i] is a?.b?.get(i),
	// if b's type isn't nullable.
	safe := safeChain(x.X)
	m := &syntax.Member{X: x.X, Name: name, Safe: safe}
	m.P = x.P
	call := &syntax.Call{Fun: m, Args: args}
	call.P = x.P
	if name == "set" {
		call.PassLast() // the value
	}
	if c.indexCalls == nil {
		c.indexCalls = map[*syntax.Call]bool{}
	}
	c.indexCalls[call] = true
	x.Call = call
	n := len(c.errs)
	t := c.expr(call, want)
	if len(c.errs) == n && (call.Invoke || call.Sym != nil && call.Sym.Name == "invoke") {
		// a[i] resolved to a property get of a function type, or an
		// object get, invoked: neither is an operator.
		what := "property"
		if !call.Invoke && call.Sym.Owner != nil && call.Sym.Owner.Object && strings.HasSuffix(call.Sym.Owner.DisplayName(), "."+name) {
			what = "object"
		}
		c.errorf(x.X.Pos(), "NOT_FUNCTION_AS_OPERATOR", "%s '%s' cannot be used as operator", what, name)
		return types.InvalidType
	}
	if c.incDecIndex == 0 {
		c.noIndexMethod(n, x.P, name)
	}
	if name == "get" && c.unresolvedRecv(n, x.X) && !slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Pos == x.P }) && len(c.errorRecvExts(name, nil, types.InvalidType)) == 0 {
		// foo[i] of a name that doesn't resolve, or [][0] of a literal:
		// as K2, whose get of the error type is NO_GET_METHOD too, unless
		// an extension takes it, as the standard library's have.
		c.errorf(x.P, "NO_GET_METHOD", "no get method providing array access")
	}
	if f := call.Sym; f != nil && !f.Operator {
		c.errorf(x.P, "OPERATOR_MODIFIER_REQUIRED", "'operator' modifier is required on '%s' in '%s'", name, f.Owner.DisplayName())
	}
	rt := chainType(x.X)
	if safe && c.stub(rt.Flex()) != nil {
		// A builder's variable, which the call fixed on demand: OT of
		// otvOwner?.instance[Index] in its lambda is what it fixed.
		rt = c.fixedStub(rt)
	}
	if safe && rt.K != types.Invalid && types.MayBeNull(rt) && !rt.P {
		c.errorf(x.P, "UNSAFE_CALL", "only safe (?.) or non-null asserted (!!.) calls are allowed on a nullable receiver of type %s", rt)
		return types.InvalidType
	}
	return t
}

// unresolvedRecv reports whether receiver x, a name or a collection
// literal, is reported unresolved among the errors from n on.
func (c *Checker) unresolvedRecv(n int, x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Ident:
	case *syntax.Call:
		if !x.Literal && !x.CL {
			return false
		}
	default:
		return false
	}
	p := x.Pos()
	return slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Pos == p && e.Name == "UNRESOLVED_REFERENCE" })
}

// noIndexMethod renames the errors from n on that say an index operator's
// get or set at p isn't found, as kotlinc's NO_GET_METHOD and
// NO_SET_METHOD, which it reports in place of an unresolved reference.
func (c *Checker) noIndexMethod(n int, p syntax.Pos, name string) {
	for _, e := range c.errs[n:] {
		if e.Name == "UNRESOLVED_REFERENCE" && e.Pos == p && e.Msg == "unresolved reference: "+name {
			e.Name, e.Msg = "NO_"+strings.ToUpper(name)+"_METHOD", "no "+name+" method providing array access"
		}
	}
}

// safeChain reports whether x ends a chain of safe calls that an index
// of it, x[i], continues: a?.b, a?.f(), or an index of one, a?.b[i].
// Parentheses end the chain: (a?.b)[i] indexes a nullable value.
func safeChain(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Member:
		return x.Safe && !x.Paren
	case *syntax.Call:
		switch fn := x.Fun.(type) {
		case *syntax.Member:
			return !x.Invoke && fn.Safe && !x.Paren
		case *syntax.Call, *syntax.Index:
			return !x.Paren && safeChain(fn) // a?.f()(v), see safeChainInvoke
		}
		return false
	case *syntax.Index:
		return !x.Paren && safeChain(x.X)
	}
	return false
}

// chainType returns the type of x, the end of a chain of safe calls as
// safeChain reports, on a receiver that isn't null, or the invalid type
// if the checker didn't record it.
func chainType(x syntax.Expr) types.Type {
	switch x := x.(type) {
	case *syntax.Member:
		return x.SafeT
	case *syntax.Call:
		if m, ok := x.Fun.(*syntax.Member); ok {
			return m.SafeT
		}
	case *syntax.Index:
		if x.Call != nil {
			return chainType(x.Call)
		}
	}
	return types.InvalidType
}

// stdlibExt reports whether builtinMember's function name of receiver
// type rt is an extension of the standard library, not a member, which
// other extensions may come before.
func stdlibExt(rt types.Type, name string) bool {
	switch rt {
	case types.StringType:
		return name == "uppercase" || name == "lowercase" || name == "toInt" || name == "toCharArray"
	case types.CharType:
		_, ok := types.CharMethods[name]
		return ok
	}
	return false
}

// extShadows reports whether an extension name for receiver type rt that
// isn't the standard library's comes first for call x: a local one, or
// one of the program's or of its imports.
func (c *Checker) extShadows(name string, rt types.Type, x *syntax.Call) bool {
	for _, cl := range c.extCalleesFor(name, rt, x) {
		if !strings.HasPrefix(cl.f.Facade, "kotlin/") && c.mayTake(cl.f, x) {
			return true
		}
	}
	return false
}

// builtinShadowed reports whether an extension comes before the built-in
// operator function name of a number or a Char for call x, as extShadows
// reports: not when the member takes the argument, as members win over
// extensions. A unary one always does: this.inc() in an Int?.inc() for a
// this known not to be null, compareTo(c.code) in an Int.compareTo(Char).
func (c *Checker) builtinShadowed(name string, rt types.Type, x *syntax.Call) bool {
	if x.Infix && c.infixExtOnly(name, rt) { // see call.go
		return true
	}
	if len(x.Args) == 0 || !c.extShadows(name, rt, x) {
		return false
	}
	if t := c.argTypes(x)[0]; t.K != types.Invalid {
		if _, _, ok := types.OperatorFunType(name, rt, t.Flex()); ok {
			return false
		}
	}
	return true
}

func (c *Checker) builtinMember(x *syntax.Call, fn *syntax.Member, rt types.Type, want types.Type, sink *system) types.Type {
	if rangeMember(rt, fn.Name, len(x.Args)) && !fn.Safe && !(x.Infix && c.infixExtOnly(fn.Name, rt)) {
		infix := x.Infix
		if t, ok := c.memberRange(x, fn, rt, want); ok {
			if infix {
				c.errorf(fn.P, "INFIX_MODIFIER_REQUIRED", "'infix' modifier is required on '%s'", fn.Name)
			}
			return t
		}
	}
	if n, ok := types.OperatorFuns[fn.Name]; ok && (rt.IsNumeric() || rt == types.CharType && !numberOnlyOp[fn.Name]) && len(x.Args) == n && !c.builtinShadowed(fn.Name, rt, x) {
		// An operator function called by name, 1.plus(2), is the
		// operator: 1 + 2.
		c.noSpread(x)
		if _, ok := c.builtinNamedArgs(x, fn, builtinArgNames(rt, fn.Name), builtinArgOverloaded(rt, fn.Name, intLitExpr(unchecked(fn.X)))); !ok {
			return types.InvalidType
		}
		at := types.InvalidType
		if n == 1 {
			at = c.value(x.Args[0], noWant).Flex()
		}
		if _, res, ok := types.OperatorFunType(fn.Name, rt, at); ok {
			x.Builtin = types.OperatorFun
			c.builtinInfix(x, fn)
			return res
		}
		if at.K == types.Invalid {
			return types.InvalidType
		}
		if cands := c.extCallees(fn.Name, rt); len(cands) > 0 {
			x.Args[0] = checked(x.Args[0], at)
			return c.resolve(x, cands, want, sink)
		}
		if intLitExpr(unchecked(fn.X)) && unsignedIntLit(x.Args[0]) && fn.Name != "compareTo" {
			// 1 + 1u: as K2, whose integer literal's own operators take
			// another literal, the unsigned one's mismatch, not the
			// overloads of Int's (unsignedTypes/conversions/
			// inferenceForSignedAndUnsignedTypes.kt).
			c.errorf(x.Args[0].Pos(), "ARGUMENT_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", at, rt)
			return types.InvalidType
		}
		c.errorf(x.Args[0].Pos(), "NONE_APPLICABLE", "type mismatch: inferred type is %s but %s was expected", at, rt)
		return types.InvalidType
	}
	if n, ok := types.OperatorFuns[fn.Name]; ok && n == 1 && rt.IsNumeric() && len(x.Args) != n && x.Names == nil && !c.builtinShadowed(fn.Name, rt, x) && len(c.extCalleesFor(fn.Name, rt, x)) == 0 {
		// 1.plus(): a number's binary operator functions are overloads
		// for each type of number, none of which takes the arguments.
		// Without one, every overload misses its other: kotlinc reports
		// that once, beside NONE_APPLICABLE.
		c.errorf(fn.P, "NONE_APPLICABLE", "none of the following candidates is applicable: the %s functions of %s take one argument", fn.Name, rt)
		if len(x.Args) == 0 {
			c.errorf(fn.P, "NO_VALUE_FOR_PARAMETER", "no value passed for parameter 'other'")
		}
		c.args(x, nil)
		return types.InvalidType
	}
	type sig struct {
		b      types.Builtin
		params []types.Type
		ret    types.Type
	}
	var s *sig
	switch {
	case rt == types.StringType:
		switch fn.Name {
		case "uppercase":
			s = &sig{types.StrUppercase, nil, types.StringType}
		case "lowercase":
			s = &sig{types.StrLowercase, nil, types.StringType}
		case "isEmpty":
			s = &sig{types.StrIsEmpty, nil, types.BoolType}
		case "substring":
			if len(x.Args) == 1 {
				s = &sig{types.StrSubstring, []types.Type{types.IntType}, types.StringType}
			} else {
				s = &sig{types.StrSubstring, []types.Type{types.IntType, types.IntType}, types.StringType}
			}
		case "toInt":
			s = &sig{types.ToInt, nil, types.IntType}
		case "toString":
			s = &sig{types.ToString, nil, types.StringType}
		case "get":
			s = &sig{types.StrGet, []types.Type{types.IntType}, types.CharType}
		case "plus":
			s = &sig{types.StrPlus, []types.Type{types.AnyType.Nullable()}, types.StringType}
		case "toCharArray":
			s = &sig{types.StrToCharArray, nil, types.ArrayOf(types.CharType)}
		}
	case (rt == types.IntType || rt == types.LongType) && types.BitwiseOps[fn.Name]:
		switch fn.Name {
		case "inv":
			s = &sig{types.Bitwise, nil, rt}
		case "shl", "shr", "ushr":
			s = &sig{types.Bitwise, []types.Type{types.IntType}, rt}
		default:
			s = &sig{types.Bitwise, []types.Type{rt}, rt}
		}
	case rt.IsNumeric() || rt == types.CharType:
		if b, t, ok := conversion(fn.Name); ok {
			s = &sig{b, nil, t}
			if via := deprecatedConversion(rt, b); via != "" {
				c.errorf(fn.P, "DEPRECATION_ERROR", "'%s' is deprecated: convert to %s first", fn.Name, via)
			}
		} else if m, ok := types.CharMethods[fn.Name]; ok && rt == types.CharType {
			ret := types.CharType
			if strings.HasPrefix(m, "is") {
				ret = types.BoolType
			}
			s = &sig{types.CharMethod, nil, ret}
		}
	case rt == types.BoolType && fn.Name == "toString":
		s = &sig{types.ToString, nil, types.StringType}
	case rt == types.BoolType && (fn.Name == "and" || fn.Name == "or" || fn.Name == "xor"):
		// Boolean's eager logical functions: iand, ior and ixor.
		s = &sig{types.Bitwise, []types.Type{types.BoolType}, types.BoolType}
	case rt == types.BoolType && fn.Name == "not":
		s = &sig{types.Bitwise, nil, types.BoolType} // !x, as a call
	}
	if s != nil && stdlibExt(rt, fn.Name) && c.extShadows(fn.Name, rt, x) {
		s = nil // as ktor's Char.isLowerCase, of a star import
	}
	if s != nil && x.Infix && s.b != types.Bitwise && c.infixExtOnly(fn.Name, rt) {
		s = nil // an infix extension, which the member that isn't infix leaves the call to
	}
	if s == nil {
		object := c.u.ext.class("java/lang/Object")
		arity := 0
		if fn.Name == "equals" {
			arity = 1
		}
		if object != nil && anyMember[fn.Name] && x.Names == nil && len(x.Args) == arity && !x.Infix {
			// Any's member, which wins over extensions: s.equals(1) is
			// not String?.equals(String?).
			return c.resolve(x, c.memberCallees(c.javaMethods(object, fn.Name), types.AnyType), want, sink)
		}
		if str := c.u.ext.class("java/lang/String"); str != nil && rt == types.StringType && fn.Name == "subSequence" && x.Names == nil && len(x.Args) == 2 {
			// String's member subSequence(startIndex, endIndex), which
			// wins over the standard library's deprecated extension
			// String.subSequence(start, end).
			return c.resolve(x, c.memberCallees(c.javaMethods(str, fn.Name), types.StringType), want, sink)
		}
		if str := c.u.ext.class("java/lang/String"); str != nil && rt == types.StringType && fn.Name == "compareTo" && x.Names == nil && len(x.Args) == 1 && !x.Infix && !hasLambda(x.Args) {
			// String's member compareTo(other: String), which wins over
			// extensions when it takes the argument, also a call's:
			// a.compareTo(name()) isn't an operator String.compareTo(Version).
			at := c.value(x.Args[0], noWant)
			x.Args[0] = checked(x.Args[0], at)
			if at.K != types.Invalid && c.subtype(at, types.StringType) {
				return c.resolve(x, c.memberCallees(c.javaMethods(str, fn.Name), types.StringType), want, sink)
			}
		}
		if cands := c.extCalleesFor(fn.Name, rt, x); len(cands) > 0 {
			return c.resolve(x, cands, want, sink)
		}
		if str := c.u.ext.class("java/lang/String"); str != nil && rt == types.StringType {
			// CharSequence's JDK members that Kotlin's String has:
			// s.chars() and s.codePoints().
			if ms := stringJDKMembers(c.javaMethods(str, fn.Name)); len(ms) > 0 {
				return c.resolve(x, c.memberCallees(ms, types.StringType), want, sink)
			}
		}
		if object != nil && anyMember[fn.Name] {
			// Any's members, of a number or a function value: boxed,
			// so that 0.0.equals(-0.0) is false, as in Kotlin.
			return c.resolve(x, c.memberCallees(c.javaMethods(object, fn.Name), types.AnyType), want, sink)
		}
		if t, ok := c.inaccessibleOuterCall(fn.P, fn.Name, &rt); ok {
			c.args(x, nil)
			return t
		}
		if c.propertyCalled(x, fn, rt, false) {
			return types.InvalidType
		}
		if c.intersectionWrongRecv(fn.P, fn.Name, rt, false) || c.wrongReceiverOn(fn.P, fn.Name, rt, fn.X) {
			c.pclaWrongReceiver(x, fn.X, fn.P, fn.Name)
			c.args(x, nil)
			return c.wrongRecvRet
		}
		if c.propertyCalled(x, fn, rt, true) {
			return types.InvalidType
		}
		c.errorf(fn.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", fn.Name)
		c.unresolvedArgs(x)
		return types.InvalidType
	}
	if len(x.Args) != len(s.params) {
		// An extension with other parameters: Byte.toString(radix).
		if cands := c.extCalleesFor(fn.Name, rt, x); len(cands) > 0 {
			return c.resolve(x, cands, want, sink)
		}
	}
	c.noSpread(x)
	if len(x.Args) == len(s.params) && len(s.params) > 0 {
		none := builtinArgOverloaded(rt, fn.Name, intLitExpr(unchecked(fn.X))) && s.b != types.Bitwise
		if _, ok := c.builtinNamedArgs(x, fn, builtinArgNames(rt, fn.Name), none); !ok {
			if none || s.b == types.StrSubstring {
				return types.InvalidType
			}
			return s.ret
		}
	}
	if len(x.Args) != len(s.params) {
		c.errorf(x.P, "TOO_MANY_ARGUMENTS", "wrong number of arguments for %s", fn.Name)
		c.args(x, nil)
		return s.ret
	}
	for i, a := range x.Args {
		at := c.value(a, s.params[i])
		if at.K != types.Invalid && !c.subtype(at, s.params[i]) {
			// An extension that takes it: okio's infix Int.and(Long).
			if cands := c.extCallees(fn.Name, rt); len(cands) > 0 {
				x.Args[i] = checked(a, at)
				return c.resolve(x, cands, want, sink)
			}
		}
		c.assignable(at, s.params[i], a.Pos(), "ARGUMENT_TYPE_MISMATCH")
	}
	x.Builtin = s.b
	c.builtinInfix(x, fn)
	return s.ret
}

// builtinInfix reports an infix call x of a built-in member that isn't
// infix: 1 plus 1, "a" get 0. Only the bitwise functions of Int, Long
// and Boolean (and, or, xor, shl, shr, ushr) are infix.
func (c *Checker) builtinInfix(x *syntax.Call, fn *syntax.Member) {
	if x.Infix && x.Builtin != types.Bitwise {
		c.errorf(fn.P, "INFIX_MODIFIER_REQUIRED", "'infix' modifier is required on '%s'", fn.Name)
	}
}

// conversion returns the builtin of a number's or Char's conversion
// function, such as toInt, and its result type.
func conversion(name string) (types.Builtin, types.Type, bool) {
	switch name {
	case "toInt":
		return types.ToInt, types.IntType, true
	case "toLong":
		return types.ToLong, types.LongType, true
	case "toDouble":
		return types.ToDouble, types.DoubleType, true
	case "toFloat":
		return types.ToFloat, types.FloatType, true
	case "toByte":
		return types.ToByte, types.ByteType, true
	case "toShort":
		return types.ToShort, types.ShortType, true
	case "toChar":
		return types.ToChar, types.CharType, true
	case "toString":
		return types.ToString, types.StringType, true
	}
	return types.NotBuiltin, types.InvalidType, false
}

// deprecatedConversion returns the type that a conversion Kotlin forbids
// should go through: Int for Long.toChar() and Double.toByte().
func deprecatedConversion(from types.Type, b types.Builtin) string {
	switch {
	case b == types.ToChar && from != types.IntType && from != types.CharType:
		return "Int"
	case (b == types.ToByte || b == types.ToShort) && (from == types.FloatType || from == types.DoubleType):
		return "Int"
	}
	return ""
}

// unsignedIntLit reports whether x is an unsigned literal of K2's
// integer literal type, 1u, not 1uL.
func unsignedIntLit(x syntax.Expr) bool {
	lit, ok := unchecked(x).(*syntax.IntLit)
	return ok && !lit.Long && lit.Unsigned
}

// builtinNamedArgs maps the named arguments of call x of the built-in member
// fn to the parameters of the member's overloads, each a list of
// parameter names, as K2 maps those of the declarations it stands for:
// "abc".substring(endIndex = 4, startIndex = 1) passes 1 first, which
// x.ArgMap records. It reports the arguments of a call that no overload
// takes, as K2 does, NONE_APPLICABLE first where the member has
// overloads, and returns false; else the overload taken.
func (c *Checker) builtinNamedArgs(x *syntax.Call, fn *syntax.Member, overloads [][]string, none bool) (int, bool) {
	if x.Names == nil || len(overloads) == 0 {
		return -1, true
	}
	fake := func(names []string) *types.FunSym {
		f := &types.FunSym{Name: fn.Name}
		for _, n := range names {
			f.Params = append(f.Params, &types.VarSym{Name: n, Type: types.AnyType})
		}
		return f
	}
	for k, names := range overloads {
		m := mapFIR(fake(names), x)
		if len(m.errs) > 0 || len(m.missing) > 0 {
			continue
		}
		if !slices.IsSorted(m.param) {
			x.ArgMap = m.param
		}
		return k, true
	}
	if none || len(overloads) > 1 {
		c.errorf(fn.P, "NONE_APPLICABLE", "none of the following candidates is applicable: %s", fn.Name)
	}
	m := mapFIR(fake(overloads[len(overloads)-1]), x)
	c.argMapErrors(x, fn.Name, m)
	if len(overloads) == 1 {
		// Of one declaration, its parameters without a value; of
		// overloads, as String.substring's, K2 reports none.
		for _, p := range m.missing {
			c.errorf(fn.P, "NO_VALUE_FOR_PARAMETER", "no value passed for parameter '%s'", p.Name)
		}
	}
	c.args(x, nil)
	return -1, false
}

// builtinArgOverloaded reports whether the built-in member name of receiver
// type rt, of one parameter, stands for several declarations of K2,
// which reports NONE_APPLICABLE of a call none of them takes: a number's
// arithmetic and compareTo, of each type of number, but those of an
// integer literal (lit), which has one of each but compareTo; Char's plus
// and minus, and String's plus.
func builtinArgOverloaded(rt types.Type, name string, lit bool) bool {
	switch {
	case rt == types.StringType:
		return name == "plus"
	case rt == types.CharType:
		return name == "plus" || name == "minus"
	case rt.IsNumeric():
		return !lit || name == "compareTo"
	}
	return false
}

// builtinArgNames returns the overloads of built-in member name of
// receiver type rt with parameters, as builtinNamedArgs takes them.
func builtinArgNames(rt types.Type, name string) [][]string {
	switch {
	case rt == types.StringType && name == "substring":
		return [][]string{{"startIndex"}, {"startIndex", "endIndex"}}
	case rt == types.StringType && name == "get":
		return [][]string{{"index"}}
	case name == "shl" || name == "shr" || name == "ushr":
		return [][]string{{"bitCount"}}
	}
	return [][]string{{"other"}}
}
