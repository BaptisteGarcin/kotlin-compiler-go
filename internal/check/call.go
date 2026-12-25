package check

import (
	"fmt"
	"maps"
	"math/bits"
	"slices"
	"strconv"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// callee is a function a call may resolve to. recv maps the type
// parameters of the class declaring it to the receiver's type arguments;
// tparams are the parameters the call infers or takes explicitly: the
// function's own, and the class's for a constructor.
type callee struct {
	f       *types.FunSym
	recv    types.Subst
	tparams []*types.TypeParamSym
	ext     types.Type // an extension function's receiver's type
	// dispatch is the object that is the dispatch receiver of an
	// extension declared in it, called where the object is in scope.
	dispatch *types.ClassSym
	// dispatchRecv is set on a member extension of an implicit
	// receiver's class, a lambda's: that receiver is its dispatch
	// receiver, as in with(builder) { x eq 1 }.
	dispatchRecv *implicitRecv
	amap         []int        // the parameter each argument is passed to; nil: the one at its position
	ctx          []contextArg // the context arguments, if the function has context parameters
	// names are the call's argument names, with amap: a named argument
	// of a vararg parameter is its array.
	names []string
	// given are the arguments of some of tparams that the call is given,
	// as by explicit type arguments, but not written: a secondary
	// constructor's super(...) call's, the superclass's, are the
	// supertype's (see superCtorCands).
	given types.Subst
}

// param returns the parameter argument i is passed to.
// varResult reports whether the parameter of argument i is a function
// type whose result is one of the call's type parameters: R of run's
// block: () -> R.
func (cl *callee) varResult(i int) bool {
	p := cl.param(i)
	if p == nil {
		return false
	}
	_, r, ok := funcParts(p.Type)
	return ok && r.IsParam() && slices.Contains(cl.tparams, r.Param())
}

// exactSAMResult reports whether the parameter of argument i, of a
// Kotlin function, is a Java SAM interface type whose method's result is
// a type argument that is one of the function's own type parameters: P
// of fun <P> tp(p: Producer<P>), for Java's Producer<T> with T produce().
// Its lambda's or reference's result is P, as in K2, not a flexible P!.
func (cl *callee) exactSAMResult(i int) bool {
	p := cl.param(i)
	if p == nil || cl.f.Owner != nil && isJavaClass(cl.f.Owner) {
		return false
	}
	t := p.Type
	if t.K != types.Class || t.P || t.A == nil || !JavaSAM(t.C) {
		return false
	}
	m := t.C.SAM(findSAM)
	if m == nil || !m.Ret.IsParam() {
		return false
	}
	j := slices.Index(t.C.TypeParams, m.Ret.Param())
	if j < 0 || j >= t.A.Len() {
		return false
	}
	a := t.A.Get(j)
	return a.V == types.Inv && a.T.IsParam() && !a.T.P && slices.Contains(cl.tparams, a.T.Param())
}

func (cl *callee) param(i int) *types.VarSym {
	if cl.amap == nil {
		return cl.f.Params[i]
	}
	return cl.f.Params[cl.amap[i]]
}

// argType returns the type argument i is checked against: the type of the
// parameter it is passed to, or for a vararg parameter, the elements' type,
// unless the argument is spread, *xs, or named, xs = arrayOf(1): both pass
// an array.
func (cl *callee) argType(i int, args []syntax.Expr) types.Type {
	p := cl.param(i)
	if p.Vararg && !isSpread(args[i]) && (i >= len(cl.names) || cl.names[i] == "") {
		return types.VarargElem(p.Type)
	}
	return p.Type
}

// ownParamArg reports whether argument i of call x is passed for a
// parameter whose declared type is one of the callee's own type
// parameters. As in kotlinc, a lambda isn't converted to the fun interface
// that gives it, as for C.g<Runnable> { } with Java's static <R> void g(R
// r), or listOf<Runnable>({ }), though it is to one a receiver's type or a
// typealias gives: c.f { } with C<K>'s void f(K k) for a C<Runnable>, or
// RBox { } for typealias RBox = Box<Runnable>. A class's type parameter
// that a typealias gives its own, as TA<K> = Box<K> does, is the alias's.
// A call that infers the type parameter, passed itself for a parameter of
// a fun interface type, does convert it to that: consumeTicker(select({
// num -> num.dec() }, null)), but not consumeTicker(id(select(...))).
func (c *Checker) ownParamArg(cl *callee, x *syntax.Call, i int) bool {
	t := cl.argType(i, x.Args)
	if t.K != types.TypeParam || !slices.Contains(cl.tparams, t.Param()) {
		return false
	}
	if c.samArg == x && len(x.TypeArgs) == 0 {
		return false
	}
	a := c.aliasCtors[x]
	if a == nil || x.Ctor == nil {
		return true
	}
	j := slices.Index(x.Ctor.TypeParams, t.Param())
	if j < 0 || a.Type.K != types.Class || a.Type.C != x.Ctor || j >= a.Type.A.Len() {
		return false
	}
	at := a.Type.A.Get(j).T
	return at.K == types.TypeParam && slices.Contains(a.TypeParams, at.Param())
}

// postponedSpread reports whether call x, with EagerLambdaAnalysis, spreads
// a call of generic functions that only take lambdas for a vararg of their
// type parameter, which K2 leaves postponed, for a vararg of a function type
// in each of candidates cands: every one then takes it, and none is more
// specific than another, as for spread(*arrayOf({ "" })) of spread(vararg
// blocks: () -> Unit) and spread(vararg blocks: () -> String).
func (c *Checker) postponedSpread(x *syntax.Call, cands []callee) bool {
	if len(cands) < 2 || !c.eagerLambdaAnalysis() {
		return false
	}
	for i, a := range x.Args {
		sp, ok := a.(*syntax.Spread)
		if !ok {
			continue
		}
		inner, ok := sp.X.(*syntax.Call)
		if !ok || len(inner.Args) == 0 || len(inner.TypeArgs) > 0 || inner.Names != nil {
			continue
		}
		id, ok := inner.Fun.(*syntax.Ident)
		if !ok || slices.ContainsFunc(inner.Args, func(e syntax.Expr) bool { l, ok := e.(*syntax.Lambda); return !ok || l.Ref != nil }) {
			continue
		}
		fs, _ := c.scope.findFuns(id.Name)
		if len(fs) == 0 {
			fs = c.topFuns(id.Name)
		}
		if len(fs) == 0 && c.u.ext.kotlin {
			fs = c.kotlinFuns(id.Name, false)
		}
		if f := arrayFuns[id.Name]; len(fs) == 0 && f != nil {
			fs = []*types.FunSym{f} // arrayOf, built in
		}
		if len(fs) == 0 || slices.ContainsFunc(fs, func(f *types.FunSym) bool {
			return len(f.Params) != 1 || !f.Params[0].Vararg || !types.VarargElem(f.Params[0].Type).IsParam() || !slices.Contains(f.TypeParams, types.VarargElem(f.Params[0].Type).Param())
		}) {
			continue
		}
		takes := 0
		for _, cl := range cands {
			amap, ok := mapArgs(cl.f, x)
			if !ok || cl.f.Hidden {
				continue
			}
			if q := mappedParam(cl.f, amap, i); !q.Vararg || !types.VarargElem(q.Type).Flex().IsFunc() {
				return false
			}
			takes++
		}
		return takes > 1
	}
	return false
}

// mappedParam returns the parameter of f that argument i takes, by the map
// mapArgs returned, nil where each argument takes the parameter in its
// place.
func mappedParam(f *types.FunSym, amap []int, i int) *types.VarSym {
	if amap == nil {
		return f.Params[i]
	}
	return f.Params[amap[i]]
}

// isCallArg reports whether argument x is a call, spread or not.
func isCallArg(x syntax.Expr) bool {
	switch y := x.(type) {
	case *syntax.Spread:
		x = y.X
	case *syntax.NotNull:
		// As K2's checkNotNull call: id(emptyList()!!) for a List<Int>.
		x = y.X
	case *syntax.Binary:
		// An arithmetic operator's call of an operator function: see
		// opSink.
		switch y.Op {
		case syntax.PLUS, syntax.MINUS, syntax.STAR, syntax.SLASH, syntax.PERCENT:
			return true
		}
	}
	_, ok := x.(*syntax.Call)
	return ok
}

func isSpread(x syntax.Expr) bool {
	_, ok := x.(*syntax.Spread)
	return ok
}

// usesVararg reports whether the callee has a vararg parameter.
func (cl *callee) usesVararg() bool {
	for _, p := range cl.f.Params {
		if p.Vararg {
			return true
		}
	}
	return false
}

// omitted returns how many parameters a call with nargs arguments leaves
// to their default values.
func (cl *callee) omitted(nargs int) int {
	if cl.amap == nil {
		return 0
	}
	used := map[int]bool{}
	for _, j := range cl.amap {
		used[j] = true
	}
	n := 0
	for j, p := range cl.f.Params {
		if !used[j] && !p.Vararg {
			n++
		}
	}
	return n
}

// samArgs returns the number of a call's lambdas, callable references
// among them, that the callee takes by SAM conversion: to a parameter of a type that
// isn't a function type or a type parameter.
func (cl *callee) samArgs(args []syntax.Expr) int {
	n := 0
	for i, a := range args {
		if _, ok := a.(*syntax.Lambda); ok {
			if t := cl.argType(i, args).Flex(); !t.IsFunc() && !t.IsParam() && t.K != types.Invalid {
				n++
			}
		}
	}
	return n
}

// fewestSAM returns the candidates among cs that take the fewest of a
// call's lambdas by SAM conversion, if that leaves out any: as in Kotlin,
// when none is the most specific, those that need no SAM conversion are
// tried alone. ktor's ConcurrentMap.computeIfAbsent(key, block: () ->
// Value) is called rather than Java's Map.computeIfAbsent(K, Function).
func fewestSAM[C any](cs []C, args []syntax.Expr, cl func(C) *callee) ([]C, bool) {
	least := -1
	for _, c := range cs {
		if n := cl(c).samArgs(args); least < 0 || n < least {
			least = n
		}
	}
	var out []C
	for _, c := range cs {
		if cl(c).samArgs(args) == least {
			out = append(out, c)
		}
	}
	return out, len(out) < len(cs)
}

// hidingExts returns the extensions name of a receiver of type rt
// annotated @kotlin.internal.HidesMembers that may take call x, which
// come before its members.
func (c *Checker) hidingExts(name string, rt types.Type, x *syntax.Call) []callee {
	var out []callee
	for _, cl := range c.extCalleesFor(name, rt, x) {
		if hidesMembers(cl.f) && c.mayTake(cl.f, x) {
			out = append(out, cl)
		}
	}
	return out
}

// hidesMembers reports whether top-level function f of the program is
// annotated @kotlin.internal.HidesMembers. As in K2, the annotation on a
// member extension or a local function hides nothing.
func hidesMembers(f *types.FunSym) bool {
	d, ok := f.Decl.(*syntax.FunDecl)
	return ok && f.Owner == nil && (d.Find("", "internal.HidesMembers") != nil || d.Find("", "HidesMembers") != nil)
}

// notLowPriority leaves out the candidates marked
// @LowPriorityInOverloadResolution when any other fits, before the most
// specific is chosen, as Kotlin does: foo(1) calls foo(Any) over a
// low-priority foo(Int).
func notLowPriority[C any](cs []C, cl func(C) *callee) []C {
	if !slices.ContainsFunc(cs, func(c C) bool { return cl(c).f.LowPriority }) ||
		!slices.ContainsFunc(cs, func(c C) bool { return !cl(c).f.LowPriority }) {
		return cs
	}
	return slices.DeleteFunc(slices.Clone(cs), func(c C) bool { return cl(c).f.LowPriority })
}

// preferred picks among n equally specific candidates, as Kotlin does:
// one that takes its arguments without varargs, then one that leaves
// fewer parameters to their defaults. It returns -1 if none is preferred.
func preferred(n int, args []syntax.Expr, cand func(i int) *callee) int {
	if n == 1 {
		return 0
	}
	nargs := len(args)
	best := -1
	for _, prefer := range []func(a, b *callee) bool{
		func(a, b *callee) bool { return !a.f.LowPriority && b.f.LowPriority },
		func(a, b *callee) bool { return !a.usesVararg() && b.usesVararg() },
		func(a, b *callee) bool { return a.omitted(nargs) < b.omitted(nargs) },
	} {
		for i := range n {
			wins := true
			for j := range n {
				if j != i && !prefer(cand(i), cand(j)) {
					wins = false
					break
				}
			}
			if wins {
				return i
			}
		}
	}
	return best
}

// mapArgs matches a call's arguments to f's parameters: in order, a vararg
// parameter taking all remaining ones, and a trailing lambda taking the
// last parameter. Parameters without an argument must have default values
// (or be the vararg). It returns nil for a one-to-one match, and false if
// the arguments don't fit.
func mapArgs(f *types.FunSym, x *syntax.Call) ([]int, bool) {
	if x.Names == nil && x.RefArgs != nil {
		if names := refNames(f, x.RefArgs); names != nil {
			named := *x
			named.Names = names
			return mapNamed(f, &named)
		}
	}
	if x.Names != nil {
		return mapNamed(f, x)
	}
	ps := f.Params[:positional(f)]
	n := len(x.Args)
	simple := n == len(ps) && f.ViewOf == nil
	for _, p := range ps {
		simple = simple && !p.Vararg
	}
	for _, a := range x.Args {
		simple = simple && !isSpread(a)
	}
	if simple {
		return nil, true
	}
	amap := make([]int, n)
	limit, positional := len(ps), n
	if x.Trailing() && n > 0 && len(ps) > 0 {
		if ps[len(ps)-1].Vararg {
			// A trailing lambda isn't a vararg's argument
			// (VARARG_OUTSIDE_PARENTHESES, see arityError).
			return nil, false
		}
		amap[n-1] = len(ps) - 1
		limit, positional = len(ps)-1, n-1
	}
	pi := 0
	for i := range positional {
		// A parameter of a type that couldn't be resolved takes any
		// argument, as K2's error type does.
		if pi >= limit || isSpread(x.Args[i]) && !ps[pi].Vararg {
			return nil, false
		}
		amap[i] = pi
		if !ps[pi].Vararg {
			pi++
		}
	}
	used := make([]bool, len(ps))
	for _, j := range amap {
		used[j] = true
	}
	for j, p := range ps {
		if !used[j] && !p.Vararg && !p.Default {
			return nil, false
		}
	}
	return amap, true
}

// refNames names the arguments of a callable reference's call to f, of
// types ts, as Kotlin adapts a reference: those after a vararg's take
// it too while they are of its type, and after that each goes to the
// parameter at its own position if that has a default value. So
// fun f(a: Int, vararg b: String, c: Int = 0) is an (Int, String, Int)
// -> Unit, f(p0, p1, c = p2), and (Int, Array<String>, Int) -> Unit,
// f(p0, *p1, c = p2). It returns nil if none is named.
func refNames(f *types.FunSym, ts []types.Type) []string {
	var names []string
	after, vararg := false, false
	var elem types.Type
	for i, t := range ts {
		if vararg && t != elem {
			after = true
		}
		if i >= len(f.Params) {
			continue
		}
		p := f.Params[i]
		if after && p.Default {
			if names == nil {
				names = make([]string, len(ts))
			}
			names[i] = p.Name
		}
		if p.Vararg {
			elem, vararg = t, true
		}
	}
	return names
}

// mapNamed is mapArgs for a call with named arguments: positional ones
// first, then named ones, which go to the parameters with their names. As
// in Kotlin, positional arguments can follow named ones that are in
// their own positions: f(a = 1, 2).
func mapNamed(f *types.FunSym, x *syntax.Call) ([]int, bool) {
	ps := f.Params
	npos := positional(f) // a view's context parameters take named ones only
	amap := make([]int, len(x.Args))
	used := make([]bool, len(ps))
	pi, named := 0, false
	for i := range x.Args {
		name := x.Name(i)
		switch {
		case x.Trailing() && i == len(x.Args)-1:
			if npos == 0 || used[npos-1] || ps[npos-1].Vararg {
				return nil, false
			}
			amap[i] = npos - 1
		case name == "":
			if named || pi >= npos {
				return nil, false // a positional argument after a named one
			}
			amap[i] = pi
			if !ps[pi].Vararg {
				pi++
			}
		default:
			j := paramIndex(ps, name)
			if j < 0 || used[j] {
				return nil, false
			}
			if j == pi && j < npos && !named {
				pi++ // in its own position, a vararg's spread array among them
			} else {
				named = true
			}
			amap[i] = j
		}
		if ps[amap[i]].Type.K == types.Invalid || isSpread(x.Args[i]) && !ps[amap[i]].Vararg {
			return nil, false
		}
		used[amap[i]] = true
	}
	for j, p := range ps {
		if !used[j] && !p.Vararg && !p.Default {
			return nil, false
		}
	}
	return amap, true
}

// javaNamed reports whether f is a Java function without stable
// parameter names, whose calls take no named arguments
// (NAMED_ARGUMENTS_NOT_ALLOWED), or a class's member delegated to one, as
// K2 sees through the delegation to the Java method.
func javaNamed(f *types.FunSym) bool {
	for {
		d, ok := f.Decl.(*syntax.Delegated)
		if !ok || d.Target == nil {
			break
		}
		f = d.Target
	}
	o := f.Owner
	return o != nil && o.External && o.KotlinName == "" && !f.KotlinNames
}

// javaNamedParams returns Java function f with its parameters named as
// K2 names them: by a Java source's names, else p0, p1 and so on, as of
// a class file.
func javaNamedParams(f *types.FunSym) *types.FunSym {
	g := *f
	g.Params = make([]*types.VarSym, len(f.Params))
	for i, p := range f.Params {
		q := *p
		q.Name = fmt.Sprintf("p%d", i)
		if i < len(f.JavaNames) && f.JavaNames[i] != "" {
			q.Name = f.JavaNames[i]
		}
		g.Params[i] = &q
	}
	return &g
}

// javaNamedNotAllowed reports each named argument of call x of a Java
// function, NAMED_ARGUMENTS_NOT_ALLOWED, where K2 does: at the argument.
func (c *Checker) javaNamedNotAllowed(x *syntax.Call) {
	for i, a := range x.Args {
		if x.Name(i) != "" {
			c.errorf(a.Pos(), "NAMED_ARGUMENTS_NOT_ALLOWED", "named arguments are not allowed for non-Kotlin functions")
		}
	}
}

func paramIndex(ps []*types.VarSym, name string) int {
	if name == noName {
		// A parameter recovery left without a name, fun f(a: Int, , c:
		// Char), has none to K2: `<no name provided>` = x names nothing
		// (mappingWithEmptyParameter.kt).
		return -1
	}
	for j, p := range ps {
		if p.Name == name {
			return j
		}
	}
	return -1
}

// namedArgError reports why a call with named arguments fits none of the
// candidates, if a name is the reason.
func (c *Checker) namedArgError(x *syntax.Call, cands []callee) bool {
	if len(cands) == 1 && cands[0].f.Name == "invoke" && cands[0].f.Owner != nil && cands[0].f.Owner.Func {
		// f.invoke(a = 1) of a value of a function type, as f(a = 1).
		var names []string
		if m, ok := x.Fun.(*syntax.Member); ok {
			names = funTypeNames(m.X)
		}
		c.funTypeNamedArgs(x, names, len(cands[0].f.Params))
		return true
	}
	var visible []callee
	for _, cl := range cands {
		if !cl.f.Hidden {
			visible = append(visible, cl)
		}
	}
	if len(visible) > 1 && !slices.ContainsFunc(visible, func(cl callee) bool { return !javaNamed(cl.f) }) {
		// Java overloads, which a named argument makes all inapplicable:
		// as K2, NONE_APPLICABLE, and the NAMED_ARGUMENTS_NOT_ALLOWED
		// every one of them has.
		c.errorf(calleePos(x), "NONE_APPLICABLE", "none of the %d candidates for '%s' is applicable: named arguments are not allowed for non-Kotlin functions", len(visible), visible[0].f.Name)
		c.javaNamedNotAllowed(x)
		return true
	}
	for _, cl := range cands {
		if javaNamed(cl.f) {
			// As K2, at each named argument; of one method, K2 still
			// maps them by the names it knows, a Java source's or p0,
			// p1 of a class file: a name of no parameter is
			// NAMED_PARAMETER_NOT_FOUND, and the parameters left
			// without a value NO_VALUE_FOR_PARAMETER
			// (namedArguments/disallowForJavaMethods.kt).
			c.javaNamedNotAllowed(x)
			if len(visible) == 1 && !slices.ContainsFunc(x.Args, isSpread) {
				f := javaNamedParams(visible[0].f)
				m := mapFIR(f, x)
				c.argMapErrors(x, f.Name, m)
				for _, p := range m.missing {
					c.errorf(calleePos(x), "NO_VALUE_FOR_PARAMETER", "no value passed for parameter '%s'", p.Name)
				}
			}
			return true
		}
	}
	seen := map[string]bool{}
	for i := range x.Args {
		name := x.Name(i)
		if name == "" {
			continue
		}
		if seen[name] {
			c.errorf(x.Args[i].Pos(), "ARGUMENT_PASSED_TWICE", "an argument is already passed for this parameter: %s", name)
			return true
		}
		seen[name] = true
		found := false
		for _, cl := range cands {
			found = found || paramIndex(cl.f.Params, name) >= 0
		}
		if !found {
			if c.ambiguousParamName(x, cands, name) {
				c.errorf(x.Args[i].Pos(), "NAME_FOR_AMBIGUOUS_PARAMETER", "named argument is prohibited for parameter with an ambiguous name")
				return true
			}
			c.errorf(x.Args[i].Pos(), "NAMED_PARAMETER_NOT_FOUND", "cannot find a parameter with this name: %s", name)
			c.namedNoValue(x, cands)
			return true
		}
	}
	// A positional argument can follow named ones in their own positions.
	inPlace := func(i int) bool {
		for _, cl := range cands {
			if paramIndex(cl.f.Params, x.Name(i)) == i {
				return true
			}
		}
		return false
	}
	for i := range x.Args {
		if x.Name(i) != "" && !inPlace(i) {
			for j := i + 1; j < len(x.Args); j++ {
				if x.Name(j) == "" && !(x.Trailing() && j == len(x.Args)-1) {
					c.errorf(x.Args[j].Pos(), "MIXING_NAMED_AND_POSITIONAL_ARGUMENTS", "mixing named and positioned arguments is not allowed")
					c.namedNoValue(x, cands)
					return true
				}
			}
			break
		}
	}
	return false
}

// namedNoValue reports, after namedArgError's error, the parameters of
// call x's only candidate that get no value, as kotlinc maps what it
// can: the positional arguments until one follows a named argument out
// of its position, and the named arguments it finds.
func (c *Checker) namedNoValue(x *syntax.Call, cands []callee) {
	var f *types.FunSym
	for _, cl := range cands {
		if cl.f.Hidden {
			continue
		}
		if f != nil {
			return
		}
		f = cl.f
	}
	if f == nil || len(x.Args) > 0 && syntax.IsInvalid(x.Args[len(x.Args)-1]) {
		return // f(a = 1, /), cut short by a syntax error: as arityError
	}
	ps := f.Params
	used := make([]bool, len(ps))
	pi, named := 0, false
	for i := range x.Args {
		name := x.Name(i)
		switch {
		case x.Trailing() && i == len(x.Args)-1:
			if len(ps) > 0 && !ps[len(ps)-1].Vararg {
				used[len(ps)-1] = true
			}
		case name == "":
			if named || pi >= len(ps) {
				continue // MIXING_NAMED_AND_POSITIONAL_ARGUMENTS
			}
			used[pi] = true
			if !ps[pi].Vararg {
				pi++
			}
		default:
			j := paramIndex(ps, name)
			if j < 0 {
				continue // NAMED_PARAMETER_NOT_FOUND
			}
			if j == pi && !named {
				pi++
			} else {
				named = true
			}
			used[j] = true
		}
	}
	for j, p := range ps {
		if !used[j] && !p.Vararg && !p.Default {
			c.errorf(calleePos(x), "NO_VALUE_FOR_PARAMETER", "no value passed for parameter '%s'", p.Name)
		}
	}
}

func methodCallees(fs []*types.FunSym, recv func(*types.FunSym) types.Subst) []callee {
	out := make([]callee, len(fs))
	for i, f := range fs {
		out[i] = callee{f: f, tparams: f.TypeParams}
		if recv != nil {
			out[i].recv = recv(f)
		}
	}
	return out
}

// candidate is a callee prepared for one call: its parameter types with
// type parameters replaced by fresh variables of its own system.
type candidate struct {
	callee
	sub    types.Subst
	params []types.Type
	sys    *system
	// explicit is set when the call's explicit type arguments are
	// substituted into the candidate's parameters (see tvar.typeArgUp).
	explicit bool
	sams     map[int]*types.FunSym // the arguments converted to fun interfaces: see samValue
	susps    map[int]bool          // the arguments converted to suspend function types: see suspendConverted
	// stubCons are the constraints that constrain recorded in builders'
	// runs for this candidate, in a builder's lambda: applicable takes
	// them back, and the chosen candidate's are recorded again.
	stubCons map[*stubRun][][2]types.Type
	// pre is sys before constrain added the arguments' constraints, kept
	// where an argument is a smart-cast variable of a type parameter's
	// type: see declaredCastArgs.
	pre *system
	// isolate is set on the candidate a call is checked against when it
	// is the only one, or none applies (see argSub), and failedArgs are
	// then the arguments whose constraints don't hold.
	isolate    bool
	failedArgs map[int]bool
	// noCtx is set when no implicit value fits a generic context
	// parameter once the arguments' constraints are in the system: K2's
	// NO_CONTEXT_ARGUMENT, of CheckContextArguments after CheckArguments.
	noCtx bool
	// cl are the types and systems of the collection literals passed for
	// parameters whose types are not variables, by argument, as checked
	// for this candidate (see clCandidates), and clFailed is set when one
	// of them resolves to nothing or is wrong. base is sys before
	// constrain, and longLits constrain's, for checking the candidate
	// again with a literal checked again (see clRecheck).
	cl       map[int]clArgRes
	clFailed bool
	base     *system
	longLits bool
}

// args checks call arguments against the parameter types of cl (nil: no
// expectation, after an error).
func (c *Checker) args(x *syntax.Call, cl *callee) []types.Type {
	ts := make([]types.Type, len(x.Args))
	indep := c.indepArgs && cl == nil
	c.indepArgs = false
	plain := cl != nil && c.plainArgs(x)
	was := c.argLambdaNarrows(x)
	if len(was) > 0 {
		defer c.endUnstable(x, was)
	}
	var assigned []*types.VarSym
	defer func() { c.unmarkArgAssigned(assigned) }()
	var after []narrow
	var afterAssigns []nestedAssign
	argScope := c.scope
	flush := func() {
		if len(after) > 0 && c.scope == argScope {
			c.scope.narrows = append(c.scope.narrows, after...)
		}
		for _, a := range afterAssigns {
			c.nestedAssigns[a.v] = append(c.nestedAssigns[a.v], a.ts...)
		}
		after, afterAssigns = nil, nil
	}
	for i := range x.Args {
		if _, ok := x.Args[i].(*syntax.Lambda); ok {
			// The lambdas before it, which K2 analyzes before it too, and
			// whose vars' smart casts are unstable in it, as they may run
			// in either order: p of run2({ p = null }, { p.length }).
			flush()
			if len(was) > 0 {
				for _, a := range x.Args[:i] {
					if _, ok := a.(*syntax.Lambda); ok {
						c.resetUnstable(c.watchedVars(innerLambdas(a)...), was)
					}
				}
			}
		}
		if i > 0 && len(was) > 0 {
			c.resetUnstable(c.argLambdaVars(x.Args[i-1]), was)
		}
		if i > 0 {
			c.argReturnNarrows(x.Args[i-1]) // y of f(checkList(y), y.size)
			c.markArgAssigned(x.Args[i-1], &assigned)
		}
		want := noWant
		var f *types.FunSym
		if cl != nil {
			want, f = cl.argType(i, x.Args), cl.f
		}
		saved := c.argWant
		if plain {
			c.argWant = x.Args[i]
		}
		var holds []narrow
		if _, ok := x.Args[i].(*syntax.Lambda); ok && cl != nil {
			holds = c.holdsInNarrows(x, cl.f, cl.amap, cl.paramIndex(i))
		}
		if holds != nil {
			c.push()
			c.scope.narrows = append(c.scope.narrows, holds...)
		}
		if p, ok := c.csrArgWants[x.Args[i]]; ok && cl == nil {
			want = p // see csrPlainCandidates
			delete(c.csrArgWants, x.Args[i])
		}
		savedArg := c.elaArg
		c.elaArg = x.Args[i]
		sc, n := c.scope, len(c.scope.narrows)
		var lens map[*types.VarSym]int
		if l, ok := x.Args[i].(*syntax.Lambda); ok && i < len(x.Args)-1 {
			lens = map[*types.VarSym]int{}
			for _, v := range c.watchedVars(l.Body) {
				lens[v] = len(c.nestedAssigns[v])
			}
		}
		if l, ok := notNullLambda(x.Args[i]); ok && indep {
			// Nothing infers its parameters without types: as in K2,
			// their members are unresolved, y > 0 of l { y -> } for an
			// unresolved l, or of l { y -> }!! (kt10843.kt).
			savedL := c.unresolvedLambda
			c.unresolvedLambda = l
			ts[i] = c.value(x.Args[i], noWant)
			c.unresolvedLambda = savedL
		} else {
			ts[i] = c.argValue(&x.Args[i], want, f)
		}
		c.elaArg = savedArg
		if holds != nil {
			c.pop()
		}
		if _, ok := x.Args[i].(*syntax.Lambda); ok && i < len(x.Args)-1 && c.scope == sc && len(sc.narrows) > n {
			// What a lambda argument's assignments leave of the smart
			// casts holds after the call, which K2 analyzes the lambda at
			// the end of, not for the arguments after it: x of
			// foo(x.length, { x = "" }, x.length) is still a String.
			after = append(after, sc.narrows[n:]...)
			sc.narrows = sc.narrows[:n:n]
		}
		for v, k := range lens {
			// And its assignments, which varStable sees, only after it.
			if as := c.nestedAssigns[v]; len(as) > k {
				afterAssigns = append(afterAssigns, nestedAssign{v, slices.Clone(as[k:])})
				c.nestedAssigns[v] = as[:k:k]
			}
		}
		c.argWant = saved
	}
	flush()
	return ts
}

// unresolvedArgs checks the arguments of call x, whose callee is
// unresolved, as K2 resolves them: each on its own, without an expected
// type, so that a lambda's parameter without a type and a reference to a
// generic function report that nothing infers them, and a reference's
// name is resolved: undefined({ x -> }, ::listOf, ::nonexistent).
func (c *Checker) unresolvedArgs(x *syntax.Call) {
	c.indepArgs = true
	c.args(x, nil)
}

// nestedAssign is the types a lambda argument assigns to var v, which
// args holds back until the arguments after it are checked.
type nestedAssign struct {
	v  *types.VarSym
	ts []types.Type
}

// plainArgs reports whether call x's arguments are constrained by their
// parameters' types as arguments (see tvar.argUp): not those of a call
// with explicit type arguments or of an indexing operator.
func (c *Checker) plainArgs(x *syntax.Call) bool {
	return len(x.TypeArgs) == 0 && !c.indexCalls[x]
}

// innerLambdas returns the bodies of the lambdas in x, but those nested
// in them.
func innerLambdas(x syntax.Expr) []any {
	var out []any
	syntax.Inspect(x, func(n any) bool {
		if l, ok := n.(*syntax.Lambda); ok {
			out = append(out, l.Body)
			return false
		}
		return true
	})
	return out
}

// captured returns the type final that a generic parameter param was
// inferred as, with the projections of arg in the positions where param
// has a variable as an invariant type argument: an Array<out X> argument
// for an Array<T> parameter is captured, so it is an Array<out X>.
func captured(arg, param, final types.Type) types.Type {
	a := arg.Flex().NonNull()
	if final.K != types.Class || final.A == nil || param.K != types.Class || param.A == nil || a.K != types.Class || a.C != final.C || a.A == nil ||
		a.A.Len() != final.A.Len() || param.A.Len() != final.A.Len() {
		return final
	}
	args := slices.Clone(final.A.List)
	changed := false
	for i, pa := range param.A.List {
		if pa.V == types.Inv && pa.T.K == types.TypeVar && a.A.List[i].V != types.Inv && args[i].V == types.Inv {
			args[i] = a.A.List[i]
			changed = true
		}
	}
	if !changed {
		return final
	}
	t := types.GenericType(final.C, args)
	if final.N {
		t = t.Nullable()
	}
	return t
}

// captureUse is how the arguments of a call use a variable that a
// projection may be captured by (see secondCapture): kinds has inv for
// a capture in an invariant position, cov for a type below the
// variable, and capt is the first capture's projection.
type captureUse struct {
	kinds uint8
	capt  types.Arg
}

// secondCapture reports whether arg, of a parameter of type param that
// is want once inferred, conflicts with a capture, as K2 finds it: a
// projected argument for a variable in an invariant position of param
// makes the variable equal to the capture, which no other capture and
// no type but Nothing can be equal to or a subtype of, whether of an
// earlier argument (capts) or of arg itself. T of cp(a: MutableList<T>,
// b: MutableList<T>) for two MutableList<out Number>s, even of the same
// value, T of foo(m: Map<T, T>) for a Map<*, *>, whose value's capture is
// below T, and T of one(a: MutableList<T>, b: List<T>) for a
// MutableList<out Number> and a List<Int>. It returns the type expected,
// with the captures as K2 writes them, and adds arg's uses to capts.
// Where arg's own captures conflict, as Map<*, *>'s for Map<T, T>, it
// returns the variable too, which K2 then can't infer.
func secondCapture(arg, param, want types.Type, capts map[*types.TypeParamSym]*captureUse) (string, *types.TypeParamSym, bool) {
	const inv, cov = 1, 2
	a := arg.Flex().NonNull()
	if param.K != types.Class || param.A == nil || a.K != types.Class || a.C != param.C || a.A == nil || a.A.Len() != param.A.Len() {
		return "", nil, false
	}
	type use struct {
		v    *types.TypeParamSym
		kind uint8
		aa   types.Arg
	}
	var uses []use
	for i, pa := range param.A.List {
		if pa.V != types.Inv || pa.T.K != types.TypeVar || pa.T.D {
			continue
		}
		aa := a.A.List[i]
		kind := uint8(inv)
		if i < len(param.C.TypeParams) {
			switch param.C.TypeParams[i].Var {
			case types.Out:
				if aa.V == types.In || aa.V == types.Inv && (aa.T.K == types.Nothing || aa.T.HasVars() || aa.T.HasParams()) {
					continue
				}
				kind = cov
			case types.In:
				continue
			}
		}
		if kind == inv && aa.V == types.Inv {
			continue
		}
		uses = append(uses, use{pa.T.Param(), kind, aa})
	}
	// The variables' uses before arg's, and arg's own.
	before := map[*types.TypeParamSym]uint8{}
	for _, u := range uses {
		if u.v != nil && capts[u.v] != nil {
			before[u.v] = capts[u.v].kinds
		}
	}
	own := map[*types.TypeParamSym]uint8{}
	second := false
	var self *types.TypeParamSym
	for _, u := range uses {
		if u.v == nil {
			continue
		}
		if prev := before[u.v] | own[u.v]; prev != 0 && (prev|u.kind)&inv != 0 {
			second = true
			if before[u.v] == 0 {
				self = u.v
			}
		}
		own[u.v] |= u.kind
		cu := capts[u.v]
		if cu == nil {
			cu = &captureUse{}
			capts[u.v] = cu
		}
		if u.kind == inv && cu.kinds&inv == 0 {
			cu.capt = u.aa
		}
		cu.kinds |= u.kind
	}
	if !second {
		return "", nil, false
	}
	// The type expected: a capture of arg's own where arg has one, else
	// the variable's.
	args := make([]string, a.A.Len())
	for i, aa := range a.A.List {
		args[i] = aa.String()
		pa := param.A.List[i]
		if pa.V != types.Inv || pa.T.K != types.TypeVar || pa.T.D {
			continue
		}
		if aa.V != types.Inv {
			args[i] = "CapturedType(" + aa.String() + ")"
		} else if cu := capts[pa.T.Param()]; cu != nil && cu.kinds&inv != 0 {
			args[i] = "CapturedType(" + cu.capt.String() + ")"
		}
	}
	w := a.C.DisplayName() + "<" + strings.Join(args, ", ") + ">"
	if want.N {
		w += "?"
	}
	return w, self, true
}

// capturable reports whether the projected type arguments of ext, the
// receiver of a call of generic extension f, can be captured, and returns
// ext as f's receiver class. f's type parameters that out and star
// projections are for appear in no parameter's type, which a capture
// couldn't take a value of (ResolvedCall<out D>.updateD(d: D)), and a star
// projection's has no bound that the class's type parameter doesn't have
// (Optional<*>.getOrNull() needs T : Any, but the capture of KClass<*> is
// an Any). Those that in projections are for are parameters' types only,
// which take a value of the projection's type, and not the result's.
// Array<out T>.copyOf(), KClass<out T>.cast(value) and, for a
// MutableMap<in K, in V>, set(key: K, value: V) can, and so can a
// parameter of type T whose argument, nothing(j) reports, is Nothing.
func (c *Checker) capturable(f *types.FunSym, ext types.Type, nothing func(param int) bool) (types.Type, bool) {
	r := f.Recv.NonNull()
	a := ext.Flex().NonNull()
	if r.K != types.Class || r.A == nil {
		return a, false
	}
	if a.K != types.Class || a.C != r.C {
		if sup, ok := c.asSuper(a, r.C); ok {
			a = sup // destination[k] = v for a destination: M, M : MutableMap<in K, in V>
		}
	}
	if a.K != types.Class || a.A == nil || a.A.Len() != r.A.Len() {
		return a, false
	}
	for i, ra := range r.A.List {
		pa := a.A.List[i]
		if pa.V == types.Inv || ra.T.K != types.TypeParam {
			continue
		}
		tp := ra.T.Param()
		if pa.V == types.Star && !c.starWithin(a.C, i, tp) {
			return a, false
		}
		is := func(u types.Type) bool { return u.K == types.TypeParam && u.Param() == tp }
		if pa.V == types.In && f.Ret.Has(is) {
			return a, false
		}
		for j, p := range f.Params {
			if pa.V == types.In && is(p.Type) || is(p.Type) && nothing(j) {
				continue
			}
			if p.Type.Has(is) {
				return a, false
			}
		}
	}
	return a, true
}

// starWithin reports whether the capture of a star projection for type
// parameter i of class cls is within the bounds of tp: each of tp's bounds
// is a supertype of one of the class parameter's.
func (c *Checker) starWithin(cls *types.ClassSym, i int, tp *types.TypeParamSym) bool {
	if i >= len(cls.TypeParams) {
		return len(tp.Bounds) == 0
	}
	cp := cls.TypeParams[i]
	own := cp.Bounds
	// A bound that mentions tp is the class parameter's with tp for it:
	// T : Comparable<T> of fun <T : Comparable<T>> A3<T>.foo3() for class
	// A3<T : Comparable<T>>.
	self := types.Subst{tp: {T: types.ParamType(cp)}}
	only := func(t types.Type) bool {
		return !t.Has(func(u types.Type) bool { return u.K == types.TypeParam && u.Param() != cp })
	}
	for _, b := range tp.Bounds {
		if b.HasParams() {
			if b = self.Apply(b); !only(b) {
				return false
			}
		}
		ok := false
		for _, ob := range own {
			if only(ob) && c.subtype(ob, b) {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func hasCall(args []syntax.Expr) bool {
	for _, a := range args {
		if _, ok := a.(*syntax.Call); ok {
			return true
		}
	}
	return false
}

func hasLambda(args []syntax.Expr) bool {
	for _, a := range args {
		if _, ok := a.(*syntax.Lambda); ok {
			return true
		}
	}
	return false
}

// underscoresPast reports the type arguments written _ from the n-th on,
// which no type parameter of the call's candidate infers: those of an
// unresolved call, or past the parameters of one given too many. K2
// leaves them without a type, an error it has no name for (OTHER_ERROR).
func (c *Checker) underscoresPast(args []*syntax.TypeArg, n int) {
	for _, a := range args[min(n, len(args)):] {
		if a.Underscore && !a.Padded {
			c.errorf(a.P, "OTHER_ERROR", "unknown error")
		}
	}
}

// unresolvedTypeArgs reports the type arguments of an unresolved call
// that K2 checks all the same: projections, ggetT<*>()
// (PROJECTION_ON_NON_CLASS_TYPE_ARGUMENT), and underscores (see
// underscoresPast).
func (c *Checker) unresolvedTypeArgs(args []*syntax.TypeArg) {
	c.typeArgProjections(args)
	c.underscoresPast(args, 0)
}

// typeArgProjections reports the projections among the type arguments
// args of a call or a property access.
func (c *Checker) typeArgProjections(args []*syntax.TypeArg) {
	for _, a := range args {
		if a.Variance != types.Inv {
			c.errorf(a.P, "PROJECTION_ON_NON_CLASS_TYPE_ARGUMENT", "projections are not allowed on type arguments of functions and properties")
		}
	}
}

// typeArgs resolves a call's explicit type arguments. Those written _,
// which the call infers, are left invalid: see resolve1.
func (c *Checker) typeArgs(x *syntax.Call) []types.Type {
	if x.TypeArgs == nil {
		return nil
	}
	if ts, ok := c.callTypeArgs[x]; ok && x == c.retypeArgs {
		return ts
	}
	ts := make([]types.Type, len(x.TypeArgs))
	for i, a := range x.TypeArgs {
		if a.Variance != types.Inv {
			c.errorf(a.P, "PROJECTION_ON_NON_CLASS_TYPE_ARGUMENT", "projections are not allowed on type arguments of functions and properties")
			ts[i] = types.InvalidType
			continue
		}
		if a.Underscore {
			if a.Type != nil {
				// As kotlinc, which takes no annotations on what it
				// infers: @A _.
				for _, an := range a.Type.Annotations {
					c.errorf(an.P, "UNSUPPORTED", "unsupported [annotations on an underscored type argument]")
				}
			}
			ts[i] = types.InvalidType
			continue
		}
		in := c.inTypeArgs
		c.inTypeArgs = true
		ts[i] = c.resolveType(a.Type)
		c.inTypeArgs = in
	}
	if c.callTypeArgs == nil {
		c.callTypeArgs = map[*syntax.Call][]types.Type{}
	}
	c.callTypeArgs[x] = ts
	if x.ContractTypes == nil {
		// What the contract's types name until inference sets them: a
		// lambda's holdsIn conditions are read before (see callTypeArgs).
		x.ContractTypes = ts
	}
	return ts
}

// sameRetClass reports whether the plain (not member) candidates cs all
// return the same class.
func sameRetClass(cs []callee) bool {
	for _, cl := range cs {
		if cl.recv != nil || cl.f.Ret.K != types.Class || cl.f.Ret.C != cs[0].f.Ret.C {
			return false
		}
	}
	return len(cs) > 0
}

// underscoreSub returns the substitution of type parameters tparams of a
// call, foo<Int, _>(), whose type arguments typeArgs, resolved as targs,
// include _: the others are theirs, and those _ are variables of sys,
// which the call infers. Bounds that mention both relate them, as they
// relate variables (see fresh): C : Component<P, *> gives P in
// child<_, MyComponent<X>>(), and C in child<MyProps<X>, _>(). A given
// one's violated bound adds nothing; typeArgBounds reports it. sys may be
// replaced.
func underscoreSub(sys *system, tparams []*types.TypeParamSym, recv types.Subst, typeArgs []*syntax.TypeArg, targs []types.Type, pos syntax.Pos) (types.Subst, *system) {
	base := make(types.Subst, len(recv)+len(targs))
	for p, a := range recv {
		base[p] = a
	}
	var inferred []*types.TypeParamSym
	for j, p := range tparams {
		if typeArgs[j].Underscore {
			inferred = append(inferred, p)
		} else {
			base[p] = types.Arg{T: targs[j]}
		}
	}
	sub := sys.fresh(inferred, base, pos)
	for j, p := range tparams {
		if typeArgs[j].Padded {
			sys.varOf(sub[p].T).warnBounds = true
		}
	}
	given := func(t types.Type) bool {
		return t.IsParam() && slices.Contains(tparams, t.Param()) && !slices.Contains(inferred, t.Param())
	}
	relate := func(a, b types.Type) {
		trial := sys.clone()
		trial.sub(a, b)
		if trial.ok {
			sys = trial
		}
	}
	for j, p := range tparams {
		for _, b := range p.Bounds {
			switch {
			case typeArgs[j].Underscore && b.Has(given):
				relate(sub[p].T, sub.Apply(b)) // U : T, T given
			case !typeArgs[j].Underscore && targs[j].K != types.Invalid && sub.Apply(b).HasVars():
				relate(targs[j], sub.Apply(b)) // C : Component<P, *>, P inferred
			}
		}
	}
	sub = relateUnderscores(sys, tparams, typeArgs, sub, pos)
	return sub, sys
}

// sameParamsWith reports whether candidates cls, given type arguments
// targs, take parameters of the same types: none is more specific, as
// K2 would choose among inapplicable ones, foo(x: Int) over foo(x: Long).
func (c *Checker) sameParamsWith(cls []callee, targs []types.Type) bool {
	var first []types.Type
	for i, cl := range cls {
		if len(cl.tparams) != len(targs) {
			return false
		}
		sub := make(types.Subst, len(cl.recv)+len(targs))
		for p, a := range cl.recv {
			sub[p] = a
		}
		for j, p := range cl.tparams {
			sub[p] = types.Arg{T: targs[j]}
		}
		var ps []types.Type
		for _, p := range cl.f.Params {
			ps = append(ps, sub.Apply(p.Type))
		}
		if i == 0 {
			first = ps
			continue
		}
		if len(ps) != len(first) {
			return false
		}
		for j := range ps {
			if !c.sameType(ps[j], first[j]) {
				return false
			}
		}
	}
	return true
}

// typeArgsFit reports whether the given type arguments of a call, targs,
// written as typeArgs, are within the bounds of callee cl's type
// parameters, as far as those don't depend on arguments it infers (_).
func (c *Checker) typeArgsFit(cl callee, typeArgs []*syntax.TypeArg, targs []types.Type) bool {
	sub := make(types.Subst, len(cl.recv)+len(targs))
	for p, a := range cl.recv {
		sub[p] = a
	}
	for j, p := range cl.tparams {
		if !typeArgs[j].Underscore {
			sub[p] = types.Arg{T: targs[j]}
		}
	}
	for j, p := range cl.tparams {
		t := targs[j]
		if typeArgs[j].Underscore || t.K == types.Invalid {
			continue
		}
		for _, b := range p.Bounds {
			if b = sub.Apply(b); !b.HasParams() && b.K != types.Invalid && !c.subtype(t, b) {
				return false
			}
		}
	}
	return true
}

// typeArgBounds checks the explicit type arguments targs of call x, of
// candidate cd, against their parameters' bounds, with the other type
// arguments as the call inferred them: T : Element<K> in
// Container<Alpha, BetaKey, _>(). Arguments _ were inferred within them.
// A plugin's code isn't checked (state.plugin).
func (c *Checker) typeArgBounds(x *syntax.Call, cd *candidate, targs []types.Type, s *system) {
	if c.state.plugin || c.aliasDeprecated[x] {
		// A typealias's constructor call whose expansion only drew a
		// warning: its class's type arguments are the expansion's.
		return
	}
	violated := false
	why := "its type arguments aren't within their bounds"
	// An extension's candidate, whose bounds K2 checks with its
	// receiver: a type argument out of them is the receiver's mismatch,
	// 1.buzz<String>() of a <T : Number> Int.buzz(). Not of a projected
	// one, whose capture K2's resolution takes, but its checker doesn't:
	// AbstractShapeBuilder<*, S> for B : AbstractShapeBuilder<B, S>.
	ext := x.Ctor == nil && cd.f.Recv.K != types.Invalid && cd.ext.K != types.Invalid
	for j, p := range cd.tparams {
		t := targs[j]
		if x.TypeArgs[j].Underscore || t.K == types.Invalid {
			continue
		}
		held := true
		for _, b := range p.Bounds {
			// A bound with a receiver's projection holds its capture,
			// which only a written type takes: X : C<T> for a B<out N>.
			if b = s.final(cd.sub.ApplyParam(b)); !b.HasVars() && b.K != types.Invalid && !c.subtype(t, b) {
				held = false
				if ext && !c.markedBoundOnly(p, t, b) && (t.A == nil || !slices.ContainsFunc(t.A.List, func(a types.Arg) bool { return a.V != types.Inv })) {
					if !c.hasErrorAt(x.Fun.Pos(), "candidate '") && !c.hasNamedErrorAt(x.Fun.Pos()) {
						c.errorf(x.Fun.Pos(), "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "candidate '%s' is inapplicable because of a receiver type mismatch. Actual receiver type is '%s'.", cd.f.Name, cd.ext)
					}
					return
				}
				if id, ok := x.Fun.(*syntax.Ident); ok && x.Ctor != nil && c.lookupAlias(id.Name) != nil {
					// TA<Alpha, String, _>() of a typealias TA's class.
					c.errorf(x.TypeArgs[j].P, "UPPER_BOUND_VIOLATED_IN_TYPEALIAS_EXPANSION", "type argument is not within its bounds in the expansion of typealias %s: type parameter '%s' must be subtype of '%s', but actual: '%s'", id.Name, p.Name, b, t)
				} else {
					c.errorf(x.TypeArgs[j].P, "UPPER_BOUND_VIOLATED", "type argument is not within its bounds: type parameter '%s' must be subtype of '%s', but actual: '%s'", p.Name, b, t)
				}
				violated = violated || x.Ctor != nil || !c.markedBoundOnly(p, t, b)
				if x.Ctor != nil && hasUnderscore(x.TypeArgs) {
					if c.placeholderViolated == nil {
						c.placeholderViolated = map[*syntax.Call]bool{}
					}
					c.placeholderViolated[x] = true
				}
			}
		}
		if held {
			c.warnBoundViolated(x.TypeArgs[j].P, p, t)
		}
	}
	if !violated && c.malformedTypeArg(x, targs) && len(x.Args) > 0 {
		// A type argument that is an error, Foo of a generic Foo, an
		// unresolved name or an enum entry, makes K2's candidate fail
		// on the first argument it checks: foo<Foo>("") is
		// inapplicable, foo<Foo>() isn't, and a lambda argument
		// mismatches, G<Unresolved> { it } (classObjectHeader.kt).
		violated, why = true, "a type argument is an error"
	}
	if violated && why == "a type argument is an error" && c.hasErrorAt(x.Fun.Pos(), "candidate '") {
		return // reported at the receiver
	}
	if violated && len(x.Args) > 0 {
		// K2 doesn't apply the candidate to the arguments either. Its
		// lambdas, and anonymous functions, are then each an
		// ARGUMENT_TYPE_MISMATCH instead, and its callable references
		// inapplicable candidates too: Comparator.comparing<String?,
		// Boolean?> { it != "" } in
		// comparingWithWrongNullabilityWithoutWrtHack.kt.
		lambdas := false
		for i, a := range x.Args {
			if l, ok := unchecked(a).(*syntax.Lambda); ok && l.Ref == nil {
				lambdas = true
				if p := c.errorTypeArgInput(x, cd, targs, i, l); p != nil {
					// A lambda whose parameter is of an erroneous type
					// argument's type parameter: K2 can't infer it,
					// k<Unresolved> { 1 } of a k(f: (X) -> Int).
					c.errorf(l.P, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", p.Name)
					c.errorf(l.P, "EXPECTED_PARAMETER_TYPE_MISMATCH", "parameter type mismatch: actual type is 'uninferred ??? (Unknown type for type parameter %s)', but 'uninferred %s' was expected", p.Name, p.Name)
					continue
				}
				c.errorf(l.P, "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: the candidate is inapplicable, as %s", why)
			}
		}
		if !lambdas {
			p := x.Fun.Pos()
			if m, ok := x.Fun.(*syntax.Member); ok {
				p = m.P
			}
			c.errorf(p, "INAPPLICABLE_CANDIDATE", "inapplicable candidate: %s", why)
			for _, a := range x.Args {
				if l, ok := unchecked(a).(*syntax.Lambda); ok && l.Ref != nil && !slices.ContainsFunc(c.errs, func(e *syntax.Error) bool { return e.Pos == l.P && e.Name == "INAPPLICABLE_CANDIDATE" }) {
					c.errorf(l.P, "INAPPLICABLE_CANDIDATE", "inapplicable candidate: %s, for a call whose type arguments aren't within their bounds", refString(l.Ref))
				}
			}
		}
		c.uninferredArgs(x)
	}
}

// placeholderBoundArgs reports call x inapplicable, as K2 does, if one
// of its arguments is a constructor call with a placeholder type
// argument whose type arguments aren't within their bounds:
// someFunc(TA<Alpha, BetaKey, _>()), whose bounds K2 checks in the
// system of someFunc's candidate, which fails, and whose type parameters
// that argument's type infers aren't (falseNegativeUpperBoundViolated_
// WithPlaceholderAndOuterFunction.kt).
func (c *Checker) placeholderBoundArgs(x *syntax.Call) {
	if len(c.placeholderViolated) == 0 {
		return
	}
	for i, a := range x.Args {
		if y, ok := a.(*syntax.Call); !ok || !c.placeholderViolated[y] {
			continue
		}
		p := calleePos(x)
		if c.hasNamedErrorAt(p) {
			return
		}
		c.errorf(p, "INAPPLICABLE_CANDIDATE", "inapplicable candidate: the type arguments of argument %d aren't within their bounds", i+1)
		if f := x.Sym; f != nil && len(x.TypeArgs) == 0 && x.Name(i) == "" && i < len(f.Params) {
			for _, tp := range f.TypeParams {
				if f.Params[i].Type.Has(func(t types.Type) bool { return t.K == types.TypeParam && t.Param() == tp }) {
					c.errorf(p, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", tp.Name)
				}
			}
		}
		return
	}
}

// uninferredArgs reports the type parameters of x's arguments that are
// generic calls of no arguments and no type arguments, Out() or
// listOf(): only x's candidate, which doesn't apply, would infer them,
// and K2 doesn't complete its system.
func (c *Checker) uninferredArgs(x *syntax.Call) {
	for _, a := range x.Args {
		y, ok := a.(*syntax.Call)
		if !ok || len(y.Args) > 0 || len(y.TypeArgs) > 0 || y.Invoke || y.Literal || y.CL || y.Dropped != nil {
			continue
		}
		var ps []*types.TypeParamSym
		switch {
		case y.Ctor != nil:
			ps = y.Ctor.TypeParams
		case y.Sym != nil:
			ps = y.Sym.TypeParams
		}
		for _, p := range ps {
			c.errorf(calleePos(y), "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", p.Name)
		}
	}
}

// wrongCountFallback returns the one candidate of byArity without type
// parameters, of a call x given type arguments that the candidates ok
// take, which K2 keeps as a candidate, one with the wrong number of type
// arguments: if none of ok applies, it calls it (see resolveWrongCount).
// Only for a call of a function without lambdas, not inferred with
// another call.
func wrongCountFallback(x *syntax.Call, byArity, ok []callee, sink *system) (callee, bool) {
	if len(ok) == 0 || len(ok) == len(byArity) || sink != nil || x.Ctor != nil || hasLambda(x.Args) {
		return callee{}, false
	}
	var fb []callee
	for _, cl := range byArity {
		if len(cl.tparams) == 0 && !cl.f.Hidden {
			fb = append(fb, cl)
		}
	}
	if len(fb) != 1 {
		return callee{}, false
	}
	return fb[0], true
}

// resolveWrongCount resolves call x, of the function name, to the
// candidates ok, which take its type arguments, and, if none of them
// applies to its arguments, to fb, which takes no type arguments, as K2
// does: all being inapplicable, the one without type parameters is the
// most specific. bar<Int>("") of fun <T> bar(x: T) and fun bar(a: Any)
// calls bar(Any), WRONG_NUMBER_OF_TYPE_ARGUMENTS, and so does a call
// whose @NoInfer parameter doesn't take the argument
// (annotationsForResolve/noInferAnnotation.kt).
func (c *Checker) resolveWrongCount(x *syntax.Call, name string, ok []callee, fb callee, want types.Type) types.Type {
	n := len(c.errs)
	saved := c.retypeArgs
	c.retypeArgs = x
	defer func() { c.retypeArgs = saved }()
	t := c.resolve1(x, ok, want, nil)
	if !c.argMismatchSince(n, x) {
		return t
	}
	c.errs = c.errs[:n]
	c.errorf(x.TypeArgs[0].P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "no type arguments expected for '%s'", name)
	targs := x.TypeArgs
	x.TypeArgs = nil
	t = c.resolve1(x, []callee{fb}, want, nil)
	x.TypeArgs = targs
	return t
}

// argMismatchSince reports whether the errors since the first n are of
// call x's candidates not taking its arguments: a mismatch at the call
// or one of its arguments, or none applicable.
func (c *Checker) argMismatchSince(n int, x *syntax.Call) bool {
	at := map[syntax.Pos]bool{x.P: true, calleePos(x): true}
	for _, a := range x.Args {
		at[a.Pos()], at[syntax.StartPos(a)] = true, true
	}
	for _, e := range c.errs[n:] {
		switch e.Name {
		case "ARGUMENT_TYPE_MISMATCH", "TYPE_MISMATCH", "NONE_APPLICABLE", "INAPPLICABLE_CANDIDATE":
			if at[e.Pos] {
				return true
			}
		}
	}
	return false
}

func countArgs(n int) string {
	switch n {
	case 0:
		return "no type arguments"
	case 1:
		return "one type argument"
	}
	return strconv.Itoa(n) + " type arguments"
}

// resolve picks the function a call resolves to among cands, infers its
// type arguments and checks the arguments. It returns the call's type.
//
// With a sink (the call is an argument of another call), a generic call
// is left incomplete: its variables move to the sink, and the type it
// returns may mention them.
func (c *Checker) resolve(x *syntax.Call, cands []callee, want types.Type, sink *system) types.Type {
	var refs map[int]string
	if !x.Operator && !x.Infix {
		refs = bareRefArgs(x)
	}
	var fit []callee // before resolve1, which reuses cands
	if len(refs) > 0 {
		for _, cl := range cands {
			if _, ok := mapArgs(cl.f, x); ok && !cl.f.Hidden {
				fit = append(fit, cl)
			}
		}
	}
	if c.postponedSpread(x, cands) {
		c.errorf(calleePos(x), "OVERLOAD_RESOLUTION_AMBIGUITY", "ambiguous call: %d candidates for '%s' take a spread array of lambdas", len(cands), cands[0].f.Name)
		c.args(x, nil)
		return types.InvalidType
	}
	keep := c.refPassedTwiceCands(x, refs, cands)
	if keep != nil {
		cands = keep
	}
	n := len(c.errs)
	t := c.resolve1(x, cands, want, sink)
	c.placeholderBoundArgs(x)
	if keep != nil {
		// The references passed twice are resolved all the same.
		c.unresolvedRefsOf(x)
	} else if len(refs) > 0 {
		c.unresolvedRefArgs(x, refs, fit, want, n)
	}
	if f := x.Sym; f != nil && c.u.ambiguous != nil {
		if c.u.ambiguous[f.Decl] || c.errorArgAmbiguous(x, cands) {
			c.errorf(calleePos(x), "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s", f.Name)
			x.Sym = nil
			return types.InvalidType
		}
	}
	switch f := x.Sym; {
	case f == nil:
	case f.Name != "<init>":
		if obj := c.companionInherits(x, f); obj != nil {
			// A protected member a companion inherits, as baz() of a
			// companion object : VeryBase(), which the subclasses of the
			// companion's class see as its own.
			d, _ := f.Decl.(*syntax.FunDecl)
			c.companionProtected(obj, f.Name, d == nil || d.Find("", "JvmStatic") != nil, x.Fun.Pos())
		} else if !c.funVisible(f) {
			c.invisibleFun(x.Fun.Pos(), f)
		} else if m, ok := x.Fun.(*syntax.Member); ok && f.PrivateToThis {
			c.checkPrivateToThis(m.X, f.Name, f.Owner, m.P)
		} else if !ok || f.Owner != nil && namesObject(m.X) == f.Owner {
			c.companionProtectedFun(f, x.Fun.Pos())
		}
	case f.Owner != nil && !f.Owner.External && ctorVisibility(f) == syntax.Private && !c.canSee(syntax.Private, f.Owner, ""):
		// A superclass's private constructor, which only the classes
		// nested in it may call: a sealed class's. construct leaves
		// the others out (see visibleCtors).
		c.errorf(x.P, "INVISIBLE_REFERENCE", "cannot access 'constructor': it is private in '%s'", f.Owner.DisplayName())
	}
	if f := x.Sym; f != nil && f.Ext {
		if lf, ok := f.Decl.(*syntax.LocalFun); ok {
			c.localExtCall(lf) // a local extension function's, x.g()
		}
	}
	return t
}

// bareRefArgs returns the names of call x's arguments that are callable
// references without a left side, ::f, by their indices.
func bareRefArgs(x *syntax.Call) map[int]string {
	var refs map[int]string
	for i, a := range x.Args {
		if l, ok := a.(*syntax.Lambda); ok && l.Ref != nil && l.Ref.X == nil && l.Ref.Type == nil {
			if refs == nil {
				refs = map[int]string{}
			}
			refs[i] = l.Ref.Name
		}
	}
	return refs
}

// namedUnresolvedRefs returns the indices of call x's named arguments
// among refs, references ::f, that name nothing.
func (c *Checker) namedUnresolvedRefs(x *syntax.Call, refs map[int]string) []int {
	var out []int
	for i, name := range refs {
		if x.Name(i) == "" {
			continue
		}
		l := x.Args[i].(*syntax.Lambda)
		unresolved := false
		c.quietly(func() {
			n := len(c.errs)
			c.lambda(l, noWant)
			unresolved = slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool {
				return e.Name == "UNRESOLVED_REFERENCE" && e.Msg == "unresolved reference: "+name
			})
		})
		if unresolved {
			out = append(out, i)
		}
	}
	slices.Sort(out)
	return out
}

// refPassedTwiceCands returns, of call x's candidates cands, those that
// don't take its named arguments that are references naming nothing,
// because their parameters have arguments already, if others take them:
// as K2, for which such a reference makes a candidate it is passed to
// worse than any other error does (kt53910.kt), of(1, 2, func = ::nope)
// of of(vararg Int, func) and of(Iterable<Int>, func) is the latter's
// errors. Else nil.
func (c *Checker) refPassedTwiceCands(x *syntax.Call, refs map[int]string, cands []callee) []callee {
	if len(refs) == 0 || x.Names == nil || len(cands) < 2 {
		return nil
	}
	named := false
	for i := range refs {
		named = named || x.Name(i) != ""
	}
	if !named {
		return nil
	}
	bad := c.namedUnresolvedRefs(x, refs)
	if len(bad) == 0 {
		return nil
	}
	var keep []callee
	for _, cl := range cands {
		if cl.f.Hidden {
			continue
		}
		m := mapFIR(cl.f, x)
		twice := true
		for _, i := range bad {
			twice = twice && m.param[i] < 0 && slices.Contains(m.errs, argErr{i, "ARGUMENT_PASSED_TWICE"})
		}
		if twice {
			keep = append(keep, cl)
		}
	}
	if len(keep) == 0 || len(keep) == len(cands) {
		return nil
	}
	return keep
}

// unresolvedRefArgs reports call x, of the candidates fit that take its
// arguments, whose arguments refs, references ::f, named nothing when
// it was resolved, since the error n: as K2, for which such an argument
// makes a candidate inapplicable and constrains nothing, it's
// NONE_APPLICABLE of several candidates, println(::unresolved), and of
// one, the type parameters only those arguments would constrain can't be
// inferred, setOf(::unresolved).
func (c *Checker) unresolvedRefArgs(x *syntax.Call, refs map[int]string, fit []callee, want types.Type, n int) {
	bad := map[int]bool{}
	for i, name := range refs {
		if slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool {
			return e.Name == "UNRESOLVED_REFERENCE" && e.Msg == "unresolved reference: "+name
		}) {
			bad[i] = true
		}
	}
	isVararg := func(cl callee) bool {
		return slices.ContainsFunc(cl.f.Params, func(v *types.VarSym) bool { return v.Vararg })
	}
	if slices.ContainsFunc(fit, func(cl callee) bool { return !isVararg(cl) }) {
		// The more specific: setOf(element) of setOf(vararg elements).
		fit = slices.DeleteFunc(slices.Clone(fit), isVararg)
	}
	if len(bad) > 0 && len(fit) > 1 {
		// As K2, a candidate whose parameter for such a reference is a
		// function type is better than one whose isn't, and those that
		// differ only in those parameters aren't reported:
		// n(::unresolved) of n(() -> Unit) and n((Int) -> Unit), and
		// p(::unresolved) of p(() -> Unit) and p(Int), are the
		// reference's error alone, m(1, ::unresolved) of m(Int, () ->
		// Unit) and m(String, () -> Unit) NONE_APPLICABLE.
		takesFunc := func(cl callee) bool {
			for i := range bad {
				if t := cl.argType(i, x.Args).Flex().NonNull(); !t.IsFunc() {
					return false
				}
			}
			return true
		}
		if funcs := slices.DeleteFunc(slices.Clone(fit), func(cl callee) bool { return !takesFunc(cl) }); len(funcs) > 0 {
			fit = funcs
			same := true
			for i := range x.Args {
				if !bad[i] && slices.ContainsFunc(fit[1:], func(cl callee) bool { return cl.argType(i, x.Args) != fit[0].argType(i, x.Args) }) {
					same = false
				}
			}
			if same {
				return
			}
		}
	}
	p := calleePos(x)
	allNamed := len(bad) > 0
	for i := range bad {
		allNamed = allNamed && x.Name(i) != ""
	}
	if allNamed {
		// As K2, which types a named argument that names nothing
		// as an error, whose call it doesn't report:
		// fo(1, func = ::nope) of fo(Int, ...) and fo(String, ...),
		// fo(true, func = ::nope) too.
		k := len(c.errs)
		c.errs = append(c.errs[:n], slices.DeleteFunc(slices.Clone(c.errs[n:]), func(e *syntax.Error) bool {
			return e.Name == "NONE_APPLICABLE" && (e.Pos == p || e.Pos == x.P)
		})...)
		if len(c.errs) < k || len(fit) > 1 {
			return
		}
	}
	switch {
	case len(bad) == 0:
	case len(fit) > 1:
		if !c.hasErrorAt(p, "none of the") && !c.hasErrorAt(x.P, "none of the") {
			c.errorf(p, "NONE_APPLICABLE", "none of the %d candidates for '%s' is applicable", len(fit), fit[0].f.Name)
		}
	case len(fit) == 1 && fit[0].given == nil && !c.hasErrorAt(p, "cannot infer type"):
		c.missingArgsUninferred(x, fit[0].f, fit[0].tparams, want.K != types.Invalid, bad)
	}
}

// checkTopVar reports a use of a property the code can't see: another
// file's private top-level property, or a class's private or protected
// property, which a lookup falls back to if nothing else has the name.
func (c *Checker) checkTopVar(v *types.VarSym, p syntax.Pos) {
	if (v.Kind == types.Global || v.Kind == types.Prop) && !c.propVisible(v) {
		if v.Kind == types.Global && c.contextsMissing(v) {
			// Inapplicable as well as invisible, it is the former, as in
			// K2: its NO_CONTEXT_ARGUMENT alone (see contextRead).
			return
		}
		c.invisibleProp(p, v)
	} else {
		c.companionProtectedProp(v, p)
	}
}

// passedTwiceCands reports whether a candidate of cands other than f
// takes the arguments of call x, but for a named argument of a parameter
// that a positional one is passed for, which K2's ARGUMENT_PASSED_TWICE
// makes inapplicable as a type mismatch does, not as the other errors of
// the arguments' mapping: f, the one candidate that takes them, isn't
// the call's only candidate then. Not where a callable reference is an
// argument, which, unresolved, makes the candidate it is passed to the
// worse in K2: overloadedFunction("a", "b", func = ::unresolved) is the
// other's ARGUMENT_PASSED_TWICE.
func (c *Checker) passedTwiceCands(x *syntax.Call, cands []callee, f *types.FunSym) bool {
	if slices.ContainsFunc(x.Args, func(a syntax.Expr) bool { l, ok := a.(*syntax.Lambda); return ok && l.Ref != nil }) {
		return false
	}
	return slices.ContainsFunc(cands, func(cl callee) bool {
		if cl.f.Hidden || cl.f == f || slices.ContainsFunc(x.Args, isSpread) {
			return false
		}
		m := mapFIR(c.ctxView(cl.f, x), x)
		return len(m.errs) > 0 && len(m.missing) == 0 && !slices.ContainsFunc(m.errs, func(e argErr) bool { return e.diag != "ARGUMENT_PASSED_TWICE" })
	})
}

// noneForTwice reports call x, whose one candidate that takes its
// arguments doesn't fit them, as K2 does where another candidate takes
// a named argument twice (see passedTwiceCands): the mismatches of its
// arguments, since the checker had n errors, are NONE_APPLICABLE, of
// overloadedFunction("a", "b", func = f) for a vararg args: Int and an
// args: Iterable<Int> in kt53910.kt.
func (c *Checker) noneForTwice(x *syntax.Call, n int) {
	at := map[syntax.Pos]bool{}
	for _, a := range x.Args {
		at[syntax.StartPos(a)] = true
	}
	errs, found := c.errs[:n], false
	for _, e := range c.errs[n:] {
		if at[e.Pos] && (e.Name == "ARGUMENT_TYPE_MISMATCH" || e.Name == "NULL_FOR_NONNULL_TYPE") {
			found = true
			continue
		}
		errs = append(errs, e)
	}
	if !found {
		return
	}
	c.errs = errs
	c.errorf(calleePos(x), "NONE_APPLICABLE", "none of the candidates is applicable: one takes an argument twice, the other doesn't fit them")
}

func (c *Checker) resolve1(x *syntax.Call, cands []callee, want types.Type, sink *system) types.Type {
	if x.Dropped != nil && !c.hasErrorAt(x.Dropped.Pos(), "unexpected trailing lambda") {
		c.errorf(x.Dropped.Pos(), "UNEXPECTED_TRAILING_LAMBDA_ON_A_NEW_LINE", "unexpected trailing lambda on a new line")
		// K2 still checks it, as an argument nothing is expected of.
		c.argValue(&x.Dropped, noWant, nil)
		c.untypedExcessParams(x.Dropped)
	}
	name := cands[0].f.Name
	byArity := cands[:0] // cands is the caller's own slice
	unsupported, why, feature := false, "", "inline-only call"
	var noCtx *types.FunSym
	for _, cl := range cands {
		if cl.f.Hidden {
			continue
		}
		cl.f = c.ctxView(cl.f, x)
		amap, ok := mapArgs(cl.f, x)
		if !ok {
			continue
		}
		if cl.ctx, ok = c.contextArgs(&cl, x); !ok {
			noCtx = cl.f
			continue
		}
		if cl.f.Unsupported {
			unsupported = true
			if why == "" {
				why = cl.f.Why
				if cl.f.Feature != "" {
					feature = cl.f.Feature
				}
			}
			continue
		}
		cl.amap, cl.names = amap, x.Names
		byArity = append(byArity, cl)
	}
	if amb := slices.DeleteFunc(slices.Clone(byArity), ambiguousGenericContext); len(amb) > 0 && len(amb) < len(byArity) {
		// As in K2, a context argument that two implicit values fit
		// for a parameter of the candidate's type parameters, context(t:
		// T) under context(s: String, i: Int), makes it inapplicable,
		// before its arguments are looked at: foo2(42) is then the other
		// foo2(String)'s, a type mismatch.
		byArity = append(byArity[:0], amb...)
	}
	if len(byArity) == 1 && x.Names != nil && c.passedTwiceCands(x, cands, byArity[0].f) {
		n := len(c.errs)
		defer c.noneForTwice(x, n)
	}
	if len(byArity) == 0 {
		noContext := func() (types.Type, bool) {
			c.noContextArg(x.P, noCtx)
			if len(noCtx.Contexts) == 1 {
				c.missingArgsUninferred(x, noCtx, noCtx.TypeParams, want.K != types.Invalid, nil)
			}
			if ensureFun(noCtx); noCtx.Resolved && !noCtx.Ret.HasParams() && !noCtx.Ret.HasVars() {
				// As K2, the call has its function's type all the same,
				// for the code around it: run { f() } is no less a T.
				c.args(x, nil)
				return noCtx.Ret, true
			}
			return types.InvalidType, false
		}
		switch {
		case noCtx != nil && noCtx.ViewOf != nil:
			// The arguments fit a view (see ctxView), but for the
			// contexts not passed by name.
			if t, ok := noContext(); ok {
				return t
			}
		case x.Names != nil && c.mappedArgErrors(x, name, cands):
			return soleResult(cands)
		case x.Names != nil && c.namedArgError(x, cands):
			c.args(x, nil)
			return soleResult(cands)
		case len(nonVarargSpreads(x, cands)) > 0:
			// As kotlinc: NON_VARARG_SPREAD at each *, and the call
			// resolved as if the arguments weren't spread.
			drop := nonVarargSpreads(x, cands)
			stars := make([]syntax.Pos, len(drop))
			for k, i := range drop {
				stars[k] = x.Args[i].Pos()
				c.errorf(stars[k], "NON_VARARG_SPREAD", "the spread operator (*foo) can only be applied in a vararg position")
				x.Args[i] = x.Args[i].(*syntax.Spread).X
			}
			t := c.resolve1(x, cands, want, sink)
			for k, i := range drop {
				// SPREAD_OF_NULLABLE too, of the *, and of a literal that
				// doesn't resolve, whose error type K2 takes as nullable.
				lit, _ := x.Args[i].(*syntax.Call)
				unresolvedLit := lit != nil && lit.CL && x.Args[i].Type().K == types.Invalid
				if at := x.Args[i].Type(); at.NonNull().IsArray() && types.MayBeNull(at) && !at.P || unresolvedLit {
					c.errorf(stars[k], "SPREAD_OF_NULLABLE", "the spread operator cannot be applied to a nullable array: %s", at)
				}
			}
			return t
		case spreadMisplaced(x, cands):
			c.errorf(x.P, "NON_VARARG_SPREAD", "the spread operator (*foo) can only be applied in a vararg position")
		case why != "":
			c.unsupported(x.P, feature, "%s", why)
		case noCtx != nil:
			if t, ok := noContext(); ok {
				return t
			}
		case unsupported && c.javaMissingClass(x, cands):
			if rt := c.javaMissingReturn(x, cands); rt.K != types.Invalid {
				// As K2, whose call has the type of the class it can't
				// find, on which members are unresolved.
				c.args(x, nil)
				return rt
			}
		case unsupported:
			c.unsupported(x.P, "unsupported types in signature", "'%s' uses types kc doesn't support", name)
		case !slices.ContainsFunc(cands, func(cl callee) bool { return !cl.f.Hidden }):
			// Only @Deprecated(level = HIDDEN) ones, as a Java method's.
			c.errorf(x.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", name)
		case x.Trailing() && x.TrailingNL && newLineLambdaExcess(x, cands):
			// As kotlinc, the call is resolved without the lambda, which
			// is reported.
			x.DropTrailing()
			return c.resolve1(x, cands, want, sink)
		default:
			c.arityError(x, name, cands, want)
			return soleResult(cands)
		}
		c.args(x, nil)
		return types.InvalidType
	}
	targs := c.typeArgs(x)
	// A generic call passed to one of several plain candidates, as
	// listOf() in this(name, listOf()), is inferred with the candidate it
	// fits: with the generic path, below.
	if targs == nil && !anyGeneric(byArity) && (len(byArity) == 1 || !hasLambda(x.Args) && !hasCall(x.Args) && !slices.ContainsFunc(x.Args, c.clBranchArg) && !slices.ContainsFunc(x.Args, lambdaBranch)) {
		return c.resolvePlain(x, byArity, want)
	}
	if targs != nil {
		var ok []callee
		for _, cl := range byArity {
			if len(cl.tparams) == len(targs) {
				ok = append(ok, cl)
			}
		}
		if fb, try := wrongCountFallback(x, byArity, ok, sink); try && x != c.retypeArgs {
			return c.resolveWrongCount(x, name, ok, fb, want)
		}
		if len(ok) == 0 && len(byArity) > 1 && !slices.ContainsFunc(byArity, func(cl callee) bool { return len(cl.tparams) > 0 }) {
			// As K2, none of the candidates, which take no type
			// arguments, takes them.
			c.errorf(x.P, "NONE_APPLICABLE", "none of the %d candidates for '%s' takes %s", len(byArity), name, countArgs(len(targs)))
			c.args(x, nil)
			return types.InvalidType
		}
		if n := len(byArity[0].tparams); len(ok) == 0 && len(byArity) == 1 && n > 0 && (len(targs) < n || !c.u.partial) &&
			!hasUnderscore(x.TypeArgs) && !slices.ContainsFunc(targs, func(t types.Type) bool { return t.K == types.Invalid }) {
			// As K2, the candidate is called with those of the type
			// arguments it has parameters for, in order, inferring the
			// others: HashMap<String>() can't infer its V. (FIR's type
			// of a call given too many has error type arguments.)
			cl := byArity[0]
			// A Java constructor's own type parameters take no type
			// arguments in a supertype's constructor call, which infers
			// them: A<CharSequence>("", x) of class A<E> and its <T
			// extends E> A(E, List<T>) gives E only. Elsewhere, as in K2,
			// the call is given too few.
			ctorOwn := x == c.superCtorCall && cl.f.Name == "<init>" && len(cl.f.TypeParams) > 0 && len(targs) == len(cl.tparams)-len(cl.f.TypeParams)
			if !ctorOwn {
				c.errorf(x.TypeArgs[0].P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s expected for '%s%s'", countArgs(len(cl.tparams)), name, types.TypeParamsString(cl.tparams))
			}
			n := len(cl.tparams)
			args := slices.Clone(x.TypeArgs[:min(n, len(x.TypeArgs))])
			targs = targs[:min(n, len(targs))]
			for len(args) < n {
				args = append(args, &syntax.TypeArg{P: x.TypeArgs[0].P, Underscore: true, Padded: !ctorOwn})
				targs = append(targs, types.InvalidType)
			}
			x.TypeArgs = args
			ok = byArity
		}
		if len(ok) == 0 {
			cl := byArity[0]
			c.errorf(x.TypeArgs[0].P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s expected for '%s%s'", countArgs(len(cl.tparams)), name, types.TypeParamsString(cl.tparams))
			c.underscoresPast(x.TypeArgs, len(cl.tparams))
			c.args(x, nil)
			if c.u.partial && sameRetClass(byArity) {
				// The candidates' type, with error type arguments, as
				// FIR has mutableMapOf<String, Unresolved, Int>().
				s := types.Subst{}
				for _, tp := range cl.tparams {
					s[tp] = types.Arg{T: types.InvalidType}
				}
				return s.Apply(cl.f.Ret)
			}
			return types.InvalidType
		}
		byArity = ok
		// A candidate whose given type arguments violate its bounds
		// doesn't apply: x.myUse<AutoCloseable, Int>() isn't the overload
		// of T2 : Closeable. If none fits, none applies, as in K2: f<Any>(1)
		// of a fun <T : Number> f and a fun <T : CharSequence> f.
		if len(byArity) > 1 {
			var fits []callee
			for _, cl := range byArity {
				if c.typeArgsFit(cl, x.TypeArgs, targs) {
					fits = append(fits, cl)
				}
			}
			if len(fits) == 0 && c.sameParamsWith(byArity, targs) {
				c.errorf(calleePos(x), "NONE_APPLICABLE", "none of the %d candidates for '%s' takes type arguments %s within its bounds", len(byArity), name, typesString(targs))
				c.args(x, nil)
				return types.InvalidType
			}
			if len(fits) > 0 {
				byArity = fits
			}
		}
	}

	cs := make([]*candidate, len(byArity))
	for i, cl := range byArity {
		cd := &candidate{callee: cl, sys: newSystem(c)}
		switch {
		case targs != nil && hasUnderscore(x.TypeArgs):
			cd.sub, cd.sys = underscoreSub(cd.sys, cl.tparams, cl.recv, x.TypeArgs, targs, x.P)
		case targs != nil:
			cd.explicit = true
			cd.sub = make(types.Subst, len(cl.recv)+len(targs))
			for p, a := range cl.recv {
				cd.sub[p] = a
			}
			for j, p := range cl.tparams {
				cd.sub[p] = types.Arg{T: targs[j]}
			}
		default:
			tps, base := cl.tparams, cl.recv
			if cl.given != nil {
				tps, base = nil, types.Subst{}
				for p, a := range cl.recv {
					base[p] = a
				}
				for p, a := range cl.given {
					base[p] = a
				}
				for _, p := range cl.tparams {
					if _, ok := cl.given[p]; !ok {
						tps = append(tps, p)
					}
				}
			}
			cd.sub = cd.sys.fresh(tps, base, x.P)
		}
		if c.aliasCtors[x] != nil || c.libAliasCtors[x] {
			// A typealias's constructor, HashSet(setOf(null)) for a
			// Set<String>: K2 keeps Foo? <: V of its Java parameters.
			for _, tv := range cd.sys.vars {
				tv.strictFlex = true
			}
		}
		cd.params = make([]types.Type, len(x.Args))
		for j := range x.Args {
			if cl.param(j).UnsafeVariance && !useSiteProjected(cl.recv, cl.argType(j, x.Args)) {
				cd.params[j] = cd.sub.Apply(cl.argType(j, x.Args))
			} else if cs := capturedSubst(cd.sub, cl.recv, cl.argType(j, x.Args), x.Args[j]); cs != nil {
				cd.params[j] = cs.ApplyIn(cl.argType(j, x.Args))
			} else {
				cd.params[j] = cd.sub.ApplyParam(cl.argType(j, x.Args))
			}
			// A T? or a Java T! that is Unit takes null: Unit?.
			cd.params[j] = c.unitResult(cl.argType(j, x.Args), cd.params[j])
			if targs != nil {
				cd.params[j] = strictJavaTypeArg(cl.argType(j, x.Args), cd.params[j], cl.tparams, cd.sub, cd.explicit)
				if x.Ctor == nil {
					cd.params[j] = markedJavaTypeArg(cl.argType(j, x.Args), cd.params[j], cl.tparams, cd.sub, cd.explicit)
				}
				if x.SAM && cd.explicit && x.Ctor == nil {
					cd.params[j] = flexSamTypeArgs(cl.f.Owner, cd.params[j], declaresParamTypes(x.Args[j]))
				}
				if cd.explicit && x.Ctor == nil && cl.f.Owner != nil && isJavaClass(cl.f.Owner) && !expectsType(x.Args[j]) {
					if p, ok := flexArg(cl.argType(j, x.Args), cl.tparams, cd.sub); ok {
						cd.params[j] = p
					}
				}
				cd.params[j] = c.nullableUnitResult(cl.argType(j, x.Args), cd.params[j], cd.sub)
				if l, ok := x.Args[j].(*syntax.Lambda); ok && leftBare(l) {
					cd.params[j] = bareUnitResult(cd.params[j])
				}
			}
		}
		cs[i] = cd
	}
	for j, a := range x.Args {
		// A lambda for each candidate's T, not a function type, may take
		// the receiver of the function type T is: id { s: Sample -> }.
		if _, ok := a.(*syntax.Lambda); ok && !slices.ContainsFunc(byArity, func(cl callee) bool { return !cl.argType(j, x.Args).IsParam() }) {
			c.markRecvParam(a)
		}
	}

	// Arguments are checked once. With a single candidate, a parameter
	// type without variables is the argument's expected type. Generic
	// calls passed as arguments are inferred together with this call.
	// Lambdas are checked last, once a candidate is chosen.
	single := len(cs) == 1
	plain := !single && !anyGeneric(byArity)
	ts := make([]types.Type, len(x.Args))
	var partials []*system
	var lambdas, atoms, clArgs, clBranches []int
	was := c.argLambdaNarrows(x)
	if len(was) > 0 {
		defer c.endUnstable(x, was)
	}
	savedArg := c.elaArg
	defer func() { c.elaArg = savedArg }()
	var assigned, lambdaVars []*types.VarSym
	for i, a := range x.Args {
		if i > 0 {
			// The vars that the lambdas of the arguments before it assign
			// lose their smart casts, though they are checked after it:
			// x of f(g { x = null }, x). Not yet those of a lambda that is
			// an argument, which K2 analyzes after the arguments: x of
			// foo(x.length, { x = "" }, x.length) is still a String.
			c.resetUnstable(c.argLambdaVars(x.Args[i-1]), was)
			if _, ok := x.Args[i-1].(*syntax.Lambda); ok {
				lambdaVars = append(lambdaVars, c.watchedVars(innerLambdas(x.Args[i-1])...)...)
			}
			// What the calls of the argument before it imply once they
			// return holds for it, as for the statements after them: y of
			// f(checkList(y), y.size).
			c.argReturnNarrows(x.Args[i-1])
			c.markArgAssigned(x.Args[i-1], &assigned)
		}
		if _, ok := a.(*syntax.Lambda); ok {
			lambdas = append(lambdas, i)
			ts[i] = types.InvalidType
			continue
		}
		c.elaArg = a
		if single && !cs[0].params[i].HasVars() {
			if cs[0].typeArgParam(i, x.Args) && !cs[0].notNullTypeArgParam(i, x.Args) {
				c.typeArgWant, c.typeArgStrict = a, cs[0].strictTypeArgParam(i, x.Args)
			} else if c.plainArgs(x) {
				c.argWant = a
			}
			ts[i] = c.value(a, cs[0].params[i])
			c.typeArgWant, c.typeArgStrict, c.argWant = nil, false, nil
			continue
		}
		if p, ok := c.sharedFunParam(cs, i); ok {
			// Every candidate takes the same function type: vico's
			// persistentMarkers = remember { { ... } }, whose lambda has
			// the parameter's receiver.
			ts[i] = c.value(a, p)
			continue
		}
		if c.clArg(a) != nil {
			// A collection literal, which resolves by each candidate's
			// parameter type (see clCandidates), or by its variable's
			// bounds (see clAtom).
			clArgs = append(clArgs, i)
			ts[i] = types.InvalidType
			if i < len(x.Args)-1 {
				c.clFlowProbe(a.(*syntax.Call))
			}
			continue
		}
		if _, ok := c.csrAtomArg(a); ok {
			// A simple name that resolves only by the parameter's type,
			// once known (see csrAtom).
			atoms = append(atoms, i)
			ts[i] = types.InvalidType
			continue
		}
		if isCallArg(a) {
			inner := newSystem(c)
			for _, b := range x.Args[:i] {
				if l, ok := b.(*syntax.Lambda); ok && untypedParams(l) {
					inner.openLambdas = append(inner.openLambdas, l)
				}
			}
			c.sink = inner
			ts[i] = c.value(a, noWant)
			if plain && len(inner.lambdas) == 0 && !inner.freeLits() && inner.selfInferable(ts[i]) {
				// Among plain candidates, a call that can be inferred on
				// its own is: println(maxOf(a, b)) picks println(Int).
				// One of integer literals isn't: or(1, 2) is a Long for
				// f(Int?, Long?).
				inner.finish()
				ts[i] = inner.final(ts[i])
				continue
			}
			if len(inner.vars) > 0 || len(inner.fixups) > 0 {
				partials = append(partials, inner)
			}
			continue
		}
		if !single && c.clBranchArg(a) {
			// An if or a when whose branches are collection literals:
			// as K2's synthetic call, whose literals are postponed, they
			// don't make a candidate inapplicable, but its other
			// branches do (see clBranchProbe).
			ts[i] = c.clBranchProbe(a)
			clBranches = append(clBranches, i)
			continue
		}
		funs := branchValue(a) && lambdaBranch(a) && takesFun(cs, i)
		if branchValue(a) && (!plain || funs) {
			// As K2's synthetic call of an if or a when, branches that are
			// generic calls not inferred on their own are inferred with
			// this call: compareBy's T in nullsLast(if (b) compareBy({
			// it.a }) else compareBy({ it.b })) for a Comparator<Foo?>.
			inner := newSystem(c)
			c.branchSink, c.branchArg = inner, true
			c.branchFun = funs
			t := c.value(a, noWant)
			ts[i] = t
			c.branchSink, c.branchArg, c.branchFun = nil, false, false
			if len(inner.vars) > 0 || len(inner.fixups) > 0 {
				inner.fixups = append(inner.fixups, func(s *system) { a.SetType(s.final(t)) })
				partials = append(partials, inner)
			}
			continue
		}
		if !slices.ContainsFunc(cs, func(cd *candidate) bool { return !cd.params[i].HasVars() }) {
			// An elvis passed for a type the call infers has no proper
			// type expected of it: K2 fixes its variable first.
			a = c.standalone(a)
		}
		ts[i] = c.value(a, noWant)
	}
	c.resetUnstable(lambdaVars, was)

	c.unmarkArgAssigned(assigned)
	probed := len(clArgs) > 0 && !single
	if len(clArgs) > 0 {
		c.clCandidates(x, cs, clArgs, probed)
	}
	if len(atoms) > 0 && !single {
		var ok bool
		if cs, ok = c.csrCandidates(x, cs, ts, &atoms); !ok {
			return types.InvalidType
		}
		single = len(cs) == 1
	}
	if !single && len(clArgs) == 0 && len(atoms) == 0 {
		if cd := errorArgNonVararg(x, cs, ts); cd != nil {
			cs, single = []*candidate{cd}, true
		}
	}
	var best *candidate
	if single {
		best = cs[0]
		best.isolate = !delegateCall(x)
		c.constrain(best, x, ts, partials, false)
		c.noFittingContext(x, best, noCtx)
	} else {
		for i, t := range ts {
			if _, lambda := x.Args[i].(*syntax.Lambda); t.K == types.Invalid && !lambda && !slices.Contains(atoms, i) && !slices.Contains(clArgs, i) {
				return types.InvalidType
			}
		}
		// Integer literals are Int unless no candidate takes them as Int,
		// or one that takes them as a Long is more specific than the
		// others: assertEquals(long, long) for assertEquals(1, aLong),
		// not assertEquals(Object, Object).
		match := c.applicable(cs, x, ts, partials, false)
		// As in K2, an Int! candidate, a Java Integer, doesn't make the
		// literal an Int: foo(Integer) and foo(long) for foo(1) is
		// ambiguous, neither being more specific.
		if wide := c.applicable(cs, x, ts, partials, true); len(match) == 0 || len(wide) > len(match) &&
			(slices.ContainsFunc(wide, func(cd *candidate) bool { return c.mostSpecific(cd, wide, x.Args) }) ||
				platformLitParams(match, wide, x.Args, func(cd *candidate) *callee { return &cd.callee })) &&
			!slices.ContainsFunc(match, func(cd *candidate) bool { return c.mostSpecific(cd, wide, x.Args) }) {
			match = wide
		}
		match = c.notPropRefs(x, match)
		match = conventionModifiers(x, match, func(cd *candidate) *callee { return &cd.callee })
		if fit := slices.DeleteFunc(slices.Clone(match), func(cd *candidate) bool { return !c.refsFit(cd, x) }); len(fit) > 0 {
			// As in Kotlin, a reference that doesn't fit a candidate's
			// parameter makes it inapplicable.
			match = fit
		}
		match = notLowPriority(match, func(cd *candidate) *callee { return &cd.callee })
		if strict, ok := c.noRefAdaptation(x, match); ok {
			match = strict
		}
		match = fewestKotlinJavaSAM(match, x.Args, func(cd *candidate) *callee { return &cd.callee })
		// With EagerLambdaAnalysis, the lambdas' results drop the
		// candidates they don't fit before the others are compared.
		ela := elaResult{}
		elaOn := c.eagerLambdaAnalysis()
		if elaOn {
			match = fewestJavaSAMValues(match, x.Args)
			ela = c.eagerLambdas(x, match, sink != nil || c.elaArg == syntax.Expr(x))
			match = elaPrefer(ela)
		}
		var maximal []*candidate
		for _, cd := range match {
			if c.mostSpecific(cd, match, x.Args) {
				maximal = append(maximal, cd)
			}
		}
		maximal = c.overriddenGiveWay(maximal)
		if len(maximal) > 1 {
			maximal = c.scopeMostSpecific(maximal, x.Args)
		}
		if len(maximal) > 1 {
			if orig := c.origSAMMaximal(maximal, x.Args); len(orig) == 1 {
				maximal = orig
			}
		}
		if len(maximal) > 1 {
			// As K2, a candidate that takes its arguments without varargs
			// or defaults, or one that isn't generic, is chosen before
			// conversions to Kotlin fun interfaces are counted:
			// bar(x: MyAction<String>) over bar(name: String = "",
			// x: String.() -> Unit), bar(x: MyRunnable) over
			// bar<T>(x: suspend () -> T).
			if i := preferred(len(maximal), x.Args, func(i int) *callee { return &maximal[i].callee }); i >= 0 {
				maximal = maximal[i : i+1]
			} else if ng := c.nonGenericMaximal(maximal, x.Args); len(ng) == 1 {
				maximal = ng
			}
		}
		if len(maximal) > 1 {
			// Of equally specific ones, which a conversion to a Kotlin fun
			// interface makes (see funInterfaceView), those converting
			// fewer arguments: foo(f: () -> Unit) for foo { }, not
			// foo(r: KRunnable).
			if fewer, ok := fewestConversions(maximal, x.Args); ok {
				maximal = fewer
			}
		}
		if len(maximal) == 0 {
			// Generics are discriminated before SAM conversions:
			// bar(x: MyRunnable) over bar<T>(x: suspend () -> T).
			if ng := c.nonGenericMaximal(match, x.Args); len(ng) == 1 {
				maximal = ng
			}
		}
		if len(maximal) == 0 {
			if fewer, ok := fewestConversions(match, x.Args); ok {
				for _, cd := range fewer {
					if c.mostSpecific(cd, fewer, x.Args) {
						maximal = append(maximal, cd)
					}
				}
			}
		}
		if len(maximal) != 1 {
			if ng := c.nonGenericMaximal(match, x.Args); len(ng) == 1 {
				maximal = ng
			}
		}
		if len(maximal) == 0 && len(c.stubs) > 0 {
			// In a builder's lambda, a stub in the candidates' parameter
			// types leaves none more specific than the others: the one
			// candidate without a vararg is chosen, make(it: Iterable<T>)
			// of B<T>'s two for make(listOf("a")). Candidates that differ
			// in the parameters left to their defaults stay ambiguous,
			// which the builder's other lambdas resolve (see
			// stubInference): Entry(key: T, id: Any = key) and
			// Entry(entry: Entry<T>) for an Entry(it) of a stub.
			// Not candidates whose parameter types have no stub, as
			// extensions' of their own type parameters: those stay
			// ambiguous, T1.fooExt(vararg T1) and fooExt(Inv<T2>).
			stubbed := false
			for _, cd := range match {
				if !cd.usesVararg() {
					maximal = append(maximal, cd)
				}
				for i := range x.Args {
					stubbed = stubbed || c.hasStub(cd.recv.ApplyIn(cd.argType(i, x.Args)))
				}
			}
			if len(maximal) != 1 || !stubbed {
				maximal = nil
			}
		}
		if i := preferred(len(maximal), x.Args, func(i int) *callee { return &maximal[i].callee }); i >= 0 {
			best = maximal[i]
		}
		if best == nil && len(match) > 1 {
			best = c.byRefShape(x, match)
		}
		if best == nil && len(match) > 1 && len(maximal) == 0 {
			if ng := c.nonGenericMaximalOf(match, x.Args); len(ng) == 1 {
				best = ng[0]
			}
		}
		if best == nil && len(match) > 1 && x == c.refBody {
			best = c.byRefResult(match)
		}
		if best == nil && len(match) > 1 && x == c.refBody {
			if i := c.byRefWritten(len(match), func(i int) *callee { return &match[i].callee }); i >= 0 {
				best = match[i]
			}
		}
		if best == nil && len(match) > 1 && !elaOn {
			best = c.byLambdaResult(x, match)
		}
		if elaOn {
			c.elaSettle(x, ela, best)
		}
		if best == nil && len(match) == 0 {
			if best = c.failedBest(cs, x, ts, partials); best != nil {
				// Its errors, as a single candidate's.
				if probed {
					c.clRecheck(best, x)
				}
				// An if's literals, as kotlinc's, without an expected type.
				c.clBranchFallback(x, clBranches)
				clBranches = nil
				best.isolate = !delegateCall(x)
				c.constrain(best, x, ts, partials, false)
				c.noFittingContext(x, best, noCtx)
			}
		}
		if best == nil {
			names := make([]string, len(ts))
			for i, t := range ts {
				names[i] = t.String()
				if _, ok := x.Args[i].(*syntax.Lambda); ok {
					names[i] = "lambda"
				}
			}
			for _, i := range clBranches {
				names[i] = "if"
				if _, ok := x.Args[i].(*syntax.When); ok {
					names[i] = "when"
				}
			}
			c.clOuterFailed(x, clArgs)
			uninferred := c.clBranchFallback(x, clBranches)
			if c.finishUninformedPartials(partials) {
				// As K2, which doesn't report a call none or several of
				// whose candidates fit when an argument's type is an
				// error, that of a generic call nothing infers:
				// foo(emptyList()) of foo(Int) and foo(String).
				if len(match) > 0 {
					c.hiddenAmbiguities++
					c.ambiguousLambdas(x)
				}
				return types.InvalidType
			}
			if len(match) == 0 {
				c.errorf(x.P, "NONE_APPLICABLE", "none of the %d candidates for '%s' takes (%s)", len(cs), name, strings.Join(names, ", "))
				c.sharedArgMismatches(x, ts, len(cs), func(k int) (*callee, func(int) types.Type) {
					return &cs[k].callee, func(i int) types.Type { return cs[k].params[i] }
				})
				c.unresolvedRefsOf(x)
			} else if c.modifierInapplicable(x, len(match), func(i int) *types.FunSym { return match[i].f }) {
			} else if uninferred {
				// As kotlinc, which doesn't report the ambiguity of
				// candidates that an if's literals, which nothing
				// infers, are all that is left to tell apart:
				// f(if (c) [] else []) of f(Set<Int>) and f(String).
			} else if c.finishCSRPartials(partials) {
				// The candidates agree but for a simple name in a
				// generic argument call, foo(id(X)) of foo(MyEnum1) and
				// foo(MyEnum2): as in K2, the name resolves to nothing,
				// not the call to several candidates.
				c.hiddenAmbiguities++
			} else if c.refArgFailsAll(x, len(match), func(k, i int) types.Type { return match[k].sys.apply(match[k].params[i]) }) {
				c.ambiguousLambdas(x)
				return types.InvalidType
			} else if c.dslImplicitCall(x) {
				// On an implicit receiver a nearer one's DSL marker hides:
				// K2's candidates are applicable only with that error, so
				// none is, f(1) of A.f(Short) and A.f(Long) in a B's
				// lambda in an A's.
				c.errorf(x.P, "NONE_APPLICABLE", "none of the %d candidates for '%s' takes (%s)", len(match), name, strings.Join(names, ", "))
				c.ambiguousLambdas(x)
				return types.InvalidType
			} else if c.finishImproperPartials(x, ts, partials) {
				// As K2, which completes an ambiguous call's generic
				// arguments on their own and doesn't report the ambiguity
				// when one of them is then an error: of what only its
				// lambda's result would infer, f1(of({ LambdaCollection()
				// })) of f1(LambdaCollection<Int>) and
				// f1(LambdaCollection<String>), which reports of's and the
				// lambda's call's variables uninferred
				// (collectionLiterals/multipleOverloads/lambdaInCL.kt).
				c.hiddenAmbiguities++
				c.ambiguousLambdas(x)
				return types.InvalidType
			} else {
				c.errorf(x.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "ambiguous call: %d candidates for '%s' take (%s)", len(match), name, strings.Join(names, ", "))
				c.ambiguities++
				c.pclaAmbiguous(ts)
				c.ambiguousLambdas(x)
				// As K2's error type of an ambiguity, whose members are
				// reported unresolved (see reportedError).
				return errorNotNull
			}
			return types.InvalidType
		}
	}
	if probed && best.base != nil && len(best.cl) > 0 {
		// The chosen candidate's literals, checked again as its own,
		// with their errors (see clCandidates).
		c.clRecheck(best, x)
		best.sys, best.pre, best.failedArgs = best.base.clone(), nil, nil
		mark := c.markStubCons()
		c.constrain(best, x, ts, partials, best.longLits)
		best.stubCons = c.takeStubCons(mark)
	}
	for i, r := range best.cl {
		ts[i] = r.t
	}
	for _, i := range clBranches {
		ts[i] = c.clBranchArgFor(x.Args[i], best.sys, best.params[i])
	}
	c.restoreStubCons(best.stubCons)
	for i, a := range x.Args {
		if lit, ok := a.(*syntax.IntLit); ok && fitsLit(lit, best.params[i]) {
			lit.T = best.params[i].NonNull()
		}
	}

	for i, m := range best.sams {
		x.Args[i] = c.samConverted(x.Args[i], m, best.params[i])
	}
	var lateSusps map[int]bool // converted once the variables are fixed
	for i := range best.susps {
		if best.params[i].HasVars() {
			if lateSusps == nil {
				lateSusps = map[int]bool{}
			}
			lateSusps[i] = true
			continue
		}
		x.Args[i] = c.suspendConverted(x.Args[i], best.params[i])
	}
	f := best.f
	x.Sym, x.ArgMap = f, best.amap
	c.setDispatch(x, &best.callee)
	c.receiverShadowed(x, &best.callee)
	c.dslCall(x, &best.callee)
	c.setContexts(x, &best.callee, best.sys, best.sub)
	ensureFun(f)
	c.notNullCollArgs(x)
	c.recursiveCallOrRef(x, f)
	c.suspendFunCall(x, f)
	c.composeFunCall(x.P, f)
	c.inlineCall(x, &best.callee)
	ret := best.sub.Apply(f.Ret)
	if f.Name == "<init>" {
		ret = best.sub.Apply(f.Owner.This())
	}
	c.declaredCastArgs(x, best, ts, partials, ret, want)
	sys := best.sys
	fixups0 := len(sys.fixups)
	params := best.params
	for _, i := range atoms {
		sys.csrAtoms = append(sys.csrAtoms, csrAtom{x.Args[i].(*syntax.Ident), params[i], syntax.Expr(x) == c.csrComparedCall})
	}
	for _, i := range clArgs {
		if clDeferred(params[i]) {
			sys.clAtoms = append(sys.clAtoms, clAtom{x.Args[i].(*syntax.Call), params[i], c.state})
		}
	}
	for _, i := range lambdas {
		l := x.Args[i].(*syntax.Lambda)
		if ft, ok := c.eagerRefType(l); ok {
			// As in Kotlin, a reference to the only function of its name
			// has its type before the variables are fixed: T of
			// test(0, ::byteRange) is Byte.
			trial := sys.clone()
			if trial.sub(ft, params[i]); trial.ok {
				sys = trial
			} else if pt := sys.apply(params[i]); pt.HasVars() && !pt.Flex().IsFunc() {
				// Or converts to a fun interface whose method's types
				// have the variables: T of take(::takeAny) for a Java
				// take(Consumer<T>) is Any, as in K2.
				if trial, ok := c.refFits(sys, ft, params[i]); ok {
					sys = trial
				}
			}
		} else if trial := c.onlyRefFit(sys, l, params[i]); trial != nil {
			// And so does one of whose callables only one fits.
			sys = trial
		} else if trial := c.refArgFit(sys, l, params[i]); trial != nil {
			sys = trial
		} else if best.param(i).NoInfer && params[i].HasVars() {
			// A @NoInfer parameter's lambda adds no constraint from the
			// types its parameters declare: Predicate<@NoInfer T>'s
			// { x: String -> } is checked against the T the others give.
			if c.noInferLambdas == nil {
				c.noInferLambdas = map[*syntax.Lambda]syntax.Pos{}
			}
			c.noInferLambdas[l] = syntax.StartPos(x)
		} else if trial := c.typedLambdaParams(sys, l, params[i]); trial != nil {
			sys = trial
		}
		if projectedOut(x, &best.callee, i, params[i]) == "MEMBER_PROJECTED_OUT" {
			if c.projectedLambdas == nil {
				c.projectedLambdas = map[*syntax.Lambda]bool{}
			}
			c.projectedLambdas[l] = true
		}
		sys.lambdas = append(sys.lambdas, pendingLambda{l, params[i], c.holdsInScope(c.argScope(x.Args, i), x, f, best.amap, best.paramIndex(i)), c.ownParamArg(&best.callee, x, i), false, best.varResult(i), best.exactSAMResult(i), slices.Clip(c.lambdas)})
	}
	sys.fixups = append(sys.fixups, func(s *system) { c.uninferredDNNArgs(x, best, ts, s) })
	if c.argWant == syntax.Expr(x) && want.K != types.Invalid && !want.HasVars() {
		ret := best.sub.ApplyIn(f.Ret)
		sys.fixups = append(sys.fixups, func(s *system) { c.uninferredNullArg(x, ret, want, s) })
	}
	if best.ext.K != types.Invalid {
		recvParam := best.sub.ApplyIn(f.Recv)
		recvArg := len(x.TypeArgs) == 0 && f.Recv.HasParams() && c.varLambdaResult(x)
		sys.fixups = append(sys.fixups, func(s *system) {
			want := s.finalArg(recvParam)
			nothing := func(j int) bool {
				// An argument of type Nothing, as a reference A<*>::foo
				// passes for x: T of fun <T> A<T>.foo(x: T), fits a
				// capture.
				for i, t := range ts {
					if (best.amap == nil && i == j || best.amap != nil && best.amap[i] == j) && t.K == types.Nothing && !t.N {
						return true
					}
				}
				return false
			}
			if view, ok := c.capturable(f, best.ext, nothing); ok {
				want = captured(view, recvParam, want)
			}
			n := len(c.errs)
			if errorArgRecv(best.ext, f.Recv, f) {
				c.errorf(x.Fun.Pos(), "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "candidate '%s' is inapplicable because of a receiver type mismatch. Actual receiver type is '%s'.", f.Name, best.ext)
				// K2's variables of the receiver's type parameters,
				// constrained by the error type, aren't inferred: one
				// given explicitly is reported at its type argument,
				// <Int> of _<Int>().
				for i, ta := range x.TypeArgs {
					if i < len(f.TypeParams) && !ta.Underscore && !ta.Padded && f.Recv.Has(func(u types.Type) bool { return u.K == types.TypeParam && u.Param() == f.TypeParams[i] }) {
						c.errorf(ta.P, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", f.TypeParams[i].Name)
					}
				}
				return
			}
			if len(x.TypeArgs) > 0 && (errorInvArg(best.ext, want) || c.malformedTypeArg(x, targs) && slices.ContainsFunc(x.Args, func(a syntax.Expr) bool {
				_, lambda := a.(*syntax.Lambda)
				return !lambda
			})) {
				// _<Unresolved>() on an Inv<Int>: as K2, of the error
				// type an explicit type argument gives, a mismatch; and
				// of one that makes the candidate inapplicable (see
				// typeArgBounds), the receiver K2 checks first.
				c.errorf(x.Fun.Pos(), "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "candidate '%s' is inapplicable because of a receiver type mismatch. Actual receiver type is '%s'.", f.Name, best.ext)
				return
			}
			if c.recvOutReported(x, best, s) {
				return
			}
			if c.contradictoryRecv(x, f, best.ext) {
				if recvArg {
					c.recvArgMismatch(x, f, best.ext)
				}
				return
			}
			if f.NoInferRecv && f.Recv.HasParams() {
				// A @NoInfer receiver's mismatch is the call's (see
				// noInferMismatch): 1.test2("").
				c.assignable(best.ext, want, syntax.StartPos(x), "TYPE_MISMATCH")
			} else {
				c.recvAssignable(best.ext, want, x.Fun.Pos())
				c.pclaRecvMismatch(x, best.ext, want, n)
				c.openRecvMismatch(x, best.ext, want, n)
				if len(c.errs) > n && c.errs[n].Name == "UNRESOLVED_REFERENCE_WRONG_RECEIVER" && !delegateCall(x) && c.recvFirstMismatch(x, best, ts) {
					// As K2, which fixes the variables to the receiver
					// first, the arguments that don't fit are wrong.
					c.errs = slices.Delete(c.errs, n, n+1)
				}
				if recvArg && len(c.errs) > n && c.errs[n].Name == "UNRESOLVED_REFERENCE_WRONG_RECEIVER" {
					c.recvArgMismatch(x, f, best.ext)
				}
			}
			if len(c.errs) == n {
				c.exactRecvMismatch(x, best, ts, s)
			}
		})
	}
	if len(x.TypeArgs) == 0 && slices.ContainsFunc(f.TypeParams, func(tp *types.TypeParamSym) bool { return tp.WarnBound == types.WarnNotNull }) {
		// The type arguments the call infers, which K2 checks against
		// the bounds for warnings at the callee's name.
		sys.fixups = append(sys.fixups, func(s *system) {
			p := x.Fun.Pos()
			if m, ok := x.Fun.(*syntax.Member); ok {
				p = m.P
			}
			for _, tp := range f.TypeParams {
				c.warnBoundViolated(p, tp, s.final(best.sub.Apply(types.ParamType(tp))))
			}
		})
	}
	if hasReified(f) {
		sys.fixups = append(sys.fixups, func(s *system) { c.reifiedArgs(x, f, best.sub, s) })
	} else if contractNamesTypeParams(f) {
		sys.fixups = append(sys.fixups, func(s *system) {
			ts := make([]types.Type, len(f.TypeParams))
			for i, tp := range f.TypeParams {
				ts[i] = s.final(best.sub.Apply(types.ParamType(tp)))
			}
			x.ContractTypes = ts
		})
	} else if f.Name == "<init>" && slices.ContainsFunc(best.tparams, func(tp *types.TypeParamSym) bool { return tp.Reified }) {
		// A class's reified type parameter is an error, but its
		// constructor's calls are still checked as an inline function's.
		sys.fixups = append(sys.fixups, func(s *system) {
			for i, tp := range best.tparams {
				if t := s.final(best.sub.Apply(types.ParamType(tp))); tp.Reified && t.IsParam() && !t.Param().Reified {
					p := x.P
					if len(x.TypeArgs) == len(best.tparams) {
						p = x.TypeArgs[i].P
					}
					c.errorf(p, "TYPE_PARAMETER_AS_REIFIED", "cannot use '%s' as reified type parameter", t.Param().Name)
				}
			}
		})
	}
	if targs != nil {
		sys.fixups = append(sys.fixups, func(s *system) { c.typeArgBounds(x, best, targs, s) })
	}
	if len(x.TypeArgs) == 0 && len(best.tparams) > 0 {
		sys.fixups = append(sys.fixups, func(s *system) {
			c.notePlatformArgs(x, best.tparams, best.sub, s)
			// A call whose argument didn't fit (see failedArgs) has
			// lost that argument's constraints: K2 warns of no
			// intersection its bounds leave.
			if len(best.failedArgs) == 0 {
				c.noteEmptyIntersection(x, best.tparams, best.sub, s)
			}
			c.noteInferredBounds(x, best.tparams, best.tparams, best.sub, s)
			c.dynamicTypeArgs(x, f, want, best.sub, s)
		})
	} else if hasUnderscore(x.TypeArgs) {
		sys.fixups = append(sys.fixups, func(s *system) { c.underscoreBounds(x, best, s) })
	}
	c.javaNamedArgs(x, f)
	sys.fixups = append(sys.fixups, func(s *system) {
		// The variables that an argument's projection is captured by, as
		// T of cp(a: MutableList<T>, b: MutableList<T>) for an a of
		// MutableList<out Number>: another argument's capture is another
		// type, which T can't be too (see secondCapture).
		capts := map[*types.TypeParamSym]*captureUse{}
		for i, a := range x.Args {
			if _, ok := a.(*syntax.Lambda); ok {
				continue // checked by postponedLambda
			}
			if ch, ok := a.(*syntax.Checked); ok && ch.SAM != nil {
				ch.T = s.final(params[i]).NonNull()
				continue
			}
			if lateSusps[i] {
				x.Args[i] = c.suspendConverted(a, s.final(params[i]))
				continue
			}
			if lit, ok := a.(*syntax.IntLit); ok && !lit.Long && fitsLit(lit, s.final(params[i])) {
				lit.T = s.final(params[i]).NonNull()
			}
			x.Args[i] = c.retypeArith(a, s.final(params[i]))
			a = x.Args[i]
			pt := s.finalArg(params[i])
			if pt.K == types.Unit && params[i].HasVars() && safeCallOf(a) && a.Type().N {
				// A variable inferred from the Unit? of a safe call, which
				// the Unit it is written as stands for.
				continue
			}
			want := captured(a.Type(), params[i], pt)
			if w, self, ok := secondCapture(a.Type(), params[i], want, capts); ok {
				if self != nil {
					msg := "cannot infer type for type parameter '" + self.Name + "'. Specify it explicitly."
					if !slices.ContainsFunc(c.errs, func(e *syntax.Error) bool {
						return e.Name == "CANNOT_INFER_PARAMETER_TYPE" && e.Pos.Line == calleePos(x).Line && e.Msg == msg
					}) {
						c.errorf(calleePos(x), "CANNOT_INFER_PARAMETER_TYPE", "%s", msg)
					}
				}
				c.errorf(syntax.StartPos(a), "ARGUMENT_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", a.Type(), w)
				continue
			}
			if lit := c.clArg(a); lit != nil && c.clMismatch(lit, want) {
				continue
			}
			if s.inCaptMismatch && hasInArg(a.Type()) && !c.subtype(a.Type(), want) {
				continue // the call's TYPE_MISMATCH
			}
			n := len(c.errs)
			c.argAssignable(a.Type(), want, x, &best.callee, i)
			if best.failedArgs[i] {
				// One whose constraint didn't hold (see argSub), named as
				// the failed system would have named it.
				for _, e := range c.errs[n:] {
					if e.Name == "ARGUMENT_TYPE_MISMATCH" {
						e.Msg = fmt.Sprintf("argument type mismatch: actual type is %s but %s was expected", a.Type(), want)
					}
				}
				if len(c.errs) == n && !slices.ContainsFunc(c.errs, func(e *syntax.Error) bool { return e.Pos == syntax.StartPos(a) }) {
					// It doesn't fit the type its variables, not inferred,
					// give either.
					c.errorf(syntax.StartPos(a), "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is %s but %s was expected", a.Type(), params[i])
				}
			}
			c.javaVariance(f, best.param(i), a, s.finalArg(params[i]))
			if best.param(i).Exact && c.subtype(a.Type(), want) && !c.subtype(want, a.Type()) {
				// @Exact: the argument's type must be the parameter's.
				c.errorf(a.Pos(), "ARGUMENT_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", a.Type(), want)
			}
		}
		for _, p := range f.Params {
			if p.Vararg {
				x.Vararg = s.final(best.sub.ApplyIn(p.Type))
			}
		}
	})
	if c.pclaRun() != nil {
		// Run again once a builder's variables are inferred (see
		// pclaCommit), the fixups are of this resolution of the call,
		// which another may have replaced since.
		for i := fixups0; i < len(sys.fixups); i++ {
			fix := sys.fixups[i]
			sys.fixups[i] = func(s *system) {
				if !c.pclaStale(x, f) {
					fix(s)
				}
			}
		}
	}
	if sink != nil && sink == c.tailSink && hasLambda(x.Args) && !c.lambdasReady(sys) && !c.tailWantReady(sink, sys, ret) {
		// A call taking a lambda whose parameter types aren't known yet,
		// a builder's, is inferred on its own (see endsWithCall), unless
		// the result expected of the lambda it ends gives them.
		sink = nil
	}
	if sink != nil && f.NoInferRet && ret.HasVars() {
		// As K2, a result annotated @NoInfer, as filterIsInstance's
		// List<@NoInfer R>, doesn't take part in the inference of the
		// call it is an argument of: bar(x.filterIsInstance(), y)
		// doesn't infer R.
		sink = nil
	}
	if sink != nil && x.CL && len(sys.lambdas) > 0 && want.K != types.Invalid && !want.HasVars() && ret.HasVars() {
		// A collection literal's call, checked for a candidate's
		// parameter of a type without variables (see clArgFor): its
		// elements' references are resolved by that type, Z::d of
		// f2([Z::d]) for f2(List<() -> Int>).
		trial := sys.clone()
		if trial.sub(ret, want); trial.ok {
			sys = trial
		}
	}
	if sink != nil {
		if c.afterOpenLambda(sink, x) && c.nestedInputs(sys) {
			// A lambda of the call this one is an argument of, written
			// before it, may come first (see readyFirst).
			for i := range sys.lambdas {
				sys.lambdas[i].deferred = true
			}
		} else {
			savedSunk := c.lambdasSunk
			c.lambdasSunk = true
			c.runLambdas(sys, true)
			c.lambdasSunk = savedSunk
		}
		if sys.unfixed() || len(partials) > 0 || len(sys.lambdas) > 0 || len(sys.clAtoms) > 0 {
			sys.fixups = append(sys.fixups, func(s *system) {
				// A safe call whose result is inferred as Unit here is an
				// argument: the Unit object or null.
				x.T = c.safeUnit(x, c.unitResult(f.Ret, s.final(x.T)))
			})
			sink.merge(sys)
			return ret
		}
	}
	if x == c.elvisCall && want.K == types.Invalid {
		sys.elvisRet, sys.elvisWant = ret, c.elvisWant
	}
	if len(sys.lambdas) > 0 {
		// The expected type can help infer the lambdas' parameters. One
		// of a builder's stubs relates the call's variables to them: as
		// in Kotlin, myBuilder2 { add("") } that myBuilder1's lambda ends
		// with, for its Foo<K1>, infers K2 with K1 (see stubRelated).
		if want.K != types.Invalid && (!want.HasVars() || c.onlyStubs(want)) && ret.HasVars() && !f.NoInferRet {
			trial := sys.clone()
			if o := c.operator; o == nil || o.X != syntax.Expr(x) && o.Y != syntax.Expr(x) {
				trial.expecting++
			}
			if c.typeArgWant == syntax.Expr(x) {
				trial.typeArgs++
				if c.typeArgStrict {
					trial.strictArgs++
				}
				// A parameter's type that explicit type arguments give is
				// a parameter's all the same: consume<Foo<String>>(Foo {
				// "" }) of fun <T> Foo(value: () -> T): T is the call's
				// mismatch, as K2 reports it (samConstructorVsFunction.kt).
				trial.argCall = x
			}
			if c.argWant == syntax.Expr(x) {
				trial.argParams++
				trial.argCall = x
			}
			trial.sub(ret, want)
			trial.expecting, trial.typeArgs, trial.argParams, trial.strictArgs, trial.argCall = 0, 0, 0, 0, nil
			if o := c.operator; !trial.ok && o != nil && o.Op == syntax.ELVIS && o.Y == syntax.Expr(x) && !types.MayBeNull(want) {
				// The left side's type, which the right side needn't be
				// (see elvisRight): T of s ?: nullable { it.length } for a
				// String? s is String.
				trial = sys.clone()
				trial.sub(ret, want.Nullable())
			}
			if trial.ok {
				sys = trial
			}
		}
		if tv := sys.unfixedVar(ret); tv != nil && f.NoInferRet && want.K != types.Invalid && !want.HasVars() && !slices.ContainsFunc(tv.lower, func(l types.Type) bool {
			return sys.proper(l) && !c.subtype(sys.apply(l), want)
		}) && (len(tv.lits) == 0 || litsFit(tv.lits, want)) {
			// As K2 adds the constraint of a @NoInfer type, T <: Unit of
			// val x: Unit = fooTakingLambda { 42 } for a @NoInfer T result,
			// it doesn't infer T, but contradicts a lambda's result
			// (noInferUnit.kt). Unless the arguments' bounds of T already
			// contradict it: the call's mismatch with the expected type.
			tv.noInferUp = append(tv.noInferUp, want)
		}
		savedSunk := c.lambdasSunk
		c.lambdasSunk = false
		c.runLambdas(sys, false)
		c.lambdasSunk = savedSunk
	}
	// A builder's variable that stubInference infers counts as known: as
	// in Kotlin, o.p = materialize() for a p of the builder's type
	// variable infers materialize's T with it (see joinRun).
	if want.K != types.Invalid && (!want.HasVars() || c.onlyStubs(want)) && ret.HasVars() && !f.NoInferRet {
		trial := sys.clone()
		if c.typeArgWant == syntax.Expr(x) {
			trial.typeArgs++
			if c.typeArgStrict {
				trial.strictArgs++
			}
		}
		if c.argWant == syntax.Expr(x) {
			trial.argParams++
		}
		trial.sub(ret, want)
		trial.typeArgs, trial.argParams, trial.strictArgs = 0, 0, 0
		if trial.ok {
			sys = trial
			if c.argWant == syntax.Expr(x) {
				sys.argOf = x
			}
		}
	}
	sys.dep = c.dependentRun(best, ts, want)
	n := len(c.errs)
	sys.finish()
	c.ambiguousRefArgs(x, n)
	c.uninferredLambdaRecv(x, &best.callee, n)
	if sys.stubOut != nil {
		c.stubOutArgs(x, best.f, sys.stubOut)
	}
	return c.unitResult(f.Ret, sys.final(ret))
}

// stubOutArgs reports each argument of call x to f whose parameter's
// type has v, a type parameter whose variable captured an out
// projection of a builder's variable, as a type argument: as K2, which
// can't approximate the capture, the argument doesn't fit its parameter
// either, Inv<out R> of capture(getOut()) for a capture(x: Inv<K>).
func (c *Checker) stubOutArgs(x *syntax.Call, f *types.FunSym, v *types.TypeParamSym) {
	if len(x.Args) != len(f.Params) || x.Names != nil {
		return
	}
	for i, a := range x.Args {
		pt := f.Params[i].Type
		if pt.K != types.Class || pt.A == nil ||
			!slices.ContainsFunc(pt.A.List, func(ta types.Arg) bool { return ta.V == types.Inv && ta.T.K == types.TypeParam && ta.T.Param() == v }) {
			continue
		}
		c.errorf(syntax.StartPos(a), "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is '%s', which the parameter's type %s can't capture", a.Type(), pt)
	}
}

// uninferredLambdaRecv reports, as kotlinc does, each lambda argument of
// call x to cl whose parameter is of an extension function type whose
// receiver is a type parameter of cl's that couldn't be inferred (errors
// since n), and in a type argument of one of its parameters' types (see
// nestedRecvVar): CANNOT_INFER_RECEIVER_PARAMETER_TYPE, on the lambda.
func (c *Checker) uninferredLambdaRecv(x *syntax.Call, cl *callee, n int) {
	f := cl.f
	for i, a := range x.Args {
		l, ok := a.(*syntax.Lambda)
		if !ok || l.Ref != nil || l.Anon {
			continue
		}
		j := i
		if cl.amap != nil {
			if i >= len(cl.amap) {
				continue
			}
			j = cl.amap[i]
		}
		if j < 0 || j >= len(f.Params) {
			continue
		}
		ft := f.Params[j].Type
		if !ft.IsExtFunc() {
			continue
		}
		ps, _, ok := funcParts(ft)
		if !ok || len(ps) == 0 || ps[0].K != types.TypeParam || !slices.Contains(f.TypeParams, ps[0].Param()) || !nestedRecvParam(ps) {
			continue
		}
		msg := "cannot infer type for type parameter '" + ps[0].Param().Name + "'. Specify it explicitly."
		uninferred := false
		for _, e := range c.errs[n:] {
			if e.Name == "CANNOT_INFER_PARAMETER_TYPE" && e.Msg == msg {
				uninferred = true
			}
		}
		if !uninferred {
			continue
		}
		if !c.hasErrorAt(l.P, "cannot infer type for receiver parameter") {
			c.errorf(l.P, "CANNOT_INFER_RECEIVER_PARAMETER_TYPE", "cannot infer type for receiver parameter. Specify it explicitly.")
		}
	}
}

// ambiguousRefArgs reports, if call x's type parameters couldn't be
// inferred (errors since n), its arguments ::f that name several
// functions none of which is the most specific, as kotlinc does: with
// nothing to choose by, each is ambiguous too.
func (c *Checker) ambiguousRefArgs(x *syntax.Call, n int) {
	if !slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Name == "CANNOT_INFER_PARAMETER_TYPE" }) {
		return
	}
	for _, a := range x.Args {
		l, ok := a.(*syntax.Lambda)
		if !ok || l.Ref == nil || l.Ref.X != nil || l.Ref.Type != nil {
			continue
		}
		if slices.ContainsFunc(c.errs, func(e *syntax.Error) bool { return e.Pos == l.P }) {
			continue
		}
		if fs := c.refFuns(l.Ref, types.InvalidType, nil, false); len(fs) > 1 && c.mostSpecificFun(fs) == nil {
			c.errorf(l.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity for %s: specify the expected function type", refString(l.Ref))
		}
	}
}

// exactRecvArgs constrains the type arguments of extension candidate
// cd's receiver type that are annotated @kotlin.internal.Exact to be
// those of receiver recv's type, not their supertypes: V of
// Map<out K, @Exact V> is Int for a Map<String, Int>, which a parameter
// V1 : V? then bounds.
func (c *Checker) exactRecvArgs(cd *candidate, recv, want types.Type) {
	d, ok := cd.f.Decl.(*syntax.FunDecl)
	if !ok || d.Recv == nil || want.K != types.Class || want.A == nil || len(d.Recv.Args) != len(want.A.List) {
		return
	}
	var sup types.Type
	for j, a := range d.Recv.Args {
		if a.Type == nil || !a.Type.Exact {
			continue
		}
		if sup.K == types.Invalid {
			if sup, ok = c.asSuper(recv.NonNull(), want.C); !ok || sup.A == nil || len(sup.A.List) != len(want.A.List) {
				return
			}
		}
		if ra, wa := sup.A.List[j], want.A.List[j]; ra.V != types.Star && wa.V != types.Star {
			cd.sys.sub(wa.T, ra.T)
		}
	}
}

// exactRecvMismatch reports, of call x of extension candidate cd, an
// argument that a type argument of the receiver annotated @Exact (see
// exactRecvArgs), inferred as another type, doesn't take: "string" of
// getOrDefault(key, "string") for a Map<String, Int>'s
// Map<out K, @Exact V>.getOrDefault(key: K, defaultValue: V1) with
// V1 : V?. As kotlinc, the argument is reported against the bound with
// the receiver's type argument.
func (c *Checker) exactRecvMismatch(x *syntax.Call, cd *candidate, ts []types.Type, s *system) {
	d, ok := cd.f.Decl.(*syntax.FunDecl)
	want := cd.sub.ApplyIn(cd.f.Recv)
	if !ok || d.Recv == nil || want.K != types.Class || want.A == nil || len(d.Recv.Args) != len(want.A.List) {
		return
	}
	sup, ok := c.asSuper(cd.ext.NonNull(), want.C)
	if !ok || sup.A == nil || len(sup.A.List) != len(want.A.List) {
		return
	}
	exact := types.Subst{}
	for j, a := range d.Recv.Args {
		ra, wa := sup.A.List[j], cd.f.Recv.A.List[j]
		if a.Type == nil || !a.Type.Exact || ra.V == types.Star || wa.T.K != types.TypeParam {
			continue
		}
		if got := s.final(cd.sub.Apply(wa.T)); got.K == types.Invalid || c.sameType(got, ra.T) {
			continue
		}
		exact[wa.T.Param()] = types.Arg{V: types.Inv, T: ra.T}
	}
	if len(exact) == 0 {
		return
	}
	for i, t := range ts {
		if i >= len(x.Args) || i >= len(cd.f.Params) {
			break
		}
		p := cd.f.Params[i].Type
		if p.K != types.TypeParam {
			continue
		}
		for _, b := range p.Param().Bounds {
			b = exact.Apply(b)
			if !b.Has(func(u types.Type) bool { return u.K == types.TypeParam && slices.Contains(cd.f.TypeParams, u.Param()) }) && !c.subtype(t, b) {
				c.errorf(x.Args[i].Pos(), "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is %s but %s was expected", t, b)
				return
			}
		}
	}
}

// notPropRefs drops from match the candidates that take a property
// reference object for an argument ::f naming only functions or classes,
// unless none would remain: register(::box) is register(vararg items:
// KCallable<*>), not register(vararg items: KProperty<*>).
func (c *Checker) notPropRefs(x *syntax.Call, match []*candidate) []*candidate {
	var refs []int
	for i, a := range x.Args {
		if l, ok := a.(*syntax.Lambda); ok && l.Ref != nil {
			r := l.Ref
			if r.X == nil && r.Type == nil && r.Bound == nil && !c.isVar(r.Name) && (len(c.topFuns(r.Name)) > 0 || c.lookupClass(r.Name) != nil) {
				refs = append(refs, i)
			}
		}
	}
	if len(refs) == 0 {
		return match
	}
	var keep []*candidate
	for _, cd := range match {
		ok := true
		for _, i := range refs {
			if pt := cd.params[i].Flex().NonNull(); wantsKProp(x.Args[i].(*syntax.Lambda), pt) && pt.C.Name != "kotlin/reflect/KCallable" {
				ok = false
			}
		}
		if ok {
			keep = append(keep, cd)
		}
	}
	if len(keep) == 0 {
		return match
	}
	return keep
}

// byRefWritten returns the index of the only one of n candidates of
// refBody whose receiver takes the type of the unbound reference that
// makes it, or -1: only those are its candidates, as in K2, IA::extFun
// fun IA.extFun(x: IB), not fun IB.extFun(x: IA), for an IB.(IB) -> Unit.
func (c *Checker) byRefWritten(n int, cand func(int) *callee) int {
	if c.refWritten.K == types.Invalid {
		return -1
	}
	found := -1
	for i := range n {
		if r := cand(i).f.Recv; r.K == types.Invalid || r.HasParams() || c.subtype(c.refWritten, r) {
			if found >= 0 {
				return -1
			}
			found = i
		}
	}
	return found
}

// byRefResult chooses, among the candidates of the call a callable
// reference with an expected function type makes, the only one whose
// result fits the type's, nil if none or several do: as in K2, which
// resolves a reference by its expected type, Z::d for a () -> Int is X.d
// of X.d(): Int and Y.d(): Long, Z being both an X and a Y.
func (c *Checker) byRefResult(match []*candidate) *candidate {
	i := c.byRefResultOf(len(match), func(i int) (*callee, types.Subst, bool) {
		return &match[i].callee, match[i].sub, len(match[i].sys.vars) == 0
	})
	if i < 0 {
		return nil
	}
	return match[i]
}

// byRefResultOf is byRefResult of n candidates, each the callee, the
// substitution of its type parameters, and whether it has none to infer
// that cand returns, by index: the index of the one chosen, or -1.
func (c *Checker) byRefResultOf(n int, cand func(i int) (*callee, types.Subst, bool)) int {
	best, fit := -1, 0
	defer func() { c.refNoneFit = fit == 0 }()
	for i := range n {
		cl, sub, fixed := cand(i)
		if cl.f.Name == "<init>" || !fixed {
			fit = -1
			return -1
		}
		ensureFun(cl.f)
		if !c.refResultFits(sub.Apply(cl.recv.Apply(cl.f.Ret))) {
			continue
		}
		fit++
		best = i
	}
	if fit != 1 {
		return -1
	}
	return best
}

// refResultFits reports whether t, the result of a candidate of the call
// a callable reference makes, fits the result its expected type wants
// (see byRefResult): with the variables of the system it has, if they
// may be what makes it fit.
func (c *Checker) refResultFits(t types.Type) bool {
	if c.refSys == nil {
		return c.refRet.K == types.Unit || c.subtype(t, c.refRet)
	}
	n := len(c.errs)
	defer func() { c.errs = c.errs[:n] }()
	trial := c.refSys.clone()
	trial.sub(t, c.refRet)
	return trial.ok && trial.withinBounds()
}

// refResultMisses reports whether x is the call a callable reference
// with an expected function type makes (see byRefResult) and none of fs
// that may take its arguments, members of a receiver of type recv if it
// is valid, has a result that fits the type's: a function with type
// parameters may.
func (c *Checker) refResultMisses(fs []*types.FunSym, recv types.Type, x *syntax.Call) bool {
	if x != c.refBody || c.refRet.K == types.Invalid {
		return false
	}
	for _, f := range fs {
		if !c.anyMayTake([]*types.FunSym{f}, x) {
			continue
		}
		if len(f.TypeParams) > 0 {
			return false
		}
		ensureFun(f)
		ret := f.Ret
		if recv.K != types.Invalid && f.Owner != nil {
			ret = c.memberSubst(recv, f.Owner).Apply(ret)
		}
		if ret.HasParams() || c.refResultFits(ret) {
			return false
		}
	}
	return true
}

// byRefShape chooses among candidates the only one whose parameters take
// the types of the arguments that are callable references, one of the
// types each may have (see refShapes), nil if none or several do:
// bar(::f) for fun f(i: Int) is bar(f: (Int) -> Unit), not
// bar(f: () -> Unit). A function's result fits a parameter whose result
// is Unit.
func (c *Checker) byRefShape(x *syntax.Call, match []*candidate) *candidate {
	refs := c.argRefShapes(x)
	if len(refs) == 0 {
		return nil
	}
	// One that takes a reference without dropping its result first:
	// schedule(this::flush, ...) is schedule(Callable<V>, ...), not
	// schedule(Runnable, ...), for a flush that returns a value.
	if best := c.byRefShape1(x, match, refs, false); best != nil {
		return best
	}
	if best := c.byRefShape1(x, match, refs, true); best != nil {
		return best
	}
	// One that takes a reference that leaves out parameters with default
	// values, which K2 adapts only when no candidate takes it as it is:
	// use(::H) for H(s: S, off: Boolean = false) is use(vararg (S) -> H),
	// not use(vararg (S, K) -> H).
	adapted := map[int][]types.Type{}
	for i, a := range x.Args {
		if l, ok := a.(*syntax.Lambda); ok {
			if ts := c.adaptedRefShapes(l); len(ts) > 0 {
				adapted[i] = ts
			}
		}
	}
	if len(adapted) == 0 {
		return nil
	}
	return c.byRefShape1(x, match, adapted, false)
}

// argRefShapes returns the types each argument of x that is a callable
// reference may have (see refShapes), by argument index.
func (c *Checker) argRefShapes(x *syntax.Call) map[int][]types.Type {
	refs := map[int][]types.Type{}
	for i, a := range x.Args {
		if l, ok := a.(*syntax.Lambda); ok {
			if ts := c.refShapes(l); len(ts) > 0 {
				refs[i] = ts
			}
		}
	}
	return refs
}

// byRefShape1 is byRefShape, where a function's result fits a parameter
// whose result is Unit only if unit is set.
func (c *Checker) byRefShape1(x *syntax.Call, match []*candidate, refs map[int][]types.Type, unit bool) *candidate {
	var best *candidate
	for _, cd := range match {
		if !c.refShapesFit(x, cd, refs, unit) {
			continue
		}
		if best != nil {
			return nil
		}
		best = cd
	}
	return best
}

// refShapesFit reports whether candidate cd's parameters take one of the
// types refs gives each reference argument, a function's result one whose
// result is Unit only if unit is set, and its lambdas still fit then.
func (c *Checker) refShapesFit(x *syntax.Call, cd *candidate, refs map[int][]types.Type, unit bool) bool {
	trial := cd.sys
	for i, ts := range refs {
		var fit *system
		for _, ft := range ts {
			if s, ok := c.refFits1(trial, ft, cd.params[i], unit); ok {
				fit = s
				break
			}
		}
		if trial = fit; trial == nil {
			return false
		}
	}
	// With the references' types, a lambda may no longer fit: in
	// foo(B::arg0) { }, not foo(f: KFunction1<T1, R>, arg1: T1), whose
	// T1 is a B.
	with := *cd
	with.sys = trial
	return c.lambdasFit(&with, x)
}

// noRefAdaptation returns the candidates among cs that take each callable
// reference argument without dropping its result, and whether that
// leaves some out: as in Kotlin, schedule(this::flush) is
// schedule(j: Job<V>), not the more specific schedule(a: Action) of a
// fun interface Action { fun run() }, for a flush that returns a value.
func (c *Checker) noRefAdaptation(x *syntax.Call, cs []*candidate) ([]*candidate, bool) {
	if len(cs) < 2 {
		return cs, false
	}
	refs := c.argRefShapes(x)
	if len(refs) == 0 {
		return cs, false
	}
	out := slices.DeleteFunc(slices.Clone(cs), func(cd *candidate) bool { return !c.refShapesFit(x, cd, refs, false) })
	if len(out) == 0 || len(out) == len(cs) {
		return cs, false
	}
	return out, true
}

// eagerRefType returns the type of a reference ::f to a local or top-level
// function, when it is the only one of its name, isn't generic and takes
// no vararg, and nothing else has the name, a member of this either.
func (c *Checker) eagerRefType(l *syntax.Lambda) (types.Type, bool) {
	r := l.Ref
	if r == nil || r.X != nil || r.Type != nil || r.Bound != nil || c.isVar(r.Name) || c.lookupClass(r.Name) != nil {
		return types.InvalidType, false
	}
	fs, _ := c.scope.findFuns(r.Name)
	if len(fs) == 0 {
		fs = c.topFuns(r.Name)
	}
	if len(fs) != 1 || c.cls != nil && c.hasCallable(c.cls, r.Name) {
		return types.InvalidType, false
	}
	f := fs[0]
	ensureFun(f)
	if f.Ext || f.Suspend || len(f.TypeParams) > 0 || f.Ret.K == types.Invalid {
		return types.InvalidType, false
	}
	var ps []types.Type
	for _, q := range f.Params {
		if q.Vararg {
			return types.InvalidType, false
		}
		ps = append(ps, q.Type)
	}
	return c.refFunType(f, ps, f.Ret), true // a composable's is composable
}

// unitResult returns the result r of a call of a function whose declared
// result is decl: a nullable or platform type parameter, V? or a Java
// method's V, that is Unit is the type of kotlin.Unit or null, Unit?,
// whose value the call keeps.
func (c *Checker) unitResult(decl, r types.Type) types.Type {
	if r.K != types.Unit || !decl.IsParam() || !decl.N {
		return r
	}
	u := c.u.ext.class("kotlin/Unit")
	if u == nil {
		return r
	}
	if decl.P {
		return types.ClassType(u).Platform()
	}
	return types.ClassType(u).Nullable()
}

// varLowersOnly returns the variable of sys that t mentions whose lower
// bounds are all variables that have no type yet: those of sys without a
// proper lower bound, or a builder's that other variables bound from
// below, which can't be fixed on demand.
func (c *Checker) varLowersOnly(sys *system, t types.Type) *tvar {
	busy := map[*tvar]bool{}
	var typed func(b types.Type) bool
	typed = func(b types.Type) bool {
		switch {
		case sys.proper(b):
			return true
		case c.stub(b.Flex()) != nil:
			// A builder's variable that nothing bounds from below yet
			// isn't one: its call is checked as before.
			r, v := c.stub(b.Flex()), b.Flex().Param()
			_, ok := r.semiFix(v)
			return ok || !r.hasLower(v)
		case !sys.isVar(b):
			return true // a type with variables in it, List<U>
		}
		tv := sys.byVar[b.Flex().Param()]
		if tv == nil || tv.fixed || len(tv.lits) > 0 {
			return true
		}
		if busy[tv] {
			return false
		}
		busy[tv] = true
		return slices.ContainsFunc(tv.lower, typed)
	}
	var only *tvar
	sys.apply(t).Has(func(u types.Type) bool {
		if u.K != types.TypeVar {
			return false
		}
		tv := sys.byVar[u.Param()]
		if tv != nil && !tv.fixed && len(tv.lits) == 0 && len(tv.lower) > 0 && !slices.ContainsFunc(tv.lower, typed) {
			only = tv
		}
		return only != nil
	})
	return only
}

// byLambdaResult chooses among equally specific candidates that differ in
// the result type of a lambda argument's parameter, as Kotlin does for the
// standard library's functions marked @OverloadResolutionByLambdaReturnType,
// such as maxOf and sumOf: the lambda is checked first, with the parameter
// types all candidates give it, and the candidates whose result type it
// doesn't fit are dropped. The lambda isn't checked again.
func (c *Checker) byLambdaResult(x *syntax.Call, match []*candidate) *candidate {
	li := -1
	for i, a := range x.Args {
		if _, ok := a.(*syntax.Lambda); ok {
			if li >= 0 {
				return nil
			}
			li = i
		}
	}
	if li < 0 || !slices.ContainsFunc(match, func(cd *candidate) bool { return !sourceNotByLambdaResult(cd.f) }) {
		return nil
	}
	l := x.Args[li].(*syntax.Lambda)
	var params []types.Type
	inl := true
	// Each candidate's system with the lambda's input types fixed, as K2
	// fixes them in the candidate's own system before checking the
	// lambda: the chosen candidate keeps them, so that an expected type
	// checked later doesn't change them (T of debounce { 3 } for an
	// Inv<Int> receiver stays Int, and an Inv<Any> expected is a
	// mismatch).
	fixed := make([]*system, len(match))
	for k, cd := range match {
		sys := cd.sys.clone()
		fixed[k] = sys
		ps, _, ok := funcParts(sys.apply(cd.params[li]))
		if !ok {
			return nil
		}
		n := len(sys.errs)
		semi := map[int]bool{}
		for i, p := range ps {
			if tv := c.varLowersOnly(sys, p); tv != nil {
				// As in K2, a variable whose lower bounds are only other
				// variables, of no type yet, has no type to check the
				// lambda with: the call is ambiguous, unless a variable
				// bounds it from above, which it is semi-fixed to.
				up := slices.IndexFunc(tv.upper, func(b types.Type) bool { return sys.isVar(b) || c.stub(b.Flex()) != nil })
				if up < 0 || sys.apply(p) != types.VarType(tv.v) {
					return nil
				}
				ps[i], semi[i] = tv.upper[up], true
				continue
			}
			sys.fixVarsIn(p)
		}
		if len(sys.errs) > n {
			// As in K2, a lambda whose parameter types need its body to
			// infer, as a builder's MutableList<E1> receiver, doesn't
			// choose: buildL { add(""); "" } is ambiguous.
			return nil
		}
		for i := range ps {
			if semi[i] {
				continue
			}
			if ps[i] = sys.final(ps[i]); ps[i].K == types.Invalid {
				return nil
			}
		}
		if k == 0 {
			params = ps
		} else if !slices.Equal(ps, params) {
			return nil
		}
		if d := syntax.SourceInline(cd.f); d != nil {
			i := cd.paramIndex(li)
			inl = inl && i >= 0 && i < len(d.Inlinable) && d.Inlinable[i]
			continue
		}
		b, err := inlineBody(cd.f, cd.omitted(len(x.Args)) > 0)
		inl = inl && err == nil && b != nil && inlinable(cd.f, b, cd.paramIndex(li))
	}
	if inl {
		for _, cd := range match {
			if d := syntax.SourceInline(cd.f); d != nil {
				c.markSourceInline(l, cd.f, d, cd.paramIndex(li))
				continue
			}
			b, _ := inlineBody(cd.f, cd.omitted(len(x.Args)) > 0)
			c.markInline(l, cd.f, b, cd.paramIndex(li), nil)
		}
	}
	if cd := c.byLambdaResultClass(l, li, match, params); cd != nil {
		// As K2, the candidate keeps its lambda's input types fixed.
		cp := *cd
		cp.sys = fixed[slices.Index(match, cd)]
		return &cp
	}
	c.resultChecked = l
	// As K2, the lambda is checked once, against the first candidate's
	// function type: where that returns Unit, the lambda's last
	// expression is coerced to it, and the candidates that don't return
	// Unit don't fit (submit { "" } of submit(() -> Unit) declared
	// before submit(() -> String) is the first).
	ret := noWant
	if _, r0, ok := funcParts(fixed[0].apply(match[0].params[li])); ok && r0.K == types.Unit && !r0.N {
		ret = r0
	}
	_, bt, _ := c.checkLambda(l, lambdaWant{params: params, known: true, recv: match[0].params[li].Flex().E, ctx: match[0].params[li].Flex().Contexts(), suspend: isSuspendFunc(match[0].params[li]), composable: isComposableFunc(match[0].params[li]), ret: ret})
	if bt.K == types.Invalid {
		// A result of an error type fits every candidate to K2, which
		// then chooses the one not marked, whose variables the lambda
		// doesn't infer: seq.flatMap { it.unresolved } is Sequence's
		// flatMap, its R uninferred, not ambiguous
		// (resolve/redCodeInOverloadByLambdaReturnTypeLambda.kt).
		var plain []*candidate
		for k, cd := range match {
			if !markedByLambdaResult(cd.f) {
				cp := *cd
				cp.sys = fixed[k]
				plain = append(plain, &cp)
			}
		}
		if len(plain) == 1 && len(plain) < len(match) {
			c.checked[l] = bt
			return plain[0]
		}
		return nil
	}
	var fit []*candidate
	byLit := map[*candidate]bool{}
	for k, cd := range match {
		_, r, _ := funcParts(cd.params[li])
		try := &candidate{callee: cd.callee, sub: cd.sub, params: cd.params, sys: fixed[k].clone(), sams: cd.sams, susps: cd.susps}
		if lit := resultLit(l); lit != nil && !r.HasVars() && fitsLit(lit, r) {
			// An integer literal is of the type expected, if it fits:
			// debounce { 0 } for a (T) -> Long.
			fit = append(fit, try)
			byLit[try] = true
			continue
		}
		if r.K == types.Unit && !r.N {
			// Its lambda's result is coerced to Unit: it fits, whatever
			// the lambda returns, as in K2.
			fit = append(fit, try)
			continue
		}
		try.sys.sub(bt, r)
		if try.sys.ok && c.withinBounds(try) {
			fit = append(fit, try)
		}
	}
	if len(fit) == 0 {
		// As K2, a lambda whose result fits none chooses the one candidate
		// not marked, if there is one, whose lambda is then checked
		// against it: flatMap { if (b) listOf("") else null } is
		// Iterable's flatMap, whose lambda returns a List<String>?.
		var plain []*candidate
		for _, cd := range match {
			if !markedByLambdaResult(cd.f) {
				plain = append(plain, cd)
			}
		}
		if len(plain) == 1 {
			if _, r, ok := funcParts(plain[0].params[li]); ok && r.Flex().IsFunc() && resultLambda(l) != nil {
				// The lambda that l returns was analyzed with l: K2
				// doesn't analyze it again for the function type the
				// candidate expects of it, and can't infer its parameter
				// (subAtomAlreadyInitialized2.kt). Where the candidate
				// expects another type, as flatMap's Iterable<R>, it is
				// the mismatch it was (subAtomAlreadyInitialized.kt).
				rl := resultLambda(l)
				if c.subAtoms == nil {
					c.subAtoms = map[*syntax.Lambda]bool{}
				}
				c.subAtoms[rl] = true
			}
			return plain[0]
		}
	}
	var maximal []*candidate
	for _, cd := range fit {
		if c.mostSpecific(cd, fit, x.Args) {
			maximal = append(maximal, cd)
		}
	}
	if len(maximal) != 1 {
		// As K2, of the candidates the lambda's result fits, none more
		// specific, the one not marked: foo { c } for a C : A, B is
		// foo(() -> B), not @OverloadResolutionByLambdaReturnType's
		// foo(() -> A).
		from := maximal
		if len(from) == 0 {
			from = fit
		}
		maximal = slices.DeleteFunc(slices.Clone(from), func(cd *candidate) bool { return markedByLambdaResult(cd.f) })
	}
	if len(maximal) != 1 {
		return nil
	}
	if !byLit[maximal[0]] {
		c.checked[l] = bt // else checked again, its literal of the type expected
	}
	return maximal[0]
}

// sourceNotByLambdaResult reports whether f is a function of the program
// not marked @OverloadResolutionByLambdaReturnType. A lambda's result
// chooses only between overloads one of which is marked: e {} for
// e(block: () -> String) and e(block: () -> Unit) is ambiguous. A library
// function's mark isn't read: those of the standard library that a
// lambda's result chooses between are marked.
func sourceNotByLambdaResult(f *types.FunSym) bool {
	d, ok := f.Decl.(*syntax.FunDecl)
	return ok && d.Find("", "OverloadResolutionByLambdaReturnType") == nil && d.Find("", "kotlin.OverloadResolutionByLambdaReturnType") == nil
}

// markedByLambdaResult reports whether f is marked
// @OverloadResolutionByLambdaReturnType: in the program, or in its class
// file, whose annotations a function of the class path keeps.
func markedByLambdaResult(f *types.FunSym) bool {
	if d, ok := f.Decl.(*syntax.FunDecl); ok {
		return d.Find("", "OverloadResolutionByLambdaReturnType") != nil || d.Find("", "kotlin.OverloadResolutionByLambdaReturnType") != nil
	}
	return slices.Contains(f.Annotations, "Lkotlin/OverloadResolutionByLambdaReturnType;")
}

// branchesClass returns the class of the calls the branches of e, an if
// or a when with an else in lambda l, end in, if they are all calls of
// functions l doesn't declare, without lambdas, whose results are of the
// same class.
func (c *Checker) branchesClass(l *syntax.Lambda, e syntax.Expr) *types.ClassSym {
	var bodies []*syntax.Block
	switch e := e.(type) {
	case *syntax.If:
		bodies = []*syntax.Block{e.Then, e.Else}
	case *syntax.When:
		for _, b := range e.Branches {
			bodies = append(bodies, b.Body)
		}
	}
	var cls *types.ClassSym
	for _, b := range bodies {
		if b == nil || len(b.Stmts) == 0 {
			return nil
		}
		es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt)
		if !ok {
			return nil
		}
		call, ok := es.X.(*syntax.Call)
		if !ok || hasLambda(call.Args) {
			return nil
		}
		fn, ok := call.Fun.(*syntax.Ident)
		if !ok || declaredIn(l)[fn.Name] {
			return nil
		}
		bc := c.peekClass(call)
		if bc == nil || cls != nil && bc != cls {
			return nil
		}
		cls = bc
	}
	return cls
}

// byLambdaResultClass chooses among the candidates of byLambdaResult
// without checking lambda l, argument li, whose parameters have types
// params, when the call it ends with has a result whose class is known
// without checking it, and only one candidate's lambda result is of a
// superclass: flatMap { s -> s.all() } for an all that returns a List
// is the Iterable one, not the Sequence one. The lambda is then checked
// once, after the candidate is chosen, so that a generic call it ends
// with can be inferred with the call's other constraints.
// resultLit returns the integer literal lambda l's body ends with, if it
// does.
func resultLit(l *syntax.Lambda) *syntax.IntLit {
	n := len(l.Body.Stmts)
	if n == 0 {
		return nil
	}
	es, ok := l.Body.Stmts[n-1].(*syntax.ExprStmt)
	if !ok {
		return nil
	}
	lit, _ := es.X.(*syntax.IntLit)
	return lit
}

func (c *Checker) byLambdaResultClass(l *syntax.Lambda, li int, match []*candidate, params []types.Type) *candidate {
	n := len(l.Body.Stmts)
	if n == 0 {
		return nil
	}
	es, ok := l.Body.Stmts[n-1].(*syntax.ExprStmt)
	if !ok {
		return nil
	}
	var cls *types.ClassSym
	if branchValue(es.X) {
		// Branches that end in calls of the same class: setOf() in
		// flatMapTo(dest) { if (b) setOf() else setOf() }.
		cls = c.branchesClass(l, es.X)
		if cls == nil {
			return nil
		}
	}
	call, ok := es.X.(*syntax.Call)
	if cls == nil && (!ok || hasLambda(call.Args)) {
		return nil
	}
	var fn syntax.Expr
	if cls == nil {
		fn = call.Fun
	}
	switch fn := fn.(type) {
	case *syntax.Ident:
		if declaredIn(l)[fn.Name] {
			return nil
		}
		cls = c.peekClass(call)
	case *syntax.Member:
		// A member of one of the lambda's parameters: s.all().
		recv, ok := fn.X.(*syntax.Ident)
		if !ok || fn.Safe {
			return nil
		}
		var rt types.Type
		switch {
		case !l.Arrow && recv.Name == "it" && len(params) == 1:
			rt = params[0]
		case l.Arrow:
			for i, p := range l.Params {
				if p.Name == recv.Name && len(p.Names) == 0 && i < len(params) {
					rt = params[i]
				}
			}
		}
		if rt.K == types.Invalid || rt.HasVars() {
			return nil
		}
		cls = c.memberResultClass(rt.Flex().NonNull(), fn.Name)
	}
	if cls == nil {
		return nil
	}
	var fit []*candidate
	for _, cd := range match {
		if cd.params[li].Flex().E {
			return nil // a receiver's members may be called
		}
		_, r, ok := funcParts(cd.params[li])
		if !ok || r.K != types.Class {
			return nil
		}
		if cls.IsSubclassOf(r.C) {
			fit = append(fit, cd)
		}
	}
	if len(fit) != 1 {
		return nil
	}
	return fit[0]
}

// memberResultClass returns the class that every method name of a
// receiver of type rt returns, or nil.
func (c *Checker) memberResultClass(rt types.Type, name string) *types.ClassSym {
	cls := c.classOf(rt)
	if cls == nil {
		return nil
	}
	var out *types.ClassSym
	for _, f := range c.javaMethods(cls, name) {
		ensureFun(f)
		if !f.Resolved || f.Ret.K != types.Class || out != nil && f.Ret.C != out {
			return nil
		}
		out = f.Ret.C
	}
	return out
}

// soleResult returns the result type of the only candidate of cands, a
// call to which takes its arguments wrongly, if it doesn't depend on
// type parameters, or the error type. As K2 resolves such a call to its
// one candidate, the call has its type all the same, for the code
// around it: val s: String = foo(1, zz = 2) is a mismatch too, and
// run { foo() } is no less an Int.
func soleResult(cands []callee) types.Type {
	var only *callee
	for i := range cands {
		if cands[i].f.Hidden {
			continue
		}
		if only != nil {
			return types.InvalidType
		}
		only = &cands[i]
	}
	if only == nil {
		return types.InvalidType
	}
	// A generic one's too, if its result doesn't depend on them: h(1) of
	// fun <T> h() is a Unit.
	f := only.f
	if len(only.tparams) > 0 {
		// Not of one whose type is being inferred, which only a call that
		// resolves to it is a recursive problem of.
		peekFun(f)
	} else {
		ensureFun(f)
	}
	if !f.Resolved {
		return types.InvalidType
	}
	t := f.Ret
	if len(only.recv) > 0 {
		t = only.recv.Apply(t)
	}
	if t.K == types.Invalid || t.HasParams() || t.HasVars() {
		return types.InvalidType
	}
	return t
}

// arityError reports call x, of the function name, that no candidate of
// cands takes its number of arguments. As kotlinc, the arguments none of
// them has a place for are reported where they are if there is one
// candidate: each one too many (TOO_MANY_ARGUMENTS), or a trailing lambda
// after a vararg's arguments (VARARG_OUTSIDE_PARENTHESES).
// The arguments before it are checked against their parameters, as
// kotlinc does (ARGUMENT_TYPE_MISMATCH), where their types are known.
func (c *Checker) arityError(x *syntax.Call, name string, cands []callee, want types.Type) {
	// At the callee, as kotlinc reports them: f of f(), q of t.q().
	at := calleePos(x)
	report := func(p syntax.Pos, diag string) {
		c.errorf(p, diag, "no function '%s' takes %d arguments", name, len(x.Args))
	}
	excess, vararg := excessArg(x, cands)
	if excess < 0 && len(x.Args) > 0 && syntax.IsInvalid(x.Args[len(x.Args)-1]) {
		// f(a, cut short by a syntax error: as kotlinc, whose
		// candidates aren't inapplicable to an argument of no type, the
		// arguments missing after it aren't reported. An empty argument
		// before others, f(, b), is an argument of no type, which
		// doesn't stop kotlinc reporting those missing after them.
		return
	}
	if len(cands) == 1 {
		// kotlinc resolves the call to its one candidate all the same,
		// which a suspend function's context must allow, and whose type
		// parameters must be as many as the type arguments.
		c.suspendCall(x.P, cands[0].f)
		if cl := cands[0]; len(x.TypeArgs) > 0 && len(cl.tparams) != len(x.TypeArgs) {
			if len(cl.tparams) == 0 {
				c.errorf(x.TypeArgs[0].P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "no type arguments expected for '%s'", name)
			} else {
				c.errorf(x.TypeArgs[0].P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s expected for '%s%s'", countArgs(len(cl.tparams)), name, types.TypeParamsString(cl.tparams))
			}
		}
	}
	switch {
	case len(cands) > 1:
		if cl := c.arityBest(x, cands); cl != nil {
			c.arityError(x, name, []callee{*cl}, want)
			return
		}
		if errorArg(x, c.args(x, nil)) {
			// g(c) of g(Int, Int) and g(String, Int), c unresolved: as
			// K2, whose candidates are all inapplicable to an argument of
			// the error type, the call isn't reported, its argument is.
			return
		}
		report(at, "NONE_APPLICABLE")
		// As K2's NONE_APPLICABLE, the errors every candidate has are
		// the call's too: bar() of bar(a: Any) and bar(a: Int).
		for _, p := range sharedMissing(x, cands) {
			c.errorf(at, "NO_VALUE_FOR_PARAMETER", "no value passed for parameter '%s'", p)
		}
		return
	case excess < 0:
		report(at, "NO_VALUE_FOR_PARAMETER")
		if cl := cands[0]; cl.given == nil {
			c.missingArgsUninferred(x, cl.f, cl.tparams, want.K != types.Invalid, nil)
		}
		// With type arguments as well, X<String> { "e" } of
		// X<V>(provider: () -> V, b: Boolean): a parameter of a type
		// parameter's type expects nothing here.
		if x.Names == nil && (len(x.TypeArgs) == 0 || len(x.TypeArgs) == len(cands[0].tparams)) {
			c.partialArgs(x, cands[0].f)
			return
		}
	case vararg:
		c.errorf(x.Args[excess].Pos(), "VARARG_OUTSIDE_PARENTHESES", "passing value as a vararg is only allowed inside a parenthesized argument list")
	default:
		for _, a := range x.Args[excess:] {
			p := a.Pos()
			if x.Infix && syntax.IsInvalid(a) {
				// C() f with its operand missing: as K2, at the call,
				// whose error expression has no place of its own.
				p = syntax.StartPos(x)
			}
			report(p, "TOO_MANY_ARGUMENTS") // as K2, each of them
		}
		f := cands[0].f
		// As K2, which resolves the call to its one candidate all the same:
		// C() f 1 of a fun <T> f() needs it infix, and infers no T.
		if fn, ok := x.Fun.(*syntax.Member); ok && x.Infix && !f.Infix {
			c.errorf(fn.P, "INFIX_MODIFIER_REQUIRED", "'infix' modifier is required on '%s'", fn.Name)
		}
		if cl := cands[0]; cl.given == nil {
			skip := map[int]bool{}
			for i := excess; i < len(x.Args); i++ {
				skip[i] = true
			}
			c.missingArgsUninferred(x, f, cl.tparams, want.K != types.Invalid, skip)
		}
		if _, ok := c.contextArgs(&cands[0], x); !ok {
			// As kotlinc, which resolves the call to its one candidate
			// all the same: test(A()) of context(c: A) fun test().
			c.noContextArg(x.Fun.Pos(), f)
		}
		for i := range x.Args {
			want := noWant
			if i < excess && !f.Params[i].Type.HasParams() {
				if _, lambda := x.Args[i].(*syntax.Lambda); !lambda {
					want = f.Params[i].Type
				}
			}
			t := c.argValue(&x.Args[i], want, nil)
			if want != noWant && t.K != types.Invalid && !c.subtype(t, want) {
				c.errorf(x.Args[i].Pos(), "ARGUMENT_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", t, want)
			}
			if i >= excess {
				c.untypedExcessParams(x.Args[i])
			}
		}
		return
	}
	c.args(x, nil)
}

// untypedExcessParams reports the parameters without types of a, if it is
// a lambda that no parameter takes, as K2: they have none.
func (c *Checker) untypedExcessParams(a syntax.Expr) {
	l, ok := a.(*syntax.Lambda)
	if !ok || !l.Arrow || l.Anon {
		return
	}
	for _, p := range l.Params {
		if p.Type == nil && p.Name != "_" && !strings.HasPrefix(p.Name, "<") {
			c.errorf(p.P, "CANNOT_INFER_VALUE_PARAMETER_TYPE", "cannot infer a type for this parameter. Please specify it explicitly.")
		}
	}
}

// errorArg reports whether an argument of x other than a lambda, whose
// types ts gives, is of the error type.
func errorArg(x *syntax.Call, ts []types.Type) bool {
	for i, t := range ts {
		if _, lambda := x.Args[i].(*syntax.Lambda); t.K == types.Invalid && !lambda {
			return true
		}
	}
	return false
}

// missingArgsUninferred reports, as K2's CANNOT_INFER_PARAMETER_TYPE, the
// type parameters tparams of call x of f, which misses arguments, that
// nothing the call has constrains: not its receiver, the arguments it's
// given but those of skip, nor, if expected, the type expected of its result, nor another
// such type parameter their bounds name: bar() of fun <E> bar(x: E).
// Where it can't tell, a parameter is constrained.
func (c *Checker) missingArgsUninferred(x *syntax.Call, f *types.FunSym, tparams []*types.TypeParamSym, expected bool, skip map[int]bool) {
	if len(x.TypeArgs) > 0 || len(tparams) == 0 || slices.ContainsFunc(x.Args, isSpread) {
		return
	}
	constrained := map[*types.TypeParamSym]bool{}
	mark := func(t types.Type) {
		t.Has(func(u types.Type) bool {
			if u.IsParam() {
				constrained[u.Param()] = true
			}
			return false
		})
	}
	if f.Ext {
		mark(f.Recv)
	}
	if expected {
		mark(f.Ret)
	}
	pi := 0
	for i := range x.Args {
		j := -1
		switch {
		case i < len(x.Names) && x.Names[i] != "":
			j = slices.IndexFunc(f.Params, func(p *types.VarSym) bool { return p.Name == x.Names[i] })
		case x.Trailing() && i == len(x.Args)-1:
			j = len(f.Params) - 1
		case pi < len(f.Params):
			j = pi
			if !f.Params[pi].Vararg {
				pi++
			}
		}
		if j < 0 {
			if skip[i] {
				continue // an argument too many, which has no parameter
			}
			return
		}
		if !skip[i] {
			mark(f.Params[j].Type)
		}
	}
	for again := true; again; {
		again = false
		for _, tp := range tparams {
			if constrained[tp] {
				continue
			}
			for _, b := range tp.Bounds {
				if b.Has(func(u types.Type) bool { return u.IsParam() && u.Param() != tp && constrained[u.Param()] }) {
					constrained[tp], again = true, true
					break
				}
			}
		}
	}
	for _, tp := range tparams {
		if !constrained[tp] {
			c.errorf(calleePos(x), "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", tp.Name)
		}
	}
}

// positionalArgs reports whether call x passes its arguments by their
// positions alone, which arityBest and sharedMissing map to its
// candidates' parameters.
func positionalArgs(x *syntax.Call) bool {
	return x.Names == nil && !x.Recv && !x.Trailing() && !slices.ContainsFunc(x.Args, isSpread)
}

// arityBest returns the candidate whose errors a call none of the plain
// candidates cands take as many arguments of reports, if there is one, as
// K2's reduceCandidates: the most specific by the parameters the
// arguments map to, where all map as many. bar(1, 2) of bar(a: Any) and
// bar(a: Int) is bar(Int)'s TOO_MANY_ARGUMENTS.
func (c *Checker) arityBest(x *syntax.Call, cands []callee) *callee {
	if !positionalArgs(x) {
		return nil
	}
	m := -1
	for _, cl := range cands {
		if len(cl.tparams) > 0 || cl.usesVararg() || cl.f.Hidden {
			return nil
		}
		n := min(len(x.Args), len(cl.f.Params))
		if m >= 0 && n != m {
			return nil
		}
		m = n
	}
	var best *callee
	for k := range cands {
		f := &cands[k]
		maximal := true
		for _, g := range cands {
			for i := range m {
				if !c.subtype(f.f.Params[i].Type, g.f.Params[i].Type) {
					maximal = false
				}
			}
		}
		if maximal {
			if best != nil {
				return nil
			}
			best = f
		}
	}
	return best
}

// sharedMissing returns the names of the parameters that every one of
// the candidates of call x lacks an argument for.
func sharedMissing(x *syntax.Call, cands []callee) []string {
	if !positionalArgs(x) {
		return nil
	}
	var shared []string
	for k, cl := range cands {
		var missing []string
		for _, p := range cl.f.Params[min(len(x.Args), len(cl.f.Params)):] {
			if !p.Default && !p.Vararg {
				missing = append(missing, p.Name)
			}
		}
		if k == 0 {
			shared = missing
		} else {
			shared = slices.DeleteFunc(shared, func(n string) bool { return !slices.Contains(missing, n) })
		}
	}
	return shared
}

// partialArgs checks the arguments of call x, too few for f, against the
// parameters they map to, as kotlinc does besides NO_VALUE_FOR_PARAMETER:
// in order, a vararg taking the rest, and a trailing lambda the last
// parameter. Those of types of f's type parameters aren't checked.
func (c *Checker) partialArgs(x *syntax.Call, f *types.FunSym) {
	ps := f.Params
	pi := 0
	for i := range x.Args {
		j := -1
		switch {
		case x.Trailing() && i == len(x.Args)-1:
			j = len(ps) - 1
		case pi < len(ps):
			j = pi
			if !ps[pi].Vararg {
				pi++
			}
		}
		want := noWant
		if j >= 0 && !ps[j].Type.HasParams() && ps[j].Type.K != types.Invalid && !isSpread(x.Args[i]) {
			want = ps[j].Type
			if ps[j].Vararg {
				want = types.VarargElem(want)
			}
		}
		c.mappedArg(x, i, want)
	}
}

// newLineLambdaExcess reports whether call x's trailing lambda, on a new
// line, is the only argument that no candidate of cands has a place for:
// kotlinc reports it (UNEXPECTED_TRAILING_LAMBDA_ON_A_NEW_LINE) and
// resolves the call without it.
func newLineLambdaExcess(x *syntax.Call, cands []callee) bool {
	excess, vararg := excessArg(x, cands)
	return excess == len(x.Args)-1 && !vararg // a vararg's is reported as such
}

// excessArg returns the index of the first argument of call x, which no
// candidate of cands takes, that none of them has a place for, and
// whether it is a trailing lambda after a vararg's arguments; -1 if
// that isn't known: with named or spread arguments, a receiver among
// them (r.(f)(b)), or a vararg that takes any number.
func excessArg(x *syntax.Call, cands []callee) (int, bool) {
	if x.Names != nil || x.Recv || slices.ContainsFunc(x.Args, isSpread) {
		return -1, false
	}
	last := len(x.Args) - 1
	lambda := x.Trailing() && last >= 0
	excess, vararg := 0, false
	for _, cl := range cands {
		n := len(cl.f.Params)
		if i := slices.IndexFunc(cl.f.Params, func(q *types.VarSym) bool { return q.Vararg }); i >= 0 {
			if !lambda || i < n-1 {
				return -1, false
			}
			n, vararg = last, true // all but the lambda
		}
		excess = max(excess, n)
	}
	if excess > last {
		return -1, false
	}
	return excess, vararg && excess == last
}

// nonVarargSpreads returns the arguments of call x that a candidate
// takes, once they aren't spread, by parameters that aren't varargs:
// f(*1, "2") for f(x: Int, vararg a: String).
func nonVarargSpreads(x *syntax.Call, cands []callee) []int {
	if !slices.ContainsFunc(x.Args, isSpread) {
		return nil
	}
	plain := *x
	plain.Args = make([]syntax.Expr, len(x.Args))
	for i, a := range x.Args {
		if s, ok := a.(*syntax.Spread); ok {
			a = s.X
		}
		plain.Args[i] = a
	}
	for _, cl := range cands {
		amap, ok := mapArgs(cl.f, &plain)
		if !ok {
			continue
		}
		var drop []int
		for i, a := range x.Args {
			j := i
			if amap != nil {
				j = amap[i]
			}
			if isSpread(a) && j >= 0 && j < len(cl.f.Params) && !cl.f.Params[j].Vararg {
				drop = append(drop, i)
			}
		}
		if len(drop) > 0 {
			return drop
		}
	}
	return nil
}

// spreadMisplaced reports whether a call spreads an array where none of
// the candidates takes a vararg.
func spreadMisplaced(x *syntax.Call, cands []callee) bool {
	spread := false
	for _, a := range x.Args {
		spread = spread || isSpread(a)
	}
	if !spread {
		return false
	}
	for _, cl := range cands {
		if cl.usesVararg() {
			return false
		}
	}
	return true
}

func anyGeneric(cs []callee) bool {
	for _, cl := range cs {
		if len(cl.tparams) > 0 || len(cl.recv) > 0 {
			return true
		}
	}
	return false
}

// resolvePlain resolves a call when no candidate is generic, without
// inference: arguments are checked against the parameter types.
func (c *Checker) resolvePlain(x *syntax.Call, cs []callee, want types.Type) types.Type {
	if len(cs) > 1 {
		// The candidates that the simple names that resolve only by
		// their parameters' types resolve for (see csrAtom): of one, it
		// is the call's.
		if kept, wants := c.csrPlainCandidates(x, cs); kept != nil {
			if len(kept) == 1 {
				return c.resolvePlain(x, kept, want)
			}
			cs = kept
			if c.csrArgWants == nil {
				c.csrArgWants = map[syntax.Expr]types.Type{}
			}
			for a, p := range wants {
				c.csrArgWants[a] = p
			}
		}
	}
	var best *callee
	if len(cs) == 1 {
		best = &cs[0]
		c.inlineCall(x, best) // before the lambdas are checked
		ts := c.args(x, best)
		c.samArgs(x, ts, func(i int) types.Type { return best.argType(i, x.Args) })
		for i, t := range ts {
			if ch, ok := x.Args[i].(*syntax.Checked); !ok || ch.SAM == nil {
				c.argAssignable(t, best.argType(i, x.Args), x, best, i)
			}
		}
		if best.ext.K != types.Invalid {
			n := len(c.errs)
			c.recvAssignable(best.ext, best.f.Recv, x.Fun.Pos())
			c.pclaRecvMismatch(x, best.ext, best.f.Recv, n)
			c.openRecvMismatch(x, best.ext, best.f.Recv, n)
		}
	} else {
		ts := c.args(x, nil)
		for _, t := range ts {
			if t.K == types.Invalid {
				return types.InvalidType
			}
		}
		// Integer literals are Int unless no candidate takes them as Int,
		// or one that takes them as a Long is the most specific, as above.
		match := c.plainApplicable(cs, x.Args, ts, false)
		if wide := c.plainApplicable(cs, x.Args, ts, true); len(match) == 0 || len(wide) > len(match) &&
			(slices.ContainsFunc(wide, func(cl *callee) bool { return c.plainMostSpecific(cl, wide, x.Args, ts) }) ||
				platformLitParams(match, wide, x.Args, func(cl *callee) *callee { return cl })) &&
			!slices.ContainsFunc(match, func(cl *callee) bool { return c.plainMostSpecific(cl, wide, x.Args, ts) }) {
			match = wide
		}
		match = notLowPriority(match, func(cl *callee) *callee { return cl })
		match = conventionModifiers(x, match, func(cl *callee) *callee { return cl })
		match = fewestKotlinJavaSAM(match, x.Args, func(cl *callee) *callee { return cl })
		var maximal []*callee
		for _, cl := range match {
			if c.plainMostSpecific(cl, match, x.Args, ts) {
				maximal = append(maximal, cl)
			}
		}
		if len(maximal) > 1 {
			c.origSAM = true
			var orig []*callee
			for _, cl := range maximal {
				if c.plainMostSpecific(cl, maximal, x.Args, ts) {
					orig = append(orig, cl)
				}
			}
			c.origSAM = false
			if len(orig) == 1 {
				maximal = orig
			}
		}
		if len(maximal) == 0 {
			if fewer, ok := fewestSAM(match, x.Args, func(cl *callee) *callee { return cl }); ok {
				for _, cl := range fewer {
					if c.plainMostSpecific(cl, fewer, x.Args, ts) {
						maximal = append(maximal, cl)
					}
				}
			}
		}
		if len(maximal) != 1 && len(match) > 1 && x == c.refBody {
			if i := c.byRefResultOf(len(match), func(i int) (*callee, types.Subst, bool) { return match[i], nil, len(match[i].tparams) == 0 }); i >= 0 {
				maximal = []*callee{match[i]}
			}
		}
		if len(maximal) != 1 && len(match) > 1 && x == c.refBody {
			if i := c.byRefWritten(len(match), func(i int) *callee { return match[i] }); i >= 0 {
				maximal = []*callee{match[i]}
			}
		}
		if len(maximal) != 1 && len(match) > 1 {
			// Those that convert fewer values to fun interfaces: foo(f) for
			// f: () -> Unit is foo(f: () -> Unit), not foo(r: KRunnable).
			from := maximal
			if len(from) == 0 {
				from = match
			}
			n := func(cl *callee) int { return c.plainConversions(cl, x.Args, ts) }
			least := slices.MinFunc(from, func(a, b *callee) int { return n(a) - n(b) })
			if fewer := slices.DeleteFunc(slices.Clone(from), func(cl *callee) bool { return n(cl) != n(least) }); len(fewer) < len(from) {
				maximal = maximal[:0]
				for _, cl := range fewer {
					if c.plainMostSpecific(cl, fewer, x.Args, ts) {
						maximal = append(maximal, cl)
					}
				}
			}
		}
		if i := preferred(len(maximal), x.Args, func(i int) *callee { return maximal[i] }); i >= 0 {
			best = maximal[i]
		}
		if best == nil && len(match) == 0 {
			if best = c.plainFailedBest(x, cs, ts); best != nil {
				// Its errors, as a single candidate's.
				for i, t := range ts {
					if ch, ok := x.Args[i].(*syntax.Checked); !ok || ch.SAM == nil {
						c.argAssignable(t, best.argType(i, x.Args), x, best, i)
					}
				}
				if best.ext.K != types.Invalid {
					c.recvAssignable(best.ext, best.f.Recv, x.Fun.Pos())
				}
			}
		}
		if best == nil {
			names := make([]string, len(ts))
			for i, t := range ts {
				names[i] = t.String()
			}
			if len(match) == 0 {
				c.errorf(x.P, "NONE_APPLICABLE", "none of the %d candidates for '%s' takes (%s)", len(cs), cs[0].f.Name, strings.Join(names, ", "))
				c.sharedArgMismatches(x, ts, len(cs), func(k int) (*callee, func(int) types.Type) {
					return &cs[k], func(i int) types.Type { return cs[k].argType(i, x.Args) }
				})
				c.unresolvedRefsOf(x)
			} else if c.modifierInapplicable(x, len(match), func(i int) *types.FunSym { return match[i].f }) {
			} else if c.refArgFailsAll(x, len(match), func(k, i int) types.Type { return match[k].argType(i, x.Args) }) {
				c.ambiguousLambdas(x)
			} else if c.dslImplicitCall(x) {
				// None applies without its DSL error (see resolve1's).
				c.errorf(x.P, "NONE_APPLICABLE", "none of the %d candidates for '%s' takes (%s)", len(match), cs[0].f.Name, strings.Join(names, ", "))
				c.ambiguousLambdas(x)
			} else {
				c.errorf(x.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "ambiguous call: %d candidates for '%s' take (%s)", len(match), cs[0].f.Name, strings.Join(names, ", "))
				c.ambiguities++
				c.pclaAmbiguous(ts)
				c.ambiguousLambdas(x)
				return errorNotNull // see resolve1
			}
			return types.InvalidType
		}
		for i, a := range x.Args {
			if lit, ok := a.(*syntax.IntLit); ok && fitsLit(lit, best.argType(i, x.Args)) {
				lit.T = best.argType(i, x.Args).NonNull()
			}
			if p := best.argType(i, x.Args); !c.subtype(ts[i], p) {
				if _, ok := c.suspendConstraint(nil, ts[i], p, a); ok {
					x.Args[i] = c.suspendConverted(a, p)
				}
			}
		}
		c.samArgs(x, ts, func(i int) types.Type { return best.argType(i, x.Args) })
	}
	f := best.f
	x.Sym, x.ArgMap = f, best.amap
	c.setDispatch(x, best)
	c.receiverShadowed(x, best)
	c.dslCall(x, best)
	c.setContexts(x, best, nil, nil)
	c.javaVariances(x, best, func(i int) types.Type { return best.argType(i, x.Args) })
	ensureFun(f)
	c.notNullCollArgs(x)
	c.recursiveCallOrRef(x, f)
	c.suspendFunCall(x, f)
	c.composeFunCall(x.P, f)
	if len(cs) > 1 {
		c.inlineCall(x, best)
	}
	for _, p := range f.Params {
		if p.Vararg {
			x.Vararg = p.Type
		}
	}
	if f.Name == "<init>" {
		return f.Owner.This()
	}
	return f.Ret
}

// argLambdaNarrows returns the smart casts, where call x starts, of the
// vars that the lambdas of its arguments but the last assign.
func (c *Checker) argLambdaNarrows(x *syntax.Call) map[*types.VarSym]types.Type {
	var was map[*types.VarSym]types.Type
	for _, a := range x.Args[:max(len(x.Args)-1, 0)] {
		for _, v := range c.watchedVars(innerLambdas(a)...) {
			if t := c.scope.narrowed(v); t != v.Type {
				if was == nil {
					was = map[*types.VarSym]types.Type{}
				}
				was[v] = t
			}
		}
	}
	return was
}

// argLambdaVars returns the vars that the lambdas nested in a call of
// argument a assign, whose smart casts the later arguments lose. Not
// those of a lambda that is a itself, which K2 analyzes after the
// arguments: x of foo(x.length, { x = "" }, x.length) is still a String.
func (c *Checker) argLambdaVars(a syntax.Expr) []*types.VarSym {
	if _, ok := a.(*syntax.Lambda); ok {
		return nil
	}
	return c.watchedVars(innerLambdas(a)...)
}

// markArgAssigned marks the vars that the lambdas nested in a call of
// argument a assign (see argAssigned), adding them to assigned. Not
// those of a lambda that is a itself, which K2 analyzes after the
// arguments too.
func (c *Checker) markArgAssigned(a syntax.Expr, assigned *[]*types.VarSym) {
	if _, ok := a.(*syntax.Lambda); ok {
		return
	}
	for _, v := range c.watchedVars(innerLambdas(a)...) {
		if c.argAssigned == nil {
			c.argAssigned = map[*types.VarSym]int{}
		}
		c.argAssigned[v]++
		*assigned = append(*assigned, v)
	}
}

// unmarkArgAssigned undoes markArgAssigned for the vars of assigned.
func (c *Checker) unmarkArgAssigned(assigned []*types.VarSym) {
	for _, v := range assigned {
		c.argAssigned[v]--
	}
}

// endUnstable ends, past a call, which has run its lambdas, the unstable
// smart casts of the vars of was its arguments' lambdas assign: x of
// f(g { x = null }, 1); x.length is a String?. Not those a lambda
// argument that may run at any time assigns, whose smart casts stay
// unstable (see checkLambda1): z of run3({ z = null }, {}); z.plus(1).
func (c *Checker) endUnstable(x *syntax.Call, was map[*types.VarSym]types.Type) {
	escaping := map[*types.VarSym]bool{}
	for _, a := range x.Args {
		if l, ok := a.(*syntax.Lambda); ok && !l.InPlace && (!l.Inline || l.Crossinline) {
			for _, v := range c.watchedVars(l.Body) {
				escaping[v] = true
			}
		}
	}
	for v := range was {
		if c.scope.narrowedUnstable(v).K != types.Invalid && !escaping[v] {
			c.scope.narrows = append(c.scope.narrows, narrow{sym: v, t: v.Type})
		}
	}
}

// nullableArgs returns ts with the nullable types made non-null, other
// than null's, and whether there were any: a candidate that takes these
// fails only by its arguments' nullability, which K2 ranks as UNSAFE_CALL,
// above other mismatches (ArgumentTypeMismatch's isMismatchDueToNullability).
func nullableArgs(ts []types.Type) ([]types.Type, bool) {
	var out []types.Type
	for i, t := range ts {
		if t.N && t.K != types.Nothing && t.K != types.Invalid {
			if out == nil {
				out = slices.Clone(ts)
			}
			out[i] = t.NonNull()
		}
	}
	return out, out != nil
}

// plainFailedBest returns the candidate whose errors a call none of the
// plain candidates cs take reports, if there is one, as K2's
// reduceCandidates: of the candidates grouped by their worst failure, the
// least bad group's most specific. Those that take the arguments but for
// their nullability are better than those that don't take the arguments,
// which are better than those that don't take the receiver: foo(nullX) of
// foo(String) and foo(Int) is foo(Int)'s argument mismatch, not
// NONE_APPLICABLE.
func (c *Checker) plainFailedBest(x *syntax.Call, cs []callee, ts []types.Type) *callee {
	args := x.Args
	var group []*callee
	if nn, ok := nullableArgs(ts); ok {
		group = c.plainApplicable(cs, args, nn, false)
	}
	if len(group) == 0 {
		for k := range cs {
			if cl := &cs[k]; cl.ext.K == types.Invalid || c.subtype(cl.ext, cl.f.Recv) {
				group = append(group, cl)
			}
		}
	}
	if len(group) == 0 {
		for k := range cs {
			group = append(group, &cs[k])
		}
	}
	if len(group) > 1 && slices.ContainsFunc(group, func(cl *callee) bool { return capturedParam(x, cl, cl.argType) }) {
		return nil
	}
	var maxes []*callee
	for _, cl := range group {
		if c.plainMostSpecific(cl, group, args, ts) {
			maxes = append(maxes, cl)
		}
	}
	maximal := exactMax(maxes, func(cl *callee) *callee { return cl })
	if maximal == nil && len(group) > 1 && !slices.ContainsFunc(group, func(cl *callee) bool { return cl.given == nil }) {
		// A delegation call's constructors, this(x, "") of
		// constructor(x: T1, y: T2) and constructor(x: T1, y: Int), whose
		// class's type parameters the call is given: K2 compares them as
		// the constructors' own, so the second is more specific.
		for _, cl := range group {
			if !slices.ContainsFunc(group, func(g *callee) bool { return !c.declaredMoreSpecific(cl, g, args) }) {
				if maximal != nil {
					return nil
				}
				maximal = cl
			}
		}
	}
	if maximal == nil && len(maxes) > 1 {
		// As K2, whose conflict resolver discriminates inapplicable
		// candidates as applicable ones: of f(a: Int) and f(a: Int, b:
		// Int = 2), f("") fails as the first, which leaves no parameter
		// to its default.
		if i := preferred(len(maxes), args, func(i int) *callee { return maxes[i] }); i >= 0 {
			maximal = maxes[i]
		}
	}
	return maximal
}

// failedBest is plainFailedBest of generic candidates.
func (c *Checker) failedBest(cs []*candidate, x *syntax.Call, ts []types.Type, partials []*system) *candidate {
	var group []*candidate
	for _, cd := range cs {
		// Only of parameters of proper types: an Int? for a T : Number
		// fails by the bound, which is K2's constraint error, not an
		// argument's mismatch.
		proper := slices.Clone(ts)
		for i, p := range cd.params {
			if p.HasVars() {
				proper[i] = types.InvalidType
			}
		}
		if nn, ok := nullableArgs(proper); ok {
			for i, t := range nn {
				if t.K == types.Invalid {
					nn[i] = ts[i]
				}
			}
			if len(c.applicable([]*candidate{cd}, x, nn, partials, false)) > 0 {
				group = append(group, cd)
			}
		}
	}
	if len(group) == 0 {
		for _, cd := range cs {
			if !c.recvFails(cd, x) {
				group = append(group, cd)
			}
		}
	}
	if len(group) == 0 {
		group = cs
	}
	if len(group) > 1 && slices.ContainsFunc(group, func(cd *candidate) bool {
		return capturedParam(x, &cd.callee, func(i int, _ []syntax.Expr) types.Type { return cd.params[i] })
	}) {
		return nil
	}
	var maxes []*candidate
	for _, cd := range group {
		if c.mostSpecific(cd, group, x.Args) {
			maxes = append(maxes, cd)
		}
	}
	if best := exactMax(maxes, func(cd *candidate) *callee { return &cd.callee }); best != nil {
		return best
	}
	// As K2, whose conflict resolver discriminates inapplicable
	// candidates as applicable ones: of f(a: Int) and f(a: Int, b: Int =
	// 2), f("") fails as the first, which leaves no parameter to its
	// default.
	if i := preferred(len(maxes), x.Args, func(i int) *callee { return &maxes[i].callee }); i >= 0 && len(maxes) > 1 {
		return maxes[i]
	}
	return nil
}

// sharedArgMismatches reports the argument mismatches that every one of
// the n candidates has for call x, of argument types ts, that none of
// them takes, cand(k) giving the k-th and its parameter type for an
// argument: as K2, whose NONE_APPLICABLE reports apart the diagnostics
// all its candidates share, the same argument's of the same expected
// type. s.indexOf(1, 1, 1) of indexOf(Char, Int, Boolean) and
// indexOf(String, Int, Boolean) is the last 1's mismatch too
// (testsWithJava21/hiddenInDeclaringMethods.kt). Not of a parameter
// whose type is still a variable's.
func (c *Checker) sharedArgMismatches(x *syntax.Call, ts []types.Type, n int, cand func(k int) (*callee, func(i int) types.Type)) {
	if n < 2 || len(c.pclaRuns) > 0 {
		return
	}
	var shared []*syntax.Error
	for k := range n {
		cl, param := cand(k)
		if cl.amap == nil && len(cl.f.Params) != len(x.Args) {
			return
		}
		m := len(c.errs)
		for i, t := range ts {
			switch a := x.Args[i].(type) {
			case *syntax.Lambda, *syntax.Checked:
				continue
			default:
				if p := param(i); t.K != types.Invalid && !syntax.IsInvalid(a) && !p.HasVars() && !p.HasParams() {
					c.argAssignable(t, p, x, cl, i)
				}
			}
		}
		var errs []*syntax.Error
		for _, e := range c.errs[m:] {
			if e.Name == "ARGUMENT_TYPE_MISMATCH" || e.Name == "NULL_FOR_NONNULL_TYPE" {
				errs = append(errs, e)
			}
		}
		c.errs = c.errs[:m]
		if k == 0 {
			shared = errs
			continue
		}
		shared = slices.DeleteFunc(shared, func(e *syntax.Error) bool {
			return !slices.ContainsFunc(errs, func(f *syntax.Error) bool { return f.Pos == e.Pos && f.Name == e.Name && f.Msg == e.Msg })
		})
	}
	c.errs = append(c.errs, shared...)
}

// exactMax returns the one of the maximally specific candidates maxes,
// or, of several, the only one without a vararg parameter, as K2's
// exactMaxWith: of qux(e: Int?) and qux(vararg es: Int?), qux(true) fails
// as the first. Otherwise none.
func exactMax[T any](maxes []T, cl func(T) *callee) T {
	var none T
	if len(maxes) == 1 {
		return maxes[0]
	}
	best, n := none, 0
	for _, m := range maxes {
		if !cl(m).usesVararg() {
			best, n = m, n+1
		}
	}
	if n != 1 {
		return none
	}
	return best
}

// declaredMoreSpecific reports whether f's declared parameter types for
// the arguments are at least as specific as g's, g's own and its given
// type parameters taking any type.
func (c *Checker) declaredMoreSpecific(f, g *callee, args []syntax.Expr) bool {
	for i := range args {
		fp, gp := f.argType(i, args), g.argType(i, args)
		if gp.K == types.TypeParam && !gp.N {
			if _, ok := g.given[gp.Param()]; ok || slices.Contains(g.tparams, gp.Param()) {
				continue
			}
		}
		if !c.subtype(fp, gp) {
			return false
		}
	}
	return true
}

// capturedParam reports whether candidate cl's parameter for an argument
// of call x is Nothing, as a type parameter its receiver's projection
// makes it: K2 compares the candidates by their declared parameter types,
// where no other type is more or less specific than the class's type
// parameter, so f("1") of an In<*> or an In<out String> is NONE_APPLICABLE
// for f(t: T) and f(t: Int).
func capturedParam(x *syntax.Call, cl *callee, param func(int, []syntax.Expr) types.Type) bool {
	for i := range x.Args {
		if p := param(i, x.Args); p.K == types.Nothing && !p.N {
			return true
		}
	}
	return false
}

// recvFails reports whether extension candidate cd can't take the
// receiver of call x.
func (c *Checker) recvFails(cd *candidate, x *syntax.Call) bool {
	if cd.ext.K == types.Invalid {
		return false
	}
	if errorArgRecv(cd.ext, cd.f.Recv, cd.f) {
		return true
	}
	s := cd.sys.clone()
	s.sub(c.platformRecv(x, cd.ext), cd.sub.ApplyIn(cd.f.Recv))
	return !s.ok
}

func (c *Checker) plainApplicable(cs []callee, args []syntax.Expr, ts []types.Type, longLits bool) []*callee {
	var out []*callee
	converts := map[*callee]bool{}
	for k := range cs {
		cl := &cs[k]
		ok := (cl.ext.K == types.Invalid || c.subtype(cl.ext, cl.f.Recv)) && !errorArgRecv(cl.ext, cl.f.Recv, cl.f)
		for i, t := range ts {
			if !ok {
				break
			}
			p := cl.argType(i, args)
			if lit, ok := args[i].(*syntax.IntLit); ok && longLits && fitsLit(lit, p) {
				continue
			}
			_, sam := c.samValue(t, p)
			ok = sam || c.subtype(t, p)
			if !ok {
				// A function value converted to a suspend function type:
				// g(p) of p: () -> String, for g(suspend () -> String).
				_, ok = c.suspendConstraint(nil, t, p, args[i])
				converts[cl] = converts[cl] || ok
			}
		}
		if ok {
			out = append(out, cl)
		}
	}
	// As in K2, those that convert no value to a suspend function type
	// come first: foo(f) of f: () -> Int is foo(() -> Int), not
	// foo(suspend () -> Int).
	if kept := slices.DeleteFunc(slices.Clone(out), func(cl *callee) bool { return converts[cl] }); len(kept) > 0 {
		out = kept
	}
	return out
}

func (c *Checker) plainMostSpecific(f *callee, cs []*callee, args []syntax.Expr, ts []types.Type) bool {
	for _, g := range cs {
		for i := range args {
			fa, ga := c.plainFunInterfaceView(f, i, args, ts), c.plainFunInterfaceView(g, i, args, ts)
			if boxedPrimitive(fa, ga) || enhancedBoxed(f, g, i, fa, ga) || !c.subtype(fa, ga) && !numberMoreSpecific(fa, ga) {
				return false
			}
		}
		if f.f.Ext && g.f.Ext && !c.subtype(f.f.Recv, g.f.Recv) {
			return false
		}
	}
	return true
}

// sharedFunParam returns the function type, without type variables, that
// every candidate takes for argument i, if they all do.
func (c *Checker) sharedFunParam(cs []*candidate, i int) (types.Type, bool) {
	p := cs[0].params[i]
	if p.HasVars() || !p.NonNull().IsFunc() {
		return types.InvalidType, false
	}
	for _, cd := range cs[1:] {
		if !c.sameType(cd.params[i], p) {
			return types.InvalidType, false
		}
	}
	return p, true
}

// platformRecv returns ext, the type of the receiver of extension call
// x, as the platform type the receiver has, if it has one: as in Kotlin,
// T of a T.checkType() on a Java String! is the String!, which takes
// null, though the call sees the receiver as non-null.
func (c *Checker) platformRecv(x *syntax.Call, ext types.Type) types.Type {
	m, ok := x.Fun.(*syntax.Member)
	if !ok || m.Safe || ext.P || ext.N {
		return ext
	}
	if xt := m.X.Type(); xt.P && c.sameType(xt.NonNull(), ext) {
		return xt
	}
	return ext
}

// constrain adds the constraints of a call's arguments to a candidate's
// system. If longLits, integer literals may be passed as Long.
func (c *Checker) constrain(cd *candidate, x *syntax.Call, ts []types.Type, partials []*system, longLits bool) {
	if cd.pre == nil && slices.ContainsFunc(x.Args, func(a syntax.Expr) bool { return castParamArg(a) != nil }) {
		cd.pre = cd.sys.clone()
	}
	if cd.sys.call == nil {
		cd.sys.call = x
	}
	for _, tv := range cd.sys.vars {
		if tv.call == nil {
			tv.call = x
			tv.warnBounds = tv.warnBounds || x == c.providing
		}
	}
	for _, p := range partials {
		cd.sys.merge(p.clone())
	}
	for _, r := range cd.cl {
		cd.sys.merge(r.sys.clone())
	}
	switch {
	case cd.f.Name == "<init>" && cd.f.Owner != nil:
		cd.sys.markInvRet(cd.sub.Apply(cd.f.Owner.This()))
	case len(cd.sys.vars) > 0 && !cd.f.InProgress:
		// Only a candidate with type variables needs its return type
		// here. Inferring it for the others, which K2 doesn't to find
		// the applicable ones, made a recursive problem of the function
		// being inferred, as kotlinpoet's
		// fun emitCode(s: String) = emitCode(CodeBlock.of(s)), and of
		// its overloads that call it back.
		ensureFun(cd.f)
		cd.sys.markInvRet(cd.sub.Apply(cd.f.Ret))
	}
	if cd.ext.K != types.Invalid {
		recv, want := c.platformRecv(x, cd.ext), cd.sub.ApplyIn(cd.f.Recv)
		if !cd.f.NoInferRecv || !want.HasVars() {
			// A @NoInfer receiver adds no constraint either.
			cd.sys.sub(recv, want)
			if errorArgRecv(cd.ext, cd.f.Recv, cd.f) {
				cd.sys.ok = false // see errorArgRecv
			}
			c.exactRecvArgs(cd, recv, want)
			c.recvOutOfBounds(cd.sys, want)
			recvNullableCapture(cd.sys, recv, want)
		}
	}
	for i, t := range ts {
		p := cd.params[i]
		if r, ok := cd.cl[i]; ok {
			t = r.t
		}
		if cd.param(i).NoInfer && p.HasVars() {
			// A @NoInfer parameter's argument adds no constraint, an
			// integer literal's neither: it is checked against the type
			// the others infer.
			continue
		}
		if p.K == types.TypeVar {
			if tv := cd.sys.byVar[p.Param()]; tv != nil && !tv.fixed {
				tv.args = append(tv.args, x.Args[i])
			}
		} else if p.HasVars() {
			for _, tv := range cd.sys.vars {
				if !tv.fixed && p.Has(func(u types.Type) bool { return u.K == types.TypeVar && u.Param() == tv.v }) {
					tv.argsIn = append(tv.argsIn, x.Args[i])
				}
			}
		}
		if lit, ok := x.Args[i].(*syntax.IntLit); ok && !lit.Long && !lit.Unsigned {
			if p.K == types.TypeVar && cd.sys.addLit(p, lit) {
				continue
			}
			if longLits && fitsLit(lit, p) {
				continue
			}
		}
		if lit := arithLit(x.Args[i]); lit != nil && p.K == types.TypeVar && cd.sys.addLit(p, lit) {
			continue
		}
		if ft, ok := c.suspendConstraint(cd, t, p, x.Args[i]); ok {
			if cd.susps == nil {
				cd.susps = map[int]bool{}
			}
			cd.susps[i] = true
			c.argSub(cd, i, t, ft)
			continue
		}
		if m, ft, ok := c.samConstraint(cd, t, p, x.Args[i]); ok && !c.ownParamArg(&cd.callee, x, i) {
			if cd.sams == nil {
				cd.sams = map[int]*types.FunSym{}
			}
			cd.sams[i] = m
			c.argSub(cd, i, t, ft)
			continue
		}
		if cd.typeArgParam(i, x.Args) {
			strict := cd.strictTypeArgParam(i, x.Args)
			cd.sys.typeArgs++
			if strict {
				cd.sys.strictArgs++
			}
			c.argSub(cd, i, t, p)
			cd.sys.typeArgs--
			if strict {
				cd.sys.strictArgs--
			}
			continue
		}
		if inProjected(t) {
			cd.sys.inArgs++
		}
		if c.plainArgs(x) {
			cd.sys.argParams++
			c.argSub(cd, i, t, p)
			cd.sys.argParams--
		} else {
			c.argSub(cd, i, t, p)
		}
		cd.sys.inArgs = 0
	}
	c.inferThrowableBounds(cd, x.Args)
	c.constrainContexts(cd, x)
}

// argSub adds to candidate cd's system the constraint of its argument i,
// of type t, for parameter type p. Of a candidate cd.isolate, an argument
// whose constraint doesn't hold adds none, as in K2, so that the others,
// and the type expected of the call, still infer its variables: T of
// g(inv, 1) for an A<Int> and g(i: A<T?>, b: T) is Int, and of doA(inv)
// for doA(i: A<T?>) none, which is CANNOT_INFER_PARAMETER_TYPE with the
// argument's mismatch (see failedArgs). Not an argument whose type has
// variables, a generic call's, whose constraints K2 adds once its own
// variables are fixed: generic(select(a, b)) for an Inv<A> a and Inv<B> b.
// Nor a Java type with projections or raw types, whose captures kc
// approximates. Nor in a delegate's operator call, whose failure is the
// delegate's.
func (c *Checker) argSub(cd *candidate, i int, t, p types.Type) {
	if cd.isolate && cd.sys.ok && cd.pre == nil && !p.HasVars() && !t.HasVars() && !t.P && len(cd.f.Contexts) > 0 {
		// One of a parameter with no variables neither, as K2 adds no
		// constraint for it: it is a mismatch, which argAssignable
		// reports, and the contexts still infer the variables (see
		// constrainContexts): bar2(true) for context(_: Box<T>)
		// bar2(e: Int?) under a Box<String>.
		snap := cd.sys.clone()
		if cd.sys.sub(t, p); !cd.sys.ok {
			*cd.sys = *snap
		}
		return
	}
	if !cd.isolate || !cd.sys.ok || cd.pre != nil || !p.HasVars() || t.HasVars() || t.P && projectedArgs(t) {
		cd.sys.sub(t, p)
		return
	}
	snap := cd.sys.clone()
	if cd.sys.sub(t, p); !cd.sys.ok {
		*cd.sys = *snap
		if cd.failedArgs == nil {
			cd.failedArgs = map[int]bool{}
		}
		cd.failedArgs[i] = true
	}
}

// projectedArgs reports whether type t has a projection or a raw type among
// its type arguments at any depth, which kc's captures of a Java type
// approximate.
func projectedArgs(t types.Type) bool {
	t = t.Flex()
	if t.K != types.Class {
		return false
	}
	if t.A == nil {
		return t.C != nil && len(t.C.TypeParams) > 0
	}
	return slices.ContainsFunc(t.A.List, func(a types.Arg) bool { return a.V != types.Inv || projectedArgs(a.T) })
}

// inProjected reports whether type t has an in projection among its own
// type arguments, which an argument of type t is a capture of.
func inProjected(t types.Type) bool {
	t = t.Flex()
	return t.K == types.Class && t.A != nil && slices.ContainsFunc(t.A.List, func(a types.Arg) bool { return a.V == types.In })
}

// typeArgParam reports whether the type of cd's parameter for argument
// i is given by the call's explicit type arguments (see tvar.typeArgUp).
func (cd *candidate) typeArgParam(i int, args []syntax.Expr) bool {
	return cd.explicit && slices.ContainsFunc(cd.tparams, func(tp *types.TypeParamSym) bool { return mentionsParam(cd.argType(i, args), tp) })
}

// notNullTypeArgParam reports whether the type of cd's parameter for
// argument i uses the type parameters the call's explicit type arguments
// give only made not null, T & Any: K2's constraints through those don't
// leave a null for a flexible type to decide a variable (see
// tvar.typeArgUp), so foo6<String>(JavaBox(null)) for a Java
// foo6(JavaBox<@NotNull T>) is a JavaBox<String>.
func (cd *candidate) notNullTypeArgParam(i int, args []syntax.Expr) bool {
	return !cd.argType(i, args).Has(func(u types.Type) bool {
		return u.IsParam() && !u.D && slices.Contains(cd.tparams, u.Param())
	})
}

// strictTypeArgParam reports whether the type of cd's parameter for
// argument i uses a type parameter the call's explicit type arguments give
// as a type that isn't flexible: a Kotlin function's, or a Java one's
// whose bound is annotated, not-null or nullable (see tvar.strictArg).
func (cd *candidate) strictTypeArgParam(i int, args []syntax.Expr) bool {
	return cd.typeArgParam(i, args) && cd.argType(i, args).Has(func(u types.Type) bool {
		return u.IsParam() && (!u.P || u.Param().JavaNullableBound) && slices.Contains(cd.tparams, u.Param())
	})
}

// constrainContexts adds the constraints of a candidate's context
// arguments, once its arguments' are in its system. As in kotlinc, an
// argument of a generic context parameter is chosen again then: the
// nearest implicit value that fits with the arguments' constraints, as
// for context(t: T) f(b: Box<T>), with A and B in scope, f(Box<A>())
// takes the A. Those of @NoInfer types are left to setContexts.
func (c *Checker) constrainContexts(cd *candidate, x *syntax.Call) {
	if len(cd.ctx) > 0 {
		cd.ctx = slices.Clone(cd.ctx) // the callee's, which other attempts share
	}
	for k, a := range cd.ctx {
		if a.noInfer {
			continue
		}
		want := cd.sub.ApplyIn(cd.f.Contexts[k].Type)
		if want.HasVars() {
			v, t, ok, amb := c.contextValue(x.P, func(t types.Type) bool {
				trial := cd.sys.clone()
				return c.contextFits(trial, t, want) && trial.litsFitUppers()
			})
			if ok {
				a = contextArg{x: v, t: t, ambiguous: amb}
				cd.ctx[k] = a
			} else if cd.sys.ok {
				cd.noCtx = true
			}
		}
		cd.sys.sub(a.t, want)
	}
}

// noFittingContext reports NO_CONTEXT_ARGUMENT for candidate cd, the one
// a call is checked against, when no implicit value fits one of its
// generic context parameters with its arguments' constraints (see
// constrainContexts): as K2, naming the first candidate whose contexts
// weren't found, noCtx, if one wasn't, else cd's own, as declared.
func (c *Checker) noFittingContext(x *syntax.Call, cd *candidate, noCtx *types.FunSym) {
	if !cd.noCtx {
		return
	}
	if noCtx == nil {
		noCtx = cd.f
	}
	c.noContextArg(x.P, noCtx)
}

// suspendConstraint reports whether argument a, of type t, is a function
// value that a candidate takes for a suspend function type p only by
// suspend conversion (see suspendConverted), and returns the function
// type it takes without it: () -> String for suspend () -> String.
func (c *Checker) suspendConstraint(cd *candidate, t, p types.Type, a syntax.Expr) (types.Type, bool) {
	pt := p.NonNull()
	switch a.(type) {
	case *syntax.Lambda, *syntax.Checked:
		return types.InvalidType, false
	}
	vt := t
	if t.K == types.TypeVar && cd != nil && p.HasVars() {
		// A generic call's result, as id(f)'s, by the function value
		// it is inferred from.
		if tv := cd.sys.byVar[t.Param()]; tv != nil && len(tv.lower) == 1 && !tv.fixed {
			vt = tv.lower[0]
		}
	}
	ft, _ := c.funcView(vt, pt.A.Len()-1)
	ft = ft.NonNull()
	if !pt.IsSuspendFunc() || !ft.IsFunc() || ft.C.Suspend || ft.C.Composable ||
		ft.A.Len() != pt.A.Len() || types.MayBeNull(vt) && !types.AcceptsNull(p) {
		return types.InvalidType, false
	}
	if p.HasVars() {
		if cd == nil {
			return types.InvalidType, false
		}
		// The conversion's constraint, as K2 adds it, when the type
		// itself doesn't fit: (Int) -> String for suspend (T) -> String
		// gives T := Int.
		trial := cd.sys.clone()
		if trial.sub(vt, p); trial.ok {
			return types.InvalidType, false
		}
	} else if !c.subtype(vt, c.unsuspended(p)) {
		return types.InvalidType, false // a () -> String? for a suspend () -> String
	}
	return c.unsuspended(p), true
}

// unsuspended returns suspend function type p without suspend: () ->
// String for suspend () -> String.
func (c *Checker) unsuspended(p types.Type) types.Type {
	pt := p.NonNull()
	ps := make([]types.Type, pt.A.Len()-1)
	for i := range ps {
		ps[i] = pt.A.List[i].T
	}
	plain := c.u.ext.funcs.Type(ps, pt.A.List[len(ps)].T)
	plain.E, plain.X = pt.E, pt.X
	if p.N {
		plain = plain.Nullable()
	}
	return plain
}

// suspendConverted converts function value a, of a function type that
// isn't suspend, to suspend function type pt, as kotlinc's suspend
// conversion does: a.let { f -> { x, y -> f(x, y) } }, with a suspend
// lambda of type pt, or a?.let for a nullable a.
func (c *Checker) suspendConverted(a syntax.Expr, pt types.Type) syntax.Expr {
	p := a.Pos()
	at := a.Type()
	fn := pt.NonNull()
	if ft, ok := c.funcView(at, fn.A.Len()-1); ok && at.Flex().NonNull().K == types.TypeParam {
		at = ft // a T : () -> Unit, as a () -> Unit
	}
	f := &syntax.Ident{Name: "$f"}
	f.P = p
	call := &syntax.Call{Fun: f}
	call.P = p
	inner := &syntax.Lambda{Arrow: true}
	inner.P = p
	for k := 0; k < fn.A.Len()-1; k++ {
		switch {
		case k < int(fn.X):
			// A context parameter, which the lambda names to pass it on.
			inner.AnonCtx = append(inner.AnonCtx, &syntax.Param{P: p, Name: refParam(k)})
		case k == int(fn.X) && fn.E:
			th := &syntax.This{}
			th.P = p
			call.Args = append(call.Args, th)
			continue
		default:
			inner.Params = append(inner.Params, &syntax.LambdaParam{P: p, Name: refParam(k)})
		}
		arg := &syntax.Ident{Name: refParam(k)}
		arg.P = p
		call.Args = append(call.Args, arg)
	}
	inner.Body = &syntax.Block{P: p, Stmts: []syntax.Stmt{&syntax.ExprStmt{X: call}}}
	outer := &syntax.Lambda{Arrow: true, Params: []*syntax.LambdaParam{{P: p, Name: "$f"}}}
	outer.P = p
	outer.Body = &syntax.Block{P: p, Stmts: []syntax.Stmt{&syntax.ExprStmt{X: inner}}}
	let := &syntax.Member{X: checked(a, at), Name: "let", Safe: types.MayBeNull(at)}
	let.P = p
	x := &syntax.Call{Fun: let, Args: []syntax.Expr{outer}}
	x.P = p
	c.expr(x, pt)
	return x
}

// samConstraint reports whether argument a, of type t, is a function
// value that a candidate takes for a fun interface p only by conversion
// (see samValue), and returns the interface's method and function type.
func (c *Checker) samConstraint(cd *candidate, t, p types.Type, a syntax.Expr) (*types.FunSym, types.Type, bool) {
	pt := p.NonNull()
	if _, call := a.(*syntax.Call); (call || branchValue(a)) && samInterface(pt) && cd.sys.lambdaTyped(t) {
		// As K2 (isCallWithGenericReturnTypeAndMatchingLambda), a generic
		// call whose result is the type of its own lambda, id { 1 }, is
		// converted as the lambda would be, and so is an if or a when
		// whose branches are lambdas.
		if m, ft := c.samTarget(pt); m != nil && !m.Composable && !m.Ext {
			return m, ft, true
		}
	}
	if _, ok := a.(*syntax.Lambda); ok || !samInterface(pt) || types.MayBeNull(t) && !types.AcceptsNull(p) {
		return nil, types.InvalidType, false
	}
	m, ft := c.samTarget(pt)
	if m == nil || m.Composable || m.Ext {
		return nil, types.InvalidType, false
	}
	vt, ok := c.funcView(t, len(m.Params))
	if !ok {
		return nil, types.InvalidType, false
	}
	if m.Suspend && vt.NonNull().IsFunc() && !vt.NonNull().C.Suspend {
		ft = c.unsuspended(ft) // converted to the suspend type too: see samConverted
	}
	trial := cd.sys.clone()
	if trial.sub(t, p); trial.ok {
		return nil, types.InvalidType, false
	}
	return m, ft, true
}

func (c *Checker) applicable(cs []*candidate, x *syntax.Call, ts []types.Type, partials []*system, longLits bool) []*candidate {
	var out []*candidate
	for _, cd := range cs {
		// Each attempt starts from a fresh copy of the candidate.
		if cd.clFailed {
			continue
		}
		try := &candidate{callee: cd.callee, sub: cd.sub, params: cd.params, sys: cd.sys.clone(), sams: cd.sams, susps: cd.susps,
			cl: cd.cl, base: cd.sys, longLits: longLits}
		mark := c.markStubCons()
		c.constrain(try, x, ts, partials, longLits)
		// What a candidate records doesn't count for the others: B<T>'s
		// make(vararg T) for make(listOf("a")) doesn't give T a List.
		try.stubCons = c.takeStubCons(mark)
		if try.sys.ok && try.sys.litsFitUppers() && c.lambdasFit(try, x) && c.withinBounds(try) {
			out = append(out, try)
		}
	}
	if len(cs) > 1 {
		// As in K2, among several candidates, one whose variable's upper
		// constraints have an empty intersection is inapplicable: S of
		// greater(x: Bar<in S>, t: T) for S : T would be Long & Bar<Long>.
		// As of Kotlin 2.5, only if another one is applicable: otherwise
		// it gets a warning, as a single one (kt52393).
		if kept := slices.DeleteFunc(slices.Clone(out), c.emptyUppers); len(kept) > 0 {
			out = kept
		}
	}
	return out
}

// emptyUppers reports whether a variable of candidate cd without lower
// constraints has upper constraints, its declared bounds among them,
// whose intersection is or may be empty (see emptyIntersection), as
// K2's CheckIncompatibleTypeVariableUpperBounds finds them. kc counts
// the declared bounds of the candidate's own variables and of the Java
// variables of its arguments' calls (see javaBound).
func (c *Checker) emptyUppers(cd *candidate) bool {
	s := cd.sys.clone()
	own := map[*types.TypeParamSym]bool{}
	for _, p := range cd.tparams {
		if v := cd.sub[p].T; v.K == types.TypeVar {
			own[v.Param()] = true
			for _, b := range v.Param().Bounds {
				s.sub(v, b)
			}
		}
	}
	// So does the declared bound of a Java variable of an argument's call
	// inferred with the candidate: println(J.v()) for <V extends
	// CharSequence> V v() takes no println(Int), only println(Any?).
	for _, tv := range s.vars {
		if own[tv.v] || tv.fixed {
			continue
		}
		if b, ok := s.javaBound(tv); ok {
			s.sub(types.VarType(tv.v), b)
		}
	}
	for _, tv := range s.vars {
		if tv.fixed || len(tv.lits) > 0 || slices.ContainsFunc(tv.lower, s.proper) {
			continue
		}
		var ups []types.Type
		seen := map[*tvar]bool{}
		var collect func(tv *tvar)
		collect = func(tv *tvar) {
			if seen[tv] {
				return
			}
			seen[tv] = true
			for _, u := range tv.upper {
				u = s.apply(u)
				if u.K == types.TypeVar {
					if uv := s.byVar[u.Param()]; uv != nil && !uv.fixed {
						collect(uv)
					}
					continue
				}
				if !u.HasVars() && (u.K == types.Class || u.IsParam() || isBuiltin(u)) {
					ups = append(ups, u)
				}
			}
		}
		collect(tv)
		for i := range ups {
			for _, u := range ups[i+1:] {
				if c.emptyIntersection(ups[i], u) || c.mayBeEmptyIntersection(ups[i], u) {
					return true
				}
			}
		}
	}
	return false
}

// withinBounds reports whether a candidate's type parameters can satisfy
// their bounds, given the arguments: R.contains(element) for R :
// ClosedRange<T> doesn't take an array. It checks a copy of the system,
// so the bounds don't take part in inference.
func (c *Checker) withinBounds(cd *candidate) bool {
	sys := cd.sys.clone()
	for _, p := range cd.tparams {
		v := cd.sub[p].T
		if v.K != types.TypeVar {
			continue
		}
		for _, b := range v.Param().Bounds {
			sys.sub(v, b)
		}
	}
	return sys.ok
}

// mostSpecific reports whether f is at least as specific as every other
// candidate, as Kotlin decides: g accepts f's parameters as arguments.
// f's own type parameters are kept as they are, g's are inferred.
func (c *Checker) mostSpecific(f *candidate, cs []*candidate, args []syntax.Expr) bool {
	// In a builder's lambda (see stubInference), comparing the
	// candidates' parameter types records nothing, and a stub is no
	// supertype of every type: make(it: Iterable<T>) is more specific
	// than make(vararg values: T) for make(listOf("a")) of a B<T>.
	saved, savedNum := c.stubs, c.numericSub
	c.stubs = nil
	c.numericSub = c.eagerLambdaAnalysis()
	defer func() { c.stubs, c.numericSub = saved, savedNum }()
	for _, g := range cs {
		if g == f {
			continue
		}
		sys := newSystem(c)
		sub := sys.fresh(g.tparams, g.recv, syntax.Pos{})
		// g's type parameters keep their bounds: T.use() for T :
		// Closeable is more specific than for T : AutoCloseable.
		for _, p := range g.tparams {
			v := sub[p].T
			for _, b := range v.Param().Bounds {
				sys.sub(v, b)
			}
		}
		for i := range args {
			fa, ga := f.recv.ApplyIn(f.argType(i, args)), sub.ApplyIn(g.argType(i, args))
			fa, ga = c.funInterfaceView(f, i, args, fa), c.funInterfaceView(g, i, args, ga)
			if boxedPrimitive(fa, ga) || enhancedBoxed(&f.callee, &g.callee, i, fa, ga) {
				return false
			}
			if numberMoreSpecific(fa, ga) {
				continue
			}
			sys.sub(fa, ga)
		}
		if f.f.Ext && g.f.Ext {
			// A member extension's receiver with its dispatch receiver's
			// type arguments, as its parameters: Raise<Error>'s
			// List<Box<Error, A>>.bindAll() is more specific than its
			// Iterable<Box<Error, A>>.bindAll().
			sys.sub(f.recv.ApplyIn(f.f.Recv), sub.ApplyIn(g.f.Recv))
		}
		if !sys.ok {
			return false
		}
	}
	return true
}

// plainConversions returns the number of arguments of candidate cl,
// of types ts, that convert to fun interfaces: lambdas or values.
func (c *Checker) plainConversions(cl *callee, args []syntax.Expr, ts []types.Type) int {
	n := cl.samArgs(args)
	for i, t := range ts {
		if _, lambda := args[i].(*syntax.Lambda); lambda || t.K == types.Invalid {
			continue
		}
		if p := cl.argType(i, args); !c.subtype(t, p) {
			if _, sam := c.samValue(t, p); sam {
				n++
			}
		}
	}
	return n
}

// plainFunInterfaceView is funInterfaceView for a candidate without
// type parameters, whose arguments have types ts.
func (c *Checker) plainFunInterfaceView(cl *callee, i int, args []syntax.Expr, ts []types.Type) types.Type {
	t := cl.argType(i, args)
	pt := t.Flex().NonNull()
	if c.origSAM || pt.K != types.Class || !pt.C.Fun && !javaSAMView(pt, args[i]) || pt.IsFunc() {
		return t
	}
	if _, lambda := args[i].(*syntax.Lambda); !lambda && (i >= len(ts) || ts[i].K == types.Invalid || c.subtype(ts[i], t)) {
		return t
	}
	if m, ft := c.samTarget(pt); m != nil && ft.K != types.Invalid {
		if t.P {
			return ft.Platform()
		}
		if t.N {
			return ft.Nullable()
		}
		return ft
	}
	return t
}

// fewestConversions returns the candidates among cs that convert the
// fewest arguments to fun interfaces, lambdas or values, and whether
// that leaves some out.
func fewestConversions(cs []*candidate, args []syntax.Expr) ([]*candidate, bool) {
	n := func(cd *candidate) int { return cd.samArgs(args) + len(cd.sams) }
	least := -1
	for _, cd := range cs {
		if k := n(cd); least < 0 || k < least {
			least = k
		}
	}
	out := slices.DeleteFunc(slices.Clone(cs), func(cd *candidate) bool { return n(cd) != least })
	return out, len(out) < len(cs)
}

// funInterfaceView returns parameter type t of candidate cd's i'th
// argument, or if it is a Kotlin fun interface the argument converts to,
// its function type: as in Kotlin, foo(i: Int, r: KRunnable) is more
// specific than foo(n: Number, f: () -> Unit) for foo(1, ::bar). So is a
// Java interface a lambda converts to: test(FObject) for test { }, whose
// (Any!) -> Unit is more specific than a test(Function1<Integer, Unit>).
// Unless c.origSAM, when candidates as specific as each other compare by
// the interfaces themselves, as K2 does: bar(Fn2<String, Object>) over
// bar(Fn<String, Object>).
func (c *Checker) funInterfaceView(cd *candidate, i int, args []syntax.Expr, t types.Type) types.Type {
	pt := t.Flex().NonNull()
	if c.origSAM || pt.K != types.Class || !pt.C.Fun && !javaSAMView(pt, args[i]) || pt.IsFunc() {
		return t
	}
	_, lambda := args[i].(*syntax.Lambda)
	if !lambda && cd.sams[i] == nil {
		return t
	}
	if m, ft := c.samTarget(pt); m != nil && ft.K != types.Invalid {
		if t.P {
			return ft.Platform()
		}
		if t.N {
			return ft.Nullable()
		}
		return ft
	}
	return t
}

// javaSAMView reports whether parameter type pt is a Java interface
// whose function type a lambda argument a compares by.
func javaSAMView(pt types.Type, a syntax.Expr) bool {
	l, lambda := a.(*syntax.Lambda)
	return lambda && l.Ref == nil && pt.C.Interface && pt.C.External && pt.C.KotlinName == "" && pt.C.Java == nil
}

// kotlinJavaSAMArgs returns the number of a call's lambdas that callee
// cl, a Kotlin function, converts to Java interfaces. As K2 resolves those
// for compatibility, they lose to the candidates that convert none: the
// generic bar(action: () -> T) for bar { foo() }, not bar(r: Runnable),
// and foo(m: Tom) for a fun interface Tom, not foo(j: Jerry).
func (cl *callee) kotlinJavaSAMArgs(args []syntax.Expr) int {
	if o := cl.f.Owner; o != nil && o.External && o.KotlinName == "" && o.Java == nil {
		return 0
	}
	n := 0
	for i, a := range args {
		if pt := cl.argType(i, args).Flex().NonNull(); pt.K == types.Class && !pt.IsFunc() && javaSAMView(pt, a) {
			n++
		}
	}
	return n
}

// fewestKotlinJavaSAM returns the candidates among cs that convert the
// fewest lambdas to Java interfaces as Kotlin functions (see
// kotlinJavaSAMArgs).
func fewestKotlinJavaSAM[C any](cs []C, args []syntax.Expr, cl func(C) *callee) []C {
	least := -1
	for _, c := range cs {
		if n := cl(c).kotlinJavaSAMArgs(args); least < 0 || n < least {
			least = n
		}
	}
	if least != 0 {
		return cs
	}
	return slices.DeleteFunc(slices.Clone(cs), func(c C) bool { return cl(c).kotlinJavaSAMArgs(args) != 0 })
}

// javaSAMValues returns the number of a call's arguments other than
// lambdas that candidate cd, a Kotlin function, converts to Java
// interfaces: b of a () -> Unit for foo(runnable: Runnable).
func (cd *candidate) javaSAMValues(args []syntax.Expr) int {
	if o := cd.f.Owner; o != nil && o.External && o.KotlinName == "" && o.Java == nil {
		return 0
	}
	n := 0
	for i, a := range args {
		if _, lambda := a.(*syntax.Lambda); lambda || cd.sams[i] == nil {
			continue
		}
		if pt := cd.argType(i, args).Flex().NonNull(); pt.K == types.Class && !pt.IsFunc() && pt.C.Interface && pt.C.External && pt.C.KotlinName == "" && pt.C.Java == nil {
			n++
		}
	}
	return n
}

// fewestJavaSAMValues returns the candidates among cs that convert no
// value to a Java interface (see javaSAMValues), if any does: with
// EagerLambdaAnalysis, foo(b) of a b: () -> Unit is the generic
// foo(action: () -> T), not foo(runnable: Runnable) or foo(s: Supplier<T>).
func fewestJavaSAMValues(cs []*candidate, args []syntax.Expr) []*candidate {
	none := slices.DeleteFunc(slices.Clone(cs), func(cd *candidate) bool { return cd.javaSAMValues(args) != 0 })
	if len(none) == 0 || len(none) == len(cs) {
		return cs
	}
	return none
}

// origSAMMaximal returns the most specific of candidates cs, all as
// specific as each other by the function types of the interfaces their
// lambdas convert to, by the interfaces themselves, if one is.
func (c *Checker) origSAMMaximal(cs []*candidate, args []syntax.Expr) []*candidate {
	c.origSAM = true
	defer func() { c.origSAM = false }()
	var out []*candidate
	for _, cd := range cs {
		if c.mostSpecific(cd, cs, args) {
			out = append(out, cd)
		}
	}
	return out
}

// nonGenericMaximal returns the most specific of the candidates without
// type parameters of their own, when none of cs is the most specific: as
// K2 discriminates generics then, a candidate that isn't generic is more
// specific than one that is, B.foo() than T.foo() for T : A, T : C on a
// D : B, C, though neither receiver is a subtype of the other.
func (c *Checker) nonGenericMaximal(cs []*candidate, args []syntax.Expr) []*candidate {
	for _, a := range args {
		if l, ok := a.(*syntax.Lambda); ok && l.Ref != nil {
			// A reference whose result a Runnable would drop is a
			// Callable<V>'s: schedule(this::flush, ...) (see byRefShape).
			return nil
		}
	}
	return c.nonGenericMaximalOf(cs, args)
}

// nonGenericMaximalOf is nonGenericMaximal whatever the arguments: once
// byRefShape tells nothing apart, foo(::bar) of foo<T>(x: (Int, T) ->
// Int) and foo(x: (String) -> Int), for an overloaded bar each takes one
// of, is the one that isn't generic.
func (c *Checker) nonGenericMaximalOf(cs []*candidate, args []syntax.Expr) []*candidate {
	var plain []*candidate
	for _, cd := range cs {
		if len(cd.f.TypeParams) == 0 {
			plain = append(plain, cd)
		}
	}
	if len(plain) == 0 || len(plain) == len(cs) {
		return nil
	}
	var out []*candidate
	for _, cd := range plain {
		if c.mostSpecific(cd, plain, args) {
			out = append(out, cd)
		}
	}
	return c.overriddenGiveWay(out)
}

// overriddenGiveWay drops the candidates among equally specific ones
// that another one, declared in a subclass of theirs with the same
// parameters, overrides: Kotlin sees only the override, as value class
// Tag's Int.ext(n) for the T.ext(n) of its supertype Ext<Int>, which
// dropOverridden keeps, as their JVM descriptors differ.
func (c *Checker) overriddenGiveWay(cs []*candidate) []*candidate {
	if len(cs) < 2 {
		return cs
	}
	var out []*candidate
	for _, f := range cs {
		if !slices.ContainsFunc(cs, func(g *candidate) bool { return c.overrides(g.f, f.f) }) {
			out = append(out, f)
		}
	}
	return out
}

// scopeMostSpecific returns those of candidates cs, members of a class
// and its superclasses that are as specific as each other with the
// receiver's type arguments (see mostSpecific), that are at least as
// specific as every other in the scope of the most derived class, as K2
// compares them: there B<V>'s take(value: V), which overrides nothing,
// is less specific than A<T, V>'s take(@NotNull V value), V & Any, for a
// B<V> : A<Any, V> and a b: B<Int>, though both take an Int. Only
// candidates without type parameters of their own are compared, all of
// whose arguments are positional; otherwise cs is returned.
func (c *Checker) scopeMostSpecific(cs []*candidate, args []syntax.Expr) []*candidate {
	var cls *types.ClassSym
	for _, cd := range cs {
		f := cd.f
		if f.Owner == nil || len(f.TypeParams) > 0 || f.Ext || len(f.Params) != len(args) || slices.ContainsFunc(f.Params, func(p *types.VarSym) bool { return p.Vararg }) {
			return cs
		}
		if cls == nil || f.Owner.IsSubclassOf(cls) {
			cls = f.Owner
		}
	}
	for _, cd := range cs {
		if !cls.IsSubclassOf(cd.f.Owner) {
			return cs
		}
	}
	this := cls.This()
	params := func(cd *candidate) []types.Type {
		sub := c.memberSubst(this, cd.f.Owner)
		ts := make([]types.Type, len(cd.f.Params))
		for i, p := range cd.f.Params {
			ts[i] = sub.Apply(p.Type)
		}
		return ts
	}
	ps := make([][]types.Type, len(cs))
	for i, cd := range cs {
		ps[i] = params(cd)
	}
	asSpecific := func(a, b []types.Type) bool {
		for i := range a {
			if !c.subtype(a[i], b[i]) {
				return false
			}
		}
		return true
	}
	var out []*candidate
	for i, cd := range cs {
		if !slices.ContainsFunc(ps, func(q []types.Type) bool { return !asSpecific(ps[i], q) }) {
			out = append(out, cd)
		}
	}
	if len(out) == 0 {
		return cs
	}
	return out
}

// overrides reports whether g, declared in a subclass of f's owner with
// the same parameters, overrides f. A Java static method overrides none:
// C.foo(Runnable) hides A.foo(Runnable), not A.foo(Function0<Unit>).
func (c *Checker) overrides(g, f *types.FunSym) bool {
	sameParams := f.Ext == g.Ext && slices.EqualFunc(f.Params, g.Params, func(p, q *types.VarSym) bool { return p.Vararg == q.Vararg })
	return f.Owner != nil && g.Owner != nil && g.Owner != f.Owner && g.Name == f.Name && !g.Static &&
		g.Owner.IsSubclassOf(f.Owner) && sameParams && !c.notOverridden(g, f)
}

// numberMoreSpecific reports whether a parameter of built-in number type
// a is more specific than one of number type b, though neither is a
// subtype of the other: f(Int?) is more specific than f(Long?) for
// f(null). As in kotlinc, Double comes before Float, Int before Long,
// Short and Byte, and Short before Byte; any signed integer type before
// any unsigned one, UInt before the other unsigned types, and UShort
// before UByte.
func numberMoreSpecific(a, b types.Type) bool {
	if a.P || b.P || a.N && !b.N {
		return false
	}
	switch a.K {
	case types.Double:
		return b.K == types.Float
	case types.Int:
		return b.K == types.Short || b.K == types.Byte || b.K == types.Long || isUnsigned(b)
	case types.Short, types.Byte, types.Long:
		return a.K == types.Short && b.K == types.Byte || isUnsigned(b)
	}
	if isUnsigned(a) && isUnsigned(b) {
		switch a.C.Name {
		case "kotlin/UInt":
			return b.C.Name != "kotlin/UInt"
		case "kotlin/UShort":
			return b.C.Name == "kotlin/UByte"
		}
	}
	return false
}

// platformLitParams reports whether every candidate of match takes an
// integer literal argument as Int!, a Java method's Integer, and one of
// wide that match leaves out takes it as a type that isn't a platform
// one, a Java long: as in K2, neither is more specific. Of Java's Integer
// and Long, Integer is.
func platformLitParams[T comparable](match, wide []T, args []syntax.Expr, cl func(T) *callee) bool {
	for i, a := range args {
		if _, ok := a.(*syntax.IntLit); !ok || len(match) == 0 {
			continue
		}
		if slices.ContainsFunc(match, func(c T) bool {
			p := cl(c).argType(i, args)
			return !p.P || p.K != types.Int
		}) {
			continue
		}
		if slices.ContainsFunc(wide, func(c T) bool {
			return !slices.Contains(match, c) && !cl(c).argType(i, args).P
		}) {
			return true
		}
	}
	return false
}

// enhancedBoxed reports whether argument i of a call goes to a Java boxed
// primitive parameter of f that an annotation makes non-null, and to the
// primitive parameter of g: both are Int to Kotlin, but foo(int) is more
// specific than foo(@NotNull Integer) (KT-9182).
func enhancedBoxed(f, g *callee, i int, fa, ga types.Type) bool {
	return fa.IsPrimitive() && !fa.P && !ga.P && fa.K == ga.K && fa.N == ga.N && javaBoxedParam(f, i) && !javaBoxedParam(g, i)
}

// javaBoxedParam reports whether the parameter that argument i of a call
// of cl is passed to is a Java method's boxed primitive, Integer, which
// Kotlin sees as a primitive type, Int, where an annotation makes it
// non-null.
func javaBoxedParam(cl *callee, i int) bool {
	f := cl.f
	if f.Desc == "" || f.Owner == nil || !isJavaClass(f.Owner) {
		return false
	}
	ds := classfile.DescParams(f.Desc)
	j := slices.Index(f.Params, cl.param(i))
	return len(ds) == len(f.Params) && j >= 0 && strings.HasPrefix(ds[j], "Ljava/lang/")
}

// boxedPrimitive reports whether a is a Java boxed primitive, Long!, and b
// the primitive, Long: getLong(String, long) is more specific than
// getLong(String, Long), though each type is a subtype of the other.
func boxedPrimitive(a, b types.Type) bool {
	return a.P && b.IsPrimitive() && a.K == b.K
}

// setDispatch records on a call of a member extension which object is its
// dispatch receiver, if this isn't.
func (c *Checker) setDispatch(x *syntax.Call, cl *callee) {
	if m, ok := x.Fun.(*syntax.Member); ok && cl.f.Ext && cl.f.Owner != nil {
		m.Dispatch = cl.dispatch
		if r := cl.dispatchRecv; r != nil {
			th := recvThis(r, m.P)
			c.value(th, noWant)
			m.DispatchThis = th
		}
	}
}

// conventionModifiers returns the candidates of an infix or operator call
// x that have the modifier it needs, if any do: as in K2, one without it
// is applicable with a convention error, which only matters if no other
// is applicable. y plus 1 calls infix fun A.plus(Any), not the more
// specific fun A.plus(Int) that isn't infix.
func conventionModifiers[C any](x *syntax.Call, cs []C, cl func(C) *callee) []C {
	if !x.Infix && !x.Operator || len(cs) < 2 {
		return cs
	}
	ok := func(c C) bool {
		f := cl(c).f
		return (!x.Infix || f.Infix) && (!x.Operator || f.Operator)
	}
	if !slices.ContainsFunc(cs, ok) {
		return cs
	}
	return slices.DeleteFunc(slices.Clone(cs), func(c C) bool { return !ok(c) })
}

// infixExtOnly reports whether an infix call a name b of a number's or a
// Char's operator function, which isn't infix, is an extension's: the
// member isn't a candidate, and 5 rem 2 calls infix fun Int.rem.
func (c *Checker) infixExtOnly(name string, rt types.Type) bool {
	for _, f := range c.extCallees(name, rt) {
		if f.f.Infix {
			return true
		}
	}
	return false
}

// declaredParams returns, for each of the n parameters of function type
// t, its contexts and receiver among them, the type lambda l declares the
// parameter with, or the invalid type: the parameters after t's receiver
// that l declares with a type that resolves without errors.
func (c *Checker) declaredParams(l *syntax.Lambda, t types.Type, n int) []types.Type {
	if l.Ref != nil || !l.Arrow && !l.Anon {
		return nil
	}
	t = t.Flex().NonNull()
	if !t.IsFunc() {
		return nil
	}
	ctxs := t.Contexts()
	off := ctxs
	if t.E {
		off++
	}
	if n-off != len(l.Params) {
		return nil
	}
	ds := make([]types.Type, n)
	for i := range ds {
		ds[i] = types.InvalidType
	}
	declare := func(i int, ref *syntax.TypeRef) {
		if ref == nil {
			return
		}
		errs := len(c.errs)
		d := c.resolveType(ref)
		if len(c.errs) > errs {
			c.errs = c.errs[:errs]
			return
		}
		ds[i] = d
	}
	for j, lp := range l.Params {
		declare(off+j, lp.Type)
	}
	// An anonymous function's receiver and context parameters, fun
	// Int.() {}, are declared too.
	if t.E {
		declare(ctxs, l.AnonRecv)
	}
	if len(l.AnonCtx) == ctxs {
		for i, p := range l.AnonCtx {
			declare(i, p.Type)
		}
	}
	return ds
}

// typedLambdaParams returns sys with the constraints of lambda l's
// parameters declared with types, for a parameter of function type p,
// or nil: as with kotlinc, each of p's parameter types is a subtype of
// the type declared, before the lambda is analysed, so A of foldl(0) {
// e: Int, acc: Long -> acc + e } is a Long.
func (c *Checker) typedLambdaParams(sys *system, l *syntax.Lambda, p types.Type) *system {
	t := p.NonNull()
	if !t.IsFunc() {
		return nil
	}
	var trial *system
	for i, d := range c.declaredParams(l, t, t.A.Len()-1) {
		if d.K == types.Invalid {
			continue
		}
		pt := t.A.Get(i).T
		if !pt.HasVars() {
			continue
		}
		next := sys.clone()
		if trial != nil {
			next = trial.clone()
		}
		if next.sub(pt, d); next.ok {
			trial = next
		}
	}
	return trial
}

// branchValue reports whether e is an if with an else or a when with an
// else branch, whose value is one of its branches'.
func branchValue(e syntax.Expr) bool {
	switch e := e.(type) {
	case *syntax.If:
		return e.Else != nil
	case *syntax.When:
		return len(e.Branches) > 0 && e.Branches[len(e.Branches)-1].Else
	}
	return false
}

// castParamArg returns argument a if it is a variable of a type
// parameter's type that a smart cast gives another type, as o of type T
// after o is String.
func castParamArg(a syntax.Expr) *syntax.Ident {
	id, ok := a.(*syntax.Ident)
	if !ok || !id.Cast || id.Sym == nil || !id.Sym.Type.IsParam() || id.Sym.Type.IsIntersection() {
		return nil
	}
	return id
}

// declaredCastArgs passes the smart-cast arguments of type parameter
// types (see castParamArg) as their declared types if the arguments'
// constraints otherwise don't hold, or the call's result ret isn't within
// want, and then do and is. K2's smart cast is an
// intersection with the declared type, T & String, which a variable of
// T fits: listOf(o) for an expected Collection<T> is a List<T>.
func (c *Checker) declaredCastArgs(x *syntax.Call, best *candidate, ts []types.Type, partials []*system, ret, want types.Type) {
	if best.pre == nil {
		return
	}
	// Either the arguments' constraints don't hold, as the value of
	// m[o] = o for a MutableMap<String, T>, or the result isn't within
	// want.
	wanted := want.K != types.Invalid && !want.HasVars() && ret.HasVars()
	if best.sys.ok && (!wanted || c.subOK(best.sys.clone(), ret, want)) {
		return
	}
	var idx []int // the arguments that may be passed as declared
	for i, a := range x.Args {
		if castParamArg(a) != nil && i < len(ts) {
			idx = append(idx, i)
		}
	}
	if len(idx) == 0 || len(idx) > 4 {
		return
	}
	// The fewest of them that make the call hold: the key of m[o] = o
	// stays a String, its value is passed as a T.
	masks := make([]int, 0, 1<<len(idx))
	for m := 1; m < 1<<len(idx); m++ {
		masks = append(masks, m)
	}
	slices.SortStableFunc(masks, func(a, b int) int { return bits.OnesCount(uint(a)) - bits.OnesCount(uint(b)) })
	for _, m := range masks {
		alt := slices.Clone(ts)
		for j, i := range idx {
			if m&(1<<j) != 0 {
				dt := castParamArg(x.Args[i]).Sym.Type
				if !types.MayBeNull(ts[i]) {
					dt = dt.NonNull()
				}
				alt[i] = dt
			}
		}
		cd := *best
		cd.sys = best.pre.clone()
		c.constrain(&cd, x, alt, partials, false)
		if !cd.sys.ok || wanted && !c.subOK(cd.sys.clone(), ret, want) {
			continue
		}
		best.sys = cd.sys
		for j, i := range idx {
			if m&(1<<j) != 0 {
				id := castParamArg(x.Args[i])
				id.Cast = false
				id.SetType(alt[i])
			}
		}
		copy(ts, alt)
		return
	}
}

// subOK adds the constraint a <: b to s and reports whether s still holds.
func (c *Checker) subOK(s *system, a, b types.Type) bool {
	s.sub(a, b)
	return s.ok
}

// markStubCons returns the number of constraints each builder's run (see
// stubInference) has recorded so far, or nil outside a builder's lambda.
func (c *Checker) markStubCons() map[*stubRun]int {
	if len(c.stubs) == 0 {
		return nil
	}
	m := map[*stubRun]int{}
	for _, r := range c.stubs {
		m[r] = len(r.cons)
	}
	return m
}

// takeStubCons removes the constraints the runs of mark recorded since,
// and returns them.
func (c *Checker) takeStubCons(mark map[*stubRun]int) map[*stubRun][][2]types.Type {
	var out map[*stubRun][][2]types.Type
	for r, n := range mark {
		if len(r.cons) > n {
			if out == nil {
				out = map[*stubRun][][2]types.Type{}
			}
			out[r] = slices.Clone(r.cons[n:])
			r.cons = r.cons[:n]
		}
	}
	return out
}

// restoreStubCons records again the constraints that takeStubCons took.
func (c *Checker) restoreStubCons(cons map[*stubRun][][2]types.Type) {
	for r, ks := range cons {
		r.cons = append(r.cons, ks...)
	}
}

// capturedSubst returns sub with the receiver's out projections that
// function type t, of a parameter that lambda a is passed for, mentions
// replaced by their captures, if it has any: a type parameter without an
// owner bounded by the projection's type, which reads as that type and
// which only itself and Nothing are subtypes of, as K2's captured type.
// So x.foo { it } on an Inv<out CharSequence>, for foo(x: (E) -> E),
// returns the capture it takes, but x.foo { "" } returns a String where
// the capture is expected; a variable of a lambda's input types that a
// capture gives a lower bound takes the projection's type (see
// approxCaptures). Elsewhere an out
// position takes Nothing (see Subst.ApplyIn).
func capturedSubst(sub, recv types.Subst, t types.Type, a syntax.Expr) types.Subst {
	if _, ok := a.(*syntax.Lambda); !ok || !t.NonNull().IsFunc() {
		return nil
	}
	var out types.Subst
	for p, ra := range recv {
		if ra.V != types.Out || ra.T.HasVars() || !t.Has(func(u types.Type) bool { return u.K == types.TypeParam && u.Param() == p }) {
			continue
		}
		if out == nil {
			out = maps.Clone(sub)
		}
		if ra.T.IsIntersection() {
			// The capture of an out projection of an intersection, a
			// G<out X & Z>'s, reads as the intersection itself.
			out[p] = types.Arg{T: ra.T}
			continue
		}
		capt := &types.TypeParamSym{Name: "CapturedType(out " + ra.T.String() + ")", Bounds: []types.Type{ra.T}, Captured: true}
		out[p] = types.Arg{T: types.ParamType(capt)}
	}
	return out
}

// approxCaptures returns t with the captures of capturedSubst in it
// replaced by their projections' types, as K2 approximates a captured
// type in a lambda's input types: T of it.checkType { } in a lambda that
// takes the capture is the projection's type, for checkType's
// CheckTypeInv<T>.() -> Unit.
func approxCaptures(t types.Type) types.Type {
	var back types.Subst
	t.Has(func(u types.Type) bool {
		if u.K == types.TypeParam && u.Param().Captured {
			if back == nil {
				back = types.Subst{}
			}
			back[u.Param()] = types.Arg{T: u.Param().Bounds[0]}
		}
		return false
	})
	if back == nil {
		return t
	}
	return back.Apply(t)
}

// ambiguousLambdas checks the lambdas of x, a call that is ambiguous,
// without an expected type, as kotlinc does: their bodies have no
// receiver and no it, f { append("") } of f(StringBuilder.() -> Int) and
// f(StringBuilder.() -> String). Not one that was checked to choose by
// its result (see byLambdaResult) and fits no candidate.
// refArgFailsAll reports whether a callable reference argument of call
// x, whose n candidates its other arguments leave, fits none of them,
// param(k, i) giving the k-th's parameter type for argument i, and then
// checks it against the first's: as K2, for which such a reference makes
// each candidate inapplicable, which it doesn't report apart from the
// reference's own errors. n(::two) of n(() -> Unit) and n((Int) -> Unit)
// is two's INAPPLICABLE_CANDIDATE, and n(::unresolved) its
// UNRESOLVED_REFERENCE, not an ambiguity.
func (c *Checker) refArgFailsAll(x *syntax.Call, n int, param func(k, i int) types.Type) bool {
	if n < 2 || len(c.pclaRuns) > 0 {
		return false
	}
	for i, a := range x.Args {
		l, ok := a.(*syntax.Lambda)
		if !ok || l.Ref == nil {
			continue
		}
		fails := true
		for k := range n {
			p := param(k, i)
			if p.HasVars() || p.HasParams() || !p.Flex().NonNull().IsFunc() {
				fails = false
				break
			}
			m := len(c.errs)
			c.lambda(l, p)
			failed := len(c.errs) > m
			c.errs = c.errs[:m]
			if !failed {
				fails = false
				break
			}
		}
		if fails {
			c.lambda(l, param(0, i))
			return true
		}
	}
	return false
}

// unresolvedRefsOf reports the callable reference arguments of call x,
// none of whose candidates takes its arguments, that name nothing: as K2,
// which resolves them all the same, o(::unresolved) of o(Int) and
// o(String) is their UNRESOLVED_REFERENCE too.
func (c *Checker) unresolvedRefsOf(x *syntax.Call) {
	if len(c.pclaRuns) > 0 {
		return
	}
	for _, a := range x.Args {
		l, ok := a.(*syntax.Lambda)
		if !ok || l.Ref == nil || l.T.K != types.Invalid {
			continue
		}
		n := len(c.errs)
		c.lambda(l, noWant)
		c.errs = append(c.errs[:n], slices.DeleteFunc(slices.Clone(c.errs[n:]), func(e *syntax.Error) bool {
			return e.Name != "UNRESOLVED_REFERENCE" || e.Pos != l.Ref.NameP && e.Pos != l.P
		})...)
	}
}

func (c *Checker) ambiguousLambdas(x *syntax.Call) {
	for _, a := range x.Args {
		if l, ok := a.(*syntax.Lambda); ok && l.Ref == nil && !l.Anon && l.T.K == types.Invalid && l != c.resultChecked {
			if _, done := c.checked[l]; done {
				continue // checked eagerly (see elaSettle)
			}
			c.lambda(l, noWant)
		}
	}
}

// projectedOut returns the name of the error of argument i of call x of
// cl that isn't of type want: kotlinc's MEMBER_PROJECTED_OUT if x has a
// receiver whose projection made the parameter's type, a type parameter,
// Nothing, as list.add(1) of a MutableList<out Number>; else
// ARGUMENT_TYPE_MISMATCH.
// argAssignable checks that argument i of call x, of type from, can be
// passed as a want for callee cl's parameter. As in K2, a single element
// passed for a vararg parameter in named form, f(xs = 1), is also
// ASSIGNING_SINGLE_ELEMENT_TO_VARARG_IN_NAMED_FORM_FUNCTION_ERROR.
func (c *Checker) argAssignable(from, want types.Type, x *syntax.Call, cl *callee, i int) {
	a := x.Args[i]
	n := len(c.errs)
	if noInferMismatch(a, cl, i) {
		// As K2, a mismatch of a @NoInfer type, the parameter's or that
		// of the result of a call passed for it (In<@NoInfer E> of
		// id(y)), is the call's TYPE_MISMATCH: test1(1, "312").
		c.assignableExpr(from, want, a, syntax.StartPos(x), "TYPE_MISMATCH")
		return
	}
	if w, ok := c.callRecvCapture(x, cl, i); ok {
		// K2 keeps the captures of a call's result that is a receiver.
		c.assignableExpr(from, w, a, syntax.StartPos(a), "ARGUMENT_TYPE_MISMATCH")
		return
	}
	if c.unstableFits(a, from, want) {
		return
	}
	if (want.K == types.Nothing && !want.N || want.K == types.Null && want.P) && c.sameCaptureArg(x, cl, i) {
		// A read of the projection the parameter's Nothing stands for,
		// from the same stable receiver: one capture to K2. A Java
		// method's T!, Nothing! there, too: c.setSimple(c.getSimple())
		// of a Container<*>.
		return
	}
	if c.sameCaptureTypeArg(x, cl, i, from, want) {
		// The same, of a type that holds the capture:
		// outer.set(outer.bar()) of an inner class's values.
		return
	}
	name := projectedOut(x, cl, i, want)
	if l, ok := a.(*syntax.Lambda); ok && l.Ref != nil && name == "ARGUMENT_TYPE_MISMATCH" && cl.f.Builtin != types.ArrayLiteral {
		// A callable reference passed for a parameter it doesn't fit is
		// K2's inapplicable candidate: takeS(::callable) for a String.
		// Not an element of an array literal: [::skip] for an IntArray.
		name = "INAPPLICABLE_CANDIDATE"
		if l.KProp != nil && !from.Flex().IsFunc() && !c.subtype(from, want) {
			name = c.propRefMismatch(l, from)
		}
	}
	c.assignableExpr(from, want, a, syntax.StartPos(a), name)
	if len(x.TypeArgs) > 0 && strictJavaTypeParam(cl.argType(i, x.Args), cl.tparams) {
		// Null for a T it keeps strict is K2's mismatch of the argument.
		for _, e := range c.errs[n:] {
			if e.Name == "NULL_FOR_NONNULL_TYPE" {
				e.Name = name
			}
		}
	}
	if len(c.errs) > n && cl.param(i).Vararg && i < len(cl.names) && cl.names[i] != "" && !isSpread(a) {
		c.errorf(syntax.StartPos(a), "ASSIGNING_SINGLE_ELEMENT_TO_VARARG_IN_NAMED_FORM_FUNCTION_ERROR", "assigning single elements to varargs in named form is prohibited")
	}
}

// noInferMismatch reports whether a mismatch of argument a, i of callee
// cl, is of a @NoInfer type: the parameter's type is a type parameter's
// annotated @NoInfer, or a is a call whose generic result is.
func noInferMismatch(a syntax.Expr, cl *callee, i int) bool {
	if p := cl.param(i); p != nil && p.NoInfer && p.Type.HasParams() {
		return true
	}
	if ac, ok := a.(*syntax.Call); ok && ac.Sym != nil && ac.Sym.NoInferRet && ac.Sym.Ret.HasParams() {
		return true
	}
	return false
}

// noInferInit reports, as K2 does, a TYPE_MISMATCH on an initializer
// that is a call whose generic result is annotated @NoInfer, besides the
// INITIALIZER_TYPE_MISMATCH reported since the checker had n errors:
// val x: In<String> = id(y) for an In<@NoInfer E>. Only where the
// expected type gives the type parameters lower bounds alone, which K2
// checks once they are fixed: for a @NoInfer E, Out<E> or Inv<E> it gives
// an upper bound, a contradiction of the call's mismatch alone.
func (c *Checker) noInferInit(init syntax.Expr, n int) {
	ic, ok := init.(*syntax.Call)
	if !ok || ic.Sym == nil || !ic.Sym.NoInferRet || !ic.Sym.Ret.HasParams() || !onlyContravariantParams(ic.Sym.Ret) {
		return
	}
	for _, e := range c.errs[n:] {
		if e.Name == "INITIALIZER_TYPE_MISMATCH" {
			c.errorf(syntax.StartPos(init), "TYPE_MISMATCH", "%s", e.Msg)
			return
		}
	}
}

// onlyContravariantParams reports whether t mentions type parameters, and
// each in a contravariant position only: E of In<E>, not of E, Out<E> or
// Inv<E>.
func onlyContravariantParams(t types.Type) bool {
	found, ok := false, true
	var walk func(t types.Type, pol int)
	walk = func(t types.Type, pol int) {
		if t.IsParam() {
			found, ok = true, ok && pol < 0
			return
		}
		if t.K != types.Class || t.A == nil {
			return
		}
		for i, a := range t.A.List {
			v := a.V
			if v == types.Inv && i < len(t.C.TypeParams) {
				v = t.C.TypeParams[i].Var
			}
			switch v {
			case types.Star:
			case types.Out:
				walk(a.T, pol)
			case types.In:
				walk(a.T, -pol)
			default:
				walk(a.T, 0)
			}
		}
	}
	walk(t, 1)
	return found && ok
}

func projectedOut(x *syntax.Call, cl *callee, i int, want types.Type) string {
	var recv syntax.Expr
	if m, ok := x.Fun.(*syntax.Member); ok {
		recv = m.X
	} else if cl.f != nil && cl.f.Name == "invoke" && x.Fun.Type().IsFunc() {
		recv = x.Fun // f(1) of a Function1<*, *> f: f.invoke(1)
	}
	if recv != nil && want.K == types.Nothing && !want.N && i < len(x.Args) && (projectedCall(recv, x.Args) || projectedFunc(cl, recv)) {
		if _, null := x.Args[i].(*syntax.NullLit); !null {
			if p := cl.param(i); p != nil && (p.Type.IsParam() || p.Vararg && !isSpread(x.Args[i]) && types.VarargElem(p.Type).IsParam()) {
				// Or an element of a vararg of the type parameter's.
				return "MEMBER_PROJECTED_OUT"
			}
		}
	}
	return "ARGUMENT_TYPE_MISMATCH"
}

// projectedFunc reports whether cl is the invoke of recv, a value of a
// function type one of whose parameters has a projected type: Foo<*>
// of Foo<*>::setX's KFunction2<Foo<*>, Nothing, Nothing>. K2's type of
// the reference has the projection's captured type where kc has
// Nothing, and passing anything for it is MEMBER_PROJECTED_OUT.
func projectedFunc(cl *callee, recv syntax.Expr) bool {
	if cl.f == nil || cl.f.Name != "invoke" {
		return false
	}
	t := recv.Type().NonNull()
	if t.K != types.Class || t.A == nil || t.C.Name != "kotlin/reflect/KFunction" && t.C.Name != "kotlin/reflect/KSuspendFunction" && !t.IsFunc() {
		return false
	}
	for i := range t.A.Len() - 1 {
		if a := t.A.Get(i); a.V == types.Inv && projectedType(a.T, false) {
			return true
		}
	}
	return false
}

// projectedCall reports whether a call's receiver, of type rt, or one of
// its arguments has a projected type, whose capture K2 approximates.
func projectedCall(recv syntax.Expr, args []syntax.Expr) bool {
	rt := recv.Type().NonNull()
	if rt.K == types.TypeParam && !rt.Param().Captured {
		rt = rt.Param().Bound() // T : MutableList<out Number>
	}
	// A local's type has its captured types approximated, as K2 has it.
	id, ok := recv.(*syntax.Ident)
	local := ok && id.Sym != nil && id.Sym.Kind == types.Local
	return projectedType(rt, !local) || slices.ContainsFunc(args, func(a syntax.Expr) bool { return projectedType(a.Type(), true) })
}

// projectedType reports whether t has a projected type argument, or if
// captured is set, is or has a projection's captured type:
// MutableList<out Number>.
func projectedType(t types.Type, captured bool) bool {
	t = t.NonNull()
	switch {
	case t.K == types.TypeParam:
		return captured && t.Param().Captured
	case t.K != types.Class || t.A == nil:
		return false
	}
	for i := range t.A.Len() {
		a := t.A.Get(i)
		if a.V == types.Out && i < len(t.C.TypeParams) && t.C.TypeParams[i].Var == types.In {
			continue // In<out X>, K2's In<Nothing>
		}
		if a.V != types.Inv || captured && a.T.K == types.TypeParam && a.T.Param().Captured {
			return true
		}
	}
	return false
}

// recvFirstMismatch reports, for extension call x of best with argument
// types ts, whose receiver doesn't fit the receiver type inference gave,
// whether inferring the call's type variables from the receiver alone,
// as K2 does first, leaves arguments that don't fit, and if so reports
// them: x[bar()] = 1 for a HashMap<String, Int> x, a String? bar() and
// MutableMap<K, V>.set(K, V). The receiver alone must give the type of
// each argument's parameter.
func (c *Checker) recvFirstMismatch(x *syntax.Call, best *candidate, ts []types.Type) bool {
	sys := newSystem(c)
	sub := sys.fresh(best.tparams, best.recv, x.P)
	sys.sub(best.ext, sub.ApplyIn(best.f.Recv))
	if !sys.ok {
		return false
	}
	sys.complete()
	type mismatch struct {
		i  int
		pt types.Type
	}
	var bad []mismatch
	var badRefs []*syntax.CallableRef
	for i, t := range ts {
		if i >= len(x.Args) {
			continue
		}
		pt := sub.Apply(best.argType(i, x.Args))
		if l, ok := x.Args[i].(*syntax.Lambda); ok && l.Ref != nil && c.refRecvRuledOut(l.Ref, sys.apply(pt)) {
			badRefs = append(badRefs, l.Ref)
			continue
		}
		if t.K == types.Invalid {
			continue
		}
		if pt.HasVars() && sys.apply(pt).HasVars() {
			if _, lambda := x.Args[i].(*syntax.Lambda); lambda {
				continue
			}
			return false
		}
		if pt = sys.apply(pt); !c.subtype(t, pt) {
			if _, lambda := x.Args[i].(*syntax.Lambda); lambda {
				return false
			}
			bad = append(bad, mismatch{i, pt})
		}
	}
	for _, m := range bad {
		c.assignableExpr(ts[m.i], m.pt, x.Args[m.i], syntax.StartPos(x.Args[m.i]), "ARGUMENT_TYPE_MISMATCH")
	}
	for _, r := range badRefs {
		c.errorf(r.NameP, "INAPPLICABLE_CANDIDATE", "inapplicable candidate: %s, whose receiver isn't the one the call's receiver gives", refString(r))
	}
	return len(bad) > 0 || len(badRefs) > 0
}

// refRecvRuledOut reports whether unbound callable reference r, C::x of a
// class C, can't be of type pt, a reflection or function type whose first
// type argument, the receiver it takes, is known and not a C: foo(C::bla)
// for a KProperty1<R, V> with R the call's receiver gives, R : A.
func (c *Checker) refRecvRuledOut(r *syntax.CallableRef, pt types.Type) bool {
	if r.Bound != nil || r.X == nil || pt.K != types.Class || pt.A == nil || len(pt.A.List) < 2 {
		return false
	}
	switch name := pt.C.Name; {
	case name == "kotlin/reflect/KProperty1", name == "kotlin/reflect/KMutableProperty1", isKFunction(pt.C), pt.C.Func:
	default:
		return false
	}
	name, ok := c.typeName(r.X)
	if !ok {
		return false
	}
	cls := c.lookupClass(name)
	a := pt.A.List[0]
	recv := a.T
	if cls == nil || len(cls.TypeParams) > 0 || a.V == types.Star || recv.HasVars() || recv.K == types.Invalid {
		return false
	}
	if a.V == types.Out {
		// KProperty1<out R, V>: a property of a subtype of R.
		return !c.subtype(types.ClassType(cls), recv)
	}
	return !c.subtype(recv, types.ClassType(cls))
}

// notNullCollArgs reports the arguments of call x that may be null where
// the parameter is a Java collection that an annotation or null-marked
// code makes not null, which kc keeps a platform type (see
// types.VarSym.NotNullColl).
func (c *Checker) notNullCollArgs(x *syntax.Call) {
	for k, a := range x.Args {
		i := k
		if x.ArgMap != nil {
			if k >= len(x.ArgMap) {
				break
			}
			i = x.ArgMap[k]
		}
		if i < 0 || i >= len(x.Sym.Params) {
			continue
		}
		p, t := x.Sym.Params[i], a.Type()
		if !p.NotNullColl || p.Vararg || t.K == types.Invalid || t.P || !types.MayBeNull(t) {
			continue
		}
		name := "ARGUMENT_TYPE_MISMATCH"
		if isNullLit(a) {
			name = "NULL_FOR_NONNULL_TYPE"
		}
		pos := syntax.StartPos(a)
		if !slices.ContainsFunc(c.errs, func(e *syntax.Error) bool { return e.Pos == pos && e.Name == name }) {
			c.errorf(pos, name, "type mismatch: inferred type is %s but %s was expected", t, p.Type.NonNull())
		}
	}
}

// uninferredDNNArgs reports the arguments of call x of best, of types ts,
// that may be null where their parameter's type has a definitely non-null
// variable that couldn't be inferred, T & Any: as K2, which checks them
// against the error type that is still not null, they don't fit, also
// within a type argument, Foo<A, B> for a Foo<T & Any, U>.
func (c *Checker) uninferredDNNArgs(x *syntax.Call, best *candidate, ts []types.Type, s *system) {
	var nullAt func(a, p types.Type) bool
	nullAt = func(a, p types.Type) bool {
		if p.K == types.TypeVar && p.D {
			tv := s.byVar[p.Param()]
			return tv != nil && tv.uninferred && types.MayBeNull(a) && !a.P
		}
		a = a.Flex()
		if p.K != types.Class || a.K != types.Class || a.C != p.C || a.A == nil || p.A == nil || len(a.A.List) != len(p.A.List) {
			return false
		}
		for j, pa := range p.A.List {
			if aa := a.A.List[j]; aa.V == types.Inv && pa.V == types.Inv && nullAt(aa.T, pa.T) {
				return true
			}
		}
		return false
	}
	for i, t := range ts {
		if i >= len(x.Args) || i >= len(best.params) || t.K == types.Invalid {
			continue
		}
		p := x.Args[i].Pos()
		if nullAt(t, best.params[i]) && !slices.ContainsFunc(c.errs, func(e *syntax.Error) bool { return e.Pos == p }) {
			name := "ARGUMENT_TYPE_MISMATCH"
			if isNullLit(x.Args[i]) && best.params[i].K == types.TypeVar {
				// null itself for the variable, K2's null for a non-null
				// type: x.foo(null) of Java's <T> foo(@NotNull T a) in
				// typeFromGenericFunWithAnnotationWithoutWrtHack.kt.
				name = "NULL_FOR_NONNULL_TYPE"
			}
			c.errorf(p, name, "argument type mismatch: actual type is %s, but %s was expected", t, best.params[i])
		}
	}
}

// uninferredNullArg reports call x, an argument whose parameter's type
// is want, if its result's type ret has a variable that couldn't be
// inferred made nullable, K?, where want has a type that isn't null, as
// K2 does: its error type for K stays nullable, so that it doesn't fit,
// A<String, K?> for an A<String, R & Any>, or Array<K?> for an
// Array<out String>.
func (c *Checker) uninferredNullArg(x *syntax.Call, ret, want types.Type, s *system) {
	var nullAt func(r, w types.Type) bool
	nullAt = func(r, w types.Type) bool {
		if r.K == types.TypeVar && r.N {
			tv := s.byVar[r.Param()]
			return tv != nil && tv.uninferred && w.K != types.Invalid && w.K != types.TypeVar && !types.MayBeNull(w)
		}
		w = w.Flex()
		if r.K != types.Class || w.K != types.Class || r.C != w.C || r.A == nil || w.A == nil || len(r.A.List) != len(w.A.List) {
			return false
		}
		for j, wa := range w.A.List {
			if ra := r.A.List[j]; ra.V == types.Inv && (wa.V == types.Inv || wa.V == types.Out) && nullAt(ra.T, wa.T) {
				return true
			}
		}
		return false
	}
	p := syntax.StartPos(x)
	if nullAt(ret, want) && !slices.ContainsFunc(c.errs, func(e *syntax.Error) bool { return e.Pos == p && e.Name == "ARGUMENT_TYPE_MISMATCH" }) {
		c.errorf(p, "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is %s, but %s was expected", s.apply(ret), want)
	}
}

// errorArgAmbiguous reports whether call x, with candidates cands, has an
// argument of an error type and more than one candidate that takes its
// arguments, which FIR finds ambiguous: an error type fits them all
// (Options.Ambiguous).
func (c *Checker) errorArgAmbiguous(x *syntax.Call, cands []callee) bool {
	if !hasErrorArg(x) {
		return false
	}
	n := 0
	for _, cl := range cands {
		if _, ok := mapArgs(cl.f, x); ok && !cl.f.Hidden {
			n++
		}
	}
	return n > 1
}

// modifierInapplicable reports, as NONE_APPLICABLE, operator or infix
// call x whose n candidates that take its arguments, f(i), all lack the
// modifier: K2 finds them inapplicable, not ambiguous, i(1, 1) of two
// Int.invoke that aren't operators.
func (c *Checker) modifierInapplicable(x *syntax.Call, n int, f func(i int) *types.FunSym) bool {
	for i := range n {
		if x.Operator && f(i).Operator || x.Infix && f(i).Infix || !x.Operator && !x.Infix {
			return false
		}
	}
	p := x.P
	if x.Infix {
		p = calleePos(x)
	}
	c.errorf(p, "NONE_APPLICABLE", "none of the %d candidates for '%s' is applicable", n, f(0).Name)
	return true
}

// errorArgNonVararg returns, of candidates cs of call x, ts its
// arguments' types, one of which is an error type, the one that takes
// none of the arguments as a vararg's elements, where each of the others
// takes some, for the same types: K2, for which the error type fits
// them all, finds it the most specific, and infers its type parameters,
// which the error type doesn't fix: listOf(T), not listOf(vararg T), of
// listOf(unresolved), which is CANNOT_INFER_PARAMETER_TYPE for T.
func errorArgNonVararg(x *syntax.Call, cs []*candidate, ts []types.Type) *candidate {
	if !slices.ContainsFunc(ts, func(t types.Type) bool { return t.K == types.Invalid }) {
		return nil
	}
	for _, a := range x.Args {
		if _, lambda := a.(*syntax.Lambda); lambda || isSpread(a) {
			return nil
		}
	}
	varargs := func(cd *candidate) bool {
		for j := range x.Args {
			if cd.param(j).Vararg {
				return true
			}
		}
		return false
	}
	var best *candidate
	for _, cd := range cs {
		if !varargs(cd) {
			if best != nil {
				return nil
			}
			best = cd
		}
	}
	if best == nil || len(best.tparams) == 0 {
		return nil
	}
	for _, cd := range cs {
		if cd == best {
			continue
		}
		for j := range x.Args {
			a, b := best.argType(j, x.Args), cd.argType(j, x.Args)
			if !(a.IsParam() && b.IsParam() || a == b) {
				return nil
			}
		}
	}
	return best
}

// hasErrorArg reports whether call x has an argument of an error type.
func hasErrorArg(x *syntax.Call) bool {
	return slices.ContainsFunc(x.Args, func(a syntax.Expr) bool { return a != nil && unchecked(a).Type().K == types.Invalid })
}

// declaresParamTypes reports whether a is a lambda that declares the
// types of its parameters, at least one.
func declaresParamTypes(a syntax.Expr) bool {
	l, ok := a.(*syntax.Lambda)
	if !ok || len(l.Params) == 0 {
		return false
	}
	for _, p := range l.Params {
		if p.Type == nil {
			return false
		}
	}
	return true
}

// companionInherits returns the companion object that call x is of, an
// object in scope or named, if f is a protected member it inherits from
// another class and the code is in a subclass of its class; else nil.
func (c *Checker) companionInherits(x *syntax.Call, f *types.FunSym) *types.ClassSym {
	m, ok := x.Fun.(*syntax.Member)
	if !ok || memberVisibility(f) != syntax.Protected || f.Owner == nil {
		return nil
	}
	obj := namesObject(m.X)
	if obj == nil || obj.CompanionOf == nil || obj == f.Owner || !obj.IsSubclassOf(f.Owner) || !c.seesProtected(obj) {
		return nil
	}
	return obj
}

// ambiguousGenericContext reports whether a context argument of cl is
// ambiguous for a parameter whose type mentions cl's type parameters.
func ambiguousGenericContext(cl callee) bool {
	for k, a := range cl.ctx {
		if a.ambiguous && cl.f.Contexts[k].Type.HasParams() {
			return true
		}
	}
	return false
}

// lambdaTyped reports whether t is an unfixed variable that a lambda not
// yet checked is passed for.
func (s *system) lambdaTyped(t types.Type) bool {
	tv := s.unfixedVar(t)
	if tv == nil {
		return false
	}
	for _, pl := range s.lambdas {
		if s.unfixedVar(pl.p) == tv {
			return true
		}
	}
	return false
}

// recvAssignable reports a receiver of type t that the receiver type
// recv of a call's candidate doesn't take: UNSAFE_CALL if t's non-null
// version would be, z.bar() of a z: T? for a fun T.bar() of a T's, as in
// K2, else UNRESOLVED_REFERENCE_WRONG_RECEIVER.
func (c *Checker) recvAssignable(t, recv types.Type, p syntax.Pos) {
	if types.MayBeNull(t) && !t.P && !c.subtype(t, recv) && c.subtype(t.NonNull(), recv) {
		c.errorf(p, "UNSAFE_CALL", "only safe (?.) or non-null asserted (!!.) calls are allowed on a nullable receiver of type %s", t)
		return
	}
	c.assignable(t, recv, p, "UNRESOLVED_REFERENCE_WRONG_RECEIVER")
}

// recvArgMismatch reports the receiver, of type rt, of call x of generic
// extension f that doesn't take it, where x is the result of a lambda
// inferred with the call it is passed to (see varLambdaResult): K2
// reports it as that call's argument too, at the receiver,
// create<I> { owner.unpack() } (KT-73051).
func (c *Checker) recvArgMismatch(x *syntax.Call, f *types.FunSym, rt types.Type) {
	if m, ok := x.Fun.(*syntax.Member); ok && !m.Safe {
		c.errorf(syntax.StartPos(m.X), "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is '%s', but '%s' was expected", rt, f.Recv)
	}
}

// errorInvArg reports whether receiver type want, of class type ext's
// class, has the error type for an invariant argument that ext has
// another type for.
func errorInvArg(ext, want types.Type) bool {
	if ext.K != types.Class || want.K != types.Class || ext.C != want.C || ext.A.Len() != want.A.Len() {
		return false
	}
	for i := range want.A.Len() {
		w, e := want.A.Get(i), ext.A.Get(i)
		if w.V == types.Inv && w.T.K == types.Invalid && e.V == types.Inv && e.T.K != types.Invalid {
			return true
		}
	}
	return false
}

// malformedTypeArg reports whether one of the explicit type arguments
// targs of call x, written without a projection or _, is an error its
// resolution reported.
func (c *Checker) malformedTypeArg(x *syntax.Call, targs []types.Type) bool {
	for j, t := range targs {
		if j < len(x.TypeArgs) && t.K == types.Invalid && !isDynamic(t) {
			// Not dynamic, a type to K2's frontend, as run<dynamic> { }.
			if a := x.TypeArgs[j]; !a.Underscore && a.Variance == types.Inv && a.Type != nil {
				return true
			}
		}
	}
	return false
}

// errorTypeArgInput returns the type parameter, of candidate cd of call
// x, whose type argument is an error and whose type the parameters of
// lambda l, x's argument i, written without types, take from its
// parameter's function type; or nil.
func (c *Checker) errorTypeArgInput(x *syntax.Call, cd *candidate, targs []types.Type, i int, l *syntax.Lambda) *types.TypeParamSym {
	if slices.ContainsFunc(l.Params, func(p *syntax.LambdaParam) bool { return p.Type != nil }) {
		return nil
	}
	amap, ok := mapArgs(cd.f, x)
	if !ok {
		return nil
	}
	k := i
	if amap != nil {
		k = amap[i]
	}
	if k < 0 || k >= len(cd.f.Params) {
		return nil
	}
	ft := cd.f.Params[k].Type
	if !ft.IsFunc() {
		return nil
	}
	for j, p := range cd.tparams {
		if j >= len(targs) || j >= len(x.TypeArgs) || targs[j].K != types.Invalid || isDynamic(targs[j]) || x.TypeArgs[j].Underscore {
			continue
		}
		for _, a := range ft.A.List[:ft.A.Len()-1] {
			if a.T.Has(func(t types.Type) bool { return t.K == types.TypeParam && t.Param() == p }) {
				return p
			}
		}
	}
	return nil
}

// notNullLambda finds the lambda that x is, or asserts not null: { }!!.
func notNullLambda(x syntax.Expr) (*syntax.Lambda, bool) {
	for {
		n, ok := x.(*syntax.NotNull)
		if !ok {
			break
		}
		x = n.X
	}
	l, ok := x.(*syntax.Lambda)
	return l, ok
}

// hasInArg reports whether t has an in-projected type argument at its
// top.
func hasInArg(t types.Type) bool {
	return t.A != nil && slices.ContainsFunc(t.A.List, func(a types.Arg) bool { return a.V == types.In })
}
