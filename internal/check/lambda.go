package check

import (
	"cmp"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Lambdas and function types.
//
// A lambda is checked against an expected function type when there is
// one: it gives the parameter types (and the implicit `it`) and the
// result type. A lambda passed to a generic function is checked only
// after the call's other arguments, once the type variables in its
// parameter types are fixed; its result then constrains the rest.
//
// A lambda passed to a Java method can implement a Java interface with a
// single abstract method (SAM conversion), such as Runnable or
// Comparator. It is then checked against that method's signature.

// lambdaWant is what a lambda is checked against.
type lambdaWant struct {
	params     []types.Type // expected parameter types, if known
	known      bool         // the expected type is a function type
	recv       bool         // with a receiver, the first of params after the contexts
	ctx        int          // the number of context parameters, the first of params
	suspend    bool         // the expected type is a suspend function type
	composable bool         // the expected type is a composable function type
	ret        types.Type   // expected result type, or noWant
	check      bool         // the body must have type ret; otherwise ret is only a hint
	// varRet is set when ret is a call's type variable, fixed already:
	// R of run<Any> { ... }. As K2 constrains the variable with a bare
	// return's Unit, rather than check it, one is fine then.
	varRet bool
	// boundRet is set when ret is the result of the function-typed upper
	// bound of the call's type variable the lambda is passed for: T of
	// id { ... } for an expected () -> Set<*>. As K2's lambda has a result
	// variable of its own then, which its results constrain together, a
	// value that can't be inferred against ret alone is inferred with the
	// other results: [] of id(l@{ if (b) return@l []; [1] }) is a Set<Int>.
	boundRet bool
	recover  bool // checking after an error: unknown parameters are not reported
	// noFunc is set when the expected type is a class type, without the
	// call's variables, that isn't a function type, foo1 { x -> } for a
	// class or an interface that isn't a fun interface: as K2, the
	// parameters it can't infer are of an error type whose members it
	// reports, x > 1 (samConversions/kotlinSam.kt).
	noFunc bool
	prop   bool // a callable reference must name a property: see kpropRef
	prop1  bool // with prop: the expected type is a KProperty1, which has a receiver
	kprop  bool // a callable reference to a property may be a KProperty object
	sam    bool // the lambda is converted to a fun interface or a Java interface
	// samClass is that interface, where it is known.
	samClass *types.ClassSym
	noThis   bool // a callable reference ::p isn't this::p, which didn't check
	// builtinLHS is how a callable reference String?::m is read: see
	// builtinCompanionRef.
	builtinLHS builtinLHS
	// stars are the parameters whose type is a star projection, which
	// any declared type takes, as the captured type's Nothing below it.
	stars []bool
	// retSys and retHint are, for a callable reference whose expected
	// result still has the call's variables, the call's system and that
	// result: the reference's overloads are chosen by it (see
	// byRefResult).
	retSys  *system
	retHint types.Type
}

// lambdaResult collects the values a lambda's labeled returns give.
type lambdaResult struct {
	label string
	want  types.Type // noWant if unknown
	check bool       // the values must have type want
	// varRet: a bare return is fine if Unit is a want (see lambdaWant).
	varRet bool
	// boundRet: want is only the bound of a result variable (see
	// lambdaWant).
	boundRet bool
	types    []types.Type
	vals     []syntax.Expr // the values of types, nil for a bare return's Unit
	// checked are the types of the values returned that are checked
	// against want, which types doesn't hold.
	checked []types.Type
	bare    bool // a return@label without a value: the result is Unit
	// postponed are the values whose type arguments only the lambda's
	// result can give: return@flatMap emptyList(), with the state where
	// they are.
	postponed []postponedRet
	// tail is the last expression of a lambda that returns Unit, checked
	// for stubInference, and tailType its type: see stubTail.
	tail     syntax.Expr
	tailType types.Type
	// nothingTail is the return@label that the when the lambda ends with,
	// with only an else branch, ends with. As K2 resolves it (KT-58232),
	// the when's type, Nothing, is one of the lambda's results too, which
	// fixes the lambda's result variable before the return's value is
	// inferred: a builder call there can't infer its variables, which are
	// Nothing, and its lambda is checked with them (see returnValue).
	nothingTail *syntax.Jump
	// csrTail is the simple name the lambda ends with, when its result
	// isn't known: as K2 resolves it against the lambda's result
	// variable, whose lower bounds the values returned before it give,
	// it resolves by their classes, as a branch's by the branches before
	// it (see csrBranchValue): Y of myRun { if (b) return@myRun E.X; Y }.
	csrTail *syntax.Ident
}

type postponedRet struct {
	x  syntax.Expr
	at state
}

// useArity records that the file uses function types with n parameters,
// whose interface kc writes without the standard library.
func (c *Checker) useArity(n int) {
	if n <= types.MaxArity {
		c.file.Arities |= 1 << n
	}
}

// arityOK reports whether function types with n parameters can be
// compiled, reporting at p if not: those with more than MaxArity are
// the standard library's FunctionN.
func (c *Checker) arityOK(p syntax.Pos, n int, what string) bool {
	switch {
	case n > types.MaxVarArity:
		c.errorf(p, "FUNCTION_TYPE_OF_TOO_LARGE_ARITY", "%s with more than %d parameters are prohibited", what, types.MaxVarArity)
	case n > types.MaxArity && c.u.ext.funcs == types.KcFunctions:
		c.errorf(p, "", "%s with more than %d parameters need the Kotlin standard library", what, types.MaxArity)
	default:
		return true
	}
	return false
}

// funcParts returns the parameter and result types of a function type:
// the types a lambda of that type takes. Through a projection, a
// parameter is Kotlin's captured type, which reads as its bound: a lambda
// passed to a CompletableFuture<*>'s handle takes an Any?.
func funcParts(t types.Type) ([]types.Type, types.Type, bool) {
	if t.P {
		t = t.Flex()
	}
	if !t.IsFunc() {
		return nil, types.Type{}, false
	}
	n := t.A.Len() - 1
	ps := make([]types.Type, n)
	for i := range n {
		switch a := t.A.Get(i); a.V {
		case types.Star:
			ps[i] = types.AnyType.Nullable()
		default:
			ps[i] = a.T
		}
	}
	// A result that is an in projection, Function0<in Int>, can only be
	// written (CONFLICTING_PROJECTION): as K2, a lambda still returns
	// its type.
	ret := t.A.Get(n).T
	if t.A.Get(n).V == types.Star {
		ret = types.AnyType.Nullable()
	}
	return ps, ret, true
}

// starParams returns which of the inputs of function type t, its
// contexts, receiver and parameters, are star projections.
func starParams(t types.Type) []bool {
	t = t.Flex()
	if !t.IsFunc() {
		return nil
	}
	var stars []bool
	for i := range t.A.Len() - 1 {
		stars = append(stars, t.A.Get(i).V == types.Star)
	}
	return stars
}

// lambda checks a lambda whose expected type, if any, has no variables
// but stubInference's: as in Kotlin, a builder's p = { f(it) } for a
// (T) -> Unit p gives T f's parameter type.
func (c *Checker) lambda(x *syntax.Lambda, want types.Type) types.Type {
	if x.Ref != nil && (c.annotArgs > 0 || c.annotDefault) && c.clAnnotationResolution() && annotationType(want, false) {
		// ::f, an element of an annotation's literal resolved by its
		// expected type, which is no function type: as K2, no function
		// of the name takes it.
		c.errorf(x.Ref.NameP, "INAPPLICABLE_CANDIDATE", "inapplicable candidate: %s for an element of type %s", refString(x.Ref), want)
		return types.InvalidType
	}
	if wantsKProp(x, want) {
		return c.kpropRef(x, want)
	}
	if w := want.Flex().NonNull(); x.Ref != nil && c.annotArgs == 0 && !c.annotDefault && (w.K >= types.Bool && w.K <= types.String || w.K == types.Class && w.C.Final && !w.C.Func && !w.HasVars()) {
		// A primitive, a String or a final class's value is no
		// function: ::f can't be one, of a generic f too, which then
		// isn't inferred (see refTarget). Not in an annotation, whose
		// element's reference K2 infers first.
		saved := c.refNoFunc
		c.refNoFunc = x
		defer func() { c.refNoFunc = saved }()
	}
	proper := !want.HasVars() || c.onlyStubs(want)
	delete(c.composableRefs, x) // as an earlier check, against another type, found
	if _, _, ok := funcParts(want); ok && x.Ref != nil && proper && !isComposableFunc(want) {
		if c.composableRefs == nil {
			c.composableRefs = map[*syntax.Lambda]int{}
		}
		c.composableRefs[x] = refPlain
	}
	if x.Ref != nil && proper {
		if k, ok := c.kfunWant(want); ok {
			return c.kfunRef(x, want, k)
		}
		if kcallable(want) {
			// The reference's own KFunctionN is below it:
			// mockkStatic(Ext::build).
			want = noWant
		}
	}
	if x.Ref == nil && !x.Anon && proper && samInterface(want.Flex().NonNull()) {
		// As kotlinc (ResolveTopLevelLambdasAsSyntheticCallArgument),
		// a lambda converts to the fun interface or Java interface it is
		// expected to be anywhere, not only as an argument: val f: MyFun
		// = { it.length }, or return { ... } from a fun f(): Runnable.
		m, ft := c.samTarget(want.Flex())
		if m != nil && m.Composable {
			// An object, as of one passed as an argument (see
			// argValue): val l: Labeler = { ... }.
			return c.composableSAMLambda(x, m, ft, want.Flex().NonNull())
		}
		if m != nil {
			ps, r, _ := funcParts(ft)
			if _, r, ok := c.checkLambda(x, lambdaWant{params: ps, known: true, recv: ft.E, ctx: ft.Contexts(), suspend: m.Suspend, ret: r, check: true, sam: true, samClass: want.Flex().C}); ok {
				p := want.Flex().NonNull()
				x.SAM, x.Ret, x.T = m, r, p
				return p
			}
			return types.InvalidType
		}
	}
	w := lambdaWant{ret: noWant, kprop: c.u.ext.kotlin}
	if ps, r, ok := funcParts(want); ok && proper {
		w = lambdaWant{params: ps, known: true, recv: want.Flex().E, ctx: want.Flex().Contexts(), suspend: isSuspendFunc(want), composable: isComposableFunc(want), ret: r, check: true, stars: starParams(want)}
		w.boundRet = c.boundTail == x
	} else if r, ok := functionResult(want); ok && proper && x.Ref == nil {
		// kotlin.Function<R> gives a lambda its result type alone, as
		// in K2: val f: Function<Int> = { "" } is a RETURN_TYPE_MISMATCH.
		w.ret, w.check = r, true
	} else if nw := want.Flex().NonNull(); nw.K == types.Class && !nw.IsFunc() && !want.HasVars() && x.Ref == nil {
		w.noFunc = true
	}
	wantRet := noWant // the result type expected, which an anonymous function may declare otherwise
	if w.check {
		wantRet = w.ret
	}
	if x.Anon && !c.anonWant(x, &w) {
		c.ownAnonBody(x)
		return types.InvalidType
	}
	if c.varTailAnons[x] {
		// See markVarTailAnon.
		if ps, r, ok := c.checkLambda(x, w); ok {
			var b strings.Builder
			for i, p := range ps {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(p.String())
			}
			c.errorf(x.P, "RETURN_TYPE_MISMATCH", "return type mismatch: expected '(%s) -> ??? (Unknown lambda return type)', actual '%s'", b.String(), c.lambdaType(x, ps, r))
		}
		return types.InvalidType
	}
	n := len(c.errs)
	ps, r, ok := c.checkLambda(x, w)
	if !ok {
		if x.Ref != nil && proper && !w.known {
			c.ambiguousRefWant(x, want, n)
		}
		return types.InvalidType // already reported
	}
	if x.KProp != nil {
		return c.kpropType(x, ps, r)
	}
	t := c.lambdaType(x, ps, r)
	if x.Ref != nil && c.composableRefs[x] == refComposable && t.K == types.Class && len(ps) <= types.MaxArity {
		// A composable's, where a function type that isn't composable
		// is expected: a KComposableFunctionN, which the caller reports
		// the mismatch of, as kotlinc does.
		if k := c.u.ext.kfunction(len(ps), kfunComposable); k != nil && !k.Missing {
			k.Ensure()
			return types.GenericType(k, t.A.List)
		}
	}
	if x.Anon && x.AnonRet != nil && wantRet.K != types.Invalid && len(c.errs) == n && c.lambdaMismatch(x) != "ARGUMENT_TYPE_MISMATCH" &&
		!c.subtype(r, wantRet) && c.subtype(c.lambdaType(x, ps, wantRet), want) {
		// An anonymous function that declares a result type other than
		// the one expected of it, but fits it otherwise, is a mismatch
		// of what it returns, as K2 reports it outside an argument: val
		// f: () -> Int = fun(): String = "1".
		for _, v := range anonReturns(x) {
			c.errorf(v.Pos(), "RETURN_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", r, wantRet)
		}
		if len(c.errs) > n {
			return types.InvalidType
		}
	}
	if x.Anon && isSuspendFunc(want) && proper {
		// Of its own function type, which isn't suspend: see anonWant.
		c.assignable(t, want, x.P, c.lambdaMismatch(x))
		return types.InvalidType
	}
	if x.Ref != nil && c.u.ext.kotlin && (want.K == types.Invalid || want.NonNull().K == types.Any || proper && x.Composable && c.composableSAMWant(want)) && t.K == types.Class && len(ps) <= types.MaxArity {
		// Without an expected function type, a reference to a function
		// is a KFunctionN, a kotlin.reflect object, as with kotlinc:
		// ::f as T, or val r = ::f. A suspend function's is a
		// KSuspendFunctionN, and a composable function's a
		// KComposableFunctionN, which its object implements the
		// composable function type of (see Lambda.ComposableRef). So is
		// a composable's expected to be a fun interface whose method is
		// composable, which it converts to only as an argument (see
		// argValue): as kotlinc, val l: Labeler = ::Label is a mismatch.
		call := kfunCall(x)
		if call == nil {
			call = builtinKFunCall(x)
		}
		if call != nil {
			name := "kotlin/reflect/KFunction"
			if call.Sym != nil && call.Sym.Suspend {
				name = "kotlin/reflect/KSuspendFunction"
			}
			k := c.u.ext.class(name + strconv.Itoa(len(ps)))
			if x.Composable && call.Sym != nil && call.Sym.Composable && hasJVMOwner(call) {
				k = c.u.ext.kfunction(len(ps), kfunComposable)
				k.Ensure()
			}
			if k != nil && !k.Missing {
				c.setKFun(x, call)
				return types.GenericType(k, t.A.List)
			}
		}
	}
	c.funRef(x, t, len(ps))
	return t
}

// ambiguousRefWant names the ambiguity of reference x, which names several
// functions, reported since n, NONE_APPLICABLE where the type expected of
// it is one that no function's reference is, as K2 does: takeS(::over)
// for a String.
func (c *Checker) ambiguousRefWant(x *syntax.Lambda, want types.Type, n int) {
	k := c.u.ext.class("kotlin/reflect/KFunction0")
	if want.K == types.Invalid || want.IsParam() || want.HasVars() || k == nil || k.Missing || c.subtype(types.GenericType(k, []types.Arg{{V: types.Out, T: types.NothingType}}), want) {
		return
	}
	for _, e := range c.errs[n:] {
		if e.Name == "OVERLOAD_RESOLUTION_AMBIGUITY" && e.Pos == x.P {
			e.Name = "NONE_APPLICABLE"
			e.Msg = fmt.Sprintf("none of the functions %s names is a %s", refString(x.Ref), want)
		}
	}
}

// anonReturns returns the values anonymous function x returns: its
// expression body, or the values of the returns from it in its block
// body, which the parser labeled with its label (see LabelReturns).
func anonReturns(x *syntax.Lambda) []syntax.Expr {
	if x.AnonExpr {
		if e := tailExpr(x.Body); e != nil {
			return []syntax.Expr{e}
		}
		return nil
	}
	var vs []syntax.Expr
	syntax.Inspect(x.Body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.LocalFun, *syntax.LocalClass:
			return false
		case *syntax.Lambda:
			return !n.Anon
		case *syntax.Jump:
			if n.Kind == syntax.RETURN && n.Label == x.Label && n.X != nil {
				vs = append(vs, n.X)
			}
		}
		return true
	})
	return vs
}

// functionResult returns R of t, a kotlin.Function<R> whose argument
// isn't projected.
func functionResult(t types.Type) (types.Type, bool) {
	t = t.Flex().NonNull()
	if t.K != types.Class || t.C == nil || t.C.Name != "kotlin/Function" || t.A.Len() != 1 {
		return types.Type{}, false
	}
	a := t.A.Get(0)
	if a.V != types.Inv || a.T.K == types.Invalid {
		return types.Type{}, false
	}
	return a.T, true
}

// funRef makes reference x, of function type t with n parameters, a
// FunctionReference too, as kotlinc's, which equals the references to the
// same function, as an AdaptedFunctionReference if it is adapted, or, of
// a property, the KProperty that it is without an expected function type.
//
// A reference of a composable function type is one if it is to a
// composable function: see syntax.Lambda.ComposableRef.
func (c *Checker) funRef(x *syntax.Lambda, t types.Type, n int) {
	if x.Ref != nil && x.KFun == nil && c.u.ext.kotlin && !x.Inline && x.SAM == nil && t.K == types.Class && n <= types.MaxArity {
		if call := refCall(x); call != nil && (call.Sym != nil && call.Sym.Composable) == x.Composable {
			c.setKFun(x, call)
			x.KFunAdapted, x.KFunFlags = refAdaptation(x, call)
		} else if x.Ref.Prop != nil && !x.Suspend && !x.Composable {
			x.KProp = x.Ref.Prop
		}
	}
	if x.Ref != nil && x.Composable && x.KFun == nil && !x.Inline {
		c.unsupported(x.P, "compose", "references of composable function types to anything but composable functions are not supported")
	}
}

// samRef makes reference l, converted to a Kotlin fun interface, a
// FunctionReference too, which its object wraps, as kotlinc's: two
// objects of the interface that refer to the same function are equal. A
// Java interface's is a lambda. A suspend method's keeps the class of a
// suspend lambda converted to the interface, whose method may be a state
// machine.
func (c *Checker) samRef(l *syntax.Lambda) {
	// The interface it is converted to, which may inherit the method: a
	// fun interface Text : suspend () -> String has Function1's invoke.
	iface := l.SAM.Owner
	if t := l.T.NonNull(); t.K == types.Class && t.C.IsSubclassOf(iface) {
		iface = t.C
	}
	if l.Ref == nil || l.KFun != nil || !iface.Fun || !c.u.ext.kotlin || l.Inline || l.Composable {
		return
	}
	if call := refCall(l); call != nil {
		if l.SAM.Suspend {
			l.KFun = call // which keeps its Class
			l.Ref.Lib = c.refLib(l, call)
		} else {
			c.setKFun(l, call)
		}
		l.KFunAdapted, l.KFunFlags = refAdaptation(l, call)
	}
}

// hasJVMOwner reports whether the function that call calls has a class
// for a FunctionReference to name: not an intrinsic as typeOf.
func hasJVMOwner(call *syntax.Call) bool {
	f := call.Sym
	switch f.Builtin {
	case types.ArrayGet, types.ArraySet, types.ArrayClone:
		return true // the array's
	}
	if f.Lib != nil {
		return true
	}
	_, local := f.Decl.(*syntax.LocalFun)
	return f.Builtin == 0 && (call.Ctor != nil || f.Owner != nil || f.Facade != "" || local)
}

// refAdaptation reports whether reference x, which makes call, is
// adapted to its function type, and its flags: see Lambda.KFunAdapted.
func refAdaptation(x *syntax.Lambda, call *syntax.Call) (bool, int32) {
	f := call.Sym
	var flags int32
	adapted := false
	ret := call.Type()
	if f == nil {
		f = &types.FunSym{Ret: ret} // a built-in member
	} else if f.Ret.K != types.Invalid {
		ret = f.Ret // an assertion's Sym has none
	}
	if i := slices.IndexFunc(f.Params, func(p *types.VarSym) bool { return p.Vararg }); i >= 0 {
		if !slices.ContainsFunc(call.Args, isSpread) {
			flags |= 2
		} else if len(call.Args) < len(f.Params) {
			adapted = true // defaults after the vararg
		}
	} else if len(call.Args) < len(f.Params) {
		adapted = true // defaults
	}
	if x.Suspend && !f.Suspend {
		flags |= 4 // converted to a suspend function type
	}
	if x.Ret.K == types.Unit && (ret.K != types.Unit || call.Ctor != nil) {
		flags |= 8 // the result, a constructor's object too, ignored
	}
	return adapted || flags != 0, flags
}

// lambdaType returns the function type of a lambda.
func (c *Checker) lambdaType(x *syntax.Lambda, ps []types.Type, r types.Type) types.Type {
	x.Ret = r
	c.checkNotAllowedBare(x, r)
	if n := len(ps); x.Suspend && n+1 > types.MaxVarArity {
		c.errorf(x.P, "FUNCTION_TYPE_OF_TOO_LARGE_ARITY", "suspend lambdas with more than %d parameters are prohibited", types.MaxVarArity-1)
		return types.InvalidType
	} else if x.Suspend && x.Ref != nil && n >= types.MaxArity {
		// Its KSuspendFunctionN, whose invoke takes a continuation too,
		// is a FunctionN its object doesn't implement, as kotlinc's,
		// whose call throws AbstractMethodError.
		c.warnf(x.P, "K_SUSPEND_FUNCTION_TYPE_OF_DANGEROUSLY_LARGE_ARITY", "The arity of 'kotlin.reflect.KSuspendFunction%d' is too large, which can lead to runtime crashes. The safest maximum value is %d. See KT-81936 for more details.", n, types.MaxArity-1)
	}
	if !c.arityOK(x.P, len(ps), "lambdas") {
		return types.InvalidType
	}
	var t types.Type
	switch {
	case x.Suspend:
		t = c.u.ext.funcs.SuspendType(ps, r)
	case x.Composable && len(ps) > composableLambdaArity:
		// As kotlinc's plugin, which fails to compile them.
		c.unsupported(x.P, "compose", "composable lambdas with more than %d parameters are not supported", composableLambdaArity)
		return types.InvalidType
	case x.Composable:
		t = c.u.ext.funcs.ComposableType(ps, r)
		c.composeLambda(x)
		if x.Marked && x.Inline && (r.K != types.Unit || r.N) {
			// kotlinc's plugin leaves the groups of the lambda's
			// replace group unbalanced.
			c.unsupported(x.P, "compose", "a return from the lambda of an inline composable to an inlined composable lambda that returns a value is not supported: kotlinc's Compose plugin leaves its groups unbalanced")
		}
	default:
		c.useArity(len(ps))
		t = c.u.ext.funcs.Type(ps, r)
	}
	if x.Recv != nil {
		t = t.WithReceiver()
	}
	if len(x.Ctx) > 0 {
		t = t.WithContexts(len(x.Ctx))
	}
	return t
}

// isSuspendFunc reports whether t is a suspend function type, possibly
// nullable or a platform type.
func isSuspendFunc(t types.Type) bool { return t.Flex().IsSuspendFunc() }

// isComposableFunc reports whether t is a composable function type,
// possibly nullable or a platform type.
func isComposableFunc(t types.Type) bool { return t.Flex().IsComposableFunc() }

func paramsString(ps []types.Type) string {
	switch len(ps) {
	case 0:
		return "no parameters"
	case 1:
		return "1 parameter of type " + ps[0].String()
	}
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = p.String()
	}
	return strconv.Itoa(len(ps)) + " parameters of types " + strings.Join(names, ", ")
}

// checkLambda declares a lambda's parameters and checks its body. It
// returns the parameter types and the result type, and false if the
// parameters don't match the expected ones.
// pclaTree lists the expressions of n with their types, for $KC_PCLA_DEBUG.
func pclaTree(what string, n any) {
	if !pclaDebug {
		return
	}
	pclaLogf("PCLA tree %s:\n", what)
	syntax.Inspect(n, func(n any) bool {
		if x, ok := n.(syntax.Expr); ok && x != nil {
			extra := ""
			if id, ok := x.(*syntax.Ident); ok && id.Sym != nil {
				extra = fmt.Sprintf(" %s: %v", id.Name, id.Sym.Type)
			}
			pclaLogf("  %v %T %v%s\n", x.Pos(), x, x.Type(), extra)
		}
		return true
	})
}

func (c *Checker) checkLambda(x *syntax.Lambda, w lambdaWant) ([]types.Type, types.Type, bool) {
	if c.file.Annotated != nil {
		// A lambda argument is checked here, not by expr, which checks
		// the annotations of the others: list.map @A { }.
		c.annotatedExpr(x)
	}
	if x.Ref != nil {
		ps, rt, ok := c.checkRef(x, w)
		if ok {
			c.syntheticPropRef(x)
		}
		return ps, rt, ok
	}
	if c.subAtoms[x] {
		delete(c.subAtoms, x)
		c.errorf(x.P, "CANNOT_INFER_IT_PARAMETER_TYPE", "cannot infer type for implicit value parameter 'it'. Specify it explicitly.")
		return nil, types.InvalidType, false
	}
	return c.checkLambda1(x, w)
}

