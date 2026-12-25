package check

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Type inference for calls of generic functions and constructors.
//
// Each type parameter of the callee becomes an inference variable, and
// each argument adds a constraint arg <: param. Constraints are reduced
// to lower and upper bounds on variables, by subtyping through generic
// supertypes and type arguments. Completing the system fixes each
// variable to the common supertype of its lower bounds, or failing
// that, its most specific upper bound.
//
// A generic call that is itself an argument of another call is not
// completed on its own: its variables join the outer call's system, so
// takesBox(Box(null)) infers Box's T from what takesBox expects. The
// inner call's type keeps its variables until the outer call completes
// and runs the fixups, which write the final types into the tree.

// tvar is an inference variable and its bounds.
type tvar struct {
	v     *types.TypeParamSym
	pos   syntax.Pos
	lower []types.Type
	upper []types.Type
	lits  []*syntax.IntLit // integer literals passed for the variable: Int, or Long if needed
	// built is set on a builder's variable once its lambda's run has
	// inferred it (see stubInference): K2 keeps it a variable of the
	// call's system until that completes, so the bounds it is in aren't
	// proper for fixing another variable before a later lambda (see
	// fixRelated).
	built bool
	// builtLow is set on a variable in the result type of a lambda that
	// ends with such a builder's call, R of first = { buildList { } }
	// for a () -> List<R>: K2 keeps it open for the call's later
	// lambdas, which it checks in the shared system (see openLambdas).
	builtLow bool
	// args are the arguments passed for a parameter of the variable's
	// type itself, as e of fun <E : B> f(e: E): one whose type isn't
	// within the bound is K2's ARGUMENT_TYPE_MISMATCH.
	args []syntax.Expr
	// argsIn are the arguments passed for a parameter whose type has the
	// variable in it, not as the type itself, as Inv<E> of f(x: Inv<E>):
	// out of a proper bound by such an argument's type, K2's argument
	// doesn't fit (see fix).
	argsIn []syntax.Expr
	// interLow are the intersections K2 would make a lower constraint of
	// the variable, as the type argument of a supertype that each
	// component of an intersection has: Int & Double of T for
	// IntRange & List<Double> <: Iterable<T>. kc forks over the
	// components instead (see forkSups); noteEmptyIntersection warns of
	// them.
	interLow [][]types.Type
	// coercedUnits counts the lower bounds Unit that empty lambdas gave,
	// which aren't input types (see onlyInputOK).
	coercedUnits int
	// inCapt are the lower bounds that are only the types of arguments
	// with an in projection among their type arguments, Inv<in Number>
	// for T of contains(element: T): in K2 the argument's type is
	// captured, which is never what the call infers (see onlyInputOK).
	inCapt []types.Type
	fixed  bool
	// star is set when the variable stands for a captured star
	// projection, as T in KClass<T>.java for a KClass<*>: without other
	// bounds, it is its declared bound.
	star bool
	// starArg is set when star is for a star projection of an argument's
	// type, which is then known whatever variables the variable is equal
	// to; not for the parameters of a delegate's operators.
	starArg bool
	// selfStarArg is set when the variable is the capture of a star
	// projection of an argument's type, not within a type argument, for a
	// type parameter with a self type for its bound: B of Box<*> for
	// Box<B : Parent<B>>, whose value kc approximates (see captured).
	selfStarArg bool
	// proj is set when it stands for a captured out or in projection, as
	// T in Array<T> for an Array<out Enum<*>>: the capture is within T's
	// bounds, even where its approximation isn't.
	proj bool
	// call is the call whose type parameter the variable stands for, and
	// viaFix is set once it is constrained by a type another variable is
	// fixed to: of an argument's call, such a variable out of its bound
	// makes the outer call K2's TYPE_MISMATCH, and its own call is only
	// warned of, with outerBound the bound (see fix).
	call   *syntax.Call
	viaFix bool
	// ownLower is set once a lower bound is added other than by fixing
	// another variable.
	ownLower   bool
	outerBound types.Type
	// captBound is set if the variable's bound is a captured type, of out
	// X or *, only Nothing is a subtype of.
	captBound bool
	// captRec is set with captBound where the class's type parameter
	// that is captured has a bound over itself, B : Foo<B> of a Foo<*>:
	// K2 then finds the member unusable, MEMBER_PROJECTED_OUT.
	captRec bool
	// capt is the projection the variable is equal to, as T of Array<T>
	// is the capture of an Array<out Int>'s argument: the variable is
	// fixed to it, which Subst approximates as Kotlin does, out Int in
	// an invariant argument and Int at the top level (V is Inv if none).
	capt types.Arg
	// captures counts the projections of arguments' types the variable
	// is equal to at the top level of a parameter's type, as T of
	// MutableList<T> for a MutableList<out Number>: each is a capture of
	// its own, so a second one, even of the same value's type, is
	// another type that the variable can't be equal to as well.
	captures int
	// invRet is set when the variable is in an invariant or contravariant
	// position of its call's result type, as T of Bar<T>, where K2 infers
	// it from a T <: V? as T rather than T & Any.
	invRet bool
	// synth is set for a variable kc adds, which isn't a type parameter
	// the code can give: openResult's. One without bounds, of a lambda
	// whose body has errors, is the error type, without another error.
	synth bool
	// branch is set for the variable of an if's or a when's lambda
	// branches (see sinkLambda).
	branch bool
	// approx is set when the variable was fixed to the approximation of
	// a captured star, of its own bounds or a projection's, whose
	// bounds K2 doesn't check (see noteInferredBounds).
	approx bool
	// argOut is set when an argument passed for the variable is out of
	// its bound, which K2 reports as the argument's mismatch, not
	// inferring the variable.
	argOut bool
	// boundErr is set when the value the variable was fixed to is out of
	// one of its bounds, reported as an error.
	boundErr bool
	// warnBounds is set for a variable whose bounds K2 doesn't solve as
	// constraints, but only checks the type argument against once the
	// call is complete, which warns (see noteInferredBounds): of a type
	// argument kc adds to a call given too few, or of the provideDelegate
	// of a delegate whose type is inferred with its operators.
	warnBounds bool
	// recvOut is set when the call's receiver gives the variable a type
	// out of one of its proper bounds: K2 finds the candidate doesn't take
	// the receiver, as 1.c() of <T : A> T.c() (see Checker.recvOutOfBounds).
	recvOut bool
	// recvNullCapt is set with recvOut when the receiver gives T? the
	// capture of an out projection (see recvNullableCapture): the call
	// is the receiver's error alone, not the variable's too.
	recvNullCapt bool
	// boundUp are the upper bounds that come from another variable's
	// declared bound, which, as K2's DeclaredUpperBoundConstraintPosition,
	// don't make the variable ready to fix.
	boundUp []types.Type
	// declUp are the upper bounds added from the declared bounds of the
	// call's own type parameters, R <: T of <T : A, R : T>: a variable
	// with no other constraints can't be inferred, as K2 has it.
	declUp []types.Type
	// throwUp is set on a variable of a Java method's Throwable-bounded
	// type parameter that only a converted fun interface mentions (see
	// inferThrowableBounds): its declared bound is then a constraint it
	// is fixed to, as K2's ThrowableUpperBoundAllowingToFixIntoIt.
	throwUp bool
	// inflexUp are the upper bounds Foo! that a V! <: Foo gave in a
	// non-trivial direct incorporation, which the variable's lower
	// bounds are then constrained by as Foo, as K2's
	// forceInflexibilityForUpperTypeAtDirectIncorporation: a
	// MyComparable? passed for T of a Java <T extends Comparable<? super
	// T>> assertThat(T) gives T <: MyComparable!, which then rejects the
	// candidate.
	inflexUp []types.Type
	// selectUp is set when the variable is the type of a branch of an if
	// or a when whose result's variable is its upper bound too, which it
	// can be inferred with (see selectBound).
	selectUp bool
	// uninferred is set when the variable was fixed without a value, as
	// its call's error: a bound that is it says nothing of another
	// variable, which can't be inferred either, as K of id(materialize())
	// (see fix).
	uninferred bool
	// tailLow are the variables that a lambda's result variable has as
	// lower bounds from the last expression of its body, checked before
	// the variable's expected type was known: T of materializeNumber() in
	// run { materializeNumber() } (see dropTailLowers).
	tailLow []types.Type
	// wantUp are the upper bounds added from the type expected of the
	// call, T <: String of val s: String = run { }, which a lambda's
	// result that contradicts them is reported against (see
	// postponedLambda).
	wantUp []types.Type
	// noInferUp is the type expected of a call whose result, the
	// variable, is annotated @NoInfer: as K2's constraint of a @NoInfer
	// type, it infers nothing, but a lambda's result that contradicts it
	// is reported against it (see postponedLambda).
	noInferUp []types.Type
	// wantArg is set when one of wantUp is a type argument's, T of a
	// Supplier<T> for a Supplier<String>: K2's equality constraint,
	// which a lambda's result can't make T otherwise.
	wantArg bool
	// argCall is set when the type expected of the call is the type of a
	// parameter it is passed for: the call, whose mismatch a lambda's
	// result that contradicts wantUp is, as K2 reports it:
	// takeString(run { 1 }).
	argCall syntax.Expr
	// flexNull is set when null is passed for the variable's flexible
	// type, V!: as K2's nullability constraint, it makes the variable
	// Nothing? only if no other bound decides it, as T of a Java
	// JavaBox<T>(T) for JavaBox(null) is.
	flexNull bool
	// typeArgUp are the upper bounds added from a parameter's type that
	// the call's explicit type arguments give: as K2's constraints
	// derived through those arguments' variables, they don't keep a
	// flexNull variable from being Nothing?, so foo2<String>(JavaBox(null))
	// for fun <S> foo2(a: JavaBox<out S>) is a mismatch where
	// foo3(JavaBox(null)) for foo3(a: JavaBox<out String>) isn't (KT-67825).
	typeArgUp []types.Type
	// flexLower are the nullable lower bounds added from arguments passed
	// for the variable's flexible type, Foo? <: V!: as K2's Foo? <: V?, an
	// equality constraint V = Foo still holds with them (see
	// equalityWins), so JavaBox(s) for a String? s is a JavaBox<String>
	// where one is expected.
	flexLower []types.Type
	// strictFlex is set for the variables of a typealias's constructor,
	// whose Foo? <: V! K2 keeps as Foo? <: V: kotlin.collections.HashSet(
	// setOf(null)) is a HashSet<Nothing?> where a Set<String> is expected,
	// though java.util.HashSet(setOf(null)) isn't.
	strictFlex bool
	// argUp are the upper bounds added in a type argument while an
	// argument is constrained by its parameter's type, not one that
	// explicit type arguments give: with them, a variable whose nullable
	// lower bounds all come from its flexible type is that type's platform
	// form (see flexArgWins). argTopUp are those added at the top level,
	// T! <: String of eat(J.transform(null)), which, as K2's, don't
	// decide a variable null is passed for (see platformUpper).
	argUp, argTopUp []types.Type
	// strictArg are the bounds added from a parameter's type in which
	// the call's explicit type arguments are not flexible, as String of
	// kg<String>(JavaBox(s)) for fun <S> kg(b: JavaBox<S>): K2 holds
	// neither Foo? <: V! nor null passed for V! with them, so that call
	// is a mismatch for a String? s, and so is kg<String>(JavaBox(null)).
	strictArg []types.Type
}

// inferError is an error of inference, which kotlinc names name.
type inferError struct {
	pos  syntax.Pos
	name string
	msg  string
}

type system struct {
	c *Checker
	// nontrivial is set while a lower bound that isn't a variable is
	// constrained by an upper bound of the same variable, K2's
	// non-trivial direct incorporation (see tvar.inflexUp).
	nontrivial bool
	// equality counts the invariant type arguments being constrained,
	// K2's equality constraints, of which a V! = Foo gives no
	// tvar.inflexUp.
	equality int
	vars     []*tvar
	byVar    map[*types.TypeParamSym]*tvar
	vals     types.Subst // fixed variables
	fixups   []func(*system)
	errs     []inferError
	// inCaptMismatch is set where the capture of an argument's call's
	// in K is below a proper out X, which K2 reports at the call (see
	// subArgs), not at the argument.
	inCaptMismatch bool
	// lambdas are lambda arguments not checked yet. A generic call that is
	// an argument of another call leaves those whose parameter types are
	// still unknown to the outer call.
	lambdas []pendingLambda
	// csrAtoms are the simple names passed for a parameter whose type
	// has variables that resolve only by it, as context-sensitive
	// resolution finds them, once the system is complete (see
	// resolveCSRAtoms).
	csrAtoms []csrAtom
	// clAtoms are the collection literals passed for a parameter whose
	// type is a variable, resolved by its bounds once the system is
	// complete (see resolveCLAtoms).
	clAtoms []clAtom
	// openLambdas are, for the system of a call that is an argument of
	// another, the lambdas without parameter types passed before it to
	// the other: see afterOpenLambda.
	openLambdas []*syntax.Lambda
	ok          bool // false once a constraint cannot hold
	// apart is set for a call in a builder's lambda whose constraints
	// contradict the builder's run (see joinChecked): the run is solved
	// without it, and it is completed on its own with the result.
	apart bool
	// nothingFix makes the variables it can't infer Nothing, besides the
	// error: a builder's, whose lambda isn't inferred, as K2 fixes them
	// (see lambdaResult.nothingTail).
	nothingFix bool
	depth      int
	// nest counts the type arguments that sub is inside of: only a top-level
	// argument's projection is captured.
	nest int
	// contra counts the in-projected type arguments sub is inside of.
	contra int
	// declaring is set while the declared bounds of fresh variables are
	// added (see tvar.declUp).
	declaring int
	// expecting is set while the type expected of the call is added (see
	// tvar.wantUp).
	expecting int
	// typeArgs is set while an argument is constrained by a parameter's
	// type that explicit type arguments give (see tvar.typeArgUp).
	typeArgs int
	// argParams is set while an argument is constrained by its
	// parameter's type (see tvar.argUp).
	argParams int
	// call is the call the system infers, of whose arguments' calls it
	// takes over the variables (see tvar.call); fixing is the variable
	// being fixed, while the constraints of its value are added.
	call   *syntax.Call
	fixing *tvar
	// argOf is set on the system of a call that is an argument whose
	// parameter's type is the type expected of it.
	argOf syntax.Expr
	// pcla is set on a builder's run's trial system (see stubRun.fixAll),
	// which tells a variable out of its bound by UPPER_BOUND_VIOLATED.
	pcla bool
	// argCall is the call, an argument, whose expected type is added
	// while expecting is set and it is (see tvar.argCall).
	argCall syntax.Expr
	// inArgs is set while an argument whose type has an in projection
	// among its type arguments is constrained by its parameter's type
	// (see tvar.inCapt).
	inArgs int
	// strictArgs is set while an argument is constrained by a parameter's
	// type in which explicit type arguments are not flexible (see
	// tvar.strictArg).
	strictArgs int
	// forks are the fork points not resolved yet (see fork).
	forks []fork
	// wholeForks is set where a fork's branch is taken only if the whole
	// system then holds (see solves): in a builder's run, whose forks K2
	// resolves once its lambda is analyzed. Elsewhere the first branch
	// that its own constraints allow is.
	wholeForks bool
	// dep is the builder's run whose variables the call's receiver,
	// arguments or expected type mention (see dependentRun): finish then
	// completes it as K2's postponed call.
	dep *stubRun
	// elvisRet and elvisWant are the result type of a call on the left
	// of an elvis and the right sides whose type gives it, where nothing
	// else is expected (see elvisHint).
	elvisRet  types.Type
	elvisWant []syntax.Expr
	// stubOut is the type parameter whose variable captures an out
	// projection of a builder's variable, which can't be inferred (see
	// sub): the argument of that type doesn't fit either (see
	// stubOutArgs).
	stubOut *types.TypeParamSym
}

// fork is K2's fork point: an intersection below a class type through
// more than one of its components, A<Int> & A<T> <: A<F>, each giving
// other constraints. The first consistent with the others is taken.
type fork struct {
	sups []types.Type // the components' instances of b's class
	b    types.Type
}

func newSystem(c *Checker) *system {
	return &system{c: c, ok: true}
}

