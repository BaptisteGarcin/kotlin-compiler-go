package check

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Operator conventions.
//
// On other types than the built-in ones, an operator calls a function
// declared operator, a member or an extension, as Kotlin defines it:
//
//	-x, +x, !x        x.unaryMinus(), x.unaryPlus(), x.not()
//	x + y, x - y, ... x.plus(y), x.minus(y), x.times(y), x.div(y), x.rem(y)
//	x < y, ...        x.compareTo(y) < 0, ...
//	x in y, x !in y   y.contains(x), !y.contains(x)
//	x(args)           x.invoke(args)
//	x += y, ...       x.plusAssign(y), or x = x.plus(y)
//	x[i] += y         x.set(i, x.get(i) + y), or x.get(i).plusAssign(y)
//	x++, x--          x = x.inc(), x = x.dec()
//
// Indexing, iteration and destructuring call get, set, iterator, hasNext,
// next and componentN. The checker builds the call, as a Call with
// Operator set whose receiver is the operand, already checked, in a
// Checked node; codegen generates it as any call. Compound assignments
// and ++ are rewritten into statements, with the receiver and indices of
// their target in temporaries, so that each is evaluated once.

// opNames maps an operator to the function it calls.
var opNames = map[syntax.Kind]string{
	syntax.PLUS: "plus", syntax.MINUS: "minus", syntax.STAR: "times", syntax.SLASH: "div", syntax.PERCENT: "rem",
	syntax.PLUS_EQ: "plusAssign", syntax.MINUS_EQ: "minusAssign", syntax.STAR_EQ: "timesAssign",
	syntax.SLASH_EQ: "divAssign", syntax.PERCENT_EQ: "remAssign",
	syntax.INC: "inc", syntax.DEC: "dec",
}

// operatorArity gives the number of parameters an operator function
// takes, by name: -1 for any number, -n for at least n.
var operatorArity = map[string]int{
	"unaryPlus": 0, "unaryMinus": 0, "not": 0, "inc": 0, "dec": 0,
	"iterator": 0, "hasNext": 0, "next": 0,
	"plus": 1, "minus": 1, "times": 1, "div": 1, "rem": 1, "mod": 1,
	"rangeTo": 1, "rangeUntil": 1, "contains": 1, "compareTo": 1, "equals": 1,
	"plusAssign": 1, "minusAssign": 1, "timesAssign": 1, "divAssign": 1, "remAssign": 1,
	"get": -1, "set": -2, "invoke": -0x7fff,
	"getValue": 2, "setValue": 3, "provideDelegate": 2,
}

// checkOperatorDecl checks a function declared operator: its name must be
// one of an operator, and it must take the operator's parameters.
func (c *Checker) checkOperatorDecl(d *syntax.FunDecl, owner *types.ClassSym, static bool) {
	if d.Name == "of" {
		c.checkOperatorOf(d, owner, static)
		return
	}
	n, ok := operatorArity[d.Name]
	if !ok {
		if k, err := strconv.Atoi(strings.TrimPrefix(d.Name, "component")); err == nil && k > 0 && strings.HasPrefix(d.Name, "component") {
			n, ok = 0, true
		}
	}
	if d.Contexts != nil && (d.Name == "getValue" || d.Name == "setValue" || d.Name == "provideDelegate") {
		// As K2's FirContextParametersDeclarationChecker, besides the
		// modifier's checks.
		c.errorf(d.ContextP, "UNSUPPORTED", "context parameters on delegation operators are unsupported")
	}
	switch {
	case !ok:
		c.errorf(d.P, "INAPPLICABLE_OPERATOR_MODIFIER", "'operator' modifier is inapplicable on this function: illegal function name")
	case d.Name == "mod" || d.Name == "modAssign":
		// % calls rem, and %= remAssign: mod is an operator no longer.
		c.errorf(d.P, "INAPPLICABLE_OPERATOR_MODIFIER", "'operator' modifier is inapplicable on this function: illegal function name")
	case static && d.Name != "invoke", owner == nil && d.Recv == nil && !static:
		// A companion block's member or a companion extension has no
		// receiver at all: only invoke, C(), is an operator of it.
		c.errorf(d.P, "INAPPLICABLE_OPERATOR_MODIFIER", "'operator' modifier is inapplicable on this function: must be a member or an extension function")
	case n >= 0 && len(d.Params) != n && !((d.Name == "inc" || d.Name == "dec") && defaultsOnly(d.Params)):
		c.errorf(d.P, "INAPPLICABLE_OPERATOR_MODIFIER", "'operator' modifier is inapplicable on this function: must have %s", countParams(n))
	case n < 0 && n != -0x7fff && len(d.Params) < -n:
		c.errorf(d.P, "INAPPLICABLE_OPERATOR_MODIFIER", "'operator' modifier is inapplicable on this function: must have at least %s", countParams(-n))
	case d.Name == "set" && (d.Params[len(d.Params)-1].Vararg || d.Params[len(d.Params)-1].Default != nil):
		// a[i] = v passes v last, which is so never omitted.
		c.errorf(d.P, "INAPPLICABLE_OPERATOR_MODIFIER", "'operator' modifier is inapplicable on this function: last parameter must not have a default value or be a vararg")
	case d.Suspend && (d.Name == "equals" || d.Name == "getValue" || d.Name == "setValue" || d.Name == "provideDelegate"):
		c.errorf(d.P, "INAPPLICABLE_OPERATOR_MODIFIER", "'operator' modifier is inapplicable on this function: must not be suspend")
	case n >= 0 && d.Name != "inc" && d.Name != "dec" && slices.ContainsFunc(d.Params, func(p *syntax.Param) bool { return p.Vararg || p.Default != nil }):
		c.errorf(d.P, "INAPPLICABLE_OPERATOR_MODIFIER", "'operator' modifier is inapplicable on this function: should not have varargs or parameters with default values")
	case d.Name == "equals" && d.Recv != nil:
		c.errorf(d.P, "INAPPLICABLE_OPERATOR_MODIFIER", "'operator' modifier is inapplicable on this function: must be a member function")
	case d.Name == "equals" && d.Params[0].Sym != nil && d.Params[0].Sym.Type != types.AnyType.Nullable() && !programAny(d.Params[0].Sym.Type):
		c.errorf(d.P, "INAPPLICABLE_OPERATOR_MODIFIER", "'operator' modifier is inapplicable on this function: must override ''equals()'' in Any")
	case (d.Name == "getValue" || d.Name == "setValue" || d.Name == "provideDelegate") && !c.takesKProperty(d.Params[1]):
		c.errorf(d.P, "INAPPLICABLE_OPERATOR_MODIFIER", "'operator' modifier is inapplicable on this function: second parameter must be of type KProperty<*> or its supertype")
	case d.Sym.Resolved:
		c.operatorReturn(d, owner)
	}
}