func (c *Checker) checkLambda1(x *syntax.Lambda, w lambdaWant) ([]types.Type, types.Type, bool) {
	var syms []*types.VarSym
	errs0 := len(c.errs)
	// A receiver checked before keeps its local, which the this the check
	// wrote for its members' calls refers to: see stubInference.
	recv := x.Recv
	x.It, x.Recv = nil, nil
	x.Suspend = w.suspend || x.SuspendMod
	if x.Suspend && c.file.Annotated != nil {
		if as, ok := c.file.Annotated[x]; ok {
			c.synchronizedLambda(x, as)
		}
	}
	x.Composable = c.u.compose && (w.composable || x.Annotated)
	if w.composable && !c.u.compose {
		c.unsupported(x.P, "compose", "composable lambdas need -compose")
	}
	if !w.known && !w.recover && !x.Arrow && !x.Anon && !c.itResults[x] && !c.argLambda(x) {
		if l := resultLambda(x); l != nil && c.needsParams(l) {
			// { { it } }, of no expected type, whose result is a lambda
			// that needs parameters: K2 can't infer the implicit it it
			// expects of the outer one, and the inner one's are a
			// call's (inference/underscoredTypeInForbiddenPositions.kt).
			c.errorf(x.P, "CANNOT_INFER_IT_PARAMETER_TYPE", "cannot infer type for implicit value parameter 'it'. Specify it explicitly.")
			if c.itResults == nil {
				c.itResults = map[*syntax.Lambda]bool{}
			}
			for ; l != nil; l = resultLambda(l) {
				c.itResults[l] = true
			}
		}
	}
	ok := true
	if anonParamRecv(x, w) {
		// Its receiver is the expected first parameter, past its own
		// context parameters, if it declares any.
		w.recv, w.ctx = true, len(x.AnonCtx)
	}
	params := w.params
	// Context parameters checked before keep their locals too.
	ctx := x.Ctx
	x.Ctx = nil
	reported := false
	leading := c.leadingContexts(x, w)
	if w.ctx > 0 && len(params) >= w.ctx && !leading {
		for i, t := range params[:w.ctx] {
			s := &types.VarSym{Name: "$context" + strconv.Itoa(i), Type: t, Kind: types.Param}
			if reservedContext(t) && !reported {
				if i < len(x.AnonCtx) && x.AnonCtx[i].Type != nil {
					c.reservedContextError(x.AnonCtx[i].P)
				} else {
					c.reservedContextError(x.P)
				}
				reported = true
			}
			if i < len(x.AnonCtx) {
				// An anonymous function's, which it names.
				p := x.AnonCtx[i]
				if p.Name != "_" {
					s.Name = p.Name
				}
				s.Decl = p
				if p.Type == nil {
					// A lambda the checker made, which only names them.
				} else if pt := c.resolveType(p.Type); !c.subtype(t, pt) {
					// The function's mismatch, as K2 has it, not a
					// parameter's.
					c.errorf(x.P, c.lambdaMismatch(x), "type mismatch: the anonymous function's context parameter of type %s isn't the expected %s", pt, t)
					ok = false
				}
			}
			if i < len(ctx) {
				*ctx[i], s = *s, ctx[i]
			}
			if i < len(x.AnonCtx) {
				x.AnonCtx[i].Sym = s
			}
			x.Ctx = append(x.Ctx, s)
		}
		if w.known && !x.Anon && ok && slices.ContainsFunc(params[:w.ctx], isPlaceholder) {
			// context(_) () -> Unit, whose placeholder K2 keeps as an
			// error type: a call's lambda can't infer its implicit
			// parameter, and an initializer's reports the error type.
			if c.initExpr == syntax.Expr(x) {
				c.errorf(x.P, "UNRESOLVED_REFERENCE", "unresolved reference: _")
			} else {
				c.errorf(x.P, "CANNOT_INFER_IT_PARAMETER_TYPE", "cannot infer type for lambda parameter. Specify it explicitly.")
			}
		}
		params = params[w.ctx:]
	}
	if w.recv && len(params) > 0 && !leading && !anonRecvParam(x, w) && !(c.recvParamLambdas[x] && len(x.Params) == len(params)) {
		// The receiver is the first parameter, and this in the body:
		// without a label, kotlinc names it <this>.
		name := "<this>"
		if x.Label != "" {
			name = "$this$" + x.Label
		}
		x.Recv = &types.VarSym{Name: name, Type: params[0], Kind: types.Param}
		if isPlaceholder(params[0]) && w.known && !w.recover && !x.Anon && len(x.Params) == 0 {
			// foo<unresolved.() -> Float> { ... }: K2 can't infer the
			// receiver's type, which it reports as the implicit
			// parameter's (kt49438.kt).
			c.errorf(x.P, "CANNOT_INFER_IT_PARAMETER_TYPE", "cannot infer type for implicit value parameter 'it'. Specify it explicitly.")
		}
		if x.Anon && x.AnonRecv != nil && w.known {
			// fun String.() {} for an Int.() -> Unit: as a parameter's
			// type, the receiver's may be a supertype of the expected one.
			if rt := c.resolveType(x.AnonRecv); rt.K != types.Invalid && params[0].K != types.Invalid && !c.subtype(params[0], rt) {
				c.errorf(x.AnonRecv.P, c.lambdaMismatch(x), "expected receiver of type %s", params[0])
				x.Recv.Type = rt // the body's this is still the declared one
				ok = false
			}
		}
		if recv != nil && recv.Name == name {
			*recv, x.Recv = *x.Recv, recv
		}
		params = params[1:]
	}
	c.destructureParams(x)
	shape := false // a mismatch of the whole function type (see lambdaMismatch)
	star := func(i int) bool {
		i += len(w.params) - len(params) // after the contexts and receiver
		return i < len(w.stars) && w.stars[i]
	}
	switch {
	case x.Arrow:
		count := !w.known || len(x.Params) == len(params)
		if !count {
			if !x.NoArrow {
				c.errorf(x.P, c.lambdaMismatch(x), "expected %s, but %d were declared", paramsString(params), len(x.Params))
			}
			ok, shape = false, true
		}
		for i, p := range x.Params {
			t := types.InvalidType
			switch {
			case p.Type != nil:
				t = c.resolveType(p.Type)
				if x.Anon && slices.ContainsFunc(p.Mods, func(m syntax.Mod) bool { return m.Name == "vararg" }) {
					// Ignored (USELESS_VARARG_ON_PARAMETER), but its type is
					// checked as a function's vararg's.
					c.valueVararg(p.P, t)
				}
				if count && w.known && i < len(params) && !(star(i) && !x.Anon) && !c.subtype(params[i], t) {
					if call, ok := c.noInferLambdas[x]; ok {
						// As K2, a mismatch of a @NoInfer type is the
						// call's (see noInferMismatch).
						c.errorf(call, "TYPE_MISMATCH", "expected parameter of type %s", params[i])
					} else if c.initExpr == syntax.Expr(x) || c.valueExpr == syntax.Expr(x) || params[i].K == types.Nothing || c.subtype(t, params[i]) {
						// As K2, an initializer's, a result's or an
						// assigned value's, or one whose declared type
						// is narrower than the expected one, is a
						// mismatch of the whole function type:
						// foo(fun(t: Sub) = s) for a (Trait) -> Trait.
						c.errorf(x.P, c.lambdaMismatch(x), "expected parameter of type %s", params[i])
						shape = true
					} else {
						c.errorf(p.P, "EXPECTED_PARAMETER_TYPE_MISMATCH", "expected parameter of type %s", params[i])
					}
					ok = false
				}
			case w.known && i < len(params) && !isPlaceholder(params[i]):
				t = params[i]
				if t == cyclicParamType && !w.recover && ok && len(c.errs) == errs0 {
					c.errorf(p.P, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer a type for this parameter. Please specify it explicitly.")
				}
			case w.known && i < len(params) && params[i] == declUnresolvedParam:
				// bar { a -> } for a bar(f: (A) -> Unit) whose A is
				// unresolved: K2's parameter has the declared error type,
				// whose error it reports there.
				t = params[i]
				if !w.recover {
					c.errorf(p.P, "UNRESOLVED_REFERENCE", "unresolved reference: the type of parameter '%s'", p.Name)
				}
			case !w.recover && (ok || !count && i >= len(params)):
				// Also one past those expected: x and y of foo { x, y -> }
				// for a () -> String, as kotlinc reports both, and past
				// those after a receiver and contexts, which a lambda
				// declares as its first parameters only where it may
				// (see markRecvParam): x of takeLambda1 { x -> "x" } for a
				// String.() -> String.
				name := c.untypedParamName(x, w.known)
				if name == "CANNOT_INFER_VALUE_PARAMETER_TYPE" && p.Names != nil {
					// { (c, d) -> }: K2's destructured parameter has no
					// name of its own, which it reports as an implicit it.
					name = "CANNOT_INFER_IT_PARAMETER_TYPE"
				}
				msg := "cannot infer a type for this parameter. Please specify it explicitly."
				if name == "CANNOT_INFER_IT_PARAMETER_TYPE" {
					msg = "cannot infer type for implicit value parameter 'it'. Specify it explicitly."
				}
				c.errorf(p.P, name, "%s", msg)
				pclaResult := name == "VALUE_PARAMETER_WITHOUT_EXPLICIT_TYPE" && c.pclaRun() != nil && c.initExpr != syntax.Expr(x) && resultRootsAt(x, p.Name)
				if pclaResult && !c.hasErrorAt(x.P, "cannot infer type for lambda parameter") {
					c.errorf(x.P, "CANNOT_INFER_IT_PARAMETER_TYPE", "cannot infer type for lambda parameter. Specify it explicitly.")
				}
				pclaResult = pclaResult && c.returnedLambda == x
				// Its members are unresolved, as in K2: y.length of
				// foo { x, y -> y.length } for an (Int) -> Int, and arg.length
				// of return@build { arg -> arg.length } in a builder's
				// lambda, which K2 completes as it returns it. Not where
				// the expected type is still unknown otherwise, which K2
				// may yet infer from elsewhere.
				if w.known && i < len(params) && isPlaceholder(params[i]) {
					// A placeholder, of (unresolved) -> Float, as the
					// implicit it's: its members are unresolved.
					t = params[i]
				} else if w.known || pclaResult || w.noFunc && name == "CANNOT_INFER_VALUE_PARAMETER_TYPE" || c.untypedBranch == x || c.unresolvedLambda == x {
					t = errorNotNull
				}
			}
			p.Sym = &types.VarSym{Name: p.Name, Type: t, Kind: types.Param, Decl: p}
			syms = append(syms, p.Sym)
		}
	case w.recover:
		// The lambda of a call without a candidate, unresolved or none
		// of whose candidates take it, has no expected type, and so, as
		// in K2, no implicit parameter: it in l.unresolved { it } is
		// unresolved.
	case w.known && len(params) == 1:
		x.It = &types.VarSym{Name: "it", Type: params[0], Kind: types.Param}
		if params[0] == cyclicParamType && ok && len(c.errs) == errs0 {
			c.errorf(x.P, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer a type for this parameter. Please specify it explicitly.")
		} else if isPlaceholder(params[0]) && ok {
			// An expected parameter type of an error type, a placeholder
			// as foo<Int, (_) -> Unit> { { it } }, which K2 keeps in the
			// function type: it can't infer it's.
			c.errorf(x.P, "CANNOT_INFER_VALUE_PARAMETER_TYPE", "cannot infer type for value parameter 'it'. Specify it explicitly.")
		}
	case w.known && len(params) > 1:
		// As in K2, the lambda has no implicit parameter: it in its body
		// is unresolved.
		c.errorf(x.P, c.lambdaMismatch(x), "expected %s, but 0 were declared", paramsString(params))
		ok, shape = false, true
	}
	if w.known && !x.Anon && ok && len(c.errs) == errs0 && isPlaceholder(w.ret) && c.initExpr != syntax.Expr(x) {
		// (Int) -> _, whose placeholder K2 keeps as the result's error
		// type: a call's lambda reports it, an initializer's doesn't.
		c.errorf(x.P, "UNRESOLVED_REFERENCE", "unresolved reference: _")
	}
	if shape && !x.Anon && c.lambdaMismatch(x) != "ARGUMENT_TYPE_MISMATCH" {
		// A lambda that doesn't fit the function type expected of it
		// isn't checked against its result type, as in K2: val f: () ->
		// Int = { it: Any -> "" } is only an INITIALIZER_TYPE_MISMATCH.
		// An argument's is, as a call's lambdas are analyzed with their
		// parameter's result type: foo { x, y -> 42 } for an (Int) ->
		// String is a RETURN_TYPE_MISMATCH of 42 too.
		w.ret, w.check = noWant, false
	}
	if x.It != nil {
		syms = append(syms, x.It)
	}
	if fs := c.frozenStubs[x]; len(fs) > 0 {
		for _, v := range syms {
			if t := v.Type; t.K == types.TypeVar && !t.N && slices.Contains(fs, t.Param()) {
				if c.frozenSyms == nil {
					c.frozenSyms = map[*types.VarSym]bool{}
				}
				c.frozenSyms[v] = true
			}
		}
	}

	if x.Suspend && !x.Inline && x.Class == "" {
		// A suspend lambda is an object of a class of its own, and so is
		// a reference passed for a suspend function type: results::add
		// for onEach's action.
		x.Class = c.anonName()
	}
	if !x.Suspend && !x.Inline && x.Ref == nil && x.SerialClass == "" && c.serializableLambda(x) {
		// A class of its own, named as an object expression's.
		x.SerialClass = c.anonName()
	}
	if w.samClass != nil && c.samImpls(w.samClass) && !x.Suspend && !x.Inline && x.Ref == nil && x.SerialClass == "" {
		x.SerialClass = c.anonName()
	}
	saved := c.state
	if x.Class != "" {
		c.lambdaClass, c.declName = x.Class, ""
	} else if x.SerialClass != "" {
		c.lambdaClass, c.declName = x.SerialClass, ""
	}
	c.lambdas = append(c.lambdas[:len(c.lambdas):len(c.lambdas)], x)
	c.scope = &scope{parent: saved.scope, depth: len(c.lambdas)}
	for _, s := range syms {
		if s != x.It {
			c.scope.shadow(s)
		}
		lp, _ := s.Decl.(*syntax.LambdaParam)
		if (s.Name != "_" || lp != nil && lp.Quoted) && !c.scope.declare(s) {
			c.errorf(lp.P, "REDECLARATION", "conflicting declarations: %s", s.Name)
			// As in kotlinc, the name is the later parameter's.
			for i, v := range c.scope.vars {
				if v.Name == s.Name {
					c.scope.vars[i] = s
				}
			}
		}
	}
	c.entryParamClash(x)
	for _, p := range x.AnonCtx {
		if p.Name != "_" && p.Sym != nil && !c.scope.declare(p.Sym) {
			c.errorf(p.P, "REDECLARATION", "conflicting declarations: %s", p.Name)
		}
	}
	c.anonModifiers(x.AnonMods)
	c.pushContexts(x.Ctx, x)
	if x.Recv != nil {
		c.recvs = append(c.recvs[:len(c.recvs):len(c.recvs)], implicitRecv{sym: x.Recv, label: x.Label, depth: len(c.lambdas), owner: x})
		syms = append([]*types.VarSym{x.Recv}, syms...)
	}
	syms = append(x.Ctx[:len(x.Ctx):len(x.Ctx)], syms...)
	unkeep := func() {}
	if !x.Once && !x.AtMostOnce {
		// As in a loop, the vars it assigns lose their narrowing at its
		// start: it may run again after it assigns them. As K2 has it, a
		// lambda that may run again is a loop: those it only increments,
		// decrements or assigns with op= keep theirs (see loopVars).
		var vars, aliased []*types.VarSym
		vars, aliased, unkeep = c.loopVars(x.Body)
		if !x.InPlace && (!x.Inline || x.Crossinline) {
			// One that may run at any time ends the aliases of those it
			// assigns with op= too, which K2 counts as assignments there,
			// but not ++ and --, which it doesn't.
			aliased = slices.DeleteFunc(aliased, func(v *types.VarSym) bool { return !onlyIncDec(v.Name, []any{x.Body}, true) })
		}
		c.resetEntry(vars, aliased)
	}
	if !x.Inline {
		// An inlined lambda's body is part of the enclosing function: return,
		// break and continue can leave it.
		c.loopsOutside = c.loopsOutside || len(c.loops) > 0
		c.retAllowed, c.loops = false, nil
	}
	c.allowRange = false
	platUnit := w.ret.P && isUnitClass(w.ret)
	if platUnit {
		// A Java Function0<Unit>'s Unit!, or bareUnitResult's: the lambda
		// is coerced to Unit, but K2 doesn't say its last expression is
		// unused.
		w.ret = types.UnitType
	}
	lr := &lambdaResult{label: x.Label, want: w.ret, check: w.check, varRet: w.varRet, boundRet: w.boundRet, nothingTail: whenTailReturn(x)}
	if id, ok := tailExpr(x.Body).(*syntax.Ident); ok && !id.Grouped && c.csrOn() && (w.ret.K == types.Invalid || !w.check) {
		lr.csrTail = id
	}
	c.lrets = append(c.lrets[:len(c.lrets):len(c.lrets)], lr)
	unit := w.ret.K == types.Unit
	x.UnitCoerced = unit && !w.ret.N && x.Ref == nil && !x.Anon && !platUnit
	// The aliases the body of a lambda that runs at least once makes of
	// the vars declared outside it hold after the call, as in K2: y of
	// run { y = x }; if (y is String) x.length is x (see keepAliases).
	var exit *branchExit
	savedWatch := c.exitWatch
	c.exitWatch = nil
	if x.Once || x.AtLeastOnce {
		exit = c.watchExit(nil)
	}
	var bt types.Type
	if unit {
		if len(c.stubs) > 0 {
			lr.tail = tailExpr(x.Body)
		}
		bt = c.unitBody(x.Body)
		c.stubTail(lr)
		if x.Anon && x.AnonExpr && (x.AnonRet != nil || w.check) {
			// fun (): Unit = c?.close() returns a Unit?. Nor is an
			// expression body coerced to the Unit expected of it, as a
			// lambda's is: (fun() = "1") isn't a () -> Unit.
			if e := tailExpr(x.Body); e != nil {
				if t := c.safeUnit(e, e.Type()); t.K != types.Invalid && !c.subtype(t, types.UnitType) {
					c.errorf(e.Pos(), unitMismatch(e), "type mismatch: inferred type is %s but Unit was expected", t)
				}
			}
		}
	} else if w.ret.K == types.Invalid && len(c.stubs) == 0 && endsInCall(x.Body) && leftBare(x) {
		bt = c.bareTail(x.Body)
	} else {
		savedBound := c.boundTail
		c.boundTail = nil
		if l, ok := tailExpr(x.Body).(*syntax.Lambda); ok && w.ret.K != types.Invalid && (w.boundRet || !w.check) {
			c.boundTail = l
		}
		bt = c.lambdaBody(x.Body, w.ret)
		c.boundTail = savedBound
	}
	if len(lr.postponed) > 0 {
		want := bt
		for _, t := range lr.types {
			if j, ok := c.join(want, t); ok {
				want = j
			}
		}
		if want.K == types.Nothing {
			want = noWant
		}
		for _, p := range lr.postponed {
			c.state = p.at
			if tail := c.tailSink; tail != nil && bt.HasVars() && tail.owns(bt) {
				// The call the lambda ends with is inferred with the call
				// it is passed to (see checkTail), and so is this value.
				c.sink = tail
				tail.sub(c.value(p.x, noWant), bt)
				continue
			}
			if tail := c.tailSink; tail != nil && bt.K == types.Nothing && returnsCall(x) && p.x == lastReturned(x) {
				// So is the call it ends returning: see returnsCall.
				c.sink = tail
				lr.types = append(lr.types, c.value(p.x, noWant))
				lr.vals = append(lr.vals, p.x)
				continue
			}
			t := c.value(p.x, want)
			if lr.check && lr.want.K != types.Invalid {
				c.assignable(t, lr.want, syntax.StartPos(p.x), "RETURN_TYPE_MISMATCH")
				lr.checked = append(lr.checked, t)
				continue
			}
			lr.types = append(lr.types, t)
			lr.vals = append(lr.vals, p.x)
		}
	}
	if tail := c.tailSink; tail != nil && len(lr.types) > 0 && bt.HasVars() && tail.owns(bt) && !tail.selfInferable(bt) {
		// The call the lambda ends with, inferred with the call it is
		// passed to (see checkTail), can't infer its variables, but the
		// lambda's other results give the result type K2 fixes first,
		// which the call's is below: T of listOf() in map { if (b)
		// return@map listOf(it); listOf() }.
		c.tailBelowReturns(tail, bt, lr.types)
	}
	unkeep()
	c.state = saved
	// As in Kotlin, the vars declared outside it that it assigns lose the
	// smart casts they have where it is, though it may run in place and
	// assign only values of their narrowed types: x of if (x != null) {
	// run { x = "a" }; x.length } is a String?. A check after it narrows
	// them again (see varStable). Those that only a lambda that may run
	// at any time assigns, this one or one nested in it, keep their smart
	// casts as unstable ones, as in K2: s of exactlyOnce { block = { s =
	// null } }; s.length is SMARTCAST_IMPOSSIBLE.
	if vars := c.watchedVars(x.Body); !x.InPlace && (!x.Inline || x.Crossinline) {
		c.resetUnstable(vars, c.smartCasts(vars))
	} else if esc := escapingAssigns(x.Body); len(vars) > 0 && len(esc) > 0 {
		var stable, unstable []*types.VarSym
		for _, v := range vars {
			if slices.Contains(esc, v.Name) {
				unstable = append(unstable, v)
			} else {
				stable = append(stable, v)
			}
		}
		c.resetUnstable(unstable, c.smartCasts(unstable))
		c.reset(stable)
	} else {
		c.reset(vars)
	}
	if exit != nil {
		c.keepAliases(x, exit)
	}
	c.exitWatch = savedWatch
	if lr.bare && !(w.check && w.ret.K != types.Invalid) {
		// As kotlinc infers it, the last expression's value is dropped,
		// and the lambda's other results must be Units:
		// run { if (b) return@run; return@run 1 } is an error.
		unit = true
		for i, t := range lr.types {
			if v := lr.vals[i]; v != nil && t.K != types.Invalid && !c.subtype(t, types.UnitType) {
				c.errorf(v.Pos(), unitMismatch(v), "type mismatch: inferred type is %s but Unit was expected", t)
			}
		}
	}
	if !unit && !(w.check && w.ret.K != types.Invalid) {
		if tail := c.tailSink; tail != nil && len(lr.types) > 0 && bt.HasVars() && tail.owns(bt) {
			// Not with the variables of the call the lambda ends with,
			// unfixed, which would join as Any?: as K2 has it, they are
			// fixed with the lambda's result type, the common supertype of
			// its results: Int of run { if (b) return@run 0; id(1) }.
			bt = c.tailResult(tail, bt, lr.types)
		}
		if bt.K == types.Invalid && len(c.errs) > 0 && slices.ContainsFunc(lr.types, func(t types.Type) bool { return t.K != types.Invalid }) {
			// A last expression with an error, Y of myRun { if (b)
			// return@myRun 1; Y }, is no bound of the result, which the
			// values returned before give, as K2's error type is none:
			// T is Int, not a variable it can't infer.
			bt = types.NothingType
		}
		for _, t := range lr.types {
			j, ok := c.join(bt, t)
			if !ok {
				c.errorf(x.P, "", "type mismatch: lambda results have incompatible types %s and %s", bt, t)
			}
			bt = j
		}
	}

	ps := make([]types.Type, len(syms))
	for i, s := range syms {
		ps[i] = s.Type
	}
	switch {
	case unit:
		return ps, types.UnitType, ok
	case w.ret.K != types.Invalid && w.check:
		if !lr.bare || !w.ret.N || !isUnitClass(w.ret) {
			// But a bare return@l, which is an error for a Unit?, drops
			// the last expression's value: val f: () -> Unit? = l@ {
			// if (b) return@l; "" }.
			n := len(c.errs)
			name := resultMismatch(x)
			if x.Ref != nil {
				name = c.refMismatch(x)
			} else if tailRef(x) != nil {
				// A callable reference that a lambda ends with, of a
				// function that isn't the one expected, as K2 has it:
				// runLike<String> { ::callable }.
				name = "INAPPLICABLE_CANDIDATE"
			}
			if p := resultPos(x); name != "INAPPLICABLE_CANDIDATE" || !slices.ContainsFunc(c.errs, func(e *syntax.Error) bool { return e.Pos == p && e.Name == name }) {
				c.resultAssignable(x, bt, w.ret, p, name)
			}
			if x.Ref == nil && (!x.Anon || x.AnonExpr) && w.ret.K != types.Unit && !c.subtype(types.UnitType, w.ret) {
				rt, ok := bt, true
				for _, t := range slices.Concat(lr.types, lr.checked) {
					var j bool
					rt, j = c.join(rt, t)
					ok = ok && j
				}
				if ok && rt.K == types.Unit && !rt.N {
					if c.unitResultLambdas == nil {
						c.unitResultLambdas = map[*syntax.Lambda]bool{}
					}
					c.unitResultLambdas[x] = true
				}
			}
			if len(c.errs) > n && resultMismatch(x) == "ARGUMENT_TYPE_MISMATCH" && c.anonExprBody(x) {
				// The result of an anonymous function's expression
				// body too, as K2 reports: fun() = {} for a () -> Int.
				c.errorf(x.P, "RETURN_TYPE_MISMATCH", "%s", c.errs[n].Msg)
			}
		}
		return ps, w.ret, ok
	}
	return ps, bt, ok
}

// tailExpr returns the expression b ends with, if it is one whose value
// exprStmt drops as is: not an if, when, try or increment.
func tailExpr(b *syntax.Block) syntax.Expr {
	if n := len(b.Stmts); n > 0 {
		if es, ok := b.Stmts[n-1].(*syntax.ExprStmt); ok {
			switch x := es.X.(type) {
			case *syntax.If, *syntax.When, *syntax.Try:
			case *syntax.Unary:
				if x.Op != syntax.INC && x.Op != syntax.DEC {
					return x
				}
			default:
				return x
			}
		}
	}
	return nil
}

// stubTail records, as Kotlin does, that the value a lambda returning
// Unit ends with, of a stub's type, is a Unit, if that agrees with what
// the run of stubInference's recorded so far: build { getTypeVariable() }
// gives PTV Unit, and buildList { add(1); removeAt(0) } E Int.
func (c *Checker) stubTail(lr *lambdaResult) {
	t := lr.tailType
	if t.K == types.Invalid {
		return
	}
	var r *stubRun
	t.Has(func(u types.Type) bool {
		if u.K == types.TypeVar && c.stubs[u.Param()] != nil {
			r = c.stubs[u.Param()]
			return true
		}
		return false
	})
	if r != nil {
		r.add(t, types.UnitType)
	}
}

// keepAliases makes the vars that the body of lambda x, which runs at
// least once, ends making aliases of values declared outside it the same
// aliases where the call is, as K2 has them: exit has those at the end of
// its body. A return to the lambda may skip the assignment, and an alias
// of its parameters ends with it.
func (c *Checker) keepAliases(x *syntax.Lambda, exit *branchExit) {
	if exit.jumped || exit.state == nil || len(exit.aliases) == 0 || returnsTo(x) {
		return
	}
	var vars []*types.VarSym
	for v := range exit.aliases {
		vars = append(vars, v)
	}
	slices.SortFunc(vars, func(a, b *types.VarSym) int { return strings.Compare(a.Name, b.Name) })
	for _, v := range vars {
		if found, _ := c.scope.find(v.Name); found != v || len(c.sameAs[flowKey{sym: v}]) > 0 {
			continue
		}
		i := slices.IndexFunc(exit.aliases[v], func(n narrow) bool {
			base := n.sym
			if n.recv != nil {
				base = n.recv
			}
			if base.Kind != types.Local && base.Kind != types.Param {
				return true
			}
			found, _ := c.scope.find(base.Name)
			return found == base
		})
		if i >= 0 && c.branchAlias(v) {
			c.alias(v, exit.aliases[v][i])
		}
	}
}

// lambdaBody checks a lambda's body. Its value is the last statement's,
// or Unit if that is not an expression with a value.
func (c *Checker) lambdaBody(b *syntax.Block, want types.Type) types.Type {
	valueUsed := false
	if n := len(b.Stmts); n > 0 {
		if es, ok := b.Stmts[n-1].(*syntax.ExprStmt); ok {
			valueUsed = true
			switch e := es.X.(type) {
			case *syntax.If:
				if valueUsed = hasFinalElse(e); valueUsed {
					c.markTailIfs(e)
				}
			case *syntax.Try:
				c.markTailIfs(e)
			case *syntax.When:
				valueUsed = len(e.Branches) > 0 && e.Branches[len(e.Branches)-1].Else
				if !valueUsed && e.Subject != nil && want.K != types.Unit {
					// An exhaustive when over an enum, a sealed class or
					// a Boolean is a value too.
					e.Soft, valueUsed = true, true
				}
				if valueUsed {
					c.markTailIfs(e)
				}
			case *syntax.Unary:
				// { x++ } is the old value, unless the lambda returns Unit.
				valueUsed = e.Op != syntax.INC && e.Op != syntax.DEC || want.K != types.Unit
			}
		}
	}
	var t types.Type
	if valueUsed && want.K != types.Invalid {
		// The last expression is the lambda's result: { { -> } } for a
		// () -> (Int) -> Unit is a RETURN_TYPE_MISMATCH.
		tail := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt).X
		saved := c.lambdaTail
		c.lambdaTail = tail
		t = c.checkedValue(tail, "RETURN_TYPE_MISMATCH", func() types.Type { return c.block(b, want, valueUsed) })
		c.lambdaTail = saved
	} else {
		t = c.block(b, want, valueUsed)
	}
	if !valueUsed && t.K != types.Nothing {
		return types.UnitType
	}
	if valueUsed && t.K == types.Nothing {
		// A last statement after a jump is the lambda's result all the
		// same, as K2's: run { throw e; 3 } is an Int, and run { return;
		// x.unresolved() } of an error type, from which it infers nothing.
		if xt := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt).X.Type(); xt.K != types.Nothing {
			return xt
		}
	}
	return t
}

// unitBody checks the body of a lambda that returns Unit. Its last
// statement, an if with an else whose branches end in values, is a
// value that the lambda drops, whose branches are inferred together:
// if (c) listOf(x) else emptyList().
func (c *Checker) unitBody(b *syntax.Block) types.Type {
	if n := len(b.Stmts); n > 0 {
		if es, ok := b.Stmts[n-1].(*syntax.ExprStmt); ok {
			if e, ok := es.X.(*syntax.If); ok && valueBranches(e) {
				if t := c.block(b, noWant, true); t.K == types.Nothing {
					return t
				}
				return types.UnitType
			}
			if _, ok := es.X.(*syntax.Call); ok {
				return c.unitTail(b)
			}
			if e, ok := es.X.(*syntax.Binary); ok && e.Op == syntax.ELVIS {
				// As in K2, an elvis's K expects the Unit, whose
				// nullable its left side then does: myLet { ::foo } ?:
				// unitFun() chooses foo's overload that returns Unit.
				c.unitElvis = e
			}
		}
	}
	return c.block(b, noWant, false)
}

// unitTail checks the body of a lambda that returns Unit and ends with a
// call. As in K2, the call expects a Unit, if it can return one: a
// generic call that can't be inferred on its own infers Unit, as
// materialize() in run { materialize() } where a Unit is expected, and
// mat() in buildBoxUnit { set(x); mat() }, whose builder's variables
// stubInference infers.
func (c *Checker) unitTail(b *syntax.Block) types.Type {
	var pending []pendingBranch
	t := c.branch(b, noWant, false, &pending)
	target := types.UnitType
	for _, p := range pending {
		// Not a variable whose bound a Unit isn't within: T of
		// materializeNumber<T : Number>() isn't inferred.
		if p.sys != nil && p.sys.boundExcludes(p.t, types.UnitType) {
			target = noWant
		}
	}
	// Unit is the expected type too, which a builder's call, whose
	// variables only its lambdas would otherwise give, takes:
	// coerceToUnit { builder {} } infers builder's K as Unit.
	c.completeBranches(pending, target, target, false, false)
	if t.K == types.Nothing {
		return t
	}
	return types.UnitType
}

// bareTail checks the body of a lambda without an expected result type
// that ends with a call, and that a return@label without a value leaves:
// one of its results is a Unit, which a generic call that can't be
// inferred on its own infers, as materialize() in
// n.let { if (b) return@let; materialize() }, as in K2, which infers the
// lambda's results together.
func (c *Checker) bareTail(b *syntax.Block) types.Type {
	var pending []pendingBranch
	t := c.branch(b, noWant, true, &pending)
	if len(pending) == 0 {
		return t
	}
	for _, p := range pending {
		if p.sys != nil && p.sys.boundExcludes(p.t, types.UnitType) {
			// K2 infers an intersection with Unit, which it warns may
			// be empty; kc, without intersection types, the bound:
			// I of run { if (b) return@run; materializeI() }, whose
			// value is dropped.
			bound := unitExcludingBound(p.sys, p.t)
			tv := p.sys.unfixedVar(p.t)
			t := c.completeBranches(pending, bound, noWant, true, false)
			if call := lastCall(p.body); call != nil && tv != nil {
				c.noteUnitIntersection(call, tv.v, bound)
			}
			return t
		}
	}
	return c.completeBranches(pending, types.UnitType, noWant, true, false)
}

// lastCall returns the call b ends with, or nil.
func lastCall(b *syntax.Block) *syntax.Call {
	if n := len(b.Stmts); n > 0 {
		if es, ok := b.Stmts[n-1].(*syntax.ExprStmt); ok {
			call, _ := unchecked(es.X).(*syntax.Call)
			return call
		}
	}
	return nil
}

// unitExcludingBound returns a proper declared bound of t, a variable of
// s, that Unit is not within, or Nothing.
func unitExcludingBound(s *system, t types.Type) types.Type {
	if tv := s.unfixedVar(t); tv != nil {
		for _, b := range tv.v.Bounds {
			if b = s.apply(b); !b.HasVars() && !s.c.subtype(types.UnitType, b) {
				return b
			}
		}
	}
	return types.NothingType
}

// endsInCall reports whether b's last statement is a call.
func endsInCall(b *syntax.Block) bool {
	if n := len(b.Stmts); n > 0 {
		if es, ok := b.Stmts[n-1].(*syntax.ExprStmt); ok {
			_, ok := es.X.(*syntax.Call)
			return ok
		}
	}
	return false
}

// leftBare reports whether x's body has a return@label without a value
// that leaves x.
func leftBare(x *syntax.Lambda) bool {
	if x.Label == "" {
		return false
	}
	found := false
	syntax.Inspect(x.Body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.Lambda:
			return n.Label != x.Label
		case *syntax.Jump:
			if n.Kind == syntax.RETURN && n.X == nil && n.Label == x.Label {
				found = true
			}
		}
		return !found
	})
	return found
}

// valueBranches reports whether each branch of an if ends in a value:
// an expression other than an assignment, a when, or an if without an
// else.
func valueBranches(e *syntax.If) bool {
	for _, b := range []*syntax.Block{e.Then, e.Else} {
		if b == nil || len(b.Stmts) == 0 {
			return false
		}
		es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt)
		if !ok {
			return false
		}
		switch x := es.X.(type) {
		case *syntax.When:
			return false
		case *syntax.If:
			if x.Else == nil || !valueBranches(x) {
				return false
			}
		}
	}
	return true
}

// hasFinalElse reports whether an if, and each else if after it, has an
// else: if (a) x else if (b) y is a statement, not a value.
func hasFinalElse(e *syntax.If) bool {
	for e.Else != nil {
		if len(e.Else.Stmts) != 1 {
			return true
		}
		es, ok := e.Else.Stmts[0].(*syntax.ExprStmt)
		if !ok {
			return true
		}
		if e, ok = es.X.(*syntax.If); !ok {
			return true
		}
	}
	return false
}

// markTailIfs records the ifs without else that end the branches of e,
// the if, try or when a lambda ends with, and of the ifs, trys and whens
// they end with: as in Kotlin, they are statements, of type Unit, though
// e is a value: run { if (a) { if (b) f() } else 1 },
// run { when { a -> { if (b) f() } else -> 1 } }, and Mutex.withLock
// { try { if (a) return@withLock; if (b) f() } catch (e: E) { g() } },
// whose T is Unit.
func (c *Checker) markTailIfs(e syntax.Expr) {
	var blocks []*syntax.Block
	switch e := e.(type) {
	case *syntax.If:
		blocks = []*syntax.Block{e.Then, e.Else}
	case *syntax.Try:
		blocks = []*syntax.Block{e.Body}
		for _, k := range e.Catches {
			blocks = append(blocks, k.Body)
		}
	case *syntax.When:
		for _, br := range e.Branches {
			blocks = append(blocks, br.Body)
		}
	}
	for _, b := range blocks {
		if b == nil || len(b.Stmts) == 0 {
			continue
		}
		es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt)
		if !ok {
			continue
		}
		switch x := es.X.(type) {
		case *syntax.If:
			if x.Else == nil {
				if c.tailIfs == nil {
					c.tailIfs = map[*syntax.If]bool{}
				}
				c.tailIfs[x] = true
			}
			c.markTailIfs(x)
		case *syntax.Try, *syntax.When:
			c.markTailIfs(x)
		}
	}
}

// resultMismatch returns the name of the error of lambda x whose result
// isn't of the type expected: RETURN_TYPE_MISMATCH, at resultPos; but as
// K2, ARGUMENT_TYPE_MISMATCH of a lambda without statements, whose Unit is
// a mismatch of its whole function type: foo {} for an (Int) -> String.
func resultMismatch(x *syntax.Lambda) string {
	if !x.Anon && x.Body != nil && len(x.Body.Stmts) == 0 {
		return "ARGUMENT_TYPE_MISMATCH"
	}
	return "RETURN_TYPE_MISMATCH"
}

// anonExprBody reports whether x is the expression body of the innermost
// lambda it is in, an anonymous function: fun() = { }.
func (c *Checker) anonExprBody(x *syntax.Lambda) bool {
	if len(c.lambdas) == 0 {
		return false
	}
	f := c.lambdas[len(c.lambdas)-1]
	if f == nil || !f.Anon || !f.AnonExpr || f.Body == nil || len(f.Body.Stmts) != 1 {
		return false
	}
	es, ok := f.Body.Stmts[0].(*syntax.ExprStmt)
	return ok && es.X == syntax.Expr(x)
}

// refMismatch is the error of callable reference x of a function whose
// result isn't the one expected, as K2 names it: the initializer's,
// assignment's or function result's mismatch where x is one, and else,
// an argument or the result of a lambda, the reference's
// INAPPLICABLE_CANDIDATE: takeF(::callable) for a takeF(f: () -> Int).
func (c *Checker) refMismatch(x *syntax.Lambda) string {
	if name := c.lambdaMismatch(x); name != "ARGUMENT_TYPE_MISMATCH" && (len(c.lambdas) == 0 || tailRef(c.lambdas[len(c.lambdas)-1]) != x) {
		return name
	}
	return "INAPPLICABLE_CANDIDATE"
}

// tailRef returns the callable reference that lambda x ends with, if it
// does, and isn't one itself.
func tailRef(x *syntax.Lambda) *syntax.Lambda {
	if x == nil || x.Ref != nil || x.Body == nil || len(x.Body.Stmts) == 0 {
		return nil
	}
	if s, ok := x.Body.Stmts[len(x.Body.Stmts)-1].(*syntax.ExprStmt); ok {
		if l, ok := s.X.(*syntax.Lambda); ok && l.Ref != nil {
			return l
		}
	}
	return nil
}

// resultPos is where a lambda's result is reported: its last expression.
func resultPos(x *syntax.Lambda) syntax.Pos {
	if n := len(x.Body.Stmts); n > 0 {
		switch s := x.Body.Stmts[n-1].(type) {
		case *syntax.ExprStmt:
			return s.X.Pos()
		case *syntax.Assign, *syntax.LocalFun, *syntax.VarStmt:
			// kotlinc reports a lambda ending in an assignment or a
			// declaration, which is Unit, on it.
			return syntax.StmtPos(s)
		case *syntax.LocalClass:
			return s.Decl.P
		}
	}
	return x.P
}

// notAllowedReturn checks the value of return x, which can't leave the
// function it names, x.Target, from a local function or an object in it,
// against that function's return type, as K2 does besides
// RETURN_NOT_ALLOWED: return@f of a local function in an f(): String is
// a mismatch. It reports whether it checked it.
func (c *Checker) notAllowedReturn(x *syntax.Jump) bool {
	d := x.Target
	if d == nil || d.Sym == nil {
		return false
	}
	var rt types.Type
	switch {
	case (d.Ret != nil || d.ExprBody != nil) && d.Sym.Resolved:
		rt = d.Sym.Ret
	case d.Ret == nil && d.Body != nil:
		rt = types.UnitType
	case d.Ret == nil && d.ExprBody != nil && d.Sym.InProgress:
		// Its type is being inferred: the value is checked against
		// it once it is, return@h of a local function in h() = run {
		// ...; 1 } against Int.
		r := notAllowedRet{t: types.UnitType, p: x.P}
		if x.X != nil {
			r.t, r.p = c.value(x.X, noWant), syntax.StartPos(x.X)
		}
		if c.notAllowedRets == nil {
			c.notAllowedRets = map[*syntax.FunDecl][]notAllowedRet{}
		}
		c.notAllowedRets[d] = append(c.notAllowedRets[d], r)
		return true
	default:
		return false
	}
	if x.X != nil {
		c.assignable(c.value(x.X, rt), rt, syntax.StartPos(x.X), "RETURN_TYPE_MISMATCH")
	} else if rt.K != types.Unit && rt.K != types.Invalid {
		c.errorf(x.P, "RETURN_TYPE_MISMATCH", "this function must return a value of type %s", rt)
	}
	return true
}

// notAllowedRet is the value of a return that can't leave the function
// it names, of type t at p: see notAllowedReturn.
type notAllowedRet struct {
	t types.Type
	p syntax.Pos
}