// fresh adds a variable for each type parameter in ps and returns base
// extended with the substitution of parameters by variables.
func (s *system) fresh(ps []*types.TypeParamSym, base types.Subst, pos syntax.Pos) types.Subst {
	if len(ps) == 0 {
		return base // nothing to add; no caller changes the substitution
	}
	sub := make(types.Subst, len(base)+len(ps))
	for p, a := range base {
		sub[p] = a
	}
	if s.byVar == nil {
		s.byVar = map[*types.TypeParamSym]*tvar{}
	}
	vs := make([]*types.TypeParamSym, len(ps))
	for i, p := range ps {
		vs[i] = &types.TypeParamSym{Name: p.Name, Var: p.Var, Index: p.Index, Owner: p.Owner, Origin: p}
		sub[p] = types.Arg{T: types.VarType(vs[i])}
	}
	for i, p := range ps {
		tv := &tvar{v: vs[i], pos: pos}
		for _, b := range p.Bounds {
			if b.IsParam() && !b.N && (base[b.Param()].V == types.Out || base[b.Param()].V == types.Star) {
				// Below a capture of out X or *, as T : B of a Foo<*>'s
				// fun <T : B> bar(t: T), is only Nothing: no argument is.
				tv.captBound = true
				cp := b.Param()
				tv.captRec = tv.captRec || slices.ContainsFunc(cp.Bounds, func(u types.Type) bool {
					return u.Has(func(w types.Type) bool { return w.IsParam() && w.Param() == cp })
				})
			}
			if !b.IsParam() && b.Has(func(u types.Type) bool {
				return u.IsParam() && base[u.Param()].V != types.Inv && base[u.Param()].T.K != types.Invalid
			}) {
				// A bound with a receiver's projection holds its capture,
				// approximated as K2 approximates it in a parameter's
				// type: E : Out<T> of an A<out CharSequence> is
				// Out<Nothing>, G : In<T> an In<CharSequence> (see
				// typeArgBounds).
				vs[i].Bounds = append(vs[i].Bounds, sub.ApplyParam(b))
				continue
			}
			vs[i].Bounds = append(vs[i].Bounds, sub.Apply(b))
		}
		s.vars = append(s.vars, tv)
		s.byVar[vs[i]] = tv
	}
	// A bound that mentions another of the variables relates them: C's
	// in <C : Iterable<T>> gives T from C's argument, as in onEach. So
	// does one that mentions a builder's variable that stubInference
	// infers: S of yieldAll<S : T>(seq: Inv<S>) on an Inv<U> is U's.
	for i := range ps {
		for _, b := range vs[i].Bounds {
			other := b.Has(func(u types.Type) bool {
				return u.K == types.TypeVar && u.Param() != vs[i] && (s.byVar[u.Param()] != nil || s.c.stubs[u.Param()] != nil)
			})
			if other {
				s.declaring++
				s.addUpper(s.byVar[vs[i]], b)
				s.declaring--
			}
		}
	}
	return sub
}

func (s *system) clone() *system {
	if len(s.vars) == 0 && len(s.fixups) == 0 && len(s.errs) == 0 && len(s.lambdas) == 0 && len(s.csrAtoms) == 0 && len(s.clAtoms) == 0 {
		return &system{c: s.c, ok: s.ok, call: s.call}
	}
	// Every write to vals and byVar makes them first if they are nil.
	n := &system{c: s.c,
		fixups: append([]func(*system){}, s.fixups...), errs: append([]inferError{}, s.errs...), ok: s.ok,
		lambdas: append([]pendingLambda{}, s.lambdas...), csrAtoms: slices.Clip(s.csrAtoms), clAtoms: slices.Clip(s.clAtoms), forks: slices.Clip(s.forks), wholeForks: s.wholeForks, call: s.call, argOf: s.argOf, pcla: s.pcla}
	if len(s.vars) > 0 {
		n.byVar = make(map[*types.TypeParamSym]*tvar, len(s.vars))
		n.vars = make([]*tvar, 0, len(s.vars))
	}
	if len(s.vals) > 0 {
		n.vals = make(types.Subst, len(s.vals))
	}
	// The copies of the variables in one block, and of each one's lower
	// and upper bounds in another, whose parts are capped so that an
	// append to one doesn't write into the next.
	block := make([]tvar, len(s.vars))
	nb := 0
	for _, tv := range s.vars {
		nb += len(tv.lower) + len(tv.upper)
	}
	bounds := make([]types.Type, 0, nb)
	for i, tv := range s.vars {
		block[i] = *tv
		c := &block[i]
		start := len(bounds)
		bounds = append(bounds, tv.lower...)
		c.lower = bounds[start:len(bounds):len(bounds)]
		start = len(bounds)
		bounds = append(bounds, tv.upper...)
		c.upper = bounds[start:len(bounds):len(bounds)]
		c.wantUp = slices.Clip(tv.wantUp)
		c.noInferUp = slices.Clip(tv.noInferUp)
		c.tailLow = slices.Clip(tv.tailLow)
		c.typeArgUp = slices.Clip(tv.typeArgUp)
		c.flexLower = slices.Clip(tv.flexLower)
		c.inflexUp = slices.Clip(tv.inflexUp)
		c.argUp, c.argTopUp = slices.Clip(tv.argUp), slices.Clip(tv.argTopUp)
		c.strictArg = slices.Clip(tv.strictArg)
		c.inCapt = slices.Clone(tv.inCapt)
		// declUp is edited in place (see addUpper), and boundUp appended to:
		// a clone that shared them would change the system it is a copy of.
		c.declUp = slices.Clone(tv.declUp)
		c.boundUp = slices.Clone(tv.boundUp)
		c.lits = append([]*syntax.IntLit{}, tv.lits...)
		c.args = slices.Clip(tv.args)
		c.argsIn = slices.Clip(tv.argsIn)
		c.interLow = slices.Clip(tv.interLow)
		n.vars = append(n.vars, c)
		n.byVar[c.v] = c
	}
	for k, v := range s.vals {
		n.vals[k] = v
	}
	return n
}

// merge takes over o's variables, constraints and fixups.
func (s *system) merge(o *system) {
	if len(o.vars) > 0 && s.byVar == nil {
		s.byVar = map[*types.TypeParamSym]*tvar{}
	}
	if len(o.vals) > 0 && s.vals == nil {
		s.vals = types.Subst{}
	}
	for _, tv := range o.vars {
		s.vars = append(s.vars, tv)
		s.byVar[tv.v] = tv
	}
	for k, v := range o.vals {
		s.vals[k] = v
	}
	s.fixups = append(s.fixups, o.fixups...)
	s.errs = append(s.errs, o.errs...)
	s.lambdas = append(s.lambdas, o.lambdas...)
	s.csrAtoms = append(s.csrAtoms, o.csrAtoms...)
	s.clAtoms = append(s.clAtoms, o.clAtoms...)
	s.forks = append(s.forks, o.forks...)
	s.ok = s.ok && o.ok
}

// resolveForks takes, for each fork point, the first branch whose
// constraints are consistent with the others, or the first
// (applyTheBestBranchFromForkPoint).
func (s *system) resolveForks() {
	if len(s.forks) > 0 && s.c.joinRun(s) != nil {
		// Related to a builder's variables: its run resolves them, with
		// all its lambda's constraints, without recording each branch's.
		return
	}
	for len(s.forks) > 0 && s.ok {
		f := s.forks[0]
		s.forks = s.forks[1:]
		chosen := false
		for _, sup := range f.sups {
			t := s.clone()
			t.subArgs(sup, f.b)
			if t.ok && (!s.wholeForks || t.solves()) {
				*s = *t
				chosen = true
				break
			}
		}
		if !chosen {
			s.subArgs(f.sups[0], f.b)
		}
	}
}

// solves reports whether a copy of s, its lambdas left out, completes
// without errors: T <: S of a builder's yield(w) with F := Int and F = S
// doesn't.
func (s *system) solves() bool {
	t := s.clone()
	t.lambdas, t.fixups = nil, nil
	n := len(t.errs)
	t.complete()
	return t.ok && len(t.errs) == n
}

// stubFork returns the run of stubInference's whose variables are all
// that b, a fork's supertype, has, if they are a run's and none is s's.
func (s *system) stubFork(b types.Type) *stubRun {
	var r *stubRun
	ok := !b.Has(func(u types.Type) bool {
		if u.K != types.TypeVar {
			return false
		}
		q := s.c.stub(u)
		if q == nil || s.byVar[u.Param()] != nil || r != nil && q != r {
			return true
		}
		r = q
		return false
	})
	if !ok {
		return nil
	}
	return r
}

// forkSups returns the instances of b's class of the components of
// intersection a, if more than one, differing, give one.
func (s *system) forkSups(a, b types.Type) []types.Type {
	var sups []types.Type
	for _, comp := range a.Param().Bounds {
		if sup, ok := s.c.asSuper(comp, b.C); ok && !slices.Contains(sups, sup) {
			sups = append(sups, sup)
		}
	}
	if len(sups) < 2 {
		return nil
	}
	return sups
}

// apply replaces fixed variables in t by their values.
func (s *system) apply(t types.Type) types.Type {
	if !t.HasVars() {
		return t
	}
	return s.vals.Apply(t)
}

// proper reports whether t mentions no unfixed variable.
func (s *system) proper(t types.Type) bool { return !s.apply(t).HasVars() }

// sub adds the constraint a <: b.
func (s *system) sub(a, b types.Type) {
	if !s.ok {
		return
	}
	if a.K == types.Invalid || b.K == types.Invalid {
		// An error type constrains nothing, but K2's constraint system
		// doesn't take it as a type argument for one of its variables:
		// List<Err> <: List<T> is a contradiction, ARGUMENT_TYPE_MISMATCH
		// (and T uninferred if nothing else constrains it), where a List<Err>
		// <: List<Int> or an argument Err <: T is not
		// (commonSuperTypeOfErrorTypes.kt, reportingImprovements/
		// ErrorTypeAsGenericParameter.kt for an Err-returning lambda).
		if s.nest > 0 && (s.unfixedVar(a.Flex().NonNull()) != nil || s.unfixedVar(b.Flex().NonNull()) != nil) {
			s.ok = false
		}
		return
	}
	a, b = s.apply(a), s.apply(b)
	if r := s.c.stubConstraint(a, b); r != nil && !s.isVar(a.Flex()) && !s.isVar(b.Flex()) {
		// A builder's variable, in a call in its lambda: see stubInference.
		s.c.argNest += s.nest
		s.ok = r.add(a, b)
		s.c.argNest -= s.nest
		return
	}
	if !a.HasVars() && !b.HasVars() {
		if !s.c.subtype(a, b) {
			s.ok = false
		}
		return
	}
	if s.depth > 40 {
		return
	}
	s.depth++
	defer func() { s.depth-- }()
	dnn := a.D && !a.P // T & Any, not a Java T!
	pa := a
	if a.P {
		a = a.Flex()
	}
	switch {
	case b.K == types.TypeVar && s.byVar[b.Param()] != nil:
		tv := s.byVar[b.Param()]
		switch {
		case pa.P && b.P:
			// T! <: V! gives V = T!, which takes null, not V = T & Any:
			// SortedComboBoxModel(Comparator.comparing(f)) is a
			// SortedComboBoxModel<DataView!>, as in Kotlin.
			a = pa
			if a.K == types.TypeVar && s.byVar[a.Param()] != nil {
				// As K2's (T & Any .. T?) <: V, a T! with D, which is X!
				// for T = X?: F of asList(x.toArray(y)) for a y of
				// Array<String?> is a String!.
				a.D = true
			}
		case b.N && !b.P && tv.invRet && a.K == types.TypeParam && !a.N && !a.D && !a.IsIntersection() && !s.nonNullBound(tv):
			// As K2 prefers it, T <: V? gives T <: V, not T & Any <: V,
			// where V may take T and is invariant or contravariant in the
			// call's result: Bar(t) for class Bar<T>(t: T?) and a t: T is
			// a Bar<T>, but removeQuestionMark(t) for fun <K>
			// removeQuestionMark(x: K?): K is a T & Any.
		case b.P && a.N && a.K != types.Null && s.contra == 0:
			// As K2 does, Foo? <: V! gives Foo? <: V: a Java <T> T
			// transform(T) called with a String? returns a String?. Not
			// in an in-projected type argument, where K2's equality constraints of
			// explicit type arguments, which kc substitutes, make it
			// flexible: S of Renderer.create { it.length } for a
			// Renderer<in T?> of comboBox<String> is a String!.
			if !tv.strictFlex {
				s.addFlexLower(tv, a)
				return
			}
		case b.P && !a.N && a.K != types.TypeVar && a.K != types.Nothing:
			// And Foo <: V! gives Foo! <: V, a flexible lower bound,
			// which V is then fixed before others for: Key<T> <: Key<K!>
			// makes K a T!, which takes the T? of select(value, null).
			a = a.Platform()
		case b.N:
			if b.P && a.K == types.Null && s.contra == 0 {
				tv.flexNull = true
			}
			a = a.NonNull() // a <: V? gives a!! <: V
		case b.D && types.MayBeNull(a) && !(a.K == types.TypeVar && !a.N && s.byVar[a.Param()] != nil):
			// Not another variable, which the constraint bounds (below):
			// X <: T & Any of kk(KB("")) for fun <T> kk(KB<T & Any>).
			s.ok = false
			return
		case pa.P:
			// T! <: V gives V = T!, as in Kotlin, which then also takes
			// null: every { prefs.getString(k, null) } returns null.
			a = pa
		}
		s.addLower(tv, a)
		if a.K == types.TypeVar && !a.N && s.byVar[a.Param()] != nil {
			// The constraint bounds both: the other variable is then
			// fixed after this one. V & Any <: b gives V <: b?.
			if dnn {
				b = b.Nullable()
			}
			s.addUpper(s.byVar[a.Param()], b)
		} else if a.K == types.TypeVar && a.P && !b.N && s.strictArgs == 0 {
			// So does V! <: b, as V <: b!: T of a Java <T> Matcher<T>
			// hasProperty(String) for a <T : Any> Matcher<T> is below
			// that T's bound, which both are then inferred as.
			if w := s.byVar[a.Param()]; w != nil && w != tv {
				s.addUpper(w, b.Platform())
			}
		}
	case a.K == types.TypeVar && s.byVar[a.Param()] != nil:
		tv := s.byVar[a.Param()]
		if r := s.c.stub(b); r != nil && a.N && !b.N {
			// V? <: a builder's variable says that takes null: see
			// stubInference.
			s.ok = r.add(a, b)
			return
		}
		if a.N && !types.AcceptsNull(b) && !(b.K == types.TypeVar && b.N) {
			s.ok = false
			return
		}
		switch {
		case dnn:
			b = b.Nullable() // V & Any <: b gives V <: b?
		case pa.P && !b.N && s.strictArgs == 0:
			// As K2 does, V! <: b gives V <: b!: Key<T> <: Key<K!> lets
			// K take a T? too. Not for explicit type arguments that
			// aren't flexible: nl<String>(singletonList(s)) for a Java
			// <T extends @NotNull Object> nl(List<T>) is a mismatch for a
			// String? s (see tvar.strictArg).
			b = b.Platform()
			if s.nontrivial && s.equality == 0 && !slices.Contains(tv.inflexUp, b) && !slices.Contains(tv.upper, b) {
				tv.inflexUp = append(tv.inflexUp, b)
			}
		}
		s.addUpper(tv, b)
	case a.K == types.Nothing:
	case a.K == types.Null:
		if !types.AcceptsNull(b) {
			s.ok = false
		}
	default:
		if types.MayBeNull(a) && !types.AcceptsNull(b) {
			s.ok = false
			return
		}
		switch b.K {
		case types.Any:
		case types.Class:
			if a.IsIntersection() && b.HasVars() {
				if sups := s.forkSups(a, b); sups != nil {
					s.noteInterArgs(sups, b)
					if r := s.stubFork(b); r != nil {
						// Over a builder's variables alone: its run
						// resolves it with all the lambda's constraints.
						r.forks = append(r.forks, fork{sups, b})
						return
					}
					s.forks = append(s.forks, fork{sups, b})
					return
				}
			}
			sup, ok := s.c.asSuper(a, b.C)
			if ro, flex := readOnlyView(b); !ok && flex {
				sup, ok = s.c.asSuper(a, ro.C)
				b = ro
			}
			if !ok {
				s.ok = false
				return
			}
			s.subArgs(sup, b)
		default:
			s.ok = s.c.subtype(a, b)
		}
	}
}