// suspendTest reports suspend function d annotated with kotlin.test's
// @Test, as written: the class or kotlin.test.Test, a typealias on the
// JVM, before it is expanded, as kotlinc's FirSuspendLimitationsChecker
// does (UNSUPPORTED_SUSPEND_TEST).
func (c *Checker) suspendTest(d *syntax.FunDecl) {
	for i := range d.Annotations {
		a := &d.Annotations[i]
		if a.Target != "" {
			continue
		}
		if al := c.lookupAlias(a.Name); al != nil {
			if al.Outer != nil || al.Pkg != "kotlin.test" || al.Name != "Test" {
				continue
			}
		} else if cls := c.lookupClass(a.Name); cls == nil || cls.Name != "kotlin/test/Test" {
			continue
		}
		c.errorf(modPos(d.Written, "suspend", d.P), "UNSUPPORTED_SUSPEND_TEST", "'suspend' functions annotated with '@kotlin.test.Test' are unsupported.")
		return
	}
}

// programAny reports whether t is kotlin.Any?, where the program declares
// kotlin.Any itself (-Xallow-kotlin-package), whose equals is the one
// all others override.
func programAny(t types.Type) bool {
	return t.K == types.Class && t.N && t.C != nil && t.C.Name == "kotlin/Any"
}

// operatorReturn checks the return type of operator function d, a member
// of owner or not, once it is known.
func (c *Checker) operatorReturn(d *syntax.FunDecl, owner *types.ClassSym) {
	ret := d.Sym.Ret.Flex()
	if ret.K == types.Invalid {
		// As K2, a written return type that doesn't resolve is not the
		// Int, Boolean or Unit the operator must return.
		if d.Ret == nil || !reportedError(ret) || d.Name != "compareTo" && d.Name != "contains" && d.Name != "hasNext" && !strings.HasSuffix(d.Name, "Assign") {
			return
		}
	}
	switch {
	case d.Name == "compareTo" && ret != types.IntType:
		c.errorf(d.P, "INAPPLICABLE_OPERATOR_MODIFIER", "'operator' modifier is inapplicable on this function: must return Int")
	case (d.Name == "contains" || d.Name == "hasNext") && ret != types.BoolType:
		c.errorf(d.P, "INAPPLICABLE_OPERATOR_MODIFIER", "'operator' modifier is inapplicable on this function: must return Boolean")
	case strings.HasSuffix(d.Name, "Assign") && ret != types.UnitType:
		c.errorf(d.P, "INAPPLICABLE_OPERATOR_MODIFIER", "'operator' modifier is inapplicable on this function: must return Unit")
	case d.Name == "inc" || d.Name == "dec":
		// The result is assigned to the receiver.
		recv := d.Sym.Recv
		if d.Recv == nil {
			if owner == nil {
				return
			}
			recv = owner.This()
		}
		if recv.K != types.Invalid && !c.subtype(d.Sym.Ret, recv) {
			c.errorf(d.P, "INAPPLICABLE_OPERATOR_MODIFIER", "'operator' modifier is inapplicable on this function: receiver must be a supertype of the return type")
		}
	}
}

// takesKProperty reports whether parameter p, a delegate operator's
// second, can take a KProperty<*>.
func (c *Checker) takesKProperty(p *syntax.Param) bool {
	cls := c.u.ext.class("kotlin/reflect/KProperty")
	if cls == nil || p.Sym == nil || p.Sym.Type.K == types.Invalid {
		return true
	}
	return c.subtype(types.GenericType(cls, []types.Arg{{V: types.Star}}), p.Sym.Type)
}

// defaultsOnly reports whether every parameter has a default value: as
// kotlinc, ++ calls an inc(s: String = "OK"), which other operators with
// no value parameters may not take.
func defaultsOnly(ps []*syntax.Param) bool {
	for _, p := range ps {
		if p.Default == nil || p.Vararg {
			return false
		}
	}
	return true
}

func countParams(n int) string {
	switch n {
	case 0:
		return "no value parameters"
	case 1:
		return "a single value parameter"
	}
	return fmt.Sprintf("%d value parameters", n)
}

// builtinOperand reports whether operators on a value of type t are the
// built-in ones: on numbers, Char, Boolean and String, and on type
// parameters, which compare through Comparable.
func builtinOperand(t types.Type) bool {
	t = t.Flex().NonNull()
	return t.IsNumeric() || t == types.CharType || t == types.BoolType || t == types.StringType ||
		t.IsParam() || t.K == types.Invalid || t.K == types.Nothing || t.K == types.Range
}

// builtinNullable reports whether t is a nullable number or Char, or
// Nothing, or null's type, whose arithmetic and comparisons are UNSAFE_OPERATOR_CALL:
// those of a non-null one are built in.
func builtinNullable(t types.Type) bool {
	t = t.Flex()
	n := t.NonNull()
	return t.K == types.Nothing || t.K == types.Null || t.K == types.Invalid || types.MayBeNull(t) && (n.IsNumeric() || n == types.CharType)
}

// compareMismatch reports, as K2, a comparison of a built-in type's value
// of type xt with one of type yt its compareTo doesn't take: none of a
// number's, 1 < "x", but the one of a nullable number's type; Char's and Boolean's single one's mismatch, 'c' < 1;
// and for a String, none of its member and its compareTo(ignoreCase)
// extension, whose shared mismatch is the argument's too.
func (c *Checker) compareMismatch(x *syntax.Binary, xt, yt types.Type) {
	switch n := xt.NonNull(); {
	case n.IsNumeric() && types.MayBeNull(yt) && yt.NonNull().IsNumeric() && !c.unstableCast(x.Y):
		// The compareTo of the non-null number fails only by its
		// nullability: compareTo(Int) of 1 < n for an Int? n.
		c.assignableExpr(yt, yt.NonNull(), x.Y, syntax.StartPos(x.Y), "ARGUMENT_TYPE_MISMATCH")
	case n.IsNumeric():
		c.errorf(x.P, "NONE_APPLICABLE", "none of the following candidates is applicable: compareTo of %s for %s", xt, yt)
	case n == types.StringType:
		c.errorf(x.P, "NONE_APPLICABLE", "none of the following candidates is applicable: compareTo of %s for %s", xt, yt)
		c.assignableExpr(yt, n, x.Y, syntax.StartPos(x.Y), "ARGUMENT_TYPE_MISMATCH")
	default:
		c.assignableExpr(yt, n, x.Y, syntax.StartPos(x.Y), "ARGUMENT_TYPE_MISMATCH")
	}
}

// unstableCast reports whether x is a var whose smart cast a closure's
// assignment makes unstable, which K2 doesn't rank as a nullable
// argument: d + a of a captured var a: Int? is NONE_APPLICABLE.
func (c *Checker) unstableCast(x syntax.Expr) bool {
	id, ok := x.(*syntax.Ident)
	if !ok {
		return false
	}
	_, ok = c.unstableCasts[id]
	return ok
}

// classBound reports whether t is a type parameter bounded by a class
// type, whose operator functions x op= v calls: destination += pair for a
// destination: M, M : MutableMap<in K, in V>.
func classBound(t types.Type) bool {
	t = t.Flex()
	return t.K == types.TypeParam && t.Param().Bound().NonNull().K == types.Class
}

// checked wraps an expression the checker already checked, of type t.
func checked(x syntax.Expr, t types.Type) *syntax.Checked {
	ch := &syntax.Checked{X: x}
	ch.P = x.Pos()
	ch.T = t
	return ch
}

