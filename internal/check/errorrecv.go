package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// errorRecvExts returns the extensions named name that a call on a
// receiver of the error type could resolve to, each with that receiver.
func (c *Checker) errorRecvExts(name string, x *syntax.Call, rt types.Type) []callee {
	cands := c.extCalleesFor(name, types.NothingType, x)
	for i := range cands {
		cands[i].ext = rt
	}
	return cands
}

// ownRecv reports whether extension f's receiver's type mentions one of
// its own type parameters: T of fun <T> T.let(), E of CheckTypeInv<E>._().
func ownRecv(f *types.FunSym) bool {
	return f.Recv.Has(func(u types.Type) bool { return u.K == types.TypeParam && slices.Contains(f.TypeParams, u.Param()) })
}

// errorRecvExt resolves call x of fn.Name on fn.X, whose type rt is an
// error type whose members K2 reports (see reportedError), among the
// extensions of the name, as K2 does: an extension whose receiver's type
// is a class's, as Any.ext(), takes the error type, but one whose
// receiver's type has its own type parameters constrains them by the
// error type, which makes it inapplicable (ConstraintInjector's
// ConstrainingTypeIsError), so that the call reports the receiver's
// mismatch and that none of its type parameters is inferred, and its
// arguments are checked with the error type for them. a.foo().let { }
// of an ambiguous a.foo(): T and R at let, the lambda's it, and the
// members of it, which are unresolved. Several such extensions, or none,
// are left to the caller.
//
// Of another error type, as K2's of a name it couldn't resolve, whose
// calls' receiver mismatches it doesn't report (ErrorNodeDiagnostic-
// CollectorComponent's cannotBeResolved), a call on a receiver as
// written, or infix, is resolved so too, without the mismatch: zz.to(1)
// and zz to 1 report A and B at to. Of a call on an implicit receiver,
// only one that takes a lambda, for which errorRecvCall reports what
// nothing infers: its lambda is checked with the error type for those
// type parameters too, as K2 checks it. zz() checkType { _<Int>() }
// reports T at checkType and _'s receiver.
func (c *Checker) errorRecvExt(x *syntax.Call, fn *syntax.Member, rt types.Type, want types.Type, sink *system) (types.Type, bool) {
	if isDynamic(rt) || isPlaceholder(rt) || anyMember[fn.Name] { // K2 finds Any's members
		return types.InvalidType, false
	}
	reported := reportedError(rt)
	lambda := slices.ContainsFunc(x.Args, func(a syntax.Expr) bool { l, ok := a.(*syntax.Lambda); return ok && l.Ref == nil })
	if !reported && !lambda && !fn.Written && !x.Infix {
		return types.InvalidType, false
	}
	cands := c.errorRecvExts(fn.Name, x, rt)
	var plain []callee
	for _, cl := range cands {
		if !ownRecv(cl.f) {
			plain = append(plain, cl)
		}
	}
	if len(plain) > 0 && !reported {
		if !fn.Written || c.componentCalls[x] {
			return types.InvalidType, false
		}
		// As K2, the call resolves, to a value of its type, but the
		// errors of its candidates, whose receiver is an error, aren't
		// reported, but for those in its arguments: a.foo1()("1") of an
		// unresolved a and Any.foo1(): (Int) -> Unit is the invoke's
		// ARGUMENT_TYPE_MISMATCH, a.foo2("") nothing.
		var ambiguous bool
		if len(plain) > 1 {
			ambiguous = c.errorRecvAmbiguous(x, plain, c.argTypes(x))
		}
		n := len(c.errs)
		t := c.resolve(x, plain, want, sink)
		if ambiguous {
			t = types.InvalidType
		}
		at := map[syntax.Pos]bool{x.P: true, fn.P: true}
		for _, a := range x.Args {
			at[syntax.StartPos(a)] = true
		}
		c.errs = append(c.errs[:n], slices.DeleteFunc(slices.Clone(c.errs[n:]), func(e *syntax.Error) bool {
			return at[e.Pos] && e.Name != "UNRESOLVED_REFERENCE"
		})...)
		if x.Sym == nil {
			return types.InvalidType, true
		}
		return t, true
	}
	if len(plain) > 0 {
		// As K2, which doesn't report the ambiguity of candidates that
		// all take an error type (mapConeAmbiguityError), but for a
		// destructuring declaration's componentN, which it reports as
		// COMPONENT_FUNCTION_AMBIGUITY (see componentMissing).
		n := len(c.errs)
		t := c.resolve(x, plain, want, sink)
		if !c.componentCalls[x] {
			c.errs = append(c.errs[:n], slices.DeleteFunc(slices.Clone(c.errs[n:]), func(e *syntax.Error) bool {
				return e.Pos == x.P && (e.Name == "OVERLOAD_RESOLUTION_AMBIGUITY" || e.Name == "NONE_APPLICABLE")
			})...)
		}
		return t, true
	}
	if !reported && len(cands) == 0 && fn.Written && fn.Name == "plus" && x.Names == nil && len(x.Args) == 1 && !isSpread(x.Args[0]) && len(x.TypeArgs) == 0 {
		// The built-in String?.plus(Any?), the only plus where no
		// extension of the name is in scope, as of the minimal standard
		// library: zz.plus(1) is a String (see errorRecvOperator).
		c.argValue(&x.Args[0], types.AnyType.Nullable(), nil)
		return types.StringType, true
	}
	if len(cands) != 1 {
		return types.InvalidType, false
	}
	f := cands[0].f
	if x.Names != nil || slices.ContainsFunc(x.Args, func(a syntax.Expr) bool { return isSpread(a) }) || len(x.Args) > len(f.Params) {
		return types.InvalidType, false
	}
	explicit := len(x.TypeArgs) == len(f.TypeParams)
	if lambda {
		c.errorRecvCall(x, fn)
	}
	if !explicit {
		given := lambdaGiven(x, f)
		for _, v := range f.TypeParams {
			msg := "cannot infer type for type parameter '" + v.Name + "'. Specify it explicitly."
			if !given[v] && !c.hasErrorAt(fn.P, msg) {
				c.errorf(fn.P, "CANNOT_INFER_PARAMETER_TYPE", "%s", msg)
			}
		}
	}
	if reported {
		c.errorf(fn.P, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "candidate '%s' is inapplicable because of a receiver type mismatch. Actual receiver type is '%s'.", fn.Name, rt)
	}
	sub := types.Subst{}
	var targs []types.Type
	if explicit {
		targs = c.typeArgs(x)
	}
	for i, v := range f.TypeParams {
		t := errorNotNull
		if explicit {
			t = targs[i]
		}
		sub[v] = types.Arg{T: t}
	}
	for i := range x.Args {
		p := f.Params[i].Type
		if f.Params[i].Vararg {
			p = types.VarargElem(p)
		}
		c.argValue(&x.Args[i], sub.ApplyIn(p), f)
	}
	if r := sub.Apply(f.Ret); r.K != types.Invalid {
		return r, true
	}
	return errorNotNull, true
}