// sameClassJoin returns the common supertype of the components of val,
// an intersection of instances of one class, the value of variable tv's
// proper lower bounds where tv has lower bounds with variables too: as
// K2 approximates it, MutableSet<Int> & MutableSet<String>, another
// variable's upper bounds, is a MutableSet<out Comparable<*> &
// Serializable> below which a MutableSet<T> infers T
// (trickyCases/indirectUpperBound.kt).
func (s *system) sameClassJoin(val types.Type, tv *tvar) (types.Type, bool) {
	if !val.IsIntersection() || val.P || !slices.ContainsFunc(tv.lower, func(l types.Type) bool { return s.apply(l).HasVars() }) {
		return val, false
	}
	bs := val.Param().Bounds
	if len(bs) < 2 {
		return val, false
	}
	var cls *types.ClassSym
	for _, b := range bs {
		b = b.NonNull()
		if b.K != types.Class || b.C == nil || cls != nil && b.C != cls {
			return val, false
		}
		cls = b.C
	}
	j := bs[0].NonNull()
	for _, b := range bs[1:] {
		j = s.c.lub(j, b.NonNull())
	}
	if j.K != types.Class || j.C != cls {
		return val, false
	}
	if val.N {
		j = j.Nullable()
	}
	return j, true
}

// subArgs constrains the arguments of sup, an instance of b's class, by
// the variance of b's arguments.
func (s *system) subArgs(sup, b types.Type) {
	if sup.A == nil && b.A != nil && sup.K == types.Class && sup.C.Raw() {
		// A raw supertype, a Java class's implements B: its arguments
		// are its parameters' erasures, as K2 reads a raw type.
		sup = types.RawArgs(sup)
	}
	if b.A == nil || sup.A == nil || sup.A.Len() != b.A.Len() {
		return
	}
	for i, ba := range b.A.List {
		if ba.V == types.Star {
			continue
		}
		v := ba.V
		if v == types.Inv && i < len(b.C.TypeParams) {
			v = b.C.TypeParams[i].Var
		} else if i < len(b.C.TypeParams) && b.C.TypeParams[i].Var != types.Inv && b.C.TypeParams[i].Var != v {
			// A conflicting projection, out of an in parameter, which K2
			// reads as a star: G of InInner<G>() for an InInner<out C>.
			continue
		}
		ta := sup.A.List[i]
		switch v {
		case types.Out:
			s.nest++
			switch ta.V {
			case types.Star:
				s.sub(starArgBound(sup, i), ba.T)
			case types.In:
				if s.nest == 1 && s.call != nil && s.unfixedVar(ta.T) != nil && s.proper(ba.T) {
					// The capture of in K, for a variable K of an
					// argument's call, below a proper out X: K2 constrains
					// K by X, and finds the outer call's system
					// contradictory, TYPE_MISMATCH, as of select(SubInv<Number>(),
					// createInvIn()) for <K> createInvIn(): Inv<in K>
					// (cstWithTypeContainingNonFixedVariable.kt).
					s.sub(ta.T, ba.T)
					s.inCaptMismatch = true
					call, sup, b := s.call, sup, b
					s.fixups = append(s.fixups, func(s *system) {
						got := s.apply(sup)
						if got.HasVars() || got.A == nil {
							return
						}
						var args []string
						for _, a := range got.A.List {
							if a.V == types.In {
								args = append(args, "CapturedType(in "+a.T.String()+")")
							} else {
								args = append(args, a.String())
							}
						}
						shown := got.C.DisplayName() + "<" + strings.Join(args, ", ") + ">"
						if got.N {
							shown += "?"
						}
						e := inferError{call.Fun.Pos(), "TYPE_MISMATCH", "type mismatch: inferred type is " + shown + " but " + s.apply(b).String() + " was expected"}
						if !slices.Contains(s.errs, e) {
							s.errs = append(s.errs, e)
						}
					})
					break
				}
				s.sub(types.AnyType.Nullable(), ba.T)
			default:
				s.sub(ta.T, ba.T)
			}
			s.nest--
		case types.In:
			s.nest++
			s.contra++
			if ta.V == types.Star || ta.V == types.Out {
				s.sub(ba.T, types.NothingType)
			} else {
				s.sub(ba.T, ta.T)
			}
			s.contra--
			s.nest--
		default:
			if ta.V != types.Inv {
				// A projection captured by a variable: T in Array<T> for
				// an Array<out X> is X's capture, which kc approximates
				// by its bound. A Java method's T! is the variable too.
				tv := s.unfixedVar(ba.T.Flex())
				if tv == nil || s.nest > 0 && s.argParams > 0 && (ta.V == types.Star || !ta.T.HasVars()) {
					// Nor is one within a type argument, which isn't
					// captured: T of foo(Array<Array<T>>) for an
					// Array<Array<out Int>>. Nor a star, which then gives T
					// no bound: R of choose3(c: Inv<Inv<R>>) for an
					// Inv<Inv<*>> is uninferred too
					// (constraintFromVariantTypeWithNestedProjection.kt).
					s.ok = false
					return
				}
				if s.nest == 0 && ta.V != types.Star && !ta.T.HasVars() && (!ba.T.D || ta.V == types.Out && !types.MayBeNull(ta.T)) {
					// T & Any captures an out projection of a type that
					// isn't null as T does: T of KClass<T & Any>.java for
					// the KClass<out F> of f::class is out F, as K2 has it.
					tv.capt = ta
				}
				if s.nest == 0 && !ba.T.D && (ta.V == types.Star || !ta.T.HasVars()) {
					if tv.captures++; tv.captures > 1 {
						// Two captures, as of cp(a, b) for fun <T> cp(a:
						// MutableList<T>, b: MutableList<T>) with two
						// MutableList<out Number>s: T can't be both.
						s.ok = false
						return
					}
				}
				switch ta.V {
				case types.Out:
					if s.nest == 0 && tv.v.Origin != nil {
						// As in K2, the capture of out X for a builder's
						// variable X, which K2 can't approximate, can't be
						// inferred: capture(getOut()) for an Inv<out R>.
						if s.c.stub(ta.T.Flex()) != nil {
							if msg := "cannot infer type for type parameter '" + tv.v.Name + "'. Specify it explicitly."; !slices.Contains(s.errs, inferError{tv.pos, "CANNOT_INFER_PARAMETER_TYPE", msg}) {
								s.errs = append(s.errs, inferError{tv.pos, "CANNOT_INFER_PARAMETER_TYPE", msg})
							}
							s.stubOut = tv.v.Origin
						}
					}
					tv.proj = true
					s.addLower(tv, ta.T)
				case types.In:
					tv.proj = true
					if s.nest == 0 && !ba.T.D && !s.captureFits(tv, sup.C.TypeParams[i]) {
						// The capture of in X is below the class's bound,
						// not the variable's: T : Any of bar(Array<T>) for
						// an Array<in Int>.
						s.ok = false
						return
					}
					s.addUpper(tv, ta.T)
				default:
					tv.star = true
					tv.starArg = true
					if s.nest == 0 && !ba.T.D && tv.capt.V == types.Inv && !selfBounded(sup.C, i) {
						// A star's capture, which a parameter of the
						// argument's supertype takes too: Fu<F> for a CF<*>.
						// A self type's is the variable's own star.
						tv.capt = types.Arg{V: types.Out, T: starArgBound(sup, i)}
					}
					if s.nest == 0 && !ba.T.D && selfBounded(sup.C, i) {
						tv.selfStarArg = true
					}
				}
				continue
			}
			s.nest++
			s.equality++
			s.sub(ta.T, ba.T)
			s.sub(ba.T, ta.T)
			s.equality--
			s.nest--
		}
	}
}

// markInvRet sets invRet on the variables in invariant or contravariant
// positions of t, a call's result type.
func (s *system) markInvRet(t types.Type) {
	var walk func(t types.Type, inv bool)
	walk = func(t types.Type, inv bool) {
		switch t.K {
		case types.TypeVar:
			if tv := s.byVar[t.Param()]; tv != nil && inv {
				tv.invRet = true
			}
		case types.Class:
			if t.A == nil {
				return
			}
			for i, a := range t.A.List {
				v := a.V
				if v == types.Inv && i < len(t.C.TypeParams) {
					v = t.C.TypeParams[i].Var
				}
				if v != types.Star {
					walk(a.T, inv || v != types.Out)
				}
			}
		}
	}
	walk(t, false)
}

// nonNullBound reports whether one of tv's declared bounds excludes null.
func (s *system) nonNullBound(tv *tvar) bool {
	for _, b := range tv.v.Bounds {
		if b = s.apply(b); !types.AcceptsNull(b) {
			return true
		}
	}
	return false
}

// unfixedVar returns the variable that t is, if it is an unfixed one of
// the system's, without nullability.
func (s *system) unfixedVar(t types.Type) *tvar {
	t = s.apply(t)
	if t.K != types.TypeVar || t.N {
		return nil
	}
	if tv := s.byVar[t.Param()]; tv != nil && !tv.fixed {
		return tv
	}
	return nil
}

func (s *system) addLower(tv *tvar, t types.Type) {
	if s.fixing != nil && s.fixing != tv {
		tv.viaFix = true
	} else {
		tv.ownLower = true
	}
	if s.inArgs > 0 && s.nest == 0 {
		if !slices.Contains(tv.lower, t) {
			tv.inCapt = append(tv.inCapt, t)
		}
	} else {
		tv.inCapt = slices.DeleteFunc(tv.inCapt, func(c types.Type) bool { return c == t })
	}
	for _, l := range tv.lower {
		if l == t {
			// Passed for a type that isn't flexible too.
			tv.flexLower = slices.DeleteFunc(tv.flexLower, func(f types.Type) bool { return f == t })
			if s.strictArgs == 0 {
				tv.strictArg = slices.DeleteFunc(tv.strictArg, func(a types.Type) bool { return a == t })
			}
			return
		}
	}
	tv.lower = append(tv.lower, t)
	if s.strictArgs > 0 {
		tv.strictArg = append(tv.strictArg, t)
	}
	for _, u := range tv.upper {
		s.incorporate(tv, t, u)
	}
	if t.K == types.Class && t.HasVars() && !s.c.onlyStubs(t) {
		// As K2's declared upper bound constraint, a proper declared
		// bound is above a lower bound with variables in it: E of
		// <E : Out<String>> foo(x: E) for foo(Out()) gives Out's X
		// String.
		for _, b := range tv.v.Bounds {
			if !b.HasVars() && b.K == types.Class && !(b.C == types.AnyType.C && b.N) && !slices.Contains(tv.upper, b) {
				s.sub(t, b)
			}
		}
	}
}

// stubJoin returns the common supertype of val, a proper lower bound of
// a variable being fixed, and l, one with variables in it of a class
// that isn't a supertype of val's, as K2's, which takes those variables
// as stub types equal to any type: WithArgument<Int> and
// WithoutArgument<T> of class WithArgument<T>(t: T) : Base<T> and
// WithoutArgument<T> : Base<T> give Base<Int>, which T is then Int for.
// Not if the two have different proper type arguments.
func (s *system) stubJoin(val, l types.Type) (types.Type, bool) {
	c := s.c
	if val.P || l.A == nil {
		return types.Type{}, false
	}
	stars := make([]types.Arg, l.A.Len())
	for i := range stars {
		stars[i] = types.Arg{V: types.Star}
	}
	j := c.lub(val.NonNull(), types.GenericType(l.C, stars))
	if j.K != types.Class || j.C == nil || j.A == nil {
		return types.Type{}, false
	}
	supV, ok1 := c.asSuper(val.NonNull(), j.C)
	supL, ok2 := c.asSuper(l, j.C)
	if !ok1 || !ok2 || supV.A == nil || supL.A == nil || supV.A.Len() != supL.A.Len() {
		return types.Type{}, false
	}
	for i, a := range supL.A.List {
		if va := supV.A.List[i]; a.T.HasVars() {
			if a.V != va.V && a.V != types.Inv {
				return types.Type{}, false
			}
		} else if a != va {
			return types.Type{}, false
		}
	}
	if val.N {
		supV = supV.Nullable()
	}
	return supV, true
}

// incorporate constrains lower bound l of tv by its upper bound u, as
// K2's direct incorporation, non-trivial if l isn't a variable: an
// upper bound of tv.inflexUp, Foo!, is then Foo.
func (s *system) incorporate(tv *tvar, l, u types.Type) {
	if slices.Contains(tv.inflexUp, u) {
		u = u.Flex()
	}
	saved, eq := s.nontrivial, s.equality
	s.nontrivial, s.equality = s.varOf(l.Flex()) == nil, 0
	s.sub(l, u)
	s.nontrivial, s.equality = saved, eq
}

// argUpper reports whether an upper bound added now is one of tv.argUp.
func (s *system) argUpper() bool {
	return s.argParams > 0 && s.typeArgs == 0 && s.expecting == 0 && s.declaring == 0
}

// addFlexLower adds nullable lower bound t from an argument passed for
// tv's flexible type, Foo? <: V!, which, as K2's Foo? <: V?, an upper
// bound that doesn't take null holds with (see tvar.flexLower).
func (s *system) addFlexLower(tv *tvar, t types.Type) {
	if slices.Contains(tv.lower, t) {
		return
	}
	tv.lower = append(tv.lower, t)
	tv.flexLower = append(tv.flexLower, t)
	for _, u := range tv.upper {
		if s.flexRelaxes(tv, u) && !slices.Contains(tv.inflexUp, u) {
			s.sub(t.NonNull(), u)
		} else {
			s.incorporate(tv, t, u)
		}
	}
}

// flexRelaxes reports whether upper bound u of tv holds with a lower
// bound Foo? from tv's flexible type for Foo, as K2's Foo? <: V?: not a
// variable, which gets Foo? (T of nn(JavaBox(s)) for a Java <T extends
// @NotNull Object> nn(JavaBox<T>) is a String?), nor one of tv.strictArg.
func (s *system) flexRelaxes(tv *tvar, u types.Type) bool {
	return s.unfixedVar(u) == nil && !slices.Contains(tv.strictArg, u)
}

func (s *system) addUpper(tv *tvar, t types.Type) {
	if s.fixing != nil && s.fixing != tv {
		tv.viaFix = true
	}
	for _, u := range tv.upper {
		if u == t {
			if !s.argUpper() || s.nest == 0 {
				// One of another constraint's too.
				tv.argUp = slices.DeleteFunc(tv.argUp, func(a types.Type) bool { return a == t })
			}
			if s.strictArgs == 0 {
				tv.strictArg = slices.DeleteFunc(tv.strictArg, func(a types.Type) bool { return a == t })
			}
			if s.declaring == 0 {
				// A constraint of the call's own, not only declared.
				tv.declUp = slices.DeleteFunc(tv.declUp, func(d types.Type) bool { return d == t })
			}
			return
		}
	}
	tv.upper = append(tv.upper, t)
	if s.declaring > 0 {
		tv.declUp = append(tv.declUp, t)
	}
	if s.expecting > 0 {
		tv.wantUp = append(tv.wantUp, t)
		tv.wantArg = tv.wantArg || s.nest > 0
		if s.argCall != nil {
			tv.argCall = s.argCall
		}
	}
	if s.typeArgs > 0 {
		tv.typeArgUp = append(tv.typeArgUp, t)
	}
	switch {
	case s.argUpper() && s.nest > 0:
		tv.argUp = append(tv.argUp, t)
	case s.argUpper():
		tv.argTopUp = append(tv.argTopUp, t)
	}
	if s.strictArgs > 0 {
		tv.strictArg = append(tv.strictArg, t)
	}
	for _, l := range tv.lower {
		if slices.Contains(tv.flexLower, l) && s.flexRelaxes(tv, t) && !slices.Contains(tv.inflexUp, t) {
			l = l.NonNull()
		}
		s.incorporate(tv, l, t)
	}
	// Below another variable, it is below that one's declared bound too,
	// as in Kotlin: X of f<X>(g<Y : Any>()) for f's G<X> and g's G<Y> is
	// Any. Below a flexible one too, E! of a Java method's <E extends
	// InterfaceC>.
	w := s.unfixedVar(t)
	if a := s.apply(t); w == nil && a.K == types.TypeVar && a.P {
		if o := s.byVar[a.Param()]; o != nil && !o.fixed {
			w = o
		}
	}
	if w != nil && w != tv {
		for _, b := range w.v.Bounds {
			if b = s.apply(b); !b.HasVars() && !(b.K == types.Any && b.N) {
				if !slices.Contains(tv.upper, b) {
					tv.boundUp = append(tv.boundUp, b)
				}
				s.addUpper(tv, b)
			}
		}
	}
	// Below W?, it is below W's bound's nullable form: X of nul(mk()) for
	// <T : Any> nul(M<T?>) and <X> mk(): M<X> is Any?, and T Any.
	if a := s.apply(t); a.K == types.TypeVar && a.N && !a.P {
		if o := s.byVar[a.Param()]; o != nil && !o.fixed && o != tv {
			for _, b := range o.v.Bounds {
				if b = s.apply(b); !b.HasVars() && !b.N {
					b = b.Nullable()
					if !slices.Contains(tv.upper, b) {
						tv.boundUp = append(tv.boundUp, b)
					}
					s.addUpper(tv, b)
				}
			}
		}
	}
}