// opCall builds and checks the operator call recv.name(args), where recv
// is checked already.
func (c *Checker) opCall(p syntax.Pos, recv syntax.Expr, name string, args []syntax.Expr, want types.Type) (*syntax.Call, types.Type) {
	m := &syntax.Member{X: recv, Name: name}
	m.P = p
	call := &syntax.Call{Fun: m, Args: args, Operator: true}
	call.P = p
	n := len(c.errs)
	t := c.expr(call, want)
	if ch, ok := recv.(*syntax.Checked); ok && c.classValues[ch.X] {
		// A class without a companion object, as a value, is only a
		// qualifier to K2, whose extensions aren't candidates: X..""
		// is an unresolved rangeTo, not one of a wrong receiver. Nor is
		// the qualifier then NO_COMPANION_OBJECT, as in X.rangeTo("").
		unresolved := false
		for i := n; i < len(c.errs); i++ {
			if e := c.errs[i]; e.Pos == p && (e.Name == "UNRESOLVED_REFERENCE_WRONG_RECEIVER" || e.Name == "NONE_APPLICABLE" || e.Name == "UNRESOLVED_REFERENCE") {
				e.Name, e.Msg = "UNRESOLVED_REFERENCE", "unresolved reference: "+name
				unresolved = true
			}
		}
		if unresolved {
			q := syntax.StartPos(ch.X)
			c.errs = slices.DeleteFunc(c.errs, func(e *syntax.Error) bool {
				return e.Pos == q && e.Name == "NO_COMPANION_OBJECT"
			})
		}
	}
	return call, t
}

// opExtension reports whether a receiver of type t has an operator
// extension named name that may take the argument arg: one of a nullable
// receiver's, as Int?.inc() or Long?.compareTo(Long?), or one of a
// built-in type's whose built-in operator doesn't take arg's type, as
// Int.compareTo(Char). The arguments must fit by their types.
func (c *Checker) opExtension(t types.Type, name string, args ...syntax.Expr) bool {
	t = t.Flex()
	x := &syntax.Call{Args: args}
	var ts []types.Type
	for _, cl := range c.extCalleesFor(name, t, x) {
		if !cl.f.Operator || !c.recvTakes(t, cl.f.Recv) || !c.mayTake(cl.f, x) {
			continue
		}
		if ts == nil {
			ts = c.argTypes(x)
		}
		if c.takeTypes([]*types.FunSym{cl.f}, x, ts) {
			return true
		}
	}
	return false
}

// binaryOpName returns the name of the operator function that an
// arithmetic operator or a comparison calls, or "".
func binaryOpName(k syntax.Kind) string {
	switch k {
	case syntax.LT, syntax.GT, syntax.LE, syntax.GE:
		return "compareTo"
	case syntax.PLUS, syntax.MINUS, syntax.STAR, syntax.SLASH, syntax.PERCENT:
		return opNames[k]
	}
	return ""
}

// never reports whether t is Nothing, the type of an expression that
// never completes.
func never(t types.Type) bool {
	return t.K == types.Nothing && !t.N
}

// nullableOperand reports whether t is a nullable type whose operators
// are only extensions: not a platform type, which may be used as not
// null, nor the type of null, nor a String?, whose plus is built in.
func nullableOperand(t types.Type) bool {
	t = t.Flex()
	return types.MayBeNull(t) && !t.P && t.K != types.Null && t.NonNull() != types.StringType && t.K != types.Invalid
}

// binaryOp checks an arithmetic operator or a comparison whose left
// operand, of type xt, isn't of a built-in type.
func (c *Checker) binaryOp(x *syntax.Binary, xt types.Type, want types.Type) types.Type {
	recv := checked(x.X, xt)
	switch x.Op {
	case syntax.LT, syntax.GT, syntax.LE, syntax.GE:
		call, t := c.opCall(x.P, recv, "compareTo", []syntax.Expr{x.Y}, noWant)
		x.Call = call
		if t.K != types.Invalid && t.Flex() != types.IntType {
			c.errorf(x.P, "COMPARE_TO_TYPE_MISMATCH", "'compareTo' must return Int, not %s", t)
		}
		return types.BoolType
	}
	var sink *system
	if c.opSink.x == x {
		sink = c.opSink.s
		c.sink, c.opSink.x = sink, nil
	}
	n := 0
	if sink != nil {
		n = len(sink.vars)
	}
	call, t := c.opCall(x.P, recv, opNames[x.Op], []syntax.Expr{x.Y}, want)
	x.Call = call
	if sink != nil && len(sink.vars) > n {
		// Its type is the call's, once the outer call is inferred.
		sink.fixups = append(sink.fixups, func(s *system) { x.SetType(s.final(t)) })
	}
	return t
}

// containsOp checks x in y, or x !in y, for a y that isn't a range written
// in place: y.contains(x).
func (c *Checker) containsOp(x *syntax.Binary) types.Type {
	yt := c.value(c.standalone(x.Y), noWant)
	if yt.K == types.Invalid {
		c.value(x.X, noWant)
		return types.BoolType
	}
	call, t := c.opCall(x.P, checked(x.Y, yt), "contains", []syntax.Expr{x.X}, types.BoolType)
	x.Call = call
	if x.Op == syntax.NOT_IN && t.K == types.Invalid && c.objectOperator(x.Y, c.classOf(yt), "contains") {
		// contains, an object, NOT_FUNCTION_AS_OPERATOR, is still
		// invoked: as K2, x !in y negates its result, which has no not
		// unless it is a Boolean.
		n := c.nestedOf(c.classOf(yt), "contains")
		if !slices.ContainsFunc(c.javaMethods(n, "invoke"), func(f *types.FunSym) bool {
			return f.Operator && ensuredRet(f).Flex().NonNull() == types.BoolType
		}) {
			c.errorf(x.P, "UNRESOLVED_REFERENCE", "unresolved reference: not")
		}
	}
	if t.K != types.Invalid && t.Flex() != types.BoolType {
		c.errorf(x.P, "RESULT_TYPE_MISMATCH", "'contains' must return Boolean, not %s", t)
	}
	if f := call.Sym; f != nil && f.Name == "contains" && len(f.Params) == 1 && types.MayBeNull(f.Params[0].Type) && f.Params[0].Type.Flex().NonNull() == types.AnyType {
		// ConcurrentHashMap's contains(Object), which Kotlin calls for in
		// as for its other operators, is containsValue, not containsKey.
		if cls := c.classOf(yt.Flex().NonNull()); cls != nil && c.isSubclassOf(cls, "java/util/concurrent/ConcurrentHashMap") {
			c.errorf(x.P, "CONCURRENT_HASH_MAP_CONTAINS_OPERATOR_ERROR", "method 'contains' from ConcurrentHashMap may have unexpected semantics: it calls 'containsValue' instead of 'containsKey'; use the explicit call or cast the value to kotlin.collections.Map")
		}
	}
	return types.BoolType
}

// unaryOp checks -x, +x or !x on a value of type xt that isn't a number
// or a Boolean.
func (c *Checker) unaryOp(x *syntax.Unary, xt types.Type, want types.Type) types.Type {
	name := map[syntax.Kind]string{syntax.MINUS: "unaryMinus", syntax.PLUS: "unaryPlus", syntax.NOT: "not"}[x.Op]
	call, t := c.opCall(x.P, checked(x.X, xt), name, nil, want)
	x.Call = call
	return t
}