// checkNotAllowedRets checks the values of returns that can't leave d,
// whose type has been inferred, against it.
func (c *Checker) checkNotAllowedRets(d *syntax.FunDecl) {
	rt := d.Sym.Ret
	for _, r := range c.notAllowedRets[d] {
		if r.t.K != types.Invalid && rt.K != types.Invalid && !c.subtype(r.t, rt) {
			c.errorf(r.p, "RETURN_TYPE_MISMATCH", "return type mismatch: expected '%s', actual '%s'", rt, r.t)
		}
	}
	delete(c.notAllowedRets, d)
}

// notAllowedLambdaReturn checks return@label x, to the lambda
// c.lambdas[i], that can't leave the lambdas inside it that aren't
// inlined, against that lambda's return type, as K2 does besides
// RETURN_NOT_ALLOWED: where the lambda has an expected one, the value
// against it, a bare return against Unit (val e: () -> String = l@{
// noinl { return@l 1 } }); else a bare return from the lambda that is
// its result, which K2 analyzes once the lambda's type is inferred,
// against that type (val x = l@{ { return@l } }, whose type is
// () -> Nothing). It reports whether it checked the value.
func (c *Checker) notAllowedLambdaReturn(i int, x *syntax.Jump) bool {
	if n := len(c.errs); n == 0 || c.errs[n-1].Pos != x.P || c.errs[n-1].Name != "RETURN_NOT_ALLOWED" || c.lambdas[i+1].Inline {
		return false
	}
	lr := c.lrets[i]
	switch {
	case lr.check && lr.want.K != types.Invalid && !lr.want.HasVars():
		if x.X != nil {
			c.assignable(c.value(x.X, lr.want), lr.want, syntax.StartPos(x.X), "RETURN_TYPE_MISMATCH")
		} else if lr.want.K != types.Unit {
			c.errorf(x.P, "RETURN_TYPE_MISMATCH", "return type mismatch: expected '%s', actual 'Unit'", lr.want)
		}
		return true
	case x.X == nil && (lr.want.K == types.Invalid || !lr.check) && isBlockValue(c.lambdas[i].Body, c.lambdas[i+1]):
		if c.notAllowedBare == nil {
			c.notAllowedBare = map[*syntax.Lambda][]syntax.Pos{}
		}
		if l := c.lambdas[i]; !slices.Contains(c.notAllowedBare[l], x.P) {
			c.notAllowedBare[l] = append(c.notAllowedBare[l], x.P)
		}
	}
	return false
}

// isBlockValue reports whether expression l is the value of block b: its
// last expression, or a branch of the if or when it ends with.
func isBlockValue(b *syntax.Block, l syntax.Expr) bool {
	e := unchecked(lastExpr(b))
	if e == l {
		return true
	}
	switch e := e.(type) {
	case *syntax.If:
		return e.Else != nil && (isBlockValue(e.Then, l) || isBlockValue(e.Else, l))
	case *syntax.When:
		return slices.ContainsFunc(e.Branches, func(w *syntax.WhenBranch) bool { return isBlockValue(w.Body, l) })
	}
	return false
}

// varLambdaResult reports whether call x is a result of the lambda being
// checked, its value or a return@label's, whose result type is a
// variable of the call it is passed to, R of run { ... } or C of
// create<Interface> { ... }: as K2 infers the call with that call, a
// receiver that doesn't fit is its argument's mismatch too (see
// recvAssignable).
func (c *Checker) varLambdaResult(x *syntax.Call) bool {
	i := len(c.lambdas) - 1
	if i < c.base || i >= len(c.lrets) {
		return false
	}
	l, lr := c.lambdas[i], c.lrets[i]
	if l.Anon || l.Ref != nil || l.Body == nil || !lr.varRet && (lr.want.K != types.Invalid || !c.argLambda(l)) {
		return false
	}
	if isBlockValue(l.Body, x) {
		return true
	}
	found := false
	syntax.Inspect(l.Body, func(n any) bool {
		if j, ok := n.(*syntax.Jump); ok && j.Kind == syntax.RETURN && j.Label == l.Label && j.X != nil && unchecked(j.X) == syntax.Expr(x) {
			found = true
		}
		return !found
	})
	return found
}

// checkNotAllowedBare checks the bare returns to lambda x that can't
// leave the lambda that is its result (see notAllowedLambdaReturn)
// against its result type r.
func (c *Checker) checkNotAllowedBare(x *syntax.Lambda, r types.Type) {
	ps := c.notAllowedBare[x]
	if len(ps) == 0 {
		return
	}
	delete(c.notAllowedBare, x)
	if r.K == types.Unit || r.K == types.Invalid {
		return
	}
	for _, p := range ps {
		if !slices.ContainsFunc(c.errs, func(e *syntax.Error) bool { return e.Pos == p && e.Name == "RETURN_TYPE_MISMATCH" }) {
			c.errorf(p, "RETURN_TYPE_MISMATCH", "return type mismatch: expected '%s', actual 'Unit'", r)
		}
	}
}

// labeledReturn checks return@label. It reports false if the label names
// the enclosing function, so that this is a plain return. A return from an
// outer lambda or the function can leave only inlined lambdas.
func (c *Checker) labeledReturn(x *syntax.Jump) bool {
	i := len(c.lambdas) - 1
	for i >= c.base && c.lambdas[i].Label != x.Label {
		i--
	}
	if i < c.base {
		i = -1 // not in the function being checked
	}
	fail := func() bool {
		if x.X != nil {
			c.value(x.X, noWant)
		}
		return true
	}
	switch {
	case i < 0 && c.fn != nil && c.fn.Name == x.Label:
		if !c.leave(c.base, x) {
			c.leftReturnValue(x)
			return true
		}
		return false
	case i < 0 && x.LabelKind == syntax.LabelFun:
		// A function or lambda outside the one being checked, which
		// return@outer from a local function or an object can't leave.
		c.errorf(x.P, "RETURN_NOT_ALLOWED", "'return@%s' is not allowed here", x.Label)
		if c.notAllowedReturn(x) {
			return true
		}
		return fail()
	case i < 0 && x.LabelKind == syntax.LabelNotFun:
		c.errorf(x.P, "NOT_A_FUNCTION_LABEL", "target label does not denote a function: %s", x.Label)
		return fail()
	case i < 0:
		c.errorf(x.P, "UNRESOLVED_LABEL", "unresolved label: %s", x.Label)
		return fail()
	case !c.leave(i+1, x):
		if c.notAllowedLambdaReturn(i, x) {
			return true
		}
		return fail()
	}
	lr := c.lrets[i]
	x.Lambda = c.lambdas[i]
	c.anonExprReturn(x.Lambda, x)
	switch {
	case lr.want.K == types.Unit:
		if x.X != nil {
			// A builder's variable is Unit then: return@build materialize().
			// Otherwise a call that can't be inferred on its own expects
			// the Unit: return@outer materialize().
			n := len(c.errs)
			t := c.value(x.X, noWant)
			// So does one whose lambda is coerced to it then:
			// return@process processNested { proceed() }.
			// But not a safe call of a Unit function, a Unit?:
			// return@l c?.close().
			if _, call := x.X.(*syntax.Call); len(c.errs) > n && simpleExpr(x.X) ||
				call && len(c.errs) == n && t.K != types.Invalid && !c.subtype(t, types.UnitType) && !safeUnitCall(x.X, t) {
				c.errs = c.errs[:n]
				t = c.value(x.X, types.UnitType)
			}
			if t.K != types.Invalid && !c.subtype(t, types.UnitType) {
				c.errorf(x.X.Pos(), unitMismatch(x.X), "type mismatch: inferred type is %s but Unit was expected", t)
			}
		}
	case x.X == nil:
		if lr.check && lr.want.K != types.Invalid && !(lr.varRet && c.subtype(types.UnitType, lr.want)) {
			c.errorf(x.P, "RETURN_TYPE_MISMATCH", "this lambda must return a value of type %s", lr.want)
		}
		lr.types = append(lr.types, types.UnitType)
		lr.vals = append(lr.vals, nil)
		lr.bare = true
	default:
		n := len(c.errs)
		var t types.Type
		savedReturned := c.returnedLambda
		c.returnedLambda, _ = x.X.(*syntax.Lambda)
		defer func() { c.returnedLambda = savedReturned }()
		if x == lr.nothingTail && lr.want.K == types.Invalid {
			saved := c.nothingTail
			c.nothingTail = true
			t = c.value(x.X, lr.want)
			c.nothingTail = saved
		} else {
			t = c.value(x.X, lr.want)
		}
		switch {
		case lr.check && lr.boundRet && lr.want.K != types.Invalid && len(c.errs) > n && simpleExpr(x.X):
			// Inferred with the lambda's other results, then checked
			// against want (see boundRet).
			c.errs = c.errs[:n]
			lr.postponed = append(lr.postponed, postponedRet{x.X, c.state})
		case lr.check && lr.want.K != types.Invalid:
			c.assignable(t, lr.want, syntax.StartPos(x.X), "RETURN_TYPE_MISMATCH")
			lr.checked = append(lr.checked, t)
		case len(c.errs) > n && simpleExpr(x.X):
			// As kotlinc postpones its type variables, the value is
			// checked against the lambda's other results.
			c.errs = c.errs[:n]
			lr.postponed = append(lr.postponed, postponedRet{x.X, c.state})
		default:
			lr.types = append(lr.types, t)
			lr.vals = append(lr.vals, x.X)
		}
	}
	return true
}

// inlineJumps says whether a non-local return, break or continue can leave
// an inlined lambda: not if the function takes it as crossinline, or
// invokes it in a try, whose finally block kc would have to copy. A return
// can leave a composable's, whose groups it ends (see Jump.ToMarker), but
// a break or continue can't, as kotlinc's plugin leaves them open.
type inlineJumps struct {
	callee      string
	crossinline bool
	suspends    bool // the callee is a suspend function
	inTry       bool
	composable  bool
	inMonitor   bool // the callee invokes it holding a monitor
	critical    bool // the callee is synchronized or withLock
	// frontOnly is set on a lambda that kotlinc's frontend takes for
	// inlined, passed for a parameter of an inline function that isn't
	// noinline, which kc's backend doesn't inline: the function uses the
	// parameter other than by invoking it.
	frontOnly bool
}

// leave checks a jump that leaves the lambdas c.lambdas[from:]: only
// inlined ones, that allow it, can be left. It reports the error.
func (c *Checker) leave(from int, x *syntax.Jump) bool {
	for i := len(c.lambdas) - 1; i >= from; i-- {
		l := c.lambdas[i]
		what := x.Kind.String()
		if x.Label != "" {
			what += "@" + x.Label
		}
		j := c.jumps[l]
		switch {
		case !l.Inline && x.Label != "":
			c.errorf(x.P, "RETURN_NOT_ALLOWED", "'%s' is not allowed here: it would leave the innermost lambda", what)
		case !l.Inline:
			c.errorf(x.P, "RETURN_NOT_ALLOWED", "'%s' is not allowed here", what)
		case j.crossinline && x.Kind == syntax.RETURN:
			// kotlinc's name for a jump out of a crossinline lambda is
			// that of a break or continue only.
			c.errorf(x.P, "RETURN_NOT_ALLOWED", "'%s' is not allowed here: '%s' takes the lambda as crossinline", what, j.callee)
		case j.crossinline:
			c.errorf(x.P, "BREAK_OR_CONTINUE_JUMPS_ACROSS_FUNCTION_BOUNDARY", "'%s' is not allowed here: '%s' takes the lambda as crossinline", what, j.callee)
		case j.inTry:
			c.unsupported(x.P, "non-local jump from a try", "a non-local %s from '%s' isn't supported: kc doesn't copy its finally block", x.Kind, j.callee)
		case j.composable && x.Kind == syntax.RETURN && from > c.base && c.lambdas[from-1].Inline && !c.lambdas[from-1].Composable:
			// To a lambda that an inline function that isn't composable
			// invokes, as forEach's: kotlinc's plugin takes the marker
			// where its backend can't see it, and fails.
			c.unsupported(x.P, "compose", "a return from the lambda of an inline composable to the lambda of '%s' is not supported: kotlinc's Compose plugin fails to compile it", c.jumps[c.lambdas[from-1]].callee)
		case j.composable && x.Kind == syntax.RETURN && from > c.base && c.lambdas[from-1].Inline && c.jumps[c.lambdas[from-1]].callee == "key":
			// kotlinc's plugin writes a method that the JVM rejects.
			c.unsupported(x.P, "compose", "a return from the lambda of an inline composable to the lambda of key() is not supported: kotlinc's Compose plugin fails to compile it")
		case j.composable && x.Kind == syntax.RETURN:
			// The groups that the composable opened end with the
			// return, to a marker that what it returns from takes, as
			// kotlinc's plugin ends them.
			x.ToMarker = true
			if from > c.base {
				c.lambdas[from-1].Marked = true
			} else if c.fn != nil {
				c.fn.ComposeMarker = true
			}
			continue
		case j.composable:
			// kotlinc's plugin leaves the groups that the composable
			// opened open.
			c.unsupported(x.P, "compose", "a non-local %s from the lambda of an inline composable is not supported: kotlinc's Compose plugin leaves its groups open", x.Kind)
		default:
			continue
		}
		return false
	}
	return true
}

// capture records that the lambdas inside scope depth use v. An inlined
// lambda's body is part of the enclosing function: it captures nothing,
// unless it is copied into nested code (see Lambda.Copied).
func (c *Checker) capture(v *types.VarSym, depth int) {
	if depth >= len(c.lambdas) {
		return
	}
	for _, l := range c.lambdas[depth:] {
		switch {
		case (!l.Inline || l.Copied) && !slices.Contains(l.Captures, v):
			c.addCapture(l, v)
		case l.Inline && c.jumps[l].suspends:
			// A suspend inline function may save the locals in the
			// continuation before it invokes the lambda, as
			// suspendCoroutine does in suspendCoroutineUninterceptedOrReturn's:
			// a var the lambda uses is shared, as kotlinc's Ref, which
			// it keeps when the continuation saves it, is.
			v.Captured = true
		}
	}
}

// captureThis records that the enclosing lambdas use this.
func (c *Checker) captureThis() {
	for _, l := range c.lambdas[min(c.thisBase, len(c.lambdas)):] {
		if !l.Inline || l.Copied {
			c.setThis(l)
		}
	}
}

// addCapture records that lambda or frame l captures v.
func (c *Checker) addCapture(l *syntax.Lambda, v *types.VarSym) {
	v.Captured = true
	l.Captures = append(l.Captures, v)
}

// setThis records that lambda or frame l captures this.
func (c *Checker) setThis(l *syntax.Lambda) {
	if !l.This {
		l.ThisAt = len(l.Captures)
	}
	l.This = true
}

// invoke checks a call of a value of function type, f(x).
func (c *Checker) invoke(x *syntax.Call, want types.Type, sink *system) types.Type {
	if syntax.IsInvalid(x.Fun) && len(x.Args) == 0 && x.TypeArgs != nil {
		// $x<out Any> of a broken name: as FIR, an access of no type,
		// whose type arguments are checked all the same. Its error
		// isn't an unresolved name's: its members are reported,
		// $x<out Any>::unwrap.
		c.unresolvedTypeArgs(x.TypeArgs)
		return errorNotNull
	}
	n := len(c.errs)
	ft := c.value(x.Fun, noWant)
	if id, ok := x.Fun.(*syntax.Ident); ok && ft.K == types.Invalid && len(c.errs) == n+1 && c.errs[n].Name == "TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM" && c.errs[n].Pos == id.P && inProgressVar(id) {
		// A property whose type is being inferred, called: as K2, for
		// which it's an error type, with no invoke, i() in i's
		// initializer is unresolved. (One a cycle left an error type for
		// gives way to a function of the name, in K2, which kc doesn't
		// look for.)
		c.errs[n].Name, c.errs[n].Msg = "UNRESOLVED_REFERENCE", "unresolved reference: "+id.Name
	}
	if id, ok := x.Fun.(*syntax.Ident); ok && ft.K == types.Invalid && len(c.errs) == n+1 && c.errs[n].Name == "UNRESOLVED_REFERENCE_WRONG_RECEIVER" && c.errs[n].Pos == id.P {
		if t, ok := c.wrongRecvInvoked(); ok {
			ft = t
			x.Recv = false // a of a.(foo)() is an argument, invoke's first
		}
	}
	if id, ok := x.Fun.(*syntax.Ident); ok && types.MayBeNull(ft) && !ft.P {
		if t, ok := c.outerInvokeValue(id, n); ok {
			ft = t
		}
	}
	return c.invokeValue(x, ft, want, sink)
}

// wrongRecvInvoked returns the type K2 invokes the value of a property
// that wrongReceiver last reported as, called: (foo)() of a val A.foo:
// B.() -> Unit with no A but a B among the implicit receivers, which is
// the receiver, is () -> Unit, and a.(foo)() one argument too many.
func (c *Checker) wrongRecvInvoked() (types.Type, bool) {
	ft := c.wrongRecvRet.Flex()
	if !ft.IsExtFunc() || ft.N || ft.Contexts() > 0 || ft.IsSuspendFunc() || ft.IsComposableFunc() || ft.A.Len() < 2 {
		return types.InvalidType, false
	}
	recv := ft.A.Get(0).T
	if !slices.ContainsFunc(c.implicitRecvTypes(), func(t types.Type) bool { return c.subtype(t, recv) }) {
		return types.InvalidType, false
	}
	var ps []types.Type
	for i := 1; i < ft.A.Len()-1; i++ {
		ps = append(ps, ft.A.Get(i).T)
	}
	return c.u.ext.funcs.Type(ps, ft.A.Get(ft.A.Len()-1).T), true
}

// inProgressVar reports whether id names a property whose type's
// inference is in progress, or its delegate's: val x by x().
func inProgressVar(id *syntax.Ident) bool {
	v := id.Sym
	if id.Member != nil && id.Member.Prop != nil {
		v = id.Member.Prop
	}
	if v == nil {
		return false
	}
	if d, ok := v.Decl.(*syntax.PropDecl); ok && d.Field != nil && d.Field.DelegateOf == d && d.Field.Sym != nil && d.Field.Sym.InProgress && !d.Field.Sym.Resolved {
		return true
	}
	return v.InProgress && !v.Resolved
}

// outerInvokeValue checks again id, called as a function, that is a
// property of a lambda's receiver whose value may be null, as the scopes
// outside the receiver see it, and returns its type there if it can't be
// null. As in K2, the receiver's property, whose invoke can't be called on
// null, gives way to the next level's: f() in run { } in a class, which is
// this.run { }, is the class's f with its smart cast. The errors after n
// are those of the first check.
func (c *Checker) outerInvokeValue(id *syntax.Ident, n int) (types.Type, bool) {
	if id.Member == nil {
		return types.InvalidType, false
	}
	th, ok := id.Member.X.(*syntax.This)
	if !ok || !th.Implicit || th.Recv == nil || th.Recv.Kind != types.Param {
		return types.InvalidType, false
	}
	i := slices.IndexFunc(c.recvs, func(r implicitRecv) bool { return r.sym == th.Recv })
	if i < 0 {
		return types.InvalidType, false
	}
	saved, recvs, m := *id, c.recvs, len(c.errs)
	id.Member = nil
	c.recvs = c.recvs[:i:i]
	t := c.value(id, noWant)
	c.recvs = recvs
	if len(c.errs) > m || t.K == types.Invalid || types.MayBeNull(t) {
		c.errs = c.errs[:m]
		*id = saved
		return types.InvalidType, false
	}
	c.errs = c.errs[:n]
	return t, true
}

// funNamed reports whether a simple name may call a function of the
// name: a local one, the file's, its package's or a library's.
func (c *Checker) funNamed(name string) bool {
	if fs, _ := c.scope.findFuns(name); len(fs) > 0 {
		return true
	}
	return len(c.topFuns(name)) > 0 || c.libraryCallable(name)
}

// uninferredLambdaParam reports whether v is a lambda's parameter,
// declared without a type, whose type wasn't inferred.
func uninferredLambdaParam(v *types.VarSym) bool {
	if v == nil || v.Kind != types.Param || v.Type.K != types.Invalid {
		return false
	}
	p, ok := v.Decl.(*syntax.LambdaParam)
	return ok && p.Type == nil
}

// failedSyntheticInit reports whether v is a local variable without a
// written type, initialized with an if, a when, a try or a !!, kotlinc's
// synthetic calls, whose values all failed to resolve or to be inferred:
// kotlinc gives it an error type. (A callable reference that doesn't
// resolve, on its own, doesn't.)
func failedSyntheticInit(v *types.VarSym) bool {
	if v == nil || v.Kind != types.Local {
		return false
	}
	s, ok := v.Decl.(*syntax.VarStmt)
	if !ok || s.Type != nil || s.Init == nil {
		return false
	}
	switch x := s.Init.(type) {
	case *syntax.If:
		return x.Else != nil && failedBlock(x.Then) && failedBlock(x.Else)
	case *syntax.When:
		for _, b := range x.Branches {
			if !failedBlock(b.Body) {
				return false
			}
		}
		return len(x.Branches) > 0
	case *syntax.Try:
		for _, ct := range x.Catches {
			if !failedBlock(ct.Body) {
				return false
			}
		}
		return failedBlock(x.Body)
	case *syntax.NotNull:
		return failedType(x.X.Type())
	}
	return false
}

// failedBlock reports whether block b's value failed: see failedType.
func failedBlock(b *syntax.Block) bool {
	return b != nil && len(b.Stmts) > 0 && failedType(b.T)
}

// failedType reports whether t is the type of a value that failed to
// resolve or to be inferred: an error type, or the function type that
// returns one, which kc gives a callable reference that doesn't resolve.
func failedType(t types.Type) bool {
	if t.K == types.Invalid {
		return true
	}
	return t.IsFunc() && t.A.Get(t.A.Len()-1).T.K == types.Invalid
}

// genericProp reports whether f names a property with type parameters
// of its own, val <T> R<T>.p.
func genericProp(f syntax.Expr) bool {
	var g *types.FunSym
	var v *types.VarSym
	switch f := f.(type) {
	case *syntax.Ident:
		g, v = f.Getter, f.Sym
	case *syntax.Member:
		g, v = f.Getter, f.Prop
	}
	if g != nil {
		return len(g.TypeParams) > 0
	}
	if v != nil {
		d, ok := v.Decl.(*syntax.PropDecl)
		return ok && len(d.TypeParams) > 0
	}
	return false
}

// contextFuncSuper returns the function type with context parameters
// that class type t is a subtype of, if any.
func (c *Checker) contextFuncSuper(t types.Type) (types.Type, bool) {
	if t.K != types.Class || t.C.Func {
		return types.InvalidType, false
	}
	level := []types.Type{t}
	seen := map[types.Type]bool{t: true}
	for d := 0; len(level) > 0 && d < 50; d++ {
		var next []types.Type
		for _, q := range level {
			for _, s := range c.directSupers(q) {
				if s.IsFunc() {
					if s.X > 0 {
						return s, true
					}
					continue
				}
				if s.K == types.Class && !seen[s] {
					seen[s] = true
					next = append(next, s)
				}
			}
		}
		level = next
	}
	return types.InvalidType, false
}