// addLit records an integer literal passed where variable v is expected.
func (s *system) addLit(v types.Type, lit *syntax.IntLit) bool {
	tv := s.byVar[v.Param()]
	if tv == nil || tv.fixed {
		return false
	}
	tv.lits = append(tv.lits, lit)
	return true
}

// freeLits reports whether an unfixed variable of s has integer literals
// among its bounds and no upper bound but Any: the literals' type is up
// to the call that the variable's call is an argument of. Not that of
// id(5) for <T : Long> id(t: T).
func (s *system) freeLits() bool {
	for _, tv := range s.vars {
		if tv.fixed || len(tv.lits) == 0 {
			continue
		}
		free := true
		for _, u := range append(slices.Clip(tv.upper), tv.v.Bounds...) {
			if u = s.apply(u); u.K != types.Any {
				free = false
			}
		}
		if free {
			return true
		}
	}
	return false
}

// litsFit reports whether integer literals can all have type t, a Long,
// Byte or Short.
func litsFit(lits []*syntax.IntLit, t types.Type) bool {
	for _, lit := range lits {
		if !fitsLit(lit, t) {
			return false
		}
	}
	return true
}

// litsFitUppers reports whether the integer literals of each variable
// can be of the types it is known to be below: not those of t in f(1)
// for f(t: T) once Box<String> is a Box<T>.
func (s *system) litsFitUppers() bool {
	for _, tv := range s.vars {
		if tv.fixed || len(tv.lits) == 0 {
			continue
		}
		for _, u := range tv.upper {
			if u = s.apply(u); !u.HasVars() && !s.c.subtype(types.IntType, u) && !litsFit(tv.lits, u) {
				return false
			}
		}
	}
	return true
}

// unfixed reports whether any variable is not fixed yet.
func (s *system) unfixed() bool {
	for _, tv := range s.vars {
		if !tv.fixed {
			return true
		}
	}
	return false
}

// complete fixes every variable, in an order that fixes a variable only
// once the bounds it depends on are known.
func (s *system) complete() {
	s.resolveForks()
	for {
		var pick *tvar
		best := -2
		for _, tv := range s.vars {
			if tv.fixed {
				continue
			}
			if len(tv.lower) == 0 && len(tv.upper) == 0 && len(tv.lits) == 0 && !(tv.star && s.isUpperOf(tv)) {
				// Without bounds, last: fixing the others may give it
				// some, as T's value Map<String, Int> does K and V in
				// stateIn(initialValue = emptyMap()) on a Flow<Map<..>>.
				// A captured star that another variable is below is
				// known: G of <G : Enum<G>, T : G> on an Enum<*> is
				// fixed before T. As an argument of another's bound, ER
				// in ED : EventData<ER>, it still waits.
				if best < -1 {
					pick, best = tv, -1
				}
				continue
			}
			// Prefer variables whose bounds are all known, then those with
			// a known lower bound.
			score := 0
			allProper := true
			nested := false
			for _, l := range tv.lower {
				if s.proper(l) {
					score = 2
				} else if !(tv.starArg && s.isVar(l)) {
					// A captured star is known whatever the variables it
					// is equal to: A of id's Inv<A> for a star() of Inv<*>
					// in hh(id(star())), which hh's A then is.
					allProper = false
					nested = nested || !s.isVar(l)
				}
			}
			// An upper bound that is another variable, as T2 in T1 <: T2,
			// is that variable's lower bound too, which is fixed first.
			varUppers, boundUppers := 0, 0
			for _, u := range tv.upper {
				switch {
				case slices.Contains(tv.boundUp, u) && s.proper(u):
					// Known, but not one to make the variable ready
					// before one with a constraint of the call's own.
					boundUppers++
					score = max(score, 1)
				case s.proper(u):
					score = max(score, 1)
				case s.isVar(u):
					varUppers++
				default:
					allProper = false
				}
			}
			if len(tv.lits) > 0 {
				score = max(score, 1)
			}
			if slices.ContainsFunc(tv.lower, func(l types.Type) bool { return l.P && s.proper(l) }) {
				// K2's HAS_PROPER_FLEXIBLE_LOWER_CONSTRAINT.
				score += 4
			}
			if allProper && (varUppers == 0 || len(tv.upper)-boundUppers > varUppers || len(tv.lower) > 0 || len(tv.lits) > 0) {
				score += 3
			}
			if nested && score > 0 {
				// A lower bound with variables in it, as B<T2> of
				// listOf(a(), b()), waits for them: its type then counts.
				score--
			}
			if score > best {
				pick, best = tv, score
			}
		}
		if pick == nil {
			return
		}
		if k2Readiness != "kc" {
			var k2 *tvar
			bestR := -1
			for _, tv := range s.vars {
				if !tv.fixed {
					if r := s.readiness(tv); r > bestR {
						k2, bestR = tv, r
					}
				}
			}
			if best >= 0 && len(k2.lower) == 0 && len(k2.upper) == 0 && len(k2.lits) == 0 && !k2.star {
				// One without bounds still waits for the others, whose
				// values may give it some: T of failure(e) in
				// cont.resume(failure(e)), for a builder's Continuation
				// of its variable, is known once resume's T is that
				// variable.
				k2 = pick
			}
			if k2 != pick {
				if k2Readiness == "log" {
					fmt.Fprintf(os.Stderr, "READINESS %s: kc %s, K2 %s\n", pick.pos, pick.v.Name, k2.v.Name)
				} else {
					pick = k2
				}
			}
		}
		s.fix(pick)
	}
}

// k2Readiness, from $KC_READINESS, keeps complete's own order of fixing
// ("kc"), or keeps it and logs where K2's readiness order differs
// ("log"); otherwise complete fixes variables in K2's order.
var k2Readiness = os.Getenv("KC_READINESS")

// isUpperOf reports whether tv is itself an upper bound of another
// unfixed variable.
func (s *system) isUpperOf(tv *tvar) bool {
	for _, o := range s.vars {
		if o == tv || o.fixed {
			continue
		}
		for _, u := range o.upper {
			if u.K == types.TypeVar && u.Param() == tv.v {
				return true
			}
		}
	}
	return false
}

// fix chooses a value for a variable from its known bounds.
// flexNull reports whether null was passed for tv's flexible type, or
// that of a variable it is equal to or bounded by: T of
// foo6(JavaBox(null)) for a Java <T> JavaBox<T> foo6(JavaBox<T>) is
// JavaBox's.
func (s *system) flexNull(tv *tvar) bool {
	if tv.flexNull {
		return true
	}
	for _, b := range append(slices.Clone(tv.lower), tv.upper...) {
		if w := s.unfixedVar(b); w != nil && w != tv && w.flexNull {
			return true
		}
	}
	return false
}

// lambdaInput reports whether variable tv is in the types of the
// receiver, contexts or parameters of a lambda not yet checked.
func (s *system) lambdaInput(tv *tvar) bool {
	for _, pl := range s.lambdas {
		f := s.apply(pl.p).Flex().NonNull()
		if !f.IsFunc() || f.A == nil {
			continue
		}
		for i := range f.A.Len() - 1 {
			if f.A.Get(i).T.Has(func(u types.Type) bool { return u.K == types.TypeVar && u.Param() == tv.v }) {
				return true
			}
		}
	}
	return false
}

// signedUnsignedLits reports variable tv, being fixed, below which are
// an integer literal and an unsigned one without L, as K2 does: their
// integer literal types have no common supertype it takes, and nothing
// above the variable decides it, select(1, 1u) for <K> select(x: K,
// y: K) is a TYPE_MISMATCH (inferenceForSignedAndUnsignedTypes.kt), and
// so is id(select(1, 1u)), but not that of an expected Any, nor with an
// argument other than such literals and null. kc infers
// the variable as before.
func (s *system) signedUnsignedLits(tv *tvar) {
	if len(tv.lits) == 0 {
		return
	}
	// Only where all the variable's arguments are such literals, or
	// null: any other, a String, a Long or a Double, gives the literals
	// a common supertype, as listOf("abc", 1, 5u) has (static_list.kt).
	var signed, unsigned *syntax.IntLit
	for _, a := range tv.args {
		switch lit := uncheck(a).(type) {
		case *syntax.IntLit:
			if lit.Long {
				return
			}
			if lit.Unsigned && unsigned == nil {
				unsigned = lit
			} else if !lit.Unsigned && signed == nil {
				signed = lit
			}
		case *syntax.NullLit:
		default:
			return
		}
	}
	if signed == nil || unsigned == nil {
		return
	}
	for _, u := range tv.upper {
		if u = s.apply(u); !u.HasVars() && u.K != types.Invalid && !(u.K == types.Any && u.N) {
			return
		}
	}
	actual, expected := "Int", "UInt"
	if unsigned.P.Before(signed.P) {
		actual, expected = expected, actual
	}
	s.errs = append(s.errs, inferError{tv.pos, "TYPE_MISMATCH", "type mismatch: inferred type is " + actual + " but " + expected + " was expected"})
}