// invokeOp checks x(args) on a value x of type ft that isn't a function:
// x.invoke(args).
func (c *Checker) invokeOp(x *syntax.Call, ft, want types.Type, sink *system) (types.Type, bool) {
	// Built-in types take invoke extensions too: "a"(12) for a
	// String.invoke(i: Int).
	if ft.K == types.Class && ft.C.Func || !c.hasFun(ft, "invoke", x) && !c.hasMemberInvoke(ft) {
		return types.InvalidType, false
	}
	if cls := c.classOf(ft.Flex()); cls != nil && c.invisibleLibraryClass(cls) && c.extCalleesFor("invoke", ft, x) == nil {
		// The invoke of a class the code can't see, a library's internal
		// HasInvoke1, isn't a candidate, so K2 reports the variable
		// unresolved, of an error type (KSP's internalOfFriends).
		name := "invoke"
		if id, ok := x.Fun.(*syntax.Ident); ok {
			name = id.Name
		}
		c.errorf(x.Fun.Pos(), "UNRESOLVED_REFERENCE", "unresolved reference: %s", name)
		c.args(x, nil)
		return types.InvalidType, true
	}
	m := &syntax.Member{X: checked(x.Fun, ft), Name: "invoke"}
	m.P = x.Fun.Pos()
	x.Fun, x.Operator = m, true
	return c.call(x, want, sink), true
}

// hasMemberInvoke reports whether the class of t has a member function
// invoke that the call doesn't fit: K2 reports that function's errors,
// as NO_VALUE_FOR_PARAMETER for f(p0 = "") of a class implementing
// (String) -> Unit by invoke(myParamName: String), not the name
// unresolved.
func (c *Checker) hasMemberInvoke(t types.Type) bool {
	cls := c.classOf(t.Flex())
	if cls == nil || types.MayBeNull(t.Flex()) {
		return false
	}
	if _, ok := c.contextFuncSuper(t); ok {
		return false // its invoke takes the context's arguments
	}
	cls.Ensure()
	return !cls.Missing && len(c.accessible(cls, c.javaMethods(cls, "invoke"))) > 0
}

// temp declares a temporary local holding a checked expression x of type
// t, and returns its statement.
func (c *Checker) temp(p syntax.Pos, what string, x syntax.Expr, t types.Type) *syntax.VarStmt {
	c.temps++
	vs := &syntax.VarStmt{P: p, Name: fmt.Sprintf("<%s%d>", what, c.temps), Init: checked(x, t)}
	c.varStmt(vs)
	return vs
}

// tempRef refers to a temporary.
func tempRef(vs *syntax.VarStmt, p syntax.Pos) *syntax.Ident {
	id := &syntax.Ident{Name: vs.Name}
	id.P = p
	return id
}

// indexCompound checks a compound assignment or ++ of an element, x[i] op=
// v, of a receiver that isn't an array: it reports false for an array
// indexed by an Int, which assigns elements directly, and not for one
// with an operator get(Long) or get(Int, Int). The receiver and indices
// go to temporaries; then, if the element has the assignment operator
// assignOp (plusAssign, taking arg), it is x.get(i).plusAssign(v), and
// otherwise x.set(i, x.get(i) op v). value builds the new value from the
// element read. It returns a function that makes another read of the
// element, to check after the statements.
func (c *Checker) indexCompound(p syntax.Pos, ix *syntax.Index, assignOp string, arg syntax.Expr, value func(read syntax.Expr) syntax.Expr) ([]syntax.Stmt, func() syntax.Expr, bool) {
	xt := c.value(c.standalone(ix.X), noWant)
	ix.X = checked(ix.X, xt)
	if xt.K == types.Invalid {
		return nil, nil, false
	}
	ts := make([]types.Type, len(ix.Args))
	if slices.ContainsFunc(ix.Args, func(a syntax.Expr) bool { _, ok := a.(*syntax.Lambda); return ok }) {
		// A lambda or a reference takes its type from get's parameter,
		// as A[::f] += 1 for an operator get(IFoo) does a fun
		// interface's: x.get(i) is checked first, and the index keeps the
		// type it gave the lambda.
		probe := &syntax.Index{X: checked(ix.X, xt), Args: slices.Clone(ix.Args)}
		probe.P = ix.P
		c.value(probe, noWant)
		for i, a := range ix.Args {
			if l, ok := a.(*syntax.Lambda); ok {
				ts[i] = l.T
				ix.Args[i] = checked(a, ts[i])
			}
		}
	}
	for i, a := range ix.Args {
		if _, done := a.(*syntax.Checked); done {
			continue
		}
		ts[i] = c.value(a, noWant)
		ix.Args[i] = checked(a, ts[i])
	}
	if xt.NonNull().IsArray() && len(ts) == 1 && (ts[0].K == types.Int || ts[0].K == types.Invalid) {
		if assignOp != "" && ts[0].K == types.Int && !xt.N && types.ArrayElem(xt).K == types.Invalid {
			// a[0] += v for an array of an error type, as Array(1) {
			// unresolved() }: K2 finds neither a[0].plusAssign(v) nor
			// a[0] = a[0].plus(v), and reports the operator (KT-84061),
			// though not a member of the error type elsewhere.
			c.errorf(p, "UNRESOLVED_REFERENCE", "unresolved reference: %s", assignOp)
		}
		return nil, nil, false
	}
	recv := c.temp(p, "array", ix.X, xt)
	stmts := []syntax.Stmt{recv}
	var idx []*syntax.VarStmt
	for i, a := range ix.Args {
		vs := c.temp(p, "index", a, ts[i])
		idx = append(idx, vs)
		stmts = append(stmts, vs)
	}
	elem := func() syntax.Expr {
		e := &syntax.Index{X: tempRef(recv, p)}
		e.P = ix.P
		for _, vs := range idx {
			e.Args = append(e.Args, tempRef(vs, p))
		}
		return e
	}
	read := elem()
	et := c.value(read, noWant)
	if et.K == types.Invalid {
		c.unresolvedArg(arg)
		return stmts, elem, true
	}
	if r := c.stub(et.Flex()); r != nil {
		// As kotlinc's BUILDER_INFERENCE_STUB_RECEIVER, an element of a
		// builder's type doesn't fix it here, as it does in get(0) + "K":
		// this[0] += "K" in buildList { add("O") } is an error.
		c.errorf(ix.P, "BUILDER_INFERENCE_STUB_RECEIVER", "the type of a receiver hasn't been inferred yet. Specify type argument for generic parameter '%s' explicitly.", et.Flex().Param().Name)
		return stmts, elem, true
	}
	if assignOp != "" && !builtinOperand(et) && c.hasFun(et.NonNull(), assignOp, &syntax.Call{Args: []syntax.Expr{arg}}) {
		// As in Kotlin, x.set(i, x.get(i).plus(v)) may apply too: then
		// the two are ambiguous, and v isn't checked.
		opName := strings.TrimSuffix(assignOp, "Assign")
		probe := &syntax.Call{Args: []syntax.Expr{arg}}
		if c.hasFun(et.NonNull(), opName, probe) && c.setFits(xt, len(idx), et, opName, probe) {
			c.errorf(p, "ASSIGN_OPERATOR_AMBIGUITY", "assignment operators ambiguity: '%s' and '%s' both apply", assignOp, opName)
			c.ambiguousOpArg(arg)
			return stmts, elem, true
		}
		call, t := c.opCall(p, checked(read, et), assignOp, []syntax.Expr{arg}, noWant)
		c.wantUnit(p, assignOp, t)
		return append(stmts, &syntax.ExprStmt{X: call}), elem, true
	}
	set := &syntax.Assign{P: p, Op: syntax.ASSIGN, Target: elem(), Value: value(checked(read, et))}
	n := len(c.errs)
	c.assign(set)
	if assignOp != "" {
		c.unresolvedCompoundSet(p, assignOp, set.Value, n)
	}
	return append(stmts, set), elem, true
}