// errorArgRecv reports whether receiver type recv is passed for f's
// receiver type decl where decl has one of f's own type parameters and
// recv an error type whose members K2 reports (reportedError): K2
// constrains the type parameter by the error type, which makes f
// inapplicable (ConstrainingTypeIsError), as _<Int>() on the receiver of
// the lambda of a checkType whose receiver has an error type, a
// CheckTypeInv<E> whose E isn't inferred.
func errorArgRecv(recv, decl types.Type, f *types.FunSym) bool {
	if decl.K == types.TypeParam {
		return slices.Contains(f.TypeParams, decl.Param()) && reportedError(recv) && !isDynamic(recv) && !isPlaceholder(recv)
	}
	if recv.K != types.Class || decl.K != types.Class || recv.C != decl.C || recv.A == nil || decl.A == nil || recv.A.Len() != decl.A.Len() {
		return false
	}
	for i := range recv.A.Len() {
		if errorArgRecv(recv.A.Get(i).T, decl.A.Get(i).T, f) {
			return true
		}
	}
	return false
}

// errorRecvOperator resolves binary operator x on an operand of type xt,
// the error type of a name K2 couldn't resolve, whose members it doesn't
// report (see errorRecvExt), and an operand of type yt, to the one
// operator extension of the name in scope whose receiver's type has no
// type parameters of its own and that takes yt, as K2 does: it + 1 of an
// unresolved it is the minimal standard library's String?.plus(Any?), a
// String (AutoCreatedIt.kt). The full standard library's several plus
// extensions are ambiguous, which K2 doesn't report, an error type.
func (c *Checker) errorRecvOperator(x *syntax.Binary, xt, yt types.Type) (types.Type, bool) {
	name := binaryOpName(x.Op)
	// A collection literal without listOf is no type, but still the
	// built-in plus's Any? argument: [0] + [1] is a String
	// (collectionLiteralAsReceiver.kt).
	clPlus := yt.K == types.Invalid && name == "plus" && c.clUnresolvedAt(x.Y)
	if xt.K != types.Invalid || isDynamic(xt) || isPlaceholder(xt) || reportedError(xt) || name == "" || anyMember[name] || yt.K == types.Invalid && !clPlus {
		return types.InvalidType, false
	}
	var plain []callee
	for _, cl := range c.errorRecvExts(name, nil, xt) {
		if !ownRecv(cl.f) {
			plain = append(plain, cl)
		}
	}
	if len(plain) == 0 && name == "plus" {
		return types.StringType, true // the built-in String?.plus(Any?)
	}
	if clPlus {
		return types.InvalidType, false
	}
	if len(plain) != 1 {
		return types.InvalidType, false
	}
	f := plain[0].f
	if !f.Operator || len(f.TypeParams) > 0 || len(f.Params) != 1 || f.Params[0].Vararg || !c.subtype(yt, f.Params[0].Type) || f.Ret.K == types.Invalid {
		return types.InvalidType, false
	}
	return f.Ret, true
}

// errorRecvAmbiguous reports whether call x on a receiver of the error
// type of a name K2 couldn't resolve, among candidates cands, extensions
// that take the error type, whose arguments have types ts, has two
// candidates that take its arguments whose receivers' types are neither
// a subtype of the other: K2 compares the receivers as parameters, so
// that neither is more specific, an ambiguity it doesn't report, of an
// error type. zz.plus(1) of the full standard library's String?.plus(Any?)
// and IntArray.plus(Int) is no IntArray.
func (c *Checker) errorRecvAmbiguous(x *syntax.Call, cands []callee, ts []types.Type) bool {
	var fit []*types.FunSym
	for _, cl := range cands {
		if cl.f.Recv.K != types.Invalid && c.mayTake(cl.f, x) && c.takeTypes([]*types.FunSym{cl.f}, x, ts) {
			fit = append(fit, cl.f)
		}
	}
	for i, f := range fit {
		for _, g := range fit[i+1:] {
			if !c.subtype(f.Recv, g.Recv) && !c.subtype(g.Recv, f.Recv) {
				return true
			}
		}
	}
	return false
}