func (s *system) fix(tv *tvar) {
	if len(s.forks) > 0 {
		s.resolveForks()
		tv = s.byVar[tv.v] // a clone's, if a branch was taken
	}
	s.dropTailLowers(tv)
	// An unfixed variable below it with only integer literals passes
	// them on, as K2 incorporates ILT <: T1 and T1 <: T: T of both(id(1),
	// id("")) has 1 and "" below.
	for _, l := range tv.lower {
		if w := s.unfixedVar(l); w != nil && w != tv && len(w.lits) > 0 {
			for _, lit := range w.lits {
				if !slices.Contains(tv.lits, lit) {
					tv.lits = append(tv.lits, lit)
				}
			}
		}
	}
	s.signedUnsignedLits(tv)
	c := s.c
	var lowers, uppers []types.Type
	var stubs []types.Type
	// A variable that couldn't be inferred, with the error reported, is
	// no bound: as in K2, the others it bounds can't be inferred either,
	// and are reported too, as each of id(id(materialize())).
	uninferred := func(t types.Type) bool {
		if t.K != types.TypeVar {
			return false
		}
		w := s.byVar[t.Param()]
		return w != nil && w != tv && w.uninferred
	}
	for _, l := range tv.lower {
		if uninferred(l) {
			continue
		}
		if l = s.apply(l); !l.HasVars() {
			// listOf(set(key, null)) is a List<Nothing?>.
			lowers = append(lowers, types.ApproxFlexNothing(l))
		} else if s.c.onlyStubs(l) {
			stubs = append(stubs, l)
		}
	}
	if len(lowers) == 0 && len(tv.lits) == 0 && len(stubs) == 1 {
		// Only a builder's variable: see stubInference.
		lowers = stubs
	}
	var upperStubs []types.Type
	for _, u := range tv.upper {
		if uninferred(u) {
			continue
		}
		if u = s.apply(u); !u.HasVars() {
			uppers = append(uppers, u)
		} else if s.c.onlyStubs(u) {
			upperStubs = append(upperStubs, u)
		}
	}
	if len(lowers) == 0 && len(tv.lits) == 0 && len(uppers) == 0 && len(upperStubs) == 1 {
		// Or one it is below: cont.resumeWith(failure(e)) for a
		// Continuation<T> gives failure's Result<R> R <: T.
		uppers = upperStubs
	}
	if len(uppers) > 0 && len(tv.lits) == 0 && len(lowers) == 1 && lowers[0].K == types.Null {
		// As K2, Nothing? from a null alone yields to an upper bound:
		// bar(null, r) ?: x with T String? for an expected String?.
		lowers = nil
	}
	if len(lowers) > 0 && len(tv.lits) == 0 && tv.v.Origin != nil && tv.v.Origin.Reified &&
		!slices.ContainsFunc(lowers, func(l types.Type) bool { return l.K != types.Nothing && l.K != types.Null }) {
		// Nothing is no reified type argument: as K2, one from lower
		// bounds that are all Nothing yields to an upper bound, a
		// declared one too (T of takeReified<T : Bound>(null) is Bound).
		ups := uppers
		if len(ups) == 0 {
			for _, b := range tv.v.Bounds {
				if b = s.apply(b); !b.HasVars() && !(b.K == types.Class && b.C == types.AnyType.C && b.N) {
					ups = append(ups, b)
				}
			}
		}
		if len(ups) > 0 {
			lowers, uppers = nil, ups
		}
	}
	// Without other bounds, a declared bound that is a self type counts
	// as one (see selfTypeBounds).
	var selfStar []types.Type
	if len(lowers) == 0 && len(tv.lits) == 0 && len(uppers) == 0 && !tv.star && !tv.synth {
		if bs, own, ok := s.selfTypeBounds(tv); ok {
			if len(bs) > 0 {
				uppers = bs
			} else {
				selfStar = own
			}
		}
	} else if len(lowers) == 0 && len(tv.lits) == 0 && len(uppers) > 0 && !tv.star && !tv.synth {
		// Only upper constraints, all supertypes of a self type's star,
		// none of its class: K2 2.5 infers U & Captured(*), which is the
		// captured star, within the bound: E of <E : Enum<E>> for an
		// L<out E> expected as L<Any>.
		if bs, own, ok := s.selfTypeBounds(tv); ok && len(bs) == 0 && len(own) == 1 && s.starBelow(own[0], uppers) {
			selfStar, uppers = own, nil
		}
	}
	val := types.InvalidType
	captured := false
	declOnly := len(tv.lower) == 0 && len(tv.lits) == 0 && len(tv.upper) > 0 && !tv.star && !tv.synth && !tv.selectUp && !tv.throwUp &&
		!slices.ContainsFunc(tv.upper, func(u types.Type) bool { return !slices.Contains(tv.declUp, u) })
	if declOnly {
		// A builder's variable is inferred from its lambda's stubs.
		declOnly = len(s.c.stubs) == 0 && len(stubs) == 0 && len(upperStubs) == 0 && len(s.lambdas) == 0
	}
	switch {
	case declOnly:
		// Only its declared bounds: R of <T : A, R : T> in a call that
		// gives neither.
		s.errs = append(s.errs, inferError{tv.pos, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '" + tv.v.Name + "'. Specify it explicitly."})
		tv.uninferred = true
	case len(lowers) > 0:
		val = lowers[0]
		for _, l := range lowers[1:] {
			val = c.lub(val, l)
		}
		if j, ok := s.sameClassJoin(val, tv); ok {
			val = j
		}
		for _, l := range tv.lower {
			// A lower bound with variables in it, of a supertype's class,
			// takes part as that class, as in K2's common supertype:
			// List<E> of emptyList() and MutableList<X> give List<X>,
			// and E is then X. A platform type, (Mutable)List<X>!,
			// takes a List<E> as it is.
			l = s.apply(l)
			if l.HasVars() && l.K == types.Class && l.C != nil && !s.c.onlyStubs(l) && val.IsIntersection() && !val.P {
				// Of an intersection, through its one component of
				// the class: MutableSet<String> & Set<Int>, of a T
				// with those upper bounds, and Set<E> give Set<String>.
				var sups []types.Type
				for _, comp := range val.Param().Bounds {
					if sup, ok := c.asSuper(comp.NonNull(), l.C); ok {
						sups = append(sups, sup)
					}
				}
				if len(sups) == 1 {
					sup := s.stubArgs(sups[0], l)
					if types.MayBeNull(val) {
						sup = sup.Nullable()
					}
					val = sup
				}
				continue
			}
			if !l.HasVars() || l.K != types.Class || l.C == nil || s.c.onlyStubs(l) || val.K != types.Class || val.C == nil || val.C == l.C || val.P {
				continue
			}
			if sup, ok := c.asSuper(val, l.C); ok {
				sup = s.stubArgs(sup, l)
				if val.N {
					sup = sup.Nullable()
				}
				val = sup
			} else if j, ok := s.stubJoin(val, l); ok {
				val = j
			}
		}
		if len(tv.lits) > 0 && !litsFit(tv.lits, val) {
			val = c.lub(val, s.litType(tv, nil))
		}
		if len(lowers) > 1 && len(tv.lits) == 0 {
			val = s.withinUppers(val, lowers, s.withDeclared(tv, uppers))
			val = s.flexExact(val, lowers, uppers)
		}
		if len(lowers) > 1 {
			val = s.equalityWins(tv, val, lowers, uppers)
		}
		val = s.flexArgWins(tv, val, lowers, uppers)
		// A nullable lower bound with variables makes it nullable too, as
		// in Kotlin: Out<String> and Out<M>? give Out<String>?, and M
		// String.
		if !types.MayBeNull(val) && slices.ContainsFunc(tv.lower, func(l types.Type) bool {
			l = s.apply(l)
			return l.HasVars() && l.N && (l.K != types.TypeVar || len(lowers) > 0 && !l.P)
		}) {
			val = val.Nullable()
		}
		// A null for a flexible T decides it, unless a lower bound does:
		// one that isn't an explicit type argument's, or one that is but
		// takes null itself, String? of foo9<String?>(JavaBox(null)).
		if s.flexNull(tv) && len(tv.lits) == 0 && !slices.ContainsFunc(lowers, func(l types.Type) bool {
			return l.K != types.Nothing && (!slices.Contains(tv.strictArg, l) || types.AcceptsNull(l) && !l.P)
		}) {
			if u, ok := s.platformUpper(tv, uppers); ok {
				// It is the platform form of an upper bound from a
				// flexible type, which decides it: Collections.singletonList(
				// null) for a List<String> is a List<String!>.
				val = u
			} else if !slices.ContainsFunc(tv.upper, func(u types.Type) bool {
				// Nor does the variable's declared bound, which null
				// breaks instead: T : Any of kj(JavaBox(null)), whose T
				// can't be inferred.
				if slices.Contains(tv.typeArgUp, u) || slices.Contains(tv.strictArg, u) || slices.Contains(tv.boundUp, u) {
					return false
				}
				u = s.apply(u)
				if slices.ContainsFunc(tv.v.Bounds, func(b types.Type) bool { return s.c.sameType(s.apply(b), u) }) {
					return false
				}
				return !u.HasVars() && !types.AcceptsNull(u)
			}) {
				val = types.NullType
			}
		}
		if isUnsigned(val) && val.NonNull().C.Name == "kotlin/UInt" {
			// A UInt from unsigned literals is the variable's ULong,
			// UByte or UShort bound, as T of f<T : UByte>(1u): the call
			// retypes the literals that fit, and those that don't, or a
			// UInt that is no literal, are not passed.
			for _, b := range tv.v.Bounds {
				if b = s.apply(b); !b.HasVars() && isUnsigned(b) && !c.subtype(val, b) {
					val = b.NonNull()
				}
			}
		}
		if val.IsIntersection() && !val.P && len(tv.v.Bounds) == 1 {
			if b := s.apply(tv.v.Bounds[0]).NonNull(); !b.HasVars() && b.K != types.Any {
				val = c.boundedIntersection(val, b)
			}
		}
	case len(tv.lits) > 0:
		val = s.litType(tv, append(uppers, s.litUppers(tv)...))
	case len(uppers) > 0:
		val = uppers[0]
		for _, u := range uppers[1:] {
			switch {
			case c.subtype(u, val):
				val = u
			case !types.MayBeNull(val) && c.subtype(u.NonNull(), val):
				val = u.NonNull() // Any and List<Any>? give List<Any>
			case !types.MayBeNull(u) && c.subtype(val.NonNull(), u):
				val = val.NonNull()
			case u.IsParam() && !u.N && types.MayBeNull(val) && !c.subtype(val, u) && c.subtype(val.NonNull(), u):
				// Z? and an M that may be null, for Z : M, give Z, below
				// both, for K2's Z? & M.
				val = val.NonNull()
			}
		}
		// Bounds that none of the others is below give their
		// intersection: E <: Int and E <: String, of In<E> for an
		// In<Int> and an In<String>, give Int & String, of which kotlinc
		// only warns that it is empty, with declared bounds too (a
		// candidate with one is inapplicable among others: see
		// emptyUppers).
		// So does a type parameter of the code, as S <: K and S <: I2 of
		// fun <T, S : T> Bar<T>.f(Foo<in S>) for a Foo<K> and a Bar<I2>,
		// K & I2.
		comps := []types.Type{val}
		for _, u := range uppers {
			if !c.subtype(val, u) && intersectableOrParam(u) && intersectableOrParam(val) {
				comps = append(comps, u)
			}
		}
		if len(comps) > 1 {
			val = c.intersect(comps)
		}
		// A non-null bound intersects a nullable upper bound: T? <: X?
		// for T : Annotation gives T = X, and T <: A, for a type parameter
		// A with a nullable bound and T : Any, gives T = A & Any.
		if types.MayBeNull(val) {
			for _, b := range tv.v.Bounds {
				// A class bound's nullability doesn't depend on variables
				// in its arguments: T? <: TestEnum? for T : Enum<T>.
				if b = s.apply(b); (!b.HasVars() || b.K == types.Class) && !types.AcceptsNull(b) {
					val = val.NonNull()
					break
				}
			}
		}
	case tv.star:
		captured = true // within its bounds by construction
		val = types.AnyType.Nullable()
		for _, b := range tv.v.Bounds {
			// In its own bound, the variable is a star: E : Enum<E> gives
			// Enum<*>.
			if b = (types.Subst{tv.v: {V: types.Star}}).Apply(s.apply(b)); !b.HasVars() {
				val = b
			}
		}
	case len(selfStar) > 0:
		// Kotlin's captured star of the variable's own bounds, which kc
		// approximates by them: B of <B : Builder<B>> is Builder<*>.
		captured = true
		val = selfStar[0]
		if len(selfStar) > 1 {
			val = c.intersect(selfStar)
		}
		s.flexSelfStar(tv)
	case tv.synth:
		val = types.InvalidType
	case tv.selectUp && len(tv.v.Bounds) > 0:
		// Bounded by a synthetic call's result too (see selectBound), as
		// K2 has it: its declared bound, whose value isn't used.
		val = types.AnyType.Nullable()
		var bs []types.Type
		for _, b := range tv.v.Bounds {
			if b = s.apply(b); !b.HasVars() {
				bs = append(bs, b)
			}
		}
		switch len(bs) {
		case 0:
		case 1:
			val = bs[0]
		default:
			val = c.intersect(bs)
		}
	default:
		if b, ok := s.platformBound(tv); ok {
			val = b
			break
		}
		s.errs = append(s.errs, inferError{tv.pos, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '" + tv.v.Name + "'. Specify it explicitly."})
		tv.uninferred = true
		if s.nothingFix {
			val = types.NothingType
		}
	}
	// A variable with only upper constraints is their intersection with
	// its declared bounds, as K2 infers it. kc has no intersection types:
	// it takes a bound below the constraints, and otherwise keeps them,
	// empty or not: S of fun <S : Out<B>> for Foo<in S> and a Foo<K> of
	// K : Out<L> is K & Out<B>.
	upperOnly := len(lowers) == 0 && len(tv.lits) == 0 && len(uppers) > 0
	suspendLowers := false
	if sus, ok := s.suspendLambdaLowers(tv, lowers, uppers); ok {
		// The lambdas below it are suspend, as K2 analyzes them before
		// it fixes the variable, which it fixes to their type: out of its
		// declared bound, reported below.
		val, suspendLowers = sus, true
	}
	inBounds := map[int]bool{}
	if upperOnly {
		for i, b := range tv.v.Bounds {
			if b = s.apply(b); b.HasVars() || c.subtype(val, b) {
				continue
			}
			switch {
			case c.subtype(b, val):
				val = b
				inBounds[i] = true
			case !types.MayBeNull(val) && c.subtype(b.NonNull(), val):
				val = b.NonNull()
				inBounds[i] = true
			case tv.v.Origin != nil && tv.v.Origin.Reified:
				// An intersection is no reified type argument.
				s.errs = append(s.errs, inferError{tv.pos, "TYPE_INTERSECTION_AS_REIFIED_ERROR", "type argument for reified type parameter '" + tv.v.Name +
					"' was inferred to the intersection of ['" + ownedTypeString(b) + "' & '" + ownedTypeString(val) + "']. Reification of an intersection type results in the common supertype being used. This may lead to subtle issues and an explicit type argument is encouraged"})
				inBounds[i] = true
			case s.suspendOverBound(tv, val, b):
				// Reported as out of the bound, below.
			default:
				// K2 infers the intersection, of which kotlinc only warns
				// if it is empty, as T of fun <T : Foo> foo(): T? for a
				// Bar? is Foo & Bar; kc keeps the constraints'.
				inBounds[i] = true
			}
		}
	}
	if len(lowers) > 0 && s.lambdaInput(tv) {
		// As K2 approximates the input types of a lambda: T of
		// it.checkType { } for a lambda that takes a capture.
		val = approxCaptures(val)
	}
	if !tv.uninferred && s.errorLambdaArg(tv, val) {
		// A lambda passed for it whose result is an error, id {
		// undefined() } or id { [] } without a listOf, is K2's lambda of
		// an unknown return type, which leaves the variable uninferred
		// (kt85842NoStdlib.kt).
		s.errs = append(s.errs, inferError{tv.pos, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '" + tv.v.Name + "'. Specify it explicitly."})
		tv.uninferred = true
		val = types.InvalidType
	}
	if ls := s.uninferredResultLambdas(tv); len(ls) > 0 {
		// A lambda passed for it whose result has a variable that isn't
		// inferred, id { emptyList() }: K2's variable of the lambda's
		// return type, which isn't inferred either, is reported at the
		// lambda as an uninferred implicit parameter, and leaves the
		// variable uninferred where nothing else bounds it
		// (collectionLiterals/multipleOverloads/lambdaInCL.kt).
		for _, l := range ls {
			s.errs = append(s.errs, inferError{syntax.StartPos(l), "CANNOT_INFER_IT_PARAMETER_TYPE", "cannot infer type for implicit value parameter 'it'. Specify it explicitly."})
		}
		if !tv.uninferred && s.errorLambdaVar(tv, map[*tvar]bool{}) {
			s.errs = append(s.errs, inferError{tv.pos, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '" + tv.v.Name + "'. Specify it explicitly."})
			tv.uninferred = true
			val = types.InvalidType
		}
	}
	if !tv.uninferred && val.K != types.Invalid && len(tv.lits) == 0 && len(lowers) > 0 && !slices.ContainsFunc(lowers, func(l types.Type) bool {
		return !l.Has(func(u types.Type) bool { return u.K == types.Invalid && !reportedError(u) })
	}) && c.inUninferredRecv() {
		// Bounded only by the type of a parameter of a lambda whose
		// receiver's variable its call couldn't infer, it of b { }
		// for a fun <R> b(lambda: R.(List<R>) -> Unit): K2's types of
		// the uninferred R, which leave it uninferred too, T of
		// it.extension() (stubTypeReceiverRestriction.kt).
		s.errs = append(s.errs, inferError{tv.pos, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '" + tv.v.Name + "'. Specify it explicitly."})
		tv.uninferred = true
		val = types.InvalidType
	}
	if !s.onlyInputOK(tv, val) {
		s.errs = append(s.errs, inferError{tv.pos, "TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR", "type inference failed. The value of the type parameter '" + tv.v.Name +
			"' must be mentioned in input types (argument types, receiver type, or expected type). Try to specify it explicitly."})
	}
	tv.fixed = true
	tv.approx = captured
	if s.vals == nil {
		s.vals = types.Subst{}
	}
	if tv.uninferred && val.K == types.Invalid && !val.D {
		val = uninferredType
	}
	s.vals[tv.v] = types.Arg{T: val}
	if val.K == types.Invalid {
		return
	}
	// A declared bound that mentions it is now the fixation's
	// constraint, which K2 counts: T <: G of <G : Enum<G>, T : G> once G
	// is known from the receiver.
	for _, o := range s.vars {
		if len(o.declUp) > 0 {
			o.declUp = slices.DeleteFunc(o.declUp, func(u types.Type) bool {
				return u.Has(func(w types.Type) bool { return w.K == types.TypeVar && w.Param() == tv.v })
			})
		}
	}
	switch {
	case tv.capt.V != types.Inv:
		defer func() { s.vals[tv.v] = tv.capt }()
	case len(selfStar) == 1 && len(tv.v.Bounds) == 1:
		// The captured star itself, as Klass<T> is Klass<*> for it, not
		// Klass<Klass<*>>; T alone is still Klass<*>.
		defer func() { s.vals[tv.v] = types.Arg{V: types.Star} }()
	}
	fixing := s.fixing
	s.fixing = tv
	for _, l := range tv.lower {
		s.sub(l, val)
	}
	for _, u := range tv.upper {
		s.sub(val, u)
	}
	s.fixing = fixing
	if tv.captBound && (len(lowers) > 0 || len(tv.lits) > 0) && !captured && !tv.proj && val.K != types.Nothing {
		tv.boundErr = true
		switch {
		case tv.captRec && len(tv.args) > 0:
			// The receiver's projection makes the member unusable to
			// K2, at its arguments (inference/recursiveTypes/kt61717.kt).
			for _, a := range tv.args {
				s.errs = append(s.errs, inferError{a.Pos(), "MEMBER_PROJECTED_OUT", "the receiver's projection prohibits the use of a member taking a '" + tv.v.Name + "'"})
			}
		case len(tv.args) > 0:
			// As of an argument out of a proper bound: Nothing was
			// expected, b.put(1) of a Box<out Number>'s <T : X> put(t: T).
			tv.argOut = true
			s.errs = append(s.errs, inferError{tv.pos, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '" + tv.v.Name + "'. Specify it explicitly."})
			for _, a := range tv.args {
				name := "ARGUMENT_TYPE_MISMATCH"
				if isNullLit(a) {
					name = "NULL_FOR_NONNULL_TYPE"
				}
				s.errs = append(s.errs, inferError{a.Pos(), name, "argument type mismatch: actual type is " + val.String() + ", but Nothing was expected"})
			}
		default:
			s.errs = append(s.errs, inferError{tv.pos, "UPPER_BOUND_VIOLATED", "type argument is not within its bounds: inferred type " +
				val.String() + " of type parameter '" + tv.v.Name + "' is not a subtype of its bound's captured type"})
		}
	}
	// A projection's captured type is within the bounds, as of Kotlin 2.5
	// (KT-79864) also where an argument's type is a capture K2 keeps:
	// valueOf(d::class.myJava, s) for <T : Enum<T>> valueOf(Class<T>, String).
	proj := tv.proj
	for i, b := range tv.v.Bounds {
		if tv.captBound && tv.boundErr {
			break // reported of the captured bound
		}
		// A plugin's code isn't checked, as kotlinc's plugins write IR:
		// serialization's passes a class's T to encodeNullableSerializableElement<T : Any>.
		if b = s.apply(b); !captured && !proj && !inBounds[i] && !c.state.plugin && !b.HasVars() && !c.subtype(val, b) {
			if (upperOnly || suspendLowers) && s.suspendOverBound(tv, val, b) {
				// The lambdas are suspend by the suspend function type
				// above the variable, as K2 analyzes them before it fixes
				// it, which puts the variable out of its bound: f { x -> }
				// for fun <T : (Int) -> Unit> f(x: T): T, of an expected
				// suspend (Int) -> Unit.
				s.errs = append(s.errs, inferError{tv.pos, "UPPER_BOUND_VIOLATED", "type argument is not within its bounds: type parameter '" + tv.v.Name +
					"' must be subtype of '" + b.String() + "', but actual: '" + val.String() + "'"})
				for _, a := range tv.args {
					s.errs = append(s.errs, inferError{a.Pos(), "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is " + val.String() + ", but " + b.String() + " was expected"})
				}
				tv.boundErr = true
				break
			}
			if len(tv.args) > 0 && !slices.ContainsFunc(tv.args, func(a syntax.Expr) bool { return a.Type().HasVars() }) {
				// K2 infers no type from an argument outside the bound:
				// the argument doesn't fit its parameter. Not one of a
				// builder's variable's type, whose system kc would then
				// fail.
				s.errs = append(s.errs, inferError{tv.pos, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '" + tv.v.Name + "'. Specify it explicitly."})
				tv.argOut = true
				for _, a := range tv.args {
					name := "ARGUMENT_TYPE_MISMATCH"
					if isNullLit(a) {
						// K2's null for a non-null type: foo7(null) of
						// <T : Any> foo7(a: T).
						name = "NULL_FOR_NONNULL_TYPE"
					}
					s.errs = append(s.errs, inferError{a.Pos(), name, "argument type mismatch: actual type is " + val.String() + ", but " + b.String() + " was expected"})
				}
				break
			}
			if tv.warnBounds && !val.HasVars() {
				continue
			}
			if s.selfDependent(tv.v.Bounds[i], tv) {
				// A bound over the variable and other variables of the
				// call, B : Builder<B, S>, is no constraint K2 checks the
				// fixed B against: it only warns of it once the call is
				// complete (see noteInferredBounds). One over the variable
				// alone, B : Builder<B> or E : Enum<E>, is, as is one over
				// the others alone, T : IBar<S>, or a proper one.
				continue
			}
			if tv.viaFix && tv.call != nil && s.call != nil && tv.call != s.call && !val.HasVars() {
				// A variable of an argument's call, out of its bound by
				// the value another variable is fixed to, as K of
				// select(SubInv<String>(), create()) for <K : Number>
				// create(): Inv<K>: K2 finds the outer call's system
				// contradictory, TYPE_MISMATCH, and only warns of the
				// argument's call (see noteInferredBounds).
				tv.outerBound = b
				if e := (inferError{s.call.Fun.Pos(), "TYPE_MISMATCH", "type mismatch: inferred type is " + val.String() + " but " + b.String() + " was expected"}); !slices.Contains(s.errs, e) {
					s.errs = append(s.errs, e)
				}
				break
			}
			tv.boundErr = true
			if tv.recvOut {
				break
			}
			if tv.viaFix && !tv.ownLower && len(tv.lits) == 0 && !tv.v.Bounds[i].HasVars() && !val.HasVars() && !s.pcla {
				// Below it only by the value another variable is fixed to,
				// T by S := Out<Any> of foo { x: Out<Any> -> } for <S :
				// Out<T>, T : CharSequence> foo(x: (S) -> Unit): K2 checks
				// the bound once T is fixed, UPPER_BOUND_VIOLATED and the
				// fixation's TYPE_MISMATCH
				// (upperBoundViolatedOnVariableDependentOnLambdaParameter.kt).
				s.errs = append(s.errs, inferError{tv.pos, "UPPER_BOUND_VIOLATED", "type argument is not within its bounds: type parameter '" + tv.v.Name +
					"' must be subtype of '" + b.String() + "', but actual: '" + val.String() + "'"},
					inferError{tv.pos, "TYPE_MISMATCH", "type mismatch: inferred type is " + val.String() + " but " + b.String() + " was expected"})
				break
			}
			if !tv.v.Bounds[i].HasVars() && !val.HasVars() && !s.pcla {
				// Out of a proper bound, K2 can't infer the variable: of
				// take(create()) for take(Inv<String>) and <K : Number>
				// create(): Inv<K>, or val x: Inv<String> = create(). An
				// argument whose type puts it there doesn't fit its
				// parameter, Inv<String>() of inv(Inv<K>).
				if e := (inferError{tv.pos, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '" + tv.v.Name + "'. Specify it explicitly."}); !slices.Contains(s.errs, e) {
					s.errs = append(s.errs, e)
				}
				if s.argOf != nil && len(tv.args) == 0 && len(tv.argsIn) == 0 {
					// Out of it by the parameter's type the call is passed
					// for, the call doesn't fit the parameter.
					s.errs = append(s.errs, inferError{syntax.StartPos(s.argOf), "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: type parameter '" + tv.v.Name +
						"' of the call would be " + val.String() + ", not a subtype of " + b.String()})
				}
				for _, a := range tv.argsIn {
					at := a.Type()
					if at.K == types.Invalid || at.HasVars() && c.onlyStubs(at) {
						continue
					}
					if at = s.apply(at); at.HasVars() {
						// An argument whose own call's variables aren't
						// fixed yet, JavaBox(null) of kj(JavaBox(null))
						// for a <T : Any>: it is out of the bound all the
						// same, as K2 reports.
						s.errs = append(s.errs, inferError{syntax.StartPos(a), "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: type parameter '" + tv.v.Name +
							"' would be " + val.String() + ", not a subtype of " + b.String()})
						continue
					}
					s.errs = append(s.errs, inferError{syntax.StartPos(a), "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is " + at.String() +
						", for which type parameter '" + tv.v.Name + "' would be " + val.String() + ", not a subtype of " + b.String()})
				}
				break
			}
			s.errs = append(s.errs, inferError{tv.pos, "UPPER_BOUND_VIOLATED", "type argument is not within its bounds: inferred type " +
				val.String() + " of type parameter '" + tv.v.Name + "' is not a subtype of " + b.String()})
		}
	}
}

// flexSelfStar reports, as K2 does, that a variable of an argument's
// call fixed to the captured star of its self type, E2 of defaultB() for
// <E2 : Enum<E2>>, that is equal to a flexible variable, E1! of a Java
// method's InterfaceA<E1>, contradicts its bound: K2 checks the fixed
// Captured(*) & Any against Enum<Captured(*)!>! and finds the outer
// call's system contradictory, TYPE_MISMATCH (KT-73434,
// funA(JavaHelper.createInterfaceA(), defaultB()) for fun <R>
// funA(InterfaceA<R>, InterfaceB<R>)).
func (s *system) flexSelfStar(tv *tvar) {
	if tv.call == nil || s.call == nil || tv.call == s.call {
		return
	}
	flex := func(t types.Type) bool {
		if t.K != types.TypeVar || !t.P {
			return false
		}
		w := s.byVar[t.Param()]
		return w != nil && w != tv && !w.fixed
	}
	if !slices.ContainsFunc(tv.lower, flex) && !slices.ContainsFunc(tv.upper, flex) {
		return
	}
	pos := s.call.Fun.Pos()
	if slices.ContainsFunc(s.errs, func(e inferError) bool { return e.pos == pos && e.name == "TYPE_MISMATCH" }) {
		return
	}
	capt := types.ParamType(&types.TypeParamSym{Name: "Captured(*)", Var: types.Inv})
	capt.N, capt.P = true, true
	for _, b := range tv.v.Bounds {
		if b.K != types.Class || b.A == nil || !b.Has(func(u types.Type) bool { return u.IsParam() && u.Param() == tv.v }) {
			continue
		}
		want := (types.Subst{tv.v: {T: capt}}).Apply(b)
		s.errs = append(s.errs, inferError{pos, "TYPE_MISMATCH", "type mismatch: inferred type is Captured(*) & Any but " + want.String() + "! was expected"})
		return
	}
}

// hasProperLower reports whether a lower bound of tv is known: not
// only other variables, as T of ArrayList<T> <: MutableList<R>, equal
// to an R with only a literal below, whose literal is then T's too.
func (s *system) hasProperLower(tv *tvar) bool {
	return slices.ContainsFunc(tv.lower, func(l types.Type) bool { return !s.apply(l).HasVars() })
}

// selfTypeBounds reports whether tv, which has no other bounds, is
// inferred from its declared bounds, as K2 does when one of them is a
// self type (VariableFixationFinder.areAllProperConstraintsSelfTypeBased):
// T of <T : B> on a Builder<B : Builder<B>>, or on a Builder<K> in
// <K : Builder<K>>. A declared bound is no information otherwise: T of
// <T : CharSequence> needs another. None may depend on another unfixed
// variable. bs are the bounds without tv in them, which K2 infers tv
// from; own, where there are none, are those with tv, with a star for
// it (ResultTypeResolver.getDefaultTypeForSelfType): B of <B :
// Builder<B>> is Builder<*>.
func (s *system) selfTypeBounds(tv *tvar) (bs, own []types.Type, ok bool) {
	self := false
	for _, b := range tv.v.Bounds {
		if s.selfDependent(b, tv) {
			// A bound over the variable and the call's other type
			// parameters, X : C<X, S>, is no self type to K2, even with
			// S fixed: makeC("") can't infer X, as m() can for <X : C<X,
			// String>>.
			return nil, nil, false
		}
		b = s.apply(b)
		if b.Has(func(u types.Type) bool {
			if u.K != types.TypeVar || u.Param() == tv.v {
				return false
			}
			o := s.byVar[u.Param()]
			return o != nil && !o.fixed
		}) {
			return nil, nil, false
		}
		if b.Has(func(u types.Type) bool { return u.K == types.TypeVar && u.Param() == tv.v }) {
			if b.K == types.Class && isSelfType(b) {
				own = append(own, starredVar(b, tv.v))
				self = true
			}
			continue
		}
		self = self || isSelfType(b)
		bs = append(bs, b)
	}
	if !self || len(bs) == 0 && len(own) == 0 {
		return nil, nil, false
	}
	return bs, own, true
}

// starBelow reports whether star, a self type's bound with a star for the
// variable, is below each of uppers and of another class than each.
func (s *system) starBelow(star types.Type, uppers []types.Type) bool {
	if star.K != types.Class || star.C == nil {
		return false
	}
	for _, u := range uppers {
		if u.K == types.Class && u.C == star.C || !s.c.subtype(star, u) {
			return false
		}
	}
	return true
}

// isSelfType reports whether t is a self type, as K2's
// hasRecursiveTypeParametersWithGivenSelfType or isRecursiveTypeParameter
// has it: a class type with a type parameter bounded by the class with
// itself in it, as Enum<E : Enum<E>>, an intersection with one, or a
// type parameter whose bound has it.
func isSelfType(t types.Type) bool {
	switch {
	case t.IsIntersection():
		return slices.ContainsFunc(t.Param().Bounds, isSelfType)
	case t.K == types.TypeParam:
		p := t.Param()
		return slices.ContainsFunc(p.Bounds, func(b types.Type) bool { return mentionsParam(b, p) })
	case t.K == types.Class && t.C != nil:
		t.C.Ensure() // a Java class's type parameters' bounds
		for _, p := range t.C.TypeParams {
			for _, b := range p.Bounds {
				if b.K == types.Class && b.C == t.C && mentionsParam(b, p) {
					return true
				}
			}
		}
	}
	return false
}

func mentionsParam(t types.Type, p *types.TypeParamSym) bool {
	return t.Has(func(u types.Type) bool { return u.IsParam() && u.Param() == p })
}

// starredVar replaces the arguments that are v in t by stars, at any depth.
func starredVar(t types.Type, v *types.TypeParamSym) types.Type {
	if t.K != types.Class || t.A == nil {
		return t
	}
	args := make([]types.Arg, t.A.Len())
	for i, a := range t.A.List {
		switch {
		case a.V == types.Star:
			args[i] = a
		case a.T.K == types.TypeVar && a.T.Param() == v:
			args[i] = types.Arg{V: types.Star}
		default:
			args[i] = types.Arg{V: a.V, T: starredVar(a.T, v)}
		}
	}
	t.A = types.MakeArgs(args)
	return t
}

// litUppers returns the Long, Short or Byte types that the unfixed
// variables above tv are known to be above: the integer literals passed
// for tv take such a type, as 1 of has("a" to 1) for has(element:
// Pair<K, V>) once a Map<String, Long> gives V the Long.
func (s *system) litUppers(tv *tvar) []types.Type {
	var out []types.Type
	for _, u := range tv.upper {
		if u = s.apply(u); u.K != types.TypeVar || u.N {
			continue
		}
		uv := s.byVar[u.Param()]
		if uv == nil || uv.fixed || len(uv.lits) > 0 {
			continue
		}
		t := types.InvalidType
		for _, l := range uv.lower {
			if l = s.apply(l); l.HasVars() {
				continue // tv itself, or another variable below it
			}
			if t.K != types.Invalid && l != t {
				t = types.InvalidType
				break
			}
			t = l
		}
		if (t.K == types.Long || t.K == types.Short || t.K == types.Byte) && !t.N {
			out = append(out, t)
		}
	}
	return out
}

// litType is the type of the integer literals passed for a variable: Int,
// unless the variable must be a Long, Byte or Short that they fit, below
// one of uppers or by its declared bound, as T of C<T : Long>(1).
func (s *system) litType(tv *tvar, uppers []types.Type) types.Type {
	t := types.IntType
	for _, u := range uppers {
		if litsFit(tv.lits, u) {
			t = u.NonNull()
		}
	}
	if t != types.IntType {
		return t
	}
	for _, b := range tv.v.Bounds {
		if b = s.apply(b); !b.HasVars() && !s.c.subtype(types.IntType, b) && litsFit(tv.lits, b) {
			return b.NonNull()
		}
	}
	return types.IntType
}

// lub is the common supertype of two inferred bounds.
func (c *Checker) lub(a, b types.Type) types.Type {
	if t, ok := c.join(a, b); ok {
		return t
	}
	return joinNull(c.commonSuper(a.NonNull(), b.NonNull(), 0), a, b)
}

// finish completes the system, reports what could not be inferred and
// writes the results into the tree.
func (s *system) finish() {
	s.resolveCLAtoms()
	s.resolveCSRAtoms()
	r := s.c.joinRun(s)
	if r == nil && s.dep != nil && s.ok && s.c.stubs != nil {
		// K2's postponed call: its variables without a proper constraint
		// are the builder's call's to fix.
		s.completePostponed()
		if s.unfixed() {
			r = s.dep
		}
	}
	if r != nil {
		if !slices.Contains(r.joined, s) {
			r.joinChecked(s)
		}
	} else {
		s.complete()
		for len(s.clAtoms) > 0 {
			// Those of the calls that its lambdas end with.
			s.resolveCLAtoms()
			s.complete()
		}
		s.deferStubIntersections()
	}
	// A fixup may add errors and fixups of its own, as the one that writes
	// the results of a builder's lambda does (see pclaSession): they are
	// reported and run too.
	n := 0
	report := func() {
		for ; n < len(s.errs); n++ {
			if e := s.errs[n]; e.name == "CANNOT_INFER_PARAMETER_TYPE" && slices.ContainsFunc(s.vars, func(tv *tvar) bool {
				return tv.recvNullCapt && tv.v != nil && strings.Contains(e.msg, "'"+tv.v.Name+"'")
			}) {
				continue
			}
			s.c.errorf(s.errs[n].pos, s.errs[n].name, "%s", s.errs[n].msg)
		}
	}
	report()
	for i := 0; i < len(s.fixups); i++ {
		s.fixups[i](s)
	}
	report()
	s.c.pclaPostpone(s)
}

// deferStubIntersections has the variables of s, a call that didn't
// join a builder's run, that were fixed to an intersection with one of
// the builder's variables, as T of one(x) for an x as B smart cast from
// an X, reported uninferred if the builder's variable is: K2 infers the
// call with the builder's, as it doesn't fix a variable to a type with
// one not yet inferred.
func (s *system) deferStubIntersections() {
	c := s.c
	if len(c.stubs) == 0 || c.pclaRun() == nil {
		return
	}
	for _, tv := range s.vars {
		a, ok := s.vals[tv.v]
		if !tv.fixed || !ok || !a.T.IsIntersection() {
			continue
		}
		var stubs []*types.TypeParamSym
		for _, b := range a.T.Param().Bounds {
			if b.K == types.TypeVar && c.stubs[b.Param()] != nil {
				stubs = append(stubs, b.Param())
			}
		}
		if len(stubs) == 0 {
			continue
		}
		pos, name := tv.pos, tv.v.Name
		c.pclaDefer(func(sub types.Subst) {
			for _, v := range stubs {
				if a, ok := sub[v]; ok && a.T.K == types.Invalid {
					c.errorf(pos, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", name)
					return
				}
			}
		})
	}
}

// final returns t with all variables replaced: those that could not be
// inferred become the error type. Those of a builder lambda's parameter
// types being inferred stay: see stubInference.
func (s *system) final(t types.Type) types.Type {
	t = s.apply(t)
	if t.HasVars() && !s.c.onlyStubs(t) {
		return types.InvalidType
	}
	return t
}

// withDeclared returns uppers and tv's declared bounds without
// variables that aren't among them.
func (s *system) withDeclared(tv *tvar, uppers []types.Type) []types.Type {
	out := uppers
	for _, b := range tv.v.Bounds {
		if b = s.apply(b); !b.HasVars() && b.K == types.Class && !slices.ContainsFunc(out, func(u types.Type) bool { return s.c.sameType(u, b) }) {
			out = append(slices.Clip(out), b)
		}
	}
	return out
}

// withinUppers returns the least upper bound val of lowers, or, if it is not
// within uppers, an upper bound that all lowers are within, which stands
// for kotlinc's more precise common supertype: MyClass<out A & D> of
// MyClass<B> and MyClass<C>, for B and C both A and D, which kc's is
// MyClass<out A>, for an expected Set<MyClass<out D>>.
func (s *system) withinUppers(val types.Type, lowers, uppers []types.Type) types.Type {
	c := s.c
	fits := func(t types.Type) bool {
		for _, u := range uppers {
			if !c.subtype(t, u) {
				return false
			}
		}
		return true
	}
	if len(uppers) == 0 || fits(val) {
		return val
	}
	// Only where kc's is a less precise one: an intersection kc lacks,
	// at the top or as the type of a projection.
	shaped := func(u types.Type) bool {
		if val.A == nil || val.A.Len() == 0 {
			return true
		}
		if u.K == types.Class && u.C != nil && val.K == types.Class {
			// Another of the lowers' common supertypes than kc's:
			// CharSequence of a String and a StringBuilder, which kc's
			// is Comparable<String & StringBuilder>.
			if _, ok := c.asSuper(val, u.C); !ok {
				return true
			}
		}
		if u.K != types.Class || u.C != val.C || u.A == nil || u.A.Len() != val.A.Len() {
			return false
		}
		for i, a := range val.A.List {
			if b := u.A.Get(i); a.V != b.V || a.V == types.Inv && !c.subtype(a.T, b.T) {
				return false
			}
		}
		return true
	}
	for _, u := range uppers {
		if !fits(u) || !shaped(u) {
			continue
		}
		ok := true
		for _, l := range lowers {
			if !c.subtype(l, u) {
				ok = false
				break
			}
		}
		if ok {
			return u
		}
	}
	return val
}

// equalityWins returns val, the join of tv's lower bounds, but if only a
// null among them keeps it from an upper bound that is also a lower one,
// an equality constraint, that bound, as K2 fixes the variable to it: T of put(m, 1,
// null) for a MutableList<Int> m and put(MutableList<T>, T, T) is Int,
// and the null is the argument that doesn't fit, not m.
func (s *system) equalityWins(tv *tvar, val types.Type, lowers, uppers []types.Type) types.Type {
	c := s.c
	fits := func(t types.Type) bool {
		return !slices.ContainsFunc(uppers, func(u types.Type) bool { return !c.subtype(t, u) })
	}
	if len(uppers) == 0 || fits(val) || !val.N || !fits(val.NonNull()) {
		return val
	}
	for _, u := range uppers {
		if !types.MayBeNull(u) && slices.ContainsFunc(lowers, func(l types.Type) bool { return c.sameType(l, u) }) && fits(u) &&
			!slices.ContainsFunc(lowers, func(l types.Type) bool {
				return !c.subtype(l, u) && l.K != types.Null && !(l.K == types.Nothing && l.N) && !s.flexLowerFits(tv, l, u)
			}) &&
			(len(tv.lits) == 0 || litsFit(tv.lits, u) || c.subtype(s.litType(tv, nil), u)) {
			return u
		}
	}
	return val
}

// flexArgWins returns, for val, a nullable value of tv from its lower
// bounds, its non-null form as a platform type where every nullable lower
// bound comes from an argument passed for tv's flexible type, Foo? <: V!,
// and an argument's parameter type gives a platform upper bound, V! <: Foo
// giving V <: Foo!: as K2, kl(J.listOf(s)) for a String? s and
// kl(l: List<String>) holds with a List<String!>, but not where a
// declaration's type is expected, val l: List<String> = J.listOf(s).
func (s *system) flexArgWins(tv *tvar, val types.Type, lowers, uppers []types.Type) types.Type {
	if !val.N || val.P || val.K == types.Null || len(tv.flexLower) == 0 || len(tv.lits) > 0 {
		return val
	}
	for _, l := range lowers {
		if l.N && !(l.K == types.Nothing || l.K == types.Null) && !slices.ContainsFunc(tv.flexLower, func(f types.Type) bool {
			return s.c.sameType(types.ApproxFlexNothing(s.apply(f)), l)
		}) {
			return val
		}
	}
	if !slices.ContainsFunc(tv.argUp, func(u types.Type) bool {
		u = s.apply(u)
		return u.P && !u.HasVars() && s.c.subtype(val.NonNull(), u.Flex())
	}) {
		return val
	}
	p := val.NonNull().Platform()
	if slices.ContainsFunc(uppers, func(u types.Type) bool { return !s.c.subtype(p, u) }) {
		return val
	}
	return p
}

// platformUpper returns the upper bound of tv, a variable null is passed
// for as its flexible type, that decides it: a platform type the expected
// type gives, or an argument's parameter type in a type argument, V! <:
// Foo giving V <: Foo!, below every other upper bound. As K2, val x:
// String = J.transform(null) holds, but eat(J.transform(null)) doesn't.
func (s *system) platformUpper(tv *tvar, uppers []types.Type) (types.Type, bool) {
	for _, u := range tv.upper {
		if slices.Contains(tv.typeArgUp, u) || slices.Contains(tv.strictArg, u) || slices.Contains(tv.argTopUp, u) ||
			slices.Contains(tv.declUp, u) || slices.Contains(tv.boundUp, u) {
			continue
		}
		if u = s.apply(u); !u.P || u.HasVars() || u.K == types.Null || u.Flex().K == types.Nothing {
			continue
		}
		if !slices.ContainsFunc(uppers, func(o types.Type) bool { return !s.c.subtype(u, o) }) {
			return u, true
		}
	}
	return types.Type{}, false
}

// flexLowerFits reports whether lower bound l of tv is one of its
// flexLower, whose non-null form is below u: Foo? <: V! holds for V = Foo.
func (s *system) flexLowerFits(tv *tvar, l, u types.Type) bool {
	return l.N && s.c.subtype(l.NonNull(), u) && !slices.Contains(tv.strictArg, u) && slices.ContainsFunc(tv.flexLower, func(f types.Type) bool {
		return s.c.sameType(types.ApproxFlexNothing(s.apply(f)), l)
	})
}

// finalArg is final for the type of a parameter that an argument is
// passed for: a variable fixed to a captured projection takes what can be
// written to the capture (see types.Subst.ApplyArg).
func (s *system) finalArg(t types.Type) types.Type {
	if t.HasVars() {
		t = s.vals.ApplyArg(t)
	}
	if t.HasVars() && !s.c.onlyStubs(t) {
		return types.InvalidType
	}
	return t
}

// fixVarsIn fixes the variables that t mentions, as a lambda needs before
// its parameter types are known. The variables their bounds mention are
// fixed first.
func (s *system) fixVarsIn(t types.Type) {
	seen := map[*tvar]bool{}
	var visit func(t types.Type, dep bool)
	visit = func(t types.Type, dep bool) {
		s.apply(t).Has(func(u types.Type) bool {
			if u.K != types.TypeVar {
				return false
			}
			tv := s.byVar[u.Param()]
			if tv == nil || tv.fixed || seen[tv] {
				return false
			}
			seen[tv] = true
			for _, b := range tv.lower {
				// Not V of V & Any <: T, of V <: T?, where also T? <: V, as
				// of V = T?, or in nested builders' shared system: as in
				// K2, the one readier is fixed first, T with the lower
				// bounds both have.
				if w := s.unfixedVar(b); w != nil && s.apply(b).D && (s.pcla || slices.ContainsFunc(w.lower, func(l types.Type) bool {
					l = s.apply(l)
					return l.K == types.TypeVar && l.N && l.Param() == tv.v
				})) {
					continue
				}
				visit(b, true)
			}
			// A variable it is a lower bound of (T1 <: T2) is fixed first
			// only if T1 has no proper bound of its own: else T2's other
			// bounds would give T1 its value, Nothing from TODO() in
			// elvis(f { it.method() }, TODO()).
			// But a proper upper bound gives way to T2's proper lower one,
			// as kotlinc prefers fixing variables with lower bounds: VR of
			// fun <T, VR : T> foo(x: T, fn: (VR?, T) -> Unit) in foo(1) {
			// prev: Int?, new -> } is fixed after T, an Int.
			lower := len(tv.lits) > 0 || slices.ContainsFunc(tv.lower, s.proper)
			own := lower || slices.ContainsFunc(tv.upper, s.proper)
			for _, b := range tv.upper {
				if !own || !s.isVar(b) || !lower && s.hasLower(b) {
					visit(b, true)
				}
			}
			// A variable t doesn't mention waits for a bound if it has none
			// yet: box()'s T of List<T> in f(arrayOf("a"), box()) { } takes
			// f's T, which the lambda's Array<T> needs, as its bound.
			if !tv.fixed && (!dep || s.fixable(tv)) {
				s.fix(tv)
			}
			return false
		})
	}
	visit(t, false)
}

// hasLower reports whether t is an unfixed variable with a proper lower
// bound other than Nothing, which kotlinc deems trivial: TODO()'s.
func (s *system) hasLower(t types.Type) bool {
	if !s.isVar(t) {
		return false
	}
	tv := s.byVar[s.apply(t).Param()]
	return len(tv.lits) > 0 || slices.ContainsFunc(tv.lower, func(b types.Type) bool {
		return s.proper(b) && s.apply(b).K != types.Nothing
	})
}

// hasUpper reports whether type t is a variable with a proper upper
// bound other than Any?, as a lambda's explicit parameter type gives
// the T of a (T) -> Unit.
func (s *system) hasUpper(t types.Type) bool {
	if !s.isVar(t) {
		return false
	}
	tv := s.byVar[s.apply(t).Param()]
	return slices.ContainsFunc(tv.upper, func(b types.Type) bool {
		b = s.apply(b)
		return s.proper(b) && !(b.K == types.Any && b.N)
	})
}

// fixable reports whether fix finds a value for tv in its bounds.
func (s *system) fixable(tv *tvar) bool {
	if len(tv.lits) > 0 || tv.star || slices.ContainsFunc(tv.lower, s.proper) || slices.ContainsFunc(tv.upper, s.proper) {
		return true
	}
	stub := func(b types.Type) bool { return s.c.onlyStubs(s.apply(b)) }
	return slices.ContainsFunc(tv.lower, stub) || slices.ContainsFunc(tv.upper, stub)
}

// selfInferable reports whether completing the system on its own infers
// every variable of t without errors, as it does for maxOf(1, 2) but not
// for listOf(), which needs an expected type.
func (s *system) selfInferable(t types.Type) bool {
	if !s.ok {
		return false
	}
	trial := s.clone()
	trial.complete()
	return trial.ok && len(trial.errs) == 0 && trial.proper(t)
}

// upperOnly reports whether t has an unfixed variable of s that nothing
// bounds from below, which only its upper bounds would fix: T of
// <T : Marker> get(key): T.
func (s *system) upperOnly(t types.Type) bool {
	return s.apply(t).Has(func(u types.Type) bool {
		if u.K != types.TypeVar {
			return false
		}
		tv := s.byVar[u.Param()]
		return tv != nil && !tv.fixed && len(tv.lower) == 0 && len(tv.lits) == 0 && !tv.star && !tv.proj
	})
}

// isVar reports whether t is an unfixed variable of s, or its nullable.
func (s *system) isVar(t types.Type) bool {
	t = s.apply(t)
	if t.K != types.TypeVar {
		return false
	}
	tv := s.byVar[t.Param()]
	return tv != nil && !tv.fixed
}

// owns reports whether the variables in t are all variables of s.
func (s *system) owns(t types.Type) bool {
	return !t.Has(func(u types.Type) bool { return u.K == types.TypeVar && s.byVar[u.Param()] == nil })
}

// known reports whether each unfixed variable in t has a known bound, so
// that it can be fixed.
func (s *system) known(t types.Type) bool {
	return !s.apply(t).Has(func(u types.Type) bool {
		if u.K != types.TypeVar {
			return false
		}
		tv := s.byVar[u.Param()]
		if tv == nil || tv.fixed || len(tv.lits) > 0 {
			return false
		}
		for _, b := range append(tv.lower[:len(tv.lower):len(tv.lower)], tv.upper...) {
			if s.proper(b) {
				return false
			}
		}
		return true
	})
}

// fixFuncInputs fixes the variables in the parameter types of variable v's
// function-typed upper bounds, which a lambda passed for v needs: R of
// resumeImpl's (Throwable, R, CoroutineContext) -> Unit.
func (s *system) fixFuncInputs(v types.Type) {
	tv := s.byVar[v.Param()]
	if tv == nil {
		return
	}
	for _, u := range tv.upper {
		ps, _, ok := funcParts(s.apply(u).NonNull())
		if !ok {
			continue
		}
		for _, p := range ps {
			if s.known(p) {
				s.fixVarsIn(p)
			}
		}
	}
}

// upperHint returns a known upper bound of variable v, which a lambda's
// body can use as its expected type: Long in val x: Long = run { 1 }.
func (s *system) upperHint(v types.Type) types.Type {
	if tv := s.byVar[v.Param()]; tv != nil {
		for _, u := range tv.upper {
			if u = s.apply(u); !u.HasVars() {
				return u
			}
		}
	}
	return noWant
}

// suspendBoundHint returns the suspend function type of a lambda passed
// for v, a variable or an intersection, whose function types, its
// components or the upper bounds of the variable and of the variables it
// is bounded by, one of them suspend, are all of one
// shape, the same but for suspend: as K2's postponed argument's input
// types, the lambda is suspend if any of them is. id { it } of
// takeSuspend(x: T, y: K) for <T : suspend (Int) -> Unit, K : T>,
// where (Int) -> Unit is expected, is a suspend (Int) -> Unit
// (postponedArgumentsAnalysis/suspendFunctionsAfter.kt).
func (s *system) suspendBoundHint(v types.Type) (types.Type, bool) {
	var fts []types.Type
	seen := map[*tvar]bool{}
	var walk func(t types.Type)
	add := func(u types.Type) {
		switch u = s.apply(u); {
		case s.unfixedVar(u) != nil:
			walk(u)
		case u.IsIntersection() && !u.N:
			for _, b := range u.Param().Bounds {
				if b = s.apply(b); !b.HasVars() && b.Flex().IsFunc() {
					fts = append(fts, b.Flex())
				}
			}
		case !u.HasVars() && u.Flex().IsFunc():
			fts = append(fts, u.Flex())
		}
	}
	walk = func(t types.Type) {
		tv := s.unfixedVar(t)
		if tv == nil || seen[tv] {
			return
		}
		seen[tv] = true
		for _, u := range tv.upper {
			add(u)
		}
	}
	add(v)
	i := slices.IndexFunc(fts, isSuspendFunc)
	if i < 0 || len(fts) < 2 {
		return noWant, false
	}
	sus := fts[i]
	for _, ft := range fts {
		if ft == sus {
			continue
		}
		if ft.N || ft.IsSuspendFunc() || ft.E != sus.E || ft.Contexts() > 0 || sus.Contexts() > 0 || ft.A.Len() != sus.A.Len() {
			return noWant, false
		}
		for j := range ft.A.Len() {
			if a, b := ft.A.Get(j), sus.A.Get(j); a.V != b.V || a.T != b.T {
				return noWant, false
			}
		}
	}
	return sus, true
}

// suspendOverBound reports whether val, the suspend function type tv's
// upper constraints fix it to, is the function type b, tv's declared
// bound, but suspend, where each of tv's arguments is a lambda that
// isn't an anonymous function, or a call of one (see suspendLambdaArg).
func (s *system) suspendOverBound(tv *tvar, val, b types.Type) bool {
	if len(tv.args) == 0 || !val.IsSuspendFunc() || val.N || !b.IsFunc() || b.IsSuspendFunc() || b.N {
		return false
	}
	return !slices.ContainsFunc(tv.args, func(a syntax.Expr) bool { return !suspendLambdaArg(a) }) && sameFuncShape(val, b)
}

// suspendLambdaArg reports whether a is a lambda that isn't an
// anonymous function, or a call whose arguments are all such lambdas,
// as id { it }: one whose type a suspend function type above its
// variable makes suspend (see suspendBoundHint).
func suspendLambdaArg(a syntax.Expr) bool {
	if l, ok := a.(*syntax.Lambda); ok {
		return !l.Anon && l.Ref == nil
	}
	x, ok := a.(*syntax.Call)
	if !ok || len(x.Args) == 0 || x.Invoke || x.Literal || x.CL {
		return false
	}
	for _, a := range x.Args {
		if l, ok := a.(*syntax.Lambda); !ok || l.Anon || l.Ref != nil {
			return false
		}
	}
	return true
}

// sameFuncShape reports whether function types f and g, not nullable,
// are the same but for suspend.
func sameFuncShape(f, g types.Type) bool {
	if !f.IsFunc() || !g.IsFunc() || f.N || g.N || f.E != g.E || f.Contexts() != g.Contexts() || f.A.Len() != g.A.Len() {
		return false
	}
	for j := range f.A.Len() {
		if x, y := f.A.Get(j), g.A.Get(j); x.V != y.V || x.T != y.T {
			return false
		}
	}
	return true
}

// suspendLambdaLowers returns the suspend function type K2 fixes tv to
// where its lower bounds are only the types of lambdas that it makes
// suspend, as it analyzes them before it fixes tv, by a suspend
// function type above them of the shape of tv's declared bound, which
// isn't suspend: T of takeSimpleFunction(id { it }, { x -> x }) for <T
// : (Int) -> Unit, K : T>, where a suspend (Int) -> Unit is expected, is
// that type, out of its bound (postponedArgumentsAnalysis/suspendFunctionsAfter.kt).
// kc's lambdas, whose variables it fixes first, give tv their bounds'
// intersection or the bound alone.
func (s *system) suspendLambdaLowers(tv *tvar, lowers, uppers []types.Type) (types.Type, bool) {
	if len(lowers) == 0 || len(tv.lits) > 0 || len(tv.args) == 0 || slices.ContainsFunc(tv.args, func(a syntax.Expr) bool { return !suspendLambdaArg(a) }) {
		return noWant, false
	}
	i := slices.IndexFunc(uppers, func(u types.Type) bool { return u.IsSuspendFunc() && !u.N && !u.HasVars() })
	if i < 0 {
		return noWant, false
	}
	sus := uppers[i]
	if !slices.ContainsFunc(tv.v.Bounds, func(b types.Type) bool {
		b = s.apply(b)
		return !b.HasVars() && !b.IsSuspendFunc() && sameFuncShape(sus, b)
	}) {
		return noWant, false
	}
	for _, l := range lowers {
		ts := []types.Type{l}
		if l.IsIntersection() && !l.N {
			ts = l.Param().Bounds
		}
		for _, t := range ts {
			if !sameFuncShape(sus, t) {
				return noWant, false
			}
		}
	}
	return sus, true
}

// unitBound reports whether v is an unfixed variable, not nullable, that
// a declared bound makes a Unit: as in Kotlin, a lambda returning it is
// coerced to Unit, as build { c -> s } for fun <BK : Unit> build(t:
// (Controller<BK>) -> BK).
func (s *system) unitBound(v types.Type) bool {
	tv := s.unfixedVar(v)
	if tv == nil || v.N {
		return false
	}
	return slices.ContainsFunc(tv.v.Bounds, func(b types.Type) bool { b = s.apply(b); return b.K == types.Unit && !b.N })
}

// dropTailLowers drops the lower bounds of lambda's result variable tv
// that the last expression of its body gave (tailLow), where an upper
// bound Unit, from the type expected of tv's call, makes the lambda one
// coerced to Unit, and the expression's variable's declared bounds a
// Unit can't be within. As K2 adds the last expression's type as a
// constraint of a lambda coerced to Unit only if it is compatible, the
// expression is then a statement, and its variable not inferred: T of
// materializeNumber<T : Number>() in run { run { materializeNumber() } }
// where a Unit is expected, which is that of the outer lambda coerced
// to Unit.
func (s *system) dropTailLowers(tv *tvar) {
	if len(tv.tailLow) == 0 || !slices.ContainsFunc(tv.upper, func(u types.Type) bool { u = s.apply(u); return u.K == types.Unit && !u.N }) {
		return
	}
	for _, l := range tv.tailLow {
		w := s.unfixedVar(l)
		if w == nil || w == tv || !s.boundExcludes(l, types.UnitType) {
			continue
		}
		tv.lower = slices.DeleteFunc(tv.lower, func(t types.Type) bool { return s.unfixedVar(t) == w })
		// With the Unit that the bound through tv gave it, which the
		// bounds exclude.
		w.upper = slices.DeleteFunc(w.upper, func(t types.Type) bool {
			return s.unfixedVar(t) == tv || s.apply(t) == types.UnitType
		})
	}
	tv.tailLow = nil
}

// boundExcludes reports whether t is an unfixed variable whose declared
// bounds u can't be within.
func (s *system) boundExcludes(t, u types.Type) bool {
	tv := s.unfixedVar(t)
	if tv == nil {
		return false
	}
	for _, b := range tv.v.Bounds {
		if b = s.apply(b); !b.HasVars() && !s.c.subtype(u, b) {
			return true
		}
	}
	return false
}

// withinBounds reports whether the proper lower constraints of each
// unfixed variable are within its declared bounds that are proper.
func (s *system) withinBounds() bool {
	for _, tv := range s.vars {
		if tv.fixed {
			continue
		}
		for _, l := range tv.lower {
			if l = s.apply(l); l.HasVars() || l.K == types.Invalid {
				continue
			}
			for _, b := range tv.v.Bounds {
				if b = s.apply(b); !b.HasVars() && !s.c.subtype(l, b) {
					return false
				}
			}
		}
	}
	return true
}

// captured reports whether a is a variable inferred as a projection's
// capture, which K2 doesn't allow as a reified type argument.
func (s *system) captured(a types.Arg) bool {
	if a.T.K != types.TypeVar {
		return false
	}
	if tv := s.byVar[a.T.Param()]; tv != nil && tv.selfStarArg {
		// The capture of an argument's star projection of a self type,
		// which kc approximates: B of a Box<*> for Box<B : Parent<B>>
		// (starProjectionOfRecursiveTypeParameterAsReifiedTypeArgument.kt).
		return true
	}
	v := s.vals[a.T.Param()]
	return v.V == types.Out || v.V == types.In // a star is a variable's own
}

// selfBounded reports whether class c's i-th type parameter occurs in
// its own bounds, as E of Enum<E : Enum<E>>.
func selfBounded(c *types.ClassSym, i int) bool {
	if i >= len(c.TypeParams) {
		return false
	}
	p := c.TypeParams[i]
	return slices.ContainsFunc(p.Bounds, func(b types.Type) bool {
		return b.Has(func(u types.Type) bool { return u.IsParam() && u.Param() == p })
	})
}

// platformBound returns the bound of variable tv (see javaBound) if a
// constraint ties it to another variable and it has no proper one: K2
// infers it as the bound, which the other variable then takes, as E of
// a SAM constructor's Comp<T, E extends Throwable> passed for run's E in
// run(Comp { 1 }). Without constraints, or with only declared bounds,
// it can't be inferred, as J.make() of <V extends CharSequence> isn't.
func (s *system) platformBound(tv *tvar) (types.Type, bool) {
	b, ok := s.javaBound(tv)
	if !ok {
		return types.InvalidType, false
	}
	other := func(t types.Type) bool {
		return t.Has(func(u types.Type) bool { return u.K == types.TypeVar && u.Param() != tv.v })
	}
	if slices.ContainsFunc(tv.lower, other) || slices.ContainsFunc(tv.upper, func(u types.Type) bool {
		return !slices.Contains(tv.declUp, u) && !slices.Contains(tv.boundUp, u) && other(u)
	}) {
		return b, true
	}
	return types.InvalidType, false
}

// javaBound returns the bound of variable tv, for a type parameter of a
// Java declaration, if it has one, a platform class type without
// variables other than Object.
func (s *system) javaBound(tv *tvar) (types.Type, bool) {
	if len(tv.v.Bounds) != 1 {
		return types.InvalidType, false
	}
	b := s.apply(tv.v.Bounds[0])
	if !b.P || b.HasVars() || b.K != types.Class || b.Flex().NonNull().K == types.Any {
		return types.InvalidType, false
	}
	return b, true
}

// captureFits reports whether the capture of an in projection of class
// parameter p, whose upper bound is p's bound, is within the declared
// bounds of variable tv.
func (s *system) captureFits(tv *tvar, p *types.TypeParamSym) bool {
	cb := p.Bound()
	if cb.HasParams() {
		return true
	}
	for _, b := range tv.v.Bounds {
		if b = s.apply(b); !b.HasVars() && !s.c.subtype(cb, b) {
			return false
		}
	}
	return true
}

// selfDependent reports whether bound t of variable tv mentions tv and
// another variable of system s, B : Builder<B, S>.
func (s *system) selfDependent(t types.Type, tv *tvar) bool {
	if !t.HasVars() {
		return false
	}
	self := t.Has(func(u types.Type) bool { return u.K == types.TypeVar && u.Param() == tv.v })
	return self && t.Has(func(u types.Type) bool { return u.K == types.TypeVar && u.Param() != tv.v && s.byVar[u.Param()] != nil })
}

// stubArgs returns sup, a proper type of l's class, with the arguments
// that differ from l's, whose variables K2's common supertype takes as
// stub types equal to any type, out-projected to their common supertype:
// Inv<SubInv<Int>> and Inv<Inv<K>> give Inv<out Inv<Int>>, Inv<Number>
// and Inv<out K> give Inv<out Number>.
func (s *system) stubArgs(sup, l types.Type) types.Type {
	if sup.A == nil || l.A == nil || sup.A.Len() != l.A.Len() {
		return sup
	}
	args := slices.Clone(sup.A.List)
	changed := false
	for i, a := range l.A.List {
		va := args[i]
		if !a.T.HasVars() || a.V == types.Star || va.V == types.Star {
			continue
		}
		if va.V == types.In {
			continue
		}
		if a.V == types.In {
			if va.V != types.Inv || !s.equalModStubs(va.T, a.T) {
				continue
			}
			// in K of a stub K and Number: K2's out Number.
			args[i] = types.Arg{V: types.Out, T: va.T}
			changed = true
			continue
		}
		if a.V == va.V && s.equalModStubs(va.T, a.T) {
			continue
		}
		inner, ok := s.stubCST(va.T, a.T)
		if !ok {
			continue
		}
		args[i] = types.Arg{V: types.Out, T: inner}
		changed = true
	}
	if !changed {
		return sup
	}
	t := types.GenericType(sup.C, args)
	t.N, t.P = sup.N, sup.P
	return t
}

// equalModStubs reports whether proper type p equals t, whose unfixed
// variables equal any type.
func (s *system) equalModStubs(p, t types.Type) bool {
	if s.unfixedVar(t) != nil && t.K == types.TypeVar {
		return true
	}
	if p.K != t.K || p.N != t.N || p.C != t.C {
		return false
	}
	if p.A == nil || t.A == nil {
		return p == t
	}
	if p.A.Len() != t.A.Len() {
		return false
	}
	for i, a := range t.A.List {
		b := p.A.List[i]
		if a.V != b.V || !s.equalModStubs(b.T, a.T) {
			return false
		}
	}
	return true
}

// stubCST is the common supertype of proper type p and t, whose unfixed
// variables are stubs: p if t is a variable, else p's supertype of t's
// class, with its arguments as stubArgs gives them.
func (s *system) stubCST(p, t types.Type) (types.Type, bool) {
	if t.K == types.TypeVar && s.unfixedVar(t) != nil {
		if t.N {
			return p.Nullable(), true
		}
		return p, true
	}
	if t.K != types.Class || t.C == nil || p.K != types.Class {
		return types.Type{}, false
	}
	sup, ok := s.c.asSuper(p.NonNull(), t.C)
	if !ok {
		return types.Type{}, false
	}
	sup = s.stubArgs(sup, t)
	if p.N || t.N {
		sup = sup.Nullable()
	}
	return sup, true
}

// uninformed reports whether the system has a variable that nothing but
// its declared bounds constrain, and nothing that is resolved once the
// system is complete could: T of emptyList() passed to an overloaded call
// before a candidate is chosen.
func (s *system) uninformed() bool {
	if len(s.lambdas) > 0 || len(s.csrAtoms) > 0 || len(s.clAtoms) > 0 {
		return false
	}
	return slices.ContainsFunc(s.vars, func(tv *tvar) bool {
		return !tv.fixed && len(tv.lower) == 0 && len(tv.lits) == 0 && !tv.star && !tv.synth && !tv.selectUp && !tv.throwUp &&
			!slices.ContainsFunc(tv.upper, func(u types.Type) bool { return !slices.Contains(tv.declUp, u) })
	})
}

// finishUninformedPartials completes on their own the systems of
// partials, the generic calls passed to an overloaded call that failed,
// if one of them is uninformed, and reports whether it did: their
// variables are not inferred, and the type of the argument is an error.
func (c *Checker) finishUninformedPartials(partials []*system) bool {
	if !slices.ContainsFunc(partials, (*system).uninformed) {
		return false
	}
	for _, s := range partials {
		s.finish()
	}
	return true
}

// finishImproperPartials completes on their own the systems of
// partials, the generic calls passed to ambiguous call x, if one of them
// has a variable that only other variables constrain, and reports
// whether the type ts gives such an argument then has an error in it,
// of a variable that isn't inferred. It leaves them as they are, and
// reports false, if one of them has lambdas not checked yet, literals or
// simple names that the call's candidate would resolve.
func (c *Checker) finishImproperPartials(x *syntax.Call, ts []types.Type, partials []*system) bool {
	if !slices.ContainsFunc(partials, (*system).improper) ||
		slices.ContainsFunc(partials, func(s *system) bool { return len(s.lambdas) > 0 || len(s.csrAtoms) > 0 || len(s.clAtoms) > 0 }) {
		return false
	}
	for _, s := range partials {
		s.finish()
	}
	for i, a := range x.Args {
		if !isCallArg(a) {
			continue
		}
		t := ts[i]
		for _, s := range partials {
			t = s.apply(t)
		}
		if t.HasVars() || t.Has(func(u types.Type) bool { return u.K == types.Invalid }) {
			return true
		}
	}
	return false
}

// improper reports whether the system has a variable that no proper
// type constrains but its declared bounds, only other variables: T of
// of({ LambdaCollection() }), whose lambda's call's variable is T's
// alone.
func (s *system) improper() bool {
	return slices.ContainsFunc(s.vars, func(tv *tvar) bool {
		return !tv.fixed && len(tv.lits) == 0 && !tv.star && !tv.synth && !tv.selectUp && !tv.throwUp &&
			!slices.ContainsFunc(tv.lower, s.proper) &&
			!slices.ContainsFunc(tv.upper, func(u types.Type) bool { return !slices.Contains(tv.declUp, u) && s.proper(u) })
	})
}

// uninferredResultLambdas returns the lambdas passed for tv, a variable
// whose one lower bound is a lambda's function type, if that type's
// result has a variable of s that wasn't inferred: the lambda of id {
// emptyList() }, whose E is the result's.
func (s *system) uninferredResultLambdas(tv *tvar) []*syntax.Lambda {
	if len(tv.lower) != 1 || !tv.lower[0].IsFunc() {
		return nil
	}
	ret := tv.lower[0].A.Get(tv.lower[0].A.Len() - 1).T
	if !ret.Has(func(u types.Type) bool {
		if isUninferred(u) {
			return true
		}
		if u.K != types.TypeVar {
			return false
		}
		o := s.byVar[u.Param()]
		return o != nil && o != tv && o.uninferred
	}) {
		return nil
	}
	var ls []*syntax.Lambda
	for _, a := range tv.args {
		if l, ok := a.(*syntax.Lambda); ok && l.Ref == nil {
			ls = append(ls, l)
		}
	}
	return ls
}

// errorLambdaArg reports whether tv, to be fixed to val, a function type
// whose result is of the error type, is the type of a parameter that a
// lambda or an anonymous function with that result is passed for
// directly, or that such a call's variable is passed for, id(id {
// undefined() }), and nothing but its declared bounds, the error type
// or an outer call's variables bound it from above: K2 can't infer it
// then. Where an expected type bounds it, the lambda is that type's
// mismatch.
func (s *system) errorLambdaArg(tv *tvar, val types.Type) bool {
	if !val.IsFunc() || val.A.Get(val.A.Len()-1).T.K != types.Invalid {
		return false
	}
	return s.errorLambdaVar(tv, map[*tvar]bool{})
}

func (s *system) errorLambdaVar(tv *tvar, seen map[*tvar]bool) bool {
	if seen[tv] {
		return false
	}
	seen[tv] = true
	invalid := func(t types.Type) bool { return t.K == types.Invalid }
	if slices.ContainsFunc(tv.upper, func(u types.Type) bool {
		u = s.apply(u)
		return !slices.Contains(tv.declUp, u) && !u.HasVars() && !u.Has(invalid)
	}) {
		return false
	}
	if slices.ContainsFunc(tv.args, func(a syntax.Expr) bool { l, ok := a.(*syntax.Lambda); return ok && l.Ref == nil }) {
		return true
	}
	for _, l := range tv.lower {
		if o := s.unfixedVar(l); o != nil && o != tv && s.errorLambdaVar(o, seen) {
			return true
		}
	}
	return false
}