// setCallErrors are the errors of a set call that doesn't take its
// arguments, or isn't an operator.
var setCallErrors = map[string]bool{
	"ARGUMENT_TYPE_MISMATCH": true, "NO_VALUE_FOR_PARAMETER": true, "TOO_MANY_ARGUMENTS": true,
	"NONE_APPLICABLE": true, "INAPPLICABLE_CANDIDATE": true, "TYPE_MISMATCH": true, "ASSIGNMENT_TYPE_MISMATCH": true,
	"OPERATOR_MODIFIER_REQUIRED": true,
}

// unresolvedCompoundSet reports x[i] op= v, whose x.set(i, x.get(i) op v)
// reported the errors after n, as K2 does: if op applies, value of a
// type, and only set doesn't take its result, the assignment operator
// is unresolved.
func (c *Checker) unresolvedCompoundSet(p syntax.Pos, assignOp string, value syntax.Expr, n int) {
	if len(c.errs) == n || value.Type().K == types.Invalid {
		return
	}
	for _, e := range c.errs[n:] {
		if !setCallErrors[e.Name] {
			return
		}
	}
	c.errs = c.errs[:n]
	c.errorf(p, "UNRESOLVED_REFERENCE", "unresolved reference: %s", assignOp)
}

// opFits reports whether a receiver of type t has an operator function
// name that may take call x and whose result may be assigned to want:
// whether x op= v may also be x = x.op(v), as Kotlin resolves it. It
// decides from the declarations, without checking x's arguments (a
// lambda's body would be checked once per form, which is exponential
// in nested x[i] += { }), and where they can't tell, it is true. So a
// var list: ArrayList<Int>'s list - 2, a List<Int>, doesn't fit.
func (c *Checker) opFits(t types.Type, name string, x *syntax.Call, want types.Type) bool {
	t = t.Flex()
	if !types.MayBeNull(t) {
		if builtinFun(t, name, len(x.Args)) {
			return true
		}
		if cls := c.classOf(t); cls != nil {
			cls.Ensure()
			if cls.Missing {
				return true
			}
			for _, cl := range c.memberCallees(c.accessible(cls, c.javaMethods(cls, name)), t) {
				if c.mayTake(cl.f, x) && c.retFits(substRet(cl.recv, ensuredRet(cl.f)), want, cl.tparams) {
					return true
				}
			}
		}
	}
	for _, cl := range c.extCalleesFor(name, t, x) {
		if cl.f.Operator && c.recvTakes(t, cl.f.Recv) && c.mayTake(cl.f, x) && c.retFits(substRet(c.extRecvSubst(t, cl), ensuredRet(cl.f)), want, cl.tparams) {
			return true
		}
	}
	return false
}

// substRet applies s, which may be nil, to a declared type.
func substRet(s types.Subst, t types.Type) types.Type {
	if len(s) == 0 {
		return t
	}
	return s.Apply(t)
}

// extRecvSubst returns the type arguments of extension cl's own type
// parameters that its receiver's type gives for a receiver of type rt:
// T of Collection<T>.plus(T): List<T> is Int for a List<Int>.
func (c *Checker) extRecvSubst(rt types.Type, cl callee) types.Subst {
	if len(cl.tparams) == 0 {
		return nil
	}
	own := func(u types.Type) bool { return u.K == types.TypeParam && slices.Contains(cl.tparams, u.Param()) }
	r := cl.f.Recv.NonNull()
	if own(r) {
		return types.Subst{r.Param(): {T: rt.Flex().NonNull()}}
	}
	if r.K != types.Class {
		return nil
	}
	sup, ok := c.asSuper(rt.Flex().NonNull(), r.C)
	if !ok {
		return nil
	}
	actual := classSubst(sup)
	s := types.Subst{}
	for p, a := range classSubst(r) {
		if b, ok := actual[p]; ok && own(a.T) {
			s[a.T.Param()] = b
		}
	}
	return s
}

// retFits reports whether a function's result type ret, which may
// mention its own type parameters tparams, may be assigned to want. With
// them, only the classes and the nullability are compared.
func (c *Checker) retFits(ret, want types.Type, tparams []*types.TypeParamSym) bool {
	if ret.K == types.Invalid || want.K == types.Invalid {
		return true
	}
	own := func(u types.Type) bool { return u.K == types.TypeParam && slices.Contains(tparams, u.Param()) }
	if !ret.Has(own) {
		return c.subtype(ret, want)
	}
	r, w := ret.Flex(), want.Flex()
	if own(r.NonNull()) {
		return true
	}
	if types.MayBeNull(r) && !types.MayBeNull(w) {
		return false
	}
	if r.NonNull().K != types.Class || w.NonNull().K != types.Class {
		return true
	}
	_, ok := c.asSuper(r.NonNull(), w.NonNull().C)
	return ok
}

// setFits reports whether a receiver of type xt has an operator set
// taking n indices whose value parameter an element's opName(arg)
// result fits: whether x[i] op= v may also be x.set(i, x.get(i).op(v)).
func (c *Checker) setFits(xt types.Type, n int, et types.Type, opName string, probe *syntax.Call) bool {
	xt = xt.Flex()
	var params []types.Type
	if !types.MayBeNull(xt) {
		if cls := c.classOf(xt); cls != nil {
			cls.Ensure()
			for _, cl := range c.memberCallees(c.accessible(cls, c.javaMethods(cls, "set")), xt) {
				if len(cl.f.Params) == n+1 {
					params = append(params, substRet(cl.recv, cl.f.Params[n].Type))
				}
			}
		}
	}
	for _, cl := range c.extCalleesFor("set", xt, nil) {
		if cl.f.Operator && len(cl.f.Params) == n+1 && c.recvTakes(xt, cl.f.Recv) {
			p := substRet(c.extRecvSubst(xt, cl), cl.f.Params[n].Type)
			if p.Has(func(u types.Type) bool { return u.K == types.TypeParam && slices.Contains(cl.tparams, u.Param()) }) {
				p = types.InvalidType // unknown: fits
			}
			params = append(params, p)
		}
	}
	for _, p := range params {
		if c.opFits(et, opName, probe, p) {
			return true
		}
	}
	return false
}

// unresolvedArg checks the value v of an operator call that is ambiguous,
// or that has no operator to call, once, as kotlinc checks an unresolved
// call's arguments: the errors in a lambda's body are reported, even in
// nested x[i] += { x[i] += { } }, whose check stays linear.
func (c *Checker) unresolvedArg(v syntax.Expr) {
	if v == nil {
		return
	}
	if _, done := v.(*syntax.Checked); done {
		return
	}
	c.args(&syntax.Call{Args: []syntax.Expr{v}}, nil)
}