// invokeValue checks a call of x.Fun, already checked to have type ft.
func (c *Checker) invokeValue(x *syntax.Call, ft, want types.Type, sink *system) types.Type {
	ft = c.fixedStub(ft) // a builder's variable, fixed on demand
	if len(x.TypeArgs) > 0 && genericProp(x.Fun) {
		// As K2, p<A>() of a property with type parameters of its own:
		// the type arguments are neither the property's nor its invoke's.
		p := x.Fun.Pos()
		if m, ok := x.Fun.(*syntax.Member); ok {
			p = m.P
		}
		c.errorf(p, "TYPE_ARGUMENTS_NOT_ALLOWED", "type arguments are not allowed on implicit invoke call")
		c.args(x, nil)
		return types.InvalidType
	}
	if id, ok := x.Fun.(*syntax.Ident); ok && len(c.lambdas) == 0 && failedSyntheticInit(id.Sym) {
		// As kotlinc, a local variable initialized with an if, a when,
		// a try or a !! whose values all failed has an error type, with
		// no invoke to call: its name is unresolved. (Not in a lambda,
		// where kotlinc's builder inference can still infer the values
		// kc fails to.)
		c.errorf(id.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", id.Name)
		c.args(x, nil)
		return types.InvalidType
	}
	if id, ok := x.Fun.(*syntax.Ident); ok && ft.K == types.Invalid && uninferredLambdaParam(id.Sym) && !c.funNamed(id.Name) {
		// A lambda's parameter whose type nothing infers, called: as
		// K2, for which it's an error type without an invoke, x() of
		// callAny { x -> x() } is unresolved. (A function of the name
		// is called instead, in K2, which kc doesn't look for.)
		c.errorf(id.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", id.Name)
		c.args(x, nil)
		return types.InvalidType
	}
	if l, ok := x.Fun.(*syntax.Lambda); ok && l.AnonNamed {
		// (fun f() {})(): K2's error expression, whose invoke is
		// unresolved, unlike that of a value whose type didn't resolve.
		c.errorf(l.P, "UNRESOLVED_REFERENCE", "unresolved reference 'invoke'")
		c.args(x, nil)
		return types.InvalidType
	}
	if ft.K == types.Invalid && c.unknownRecvInvoke(x) {
		return types.InvalidType
	}
	if ft.K == types.Invalid {
		// As K2, which checks the projections among the type arguments
		// all the same: sdf()()<out Any>
		// (qualifiedExpression/calleeExpressionAsCallExpression.kt).
		c.typeArgProjections(x.TypeArgs)
		c.args(x, nil)
		return ft
	}
	if ft.IsUnion() {
		// A union invoked, as kotlinc has it, is a nullable value of
		// its primary type invoked.
		prim, _ := types.UnionParts(ft)
		ft = prim.Nullable()
	}
	if m, ok := x.Fun.(*syntax.Member); ok && x.Operator {
		// a + b is a.plus(b) for a function plus, not a property's
		// value invoked.
		c.errorf(x.P, "NOT_FUNCTION_AS_OPERATOR", "property '%s' cannot be used as operator", m.Name)
		if (m.Name == "inc" || m.Name == "dec") && len(x.Args) == 0 && !ft.IsFunc() {
			// a++ of a val A.inc: I with an I.invoke(): E is still that
			// invoke's E, which K2 assigns back: RESULT_TYPE_MISMATCH.
			n := len(c.errs)
			probe := &syntax.Call{Fun: checked(m, ft)}
			probe.P = x.P
			if t, ok := c.invokeOp(probe, ft, noWant, sink); ok && len(c.errs) == n {
				return t
			}
			c.errs = c.errs[:n]
		}
		c.args(x, nil)
		return types.InvalidType
	}
	if x.Recv && ft.K == types.Class && isKFunction(ft.C) {
		// r.(f)() of a reference: its invoke takes r as its first
		// argument if it is an extension function's, r.(Int::e)(), and
		// no receiver otherwise, as K2.
		if !c.extRefValue(x.Fun) {
			c.errorf(x.P, "NO_RECEIVER_ALLOWED", "no receiver can be passed to a value of type %s", ft)
			c.args(x, nil)
			return types.InvalidType
		}
		x.Recv = false
	}
	if x.Recv && ft.K == types.Class && isKProperty(ft.C) {
		// r.(Int::x)() of a property's reference: its invoke takes no
		// receiver either, as K2.
		c.errorf(x.P, "NO_RECEIVER_ALLOWED", "no receiver can be passed to a value of type %s", ft)
		c.args(x, nil)
		return types.InvalidType
	}
	if !ft.IsFunc() {
		if !types.MayBeNull(ft) || ft.P {
			if t, ok := c.invokeOp(x, ft.NonNull(), want, sink); ok {
				return t
			}
			if st, ok := c.contextFuncSuper(ft.NonNull()); ok {
				// A class of a function type with context parameters,
				// whose invoke takes them from the context, as K2:
				// with(A()) { Test1()() } for a Test1 : context(A) () -> Unit.
				return c.invokeValue(x, st, want, sink)
			}
		} else if m, ok := x.Fun.(*syntax.Member); ok && m.Paren || c.opExtension(ft, "invoke", x.Args...) {
			// (a?.b)(v): invoke on a value that may be null, an
			// extension of a nullable receiver's, as tp() of a tp: A
			// for an operator fun <T> T.invoke() is.
			if t, ok := c.invokeOp(x, ft, want, sink); ok {
				return t
			}
		}
		if types.MayBeNull(ft) && !ft.P && c.invokeTakes(ft.NonNull(), x) {
			// s(1) for s: String? and an invoke of String's: the
			// invoke needs a safe call.
			c.unsafeInvoke(x.Fun, ft)
		} else if f := c.contextlessFun(ft.NonNull(), "invoke", x); f != nil {
			c.noContextArg(x.Fun.Pos(), f)
		} else if c.headerInvoke(ft) {
			// An invoke extension that the class whose header the code
			// is in declares, whose instance doesn't exist yet, as K2.
			c.errorf(x.Fun.Pos(), "INSTANCE_ACCESS_BEFORE_SUPER_CALL", "cannot access '<this>' before the instance has been initialized")
		} else if id, ok := x.Fun.(*syntax.Ident); ok && c.wrongInvokeReceiver(x, id.P, ft) {
			// Only invoke functions of other receivers.
		} else if constLit(x.Fun) && c.wrongInvokeReceiver(x, x.Fun.Pos(), ft) {
			// 1(1) with a String.invoke(Int), as K2, which resolves the
			// call of a constant to its invoke as it does a name's.
		} else if ok {
			// K2 resolves a name called as a function among functions
			// and the invoke of variables: one with no invoke is
			// unresolved. a.p() is FUNCTION_EXPECTED.
			c.errorf(id.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s (of type %s, which cannot be invoked as a function)", id.Name, ft)
		} else if m, ok := x.Fun.(*syntax.Member); ok && m == c.propCall {
			// (b.foo)() of a b.foo K2 resolves as b.foo(): its result's
			// invoke, unresolved.
			c.errorf(syntax.StartPos(m), "UNRESOLVED_REFERENCE", "unresolved reference 'invoke' on receiver of type '%s'", ft)
		} else if p, ok := invokeReceiver(x.Fun); ok {
			// K2 resolves the call of an expression that is not a name
			// or a constant to its invoke, unresolved.
			c.errorf(p, "UNRESOLVED_REFERENCE", "unresolved reference 'invoke' on receiver of type '%s'", ft)
		} else {
			c.errorf(x.Fun.Pos(), "FUNCTION_EXPECTED", "expression of type %s cannot be invoked as a function", ft)
		}
		c.args(x, nil)
		return types.InvalidType
	}
	if types.MayBeNull(ft) && !ft.P {
		if c.opExtension(ft, "invoke", x.Args...) {
			// An invoke extension of the nullable function type,
			// (() -> Unit)?.invoke(), as f.invoke().
			m := &syntax.Member{X: checked(x.Fun, ft), Name: "invoke"}
			m.P = x.Fun.Pos()
			x.Fun, x.Operator = m, true
			return c.call(x, want, sink)
		}
		c.unsafeInvoke(x.Fun, ft)
		if !ft.NonNull().IsFunc() {
			c.args(x, nil)
			return types.InvalidType
		}
		// As K2, which still resolves the function type's invoke, with
		// the errors of its type arguments and arguments.
		if len(x.TypeArgs) > 0 {
			c.errorf(x.TypeArgs[0].P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "no type arguments expected for 'invoke'")
			c.typeArgs(x)
			x.TypeArgs = nil
		}
		ft = ft.NonNull()
	}
	if x.Infix {
		// A function type's invoke isn't infix: 11 ext 11 for an ext:
		// Int.(Int) -> Unit.
		p := x.Fun.Pos()
		if m, ok := x.Fun.(*syntax.Member); ok {
			p = m.P
		}
		c.errorf(p, "INFIX_MODIFIER_REQUIRED", "'infix' modifier is required on 'invoke'")
	}
	rt := ft.NonNull()
	if x.Recv && !rt.IsExtFunc() {
		c.errorf(x.P, "NO_RECEIVER_ALLOWED", "no receiver can be passed to a value of type %s", ft)
		if rt.Contexts() == 0 && x.Names == nil {
			// As K2, which passes the receiver as invoke's first
			// argument all the same: each argument past its parameters
			// is TOO_MANY_ARGUMENTS, the 2 of 2.(f)(2) for an f: (Int) ->
			// Int.
			for i := rt.A.Len() - 1; i < len(x.Args); i++ {
				c.errorf(x.Args[i].Pos(), "TOO_MANY_ARGUMENTS", "too many arguments for 'invoke'")
			}
		}
		c.args(x, nil)
		return types.InvalidType
	}
	if x.Recv && c.wrongFunRecv(x, rt, x.Fun.Pos()) {
		return types.InvalidType
	}
	if c.contextInvokeErr(x, rt.Flex()) {
		// As K2, which resolves the call to invoke all the same.
		return rt.A.Get(rt.A.Len() - 1).T
	}
	if m, ok := x.Fun.(*syntax.Member); ok && m.Written && !x.Recv {
		// A property of an explicit receiver, a.foo() for a foo: B.() ->
		// Unit, is invoked with its receiver passed: a.foo(b), not the
		// implicit B, which (a.foo)() passes.
		c.implicitContexts(x, rt.Flex())
	} else if c.lambdaRecvArg(x, rt.Flex()) {
		if r := rt.A.List[rt.A.Len()-1].T; !r.HasParams() && !r.HasVars() {
			return r
		}
		return types.InvalidType
	} else if c.implicitArg(x, rt.Flex()) {
		c.args(x, nil)
		if r := rt.A.List[rt.A.Len()-1].T; !r.HasParams() && !r.HasVars() {
			return r
		}
		return types.InvalidType
	}
	x.Invoke = true
	c.useArity(rt.A.Len() - 1)
	if len(x.TypeArgs) > 0 {
		c.errorf(x.TypeArgs[0].P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "no type arguments expected for 'invoke'")
		x.TypeArgs = nil
	}
	if x.Names != nil {
		// Function types' parameter names are documentation only.
		// The arguments start with those of its context parameters and
		// receiver, passed as the call's above, which names don't name.
		names := funTypeNames(x.Fun)
		if names != nil {
			pre := rt.Contexts()
			if rt.IsExtFunc() {
				pre++
			}
			names = append(make([]string, pre), names...)
		}
		if c.funTypeNamedArgs(x, names, rt.A.Len()-1) {
			c.args(x, nil)
			if r := rt.A.List[rt.A.Len()-1].T; !r.HasParams() && !r.HasVars() {
				return r
			}
			return types.InvalidType
		}
		x.Names = nil
	}
	return c.resolve(x, methodCallees(rt.C.Methods["invoke"], func(*types.FunSym) types.Subst { return classSubst(rt) }), want, sink)
}

// wrongFunRecv reports, at p, call x of a value of function type rt with
// a receiver, which x passes as its first argument, if rt's receiver type
// doesn't take it: as K2, an inapplicable invoke, whatever the other
// arguments, r.(f)(b) or r.f(b) for an f: String.(Int) -> Unit and an
// Int r. It reports whether it did.
func (c *Checker) wrongFunRecv(x *syntax.Call, rt types.Type, p syntax.Pos) bool {
	if !rt.IsExtFunc() || len(x.Args) == 0 {
		return false
	}
	rp := rt.A.List[rt.Contexts()].T
	if rp.HasParams() || rp.HasVars() {
		return false
	}
	at := c.argTypes(x)[0]
	if at.K == types.Invalid || at.K == 0 || c.subtype(at, rp) {
		return false
	}
	if types.MayBeNull(at) && c.subtype(at.NonNull(), rp) {
		// i.f() of an i: Int? and an f: Int.() -> Unit: as K2, an
		// unsafe call.
		c.errorf(p, "UNSAFE_IMPLICIT_INVOKE_CALL", "reference has a nullable type '%s', use explicit '?.invoke()' to make a function-like call instead", at)
	} else {
		c.errorf(p, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "unresolved reference: invoke, which needs a receiver of type %s, not %s", rp, at)
	}
	c.args(x, nil)
	return true
}

// sam returns the single abstract method of an interface of the class
// path or a fun interface of the program, or nil if cls is not one.
func (c *Checker) sam(cls *types.ClassSym) *types.FunSym {
	if !cls.External && !cls.Fun {
		return nil
	}
	cls.Ensure()
	if !cls.Interface || cls.Missing || javaSealedInterface(cls) {
		return nil
	}
	return cls.SAM(findSAM)
}

// JavaSAM reports whether cls is a Java interface with a single abstract
// method, which a lambda converts to as to a fun interface.
func JavaSAM(cls *types.ClassSym) bool {
	if !cls.External || cls.KotlinName != "" {
		return false
	}
	cls.Ensure()
	return cls.Interface && !cls.Missing && !javaSealedInterface(cls) && cls.SAM(findSAM) != nil
}

// The methods of Object that interfaces may redeclare as abstract.
var objectMethods = map[string]bool{"equals(Ljava/lang/Object;)": true, "hashCode()": true, "toString()": true}

func findSAM(cls *types.ClassSym) *types.FunSym {
	ms := abstractMethods(cls)
	if len(ms) != 1 {
		return nil
	}
	if f := ms[0]; !f.Unsupported && len(f.TypeParams) == 0 && len(f.Params) <= types.MaxArity {
		return inheritedNullability(f)
	}
	return nil
}

// inheritedNullability returns f, a Java interface's method, with the
// nullability of a method of a Java superinterface that it overrides
// where its own types are platform types, as K2 enhances an override
// without annotations: J2's String foo(String x), overriding J's
// @NotNull String foo(@Nullable String x), takes a String? and returns
// a String. It returns f if it inherits none.
func inheritedNullability(f *types.FunSym) *types.FunSym {
	if f.Owner == nil || !isJavaClass(f.Owner) || f.Desc == "" {
		return f
	}
	out := f
	inherit := func(own, over types.Type) (types.Type, bool) {
		if !own.P || over.P || over.K == types.Invalid || over.K != own.K {
			return own, false
		}
		if over.N {
			return own.Nullable(), true
		}
		return own.NonNull(), true
	}
	f.Owner.Supertypes(func(s *types.ClassSym) bool {
		if s == f.Owner || !isJavaClass(s) {
			return true
		}
		for _, g := range s.Methods[f.Name] {
			if g.Static || len(g.Params) != len(f.Params) || g.Desc != f.Desc {
				continue
			}
			for j := range out.Params {
				if out.Params[j].Merged {
					continue
				}
				if t, ok := inherit(out.Params[j].Type, g.Params[j].Type); ok {
					if out == f {
						cp := *f
						cp.Params = slices.Clone(f.Params)
						out = &cp
					}
					v := *out.Params[j]
					v.Type = t
					out.Params[j] = &v
				}
			}
			if t, ok := inherit(out.Ret, g.Ret); ok && !f.MergedRet {
				if out == f {
					cp := *f
					cp.Params = slices.Clone(f.Params)
					out = &cp
				}
				out.Ret = t
			}
		}
		return true
	})
	return out
}

// abstractMethods returns the abstract methods of an interface and its
// superinterfaces, but those of Object and those a subinterface
// implements.
func abstractMethods(cls *types.ClassSym) []*types.FunSym {
	var out, all []*types.FunSym
	seen := map[string]bool{}
	cls.Supertypes(func(s *types.ClassSym) bool {
		if s.Name == "java/lang/Object" && s != cls {
			// Its methods aren't abstract, and they don't implement a
			// superinterface's: a Java interface's Object, which its
			// walk meets before the Kotlin fun interface K1 it extends,
			// doesn't hide K1's abstract equals.
			return true
		}
		// And the member extensions of the class path's: Compose's
		// MeasurePolicy's MeasureScope.measure.
		for _, methods := range []map[string][]*types.FunSym{s.Methods, s.ExtMethods} {
			for name, fs := range methods {
				for _, f := range fs {
					// A method of the class path by its parameter types, one
					// of the program, which has no descriptor yet, by their
					// number.
					key := name + f.Desc[:strings.IndexByte(f.Desc, ')')+1]
					arity := fmt.Sprintf("%s/%d", name, len(f.Params))
					if f.Desc == "" {
						key = arity
					}
					// A function type's invoke is overridden by any invoke with
					// as many parameters, whatever the descriptors: a suspend
					// function type's has the continuation too.
					if seen[key] || s.Func && seen[arity] {
						continue // overridden in a subinterface
					}
					seen[key] = true
					seen[arity] = true
					all = append(all, f)
					if f.Abstract && !objectMethods[key] {
						out = append(out, f)
					}
				}
			}
		}
		return true
	})
	if len(out) < 2 {
		return out
	}
	// Those a subinterface overrides with other parameter types, its
	// superinterface's type arguments: compare(a: String, b: String) of
	// an interface C : Comparator<String>.
	return slices.DeleteFunc(out, func(f *types.FunSym) bool {
		return slices.ContainsFunc(all, func(g *types.FunSym) bool { return narrows(g, f) })
	})
}

// narrows reports whether g overrides f, a method of a generic
// superinterface of g's, by the type arguments that g's interface gives
// it.
func narrows(g, f *types.FunSym) bool {
	if g.Name != f.Name || g.Ext != f.Ext || g.Static || f.Static || len(g.Params) != len(f.Params) || len(g.Contexts) != len(f.Contexts) || len(g.TypeParams) != len(f.TypeParams) ||
		g.Owner == nil || f.Owner == nil || g.Owner == f.Owner || len(f.Owner.TypeParams) == 0 || !g.Owner.IsSubclassOf(f.Owner) {
		return false
	}
	st, ok := superType(g.Owner.This(), f.Owner)
	if !ok {
		return false
	}
	sub := classSubst(st)
	same := func(p, q types.Type) bool {
		q = sub.Apply(q)
		if p.P || q.P {
			p, q = p.NonNull(), q.NonNull()
		}
		dp, ok := types.ParamDesc(p)
		dq, qok := types.ParamDesc(q)
		return ok && qok && dp == dq
	}
	for i, p := range f.Contexts {
		if !same(g.Contexts[i].Type, p.Type) {
			return false
		}
	}
	for i, p := range f.Params {
		if !same(g.Params[i].Type, p.Type) {
			return false
		}
	}
	return !f.Ext || same(g.Recv, f.Recv)
}

// superType returns class type t as its supertype of class target, as
// Checker.asSuper does, for classes whose supertypes are written with
// type arguments.
func superType(t types.Type, target *types.ClassSym) (types.Type, bool) {
	level, seen := []types.Type{t}, map[types.Type]bool{t: true}
	for i := 0; i < len(level); i++ {
		q := level[i]
		if q.C == target {
			return q, true
		}
		q.C.Ensure()
		sub := classSubst(q)
		for _, s := range q.C.Supers {
			if s = sub.Apply(s); s.K == types.Class && !seen[s] {
				seen[s] = true
				level = append(level, s)
			}
		}
	}
	return types.InvalidType, false
}

// checkFunInterface reports what kotlinc reports of a fun interface: it
// must have one abstract method, without type parameters or default
// values, and no abstract properties.
func (c *Checker) checkFunInterface(d *syntax.ClassDecl) {
	// As kotlinc, a member the interface declares is reported where it
	// is declared, an inherited one on the interface.
	own := map[*types.VarSym]bool{}
	for _, m := range d.Members {
		if p, ok := m.(*syntax.PropDecl); ok && p.Sym != nil && p.Sym.Abstract {
			own[p.Sym] = true
			c.errorf(p.P, "FUN_INTERFACE_CANNOT_HAVE_ABSTRACT_PROPERTIES", "fun interfaces cannot have abstract properties")
		}
	}
	props := false
	d.Sym.Supertypes(func(s *types.ClassSym) bool {
		for _, p := range s.Props {
			props = props || p.Abstract && !own[p]
		}
		return true
	})
	if props {
		c.errorf(d.P, "FUN_INTERFACE_CANNOT_HAVE_ABSTRACT_PROPERTIES", "fun interfaces cannot have abstract properties")
	}
	ms := abstractMethods(d.Sym)
	if len(ms) != 1 {
		c.errorf(d.P, "FUN_INTERFACE_WRONG_COUNT_OF_ABSTRACT_MEMBERS", "fun interfaces must have exactly one abstract method")
		return
	}
	f := ms[0]
	var decl *syntax.FunDecl
	for _, m := range d.Members {
		if fd, ok := m.(*syntax.FunDecl); ok && fd.Sym == f {
			decl = fd
		}
	}
	if len(f.TypeParams) > 0 {
		p := d.P
		if decl != nil && len(decl.TypeParams) > 0 {
			p = decl.TypeParams[0].P
		}
		c.errorf(p, "FUN_INTERFACE_ABSTRACT_METHOD_WITH_TYPE_PARAMETERS", "single abstract member cannot declare type parameters")
	}
	// As kotlinc's, a default value that the function declares, or that
	// an inherited one does at the fun modifier, but not one that an
	// override inherits or the substitution of a generic supertype's
	// function, whose parameters have none.
	inherited := decl == nil && f.Owner != d.Sym
	if inherited && f.Owner != nil && len(f.Owner.TypeParams) > 0 {
		return
	}
	for i, p := range f.Params {
		if decl != nil && i < len(decl.Params) && decl.Params[i].Default == nil {
			continue
		}
		if p.Default {
			pos := d.P
			if decl != nil && i < len(decl.Params) {
				pos = decl.Params[i].P
			} else if inherited {
				pos = d.FunP
			}
			c.errorf(pos, "FUN_INTERFACE_ABSTRACT_METHOD_WITH_DEFAULT_VALUE", "single abstract member cannot declare default values")
			break
		}
	}
}

// samTarget returns the abstract method of an interface type that a
// lambda passed for it converts to, and the function type the lambda has:
// a Java interface with a single abstract method, or a fun interface. As
// in Kotlin, other Kotlin interfaces aren't converted, as mockk's Answer,
// for which answers { ... } takes the function type overload.
func (c *Checker) samTarget(p types.Type) (*types.FunSym, types.Type) {
	if p.IsUnion() {
		// Sam | E takes a lambda for its primary type.
		p, _ = types.UnionParts(p)
	}
	t := p.NonNull()
	if t.K != types.Class {
		return nil, types.InvalidType
	}
	m := c.sam(t.C)
	if m == nil || !t.C.Fun && !(t.C.External && t.C.KotlinName == "") {
		return nil, types.InvalidType
	}
	sub := c.memberSubst(t, m.Owner)
	ps := make([]types.Type, len(m.Params))
	for i, q := range m.Params {
		ps[i] = lambdaParam(sub, q.Type)
		if q.Type.IsParam() && starBoundCycle(t, q.Type.Param()) {
			// As kotlinc's CANNOT_INFER_PARAMETER_TYPE: Function1<*, *>
			// of a Function1<A extends B, B extends A> gives its
			// lambda no type for an A.
			ps[i] = cyclicParamType
		}
	}
	if m.Ext {
		// A member extension: the lambda's receiver is its receiver.
		ps = append([]types.Type{lambdaParam(sub, m.Recv)}, ps...)
	}
	var ctx []types.Type // and its context parameters, its own
	for _, q := range m.Contexts {
		ctx = append(ctx, lambdaParam(sub, q.Type))
	}
	ps = append(ctx, ps...)
	ret := samRet(sub, m.Ret)
	var ft types.Type
	if m.Suspend {
		ft = c.u.ext.funcs.SuspendType(ps, ret)
	} else {
		ft = c.u.ext.funcs.Type(ps, ret)
	}
	if m.Ext || len(m.Params) > 0 && c.u.receiverSAMs.has(c, m.Owner) {
		ft = ft.WithReceiver()
	}
	return m, ft.WithContexts(len(ctx))
}

// samRet returns the result type of a SAM interface's method ret, for a
// function type of the interface sub substitutes in. As K2's
// buildSubstitutorWithUpperBounds, an in-projected argument stands for
// its type: a Producer<in String>'s lambda returns a String!, not an
// Any?.
func samRet(sub types.Subst, ret types.Type) types.Type {
	var inv types.Subst
	for p, a := range sub {
		if a.V == types.In {
			if inv == nil {
				inv = maps.Clone(sub)
			}
			inv[p] = types.Arg{V: types.Inv, T: a.T}
		}
	}
	if inv != nil {
		return inv.Apply(ret)
	}
	return sub.Apply(ret)
}

// cyclicParamType is the type samTarget gives a lambda's parameter for
// which a cycle of star-projected bounds leaves none (see
// starBoundCycle): an invalid type, which no other check makes definitely
// non-null, for checkLambda to report. B tells it from errorNotNull.
var cyclicParamType = types.Type{K: types.Invalid, D: true, B: true}

// starBoundCycle reports whether type parameter p of class type t's
// class is star-projected in t, and its first bound, through other
// star-projected parameters of the class, comes back to one of them.
func starBoundCycle(t types.Type, p *types.TypeParamSym) bool {
	ps := t.C.TypeParams
	if t.A == nil || t.A.Len() != len(ps) {
		return false
	}
	seen := map[*types.TypeParamSym]bool{}
	for p != nil && p.Owner == any(t.C) && p.Index < len(ps) && ps[p.Index] == p && t.A.Get(p.Index).V == types.Star {
		if seen[p] {
			return true
		}
		seen[p] = true
		if len(p.Bounds) == 0 {
			return false
		}
		if b := p.Bounds[0]; !b.IsParam() {
			// A bound that mentions a star-projected parameter of the
			// class in its arguments leaves none either: F of a
			// Function<?, ?> for F extends Map<String, E>, or of a G<?>
			// for F extends Comparable<F>.
			return b.Has(func(u types.Type) bool {
				if !u.IsParam() {
					return false
				}
				q := u.Param()
				return q.Owner == any(t.C) && q.Index < len(ps) && ps[q.Index] == q && t.A.Get(q.Index).V == types.Star
			})
		}
		p = p.Bounds[0].Param()
	}
	return false
}

// lambdaParam returns the type of a lambda's parameter for a parameter
// of type t of a method that sub substitutes in. Through a projection
// for t, the lambda takes Kotlin's captured type, which reads as the
// projection's type or, for a star, t's bound: a Consumer<*>'s lambda
// takes an Any?, and a Consumer<out CharSequence>'s a CharSequence.
func lambdaParam(sub types.Subst, t types.Type) types.Type {
	if t.IsParam() {
		if a, ok := sub[t.Param()]; ok && (a.V == types.Star || a.V == types.Out) {
			r := sub.Apply(t)
			if t.P {
				// A Java method's: EventListener<?>'s lambda takes an
				// Any!, EventListener<? extends CharSequence>'s a
				// CharSequence!.
				return r.Platform()
			}
			return r
		}
	}
	return sub.ApplyIn(t)
}

// samValue reports whether a function value of type t, not a lambda,
// converts to p, a Kotlin fun interface or a Java interface, as kotlinc
// converts one passed for it: collect(handler), for handler: suspend (T)
// -> Unit, passes a FlowCollector<T>. A null function value is a null
// interface, where p takes null. It returns the interface's method.
func (c *Checker) samValue(t, p types.Type) (*types.FunSym, bool) {
	pt := p.NonNull()
	if !samInterface(pt) || types.MayBeNull(t) && !types.AcceptsNull(p) || c.subtype(t, p) {
		return nil, false
	}
	m, ft := c.samTarget(pt)
	if m == nil {
		return nil, false
	}
	vt, ok := c.funcView(t, len(m.Params))
	if !ok {
		return nil, false
	}
	if m.Suspend && vt.NonNull().IsFunc() && !vt.NonNull().C.Suspend {
		ft = c.unsuspended(ft) // converted to the suspend type too: see samConverted
	}
	return m, m != nil && !m.Composable && !m.Ext && c.subtype(t.NonNull(), ft)
}

// samConverted converts checked function value a to fun interface p, of
// method m (see samValue): a value of a function type that isn't suspend,
// for a suspend method, after a suspend conversion (see suspendConverted).
func (c *Checker) samConverted(a syntax.Expr, m *types.FunSym, p types.Type) syntax.Expr {
	a = c.asFunc(a, m)
	if m.Suspend && !isSuspendFunc(a.Type()) {
		_, ft := c.samTarget(p)
		if types.MayBeNull(a.Type()) {
			ft = ft.Nullable()
		}
		a = c.suspendConverted(a, ft)
	}
	c.samImpls(p.C)
	ch := checked(a, p.NonNull())
	ch.SAM = m
	return ch
}

// funcView returns the function type that t is, or that a class type t
// or a type parameter's bound implements, with n parameters if n >= 0:
// an object : () -> Unit is a () -> Unit, and so is a T : () -> Unit,
// (Int) -> Unit. It reports false if t is neither.
func (c *Checker) funcView(t types.Type, n int) (types.Type, bool) {
	t = t.Flex()
	if t.IsFunc() {
		return t, true
	}
	if t.NonNull().K == types.TypeParam {
		for _, b := range t.NonNull().Param().Bounds {
			if s, ok := c.funcView(b, n); ok && (n < 0 || s.NonNull().A.Len() == n+1) {
				if types.MayBeNull(t) {
					s = s.Nullable()
				}
				return s, true
			}
		}
		return t, false
	}
	if t.NonNull().K != types.Class {
		return t, false
	}
	for _, s := range c.supertypes(t.NonNull()) {
		if s.IsFunc() && (n < 0 || s.A.Len() == n+1) {
			if types.MayBeNull(t) {
				s = s.Nullable()
			}
			return s, true
		}
	}
	return t, false
}

// asFunc returns checked value a as the function type its class
// implements (see funcView), which a SAM conversion wraps.
func (c *Checker) asFunc(a syntax.Expr, m *types.FunSym) syntax.Expr {
	if t := a.Type(); !t.Flex().IsFunc() {
		if ft, ok := c.funcView(t, len(m.Params)); ok {
			return checked(a, ft)
		}
	}
	return a
}

// funInterface reports whether t is a Kotlin fun interface type.
func funInterface(t types.Type) bool {
	if t.K != types.Class {
		return false
	}
	t.C.Ensure()
	return t.C.Fun
}

// samInterface reports whether a function value converts to an interface
// of type t: a Kotlin fun interface, or a Java interface.
func samInterface(t types.Type) bool {
	return funInterface(t) || t.K == types.Class && t.C.External && t.C.Interface && t.C.KotlinName == ""
}

// samArgs converts the function values a call passes for fun interfaces
// (see samValue).
func (c *Checker) samArgs(x *syntax.Call, ts []types.Type, param func(int) types.Type) {
	for i, a := range x.Args {
		if _, ok := a.(*syntax.Lambda); ok || i >= len(ts) {
			continue
		}
		if uninferredLambdaResult(a, ts[i]) {
			// select(if (b) null else { x -> }, null) for a Ticker?: K2
			// fixes select's variable to the fun interface, which the
			// lambda, a function type whose parameters it can't infer,
			// isn't (TypeVariablesInWrappedSamCall.kt). Not converted, so
			// it is the argument's mismatch.
			continue
		}
		if m, ok := c.samValue(ts[i], param(i)); ok {
			x.Args[i] = c.samConverted(a, m, param(i))
		}
	}
}

// uninferredLambdaResult reports whether argument a, of type t, is a
// call whose generic result is a function type with a parameter of an
// error type: a lambda passed for its type variable whose parameters it
// couldn't infer.
func uninferredLambdaResult(a syntax.Expr, t types.Type) bool {
	call, ok := a.(*syntax.Call)
	if !ok || call.Sym == nil || !call.Sym.Ret.IsParam() {
		return false
	}
	ft := t.NonNull()
	if !ft.IsFunc() {
		return false
	}
	ps, _, _ := funcParts(ft)
	return slices.ContainsFunc(ps, func(p types.Type) bool { return p.K == types.Invalid })
}

// argValue checks argument *arg for a parameter of type p of f (nil: no
// expected type). Lambdas may be SAM-converted (see samTarget): one
// converted to a fun interface whose method is composable is replaced by
// its object (see composableSAM). Other function values may be converted
// to suspend function types (see suspendConverted).
func (c *Checker) argValue(arg *syntax.Expr, p types.Type, f *types.FunSym) types.Type {
	a := *arg
	l, ok := a.(*syntax.Lambda)
	switch {
	case !ok:
		var t types.Type
		if call, ok := a.(*syntax.Call); ok && f != nil && samInterface(p.Flex().NonNull()) {
			// See ownParamArg.
			saved := c.samArg
			c.samArg = call
			t = c.value(a, p)
			c.samArg = saved
		} else {
			t = c.value(a, p)
		}
		if _, ok := c.suspendConstraint(nil, t, p, a); ok && f != nil {
			*arg = c.suspendConverted(a, p)
			return p
		}
		return t
	case f == nil:
		c.checkLambda(l, lambdaWant{ret: noWant, recover: true})
		return types.InvalidType
	default:
		if m, ft := c.samTarget(p); m != nil {
			if m.Composable && l.Anon {
				// As with kotlinc, an anonymous function isn't composable.
				t := c.value(l, noWant)
				ps, r, _ := funcParts(ft)
				args := make([]string, 0, len(ps)+1)
				for _, a := range append(ps, r) {
					args = append(args, a.String())
				}
				c.errorf(l.P, "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is %s but ComposableFunction%d<%s> was expected", t, len(ps), strings.Join(args, ", "))
				return types.InvalidType
			}
			if m.Composable && l.Ref != nil {
				// As kotlinc's plugin compiles it: the reference, of the
				// method's composable function type, which the caller
				// remembers, wrapped in the interface's SAM wrapper.
				if t := c.value(l, c.composableFuncType(ft)); t.K == types.Invalid {
					return t
				}
				*arg = c.samConverted(l, m, p)
				return p
			}
			if m.Composable {
				obj := c.composableSAM(l, m, ft, p)
				if obj == nil {
					c.unsupportedSAM(l)
					return types.InvalidType
				}
				*arg = obj
				return c.value(obj, p)
			}
			ps, r, _ := funcParts(ft)
			_, r, _ = c.checkLambda(l, lambdaWant{params: ps, known: true, recv: ft.E, ctx: ft.Contexts(), suspend: m.Suspend, ret: r, check: true, sam: true, samClass: p.C})
			l.SAM, l.Ret, l.T = m, r, p
			c.samRef(l)
			return p
		}
		if _, _, fn := funcParts(p); l.Ref != nil && fn {
			// Adapted to the parameter's function type: see unitRefVar.
			saved := c.adaptedRef
			c.adaptedRef = l
			defer func() { c.adaptedRef = saved }()
		}
	}
	return c.value(a, p)
}

// composableSAM returns the object expression that lambda l is, expected
// to be of fun interface type p, whose method m, of function
// type ft, is composable, as kotlinc's plugin compiles it: an object whose
// composable override of m has the lambda's body,
//
//	object : P { @Composable override fun m(params): R { body } }
//
// where a return from the lambda is one from m, and the lambda's value is
// m's. In m's body, this is the code around the lambda's (see samThis),
// or m's receiver, for a method that is an extension, which this@label of
// the lambda names too, and the names that the body doesn't declare are
// the code around's, not P's members (see ownCls), as are super's (see
// superTarget). A parameter that declares a supertype of m's parameter's
// type, as x: Any for a String, is of that type, as kotlinc's plugin
// compiles it: the method overrides m with a bridge (see
// syntax.FunDecl.SAMOverride). It returns nil if kc doesn't compile it
// so: if a parameter declares a type that isn't m's or a supertype.
//
// A destructured parameter, (a, b), is m's parameter whose components the
// body declares first (see destructureParams), and one named _ is m's
// parameter that the body can't name: they are named "<destructuredN>"
// and "<unusedN>", which codegen names $destruct$ and $unused$var$ in
// the checks that they aren't null, as kotlinc does.
func (c *Checker) composableSAM(l *syntax.Lambda, m *types.FunSym, ft, p types.Type) *syntax.ObjectExpr {
	ps, r, _ := funcParts(ft)
	var recv *types.Type
	if ft.E {
		recv, ps = &ps[0], ps[1:]
	}
	names := []string{}
	declared := slices.Clone(ps) // the types of the object's method's parameters
	bridged := false
	switch {
	case !l.Arrow && len(ps) == 1:
		names = append(names, "it")
	case len(l.Params) != len(ps):
		return nil
	default:
		for i, lp := range l.Params {
			if lp.Type != nil && lp.Names == nil {
				// x: T: m's own type, or, as kotlinc's plugin compiles
				// it, a supertype, which the object's method takes,
				// overriding m with a bridge.
				t := c.resolveType(lp.Type)
				switch {
				case t.K == types.Invalid || c.sameType(t, ps[i]):
				case c.subtype(ps[i], t):
					declared[i], bridged = t, true
				default:
					return nil
				}
			}
		}
		c.destructureParams(l)
		for _, lp := range l.Params {
			name := lp.Name
			if name == "_" && !lp.Quoted {
				c.temps++
				name = fmt.Sprintf("<unused%d>", c.temps)
			}
			names = append(names, name)
		}
	}
	ok := true
	var returns []*syntax.Jump
	var labeled []*syntax.This
	// shadowed: in a lambda of the same label; anon: in an anonymous
	// function, whose returns are its own.
	var walk func(n any, shadowed, anon bool)
	walk = func(n any, shadowed, anon bool) {
		syntax.Inspect(n, func(n any) bool {
			switch n := n.(type) {
			case *syntax.Lambda:
				if n.Anon || !shadowed && n.Label == l.Label && l.Label != "" {
					walk(n.Body, shadowed || !n.Anon, anon || n.Anon)
					return false
				}
			case *syntax.LocalFun, *syntax.ObjectExpr, *syntax.LocalClass:
				return false // their returns and this are their own
			case *syntax.This:
				if !shadowed && recv != nil && n.Label != "" && n.Label == l.Label {
					labeled = append(labeled, n)
				}
			case *syntax.Jump:
				switch {
				case n.Kind != syntax.RETURN:
				case n.Label == "":
					ok = ok && anon // an error, which m's would hide
				case !shadowed && n.Label == l.Label:
					returns = append(returns, n)
				}
			}
			return ok
		})
	}
	walk(l.Body, false, false)
	if !ok {
		return nil
	}
	for _, j := range returns {
		j.Label, j.LabelKind = "", syntax.LabelNone
	}
	for _, x := range labeled {
		x.Label = m.Name // the method's receiver's label
	}
	known := func(t types.Type) *syntax.TypeRef { return &syntax.TypeRef{P: l.P, Known: &t} }
	body := l.Body
	if (r.K != types.Unit || r.N) && len(body.Stmts) > 0 {
		// The lambda's value, its last expression, is returned.
		last := len(body.Stmts) - 1
		if s, ok := body.Stmts[last].(*syntax.ExprStmt); ok {
			if _, jump := s.X.(*syntax.Jump); !jump {
				ret := &syntax.Jump{Kind: syntax.RETURN, X: s.X}
				ret.P = syntax.StartPos(s.X)
				body.Stmts[last] = &syntax.ExprStmt{X: ret}
			}
		}
	}
	fd := &syntax.FunDecl{P: l.P, Name: m.Name, Body: body, Ret: known(r),
		Annotations: []syntax.Annotation{{P: l.P, Name: "androidx.compose.runtime.Composable"}}}
	fd.Override = true
	if recv != nil {
		fd.Recv = known(*recv)
	}
	for i, name := range names {
		fd.Params = append(fd.Params, &syntax.Param{P: l.P, Name: name, Type: known(declared[i])})
	}
	if bridged {
		fd.SAMOverride = m
	}
	cd := &syntax.ClassDecl{P: l.P, Anonymous: true, HasPrimary: true, SAM: true,
		Supers: []*syntax.SuperType{{Type: known(p.NonNull())}}, Members: []syntax.Decl{fd}}
	x := &syntax.ObjectExpr{Decl: cd}
	x.P = l.P
	return x
}

// composableSAMWant reports whether want is a fun interface whose method
// is composable.
func (c *Checker) composableSAMWant(want types.Type) bool {
	if want.K == types.Invalid || !samInterface(want.Flex().NonNull()) {
		return false
	}
	m, _ := c.samTarget(want.Flex().NonNull())
	return m != nil && m.Composable
}

// composableFuncType returns function type ft, of a fun interface's
// composable method, as a composable function type.
func (c *Checker) composableFuncType(ft types.Type) types.Type {
	ps, r, _ := funcParts(ft)
	t := c.u.ext.funcs.ComposableType(ps, r)
	if ft.E {
		t = t.WithReceiver()
	}
	return t.WithContexts(ft.Contexts())
}

// unsupportedSAM reports lambda l, converted to a fun interface whose
// method is composable, that composableSAM makes no object of: one that
// declares a parameter's type neither the method's nor a supertype of
// it, which kotlinc reports a mismatch of.
func (c *Checker) unsupportedSAM(l *syntax.Lambda) {
	c.unsupported(l.P, "compose", "lambdas converted to fun interfaces with composable functions that declare parameter types other than the function's or their supertypes are not supported")
}

// composableSAMLambda checks lambda l, expected to be of fun interface p,
// whose method m, of function type ft, is composable, where it isn't an
// argument whose place argValue can take: val l: Labeler = { ... }, or one
// passed to a generic function. It is composableSAM's object, which it
// checks and keeps in c.samObjs until placeSAMObjects puts it in l's place
// in the tree; l's body, now the object's method's, is left empty, so that
// what reads the tree before then doesn't see it, and its returns from
// the method, twice. A lambda checked again keeps its object.
func (c *Checker) composableSAMLambda(l *syntax.Lambda, m *types.FunSym, ft, p types.Type) types.Type {
	if _, ok := c.samObjs[l]; ok {
		return l.T
	}
	obj := c.composableSAM(l, m, ft, p)
	if obj == nil {
		c.unsupportedSAM(l)
		return types.InvalidType
	}
	c.value(obj, p)
	l.Body = &syntax.Block{P: l.Body.P}
	c.placeSAM(l, obj)
	l.T = p
	return p
}

// composableSAMRef checks reference l, passed to a generic function for
// a parameter of fun interface type p, whose method m, of function type
// ft, is composable: as argValue's, it is a composable reference, which
// samConverted wraps in the interface's SAM wrapper, kept in c.samObjs
// until placeSAMObjects puts it in l's place in the tree.
func (c *Checker) composableSAMRef(l *syntax.Lambda, m *types.FunSym, ft, p types.Type) {
	if _, ok := c.samObjs[l]; ok {
		return
	}
	if t := c.value(l, c.composableFuncType(ft)); t.K == types.Invalid {
		return
	}
	c.placeSAM(l, c.samConverted(l, m, p))
}

// placeSAM keeps x, the object or conversion that lambda l is, in
// c.samObjs, for placeSAMObjects to put in l's place in the tree.
func (c *Checker) placeSAM(l *syntax.Lambda, x syntax.Expr) {
	if c.samObjs == nil {
		c.samObjs = map[*syntax.Lambda]syntax.Expr{}
	}
	c.samObjs[l] = x
}

// samTrial infers the type arguments of fun interface p, whose method is
// composable, that the variables of system s leave to lambda l, passed
// for it: P { 1 } for a P<T> gives T Int. It checks a copy of l, as a
// lambda of the method's function type that s's other lambdas are, with
// a copy of s, and returns the type of the interface that the copy's
// variables are fixed to then, which s takes as l's type's lower bound.
// What the check does is undone, so that l is checked once, as its
// object's method (see composableSAMLambda); if the type still has
// variables, the check's errors are kept, as kotlinc reports them.
func (c *Checker) samTrial(s *system, l *syntax.Lambda, p types.Type, noSAM, varRet, exactRet bool) types.Type {
	pt := s.apply(p)
	var vars []*types.TypeParamSym
	pt.Has(func(u types.Type) bool {
		if u.K == types.TypeVar && s.isVar(u) {
			vars = append(vars, u.Param())
		}
		return false
	})
	// A variable that another such lambda gives too, as T of both(x:
	// P<T>, y: P<T>) in both({ 1 }, { 2 }), must be the same: in
	// both({ 1 }, { "" }) kotlinc infers a common supertype of their
	// results, which its plugin fails to compile.
	var same types.Type
	if slices.ContainsFunc(vars, func(v *types.TypeParamSym) bool { return c.samTrialVars[v] }) {
		t := s.clone()
		t.fixVarsIn(pt)
		same = t.apply(pt).Flex().NonNull()
	}
	lc := cloneTree(l)
	trial := s.clone()
	n, undo := len(c.errs), c.startTrial()
	if c.samTrials == nil {
		c.samTrials = map[*syntax.Lambda]bool{}
	}
	c.samTrials[lc] = true
	c.postponedLambda(trial, lc, p, noSAM, varRet, exactRet)
	delete(c.samTrials, lc)
	trial.fixVarsIn(pt)
	q := trial.apply(pt).Flex().NonNull()
	errs := slices.Clone(c.errs[n:])
	undo()
	if q.HasVars() || !trial.ok {
		c.errs = append(c.errs, errs...)
		return pt
	}
	if same.K != types.Invalid && !c.sameType(q, same) {
		return pt
	}
	s.sub(q, pt)
	if c.samTrialVars == nil {
		c.samTrialVars = map[*types.TypeParamSym]bool{}
	}
	for _, v := range vars {
		c.samTrialVars[v] = true
	}
	return q
}

// placeSAMObjects replaces the lambdas of c.samObjs that tree v, a
// statement or declaration, holds where an expression may be with their
// objects (see composableSAMLambda).
func (c *Checker) placeSAMObjects(v reflect.Value) {
	if len(c.samObjs) == 0 {
		return
	}
	c.file.NoLocals = false // the objects are object expressions
	seen := map[uintptr]bool{}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer:
			if v.IsNil() || v.Type().Elem().PkgPath() != posType.PkgPath() || seen[v.Pointer()] {
				return
			}
			seen[v.Pointer()] = true
			walk(v.Elem())
		case reflect.Interface:
			if v.IsNil() {
				return
			}
			if !v.CanInterface() {
				return // reached through an unexported field
			}
			if l, ok := v.Interface().(*syntax.Lambda); ok && v.CanSet() {
				if obj, ok := c.samObjs[l]; ok && reflect.TypeOf(obj).Implements(v.Type()) {
					v.Set(reflect.ValueOf(obj))
					delete(c.samObjs, l)
					return
				}
			}
			walk(v.Elem())
		case reflect.Slice:
			for i := range v.Len() {
				walk(v.Index(i))
			}
		case reflect.Struct:
			if v.Type().PkgPath() != posType.PkgPath() {
				return
			}
			for i := range v.NumField() {
				walk(v.Field(i))
			}
		}
	}
	walk(v)
}

// unplacedSAMObjects reports the lambdas of c.samObjs that placeSAMObjects
// found no place of, which kc doesn't compile.
func (c *Checker) unplacedSAMObjects() {
	ls := slices.SortedFunc(maps.Keys(c.samObjs), func(a, b *syntax.Lambda) int {
		return cmp.Or(cmp.Compare(a.P.Line, b.P.Line), cmp.Compare(a.P.Col, b.P.Col))
	})
	for _, l := range ls {
		c.unsupported(l.P, "compose", "lambdas converted to fun interfaces with composable functions are not supported here")
	}
	clear(c.samObjs)
}

// lambdaFits reports whether a lambda can be passed for a parameter of
// type p, judging by its number of parameters.
func (c *Checker) lambdaFits(l *syntax.Lambda, p types.Type) bool {
	t := p.NonNull()
	n := 0
	if l.Ref != nil && takesNothing(t) {
		// An unbound reference takes its receiver: property(Map.Entry<K, *>::key)
		// isn't property(KProperty0<V>). One that may be bound to a
		// companion doesn't, String?::toString.
		if _, ok := c.refRecvType(l.Ref); ok && !c.mayBindBuiltinCompanion(l.Ref) {
			return false
		}
	}
	switch {
	case wantsKProp(l, t) && t.C.Name != "kotlin/reflect/KCallable":
		fun, prop, known := c.refKinds(l)
		return !known || prop || !fun
	case t.K == types.TypeVar || t.K == types.TypeParam || t.K == types.Any || wantsKProp(l, t):
		return true // list += { }, MutableCollection<in T>.plusAssign(element: T)
	case l.Ref != nil && kcallable(t):
		fun, prop, known := c.refKinds(l)
		return !known || fun || !prop
	case l.Anon && t.IsSuspendFunc():
		return false // see anonWant
	case l.SuspendMod && t.IsFunc() && !t.IsSuspendFunc():
		// suspend { } is a suspend lambda whatever its expected type, so
		// it can't be passed for a function type that isn't suspend: of
		// foo(f: () -> Unit) and foo(f: suspend () -> Unit), foo(suspend
		// { }) calls the second, as in K2.
		return false
	case t.IsFunc():
		n = t.A.Len() - 1 - t.Contexts() // nor are its contexts
		if t.E {
			n-- // the receiver isn't declared
		}
	default:
		m, _ := c.samTarget(t)
		if m == nil || l.SuspendMod && !m.Suspend {
			return false
		}
		n = len(m.Params)
	}
	switch {
	case l.Ref != nil:
		return true // a reference takes the parameters it is given
	case l.Arrow:
		return len(l.Params) == n
	}
	return n <= 1
}

// declaredParamsFit reports whether the parameters of lambda l declared
// with types can take those of p, a function type, in system s: as in
// Kotlin, foo(1) { x: Int -> } doesn't call foo(a: Any, f: (Any) -> Int),
// nor baz(MyEnum1.X, { x: String -> }) fun <T1> baz(x: T1, y: (T1) -> Unit).
// Nor, of an interface a lambda converts to, its method's: of
// foo(OneParamLambda<*, *>) and foo(TwoParamLambda<*, *, *>), foo { i:
// Int -> i } calls neither (samConversions/
// starProjectedTypesAndExplicitLambdaParameters.kt).
func (c *Checker) declaredParamsFit(s *system, l *syntax.Lambda, p types.Type) bool {
	t := p.Flex().NonNull()
	if l.Ref != nil || !l.Arrow {
		return true
	}
	if !t.IsFunc() {
		if t.K != types.Class {
			return true
		}
		if m, ft := c.samTarget(t); m == nil || len(m.Params) != len(l.Params) || m.Ext || len(m.Contexts) > 0 {
			return true
		} else {
			t = ft.Flex().NonNull()
		}
	}
	var trial *system
	for i, d := range c.declaredParams(l, t, t.A.Len()-1) {
		a := t.A.Get(i)
		if d.K == types.Invalid || a.V != types.Inv || a.T.K == types.Invalid {
			continue
		}
		if !a.T.HasVars() {
			if !c.subtype(a.T, d) {
				return false
			}
			continue
		}
		if trial == nil {
			trial = s.clone()
		}
		if trial.sub(a.T, d); !trial.ok {
			return false
		}
	}
	return true
}

// takesNothing reports whether t is the type of a callable that takes no
// arguments: a KProperty0, a KMutableProperty0, a KFunction0 or a
// function type without parameters.
func takesNothing(t types.Type) bool {
	t = t.Flex().NonNull()
	switch {
	case t.K != types.Class:
		return false
	case t.IsFunc():
		return t.A.Len() == 1
	}
	switch t.C.Name {
	case "kotlin/reflect/KProperty0", "kotlin/reflect/KMutableProperty0", "kotlin/reflect/KFunction0":
		return true
	}
	return false
}

// kcallable reports whether t is kotlin.reflect.KFunction<R> or
// KCallable<R>, of which a function reference's KFunctionN is a subtype.
func kcallable(t types.Type) bool {
	t = t.Flex().NonNull()
	return t.K == types.Class && (t.C.Name == "kotlin/reflect/KFunction" || t.C.Name == "kotlin/reflect/KCallable")
}

func (c *Checker) lambdasFit(cd *candidate, x *syntax.Call) bool {
	if x.CL && x.Operator {
		// kotlinc resolves the operator of a collection literal in fewer
		// stages, taking its overloads to agree on their parameter
		// types: their lambdas don't choose between them.
		return true
	}
	for i, a := range x.Args {
		if l, ok := a.(*syntax.Lambda); ok {
			if p := cd.sys.apply(cd.params[i]); !c.lambdaFits(l, p) || !c.lambdaMayBe(cd, l, p) || !c.declaredParamsFit(cd.sys, l, p) {
				return false
			}
		}
	}
	return true
}

// lambdaMayBe reports whether lambda l, for a parameter of type p of
// candidate cd, can be of a function type that p allows, as kotlinc
// decides: f(TypeToken<String>(), { }) doesn't call f(type: TypeToken<C>,
// value: C), whose C is a String, and f<C>(TypeToken<C>(), { }) in code
// with a type parameter C doesn't either. Of a variable, it tries the
// known upper bounds with the function types of the arities l may have,
// suspend or not.
func (c *Checker) lambdaMayBe(cd *candidate, l *syntax.Lambda, p types.Type) bool {
	v := p.NonNull()
	if l.Ref != nil {
		return true
	}
	if v.K == types.TypeParam {
		// A type parameter of the code around, not the callee's.
		q := v.Param()
		return slices.Contains(cd.tparams, q) || cd.f.Owner != nil && slices.Contains(cd.f.Owner.TypeParams, q)
	}
	s := cd.sys
	if v.K != types.TypeVar || s.byVar[v.Param()] == nil {
		return true
	}
	tv := s.byVar[v.Param()]
	arities := []int{len(l.Params), len(l.Params) + 1} // and a receiver
	if !l.Arrow && !l.Anon {
		arities = []int{0, 1, 2} // it, and a receiver
	}
	// Its upper bounds, and its declared ones: invoke(table: T) for
	// T : Table doesn't take Foo { }.
	uppers := slices.Clone(tv.upper)
	for _, b := range tv.v.Bounds {
		if b = s.apply(b); !(b.K == types.Any && b.N) {
			uppers = append(uppers, b)
		}
	}
	for _, u := range uppers {
		if u = s.apply(u); u.HasVars() || u.K == types.Invalid {
			continue
		}
		fits := false
		for _, n := range arities {
			ps := make([]types.Type, n)
			for i := range ps {
				ps[i] = types.AnyType.Nullable()
			}
			// Of a function type, the subtype of all those of its arity.
			if c.subtype(c.u.ext.funcs.Type(ps, types.NothingType), u) || c.subtype(c.u.ext.funcs.SuspendType(ps, types.NothingType), u) {
				fits = true
				break
			}
			// Or a composable one, with the Compose plugin: content +=
			// { Tag() } for a MutableList<@Composable () -> Unit>.
			if c.u.compose && c.u.ext.funcs.ComposableClass(n) != nil && c.subtype(c.u.ext.funcs.ComposableType(ps, types.NothingType), u) {
				fits = true
				break
			}
		}
		if !fits {
			return false
		}
	}
	return true
}

// pendingLambda is a lambda argument for a parameter of type p.
type pendingLambda struct {
	l *syntax.Lambda
	p types.Type
	// scope is the call's, whose smart casts the lambda sees when it is
	// checked with the call it is an argument of: x's in x?.let { { f(x) } }.
	scope *scope
	// noSAM marks one passed for a parameter of the callee's own type
	// parameter's type, which it isn't converted for: see ownParamArg.
	noSAM bool
	// deferred marks a nested call's lambda that waits for a lambda
	// written before it: see afterOpenLambda.
	deferred bool
	// varRet marks one whose result is the callee's type parameter (see
	// lambdaWant.varRet).
	varRet bool
	// exactRet marks one passed for a Java SAM interface whose method's
	// result is a type argument that is the callee's own type parameter
	// (see callee.exactSAMResult).
	exactRet bool
	// lambdas are the lambdas being checked where the call is, which,
	// when the lambda is checked with an outer call's system after they
	// are, it is still nested in: it captures i of fm { i -> St { i } },
	// which St's lambda, inferred with fm's (see tailWantReady), is
	// checked after fm's is.
	lambdas []*syntax.Lambda
}

// afterOpenLambda reports whether call x, an argument whose inference
// merges into sink, comes after a lambda argument of the call sink is
// for whose parameters' types aren't given: takeMap({ it.f() },
// map.mapValues { it.value }).
func (c *Checker) afterOpenLambda(sink *system, x *syntax.Call) bool {
	return slices.ContainsFunc(sink.openLambdas, func(l *syntax.Lambda) bool { return before(l.Pos(), x.Pos()) })
}

// nestedInputs reports whether the lambdas of s, a call's, all have
// parameters whose types have variables of s within them but aren't
// variables: mapValues' Map.Entry<K, V>. kotlinc fixes the variables a
// lambda's parameters are first, in the order the lambdas are written,
// so a lambda written before the call, of a T : Any that only the call's
// lambda would infer, is analyzed first, with T's bound (KT-68570).
// map's T of (T) -> R is fixed ahead of it, from its receiver.
func (c *Checker) nestedInputs(s *system) bool {
	if len(s.lambdas) == 0 {
		return false
	}
	for _, pl := range s.lambdas {
		ins := c.inputs(s, pl)
		if len(ins) == 0 {
			return false
		}
		for _, p := range ins {
			if p = s.apply(p); p.K == types.TypeVar || !p.HasVars() && !p.HasParams() {
				return false
			}
		}
	}
	return true
}

// boundFirst reports whether lambda pl, of s, takes a parameter of a
// variable that kotlinc would fix before deferred lambdas run: one whose
// lower bounds are variables only lambdas infer, R of mapValues' result,
// with a proper upper bound that isn't Any?.
func (c *Checker) boundFirst(s *system, pl pendingLambda) bool {
	for _, p := range c.inputs(s, pl) {
		tv := s.unfixedVar(p)
		if tv == nil || slices.ContainsFunc(tv.lower, func(l types.Type) bool {
			// Nor one of a variable, as V of filter's Map<K, V>, that is
			// inferred without the lambdas.
			lv := s.unfixedVar(l)
			return lv == nil || slices.ContainsFunc(lv.lower, s.proper)
		}) {
			continue
		}
		if slices.ContainsFunc(append(slices.Clip(tv.upper), tv.v.Bounds...), func(u types.Type) bool { return s.proper(u) && !(u.K == types.Any && u.N) }) {
			return true
		}
	}
	return false
}

// inputs returns the parameter types a lambda will be checked with.
func (c *Checker) inputs(s *system, pl pendingLambda) []types.Type {
	pt := s.apply(pl.p)
	if !pt.Flex().IsFunc() && !pl.noSAM {
		if m, ft := c.samTarget(pt); m != nil {
			pt = ft
		}
	}
	ps, _, _ := funcParts(pt)
	return ps
}

// endsInLambda reports whether lambda l returns a lambda it ends with.
func endsInLambda(l *syntax.Lambda) bool {
	if l.Body == nil || len(l.Body.Stmts) == 0 {
		return false
	}
	es, ok := l.Body.Stmts[len(l.Body.Stmts)-1].(*syntax.ExprStmt)
	if !ok {
		return false
	}
	x := es.X
	if j, ok := x.(*syntax.Jump); ok && j.Kind == syntax.RETURN && j.Label != "" && j.X != nil {
		// return@func { b -> } at its end is its result too.
		x = j.X
	}
	_, ok = x.(*syntax.Lambda)
	return ok
}

// endsInPlainLambda reports whether lambda l ends with a lambda that
// isn't an anonymous function.
func endsInPlainLambda(l *syntax.Lambda) bool {
	if l.Body == nil || len(l.Body.Stmts) == 0 {
		return false
	}
	es, ok := l.Body.Stmts[len(l.Body.Stmts)-1].(*syntax.ExprStmt)
	if !ok {
		return false
	}
	f, ok := es.X.(*syntax.Lambda)
	return ok && !f.Anon
}

// markVarTailAnon notes the anonymous suspend function that lambda l, an
// argument whose result is a variable of its call, ends with, if any:
// K2 expects of it the non-suspend function type of a lambda whose
// result isn't known yet, () -> ???, which it doesn't fit, so it is a
// RETURN_TYPE_MISMATCH that gives the variable nothing (KT-58055): T of
// produce { suspend fun() {} } for a produce(arg: () -> T) can't be
// inferred.
func (c *Checker) markVarTailAnon(l *syntax.Lambda) {
	if !endsInLambda(l) {
		return
	}
	f, ok := l.Body.Stmts[len(l.Body.Stmts)-1].(*syntax.ExprStmt).X.(*syntax.Lambda)
	if !ok || !f.Anon || !slices.ContainsFunc(f.AnonMods, func(m syntax.Mod) bool { return m.Name == "suspend" }) {
		return
	}
	if c.varTailAnons == nil {
		c.varTailAnons = map[*syntax.Lambda]bool{}
	}
	c.varTailAnons[f] = true
}

// endsInAnonFun reports whether lambda l's result is an anonymous
// function with a block body: run { fun(): String { return "" } }.
func endsInAnonFun(l *syntax.Lambda) bool {
	if l.Body == nil || len(l.Body.Stmts) == 0 {
		return false
	}
	es, ok := l.Body.Stmts[len(l.Body.Stmts)-1].(*syntax.ExprStmt)
	if !ok {
		return false
	}
	f, ok := es.X.(*syntax.Lambda)
	return ok && f.Anon && !f.AnonExpr
}

// lambdaResultOpen reports whether a pending lambda's result is a variable
// without a known upper bound.
func (c *Checker) lambdaResultOpen(s *system, pl pendingLambda) bool {
	pt := s.apply(pl.p)
	if !pt.Flex().IsFunc() {
		if m, ft := c.samTarget(pt); m != nil {
			pt = ft
		}
	}
	_, r, ok := funcParts(pt)
	r = s.apply(r)
	return ok && r.K == types.TypeVar && s.upperHint(r).K == types.Invalid
}

// lambdaShaped reports whether lower bound t of a variable a lambda is
// passed for may give the lambda its type: a function type, a fun interface or
// a type parameter, not Int or Any, which the lambda's own type joins.
func (c *Checker) lambdaShaped(t types.Type) bool {
	u := t.Flex().NonNull()
	switch {
	case u.K == types.TypeParam || u.K == types.TypeVar || u.K == types.Invalid:
		return true
	case u.K != types.Class || u.C == nil:
		return false
	case u.IsFunc() || u.C.Func:
		return true
	}
	m, _ := c.samTarget(u)
	return m != nil
}

// runLambdas checks the lambdas pending in s. If readyOnly, it leaves
// those whose parameter types are not known yet.
func (c *Checker) runLambdas(s *system, readyOnly bool) {
	var rest []pendingLambda
	s.resolveCLAtomsBeforeLambdas()
	if !readyOnly {
		c.readyFirst(s)
	}
	// A lambda's tail call merges its own lambdas into s (see checkTail),
	// which run with the others: buildList's in run { one(buildList {
	// add(1) }) }.
	for i := 0; i < len(s.lambdas); i++ {
		pl := s.lambdas[i]
		var shape types.Type
		if tv := s.unfixedVar(s.apply(pl.p)); tv != nil && !readyOnly {
			if u, ok := s.funcUpper(tv, pl.l); ok {
				s.addUpper(tv, u)
				if u.HasVars() {
					// Another argument's inputs, with a result of its
					// own: the lambda has this type.
					shape = u
				}
			} else if u, ok := c.declaredShape(s, tv, pl); ok && !slices.ContainsFunc(append(tv.lower[:len(tv.lower):len(tv.lower)], tv.upper...), s.proper) {
				// The parameter types the lambdas for related variables
				// declare.
				shape = u
			}
		}
		// Not by Nothing alone, which null's Nothing? gives E of
		// f(arg: E?, fn: E) in f(null) { "" }: K2 builds the lambda's
		// function type, E := () -> String.
		// Nor by lower bounds no function type is, which the lambda's
		// own type joins: T of arrayOf<Int>().indexOf { } is Any, as in
		// K2. (An upper bound but Any, as an expected String, is its
		// type.)
		if tv := s.unfixedVar(s.apply(pl.p)); tv != nil && (slices.ContainsFunc(tv.lower, func(t types.Type) bool { return s.proper(t) && t.K != types.Nothing && c.lambdaShaped(t) }) ||
			slices.ContainsFunc(tv.upper, func(t types.Type) bool { return s.proper(t) && t.K != types.Nothing && t.Flex().K != types.Any })) && !ownLambda(s, tv, pl.l) {
			// A lambda passed for a variable takes its type once known:
			// list += { a, b -> } for MutableCollection<in T>'s T.
			if u, ok := s.refShape(tv, pl.l); ok {
				s.sub(u, s.apply(pl.p))
				shape = u
			} else {
				s.fix(tv)
			}
		}
		ready := true
		if readyOnly {
			for _, p := range c.inputs(s, pl) {
				ready = ready && s.known(p)
			}
			// A lambda it returns needs the result's expected type, which
			// the call it is an argument of may give: onCancellation?.let
			// { { cause, _, _ -> } } passed for a function type.
			ready = ready && !(endsInLambda(pl.l) && c.lambdaResultOpen(s, pl))
			// One passed for a variable without bounds waits for the call
			// it is an argument of, which may give it a function type.
			ready = ready && !((untypedParams(pl.l) || untypedResult(pl.l)) && s.openVar(pl.p))
			// So does a reference that may name several functions, which
			// it chooses by the function type the variable will have:
			// ::foo of val f: (Int) -> Unit = id(id(::foo)).
			ready = ready && !(pl.l.Ref != nil && s.openVar(pl.p) && len(c.refShapes(pl.l)) > 1)
		}
		if !ready {
			rest = append(rest, pl)
			continue
		}
		p := pl.p
		if tv := s.unfixedVar(s.apply(p)); tv != nil && !readyOnly {
			p = s.funcShape(tv, p)
			if shape.K != types.Invalid {
				p = shape
			}
		}
		if !readyOnly {
			c.fixRelated(s, pl)
		}
		saved, savedRef, savedLambdas := c.scope, c.adaptedRef, c.lambdas
		c.scope = pl.scope
		if n := len(c.lambdas); len(pl.lambdas) > n && slices.Equal(pl.lambdas[:n], c.lambdas) {
			c.lambdas = pl.lambdas
		}
		if _, _, fn := funcParts(pl.p); fn && pl.l.Ref != nil {
			c.adaptedRef = pl.l // see unitRefVar
		}
		c.postponedLambda(s, pl.l, p, pl.noSAM, pl.varRet, pl.exactRet)
		c.scope, c.adaptedRef, c.lambdas = saved, savedRef, savedLambdas
		if tv := s.unfixedVar(s.apply(pl.p)); tv != nil && shape.K != types.Invalid && s.unfixedVar(shape) == nil {
			// The lambda's type is below the variable too, as K2's
			// argument constraint: K of select(id { B() }, id { C() })
			// waits for the second's result.
			s.addLower(tv, shape)
		}
	}
	s.lambdas = rest
}

// lambdasReady reports whether runLambdas, with readyOnly, checks all the
// lambdas of s.
func (c *Checker) lambdasReady(s *system) bool {
	for _, pl := range s.lambdas {
		for _, p := range c.inputs(s, pl) {
			if !s.known(p) {
				return false
			}
		}
		if endsInLambda(pl.l) && c.lambdaResultOpen(s, pl) || (untypedParams(pl.l) || untypedResult(pl.l)) && s.openVar(pl.p) {
			return false
		}
	}
	return true
}

// tailWant is the result r expected of a lambda, with variables of the
// outer call's system outer, whose last statement is checked with the
// tail system sink (see checkTail).
type tailWant struct {
	sink, outer *system
	r           types.Type
	// sunk is set when outer is to be merged into the system of the call
	// that its call is an argument of (see Checker.lambdasSunk).
	sunk bool
}

// tailWantReady reports whether the result expected of the lambda that a
// call with system sys, of result ret, ends, makes the parameter types of
// the call's lambdas known, with the outer call's variables still unfixed:
// as kotlinc's postponed call in the outer system, St { it.length } that
// fm's lambda ends with, for fm's St<String, B>, takes S from String
// (KT-63654). The call is then inferred with the outer call's, not on its
// own as a builder's is.
func (c *Checker) tailWantReady(sink, sys *system, ret types.Type) bool {
	tw := c.tailWant
	if tw.sink == nil || tw.sink != sink || !tw.r.HasVars() || len(sys.lambdas) == 0 || !ret.HasVars() {
		return false
	}
	trial := tw.outer.clone()
	trial.lambdas = nil
	trial.merge(sys.clone())
	if trial.sub(ret, tw.r); !trial.ok {
		return false
	}
	return c.lambdasReady(trial)
}

// fixRelated fixes, before lambda pl is checked, the variables with
// proper bounds whose other bounds have the variables without any in its
// parameter types, as Kotlin does: listOf(bar<Char> { }, bar { }) fixes
// listOf's T to Inv<Char>.() -> Unit, from which the second bar's T, of
// its lambda's Inv<T> receiver, is Char.
func (c *Checker) fixRelated(s *system, pl pendingLambda) {
	var open []*types.TypeParamSym
	for _, p := range c.inputs(s, pl) {
		s.apply(p).Has(func(u types.Type) bool {
			if u.K == types.TypeVar && !s.known(u) {
				if tv := s.byVar[u.Param()]; tv != nil && !tv.fixed {
					open = append(open, u.Param())
				}
			}
			return false
		})
	}
	if len(open) == 0 {
		return
	}
	mentions := func(t types.Type) bool {
		return s.apply(t).Has(func(u types.Type) bool { return u.K == types.TypeVar && slices.Contains(open, u.Param()) })
	}
	// A bound with a variable another builder's lambda inferred isn't
	// proper here: K2 fixes that variable with the call, after this
	// lambda, so Q of select(buildList { add("") }, buildList { add(1)
	// }) has no proper bound before the second lambda, which is checked
	// with its own variable unfixed.
	// So is one of a lambda's result that such a lambda's call ends: R of
	// run { myBuildList { add("") } } in its place.
	built := func(t types.Type) bool {
		return t.Has(func(u types.Type) bool {
			if u.K != types.TypeVar {
				return false
			}
			o := s.byVar[u.Param()]
			return o != nil && o.built
		})
	}
	for _, tv := range s.vars {
		if tv.fixed || slices.Contains(open, tv.v) {
			continue
		}
		bounds := append(tv.lower[:len(tv.lower):len(tv.lower)], tv.upper...)
		if slices.ContainsFunc(bounds, s.proper) && slices.ContainsFunc(bounds, mentions) && !slices.ContainsFunc(bounds, built) {
			s.fix(tv)
		}
	}
}

// builtTail reports whether lambda l ends with a call whose builder's
// lambda inferred its variables (see tvar.built).
func (c *Checker) builtTail(l *syntax.Lambda) bool {
	if l.Body == nil || len(c.builtLambdas) == 0 {
		return false
	}
	x, ok := tailExpr(l.Body).(*syntax.Call)
	return ok && slices.ContainsFunc(x.Args, func(a syntax.Expr) bool {
		b, ok := a.(*syntax.Lambda)
		return ok && c.builtLambdas[b]
	})
}

// ownLambda reports whether lambda l, passed for variable tv, has the type
// that tv's proper bounds would give it: l takes no parameters, and the
// bounds are lower bounds of () -> X, or it declares the types of all its
// parameters, and they are lower bounds of function types taking as many.
// tv is then above the lambdas' own types, () -> Number & Comparable<*>
// for select({ 1 }, { 1f }) and (A) -> Any for select({ a: A -> a.toB() },
// { a: A -> a.toC() }), not the first's.
func ownLambda(s *system, tv *tvar, l *syntax.Lambda) bool {
	if typedParams(l) && !slices.ContainsFunc(append(slices.Clip(tv.lower), tv.upper...), func(t types.Type) bool {
		t = s.apply(t)
		if !t.HasVars() {
			t = t.Flex()
			m, _ := s.c.samTarget(t)
			return t.IsFunc() || t.IsSuspendFunc() || m != nil
		}
		return false
	}) {
		// Without a function type among the bounds to take inputs from.
		return true
	}
	if slices.ContainsFunc(tv.upper, s.proper) {
		return false
	}
	shape := noInputs
	if len(l.Params) > 0 {
		if l.Anon || untypedParams(l) {
			return false
		}
		shape = func(t types.Type) bool {
			return t.IsFunc() && !t.E && !t.IsSuspendFunc() && t.Contexts() == 0 && t.A.Len()-1 == len(l.Params)
		}
	}
	for _, t := range tv.lower {
		// null's Nothing? only makes the lambda's type nullable.
		if t = s.apply(t); !t.HasVars() && !shape(t) && t.K != types.Null && !(t.K == types.Nothing && t.N) {
			return false
		}
	}
	return true
}

// typedParams reports whether lambda l declares the types of all its
// parameters, of which it has some: K2 analyzes it on its own, its type
// a lower bound of the variable it is passed for, whatever the others.
func typedParams(l *syntax.Lambda) bool {
	return len(l.Params) > 0 && !l.Anon && l.Ref == nil && !untypedParams(l)
}

// refShape returns the function type, with a new variable for its result,
// that a callable reference passed for variable tv is resolved with, if
// tv's proper bounds are lower bounds that are function types taking the
// same inputs: as in Kotlin, the reference is then one of them, with a
// result of its own. A::toC of select(A::toB, A::toC) is toC(), not
// toC(x: Int), and select's K the common supertype of both references.
func (s *system) refShape(tv *tvar, l *syntax.Lambda) (types.Type, bool) {
	if l.Ref == nil || slices.ContainsFunc(tv.upper, s.proper) {
		return types.InvalidType, false
	}
	var shape types.Type
	for _, t := range tv.lower {
		if t = s.apply(t); t.HasVars() {
			continue
		}
		t = t.Flex()
		if !t.IsFunc() || shape.K != types.Invalid && !s.c.sameInputs(shape, t) {
			return types.InvalidType, false
		}
		shape = t
	}
	if shape.K == types.Invalid {
		return types.InvalidType, false
	}
	return s.openResult(shape, tv.pos), true
}

// sameInputs reports whether function types a and b take the same
// contexts, receiver and parameters.
func (c *Checker) sameInputs(a, b types.Type) bool {
	if a.E != b.E || a.Contexts() != b.Contexts() || a.IsSuspendFunc() != b.IsSuspendFunc() || len(a.A.List) != len(b.A.List) {
		return false
	}
	for i := range len(a.A.List) - 1 {
		if !c.sameType(a.A.List[i].T, b.A.List[i].T) {
			return false
		}
	}
	return true
}

// noInputs reports whether t is a function type without parameters or a
// receiver: () -> X, the type a lambda without parameters has on its own.
func noInputs(t types.Type) bool {
	return t.IsFunc() && !t.E && !t.IsSuspendFunc() && t.A.Len() == 1
}

// stubInference infers the variables of the parameter types of lambda l,
// its receiver's among them, that no proper type bounds, by checking l
// with them unfixed, as Kotlin's builder inference does: where the body
// uses a value of their types as another type, or another type's value
// as one of them, the subtyping (see subtype1 and system.sub) constrains
// the variable instead of failing. build { yield(x) } gives Buildee<T>'s
// T the type of x, consume(materialize()) the type consume takes, val b:
// Buildee<X> = this X, and suspendCancellableCoroutine { cont ->
// cont.resume(x) } the type of x. The generic calls in l whose variables
// they relate to are inferred with them (see joinRun), and a candidate
// whose constraints contradict the ones recorded so far isn't applicable
// (see stubRun.add). A member of a value of one of their types fixes the
// variable to what those constraints give (see fixedStub), and the value
// a lambda returning Unit ends with makes it Unit (see stubTail). The
// rules are those of K2's PCLA (see pcla.go). The check is l's only one:
// its tree and errors are kept, and once the variables are inferred
// pclaCommit writes what they were inferred as into the types the check
// gave the tree. With keep set stubInference returns the run that keeps
// the check, for that commit; otherwise the run is kept for when l's
// turn comes (see pclaKeep).
func (c *Checker) stubInference(s *system, l *syntax.Lambda, params []types.Type, ft types.Type, keep bool) *stubRun {
	if c.nothingTail {
		// The value of a lambda's nothingTail: its variables aren't
		// inferred from l, but are Nothing.
		c.nothingTail = false
		s.nothingFix = true
		return nil
	}
	// As in K2, a lambda whose parameter is a variable itself, (T) ->
	// Entry<T> or T.() -> Unit, isn't checked with it unfixed: it waits
	// for the variable, which the call's lambdas with a parameter type
	// that has it, Scope<T>.() -> Unit, are checked first to infer.
	bare := func(ps []types.Type) bool {
		found := false
		for _, p := range ps {
			switch q := s.apply(p); {
			case !q.HasVars():
			case q.Flex().K == types.TypeVar && s.isVar(q.Flex()):
				found = true
			default:
				return false
			}
		}
		return found
	}
	lambdaParams := func(pl pendingLambda) ([]types.Type, types.Type, bool) {
		pft := s.apply(pl.p)
		if !pft.Flex().IsFunc() {
			if m, f := c.samTarget(pft); m != nil {
				pft = f
			}
		}
		ps, _, ok := funcParts(pft)
		return ps, pft, ok
	}
	typed := false
	if bare(params) {
		// Unless another of the call's lambdas declares the types of
		// its parameters, which bound the variable: takeLambdas({ it },
		// { x: Int -> x }) for a (T) -> Unit and an (R) -> Unit, T : R.
		// They are then checked together, as before.
		for _, pl := range s.lambdas {
			ps, _, ok := lambdaParams(pl)
			typed = typed || pl.l != l && ok && bare(ps) && len(pl.l.Params) > 0 && !slices.ContainsFunc(pl.l.Params, func(p *syntax.LambdaParam) bool { return p.Type == nil })
		}
	}
	if bare(params) && !typed {
		for _, pl := range s.lambdas {
			ps, pft, ok := lambdaParams(pl)
			if pl.l == l || !ok || bare(ps) || !slices.ContainsFunc(ps, func(p types.Type) bool { return s.apply(p).HasVars() }) {
				continue
			}
			if _, done := c.pclaKept[pl.l]; !done {
				saved := c.scope
				c.scope = pl.scope
				c.stubInference(s, pl.l, ps, pft, false)
				c.scope = saved
			}
		}
		return nil
	}
	group := []stubLambda{{l, params, ft, c.scope}}
	vars := c.stubVars(s, params, nil)
	if rl := resultLambda(l); len(vars) == 0 && rl != nil && !c.subAtoms[rl] {
		// Only the lambda that l returns has them: R of b { v -> {
		// add(v) } } for b(f: (Int) -> (MutableList<R>.() -> Unit)),
		// which K2 infers from it as a postponed lambda of the call.
		if _, ret, ok := funcParts(ft); ok {
			if rps, _, ok := funcParts(s.apply(ret)); ok {
				vars = c.stubVars(s, rps, nil)
			}
		}
	}
	if !stubbable(s, group[0]) || len(vars) == 0 {
		return nil
	}
	// The call's other lambdas whose parameter types have the variables
	// are checked with them unfixed too, as in Kotlin, before any is
	// fixed: parallelBuild({ consumeBase(it) }, { consumeDerived(it) })
	// gives PTV both upper bounds.
	for _, pl := range s.lambdas {
		pft := s.apply(pl.p)
		if !pft.Flex().IsFunc() {
			if m, f := c.samTarget(pft); m != nil {
				pft = f
			}
		}
		ps, _, ok := funcParts(pft)
		if ok && bare(ps) && !typed {
			continue
		}
		if pl.l == l || !ok || !slices.ContainsFunc(ps, func(p types.Type) bool {
			return s.apply(p).Has(func(u types.Type) bool { return u.K == types.TypeVar && slices.Contains(vars, u.Param()) })
		}) {
			continue
		}
		sl := stubLambda{pl.l, ps, pft, pl.scope}
		if !stubbable(s, sl) {
			return nil
		}
		group = append(group, sl)
		vars = c.stubVars(s, ps, vars)
	}
	// As in Kotlin, the lambdas' other variables are stubs too, whatever
	// else bounds them: emit2(get()) in a Foo<K1, K2>.() -> Unit, where
	// emit1(x) bounded K1, gives K2 K1.
	for _, sl := range group {
		vars = c.boundVars(s, sl.params, vars)
	}
	// So are those of the parameter types of the lambda that l returns,
	// which it is checked for: B of func { a -> { b -> } } for
	// func(lambda: (Container<A>) -> (Container<B>) -> Unit).
	if _, ret, ok := funcParts(ft); ok && endsInLambda(l) {
		if rps, _, ok := funcParts(s.apply(ret)); ok {
			vars = c.stubVars(s, rps, vars)
		}
	}
	if c.stubs == nil {
		c.stubs = map[*types.TypeParamSym]*stubRun{}
	}
	r := &stubRun{s: s, vars: vars, depth: c.stubDepth}
	c.stubDepth++
	defer func() { c.stubDepth-- }()
	for _, v := range vars {
		c.stubs[v] = r
	}
	// As in K2, a lambda's errors with the variables unfixed don't end
	// its analysis: the variables are inferred from the constraints it
	// recorded, and the errors reported where they are. But a lambda whose only errors are ambiguous
	// calls, as Entry(it) whose constructors the unfixed variables make
	// ambiguous, takes the variables from the others: what it recorded
	// is dropped. And a call that fails the shared system (see
	// pclaFailedCall) leaves them uninferred.
	clean := false
	for _, sl := range group {
		nc, nj, ne := len(r.cons), len(r.joined), len(r.extra)
		ok, ambiguous, errs := c.stubCheck(s, sl, r)
		for _, e := range errs {
			pclaLogf("PCLA %s first check: %s: %s\n", sl.l.P, e.Pos, e.Msg)
		}
		if pclaStats != "" {
			how := "clean"
			switch {
			case ambiguous:
				how = "ambiguous"
			case r.failed.Line > 0:
				how = "poisoned"
			case !ok:
				how = "errors"
			}
			fs := c.pclaFeatures(sl.l, r, len(group))
			if _, ret, _ := funcParts(sl.ft); s.apply(ret).HasVars() {
				fs = strings.TrimPrefix(fs+",ret-vars", ",")
			}
			c.pclaStat("lambda", sl.l.P, fmt.Sprint(r.depth), fs, how)
		}
		if ambiguous && len(r.cons) == nc && len(r.joined) == nj && len(r.extra) == ne {
			// It recorded nothing: what the ambiguous calls did is
			// dropped where they are (see call). Its check is kept,
			// with its errors.
			continue
		}
		if r.failed.Line > 0 {
			clean = false
			break
		}
		clean = true
	}
	for _, v := range append(vars, r.extra...) {
		delete(c.stubs, v)
	}
	if !clean && !r.demanded {
		// No lambda gave the variables anything, or one poisoned the
		// system: they stay uninferred. Not once a member fixed one on
		// demand, as K2 does: the variables are then inferred from what
		// was recorded, and the check that counts reports what
		// disagrees with them where it is, constrain(Interloper) after
		// provide().memberFunction() fixed OTv to ScopeOwner.
		if len(r.checks) == 0 {
			return nil
		}
		// The checks are kept, with the variables uninferred.
		return c.pclaKeep(r, l, keep)
	}
	useful, trial, ok := r.solve()
	if pclaDebug && ok {
		pclaLogf("PCLA %s solved:\n", l.P)
		trial.pclaDump()
	}
	if ok {
		for _, k := range useful {
			if slices.ContainsFunc(r.recvEq, func(eq [2]types.Type) bool { return k[0] == eq[0] || k[1] == eq[0] }) {
				continue
			}
			s.sub(k[0], k[1])
		}
		for _, eq := range r.recvEq {
			s.sub(eq[0], eq[1])
			s.sub(eq[1], eq[0])
		}
		for _, v := range vars {
			if tv := s.byVar[v]; tv != nil {
				tv.built = true
			}
		}
		if c.builtLambdas == nil {
			c.builtLambdas = map[*syntax.Lambda]bool{}
		}
		c.builtLambdas[l] = true
		if pclaStats != "" {
			// Where the call's system, with the constraints that say
			// something, gives a variable another type than the shared one.
			probe := s.clone()
			for _, v := range vars {
				probe.fixVarsIn(types.VarType(v))
				if a, b := probe.vals[v].T, trial.vals[v].T; a != b {
					c.pclaStat("value-differs", l.P, v.Name, fmt.Sprint(b), fmt.Sprint(a))
				}
			}
		}
	}
	if len(r.checks) == 0 {
		return nil
	}
	// Not solved, the constraints disagree: solved is nil, and the
	// call's system alone gives its variables.
	r.solved = trial
	return c.pclaKeep(r, l, keep)
}

// pclaKeep returns r, whose lambdas' checks are kept, for the commit of
// l's if keep is set. The checks of the call's other lambdas, and of the
// lambda of an if's or a when's branch (see openLast), are kept for when
// their turn comes (see postponedLambda).
func (c *Checker) pclaKeep(r *stubRun, l *syntax.Lambda, keep bool) *stubRun {
	for _, k := range r.checks {
		if k.l != l || !keep {
			if c.pclaKept == nil {
				c.pclaKept = map[*syntax.Lambda]*stubRun{}
			}
			if o := c.pclaKept[k.l]; o != nil && o != r {
				// Checked again with the variables unfixed: this check
				// counts.
				o.checks = slices.DeleteFunc(o.checks, func(p pclaCheck) bool { return p.l == k.l })
			}
			c.pclaKept[k.l] = r
		}
	}
	if !keep {
		return nil
	}
	return r
}

// stubLambda is a lambda that stubInference checks, for a function type ft
// with parameter types params, in scope.
type stubLambda struct {
	l      *syntax.Lambda
	params []types.Type
	ft     types.Type
	scope  *scope
}

// stubbable reports whether stubInference can check sl.
func stubbable(s *system, sl stubLambda) bool {
	// As in Kotlin, a receiver whose type is a variable has no members to
	// call: generate { consume(it) } for T.() -> Unit.
	k := sl.ft.Flex().Contexts()
	return sl.l.Ref == nil && !(sl.ft.Flex().E && len(sl.params) > k && s.isVar(sl.params[k]))
}

// stubVars returns vars with the variables of s in params that nothing
// bounds by a proper type added: only other variables, as T of
// selectBuildee<T>(build { yield(x) }, build {}) bounds each build's PTV.
func (c *Checker) stubVars(s *system, params []types.Type, vars []*types.TypeParamSym) []*types.TypeParamSym {
	// As in kotlinc, a variable that bounds one of them and has proper
	// constraints of its own is fixed first, and bounds it by a proper
	// type then: two(Parent()) { it.put(Child()) } for two(a: A, lambda:
	// (Container<B>) -> Unit) with B : A is a B of Parent, not of Child.
	bounded := func(tv *tvar) bool {
		proper := func(t types.Type) bool { return s.proper(s.apply(t)) }
		return slices.ContainsFunc(tv.lower, proper) || slices.ContainsFunc(tv.upper, proper) || len(tv.lits) > 0
	}
	// fixBound fixes a bounded variable among tv's upper bounds, or
	// theirs: A, then B, for a C : B, B : A.
	var fixBound func(tv *tvar, depth int) bool
	fixBound = func(tv *tvar, depth int) bool {
		if depth > 8 {
			return false
		}
		for _, b := range tv.upper {
			bv := s.unfixedVar(b)
			if bv == nil || bv == tv || c.stubs[bv.v] != nil {
				continue
			}
			if bounded(bv) || fixBound(bv, depth+1) && bounded(bv) {
				s.fixVarsIn(types.VarType(bv.v))
				if s.unfixedVar(b) == nil {
					return true
				}
			}
		}
		return false
	}
	for _, p := range params {
		s.apply(p).Has(func(u types.Type) bool {
			if tv := s.unfixedVar(u.NonNull()); tv != nil && !bounded(tv) && c.stubs[tv.v] == nil {
				fixBound(tv, 0)
			}
			return false
		})
	}
	for _, p := range params {
		s.apply(p).Has(func(u types.Type) bool {
			tv := s.unfixedVar(u.NonNull())
			if tv != nil && !slices.ContainsFunc(tv.lower, s.proper) && !slices.ContainsFunc(tv.upper, s.proper) && len(tv.lits) == 0 && c.stubs[tv.v] == nil && !slices.Contains(vars, tv.v) {
				vars = append(vars, tv.v)
			}
			return false
		})
	}
	return vars
}

// boundVars returns vars with the unfixed variables of s in params that
// aren't stubs already.
func (c *Checker) boundVars(s *system, params []types.Type, vars []*types.TypeParamSym) []*types.TypeParamSym {
	for _, p := range params {
		s.apply(p).Has(func(u types.Type) bool {
			if tv := s.unfixedVar(u.NonNull()); tv != nil && c.stubs[tv.v] == nil && !slices.Contains(vars, tv.v) {
				vars = append(vars, tv.v)
			}
			return false
		})
	}
	return vars
}

// stubCheck checks sl for stubInference, and reports whether it checks
// without errors, whether its errors are all ambiguous calls, and their
// messages. They and the types the check gives the tree are
// discarded, and what it changes outside sl's lambda undone. A result type
// with r's variables takes the lambda's: (A<T, T>) -> A<T, T> gives T from
// { it.convert() }.
func (c *Checker) stubCheck(s *system, sl stubLambda, r *stubRun) (clean, ambiguous bool, errs []*syntax.Error) {
	ps := make([]types.Type, len(sl.params))
	for i, p := range sl.params {
		ps[i] = s.apply(p)
	}
	n, a, checked, saved := len(c.errs), c.ambiguities, c.checked, c.scope
	c.checked, c.scope = maps.Clone(checked), sl.scope
	ft := sl.ft
	w := lambdaWant{params: ps, known: true, recv: ft.Flex().E, ctx: ft.Flex().Contexts(), suspend: isSuspendFunc(ft), composable: isComposableFunc(ft), ret: noWant}
	_, ret, _ := funcParts(ft)
	ret = s.apply(ret)
	ours := func(u types.Type) bool { return u.K == types.TypeVar && c.stubs[u.Param()] == r }
	switch {
	case !ret.HasVars():
		w.ret, w.check = ret, true
	case s.unitBound(ret) || s.upperHint(ret).K == types.Unit:
		w.ret = types.UnitType
	case c.onlyStubs(ret) && ret.K != types.TypeVar && ret.Has(ours):
		// As in Kotlin, a result type of the stubs, Foo<K1>, is what the
		// call the lambda ends with is expected to return: the variables
		// of myBuilder2 { add("") }'s Foo<K2> are then K1's.
		w.ret = ret
	}
	np, nd := len(r.postponed), len(r.defers)
	w.stars = starParams(ft)
	c.pclaRuns = append(c.pclaRuns, r)
	r.checking = append(r.checking, sl.l)
	_, bt, _ := c.checkLambda(sl.l, w)
	r.checking = r.checking[:len(r.checking)-1]
	// The check is kept until the variables are inferred.
	c.pclaRuns = c.pclaRuns[:len(c.pclaRuns)-1]
	r.checks = append(r.checks, pclaCheck{l: sl.l, errs: slices.Clone(c.errs[n:]), w: w, bt: bt,
		postponed: slices.Clone(r.postponed[np:]), defers: slices.Clone(r.defers[nd:])})
	clean = len(c.errs) == n
	ambiguous = !clean && c.ambiguities-a == len(c.errs)-n
	// So does one with the call's other variables, for a result of the
	// stubs: MyPair<BV, IRR> of build's (Controller<BK>) -> MyPair<BV,
	// IRR> gives BV the BK of c.foo { c.get() }'s MyPair<BK, T3>.
	unfixed := func(u types.Type) bool { return u.K == types.TypeVar && s.isVar(u) }
	// Not only a clean one's, as in K2: TargetType() that a lambda with
	// an unresolved member ends with is below its result's variable.
	invalid := func(u types.Type) bool { return u.K == types.Invalid }
	if (clean || !ambiguous && r.failed.Line == 0 && !bt.Has(invalid)) && bt.K != types.Invalid && bt.K != types.Unit && (ret.Has(ours) || ret.Has(unfixed) && bt.Has(ours)) {
		r.cons = append(r.cons, [2]types.Type{bt, ret})
	}
	errs = slices.Clone(c.errs[n:])
	c.errs, c.checked, c.scope = c.errs[:n], checked, saved
	return clean, ambiguous, errs
}

// poisonedRecv records a call f() at p of an extension on the receiver r
// of a builder lambda that is being checked, for its commit (see
// pclaCommit): as in K2, once a call has failed the shared constraint
// system of the builder's calls (see pclaFailedCall), every later call of
// an extension on the receiver, of the builder's type with its variables,
// adds constraints to it and is inapplicable
// (UNRESOLVED_REFERENCE_WRONG_RECEIVER). A member of the builder's type,
// add(arr) in buildList, still resolves. The lambda has an error already,
// so this rejects nothing kotlinc compiles.
func (c *Checker) poisonedRecv(r *implicitRecv, t types.Type, x *syntax.Call, id *syntax.Ident) {
	l, ok := r.owner.(*syntax.Lambda)
	if !ok || c.pclaRun() == nil || !slices.Contains(c.pclaRun().checking, l) {
		return
	}
	if !c.memberFun(t, id.Name, x) && !c.hasFunProp(t, id.Name, x) {
		if c.pclaPoisoned == nil {
			c.pclaPoisoned = map[*syntax.Lambda][]pclaRecvCall{}
		}
		c.pclaPoisoned[l] = append(c.pclaPoisoned[l], pclaRecvCall{id.P, id.Name, t})
	}
}

// stubRun is a check of stubInference's: the system of the call whose
// lambda it checks, the variables it infers, and the constraints recorded
// on them.
type stubRun struct {
	s    *system
	vars []*types.TypeParamSym
	cons [][2]types.Type
	// joined are the systems of the calls in the lambda that joined the
	// run (see join), whose variables are stubs too.
	joined []*system
	extra  []*types.TypeParamSym
	// demanded is set once a member of a value of one of the stubs fixed
	// it to what the constraints so far give (see fixedStub), as K2
	// fixes a variable on demand: what the lambda does after it is
	// checked with that type.
	demanded bool
	// fixed are the variables fixed on demand so far.
	fixed map[*types.TypeParamSym]bool
	// initLambdas are the lambdas of the run's lambdas that initialize
	// locals declared without a type, by the run's lambda they are in
	// (see pclaInitLambda).
	initLambdas map[*syntax.Lambda][]*syntax.Lambda
	// depth is the number of runs r is nested in.
	depth int
	// forks are the system's forks over r's variables alone (see
	// system.stubFork), which fixAll resolves.
	forks []fork
	// checks are the checks of r's lambdas, kept until r's variables
	// are fixed (see pclaCommit), and solved the shared system they
	// were inferred in. postponed are the systems that finished in the
	// lambdas, whose fixups run again with the variables inferred, and
	// defers what the check decides again then.
	checks []pclaCheck
	solved *system
	// failed is where a call failed the shared system, if one did (see
	// pclaFailedCall).
	failed syntax.Pos
	// opsFailed is where a call on the builder's receiver that no
	// extension takes failed the shared system for the synthetic calls
	// after it, if one did (see pclaWrongReceiver).
	opsFailed syntax.Pos
	postponed []*system
	defers    []func(types.Subst)
	// subs are what the variables of the lambdas in r's whose checks
	// were kept were inferred as, in terms of r's variables, and handed
	// those variables: r's commit writes them.
	subs   []types.Subst
	handed []*types.TypeParamSym
	// checking are the lambdas whose check with the variables unfixed is
	// under way.
	checking []*syntax.Lambda
	// recvEq are the variables that an extension called on the lambda's
	// receiver ties by an invariant argument of the receiver's type to a
	// type the other calls' constraints contradict, with that type: K2
	// infers the builder's call with it (see pclaRecvMismatch).
	recvEq [][2]types.Type
}

// joinRun returns the run that s, a call's system about to complete in a
// check of stubInference's, joins, if any: one whose stubs a variable of s
// is related to, by its bounds or by the run's constraints. As in Kotlin,
// such a call isn't inferred on its own, but with the builder's
// variables: f(DifferentType()) for f<E>(Buildee<out E>, E) on a
// Buildee<PTV> that yield(TargetType()) bounds gives E their common
// supertype, not PTV an upper bound DifferentType.
func (c *Checker) joinRun(s *system) *stubRun {
	if len(c.stubs) == 0 {
		return nil
	}
	// Of nested builders' runs, the innermost: its variables are fixed
	// first, and the outer run then joins the call's check with them
	// fixed, select(this@build.get(), get()) in build { build2 { } }.
	var r *stubRun
	isStub := func(u types.Type) bool {
		if u.K == types.TypeVar && s.byVar[u.Param()] == nil && c.stubs[u.Param()] != nil {
			if q := c.stubs[u.Param()]; r == nil || q.depth > r.depth {
				r = q
			}
		}
		return false
	}
	ours := func(u types.Type) bool { return u.K == types.TypeVar && s.isVar(u) }
	for _, tv := range s.vars {
		if tv.fixed {
			continue
		}
		for _, b := range append(tv.lower[:len(tv.lower):len(tv.lower)], tv.upper...) {
			s.apply(b).Has(isStub)
		}
	}
	if r != nil {
		return r
	}
	for _, run := range c.stubs {
		for _, k := range run.cons {
			if k[0].Has(ours) || k[1].Has(ours) {
				return run
			}
		}
	}
	return nil
}

// join adds s, a call's system, to r: its unfixed variables are stubs
// until r ends, which solve fixes with r's.
func (r *stubRun) join(s *system) {
	r.joined = append(r.joined, s)
	for _, tv := range s.vars {
		if !tv.fixed {
			s.c.stubs[tv.v] = r
			r.extra = append(r.extra, tv.v)
		}
	}
}

// joinChecked joins s to r as join does, but if s's constraints
// contradict the run's, which solved without it, s is apart: as K2
// reports a call in a builder's lambda that contradicts the shared system
// as that call's error, it says nothing of the variables (see build), the
// calls after it are checked against the run without it, and it is
// completed on its own with what the run infers, which reports its
// mismatch. Nested builders keep one system: which of their calls K2
// reports there depends on its fixation order, which kc doesn't follow.
func (r *stubRun) joinChecked(s *system) {
	if !s.ok || r.depth > 0 || r.nested() {
		r.join(s)
		return
	}
	before, _ := r.fixAll()
	r.join(s)
	if !before.ok || len(before.errs) > len(r.s.errs) {
		return
	}
	if after, _ := r.fixAll(); !after.ok {
		s.apart = true
		if pclaDebug {
			pclaLogf("PCLA joined call contradicts the run:\n")
			after.pclaDump()
		}
	}
}

// nested reports whether another builder's run is open with r.
func (r *stubRun) nested() bool {
	for _, q := range r.s.c.stubs {
		if q != r {
			return true
		}
	}
	return false
}

// castBuilder reports whether a value whose type has one of r's variables
// as a type argument, as a builder's receiver, is smart cast to another
// class in the scope under check.
func (r *stubRun) castBuilder() bool {
	ours := func(u types.Type) bool { return u.K == types.TypeVar && slices.Contains(r.vars, u.Param()) }
	for s := r.s.c.scope; s != nil; s = s.parent {
		for _, k := range s.narrows {
			d := k.sym.Type
			if !k.onlyNot && d.K == types.Class && (k.t.K != d.K || k.t.C != d.C) && d.Has(ours) {
				return true
			}
		}
	}
	return false
}

// add records t <: u in r, and reports whether it agrees with the
// constraints recorded so far and the variables' declared bounds: as in
// Kotlin, a candidate that would make them disagree isn't applicable.
// consume(getTypeVariable()) after setTypeVariable(TargetType()) calls
// consume(Any), not consume(DifferentType).
//
// A bound Any?, of consumeNullableAny(getTypeVariable()), infers the
// variable if nothing else does, but not once a smart cast of the
// builder, as this as DerivedBuildee<*>, is in scope: K2 types
// getTypeVariable() there as an intersection, which is an Any? whatever
// the variable is (KT-55281). kc types it as the variable, so it doesn't
// record the bound, not that of a value read before the cast either,
// which K2 does. A type argument's bound counts, as Controller<S>'s to be
// a Controller<out Any?>.
func (r *stubRun) add(t, u types.Type) bool {
	if u.K == types.Any && u.N && r.s.c.argNest == 0 && r.castBuilder() {
		return true
	}
	r.cons = append(r.cons, [2]types.Type{t, u})
	trial, _ := r.fixAll()
	if !trial.ok || slices.ContainsFunc(trial.errs[len(r.s.errs):], func(e inferError) bool { return !strings.HasPrefix(e.msg, "cannot infer") }) {
		r.cons = r.cons[:len(r.cons)-1]
		if pclaDebug {
			pclaLogf("PCLA %v <: %v rejected:\n", t, u)
			trial.pclaDump()
		}
		return false
	}
	return true
}

// solve returns the constraints of r that say something, and a copy of
// r's system with them added and r's variables fixed, if they agree.
func (r *stubRun) solve() ([][2]types.Type, *system, bool) {
	trial, useful := r.fixAll()
	if pclaDebug && (!trial.ok || len(trial.errs) > len(r.s.errs)) {
		pclaLogf("PCLA not solved:\n")
		trial.pclaDump()
	}
	if !trial.ok && slices.ContainsFunc(trial.errs, func(e inferError) bool { return strings.HasPrefix(e.msg, "type argument is not within its bounds") }) {
		// As in K2, a call in the lambda whose variable's declared
		// bound the others' constraints contradict is that call's
		// error, which it reported: consumeDifferentTypeSubtype(
		// getTypeVariable()) for a T : DifferentType, after
		// setTypeVariable(TargetType()). It says nothing of the
		// variables (see build).
		for i := len(r.joined) - 1; i >= 0 && !trial.ok; i-- {
			if j := r.joined[i]; j.ok {
				j.ok = false
				if t, u := r.fixAll(); t.ok {
					trial, useful = t, u
				} else {
					j.ok = true
				}
			}
		}
	}
	if !trial.ok {
		return nil, nil, false
	}
	// A joined call's variable that nothing infers is that call's
	// error, which it reports: r's own are inferred all the same, as
	// K2 fixes PTV to TargetType in setTypeVariable(TargetType());
	// consumeDifferentTypeSubtype(getTypeVariable()).
	for _, e := range trial.errs[len(r.s.errs):] {
		if !slices.ContainsFunc(r.extra, func(v *types.TypeParamSym) bool {
			tv := trial.byVar[v]
			return tv != nil && tv.pos == e.pos && e.msg == "cannot infer type for type parameter '"+v.Name+"'. Specify it explicitly."
		}) {
			return nil, nil, false
		}
	}
	for _, v := range r.vars {
		if tv := trial.byVar[v]; tv == nil || !tv.fixed || trial.vals[v].T.K == types.Invalid {
			return nil, nil, false
		}
	}
	return r.project(trial, useful), trial, true
}

// fixAll returns a copy of r's system, with the joined calls' systems, the
// constraints of r that say something added, and r's variables fixed, and
// those constraints.
func (r *stubRun) fixAll() (*system, [][2]types.Type) {
	// In the copy, the stubs are its own variables: the subtyping it does
	// records nothing.
	c := r.s.c
	saved := c.stubs
	c.stubs = nil
	defer func() { c.stubs = saved }()
	trial, useful := r.buildShared(saved)
	trial.forks = append(trial.forks, r.forks...)
	trial.wholeForks, trial.pcla = true, true
	trial.resolveForks()
	for _, v := range r.vars {
		trial.fixVarsIn(types.VarType(v))
	}
	// Until none is left that can be: fixing T2 and T3 gives R1 its
	// lower bound MyPair<T2, T3>. One whose bound is a variable that can
	// be, of the call's own, can be too: T3 <: IRR, for IRR's W.
	fixable := func(tv *tvar) bool {
		if trial.fixable(tv) {
			return true
		}
		for _, b := range append(tv.lower[:len(tv.lower):len(tv.lower)], tv.upper...) {
			if w := trial.unfixedVar(b); w != nil && w != tv && trial.fixable(w) {
				return true
			}
		}
		return false
	}
	for more := true; more; {
		more = false
		for _, v := range r.extra {
			if tv := trial.byVar[v]; tv != nil && !tv.fixed && fixable(tv) {
				trial.fixVarsIn(types.VarType(v))
				more = true
			}
		}
	}
	return trial, useful
}

// build returns a copy of r's system, with the joined calls' systems and
// the constraints of r that say something added, and those constraints:
// the system that the builder's call and the calls in its lambda share,
// nothing of it fixed. It is called with the Checker's stubs, saved,
// cleared: in the copy, they are its own variables.
func (r *stubRun) build(saved map[*types.TypeParamSym]*stubRun) (*system, [][2]types.Type) {
	trial := r.s.clone()
	for _, j := range r.joined {
		if !j.ok || j.apart {
			// A call that doesn't check reports its error: it says
			// nothing of the variables.
			continue
		}
		j = j.clone()
		j.fixups, j.errs, j.lambdas = nil, nil, nil
		trial.merge(j)
	}
	// An outer builder's stub that a bound has is a variable here too,
	// as in K2's one system for nested builders: its run's system and
	// constraints join the copy, though r fixes only its own.
	var outers []*stubRun
	for _, v := range r.extra {
		tv := trial.byVar[v]
		if tv == nil {
			continue
		}
		for _, b := range append(tv.lower[:len(tv.lower):len(tv.lower)], tv.upper...) {
			b.Has(func(u types.Type) bool {
				if u.K == types.TypeVar && trial.byVar[u.Param()] == nil {
					if q := saved[u.Param()]; q != nil && q.depth < r.depth && !slices.Contains(outers, q) {
						outers = append(outers, q)
					}
				}
				return false
			})
		}
	}
	for _, q := range outers {
		trial.merge(q.s.clone())
		for _, j := range q.joined {
			if j = j.clone(); trial.byVar[j.vars[0].v] == nil {
				j.fixups, j.errs, j.lambdas = nil, nil, nil
				trial.merge(j)
			}
		}
	}
	for _, q := range outers {
		for _, k := range q.cons {
			if k[0] != k[1] && trial.owns(k[0]) && trial.owns(k[1]) {
				trial.sub(k[0], k[1])
			}
		}
	}
	// A joined variable's bound that is a variable of r's bounds that one
	// too, as sub relates two variables of a system: shareTypeInfo(42,
	// materialize())'s T <: FT is FT's too, which T's literal then gives.
	for _, v := range r.extra {
		tv, t := trial.byVar[v], types.VarType(v)
		if tv == nil {
			continue // of a call that doesn't check
		}
		for _, l := range tv.lower {
			if w := trial.unfixedVar(l); w != nil && w != tv && !l.N {
				if trial.apply(l).D {
					trial.addUpper(w, t.Nullable()) // V & Any <: tv, of V <: tv?
				} else {
					trial.addUpper(w, t)
				}
			}
		}
		for _, u := range tv.upper {
			if w := trial.unfixedVar(u); w != nil && w != tv {
				trial.addLower(w, t)
			}
		}
	}
	useful := r.useful(trial)
	for _, k := range useful {
		trial.sub(k[0], k[1])
	}
	return trial, useful
}

// useful returns the constraints of r that say something in trial, a
// system with r's variables. Those with the variables of other calls'
// systems, finished, and trivial ones, say nothing.
// Nothing says something only of a variable that nothing else does:
// yield(throw e) alone gives Buildee<Nothing>.
func (r *stubRun) useful(trial *system) [][2]types.Type {
	var useful, nothing [][2]types.Type
	for _, k := range r.cons {
		switch {
		case k[0] == k[1] || !trial.owns(k[0]) || !trial.owns(k[1]):
		case k[0].K == types.Nothing:
			nothing = append(nothing, k)
		default:
			useful = append(useful, k)
		}
	}
	for _, k := range nothing {
		v := k[1].Param()
		has := func(u types.Type) bool { return u.K == types.TypeVar && u.Param() == v }
		if k[1].K == types.TypeVar && !slices.ContainsFunc(useful, func(u [2]types.Type) bool {
			return u[0].Has(has) || u[1].Has(has)
		}) {
			useful = append(useful, k)
		}
	}
	return useful
}

// project returns the constraints useful, which trial solves, on r's own
// variables. Those with the joined calls' variables say of r's what those
// variables' values do: FT <: T, for shareTypeInfo's T fixed to Int,
// FT <: Int.
func (r *stubRun) project(trial *system, useful [][2]types.Type) [][2]types.Type {
	vals := types.Subst{}
	for _, v := range r.extra {
		if tv := trial.byVar[v]; tv != nil && tv.fixed && trial.vals[v].T.K != types.Invalid {
			vals[v] = trial.vals[v]
		}
	}
	// So do their bounds: value of Buildee<EFT>.value, on a Buildee<FT>,
	// gives FT EFT's value.
	ks := useful
	for _, j := range r.joined {
		for _, tv := range j.vars {
			val, ok := vals[tv.v]
			if !ok {
				continue
			}
			for _, l := range tv.lower {
				ks = append(ks, [2]types.Type{j.apply(l), val.T})
			}
			for _, u := range tv.upper {
				ks = append(ks, [2]types.Type{val.T, j.apply(u)})
			}
		}
	}
	var own [][2]types.Type
	for _, k := range ks {
		a, b := vals.Apply(k[0]), vals.Apply(k[1])
		if r.s.owns(a) && r.s.owns(b) && (a.HasVars() || b.HasVars()) {
			own = append(own, [2]types.Type{a, b})
		}
	}
	return own
}

// fixedStub returns t, a receiver's type, as what the constraints recorded
// so far fix it to, if it is a variable that stubInference is inferring:
// as in Kotlin, a receiver's members need its type fixed.
// setProducer { Target() } then setConsumer { it.consume() } calls
// Target's consume. The variable stays fixed to it for the rest of the
// check. Otherwise, it returns t.
func (c *Checker) fixedStub(t types.Type) types.Type {
	if c.stub(t.Flex()) == nil {
		return t
	}
	v := types.VarType(t.Flex().Param())
	r := c.stubs[v.Param()]
	val, ok := r.semiFix(v.Param())
	if !ok {
		return t
	}
	r.cons = append(r.cons, [2]types.Type{val, v}, [2]types.Type{v, val})
	r.demanded = true
	if r.fixed == nil {
		r.fixed = map[*types.TypeParamSym]bool{}
	}
	r.fixed[v.Param()] = true
	switch {
	case t.P:
		// A Java member's E!, as MutableList's get(0) in buildList {
		// add("x"); get(0).length }: String!, not String?.
		if !val.N {
			val = val.Platform()
		}
	case t.N:
		val = val.Nullable()
	case t.D:
		val = val.NonNull() // x!!, or x after x != null, of a T & Any
	}
	return val
}

// recvStub is fixedStub of t, the type of receiver x, but for a
// lambda's parameter whose type only a builder's variable gives (see
// frozenStubs), and a variable that an assignment smart casts to it, x
// after x = get() for a var x: Any?, which stay unfixed.
func (c *Checker) recvStub(x syntax.Expr, t types.Type) types.Type {
	if id, ok := x.(*syntax.Ident); ok && id.Sym != nil && (c.frozenSyms[id.Sym] ||
		id.Sym.Type.K == types.Any && c.stub(t.Flex()) != nil) {
		return t
	}
	if c.capturedStub(x, t) {
		return t
	}
	return c.fixedStub(t)
}

// capturedStub reports whether t, the type of receiver x, is a builder's
// variable that x's member call returns through a projection of its
// receiver's type argument: K2's captured type, CapturedType(out OT) of
// provide() on a TypeVariableOwner<OT, out OT> for its CT, which isn't the
// variable, and so doesn't fix it on demand: a member of it is unresolved
// (KT-71843).
func (c *Checker) capturedStub(x syntax.Expr, t types.Type) bool {
	if c.stub(t.Flex()) == nil {
		return false
	}
	call, ok := x.(*syntax.Call)
	if !ok || call.Sym == nil || call.Sym.Owner == nil || call.Invoke {
		return false
	}
	m, ok := call.Fun.(*syntax.Member)
	if !ok || m.X == nil {
		return false
	}
	ret := call.Sym.Ret
	if ret.K != types.TypeParam || ret.N {
		return false
	}
	i := slices.Index(call.Sym.Owner.TypeParams, ret.Param())
	rt := m.X.Type().Flex().NonNull()
	if i < 0 || rt.K != types.Class || rt.A == nil || i >= rt.A.Len() || c.classOf(rt) != call.Sym.Owner {
		return false
	}
	return rt.A.Get(i).V != types.Inv
}

// unfixedStub reports whether t is a variable that stubInference is
// inferring and that nothing has fixed on demand yet: as K2 doesn't fix a
// builder's variable for a destructuring declaration (KT-71772), whose
// componentN functions such a value doesn't have.
func (c *Checker) unfixedStub(t types.Type) bool {
	r := c.stub(t.Flex())
	return r != nil && !r.fixed[t.Flex().Param()]
}

// entryParamClash reports, as kotlinc's REDECLARATION, an entry of a
// parameter of lambda x that destructures its value, { [a, b], a -> },
// that has the name of another parameter: the entries are declared in the
// body, where they would shadow it.
func (c *Checker) entryParamClash(x *syntax.Lambda) {
	plain := map[string]*syntax.LambdaParam{}
	for _, p := range x.Params {
		if p.Names == nil && (p.Name != "_" || p.Quoted) {
			plain[p.Name] = p
		}
	}
	for _, p := range x.Params {
		for i, name := range p.Names {
			quoted := p.Form != nil && i < len(p.Form.Entries) && p.Form.Entries[i].Quoted
			q := plain[name]
			if q == nil || name == "_" && !quoted || i >= len(p.NamesP) {
				continue
			}
			for _, at := range []syntax.Pos{p.NamesP[i], q.P} {
				if !c.hasErrorAt(at, "conflicting declarations") {
					c.errorf(at, "REDECLARATION", "conflicting declarations: %s", name)
				}
			}
		}
	}
}

// demandStubs returns t, a parameter type of a lambda of a call in a
// builder's lambda, with the builder's variable fixed on demand (see
// fixedStub): as K2 fixes the input types of such a lambda to what the
// constraints so far give, addAll(flatMap { listOf(2) }) after add("")
// in buildList's lambda passes a List<Int> for a Collection<String>.
func (c *Checker) demandStubs(t types.Type) types.Type {
	// Only a stub itself, as it of flatMap's (T) -> Iterable<R>: one in a
	// type argument, as a nested builder's Foo<K1> receiver, stays.
	// And only a builder's own variable: a call's variable that is a
	// stub because a lambda's parameter type is equal to it (see
	// stubRelated) stays unfixed for the lambda.
	r := c.stub(t)
	if r == nil || t.N || t.P || !slices.Contains(r.vars, t.Param()) {
		return t
	}
	// Nor one that only bounds from above give a type, Any of S <: Any
	// for bar(get()): K2 checks the lambda with it unfixed, its
	// parameter's members unresolved (myWith(get()) { it.length }), and
	// infers it from the statements after.
	if !r.hasLower(t.Param()) {
		return t
	}
	return c.fixedStub(t)
}

// addLocalCall records lc, a call of a local function or a construction
// of a local class, and propagates the captures.
func (c *Checker) addLocalCall(lc localCall) {
	if c.localCalls == nil {
		c.localCalls = new([]localCall)
	}
	*c.localCalls = append(*c.localCalls, lc)
	c.propagateCaptures()
}

// stub returns the run of stubInference's that infers t, if it is a
// variable.
func (c *Checker) stub(t types.Type) *stubRun {
	if len(c.stubs) == 0 || t.K != types.TypeVar {
		return nil
	}
	return c.stubs[t.Param()]
}

// hasStub reports whether t mentions a variable that stubInference is
// inferring.
func (c *Checker) hasStub(t types.Type) bool {
	return len(c.stubs) > 0 && t.Has(func(u types.Type) bool { return u.K == types.TypeVar && c.stubs[u.Param()] != nil })
}

// stubRelated joins s, the system of a call in a lambda that
// stubInference checks, to the run whose stubs a variable in params, a
// lambda argument's parameter types, is equal to: a type of them is both
// its lower and its upper bound. As in Kotlin, such a variable isn't
// fixed for the lambda, which is checked with it unfixed, as a stub:
// predicate(a, this) { x -> x is B }, for predicate<X>(X, Controller<X>,
// (X) -> Boolean) on a Controller<S> whose yield(c) follows, gives X, and
// S, the common supertype of a and c, not a's type. One only below or
// above them is fixed: X of withCallback(a, this) { } for a
// Controller<in X> is a's type.
func (c *Checker) stubRelated(s *system, params []types.Type) {
	if len(c.stubs) == 0 {
		return
	}
	isStub := func(u types.Type) bool {
		return u.K == types.TypeVar && s.byVar[u.Param()] == nil && c.stubs[u.Param()] != nil
	}
	for _, q := range params {
		var r *stubRun
		s.apply(q).Has(func(u types.Type) bool {
			tv := s.unfixedVar(u.NonNull())
			if tv == nil || c.stubs[tv.v] != nil {
				return false
			}
			for _, l := range tv.lower {
				if l = s.apply(l); !l.Has(isStub) || !slices.ContainsFunc(tv.upper, func(u types.Type) bool { return s.apply(u) == l }) {
					continue
				}
				l.Has(func(w types.Type) bool {
					if isStub(w) {
						r = c.stubs[w.Param()]
					}
					return r != nil
				})
				return true
			}
			return false
		})
		if r != nil && !slices.Contains(r.joined, s) {
			r.join(s)
		}
	}
}

// onlyStubs reports whether the variables t mentions are all ones that
// stubInference is inferring.
func (c *Checker) onlyStubs(t types.Type) bool {
	return len(c.stubs) > 0 && !t.Has(func(u types.Type) bool { return u.K == types.TypeVar && c.stubs[u.Param()] == nil })
}

// declaredIn returns the names that a lambda declares: its parameters,
// and the locals, loop variables and catch parameters in its body.
func declaredIn(l *syntax.Lambda) map[string]bool {
	names := map[string]bool{}
	syntax.Inspect(l, func(n any) bool {
		switch n := n.(type) {
		case *syntax.Lambda:
			names["it"] = true
			for _, p := range n.Params {
				names[p.Name] = true
				for _, q := range p.Names {
					names[q] = true
				}
			}
		case *syntax.VarStmt:
			names[n.Name] = true
		case *syntax.Destructure:
			for _, q := range n.Names {
				names[q] = true
			}
		case *syntax.For:
			names[n.Var] = true
			for _, q := range n.Names {
				names[q] = true
			}
		case *syntax.Catch:
			names[n.Name] = true
		}
		return true
	})
	return names
}

// postponedLambda checks a lambda argument of a call being inferred, for
// a parameter of type p. The variables in its parameter types are fixed
// first; its result then constrains the variables in the result type.
// With noSAM it isn't converted to a fun interface p is. varRet is set
// when its result is the callee's type parameter.
func (c *Checker) postponedLambda(s *system, l *syntax.Lambda, p types.Type, noSAM, varRet, exactRet bool) {
	if l.Ref != nil {
		defer func(saved *syntax.Lambda) { c.argRef = saved }(c.argRef)
		c.argRef = l
	}
	pt := s.apply(p)
	if wantsKProp(l, pt) {
		// Its type doesn't depend on the parameter's.
		lt := c.kpropRef(l, pt)
		l.T = lt
		switch {
		case lt.K == types.Invalid:
		case pt.HasVars() && s.ok:
			// Of a type that no type arguments make the parameter's, a
			// KProperty1 for a KProperty0<T>, it is K2's inapplicable
			// reference, which leaves T to the other arguments:
			// property0(Map.Entry<K, *>::key) in kt35887_simple.kt.
			trial := s.clone()
			if trial.sub(lt, pt); trial.ok {
				s.sub(lt, pt)
			} else {
				c.errorf(l.P, c.propRefMismatch(l, lt), "inapplicable candidate: %s is a %s, which doesn't fit %s", refString(l.Ref), lt, pt)
			}
		case pt.HasVars():
			// K2 resolves the reference against the parameter's type, as
			// a candidate of the call's system: a property that doesn't
			// fit it is the reference's INAPPLICABLE_CANDIDATE, which
			// constrains nothing, its variables uninferred then. bar10(::x1)
			// for a KProperty1<K, String> in Int's extension, where ::x1
			// is a KProperty0 (kt39220.kt).
			trial := s.clone()
			if trial.sub(lt, pt); !trial.ok && s.ok {
				c.errorf(l.P, "INAPPLICABLE_CANDIDATE", "inapplicable candidate: %s is a %s, which doesn't fit the expected %s", refString(l.Ref), lt, pt)
				l.T = types.InvalidType
				return
			}
			s.sub(lt, pt)
		default:
			c.assignable(lt, pt, l.P, c.propRefMismatch(l, lt))
		}
		return
	}
	if _, ok := c.kfunWant(pt); ok && l.Ref != nil && !pt.HasVars() && !projected(pt) {
		// A KFunctionN that explicit type arguments give chooses among
		// the functions the reference may name: bar<Foo>(Foo::resolve).
		// One with a projection, KFunction2<out Foo, String, String>,
		// tells nothing of the parameter it projects.
		l.T = c.lambda(l, pt)
		return
	}
	if _, ok := c.kfunWant(pt); ok && l.Ref != nil && pt.HasVars() && !projected(pt) {
		// A KFunctionN's variables are those of the reference's function,
		// which refArgFit or onlyRefFit gave: foo(Sample::bar) for
		// foo(x: KFunction1<T, R>) names bar().
		trial := s.clone()
		trial.fixVarsIn(pt)
		if q := trial.apply(pt); !q.HasVars() && len(trial.errs) == len(s.errs) && trial.ok {
			*s = *trial
			l.T = c.lambda(l, q)
			return
		}
	}
	if pt.K == types.TypeVar && !l.Anon && l.Ref == nil && !noSAM {
		// As in Kotlin, a Java interface that is a variable's upper bound
		// is the lambda's type: T of Java's select(T, T) passed for a
		// Ticker.
		if u := s.upperHint(pt).Flex(); u.K == types.Class && !u.C.Fun && JavaSAM(u.C) {
			if m, _ := c.samTarget(u); m != nil {
				s.sub(u.NonNull(), pt)
				pt = u.NonNull()
			}
		}
	}
	ft := pt
	var sam *types.FunSym
	if !pt.Flex().IsFunc() && !noSAM {
		if m, f := c.samTarget(pt); m != nil {
			sam, ft = m, f
			if exactRet && m.Ret.IsParam() && f.IsFunc() {
				// As K2's, the result is the type argument, not the
				// Java method's flexible T!: tp<String>(::nullable) for
				// a Kotlin fun <T> tp(p: Producer<T>) is a mismatch.
				if a, ok := c.memberSubst(pt.NonNull(), m.Owner)[m.Ret.Param()]; ok && a.V == types.Inv {
					list := slices.Clone(f.A.List)
					list[len(list)-1].T = a.T
					ft.A = types.GenericType(f.C, list).A
				}
			}
		}
	}
	if sam != nil && sam.Composable && !c.samTrials[l] {
		// One passed to a generic function is an object too (see
		// composableSAMLambda), of the interface the call's variables
		// make it. Those that its body gives, as P { 1 } does T of a
		// P<T>, a trial check of it infers first (see samTrial).
		q := s.apply(pt).Flex().NonNull()
		if q.HasVars() {
			q = c.samTrial(s, l, p, noSAM, varRet, exactRet)
		}
		m, f := c.samTarget(q)
		if q.HasVars() || m == nil {
			c.unsupported(l.P, "compose", "lambdas converted to fun interfaces with composable functions whose type arguments other arguments give otherwise are not supported")
			return
		}
		if l.Ref != nil {
			c.composableSAMRef(l, m, f, q)
			return
		}
		l.T = c.composableSAMLambda(l, m, f, q)
		return
	}
	params, ret, ok := funcParts(ft)
	if !ok {
		// A type variable or Any: the lambda has its own type, or, as
		// in Kotlin, a variable's suspend function-typed upper bound:
		// T of Foo<T> for an expected Foo<suspend () -> Unit>.
		want := noWant
		if pt.K == types.TypeVar && !l.Anon && l.Ref == nil {
			if u := s.upperHint(pt); isSuspendFunc(u) {
				want = u
			}
		}
		if want.K == types.Invalid && !l.Anon && l.Ref == nil {
			if u, ok := s.suspendBoundHint(pt); ok {
				want = u
			}
		}
		n := len(c.errs)
		lt := c.lambda(l, want)
		if pt.K != types.TypeVar || l.Ref == nil {
		} else if u := s.upperHint(pt); u.Flex().IsFunc() && !u.HasVars() &&
			slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Name == "OVERLOAD_RESOLUTION_AMBIGUITY" }) {
			// A reference to overloads that is ambiguous alone is
			// resolved by the variable's function-typed upper bound, as
			// K2 resolves it by its expected type: X.d of Z::d in
			// listOf(Z::d) for a List<() -> Int>, of X.d(): Int and
			// Y.d(): Long.
			c.errs = c.errs[:n]
			lt = c.lambda(l, u)
		}
		l.T = lt
		if tv := s.unfixedVar(pt); tv != nil && want.K == types.Invalid && l.Arrow && !l.Anon && l.Ref == nil &&
			slices.ContainsFunc(l.Params, func(p *syntax.LambdaParam) bool { return p.Type == nil }) {
			// As kotlinc, the variable whose value is a lambda with a
			// parameter it can't infer can't be inferred either: T of
			// callParam { p -> p } for a callParam(arg: T).
			s.errs = append(s.errs, inferError{tv.pos, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '" + tv.v.Name + "'. Specify it explicitly."})
		}
		if pt.HasVars() && lt.K != types.Invalid && l.Ref == nil && pt.Flex().NonNull().K == types.Class {
			// Of a class type that no function type is a subtype of
			// whatever its variables: as K2, the lambda doesn't fit, and
			// constrains nothing, foo { 1 } for a foo(a: A<T, R>).
			trial := s.clone()
			if trial.sub(lt, pt); !trial.ok {
				c.errorf(l.P, "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is '%s', but '%s' was expected", lt, pt)
				return
			}
			s.sub(lt, pt)
		} else if pt.HasVars() {
			s.sub(lt, pt)
		} else if c.projectedLambdas[l] {
			c.assignable(lt, pt, l.P, "MEMBER_PROJECTED_OUT")
		} else if l.Ref != nil && lt.K != types.Invalid {
			// A reference of a type the parameter's doesn't take, as
			// one of a call that isn't generic: as K2, its candidate
			// doesn't fit, takeIt(1, ::f) for a SubFunction.
			c.assignable(lt, pt, l.Ref.NameP, c.refMismatch(l))
		} else {
			c.assignable(lt, pt, l.P, "ARGUMENT_TYPE_MISMATCH")
		}
		return
	}
	outerBounds(s, params)
	if k := ft.Flex().Contexts(); l.Ref != nil && len(params) > k && s.apply(params[k]).HasVars() {
		// An unbound reference's receiver is its first parameter's
		// bound: T of check(Int::toString, ...) for a (T) -> R is Int.
		if rt, ok := c.refRecvType(l.Ref); ok {
			trial := s.clone()
			if trial.sub(params[k], rt); trial.ok {
				s.sub(params[k], rt)
			}
		}
	}
	// A parameter declared with a type has it: as in Kotlin, the
	// variables of the expected one needn't be fixed before the body is
	// checked, and the result can still constrain them: R of
	// x.fold(B()) { acc: A, s -> C() } is A, which typedLambdaParams
	// gave as R's upper bound, not B.
	declared := false
	for i, d := range c.declaredParams(l, ft, len(params)) {
		if d.K != types.Invalid && s.apply(params[i]).HasVars() && !c.isNoInferLambda(l) {
			// The integer literals passed for a variable must fit the
			// declared type too: not String of bar(1) { x: String -> }.
			trial := s.clone()
			if trial.sub(params[i], d); trial.ok && trial.litsFitUppers() {
				*s = *trial
			} else {
				want := s.apply(params[i])
				if want.K == types.TypeVar {
					if tv := s.byVar[want.Param()]; tv != nil && len(tv.lower) > 0 {
						want = s.apply(tv.lower[0])
					} else if tv != nil && len(tv.lits) > 0 {
						want = s.litType(tv, nil)
					}
				}
				switch j := i - (len(params) - len(l.Params)); {
				case sam != nil:
					// A SAM's lambda has no function type to check against
					// the expected one: MyFunction { x: Int -> } isn't a
					// MyFunction<in Number, *>.
					c.errorf(l.P, "ARGUMENT_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", d, want)
				case want.HasVars() || j < 0 || j >= len(l.Params):
				case c.subtype(d, want):
					// As where the expected type is known (checkLambda),
					// a declared type narrower than it is a mismatch of
					// the whole function type.
					c.errorf(l.P, c.lambdaMismatch(l), "expected parameter of type %s", want)
				default:
					// T of aList.foo { b: B -> } for fun <T>
					// Iterable<T>.foo(f: (T) -> Unit), which the receiver
					// gives, as K2 fixes T before it checks the lambda.
					c.errorf(l.Params[j].P, "EXPECTED_PARAMETER_TYPE_MISMATCH", "expected parameter of type %s", want)
				}
			}
			params[i], declared = d, true
		}
	}
	// As in Kotlin, the parameter types whose variables are known are
	// fixed first, and only the others are inferred from the body: T of
	// transformLatest's FlowCollector<R>.(T) from its receiver.
	c.elvisHint(s, params)
	c.stubRelated(s, params)
	recvVar, recvNested := "", false
	if len(params) > 0 && params[0].K == types.TypeVar && !params[0].N {
		recvVar = params[0].Param().Name
		recvNested = nestedRecvVar(params)
	}
	if slices.ContainsFunc(params, func(q types.Type) bool {
		return s.apply(q).Has(func(u types.Type) bool { tv := s.unfixedVar(u); return tv != nil && tv.builtLow })
	}) {
		if c.openLambdas == nil {
			c.openLambdas = map[*syntax.Lambda]bool{}
		}
		c.openLambdas[l] = true
	}
	for _, q := range params {
		if s.known(q) && s.apply(q).HasVars() && !c.hasStub(s.apply(q)) {
			s.fixVarsIn(q)
		}
	}
	kept := c.pclaKept[l]
	delete(c.pclaKept, l)
	run := c.stubInference(s, l, params, ft, true)
	switch {
	case run == nil:
		run = kept
	case kept != nil:
		// Checked again with the variables unfixed: that check counts.
		kept.checks = slices.DeleteFunc(kept.checks, func(k pclaCheck) bool { return k.l == l })
	}
	errs0 := len(s.errs)
	vars := make([]*tvar, len(params))
	for i, q := range params {
		if q = s.apply(q); q.K == types.TypeVar && !q.N {
			vars[i] = s.byVar[q.Param()]
		}
		if !c.hasStub(s.apply(q)) {
			s.fixVarsIn(q)
		}
	}
	// A parameter that destructures its value doesn't fix a builder's
	// variable on demand, as K2: { [a, b] -> } of a (T) -> Unit lacks
	// T's componentN functions (see unfixedStub).
	destructured := func(i int) bool {
		return !ft.Flex().E && ft.Flex().Contexts() == 0 && len(params) == len(l.Params) && l.Params[i].Names != nil
	}
	for i := range params {
		if destructured(i) {
			params[i] = s.final(params[i])
		} else {
			orig := params[i]
			params[i] = c.demandStubs(s.final(params[i]))
			// The call's own variable, R of myWith(get()) { it.length },
			// that only a builder's variable without a lower bound gives
			// a type: K2 checks the lambda with R unfixed, a type
			// variable without members, and doesn't fix the builder's
			// variable for them (see frozenSyms).
			// Only where the builder's variable is below R: R <: S of
			// foo(materialize()) { it.length } in yield's argument, for a
			// <R> foo(w: R, x: (R) -> R), is fixed to S's upper bound.
			below := func(v *types.TypeParamSym) bool {
				tv := s.byVar[orig.Param()]
				return tv != nil && slices.ContainsFunc(tv.lower, func(t types.Type) bool { return t.K == types.TypeVar && t.Param() == v }) &&
					!slices.ContainsFunc(tv.upper, func(t types.Type) bool { return t.K == types.TypeVar && t.Param() == v })
			}
			if r := c.stub(params[i]); r != nil && orig.K == types.TypeVar && !orig.N && orig.Param() != params[i].Param() && c.stub(orig) == nil &&
				!params[i].N && !params[i].P && slices.Contains(r.vars, params[i].Param()) && !r.hasLower(params[i].Param()) && below(params[i].Param()) {
				if c.frozenStubs == nil {
					c.frozenStubs = map[*syntax.Lambda][]*types.TypeParamSym{}
				}
				c.frozenStubs[l] = append(c.frozenStubs[l], params[i].Param())
			}
		}
		// As kotlinc, a parameter declared without a type whose variable
		// can't be inferred is reported too: x of foo { x -> 43 } for a
		// foo(block: (T) -> R).
		if tv := vars[i]; tv != nil && params[i].K == types.Invalid && l.Arrow && l.Ref == nil && !ft.Flex().E && ft.Flex().Contexts() == 0 &&
			i < len(l.Params) && l.Params[i].Type == nil &&
			slices.ContainsFunc(s.errs[errs0:], func(e inferError) bool { return e.pos == tv.pos }) {
			s.errs = append(s.errs, inferError{l.Params[i].P, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '" + tv.v.Name + "'. Specify it explicitly."})
		}
		// Or has a type argument that wasn't inferred: this of
		// materialize().apply { plain(this) } for a Processor<M>.
		invalid := func(u types.Type) bool { return u.K == types.Invalid }
		if tv := vars[i]; i == 0 && ft.Flex().E &&
			(tv != nil && params[i].K == types.Invalid && slices.ContainsFunc(s.errs[errs0:], func(e inferError) bool { return e.pos == tv.pos }) ||
				recvVar != "" && params[i].K != types.Invalid && params[i].Has(invalid)) {
			if c.uninferredRecv == nil {
				c.uninferredRecv = map[*syntax.Lambda]uninferredRecv{}
			}
			c.uninferredRecv[l] = uninferredRecv{recvVar, recvNested}
		}
	}
	// A composable method's lambda is composable: samTrial's.
	composable := isComposableFunc(ft) || sam != nil && sam.Composable
	w := lambdaWant{params: params, known: true, recv: ft.Flex().E, ctx: ft.Flex().Contexts(), suspend: isSuspendFunc(ft), composable: composable, ret: noWant, stars: starParams(ft)}
	if t := pt.Flex(); sam != nil && t.K == types.Class {
		w.samClass = t.C
	}
	if l.Anon && sam == nil && w.recv && l.AnonRecv == nil && !anonRecvParam(l, w) && !s.apply(ft).HasVars() {
		// Unlike a lambda's, an anonymous function's receiver isn't
		// implicit: id(fun (x: String) = 10) for an Int.(String) -> Int
		// is a (String) -> Int, as in K2.
		lt := c.lambda(l, noWant)
		l.T = lt
		if lt.K != types.Invalid {
			c.assignable(lt, s.apply(ft), l.P, "ARGUMENT_TYPE_MISMATCH")
		}
		return
	}
	if sam == nil {
		if _, pr, ok := funcParts(p); ok {
			ret = pr
		}
	}
	r := c.nullableUnit(ret, s.apply(ret))
	switch {
	case !r.HasVars():
		w.ret, w.check, w.varRet = r, true, varRet || ret.K == types.TypeVar
		w.boundRet = p.K == types.TypeVar
	case r.K == types.TypeVar:
		// R? that the expected type makes Unit is Unit?, whose result
		// isn't coerced to Unit: foo { if (c) Unit else null }.
		w.ret = c.nullableUnit(r, s.upperHint(r))
		if w.ret.K == types.Invalid && endsInLambda(l) {
			// The lambda it returns takes its parameter types from the
			// result's function-typed bound, once known.
			s.fixFuncInputs(r)
			w.ret = s.upperHint(r)
		}
		if w.ret.K == types.Invalid && endsInLambda(l) {
			w.ret, _ = s.deepFuncUpper(r, 0)
		}
		if w.ret.K == types.Invalid && s.unitBound(r) {
			w.ret = types.UnitType
		}
		if r.N && w.ret.K != types.Invalid {
			// R? takes null too: mapNotNull { foo(it) } for a List<C>
			// expects a C? of foo's T?.
			w.ret = w.ret.Nullable()
		}
		if !w.ret.Flex().IsFunc() {
			c.markVarTailAnon(l)
		}
	case endsInLambda(l) && r.Flex().IsFunc():
		// The lambda it returns takes its parameter types from the
		// result's, once their variables are known: B of func { a ->
		// { b -> } } for (Container<A>) -> (Container<B>) -> Unit.
		if rps, _, ok := funcParts(r); ok && !slices.ContainsFunc(rps, func(p types.Type) bool { return !s.known(p) }) {
			for _, p := range rps {
				s.fixVarsIn(p)
			}
			if r = s.apply(r); !r.HasVars() {
				w.ret, w.check = r, true
			}
		} else if ft, ok := c.refOverloadHint(s, l, r); ok {
			w.ret = ft
		}
	}
	if l.Ref != nil && w.ret.K == types.Invalid && r.HasVars() && r.K != types.TypeVar {
		w.retSys, w.retHint = s, r
	}
	if l.Anon {
		// An anonymous function's result is its declared type, or Unit
		// for a block body: run(fun () { return 42 }) returns Unit, and
		// its return is reported.
		want := w.ret
		switch {
		case l.AnonRet != nil:
			w.ret, w.check = c.resolveType(l.AnonRet), true
		case l.AnonUnit:
			w.ret, w.check = types.UnitType, true
		}
		if p.K == types.TypeVar && want.K != types.Invalid && want.K != types.Unit && !want.HasVars() && (l.AnonRet != nil || l.AnonUnit) &&
			w.ret.K != types.Invalid && !c.subtype(w.ret, want) {
			// Passed for a variable that the expected type has made a
			// function type, whose result the declared one isn't: as
			// K2, the argument's mismatch, of the results, arrayOf(fun()
			// {}) for an Array<() -> Int> (kt81777/inAnnotationDefaults.disabled.kt).
			c.errorf(l.P, "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is '%s', but '%s' was expected", w.ret, want)
		}
	}
	var bt types.Type
	committed := false
	if run != nil {
		bt, committed = c.pclaCommit(s, run, l, w, r, params)
		c.pclaItErrors(run, l)
	}
	if committed {
		// The check with the variables unfixed is the lambda's.
	} else if pre, ok := c.checked[l]; ok {
		// Checked to choose the overload, with these parameter types.
		bt = pre
		if w.check && w.ret.K != types.Unit {
			c.assignable(bt, w.ret, resultPos(l), resultMismatch(l))
			bt = w.ret
		}
	} else {
		bt = c.checkTail(s, l, w, r)
	}
	pclaTree("checked", l)
	c.errs = append(c.errs, c.uninferredThis[l]...)
	delete(c.uninferredThis, l)
	// A lambda ending in a statement gives R := Unit. Not if a parameter
	// declared with a type contradicts it, as String does R's Int in
	// foo { s: String -> 1 } for (R) -> R: the result is then checked
	// against the type the parameter gives R (see the fixup below).
	// A result that contradicts R's declared bound isn't a lower bound of
	// R either: as kotlinc, R is within its bound, and the result is
	// reported where it is. Nor one that contradicts an upper constraint
	// of R from the type expected of the call: val s: String = run { { } }
	// reports the lambda { }, not the call. (Not one from a parameter of
	// an outer call's overload being tried, which the result rules out.)
	// An anonymous function there with a block body is reported both
	// where it is and, as the lower bound it still is, at the call, as
	// kotlinc does; one with an expression body only where it is.
	contradicts := false
	var argCall syntax.Expr // see tvar.argCall
	// A statement's Unit contradicts only the type expected of the call:
	// val f: Int = run { bar += 4 } is K2's RETURN_TYPE_MISMATCH there.
	if tv := s.unfixedVar(r); tv != nil && bt.K != types.Invalid && !bt.HasVars() && !r.N {
		for _, u := range tv.v.Bounds {
			if u = s.apply(u); bt.K != types.Unit && !u.HasVars() && u.K != types.Invalid && !c.subtype(bt, u) {
				contradicts = true
			}
		}
		for _, u := range tv.wantUp {
			if u = s.apply(u); contradicts || u.HasVars() || u.K == types.Invalid || c.subtype(bt, u) {
				continue
			}
			if endsInAnonFun(l) && tv.argCall == nil && tv.wantArg {
				// Where the type expected of the call is a declaration's,
				// not an outer call's parameter, and gives the variable
				// as a type argument, K2 reports it only where it is (see
				// the fixup below): val s: Supplier<String> = Supplier {
				// fun(): String { return "" } } is still a
				// Supplier<String>, though val s: String = run { fun():
				// String { return "" } } is a mismatch at run too.
				contradicts = true
				break
			}
			if endsInAnonFun(l) {
				c.errorf(resultPos(l), "RETURN_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", bt, u)
				break
			}
			contradicts = true
			if !endsInPlainLambda(l) {
				// A lambda it ends with is reported where it is, as
				// K2 does: takeString(run { {} }).
				argCall = tv.argCall
			}
		}
	}
	noInferBad := false
	if tv := s.unfixedVar(r); tv != nil && !contradicts && bt.K != types.Invalid && !bt.HasVars() && !r.N {
		for _, u := range tv.noInferUp {
			if !c.subtype(bt, u) {
				// A result that contradicts the @NoInfer result's expected
				// type is reported where it is, and gives the variable
				// nothing (see tvar.noInferUp).
				c.errorf(resultPos(l), "RETURN_TYPE_MISMATCH", "return type mismatch: expected '%s', actual '%s'", u, bt)
				contradicts, noInferBad = true, true
				break
			}
		}
	}
	if r.HasVars() && bt.K != types.Invalid && (bt.K != types.Unit || r.K == types.TypeVar) && !contradicts {
		trial := s.clone()
		if trial.sub(bt, r); trial.ok || !declared {
			s.sub(bt, r)
			if tv := s.unfixedVar(r); tv != nil && bt == types.UnitType && !l.Anon && l.Body != nil && len(l.Body.Stmts) == 0 {
				tv.coercedUnits++ // { }'s
			}
			if tv := s.unfixedVar(r); tv != nil && w.ret.K == types.Invalid && s.unfixedVar(bt) != nil && !l.Anon {
				tv.tailLow = append(tv.tailLow, bt)
			}
			if tv := s.unfixedVar(r); tv != nil && c.builtTail(l) {
				tv.built = true
			} else if tv == nil && c.builtTail(l) {
				r.Has(func(u types.Type) bool {
					if tv := s.unfixedVar(u); tv != nil {
						tv.builtLow = true
					}
					return false
				})
			}
		}
	}
	s.fixups = append(s.fixups, func(s *system) {
		rr := c.nullableUnit(ret, s.final(ret))
		if r.HasVars() && rr.K != types.Unit && rr.K != types.Invalid && !noInferBad {
			bt := s.final(bt) // the call it ends with may have been inferred with s
			if argCall != nil {
				c.assignable(bt, captured(bt, ret, rr), syntax.StartPos(argCall), "ARGUMENT_TYPE_MISMATCH")
			} else if tailRef(l) != nil {
				// A callable reference it ends with is K2's inapplicable
				// candidate: runLike { ::callable } for a String.
				c.assignable(bt, captured(bt, ret, rr), resultPos(l), "INAPPLICABLE_CANDIDATE")
			} else if lit := c.tailCL(l); lit != nil && c.clMismatch(lit, captured(bt, ret, rr)) {
				// A collection literal's elements are reported, as the
				// arguments of its operator of.
			} else {
				c.resultAssignable(l, bt, captured(bt, ret, rr), resultPos(l), resultMismatch(l))
			}
		}
		if sam != nil {
			l.SAM, l.Ret, l.T = sam, rr, s.final(pt)
			c.samRef(l)
			return
		}
		l.T = c.lambdaType(l, params, rr)
		c.funRef(l, l.T, len(params))
	})
}

// nullableUnit returns t, what s gives a lambda's result type decl, but
// as Unit?, kotlin.Unit's class, if decl is a nullable T? that is Unit,
// which T? of the substituted type loses: nullableK<Unit> { null } for
// fun <T> nullableK(m: () -> T?) returns null, as the lambda's result
// isn't coerced to Unit.
func (c *Checker) nullableUnit(decl, t types.Type) types.Type {
	if t.K != types.Unit || t.N || !decl.N || decl.P || decl.K != types.TypeVar && !decl.IsParam() {
		return t
	}
	if u := c.u.ext.class("kotlin/Unit"); u != nil {
		return types.ClassType(u).Nullable()
	}
	return t
}

// nullableUnitResult returns t, parameter type raw substituted with sub,
// but if raw is a function type whose result is a T? that sub makes
// Unit, with the result Unit?, which the substitution loses: the lambda
// of nullableK<Unit> { null } returns null.
func (c *Checker) nullableUnitResult(raw, t types.Type, sub types.Subst) types.Type {
	if raw.K != types.Class || !raw.C.Func || raw.A == nil || t.K != types.Class || t.A == nil || len(raw.A.List) == 0 || len(t.A.List) != len(raw.A.List) {
		return t
	}
	n := len(raw.A.List) - 1
	r := raw.A.List[n].T
	if !r.IsParam() {
		return t
	}
	a, ok := sub[r.Param()]
	if !ok {
		return t
	}
	if u := c.nullableUnit(r, a.T); u != a.T {
		args := slices.Clone(t.A.List)
		args[n].T = u
		t.A = types.MakeArgs(args)
	}
	return t
}

// bareUnitResult returns function type t, but with Unit for a Unit?
// result, as K2 has for a lambda argument that leaves with a bare
// return@l: run<Unit?> l@ { if (b) return@l; "" } is coerced to Unit, and
// its return@l null is a null for Unit. The Unit is a platform one, as a
// Java Function0<Unit>'s, whose lambda's last expression isn't unused.
func bareUnitResult(t types.Type) types.Type {
	if t.K != types.Class || !t.C.Func || t.A == nil || len(t.A.List) == 0 {
		return t
	}
	n := len(t.A.List) - 1
	if r := t.A.List[n].T; r.N && isUnitClass(r) {
		args := slices.Clone(t.A.List)
		u := types.UnitType
		u.P = true
		args[n].T = u
		t.A = types.MakeArgs(args)
	}
	return t
}

// isUnitClass reports whether t is Unit, of any nullability.
func isUnitClass(t types.Type) bool {
	return t.K == types.Unit || t.K == types.Class && t.C.Name == "kotlin/Unit"
}

// outerBounds gives each variable in a lambda's parameter types that has
// no proper bounds, but is another variable of s, with a declared bound,
// that bound, as Kotlin fixes that variable before the lambda: T : Any of
// Box<T : Any>(build { yield(x) }) makes build's Buildee<PTV> a
// Buildee<Any>, whatever x is.
func outerBounds(s *system, params []types.Type) {
	for _, p := range params {
		s.apply(p).Has(func(u types.Type) bool {
			tv := s.unfixedVar(u.NonNull())
			if tv == nil || slices.ContainsFunc(tv.lower, s.proper) || slices.ContainsFunc(tv.upper, s.proper) {
				return false
			}
			for _, l := range tv.lower {
				w := s.unfixedVar(l)
				if w == nil || w == tv || !slices.Contains(tv.upper, l) || slices.ContainsFunc(w.lower, s.proper) || slices.ContainsFunc(w.upper, s.proper) {
					continue
				}
				for _, b := range w.v.Bounds {
					if b = s.apply(b); !b.HasVars() && !(b.K == types.Any && b.N) {
						s.sub(b, l)
						return false
					}
				}
			}
			return false
		})
	}
}

// checkTail checks lambda l, whose result type r has variables of s.
// Without an expected result type, a generic call it ends with that can't
// be inferred on its own is inferred with s, as Kotlin infers a lambda's
// result with the call it is passed to: xs + ys.flatMap { y -> all(y) },
// whose all<T> gets its T from xs's elements, through flatMap's R.
func (c *Checker) checkTail(s *system, l *syntax.Lambda, w lambdaWant, r types.Type) types.Type {
	if !r.HasVars() || w.ret.K != types.Invalid || l.Ref == nil && !endsWithCall(l.Body) && !returnsCall(l) && !endsWithBranches(l.Body) {
		_, bt, _ := c.checkLambda(l, w)
		return bt
	}
	tail := newSystem(c)
	savedBlock, savedSink, savedWant := c.tailBlock, c.tailSink, c.tailWant
	savedSunk := c.lambdasSunk
	c.tailBlock, c.tailSink, c.tailWant = l.Body, tail, tailWant{tail, s, r, savedSunk}
	c.lambdasSunk = false
	if l.Ref != nil {
		// A reference's body, the call it makes, is built by checkRef.
		c.tailBlock = refTail
	}
	_, bt, _ := c.checkLambda(l, w)
	c.tailBlock, c.tailSink, c.tailWant, c.lambdasSunk = savedBlock, savedSink, savedWant, savedSunk
	if len(tail.vars) == 0 && len(tail.fixups) == 0 && len(tail.clAtoms) == 0 {
		return bt
	}
	if len(tail.lambdas) == 0 && len(tail.clAtoms) == 0 && tail.selfInferable(bt) {
		tail.finish()
		return tail.final(bt)
	}
	s.merge(tail)
	return bt
}

// endsWithCall reports whether a block's last statement is a call, which
// is inferred with the call the block's lambda is passed to: as in
// Kotlin, c.foo { c.get() } that build's lambda, for a MyPair<BV, IRR>,
// ends with infers get's T3 from IRR. Not one taking a lambda whose
// parameter types aren't known once its other arguments are, which
// is inferred on its own (see resolve1): build { set(x) } infers build's
// type argument from its lambda.
func endsWithCall(b *syntax.Block) bool {
	if n := len(b.Stmts); n > 0 {
		if es, ok := b.Stmts[n-1].(*syntax.ExprStmt); ok {
			_, ok := es.X.(*syntax.Call)
			return ok
		}
	}
	return false
}

// endsWithBranches reports whether a block's last statement is an if or a
// when whose value is its branches', which, as a call it ends with, is
// inferred with the call the block's lambda is passed to: setOf()'s T in
// flatMapTo(mutableSetOf()) { if (b) setOf() else setOf() } for a Set<X>.
func endsWithBranches(b *syntax.Block) bool {
	if n := len(b.Stmts); n > 0 {
		if es, ok := b.Stmts[n-1].(*syntax.ExprStmt); ok {
			return branchValue(es.X)
		}
	}
	return false
}

// returnsCall reports whether lambda l ends with a return@label of a
// call that takes no lambda, which, as the call it would otherwise end
// with, is inferred with the call l is passed to: T of materialize() in
// run inner@{ return@inner materialize() } for an expected Unit.
func returnsCall(l *syntax.Lambda) bool {
	if n := len(l.Body.Stmts); n > 0 && l.Label != "" {
		es, ok := l.Body.Stmts[n-1].(*syntax.ExprStmt)
		if !ok {
			return false
		}
		if j, ok := es.X.(*syntax.Jump); ok && j.Kind == syntax.RETURN && j.Label == l.Label {
			call, ok := j.X.(*syntax.Call)
			return ok && !hasLambda(call.Args)
		}
	}
	return false
}

// whenTailReturn returns the return@label of lambda l that a when l
// ends with, with only an else branch, ends with, if it is one: the
// lambdaResult's nothingTail.
func whenTailReturn(l *syntax.Lambda) *syntax.Jump {
	if l.Body == nil || len(l.Body.Stmts) == 0 {
		return nil
	}
	es, ok := l.Body.Stmts[len(l.Body.Stmts)-1].(*syntax.ExprStmt)
	if !ok {
		return nil
	}
	w, ok := es.X.(*syntax.When)
	if !ok || len(w.Branches) != 1 || !w.Branches[0].Else {
		return nil
	}
	b := w.Branches[0].Body
	if b == nil || len(b.Stmts) == 0 {
		return nil
	}
	es, ok = b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt)
	if !ok {
		return nil
	}
	j, ok := es.X.(*syntax.Jump)
	if !ok || j.Kind != syntax.RETURN || j.Label == "" || j.Label != l.Label {
		return nil
	}
	return j
}

// lastReturned returns the value of the return@label lambda l ends with.
func lastReturned(l *syntax.Lambda) syntax.Expr {
	return l.Body.Stmts[len(l.Body.Stmts)-1].(*syntax.ExprStmt).X.(*syntax.Jump).X
}

// implicitRecv is the receiver of a lambda with a receiver: this in its
// body, whose members can be used unqualified. depth is the depth of the
// lambda's scope, for captures.
type implicitRecv struct {
	sym   *types.VarSym
	label string
	depth int
	// outer is set on the receivers around an object expression, in its
	// members: the enclosing class's this and lambdas' receivers, which
	// come after the object's own members.
	outer bool
	// class is set on the enclosing class's this among those, which,
	// unlike a lambda's receiver, may use members private to this.
	class bool
	// at is set on a context parameter, in state.ctxs: the number of
	// receivers declared before it, which it is nearer than. outer is set
	// on those around an object expression or a local class too.
	at int
	// owner is the function or lambda whose receiver or context parameter
	// this is: a function's context parameters are as near as its
	// receiver, though at is its index.
	owner any
}

// destructureParams names a lambda's destructured parameters, { (a, b) ->
// ... }, and declares their components at the start of its body: the
// lambda is { p -> val (a, b) = p; ... }, as a for loop over pairs is. It
// does it once, though a lambda can be checked more than once.
func (c *Checker) destructureParams(x *syntax.Lambda) {
	var decls []syntax.Stmt
	for _, p := range x.Params {
		if p.Names == nil || p.Name != "" {
			continue
		}
		c.temps++
		p.Name = fmt.Sprintf("<destructured%d>", c.temps)
		id := &syntax.Ident{Name: p.Name}
		id.P = p.P
		d := &syntax.Destructure{P: p.P, Names: p.Names, NamesP: p.NamesP, Types: p.Types, Annotations: p.EntryAnnotations, Form: p.Form, Init: id}
		if c.paramDestructs == nil {
			c.paramDestructs = map[*syntax.Destructure]bool{}
		}
		c.paramDestructs[d] = true
		decls = append(decls, d)
	}
	if decls != nil {
		x.Body.Stmts = append(decls, x.Body.Stmts...)
	}
}

// lambdaMismatch returns the name of the error of lambda x whose shape
// doesn't fit the function type expected of it: as K2,
// INITIALIZER_TYPE_MISMATCH where x is the initializer of a declaration
// of that type, val f: (Any) -> Unit = { -> }; RETURN_TYPE_MISMATCH or
// ASSIGNMENT_TYPE_MISMATCH where it is a function's result or an
// assignment's value; else ARGUMENT_TYPE_MISMATCH.
func (c *Checker) lambdaMismatch(x *syntax.Lambda) string {
	switch syntax.Expr(x) {
	case c.initExpr:
		return "INITIALIZER_TYPE_MISMATCH"
	case c.valueExpr:
		// A function's result, fun f(): (Int) -> Unit = { -> }, or an
		// assignment's value, f = { -> }.
		return c.valueName
	}
	return "ARGUMENT_TYPE_MISMATCH"
}

// checkedValue checks x, a function's result or an assignment's value,
// with check, noting it as one whose mismatch is the error name (see
// lambdaMismatch).
func (c *Checker) checkedValue(x syntax.Expr, name string, check func() types.Type) types.Type {
	prevX, prevName := c.valueExpr, c.valueName
	c.valueExpr, c.valueName = x, name
	defer func() { c.valueExpr, c.valueName = prevX, prevName }()
	return check()
}

// ownAnonBody checks the body of anonymous function x that doesn't fit
// the function type expected of it, reported, with the types it
// declares, as K2 does: length in fun () = length for a String.() -> Int
// is unresolved.
func (c *Checker) ownAnonBody(x *syntax.Lambda) {
	if x.AnonRecv == nil && len(x.AnonCtx) == 0 {
		// A receiver or context parameters the function lacks.
	} else {
		return
	}
	for _, p := range x.Params {
		if p.Type == nil {
			return
		}
	}
	var w lambdaWant
	if c.anonWant(x, &w) {
		c.checkLambda(x, w)
	}
}

// anonWant gives an anonymous function's types to what is expected of it:
// its receiver's and parameters', which it declares, where the context
// doesn't give them, and its result type, declared or Unit for a block
// body, which the body must have.
func (c *Checker) anonWant(x *syntax.Lambda, w *lambdaWant) bool {
	if !w.known {
		var ps []types.Type
		for _, p := range x.AnonCtx {
			ps = append(ps, c.resolveType(p.Type))
		}
		if x.AnonRecv != nil {
			ps = append(ps, c.resolveType(x.AnonRecv))
		}
		for _, p := range x.Params {
			if p.Type == nil {
				c.errorf(p.P, c.untypedParamName(x, false), "the parameters of an anonymous function need types")
				return false
			}
			ps = append(ps, c.resolveType(p.Type))
		}
		*w = lambdaWant{params: ps, known: true, recv: x.AnonRecv != nil, ctx: len(x.AnonCtx), ret: noWant}
	} else if x.AnonRecv != nil != w.recv && !anonRecvParam(x, *w) && !anonParamRecv(x, *w) {
		c.errorf(x.P, c.lambdaMismatch(x), "the anonymous function's receiver doesn't match the expected function type")
		// As K2, which takes the expected receiver and parameters for its
		// value parameters, in order: a parameter without a type past
		// them has none, as y of fun(x: String, y) for a
		// String.() -> String, or of fun Int.(y) for a () -> String.
		for i, p := range x.Params {
			if p.Type == nil && i >= len(w.params)-w.ctx {
				c.errorf(p.P, c.untypedParamName(x, true), "cannot infer a type for this parameter. Please specify it explicitly.")
			}
		}
		return false
	} else if w.ctx == 0 && len(x.AnonCtx) > 0 && !w.recv && x.AnonRecv == nil && len(x.AnonCtx)+len(x.Params) == len(w.params) {
		// Its context parameters are the leading parameters of the
		// function type expected, as in K2: context(s: String) fun () {}
		// for a (String) -> Unit.
		w.ctx = len(x.AnonCtx)
	} else if len(x.AnonCtx) != w.ctx && !c.leadingContexts(x, *w) && !anonParamRecv(x, *w) {
		c.errorf(x.P, c.lambdaMismatch(x), "the anonymous function's context parameters don't match the expected function type")
		return false
	}
	// Unlike a lambda, an anonymous function is never suspend, nor
	// converted to a suspend function type, as in kotlinc.
	w.suspend = false
	switch {
	case x.AnonRet != nil:
		w.ret, w.check = c.resolveType(x.AnonRet), true
	case x.AnonUnit:
		w.ret, w.check = types.UnitType, true
	}
	return true
}

// markRecvParam notes that e, if it is a lambda with an arrow, may take
// an expected receiver as its first parameter, as K2 lets a lambda that
// isn't analyzed against a parameter's function type: val f: String.() ->
// String = { s -> s }, and id { s: Sample -> } for a Sample.() -> Unit,
// but not takeLambda { s -> s } for a takeLambda(f: String.() -> String).
func (c *Checker) markRecvParam(e syntax.Expr) {
	if l, ok := e.(*syntax.Lambda); ok && l.Arrow && !l.Anon && l.Ref == nil {
		if c.recvParamLambdas == nil {
			c.recvParamLambdas = map[*syntax.Lambda]bool{}
		}
		c.recvParamLambdas[l] = true
	}
}

// leadingContexts reports whether lambda x declares the context
// parameters of the function type expected, and its receiver, as its
// first parameters, which K2 lets one that may take a receiver so (see
// markRecvParam), and an anonymous function that declares neither: { x:
// String, y -> "" } and fun(x: String, y) = "" for a context(String)
// (Int) -> String.
func (c *Checker) leadingContexts(x *syntax.Lambda, w lambdaWant) bool {
	if w.ctx == 0 || len(x.Params) != len(w.params) {
		return false
	}
	if x.Anon {
		return len(x.AnonCtx) == 0 && x.AnonRecv == nil
	}
	return c.recvParamLambdas[x]
}

// anonRecvParam reports whether anonymous function x takes the receiver of
// the function type w expects as its first parameter, as in Kotlin:
// fun(s) = s.length for a String.() -> Int.
func anonRecvParam(x *syntax.Lambda, w lambdaWant) bool {
	return x.Anon && w.recv && x.AnonRecv == nil && len(x.Params) == len(w.params)
}

// anonParamRecv reports whether anonymous function x, with a receiver,
// takes the first parameter of the function type w expects, which has
// none, as its receiver, as in K2: fun Int.(): Int = this for an
// (Int) -> Int; or, declaring no context parameters, the first context
// parameter: fun String.() {} for a context(String) () -> Unit.
func anonParamRecv(x *syntax.Lambda, w lambdaWant) bool {
	return x.Anon && x.AnonRecv != nil && w.known && !w.recv && (len(x.AnonCtx) == w.ctx || len(x.AnonCtx) == 0) &&
		len(w.params) == len(x.AnonCtx)+len(x.Params)+1
}

// tailBelowReturns constrains bt, the type of the call a lambda ends with,
// of system tail, to be below the common supertype of the lambda's other
// results, ts, if they are all known and that holds, and returns that
// supertype if so.
func (c *Checker) tailBelowReturns(tail *system, bt types.Type, ts []types.Type) (types.Type, bool) {
	want := types.InvalidType
	for _, t := range ts {
		if t.K == types.Invalid || t.HasVars() {
			return want, false
		}
		if t.K == types.Nothing {
			continue
		}
		if want.K == types.Invalid {
			want = t
		} else if j, ok := c.join(want, t); ok {
			want = j
		} else {
			return types.InvalidType, false
		}
	}
	if want.K == types.Invalid {
		return want, false
	}
	trial := tail.clone()
	if trial.sub(bt, want); trial.ok {
		*tail = *trial
		return want, true
	}
	return types.InvalidType, false
}

// tailResult returns the type to join the lambda's other results, ts, with
// in place of bt, the type of the call the lambda ends with, of system
// tail, which still has its variables: the common supertype of ts, if bt
// can be below it, as Pair<Int, Int> of run { if (b) return@run 0 to 0;
// 1 to 2 }; else bt as the call infers it on its own, as String of
// run { if (b) return@run 1; id("a") }, which joins with Int as K2's
// common supertype does. Else bt.
func (c *Checker) tailResult(tail *system, bt types.Type, ts []types.Type) types.Type {
	below := tail.clone()
	if want, ok := c.tailBelowReturns(below, bt, ts); ok {
		// That the system is still consistent isn't enough: the literal's
		// Int that A of id(1) is above may only be fixed later, after
		// return@run null bounds it by Nothing?.
		trial := below.clone()
		trial.complete()
		if trial.ok && len(trial.errs) == 0 && trial.proper(bt) && c.subtype(trial.apply(bt), want) {
			*tail = *below
			return want
		}
	}
	if !tail.selfInferable(bt) {
		return bt
	}
	trial := tail.clone()
	trial.complete()
	return trial.apply(bt)
}

// freeStubRun returns the builder's run that s, a pending branch's call's
// system, joins (see joinRun), if no constraint of the run bounds the
// stubs that s's variables are bounded by: as for removeLast() in
// buildList { if (b) removeLast() else add(42) }, K2 can't infer the
// call before the other branches are joined, while after add(42) it can.
func (c *Checker) freeStubRun(s *system) *stubRun {
	r := c.joinRun(s)
	if r == nil {
		return nil
	}
	free := true
	for _, tv := range s.vars {
		for _, b := range append(tv.lower[:len(tv.lower):len(tv.lower)], tv.upper...) {
			s.apply(b).Has(func(u types.Type) bool {
				if u.K == types.TypeVar && c.stubs[u.Param()] == r && r.bounds(u.Param()) {
					free = false
				}
				return false
			})
		}
	}
	if !free {
		return nil
	}
	return r
}

// bounds reports whether a constraint of r relates variable v to a type
// without variables: Int <: E of add(42), not E <: E of a call on the
// builder's receiver.
func (r *stubRun) bounds(v *types.TypeParamSym) bool {
	mentions := func(t types.Type) bool {
		return t.Has(func(u types.Type) bool { return u.K == types.TypeVar && u.Param() == v })
	}
	for _, k := range r.cons {
		if mentions(k[0]) && !k[1].HasVars() || mentions(k[1]) && !k[0].HasVars() {
			return true
		}
	}
	return false
}

// force records t <: u in r as of its at'th constraint, whatever the
// constraints after it say: those that then disagree are dropped, as
// add drops them (see completeBranches).
func (r *stubRun) force(at int, t, u types.Type) {
	if at > len(r.cons) {
		at = len(r.cons)
	}
	later := slices.Clone(r.cons[at:])
	r.cons = append(r.cons[:at:at], [2]types.Type{t, u})
	for _, k := range later {
		r.add(k[0], k[1])
	}
}

// projected reports whether one of t's type arguments is a projection.
func projected(t types.Type) bool {
	t = t.Flex().NonNull()
	if t.A == nil {
		return false
	}
	for i := range t.A.Len() {
		if t.A.Get(i).V != types.Inv {
			return true
		}
	}
	return false
}

// anonModifiers reports the modifiers written on an anonymous function,
// as kotlinc's declaration checkers do for one: it has no name, so it
// can't call itself, be an operator or infix function, or be expected.
func (c *Checker) anonModifiers(mods []syntax.Mod) {
	for _, m := range mods {
		switch m.Name {
		case "inline":
			c.errorf(m.P, "NOT_YET_SUPPORTED_LOCAL_INLINE_FUNCTION", "local inline functions are not yet supported")
		case "tailrec":
			c.warnf(m.P, "NO_TAIL_CALLS_FOUND", "a function is marked as tail-recursive but no tail calls are found")
		case "operator":
			c.errorf(m.P, "INAPPLICABLE_OPERATOR_MODIFIER", "'operator' modifier is inapplicable on this function: illegal function name")
		case "infix":
			c.errorf(m.P, "INAPPLICABLE_INFIX_MODIFIER", "'infix' modifier is inapplicable on this function: must be a member or an extension function")
		case "external":
			c.errorf(m.P, "EXTERNAL_DECLARATION_CANNOT_HAVE_BODY", "external declaration cannot have a body")
		case "suspend":
			c.errorf(m.P, "ANONYMOUS_SUSPEND_FUNCTION", "anonymous suspend functions are prohibited")
		default:
			if m.Name == "expect" {
				// An anonymous function always has a body.
				c.errorf(m.P, "EXPECTED_DECLARATION_WITH_BODY", "'expect' declaration cannot have a body")
			}
			if (m.Name == "expect" || m.Name == "actual") && c.u.notMultiplatform {
				c.errorf(m.P, "NOT_A_MULTIPLATFORM_COMPILATION", "'expect' and 'actual' declarations can be used only in multiplatform projects (-Xmulti-platform)")
			}
			c.errorf(m.P, "WRONG_MODIFIER_TARGET", "modifier '%s' is not applicable to 'anonymous function'", m.Name)
		}
	}
}

// resultRootsAt reports whether the result of lambda x, its last
// statement, is its parameter name or a member of it: p of { p -> p } or
// { p -> p.length }. In a builder's lambda, K2 can't infer such a
// lambda's type, whose result is its parameter's, either: it reports
// the lambda's CANNOT_INFER_IT_PARAMETER_TYPE besides the parameter's
// VALUE_PARAMETER_WITHOUT_EXPLICIT_TYPE.
func resultRootsAt(x *syntax.Lambda, name string) bool {
	if x.Body == nil || len(x.Body.Stmts) == 0 {
		return false
	}
	st, ok := x.Body.Stmts[len(x.Body.Stmts)-1].(*syntax.ExprStmt)
	if !ok {
		return false
	}
	e := st.X
	for {
		switch y := e.(type) {
		case *syntax.Member:
			e = y.X
		case *syntax.Ident:
			return y.Name == name
		default:
			return false
		}
	}
}

// untypedParamName returns K2's name for a parameter of lambda or
// anonymous function x that has no type and none is inferred: a lambda
// passed to a call, or one whose expected type is a function type,
// can't infer it (CANNOT_INFER_VALUE_PARAMETER_TYPE); one elsewhere, as
// a property's initializer or a lambda called right away, needs it
// written (VALUE_PARAMETER_WITHOUT_EXPLICIT_TYPE).
func (c *Checker) untypedParamName(x *syntax.Lambda, known bool) string {
	if known || c.annotArgs > 0 && c.clAnnotationResolution() || c.argLambda(x) || c.itResults[x] {
		// An annotation's argument, @A([{ it -> }]), is a call's too.
		return "CANNOT_INFER_VALUE_PARAMETER_TYPE"
	}
	return "VALUE_PARAMETER_WITHOUT_EXPLICIT_TYPE"
}

// argLambda reports whether lambda x is analyzed as part of a call in
// the file, as K2 does: an argument of a call, the value of a branch of
// an if, a when or a try, or the operand of !!, which are K2's synthetic
// calls, or the result of a lambda argument. It is only asked of lambdas with errors, so the
// file's lambdas are found once, when first asked.
func (c *Checker) argLambda(x *syntax.Lambda) bool {
	if c.argLambdas == nil {
		c.argLambdas = map[*syntax.Lambda]bool{}
		mark := func(b *syntax.Block) {
			if b == nil || len(b.Stmts) == 0 {
				return
			}
			if es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok {
				if l, ok := es.X.(*syntax.Lambda); ok {
					c.argLambdas[l] = true
				}
			}
		}
		var visit func(n any) bool
		visit = func(n any) bool {
			switch n := n.(type) {
			case *syntax.Call:
				for _, a := range n.Args {
					if l, ok := a.(*syntax.Lambda); ok {
						c.argLambdas[l] = true
						mark(l.Body)
					}
				}
			case *syntax.NotNull:
				// {}!!, K2's synthetic checkNotNull({}).
				if l, ok := n.X.(*syntax.Lambda); ok {
					c.argLambdas[l] = true
					mark(l.Body)
				}
			case *syntax.If:
				mark(n.Then)
				mark(n.Else)
			case *syntax.When:
				for _, br := range n.Branches {
					mark(br.Body)
				}
			case *syntax.Try:
				mark(n.Body)
				for _, ct := range n.Catches {
					mark(ct.Body)
				}
			case *syntax.ObjectExpr:
				syntax.InspectClass(n.Decl, visit)
			case *syntax.LocalClass:
				syntax.InspectClass(n.Decl, visit)
			}
			return true
		}
		syntax.InspectClass(&syntax.ClassDecl{Members: c.file.Decls}, visit)
	}
	return c.argLambdas[x]
}

// funTypeNamedArgs reports the named arguments of call x of a value of a
// function type with nparams parameters, named names where its type
// writes them (nil if not known): each is NAMED_ARGUMENTS_NOT_ALLOWED,
// and, as kotlinc, one that names no parameter is NAMED_PARAMETER_NOT_FOUND
// too, and the parameters that the others leave without a value
// NO_VALUE_FOR_PARAMETER. It reports whether those are missing, which
// the call can't be resolved without.
func (c *Checker) funTypeNamedArgs(x *syntax.Call, names []string, nparams int) bool {
	// As K2, a parameter the type doesn't name has the name of
	// FunctionN.invoke's: p1 for the first, the receiver's if it has one.
	names = slices.Clone(names)
	for j := range nparams {
		if j >= len(names) {
			names = append(names, "")
		}
		if names[j] == "" {
			names[j] = fmt.Sprintf("p%d", j+1)
		}
	}
	used := make([]bool, nparams)
	pi, notFound := 0, false
	for i := range x.Args {
		name := x.Name(i)
		switch {
		case x.Trailing() && i == len(x.Args)-1:
			if nparams > 0 {
				used[nparams-1] = true
			}
		case name == "":
			if pi < nparams {
				used[pi] = true
				pi++
			}
		default:
			c.errorf(x.Args[i].Pos(), "NAMED_ARGUMENTS_NOT_ALLOWED", "named arguments are not allowed for function types")
			j := slices.Index(names, name)
			if j < 0 || j >= nparams {
				c.errorf(x.Args[i].Pos(), "NAMED_PARAMETER_NOT_FOUND", "cannot find a parameter with this name: %s", name)
				notFound = true
				continue
			}
			if used[j] {
				// 4.f(p1 = "") of an f: Int.(String) -> Unit, whose
				// receiver is passed for p1.
				c.errorf(x.Args[i].Pos(), "ARGUMENT_PASSED_TWICE", "an argument is already passed for this parameter: %s", name)
				notFound = true
				continue
			}
			used[j] = true
			if j == pi {
				pi++
			}
		}
	}
	if !notFound {
		return false
	}
	missing := false
	for j, u := range used {
		if !u {
			c.errorf(calleePos(x), "NO_VALUE_FOR_PARAMETER", "no value passed for parameter '%s'", names[j])
			missing = true
		}
	}
	return missing
}

// funTypeNames returns the parameter names that the declared function
// type of fun, a variable or property invoked, writes, or nil.
func funTypeNames(fun syntax.Expr) []string {
	var v *types.VarSym
	switch f := fun.(type) {
	case *syntax.Ident:
		v = f.Sym
	case *syntax.Member:
		v = f.Prop
	}
	if v == nil {
		return nil
	}
	var tr *syntax.TypeRef
	switch d := v.Decl.(type) {
	case *syntax.Param:
		tr = d.Type
	case *syntax.PropDecl:
		tr = d.Type
	case *syntax.VarStmt:
		tr = d.Type
	}
	if tr == nil || tr.Ret == nil {
		return nil
	}
	return tr.Names
}

// headerInvoke reports whether the class whose header the code is in
// declares an operator invoke extension of a receiver of type t, which
// its instance, that doesn't exist yet, would dispatch: s() in
// constructor() : super({ s() }) with operator fun String.invoke().
func (c *Checker) headerInvoke(t types.Type) bool {
	cls := c.headerCls()
	if cls == nil || cls.Object || cls.Interface || t.K == types.Invalid {
		return false
	}
	cls.Ensure()
	for _, f := range cls.ExtMethods["invoke"] {
		if f.Operator && c.subtype(t, f.Recv) {
			return true
		}
	}
	return false
}

// unitMismatch names the error of a lambda's result e that isn't the
// Unit expected of it: as K2 names null where a non-null value is
// expected, NULL_FOR_NONNULL_TYPE for return@l null, else
// RETURN_TYPE_MISMATCH.
func unitMismatch(e syntax.Expr) string {
	if isNullLit(e) {
		return "NULL_FOR_NONNULL_TYPE"
	}
	return "RETURN_TYPE_MISMATCH"
}

// nestedRecvVar reports whether params, a lambda's receiver type, a
// variable, and its parameter types, have the receiver's variable in a
// type argument of a parameter's type: K2 analyzes such a lambda as a
// builder's, with the variable unfixed, and reports a receiver that it
// can't infer as CANNOT_INFER_RECEIVER_PARAMETER_TYPE. Of R.() or
// R.(R), it fixes R first and reports R's CANNOT_INFER_PARAMETER_TYPE.
func nestedRecvVar(params []types.Type) bool {
	return nestedRecv(params, types.TypeVar)
}

// nestedRecvParam is nestedRecvVar of a function type's declared
// parameter types, whose receiver is a type parameter.
func nestedRecvParam(params []types.Type) bool {
	return nestedRecv(params, types.TypeParam)
}

func nestedRecv(params []types.Type, k types.Kind) bool {
	r := params[0].Param()
	is := func(u types.Type) bool { return u.K == k && u.Param() == r }
	return slices.ContainsFunc(params[1:], func(t types.Type) bool { return !is(t) && t.Has(is) })
}

// constLit reports whether x is a literal of a number, a character or a
// Boolean.
func constLit(x syntax.Expr) bool {
	switch x.(type) {
	case *syntax.IntLit, *syntax.DoubleLit, *syntax.FloatLit, *syntax.CharLit, *syntax.BoolLit:
		return true
	}
	return false
}

// invokeReceiver reports whether K2 reports the call of fun, of a type
// with no invoke, as an unresolved invoke on it, at the position it
// returns: String::class(x), f()(x), a[i](x), this(x), s!!(x), "$s"(x).
// A property, a.p(x), and a constant, "s"(x), are FUNCTION_EXPECTED.
func invokeReceiver(fun syntax.Expr) (syntax.Pos, bool) {
	switch f := fun.(type) {
	case *syntax.ClassLit:
		if f.Ref != nil {
			return f.Ref.P, true
		}
		if f.X != nil {
			return syntax.StartPos(f.X), true
		}
		return f.P, true
	case *syntax.Call, *syntax.Index, *syntax.This, *syntax.NotNull:
		return syntax.StartPos(fun), true
	case *syntax.StringLit:
		for _, p := range f.Parts {
			if p.X != nil {
				return f.P, true
			}
		}
	}
	return syntax.Pos{}, false
}

// resultLambda returns the lambda that lambda x's body ends with, its
// result, or nil.
func resultLambda(x *syntax.Lambda) *syntax.Lambda {
	if x.Body == nil || len(x.Body.Stmts) == 0 {
		return nil
	}
	if es, ok := x.Body.Stmts[len(x.Body.Stmts)-1].(*syntax.ExprStmt); ok {
		if l, ok := es.X.(*syntax.Lambda); ok && !l.Anon && l.Ref == nil {
			return l
		}
	}
	return nil
}

// needsParams reports whether lambda l, of no expected type, needs
// parameters: it declares them without types, its body names an it that
// nothing in scope is, or the lambda it results in needs them.
func (c *Checker) needsParams(l *syntax.Lambda) bool {
	if l.Arrow {
		return len(l.Params) > 0 && !slices.ContainsFunc(l.Params, func(p *syntax.LambdaParam) bool { return p.Type != nil })
	}
	if v, _, _ := c.scope.lookup("it"); v != nil {
		return false
	}
	uses := false
	syntax.Inspect(l.Body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.Lambda:
			return false // its own it
		case *syntax.Ident:
			uses = uses || n.Name == "it"
		}
		return !uses
	})
	if uses {
		return true
	}
	r := resultLambda(l)
	return r != nil && c.needsParams(r)
}