// ambiguousOpArg is unresolvedArg for the value of an ambiguous x op= v:
// as K2, which completes neither candidate, it reports the errors in the
// bodies of v's lambdas but not that v's own calls, lambdas' parameters
// and references can't be inferred without one, as id { t -> A() } and
// id(::foo) (coroutines/inference/plusAssignWithLambda2.kt).
func (c *Checker) ambiguousOpArg(v syntax.Expr) {
	n := len(c.errs)
	c.unresolvedArg(v)
	if len(c.errs) == n || v == nil {
		return
	}
	type span struct{ from, to syntax.Pos }
	var bodies []span
	syntax.Inspect(v, func(x any) bool {
		if l, ok := x.(*syntax.Lambda); ok && l.Body != nil && len(l.Body.Stmts) > 0 {
			bodies = append(bodies, span{syntax.StmtPos(l.Body.Stmts[0]), l.Body.End})
		}
		return true
	})
	inBody := func(p syntax.Pos) bool {
		return slices.ContainsFunc(bodies, func(b span) bool { return !p.Before(b.from) && (b.to == syntax.Pos{} || p.Before(b.to)) })
	}
	kept := c.errs[:n]
	for _, e := range c.errs[n:] {
		switch e.Name {
		case "CANNOT_INFER_PARAMETER_TYPE", "CANNOT_INFER_VALUE_PARAMETER_TYPE", "CANNOT_INFER_IT_PARAMETER_TYPE", "OVERLOAD_RESOLUTION_AMBIGUITY":
			if e.Name != "OVERLOAD_RESOLUTION_AMBIGUITY" || strings.Contains(e.Msg, "::") {
				if !inBody(e.Pos) {
					continue
				}
			}
		}
		kept = append(kept, e)
	}
	c.errs = kept
}

func (c *Checker) wantUnit(p syntax.Pos, name string, t types.Type) {
	if t.K != types.Invalid && t.K != types.Unit {
		c.errorf(p, "ASSIGNMENT_OPERATOR_SHOULD_RETURN_UNIT", "function '%s' should return Unit", name)
	}
}

// compoundOp checks x op= v whose target x, already checked as an
// assignment target of type tt, isn't of a built-in type. With
// x.plusAssign(v) and no plus, or a val x, it calls plusAssign; with plus
// only, it is x = x.plus(v); with both and a var x, it is ambiguous.
// recv is x read with its smart cast, of type rt, or nil if it has none.
// It reports whether x op= v calls x.plusAssign(v), which leaves x as it
// is. dropped is the error of assigning to x, which isn't reported where
// x op= v calls plusAssign.
func (c *Checker) compoundOp(s *syntax.Assign, tt, want types.Type, mutable bool, recv syntax.Expr, rt types.Type, dropped *syntax.Error) bool {
	assignName, opName := opNames[s.Op], opNames[arithOf(s.Op)]
	if recv == nil {
		recv, rt = checked(s.Target, tt), tt
	}
	probe := &syntax.Call{Args: []syntax.Expr{s.Value}}
	hasAssign := c.hasFun(rt.NonNull(), assignName, probe)
	hasOp := c.hasFun(rt.NonNull(), opName, probe)
	fits := hasAssign && hasOp && mutable && c.opFits(rt.NonNull(), opName, probe, want)
	if fits && rt.Flex().NonNull().IsNumeric() && c.argTypes(probe)[0].K == types.Nothing {
		// a + todo() is ambiguous among Int's plus functions, which all
		// take a Nothing: only a.plusAssign(todo()) applies.
		fits = false
	}
	if ret, ok := c.anonDeclaredRet(s.Value); fits && ok && !c.anonRetOpFits(rt.NonNull(), opName, probe, ret) && c.anonRetOpFits(rt.NonNull(), assignName, probe, ret) {
		// x += id(fun(t): A { ... }) for a plus taking a (T) -> Int and a
		// plusAssign taking an (Int) -> T: the anonymous function's
		// declared result rules plus out, and K2 calls plusAssign
		// (coroutines/inference/plusAssignWithLambda2.kt).
		fits = false
	}
	if lit := c.clArg(s.Value); fits && lit != nil && !c.clOpFits(rt.NonNull(), assignName, lit) && !c.clOpFits(rt.NonNull(), opName, lit) {
		// x += ["string"] for a MutableList<Int>: the literal fits neither
		// plusAssign nor plus, and K2 reports its elements, as the
		// plusAssign call's.
		fits = false
	}
	// K2 resolves both x.plusAssign(v) and x.plus(v), and takes
	// x = x.plus(v) where only plus applies, of a val x too, whose
	// reassignment it reports: l += 1 of an ArrayList<String>.
	onlyOp := !fits && hasAssign && hasOp && c.onlyOpApplies(s.P, recv, assignName, opName, s.Value)
	switch {
	case fits:
		c.errorf(s.P, "ASSIGN_OPERATOR_AMBIGUITY", "assignment operators ambiguity: '%s' and '%s' both apply", assignName, opName)
		s.Ambiguous = true
		c.ambiguousOpArg(s.Value)
		return false
	case hasAssign && !onlyOp:
		call, t := c.opCall(s.P, recv, assignName, []syntax.Expr{s.Value}, noWant)
		c.wantUnit(s.P, assignName, t)
		s.Stmts = []syntax.Stmt{&syntax.ExprStmt{X: call}}
		return true
	case !hasOp:
		if f := c.contextlessFun(rt.NonNull(), assignName, probe); f != nil {
			c.noContextArg(s.P, f)
			c.unresolvedArg(s.Value)
			return false
		}
		if name := assignName; c.objectOperator(recv, c.classOf(rt), name) || c.objectOperator(recv, c.classOf(rt), opName) {
			if !c.objectOperator(recv, c.classOf(rt), name) {
				name = opName
			}
			c.errorf(s.P, "NOT_FUNCTION_AS_OPERATOR", "object '%s' cannot be used as operator", name)
			c.unresolvedArg(s.Value)
			return false
		}
		if c.opProperty(recv, rt, assignName, s.Value) {
			// x.plusAssign is an extension property of a function type:
			// kotlinc resolves x.plusAssign(v) to its invoke, which isn't
			// an operator call.
			c.errorf(s.P, "NOT_FUNCTION_AS_OPERATOR", "property '%s' cannot be used as operator", assignName)
			return false
		}
		for _, name := range []string{assignName, opName} {
			if c.hasOperatorNamed(rt.NonNull(), name) {
				// Operators that don't take v: K2 resolves the call as
				// theirs, plusAssign's first, and reports why they don't.
				c.opCall(s.P, recv, name, []syntax.Expr{s.Value}, noWant)
				return false
			}
		}
		if !c.intersectionWrongRecv(s.P, opName, rt, false) {
			c.errorf(s.P, "UNRESOLVED_REFERENCE", "operator '%s' cannot be applied to %s", s.Op, rt)
		}
		return false
	case !mutable && dropped != nil && dropped.Name == "VAL_REASSIGNMENT":
		// x = x.plus(v) on a val x: K2 reports the reassignment, as
		// reassign does, and still resolves plus, with its errors.
	case !mutable:
		c.errorf(s.Target.Pos(), "VARIABLE_EXPECTED", "val cannot be reassigned")
		return false
	}
	op := arithOf(s.Op)
	var b *syntax.Binary
	n := len(c.errs)
	s.Stmts, _ = c.reassign(s.P, s.Target, tt, func(read syntax.Expr) syntax.Expr {
		b = &syntax.Binary{Op: op, X: read, Y: s.Value}
		b.P = s.P
		return b
	})
	if _, ok := s.Target.(*syntax.Index); ok && b != nil {
		// a[i] op= v of an array: a.set(i, a[i] op v), as for other
		// receivers (see indexCompound).
		c.unresolvedCompoundSet(s.P, opNames[s.Op], b, n)
	}
	return false
}

// onlyOpApplies reports whether recv.opName(v) resolves without errors
// and recv.assignName(v) doesn't, both checked quietly. A v with a
// lambda or an object, which are checked once, is taken as fitting both.
// One with a call, or with a simple name that only an expected type
// resolves (see csrAtomArg), is checked on a copy of its tree, as a call's
// resolution stays in the tree, and as K2 judges the calls by their
// candidates: errors in v don't fail them, but an ambiguity does, which
// isn't reported where v's type is an error. So listOfSets += setOf(A),
// for a val MutableList<Set<E>> whose plusAssign of an element and of a
// collection both take the Set, is listOfSets = listOfSets + setOf(A),
// whose plus of a collection is more specific
// (kt83304mutableCollectionOperators.kt).
func (c *Checker) onlyOpApplies(p syntax.Pos, recv syntax.Expr, assignName, opName string, v syntax.Expr) bool {
	once, copied := false, false
	syntax.Inspect(v, func(n any) bool {
		switch n := n.(type) {
		case *syntax.Lambda, *syntax.ObjectExpr, *syntax.Jump, *syntax.Assign:
			once = true
		case *syntax.Call:
			copied = true
		case *syntax.Ident:
			if _, ok := c.csrAtomArg(n); ok {
				copied = true
			}
		}
		return !once
	})
	if once {
		return false
	}
	fails := func(name string) (failed bool) {
		c.quietly(func() {
			n, h := len(c.errs), c.hiddenAmbiguities
			if !copied {
				c.opCall(p, recv, name, []syntax.Expr{v}, noWant)
				failed = len(c.errs) > n
				return
			}
			vc := cloneTreeAt(v)
			start := syntax.StartPos(vc)
			c.opCall(p, recv, name, []syntax.Expr{vc}, noWant)
			failed = c.hiddenAmbiguities > h || slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool {
				return e.Pos == start || !inSpan(vc, e.Pos)
			})
		})
		return failed
	}
	return fails(assignName) && !fails(opName)
}

// inSpan reports whether p is within x's source, from its start to the
// start of what follows its last token, as near as the tree tells it.
func inSpan(x syntax.Expr, p syntax.Pos) bool {
	if p.Before(syntax.StartPos(x)) {
		return false
	}
	end := syntax.StartPos(x)
	syntax.Inspect(x, func(n any) bool {
		if e, ok := n.(syntax.Expr); ok && e != nil {
			if q := e.Pos(); end.Before(q) {
				end = q
			}
		}
		return true
	})
	return !end.Before(p) || p.Line == end.Line
}

// incDecOp checks x++ or x-- on a target of type t that isn't a number or
// a Char: x = x.inc(), whose read keep may change, as reassign returns it.
func (c *Checker) incDecOp(u *syntax.Unary, t types.Type, keep func(func(syntax.Expr) syntax.Expr) func(syntax.Expr) syntax.Expr) ([]syntax.Stmt, func() syntax.Expr) {
	var call *syntax.Call
	n := len(c.errs)
	stmts, ref := c.reassign(u.P, u.X, t, keep(func(read syntax.Expr) syntax.Expr {
		m := &syntax.Member{X: read, Name: opNames[u.Op]}
		m.P = u.P
		call = &syntax.Call{Fun: m, Operator: true}
		call.P = u.P
		return call
	}))
	if call != nil && call.Type().K == types.Unit && !call.Type().N {
		// An inc or dec that returns Unit can't be assigned back, which
		// kotlinc reports as such, not as the assignment's mismatch.
		for _, e := range c.errs[n:] {
			if e.Name == "ASSIGNMENT_TYPE_MISMATCH" {
				e.Name = "INC_DEC_SHOULD_NOT_RETURN_UNIT"
				e.Msg = "functions inc(), dec() shouldn't return Unit to be used by operators ++, --"
			}
		}
	} else if call != nil && len(c.errs) == n {
		c.condReturnsAssigned(u.X, call)
	}
	if call != nil && !(call.Type().K == types.Unit && !call.Type().N) {
		// Nor one that returns another type: its result's mismatch.
		for _, e := range c.errs[n:] {
			if e.Name == "ASSIGNMENT_TYPE_MISMATCH" {
				e.Name = "RESULT_TYPE_MISMATCH"
			}
		}
	}
	return stmts, ref
}

// reassign checks target = value(target), for a target already checked
// as an assignment target of type tt. A member target's receiver goes to
// a temporary unless it is this, a local or a name that isn't a variable
// (an object), so that it is evaluated once: a property's getter may have
// effects. So do an array element's array and indices. It returns a
// function that makes another read of the target, to check after the
// statements.
func (c *Checker) reassign(p syntax.Pos, target syntax.Expr, tt types.Type, value func(read syntax.Expr) syntax.Expr) ([]syntax.Stmt, func() syntax.Expr) {
	var stmts []syntax.Stmt
	ref := func() syntax.Expr { return target }
	if id, ok := target.(*syntax.Ident); ok {
		ref = func() syntax.Expr {
			n := &syntax.Ident{Name: id.Name}
			n.P = id.P
			return n
		}
	}
	if m, ok := target.(*syntax.Member); ok {
		stable := false
		switch x := m.X.(type) {
		case *syntax.This:
			stable = true
		case *syntax.Ident:
			_, _, local := c.scope.lookup(x.Name)
			stable = local || !c.isVar(x.Name)
		}
		switch {
		case stable:
			ref = func() syntax.Expr {
				n := &syntax.Member{X: m.X, Name: m.Name}
				n.P = m.P
				return n
			}
		default:
			recv := c.temp(p, "receiver", m.X, m.X.Type())
			stmts = append(stmts, recv)
			ref = func() syntax.Expr {
				n := &syntax.Member{X: tempRef(recv, p), Name: m.Name}
				n.P = m.P
				return n
			}
		}
	}
	if ix, ok := target.(*syntax.Index); ok {
		// An array's element: the array and the indices go to
		// temporaries, and the read and the write are distinct nodes.
		recv := c.temp(p, "array", ix.X, ix.X.Type())
		stmts = append(stmts, recv)
		var idx []*syntax.VarStmt
		for _, a := range ix.Args {
			vs := c.temp(p, "index", a, a.Type())
			idx = append(idx, vs)
			stmts = append(stmts, vs)
		}
		ref = func() syntax.Expr {
			e := &syntax.Index{X: tempRef(recv, p)}
			e.P = ix.P
			for _, vs := range idx {
				e.Args = append(e.Args, tempRef(vs, p))
			}
			return e
		}
	}
	read := ref()
	rt := c.value(read, noWant)
	a := &syntax.Assign{P: p, Op: syntax.ASSIGN, Target: ref(), Value: value(checked(read, rt))}
	c.assign(a)
	return append(stmts, a), ref
}

// propOperator reports whether a receiver of type rt has a property name,
// a member or an extension, of a type that can be invoked with args, that
// an operator call of the name would resolve to.
func (c *Checker) propOperator(rt types.Type, name string, args ...syntax.Expr) bool {
	if rt.K == types.Invalid {
		return false
	}
	n := len(c.errs)
	pt, ok := c.propOn(rt, name)
	c.errs = c.errs[:n]
	return ok && c.invokableWith(pt, &syntax.Call{Args: args})
}

// opProperty reports whether the receiver recv, of type rt, has an
// extension property name, of a function type that may take args, that
// an operator's function of the name would be called for: a property
// isn't an operator, as kotlinc's NOT_FUNCTION_AS_OPERATOR.
func (c *Checker) opProperty(recv syntax.Expr, rt types.Type, name string, args ...syntax.Expr) bool {
	if rt.K == types.Invalid {
		return false
	}
	if cls := c.classOf(rt.NonNull()); cls != nil && c.hasProp(cls, name) {
		return false
	}
	probe := &syntax.Member{X: checked(recv, rt), Name: name}
	probe.P = recv.Pos()
	n := len(c.errs)
	pt, ok := c.extProp(probe, rt)
	c.errs = c.errs[:n]
	return ok && c.invokableWith(pt, &syntax.Call{Args: args})
}

// objectOperator reports whether an operator call of the function name
// on recv, which names object cls, resolves to the invoke operator of an
// object nested in cls and named name, as kotlinc resolves A + 1 for
// object A { object plus { operator fun invoke(x: Int) } }: an object
// isn't an operator, as kotlinc's NOT_FUNCTION_AS_OPERATOR. The class
// mustn't have a function of the name, which the call takes first.
func (c *Checker) objectOperator(recv syntax.Expr, cls *types.ClassSym, name string) bool {
	for {
		ch, ok := recv.(*syntax.Checked)
		if !ok {
			break
		}
		recv = ch.X
	}
	if cls == nil || !cls.Object || c.classRef(recv) != cls || len(c.javaMethods(cls, name)) > 0 {
		return false
	}
	n := c.nestedOf(cls, name)
	return n != nil && n.Object && c.hasOperatorNamed(types.ClassType(n), "invoke")
}

// hasOperatorNamed reports whether type t has an operator function named
// name, a member or an extension in scope.
func (c *Checker) hasOperatorNamed(t types.Type, name string) bool {
	if cls := c.classOf(t); cls != nil {
		cls.Ensure()
		if slices.ContainsFunc(c.accessible(cls, c.javaMethods(cls, name)), func(f *types.FunSym) bool { return f.Operator }) {
			return true
		}
	}
	return slices.ContainsFunc(c.extCallees(name, t), func(cl callee) bool { return cl.f.Operator })
}

// anonDeclaredRet returns the declared result type of the anonymous
// function that x is, or that x passes through calls of identity-shaped
// generic functions, as id(fun(t): A { ... }) of fun <T> id(x: T) = x,
// and whether there is one.
func (c *Checker) anonDeclaredRet(x syntax.Expr) (types.Type, bool) {
	for range 8 {
		switch e := x.(type) {
		case *syntax.Lambda:
			if !e.Anon || e.AnonRet == nil || e.AnonRecv != nil || len(e.AnonTParams) > 0 {
				return types.InvalidType, false
			}
			n := len(c.errs)
			t := c.resolveType(e.AnonRet)
			c.errs = c.errs[:n]
			return t, t.K != types.Invalid
		case *syntax.Call:
			id, ok := e.Fun.(*syntax.Ident)
			if !ok || e.Invoke || len(e.Args) != 1 || e.Names != nil || len(e.TypeArgs) > 0 {
				return types.InvalidType, false
			}
			fs := c.topFuns(id.Name)
			if len(fs) == 0 || !slices.ContainsFunc(fs, isIdentityFun) {
				return types.InvalidType, false
			}
			for _, f := range fs {
				if !isIdentityFun(f) {
					return types.InvalidType, false
				}
			}
			x = e.Args[0]
		default:
			return types.InvalidType, false
		}
	}
	return types.InvalidType, false
}

// isIdentityFun reports whether f is fun <T> f(x: T): T, which passes its
// argument's type through.
func isIdentityFun(f *types.FunSym) bool {
	if len(f.TypeParams) != 1 || len(f.Params) != 1 || f.Recv.K != types.Invalid || f.Params[0].Vararg {
		return false
	}
	p, r := f.Params[0].Type, ensuredRet(f)
	return p.K == types.TypeParam && p.Param() == f.TypeParams[0] && r == p
}

// anonRetOpFits reports whether an anonymous function declared to return
// ret may be passed to an operator function name, a member or an
// extension that takes one argument on a receiver of type t: whether its
// parameter's function type may return ret, or that can't be told, as
// for a result that mentions the function's own type parameters.
func (c *Checker) anonRetOpFits(t types.Type, name string, probe *syntax.Call, ret types.Type) bool {
	t = t.Flex()
	fits := func(cl callee, s types.Subst) bool {
		if len(cl.f.Params) != 1 {
			return false
		}
		p := substRet(s, cl.f.Params[0].Type).NonNull()
		if !p.IsFunc() {
			return true
		}
		r := p.A.Get(p.A.Len() - 1).T
		for _, tp := range append(slices.Clip(cl.tparams), cl.f.TypeParams...) {
			if mentionsParam(r, tp) {
				return true
			}
		}
		return r.K == types.Unit || c.subtype(ret, r)
	}
	if !types.MayBeNull(t) {
		if cls := c.classOf(t); cls != nil {
			cls.Ensure()
			if cls.Missing {
				return true
			}
			for _, cl := range c.memberCallees(c.accessible(cls, c.javaMethods(cls, name)), t) {
				if fits(cl, cl.recv) {
					return true
				}
			}
		}
	}
	for _, cl := range c.extCalleesFor(name, t, probe) {
		if cl.f.Operator && c.recvTakes(t, cl.f.Recv) && fits(cl, c.extRecvSubst(t, cl)) {
			return true
		}
	}
	return false
}

// clOpFits reports whether collection literal lit fits the parameter of
// a function name, a member or an operator extension, that takes one
// argument on a receiver of type t, or whether that can't be told, as
// for a parameter that mentions the function's own type parameters.
func (c *Checker) clOpFits(t types.Type, name string, lit *syntax.Call) bool {
	t = t.Flex()
	fits := func(cl callee, s types.Subst) bool {
		if len(cl.f.Params) != 1 {
			return false
		}
		p := substRet(s, cl.f.Params[0].Type)
		for _, tp := range append(slices.Clip(cl.tparams), cl.f.TypeParams...) {
			if mentionsParam(p, tp) {
				return true
			}
		}
		return c.clFits(lit, p)
	}
	if cls := c.classOf(t); cls != nil {
		cls.Ensure()
		if cls.Missing {
			return true
		}
		for _, cl := range c.memberCallees(c.accessible(cls, c.javaMethods(cls, name)), t) {
			if fits(cl, cl.recv) {
				return true
			}
		}
	}
	probe := &syntax.Call{Args: []syntax.Expr{lit}}
	for _, cl := range c.extCalleesFor(name, t, probe) {
		if cl.f.Operator && c.recvTakes(t, cl.f.Recv) && fits(cl, c.extRecvSubst(t, cl)) {
			return true
		}
	}
	return false
}
