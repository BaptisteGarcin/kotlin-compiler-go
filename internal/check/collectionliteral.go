package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Collection literals (CollectionLiterals, -Xcollection-literals), as
// kotlinc 2.5's CollectionLiteralResolution.kt has them: [a, b] is a call
// that its expected type chooses. Where a C is expected, it is C's
// operator fun of(a, b), of C's companion object or companion block, if
// C has one the code can see; else, for List, MutableList, Set,
// MutableSet, Sequence and the arrays, the stdlib factory, listOf(a, b),
// setOf(a, b), intArrayOf(a, b); else, if a List could be expected,
// listOf(a, b), and an UNRESOLVED_COLLECTION_LITERAL if not. The checker
// writes the call into the literal's Fun, and codegen generates it as any
// call.

// clOn reports whether collection literals are resolved as such outside
// annotations: with CollectionLiterals, and with
// CollectionLiteralsBasedAnnotationResolution alone too, where kotlinc
// resolves them as with it, each reported as an unsupported feature (see
// clUnsupported; clBasedAnnotationResolveEnabled.kt).
func (c *Checker) clOn() bool {
	return c.clAnnotationResolution()
}

// clUnsupported reports collection literal x, resolved as one without
// CollectionLiterals (see clOn), as an unsupported feature.
func (c *Checker) clUnsupported(x *syntax.Call) {
	if c.u.features.On(langfeat.CollectionLiterals) || c.hasErrorAt(x.P, unsupportedCLMsg) {
		return
	}
	c.errorf(x.P, "UNSUPPORTED_FEATURE", "%s", unsupportedCLMsg)
}

// unsupportedCLMsg is kotlinc's message of a collection literal without
// CollectionLiterals.
const unsupportedCLMsg = "the feature \"collection literals\" is experimental and should be enabled explicitly. This can be done by supplying the compiler argument '-Xcollection-literals', but note that no stability guarantees are provided"

// clStdlibFactories are the stdlib's factories that a collection literal
// of each of its collection types calls, by its Kotlin class id.
var clStdlibFactories = map[string]string{
	"kotlin/collections/List":        "kotlin.collections.listOf",
	"kotlin/collections/MutableList": "kotlin.collections.mutableListOf",
	"kotlin/collections/Set":         "kotlin.collections.setOf",
	"kotlin/collections/MutableSet":  "kotlin.collections.mutableSetOf",
	"kotlin/sequences/Sequence":      "kotlin.sequences.sequenceOf",
}

// clFactory returns the qualified name of the stdlib factory that a
// collection literal where cls is expected calls, or "".
func clFactory(cls *types.ClassSym) string {
	if cls == types.ArrayClass {
		return "kotlin.arrayOf"
	}
	if cls.Array && cls.Elem.IsPrimitive() {
		// IntArray: intArrayOf.
		name := strings.TrimPrefix(cls.KotlinName, "kotlin/")
		return "kotlin." + strings.ToLower(name[:1]) + name[1:] + "Of"
	}
	if types.IsUnsignedArray(cls) {
		// UIntArray: uintArrayOf.
		name := strings.TrimPrefix(cls.Name, "kotlin/")
		return "kotlin." + strings.ToLower(name[:2]) + name[2:] + "Of"
	}
	if cls.KotlinName != "" {
		return clStdlibFactories[cls.KotlinName]
	}
	return ""
}

// clClass returns the class whose operator of a collection literal where
// t is expected calls, as csrClass does for context-sensitive resolution:
// that of a class type, of a type parameter's single bound, or of the
// most specific component of an intersection.
func (c *Checker) clClass(t types.Type) *types.ClassSym {
	switch t.K {
	case types.Class, types.TypeParam:
		return c.csrClass(t)
	}
	return nil
}

// clCompanion returns the receiver of the call of the operator of of cls
// that a collection literal at p makes, and the object or class it
// stands for: cls's companion object, if it declares a visible operator
// of, else cls itself, if a companion block of it does. It returns nil
// if cls has neither.
func (c *Checker) clCompanion(cls *types.ClassSym) (comp *types.ClassSym, static bool) {
	declares := func(fs []*types.FunSym, block bool) bool {
		for _, f := range fs {
			if f.Operator && !f.Hidden && !f.Ext && (!block || f.CompanionBlock) {
				return c.funVisible(f)
			}
		}
		return false
	}
	cls.Ensure()
	if obj := cls.Companion; obj != nil {
		obj.Ensure()
		if declares(obj.Methods["of"], false) {
			return obj, false
		}
	}
	if c.u.features.On(langfeat.CompanionBlocks) && declares(cls.Statics["of"], true) {
		return cls, true
	}
	return nil, false
}

// clDeclaresOf reports whether a collection literal can be resolved
// through cls: whether cls has an operator of, or a stdlib factory.
func (c *Checker) clDeclaresOf(cls *types.ClassSym) bool {
	if comp, _ := c.clCompanion(cls); comp != nil {
		return true
	}
	return clFactory(cls) != ""
}

// clListOfNothing reports whether a List<Nothing> could be where t is
// expected, which a collection literal without an operator of falls back
// to then.
func (c *Checker) clListOfNothing(t types.Type) bool {
	var list *types.ClassSym
	if c.u.ext.kotlin {
		list = c.u.ext.kclass("kotlin/collections/List")
	} else {
		list = c.u.ext.class("java/util/List") // no stdlib: a Kotlin List is one
	}
	if list == nil {
		return true
	}
	switch t.K {
	case types.Invalid, types.TypeVar, types.Nothing:
		return t.K != types.Nothing || t.N
	case types.Class:
		if t.HasVars() {
			return list == t.C || list.IsSubclassOf(t.C)
		}
	case types.TypeParam:
		if t.HasVars() {
			return true
		}
	}
	return c.subtype(types.GenericType(list, []types.Arg{{T: types.NothingType}}), t)
}

// clPlan is how a collection literal passed for a parameter whose type
// has the call's type variables is resolved, as kotlinc's
// StateForAtomWithExpectedTypeAsStaticReceiver gives it: by the class of
// the parameter's type, by, or, for a type variable, by the class its
// bounds give, cls, the fallback if none, or neither if several do. The
// literal's call is then checked without an expected type, and its type
// constrains the parameter's.
type clPlan struct {
	x  *syntax.Call
	by types.Type
	// tv is set for a type variable, and cls is then the class of its
	// bounds, or nil for the fallback; ambiguous is set when several
	// classes are, and unresolved when the fallback's List can't be the
	// parameter's type.
	tv         bool
	cls        *types.ClassSym
	ambiguous  bool
	unresolved bool
	classes    []*types.ClassSym
	// want is the type expected of the call of the class's operator of,
	// if any: a try's, which bounds its blocks' variable (see clTryPlan).
	want types.Type
	// postpone is set for a literal a lambda ends with whose result's
	// variable has no class yet, but will have the bounds of the call
	// that the lambda's call is an argument of (see clTailPlan).
	postpone bool
}

// clArg returns argument a as a collection literal, if it is one that
// resolves by its parameter's type.
func (c *Checker) clArg(a syntax.Expr) *syntax.Call {
	x, ok := a.(*syntax.Call)
	if !ok || !(x.Literal || x.CL) || !c.clOn() || c.annotDefault || c.annotArgs > 0 {
		return nil
	}
	return x
}

// collectionLiteral checks collection literal x, where want is expected,
// as the call it makes. Where its type doesn't fit want, its elements
// that don't are reported, as kotlinc reports the constraints of the
// arguments of its call that contradict the expected type's.
func (c *Checker) collectionLiteral(x *syntax.Call, want types.Type, sink *system) types.Type {
	planned := c.clPlan != nil && c.clPlan.x == x
	var tail *clPlan
	if !planned && want.K == types.Invalid && sink != nil {
		if plan := c.clTailPlan(x, sink); plan != nil && plan.postpone {
			// As kotlinc's postponed atom, which the lambda's result
			// type, and the call's, wait for: resolved with the outer
			// call's system (see resolveCLAtoms).
			sink.clAtoms = append(sink.clAtoms, clAtom{x, plan.by, c.state})
			x.T = plan.by
			return plan.by
		} else if plan != nil {
			c.clPlan, planned, tail = plan, true, plan
		}
	}
	var stub *clPlan
	if !planned {
		if stub = c.clStubPlan(x, want); stub != nil {
			c.clPlan, planned = stub, true
		}
	}
	n := len(c.errs)
	t := c.collectionLiteral1(x, want, sink)
	if w := stub; w != nil && w.cls != nil && w.want.K != types.TypeVar && t.K != types.Invalid &&
		!c.subtype(t, w.want) && c.clElementMismatches(x, w.want, n) {
		// Its elements that don't fit the builder variable's bound:
		// x = ["!"] for a Z : Set<Int>.
		x.T = w.want
		return w.want
	}
	if w := tail; w != nil && !w.tv && w.by.K != types.Invalid && !w.by.HasVars() && t.K != types.Invalid &&
		!c.subtype(t, w.by) && c.clElementMismatches(x, w.by, n) {
		// Of a lambda's result the outer call's expected type fixes,
		// MyList<String> of runLike { [1] }: its elements that don't
		// fit, as K2's postponed literal (see exactVarsIn).
		x.T = w.by
		return w.by
	}
	if !planned && sink == nil && t.K != types.Invalid && want.K != types.Invalid && !want.HasVars() &&
		!c.subtype(t, want) && c.clElementMismatches(x, want, n) {
		x.T = want
		return want
	}
	return t
}

// clTailPlan returns how collection literal x, the value of a lambda
// passed to a generic call that sink, its tail system, infers it with,
// resolves: as kotlinc's argument of the lambda's postponed atom, by
// the lambda's expected result, MyList<U> of runLike { [1, 2] } for
// <U> runLike(() -> MyList<U>), or by its variable's bounds.
func (c *Checker) clTailPlan(x *syntax.Call, sink *system) *clPlan {
	tw := c.tailWant
	if tw.sink == nil || tw.sink != sink || tw.outer == nil || tw.r.K == types.Invalid {
		return nil
	}
	r := tw.outer.apply(tw.r)
	if r.K != types.TypeVar {
		if c.clClass(r.NonNull()) == nil {
			return nil
		}
		return &clPlan{x: x, by: c.exactVarsIn(tw.outer, r)}
	}
	tv := tw.outer.unfixedVar(r.NonNull())
	if tv == nil {
		// A builder's variable, V of getOrPut(42) { [] } in buildMap
		// { }, resolves by what the builder's constraints give it.
		return c.clStubPlan(x, r)
	}
	plan := &clPlan{x: x, by: r, tv: true}
	switch classes := c.clAtomClasses(tw.outer, tv); len(classes) {
	case 0:
		for _, b := range slices.Concat(tv.lower, tv.upper) {
			// Equal to a builder's variable, V of getOrPut(42) { [] }
			// on buildMap's MutableMap<K, V>: by what the builder's
			// constraints give it, this[0] = mutableSet's MutableSet.
			if b = tw.outer.apply(b).NonNull(); c.stub(b) != nil {
				if plan := c.clStubPlan(x, b); plan != nil && (plan.cls != nil || plan.ambiguous) {
					return plan
				}
			}
		}
		if tw.sunk && !r.N {
			// The call the lambda's call is an argument of may give r
			// its class: R of run in select(run { [] }, setOf<Int>()).
			plan.postpone = true
			return plan
		}
		return nil
	case 1:
		plan.cls = classes[0]
	default:
		plan.ambiguous, plan.classes = true, classes
	}
	return plan
}

// exactVarsIn returns t with the unfixed variables of system s in it that
// a proper type bounds both ways replaced by that type: as K2 fixes them
// before the collection literal it postpones, MyList<U> of runLike { [1]
// } is a MyList<String> where a MyList<String> is expected of runLike's
// call, whose elements don't fit.
func (c *Checker) exactVarsIn(s *system, t types.Type) types.Type {
	var sub types.Subst
	t.Has(func(u types.Type) bool {
		tv := s.unfixedVar(u)
		if tv == nil {
			return false
		}
		for _, l := range tv.lower {
			if l = s.apply(l); l.HasVars() || l.K == types.Invalid {
				continue
			}
			if slices.ContainsFunc(tv.upper, func(up types.Type) bool {
				up = s.apply(up)
				return !up.HasVars() && c.subtype(l, up) && c.subtype(up, l)
			}) {
				if sub == nil {
					sub = types.Subst{}
				}
				sub[u.Param()] = types.Arg{V: types.Inv, T: l}
				break
			}
		}
		return false
	})
	if sub == nil {
		return t
	}
	return sub.Apply(t)
}

// clElementMismatches checks the elements of collection literal x, a
// call of a generic function whose type doesn't fit want, its expected
// type, again against the parameter types that want gives the
// function's, if one of them doesn't fit, in place of the errors that
// checking x reported, from n: it reports whether it did.
func (c *Checker) clElementMismatches(x *syntax.Call, want types.Type, n int) bool {
	if x.Sym == nil || len(x.Sym.TypeParams) == 0 {
		return false
	}
	pts, vararg := c.clElementTypes(x, want)
	if pts == nil || !slices.ContainsFunc(x.Args, func(a syntax.Expr) bool { return !c.subtype(a.Type(), pts[slices.Index(x.Args, a)]) }) {
		return false
	}
	if vararg.K != types.Invalid {
		// The call's vararg is of the type want gives it, as K2 infers
		// the call's variables from it: a MyList<Nothing> expected of
		// ["1"] is a Nothing array (see varargNothing).
		x.Vararg = vararg
	}
	c.errs = c.errs[:n]
	for i, a := range x.Args {
		want := pts[i]
		if l, ok := a.(*syntax.Lambda); ok && l.Ref == nil && !l.Anon && pts[i].K == types.Class && pts[i].C.Fun {
			// A lambda for a fun interface, whose result is checked by
			// its method's: RETURN_TYPE_MISMATCH of [{ 42L }] for a
			// MyGenericSam<Int> (samType.kt).
			c.value(a, want)
			continue
		} else if c.clArg(a) == nil && !c.subtype(a.Type(), pts[i]) {
			// As the argument of the call whose expected type kotlinc
			// adds last: runLike { 42 } is an Int, not a String.
			want = noWant
		}
		if l, ok := a.(*syntax.Lambda); ok && l.Ref != nil && pts[i].K != types.Invalid && pts[i].K != types.TypeVar && !pts[i].IsFunc() && !(pts[i].K == types.Class && pts[i].C.Fun) {
			// A reference, String::twice, for an element that isn't a
			// function: K2's inapplicable reference
			// (collectionLiteralsWithNestedExpressionsInside.kt).
			c.assignable(c.value(a, want), pts[i], l.Ref.NameP, "INAPPLICABLE_CANDIDATE")
			continue
		}
		c.assignable(c.value(a, want), pts[i], syntax.StartPos(a), "ARGUMENT_TYPE_MISMATCH")
	}
	return true
}

// clElementTypes returns the parameter types of the elements of
// literal x, resolved as a call of its operator of, for which want is
// expected, if they are known, and the type of the vararg parameter's
// array, if the call has one.
func (c *Checker) clElementTypes(x *syntax.Call, want types.Type) (pts []types.Type, vararg types.Type) {
	f := x.Sym
	vararg = types.InvalidType
	if f == nil || len(f.Params) == 0 {
		return nil, vararg
	}
	ensureFun(f)
	s := newSystem(c)
	var sub types.Subst
	if len(f.TypeParams) > 0 {
		sub = s.fresh(f.TypeParams, nil, x.P)
		s.sub(sub.Apply(f.Ret), want.NonNull())
		if !s.ok {
			return nil, vararg
		}
		s.complete()
	}
	pts = make([]types.Type, len(x.Args))
	for i, a := range x.Args {
		j := i
		if x.ArgMap != nil {
			j = x.ArgMap[i]
		}
		if j < 0 || j >= len(f.Params) {
			j = len(f.Params) - 1
		}
		q := f.Params[j]
		pt := sub.Apply(q.Type)
		if q.Vararg {
			if _, spread := a.(*syntax.Spread); !spread {
				pt = types.VarargElem(pt)
			}
		}
		if pt = s.final(pt); pt.K == types.Invalid || pt.HasVars() {
			return nil, types.InvalidType
		}
		pts[i] = pt
	}
	for _, q := range f.Params {
		if t := s.final(sub.Apply(q.Type)); q.Vararg && !t.HasVars() {
			vararg = t
		}
	}
	return pts, vararg
}

// clFitsButLambdas reports whether the elements of literal x but its
// lambdas fit their parameters for want: kotlinc doesn't analyze the
// lambdas while it resolves the call x is an argument of.
func (c *Checker) clFitsButLambdas(x *syntax.Call, want types.Type) bool {
	pts, _ := c.clElementTypes(x, want)
	if pts == nil {
		return false
	}
	for i, a := range x.Args {
		if !isLambdaElem(a) && !c.subtype(a.Type(), pts[i]) {
			return false
		}
	}
	return true
}

func (c *Checker) collectionLiteral1(x *syntax.Call, want types.Type, sink *system) types.Type {
	x.CL, x.Literal, x.Operator = true, false, false
	x.Sym, x.Builtin, x.ArgMap, x.Vararg = nil, 0, nil, types.InvalidType
	var plan *clPlan
	if c.clPlan != nil && c.clPlan.x == x {
		plan, c.clPlan = c.clPlan, nil
	}
	w, callWant := want, want
	if plan != nil {
		w, callWant = plan.by, noWant
		if plan.want.K != types.Invalid {
			callWant = plan.want
		}
	}
	flex := w // a platform collection is also the read-only one: List fits (Mutable)Collection<T>!
	if w.P || w.K == types.TypeVar && w.N {
		w = w.NonNull()
	}
	var cls *types.ClassSym
	switch {
	case plan != nil && plan.ambiguous:
		names := make([]string, len(plan.classes))
		for i, k := range plan.classes {
			names[i] = k.DisplayName()
		}
		c.errorf(x.P, "AMBIGUOUS_COLLECTION_LITERAL", "collection literal is ambiguous: its expected type's bounds give %s", strings.Join(names, ", "))
		return c.clUnresolved(x)
	case plan != nil && plan.unresolved:
		c.errorf(x.P, "UNRESOLVED_COLLECTION_LITERAL", "collection literal cannot be resolved: no operator 'of' in '%s', and 'List' is not its subtype", plan.by)
		return c.clUnresolved(x)
	case plan != nil && plan.tv:
		cls = plan.cls
	default:
		cls = c.clClass(w)
	}
	if cls != nil {
		if comp, static := c.clCompanion(cls); comp != nil {
			x.Operator = true
			if static {
				id := &syntax.Ident{Name: cls.DisplayName(), Implicit: true}
				id.P = x.P
				m := &syntax.Member{X: id, Name: "of"}
				m.P = x.P
				x.Fun = m
				return c.staticCall(x, m, cls, callWant, sink)
			}
			m := &syntax.Member{X: implicitObject(comp, x.P), Name: "of"}
			m.P = x.P
			x.Fun = m
			savedCall, savedComp := c.clOfCall, c.clOfComp
			c.clOfCall, c.clOfComp = x, comp
			defer func() { c.clOfCall, c.clOfComp = savedCall, savedComp }()
			return c.call(x, callWant, sink)
		}
		if f := clFactory(cls); f != "" {
			x.Fun = clCallee(f, x.P)
			return c.call(x, callWant, sink)
		}
	}
	if w.K == types.Unit && !w.N {
		// A Unit expected, as by return [1] in a function that returns
		// Unit: K2 resolves the literal as with no expected type, to
		// listOf, and the List doesn't fit.
		x.Fun = clCallee("kotlin.collections.listOf", x.P)
		return c.call(x, noWant, sink)
	}
	if !(plan != nil && plan.tv) && !c.clListOfNothing(w) && !(flex.P && c.clListOfNothing(flex)) {
		c.errorf(x.P, "UNRESOLVED_COLLECTION_LITERAL", "collection literal cannot be resolved: no operator 'of' in '%s', and 'List' is not its subtype", w)
		return c.clUnresolved(x)
	}
	x.Fun = clCallee("kotlin.collections.listOf", x.P)
	return c.call(x, callWant, sink)
}

// clStubPlan returns the plan of collection literal x where want, a
// variable a builder's lambda infers (see stubInference), is expected,
// as kotlinc resolves a literal by a PCLA variable: by the classes its
// constraints so far and its declared bounds give, x = [] of a
// Box<Z>.x for Z : Set<Int> calls setOf. The literal's call then
// constrains the variable as other calls do. It returns nil if want
// isn't such a variable.
func (c *Checker) clStubPlan(x *syntax.Call, want types.Type) *clPlan {
	w := want.NonNull()
	r := c.stub(w)
	if r == nil {
		return nil
	}
	saved := c.stubs
	c.stubs = nil
	trial, _ := r.buildShared(saved)
	c.stubs = saved
	tv := trial.byVar[w.Param()]
	if tv == nil {
		return nil
	}
	plan := &clPlan{x: x, by: want, want: want, tv: true}
	// The literal's call is checked against the variable's declared
	// bound, where it has one without variables, as the bound gives the
	// call's own variables their types in kotlinc's shared system:
	// x = ["!"] reports "!" for a Z : Set<Int>.
	var bound types.Type
	for _, b := range tv.v.Bounds {
		b = trial.apply(b)
		if b.Has(func(u types.Type) bool { return u.K == types.TypeVar }) || b.K == types.Any {
			continue
		}
		if bound.K != types.Invalid {
			bound = types.InvalidType
			break
		}
		bound = b
	}
	switch classes := c.clAtomClasses(trial, tv); len(classes) {
	case 1:
		plan.cls = classes[0]
		if bound.K != types.Invalid && want.K == types.TypeVar && !want.N {
			plan.want = bound
		}
	case 0:
		if list := c.clListType(); list.K != types.Invalid {
			lon := types.GenericType(list.C, []types.Arg{{T: types.NothingType}})
			if bound.K != types.Invalid && !c.subtype(lon, bound) {
				plan.unresolved = true
			} else if trial.sub(lon, w); !trial.ok {
				plan.unresolved = true
			}
		}
	default:
		plan.ambiguous, plan.classes = true, classes
	}
	return plan
}

// clUnresolved checks the elements of collection literal x, which
// resolves to nothing, without expected types.
func (c *Checker) clUnresolved(x *syntax.Call) types.Type {
	x.Fun = clCallee("kotlin.collections.listOf", x.P)
	for _, a := range x.Args {
		c.value(a, noWant)
	}
	return types.InvalidType
}

// clUnresolvedAt reports whether e is a collection literal that resolves
// to nothing (see clUnresolved): kotlinc's unresolved call of listOf,
// whose operators, as an unresolved call's, are missing
// (fallbackWithoutStdlib.kt).
func (c *Checker) clUnresolvedAt(e syntax.Expr) bool {
	x, ok := e.(*syntax.Call)
	return ok && x.CL && c.hasErrorAt(x.P, "unresolved reference: kotlin")
}

// clCallee returns the callee of a stdlib factory's call, by its
// qualified name, which no declaration of the code shadows.
func clCallee(name string, p syntax.Pos) syntax.Expr {
	parts := strings.Split(name, ".")
	id := &syntax.Ident{Name: parts[0], Implicit: true}
	id.P = p
	var e syntax.Expr = id
	for _, n := range parts[1:] {
		m := &syntax.Member{X: e, Name: n}
		m.P = p
		e = m
	}
	return e
}

// clAtom is a collection literal passed for a parameter whose type is a
// type variable, p: kotlinc's postponed ConeCollectionLiteralAtom, which
// resolves by the variable's bounds once the system has them (see
// resolveCLAtoms).
type clAtom struct {
	x  *syntax.Call
	p  types.Type
	at state // where x is: in a lambda's body, its scope
}

// clArgRes is the type and the system of a collection literal checked
// for a candidate's parameter (see clCandidates).
type clArgRes struct {
	t   types.Type
	sys *system
}

// clFlowProbe checks the elements of collection literal x, an argument
// checked after the call's other arguments (see clCandidates), and of the
// literals nested in it, in order, for what they tell the data flow: a
// contract's smart cast or a cast's reaches the arguments after the
// literal, y of f([checkList(y)], y.size) and of foo([y as String], y),
// as kotlinc's data flow follows the code's order. Their diagnostics are
// taken back: the literal is checked again once its class is known.
// Elements with lambdas or object expressions, which may run later, and
// with jumps or assignments, aren't.
func (c *Checker) clFlowProbe(x *syntax.Call) {
	n, nw := len(c.errs), len(c.warns)
	savedSink := c.sink
	c.sink = nil
	var walk func(l *syntax.Call)
	walk = func(l *syntax.Call) {
		for _, a := range l.Args {
			if e, ok := a.(*syntax.Call); ok && (e.CL || e.Literal) {
				walk(e)
				continue
			}
			probe := true
			syntax.Inspect(a, func(n any) bool {
				switch n.(type) {
				case *syntax.Lambda, *syntax.ObjectExpr, *syntax.Jump, *syntax.Assign:
					probe = false
				}
				return probe
			})
			if probe {
				c.value(a, noWant)
			}
		}
	}
	walk(x)
	c.sink = savedSink
	c.errs = c.errs[:n]
	for _, w := range c.warns[nw:] {
		delete(c.warned, warnKey{w.Pos, w.Name, w.Msg})
	}
	c.warns = c.warns[:nw]
}

// clDeferred reports whether a collection literal passed for parameter
// type p waits for the bounds of its variable.
func clDeferred(p types.Type) bool { return p.K == types.TypeVar }

// clArgFor checks collection literal x, passed for a candidate's
// parameter of type p, which is not a variable, into a system of its
// own, which the candidate's takes over: by p's class, without an
// expected type, if p has variables.
func (c *Checker) clArgFor(x *syntax.Call, p types.Type) clArgRes {
	q := c.clRefBounds(x, p)
	if q.K == types.Invalid {
		return c.clArgFor1(x, p)
	}
	n, nw := len(c.errs), len(c.warns)
	r := c.clArgFor1(x, p)
	if !slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return refAmbiguity(x, e) }) {
		return r
	}
	c.errs = c.errs[:n]
	for _, w := range c.warns[nw:] {
		delete(c.warned, warnKey{w.Pos, w.Name, w.Msg})
	}
	c.warns = c.warns[:nw]
	return c.clArgFor1(x, q)
}

func (c *Checker) clArgFor1(x *syntax.Call, p types.Type) clArgRes {
	inner := newSystem(c)
	c.sink = inner
	if !p.HasVars() {
		return clArgRes{c.value(x, p), inner}
	}
	c.clPlan = &clPlan{x: x, by: p}
	return clArgRes{c.value(x, noWant), inner}
}

// clCandidates checks the collection literals among the arguments of
// call x, x.Args[i] for i in args, for each candidate of cs whose
// parameter for it is not a type variable, as kotlinc resolves such a
// literal for each candidate: one whose literal resolves to nothing, or
// is wrong, is inapplicable. Of several candidates (probe), a literal's
// errors are taken back: the chosen one's literals are checked again
// (see clRecheck).
func (c *Checker) clCandidates(x *syntax.Call, cs []*candidate, args []int, probe bool) {
	// The candidates whose literals infer a variable into an empty
	// intersection, which K2 resolves with a warning: of several, it
	// calls one that resolves without, as ab([::materializeNumber]) of
	// ab(A) and ab(B), whose literals' fun interfaces return a String and
	// an Int, for fun <T : Number> materializeNumber(): T
	// (multipleOverloads/callableReferenceInCLSamConverted.kt).
	var emptyIntersection map[*candidate]bool
	defer func() {
		if len(emptyIntersection) == 0 || !slices.ContainsFunc(cs, func(cd *candidate) bool { return !cd.clFailed && !emptyIntersection[cd] }) {
			return
		}
		for cd := range emptyIntersection {
			cd.clFailed = true
		}
	}()
	for _, cd := range cs {
		for _, i := range args {
			p := cd.params[i]
			if clDeferred(p) {
				continue
			}
			n := len(c.errs)
			lit := x.Args[i].(*syntax.Call)
			r := c.clArgFor(lit, p)
			if probe && c.clRefsMiss(lit, p) {
				if emptyIntersection == nil {
					emptyIntersection = map[*candidate]bool{}
				}
				emptyIntersection[cd] = true
			}
			if probe && len(c.errs) == n && !p.HasVars() && r.t.K != types.Invalid && slices.ContainsFunc(lit.Args, isLambdaElem) && c.clFitsButLambdas(lit, p) {
				// Of a literal whose lambdas don't fit p, the call is
				// applicable all the same: kotlinc doesn't analyze them
				// while it resolves the call (see clRecheck).
				r = clArgRes{t: p, sys: newSystem(c)}
			}
			if len(c.errs) > n {
				// As kotlinc, which doesn't analyze the literal's lambdas
				// while it resolves the call it is an argument of, not by
				// their errors.
				spans := lambdaSpans(lit)
				if probe && !p.HasVars() {
					// And a lambda's own, as { } for () -> Int, where it
					// is for a function type.
					if pts, _ := c.clElementTypes(lit, p); pts != nil {
						for j, a := range lit.Args {
							if l, ok := a.(*syntax.Lambda); ok && l.Ref == nil && pts[j].IsFunc() {
								to := l.P
								to.Col++
								spans = append(spans, syntax.Span{From: l.P, To: to})
							}
						}
					}
				}
				for _, e := range c.errs[n:] {
					if (!slices.ContainsFunc(spans, func(sp syntax.Span) bool { return sp.Contains(e.Pos) }) && !refAmbiguity(lit, e)) || !probe {
						cd.clFailed = true
					}
				}
				if probe {
					c.errs = c.errs[:n]
				}
			}
			if probe && !cd.clFailed && cd.sys != nil && r.t.K != types.Invalid && c.clOutOfBounds(cd.sys, r, p) {
				// Out of the declared bounds of the candidate's type
				// parameters, as [{ -> 42 }] of <T : CharSequence>
				// f(Set<T>): kotlinc finds the candidate's system
				// contradictory.
				cd.clFailed = true
			}
			if cd.cl == nil {
				cd.cl = map[int]clArgRes{}
			}
			cd.cl[i] = r
		}
	}
}

// clRefsMiss reports whether an element of literal x that is a callable
// reference to generic functions can't return what its element type for
// parameter type p wants (see genericRefMisses).
func (c *Checker) clRefsMiss(x *syntax.Call, p types.Type) bool {
	if p.HasVars() || !slices.ContainsFunc(x.Args, func(a syntax.Expr) bool { l, ok := a.(*syntax.Lambda); return ok && l.Ref != nil }) {
		return false
	}
	n := len(c.errs)
	pts, _ := c.clElementTypes(x, p)
	c.errs = c.errs[:n]
	for j, a := range x.Args {
		if l, ok := a.(*syntax.Lambda); ok && l.Ref != nil && j < len(pts) && c.genericRefMisses(nil, l, pts[j]) {
			return true
		}
	}
	return false
}

// clOutOfBounds reports whether literal r, passed for p, puts a
// variable of sys out of its declared bounds once sys is complete.
func (c *Checker) clOutOfBounds(sys *system, r clArgRes, p types.Type) bool {
	n := len(c.errs)
	defer func() { c.errs = c.errs[:n] }()
	trial := sys.clone()
	if r.sys != nil {
		trial.merge(r.sys.clone())
	}
	trial.sub(r.t, p)
	if !trial.ok {
		return false
	}
	trial.complete()
	for _, tv := range trial.vars {
		if tv.boundErr {
			return true
		}
	}
	// The literal's lambdas, still to be checked, by their shape: a
	// function type, out of a parameter's declared bound CharSequence.
	for _, l := range trial.lambdas {
		want := trial.final(l.p)
		if l.p.K != types.TypeVar || want.K == types.Invalid || want.HasVars() {
			continue
		}
		fits := false
		for _, n := range []int{len(l.l.Params), 1} {
			params := make([]types.Type, n)
			for i := range params {
				params[i] = types.AnyType.Nullable()
			}
			if c.subtype(c.u.ext.funcs.Type(params, types.NothingType), want) {
				fits = true
			}
			if l.l.Arrow || len(l.l.Params) > 0 {
				break
			}
		}
		if !fits {
			return true
		}
	}
	return false
}

// clRecheck checks the collection literals of call x again for cd, the
// candidate chosen of several (see clCandidates), with their errors, so
// that they are its literals' calls.
func (c *Checker) clRecheck(cd *candidate, x *syntax.Call) {
	cl := make(map[int]clArgRes, len(cd.cl))
	for i := range cd.cl {
		cl[i] = c.clArgFor(x.Args[i].(*syntax.Call), cd.params[i])
	}
	cd.cl = cl
}

// clOuterFailed checks the collection literals of call x, x.Args[i] for
// i in args, which no candidate, or several, take: as kotlinc, each
// resolves as without an expected type, to the fallback listOf, which
// without the stdlib is unresolved (overloadsByDifferentCollections.kt,
// nestedInCollectionLiteral.kt).
func (c *Checker) clOuterFailed(x *syntax.Call, args []int) {
	for _, i := range args {
		c.value(x.Args[i], noWant)
	}
}

// resolveCLAtoms resolves the collection literals passed for parameters
// whose types are variables (see clAtom), the readiest first, as
// kotlinc's completion analyzes them: those whose variable is fixed,
// then those its bounds give one class, then those that fall back to a
// List, then those its bounds give several, which are ambiguous. Each
// literal's call is checked without an expected type, and constrains the
// parameter's type by its own.
func (s *system) resolveCLAtoms() { s.resolveCLAtomsIf(nil) }

// resolveCLAtomsBeforeLambdas resolves the collection literals of s whose
// variable the parameter types of a lambda pending in s mention, before
// the lambda runs, as kotlinc analyzes a literal's postponed atom before
// a lambda whose input types it constrains: the T of foo([""]) { x ->
// x.impl() }, for foo(x: T, y: (T) -> Unit) and an expected
// MyList<CharSequence>, is the literal's MyList<String> (KT-80500). One
// whose variable's bounds give several classes is ambiguous then, as
// [1] of dubRun([1], mutableSetOf(2)) { 42 }, for <T : Set<*>> dubRun(x:
// T, y: T, b: (T) -> R) (nestedCallWithCLMustResolveFully.kt).
func (s *system) resolveCLAtomsBeforeLambdas() {
	if len(s.clAtoms) == 0 || len(s.lambdas) == 0 {
		return
	}
	var inputs []types.Type
	for _, pl := range s.lambdas {
		inputs = append(inputs, s.c.inputs(s, pl)...)
	}
	s.resolveCLAtomsIf(func(a clAtom, rank int) bool {
		tv := s.unfixedVar(s.apply(a.p).NonNull())
		if tv == nil {
			return false
		}
		return slices.ContainsFunc(inputs, func(in types.Type) bool {
			return s.apply(in).Has(func(u types.Type) bool { return s.unfixedVar(u.NonNull()) == tv })
		})
	})
}

// resolveCLAtomsIf resolves the collection literals of s that ok accepts,
// by how ready they are (see clState), or all of them if ok is nil.
func (s *system) resolveCLAtomsIf(ok func(a clAtom, rank int) bool) {
	c := s.c
	for len(s.clAtoms) > 0 {
		var plan clPlan
		at, rank := -1, 0
		for i, a := range s.clAtoms {
			p, r := s.clState(a)
			if ok != nil && !ok(a, r) {
				continue
			}
			// Of equally ready ones, the first in the source, as
			// kotlinc's postponed atoms are: [] before [s] of
			// myInWithUB([], id([s])).
			if at < 0 || r < rank || r == rank && a.x.P.Before(s.clAtoms[at].x.P) {
				plan, at, rank = p, i, r
			}
		}
		if at < 0 {
			return
		}
		a := s.clAtoms[at]
		s.clAtoms = slices.Delete(slices.Clone(s.clAtoms), at, at+1)
		saved := c.state
		// A non-empty literal whose variable's declared bound is of its
		// class may be resolved again by the bound (see clBoundWant).
		bound := types.InvalidType
		if len(a.x.Args) > 0 {
			bound = s.clBoundWant(a, plan)
		}
		var before, inner, own *system
		n, nw := len(c.errs), len(c.warns)
		if bound.K != types.Invalid {
			before = s.clone()
		}
		resolve := func(want types.Type) types.Type {
			inner = newSystem(c)
			p := plan
			c.state = a.at
			c.clPlan, c.sink = &p, inner
			if want.K != types.Invalid {
				// Of a known type, as one passed for it, its call
				// completes on its own.
				c.clPlan, c.sink = nil, nil
			}
			t := c.value(a.x, want)
			c.state = saved
			if before != nil {
				own = inner.clone()
			}
			// The literal's call writes its results before the calls it
			// is an argument of check it.
			fixups := s.fixups
			s.fixups = nil
			s.merge(inner)
			s.fixups = append(s.fixups, fixups...)
			return t
		}
		t := resolve(noWant)
		if t.K != types.Invalid && before != nil && !own.clFitsBound(t, bound) {
			// Its type out of its variable's bound, the bound is its
			// expected type, as kotlinc resolves the literal with its
			// type a subtype of the variable, whose bound gives its
			// elements': [null] of <Z : MyList<String>> f(z: Z) is the
			// null's error (testsWithId.kt, declaredUpperBounds.kt).
			c.errs = c.errs[:n]
			for _, w := range c.warns[nw:] {
				delete(c.warned, warnKey{w.Pos, w.Name, w.Msg})
			}
			c.warns = c.warns[:nw]
			*s = *before
			t = resolve(bound)
		}
		if t.K != types.Invalid {
			trial := s.clone()
			if trial.sub(t, a.p); trial.ok {
				*s = *trial
			} else {
				s.fixups = append(s.fixups, func(s *system) {
					if want := s.final(a.p); !c.clMismatch(a.x, want) {
						c.errorf(a.x.P, "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is %s but %s was expected", a.x.Type(), want)
					}
				})
			}
		}
		if len(inner.lambdas) > 0 {
			// The literal's lambdas, which the call's own have run
			// before: setOf's { x -> } of select(setOf(), [{ x -> }]).
			c.state = a.at
			c.runLambdas(s, false)
			c.state = saved
		}
	}
}

// clBoundWant returns the declared bound of the variable that collection
// literal atom a, resolved by plan through a class, is passed for, which
// is of the class and has no variables, or the invalid type if it has
// none or several.
func (s *system) clBoundWant(a clAtom, plan clPlan) types.Type {
	c := s.c
	tv := s.unfixedVar(s.apply(a.p).NonNull())
	if tv == nil || !plan.tv || plan.cls == nil {
		return types.InvalidType
	}
	want := types.InvalidType
	for _, b := range tv.v.Bounds {
		b = s.apply(b)
		if b.HasVars() || c.clClass(b.NonNull()) != plan.cls {
			continue
		}
		if want.K != types.Invalid && !c.sameType(want, b) {
			return types.InvalidType
		}
		want = b
	}
	return want
}

// clFitsBound reports whether the type t of a collection literal, whose
// call's own system is s, can be a subtype of bound once s is complete.
func (s *system) clFitsBound(t, bound types.Type) bool {
	c := s.c
	n := len(c.errs)
	defer func() { c.errs = c.errs[:n] }()
	trial := s.clone()
	if trial.sub(t, bound); !trial.ok {
		return false
	}
	trial.complete()
	return trial.ok && len(trial.errs) == 0
}

// clState returns how collection literal atom a resolves in s, and how
// ready it is: 0 if its parameter's type is not a variable any more, 1
// if the variable's bounds give one class, 2 if none, 3 if several.
func (s *system) clState(a clAtom) (clPlan, int) {
	c := s.c
	pt := s.apply(a.p)
	tv := s.unfixedVar(pt.NonNull())
	if pt.K != types.TypeVar || tv == nil {
		return clPlan{x: a.x, by: pt}, 0
	}
	plan := clPlan{x: a.x, by: pt, tv: true}
	switch classes := c.clAtomClasses(s, tv); len(classes) {
	case 1:
		plan.cls = classes[0]
		return plan, 1
	case 0:
		if list := c.clListType(); list.K != types.Invalid {
			trial := s.clone()
			if trial.sub(types.GenericType(list.C, []types.Arg{{T: types.NothingType}}), pt); !trial.ok {
				plan.unresolved = true
			}
		}
		return plan, 2
	default:
		plan.ambiguous, plan.classes = true, classes
		return plan, 3
	}
}

// clListType returns the List class's type, or the invalid type.
func (c *Checker) clListType() types.Type {
	var list *types.ClassSym
	if c.u.ext.kotlin {
		list = c.u.ext.kclass("kotlin/collections/List")
	} else {
		list = c.u.ext.class("java/util/List")
	}
	if list == nil {
		return types.InvalidType
	}
	return types.ClassType(list)
}

// clAtomClasses returns the classes that the constraints of variable tv,
// and of the variables it shallowly depends on, give a collection
// literal to resolve by, as kotlinc's
// StateProducerForAtomWithExpectedTypeAsStaticReceiver: of each
// variable's, those of its lower constraints that declare an operator of
// or have a stdlib factory, and the most specific of its upper ones, or
// all of them if none is.
func (c *Checker) clAtomClasses(s *system, tv *tvar) []*types.ClassSym {
	var out []*types.ClassSym
	union := func(ks []*types.ClassSym) {
		for _, k := range ks {
			if !slices.Contains(out, k) {
				out = append(out, k)
			}
		}
	}
	add := func(set []*types.ClassSym, t types.Type) []*types.ClassSym {
		t = s.apply(t)
		if t.K == types.TypeVar {
			return set
		}
		if k := c.clClass(t.NonNull()); k != nil && !slices.Contains(set, k) && c.clDeclaresOf(k) {
			set = append(set, k)
		}
		return set
	}
	seen := map[*tvar]bool{}
	var visit func(tv *tvar)
	visit = func(tv *tvar) {
		seen[tv] = true
		var lo, up []*types.ClassSym
		for _, l := range tv.lower {
			lo = add(lo, l)
		}
		for _, u := range tv.upper {
			up = add(up, u)
		}
		for _, b := range tv.v.Bounds {
			up = add(up, b)
		}
		union(lo)
		if k := c.mostSpecificClass(up); k != nil {
			up = []*types.ClassSym{k}
		}
		union(up)
		var deps []*tvar
		for _, t := range slices.Concat(tv.lower, tv.upper) {
			if uv := s.unfixedVar(s.apply(t).NonNull()); uv != nil {
				deps = append(deps, uv)
			}
		}
		for _, o := range s.vars {
			if o.fixed || seen[o] {
				continue
			}
			for _, t := range slices.Concat(o.lower, o.upper) {
				if uv := s.unfixedVar(s.apply(t).NonNull()); uv == tv {
					deps = append(deps, o)
					break
				}
			}
		}
		for _, d := range deps {
			if !seen[d] {
				visit(d)
			}
		}
	}
	visit(tv)
	return out
}

// clMismatch checks collection literal x, whose type doesn't fit want,
// the type inferred for its parameter, again where want is expected, so
// that its elements that don't fit are reported, as kotlinc reports the
// constraints of its arguments that contradict the parameter's. It
// reports whether it reported errors.
func (c *Checker) clMismatch(x *syntax.Call, want types.Type) bool {
	if want.K == types.Invalid || want.HasVars() || c.subtype(x.Type(), want) {
		return false
	}
	n := len(c.errs)
	c.value(x, want)
	return len(c.errs) > n
}

// lambdaSpans returns the spans of the bodies of the lambdas in x.
func lambdaSpans(x syntax.Expr) []syntax.Span {
	var out []syntax.Span
	syntax.Inspect(x, func(n any) bool {
		if l, ok := n.(*syntax.Lambda); ok && l.Ref == nil {
			// Its body's, not the lambda's own, which doesn't fit a type
			// that is no function type.
			from, end := l.P, l.Body.End
			from.Col++
			end.Col++
			out = append(out, syntax.Span{From: from, To: end})
			return false
		}
		return true
	})
	return out
}

// isLambdaElem reports whether a, an element of a literal, is a lambda,
// not a callable reference, which kotlinc resolves eagerly.
func isLambdaElem(a syntax.Expr) bool { l, ok := a.(*syntax.Lambda); return ok && l.Ref == nil }

// tailCL returns the collection literal lambda l ends with, if any.
func (c *Checker) tailCL(l *syntax.Lambda) *syntax.Call {
	if l.Body == nil {
		return nil
	}
	if x, ok := tailExpr(l.Body).(*syntax.Call); ok && x.CL && c.clOn() {
		return x
	}
	return nil
}

// clBranch returns the collection literal that branch b of an if or when
// is, if it is only one.
func (c *Checker) clBranch(b *syntax.Block) *syntax.Call {
	if b == nil || len(b.Stmts) != 1 || !c.clOn() {
		return nil
	}
	if es, ok := b.Stmts[0].(*syntax.ExprStmt); ok {
		return c.clArg(es.X)
	}
	return nil
}

// clDeep reports whether branch b of an if or when is a collection
// literal, or an if or a when whose branches are, at any depth: one
// whose literals take their class from the other branches, which it
// is checked after.
func (c *Checker) clDeep(b *syntax.Block) bool {
	if c.clBranch(b) != nil {
		return true
	}
	if b == nil || len(b.Stmts) != 1 || !c.clOn() {
		return false
	}
	es, ok := b.Stmts[0].(*syntax.ExprStmt)
	if !ok {
		return false
	}
	switch x := es.X.(type) {
	case *syntax.If:
		return x.Else != nil && (c.clDeep(x.Then) || c.clDeep(x.Else))
	case *syntax.When:
		for _, br := range x.Branches {
			if c.clDeep(br.Body) {
				return true
			}
		}
	}
	return false
}

// clBranchFor prepares the check of branch b, which clDeep holds of, of
// an if or a when without an expected type, whose other branches, and
// those of the ifs and whens it is a branch of, have types ts: a
// literal's class comes from them, and a nested if's or when's literals
// take it from them too.
func (c *Checker) clBranchFor(b *syntax.Block, ts []types.Type) {
	if lit := c.clBranch(b); lit != nil {
		c.clBranchPlan(lit, ts...)
		return
	}
	c.clOuter = ts
}

// takeCLOuter returns and clears clOuter, for the if or when it was set
// for.
func (c *Checker) takeCLOuter() []types.Type {
	ts := c.clOuter
	c.clOuter = nil
	return ts
}

// clBranchPlan sets how collection literal x, a branch of an if, a when
// or an elvis without an expected type, resolves: as kotlinc's argument
// of the branches' synthetic select call, whose variable the other
// branches' types ts bound, by the classes of those that declare an
// operator of. Without one, it falls back to listOf.
func (c *Checker) clBranchPlan(x *syntax.Call, ts ...types.Type) {
	if x == nil {
		return
	}
	var classes []*types.ClassSym
	for _, t := range ts {
		switch t.K {
		case types.Invalid, types.Nothing, types.Null, types.TypeVar:
			continue
		}
		if k := c.clClass(t.NonNull()); k != nil && !slices.Contains(classes, k) && c.clDeclaresOf(k) {
			classes = append(classes, k)
		}
	}
	plan := &clPlan{x: x, by: noWant, tv: true}
	switch len(classes) {
	case 0:
		return
	case 1:
		plan.cls = classes[0]
	default:
		plan.ambiguous, plan.classes = true, classes
	}
	c.clPlan = plan
}

// pendingType returns the type of branch b, of type t when checked: a
// pending one's call's, with its variables, or its expression's.
func pendingType(pending []pendingBranch, b *syntax.Block, t types.Type) types.Type {
	for _, p := range pending {
		if p.body == b && p.sys != nil {
			return p.t
		}
	}
	if b != nil && len(b.Stmts) == 1 {
		// Not the Unit of a statement's branch.
		if es, ok := b.Stmts[0].(*syntax.ExprStmt); ok && es.X.Type().K != types.Invalid {
			return es.X.Type()
		}
	}
	return t
}

// clResolvesBy reports whether a collection literal resolves by expected
// type want alone: its class has an operator of or a factory, or a List
// fits it, or it is Unit.
func (c *Checker) clResolvesBy(want types.Type) bool {
	w := want
	if w.P {
		w = w.NonNull()
	}
	if w.K == types.Unit && !w.N || c.clListOfNothing(w) || want.P && c.clListOfNothing(want) {
		return true
	}
	cls := c.clClass(w)
	if cls == nil {
		return false
	}
	if comp, _ := c.clCompanion(cls); comp != nil {
		return true
	}
	return clFactory(cls) != ""
}

// clTryPlan sets how collection literal x, a catch block of a try, or
// its try block where want alone can't resolve it, expecting want, whose
// other blocks are of types ts, resolves: kotlinc checks a try's blocks
// without their expected type, as the arguments of a synthetic call
// whose variable want bounds from above, so that the classes of ts and
// want's, if it declares an operator of, make the literal's, as
// MutableSet's of try { mutableSetOf() } catch (e: E) { [] } expecting a
// MutableCollection<Int>, and a Set<Int> makes it ambiguous.
func (c *Checker) clTryPlan(x *syntax.Call, want types.Type, ts ...types.Type) {
	c.clBranchPlan(x, ts...)
	plan := c.clPlan
	if plan == nil || plan.x != x || want.K == types.Invalid {
		return
	}
	plan.want = want
	k := c.clClass(want.NonNull())
	if k == nil || !c.clDeclaresOf(k) || k == plan.cls || slices.Contains(plan.classes, k) {
		return
	}
	if !plan.ambiguous {
		plan.classes = []*types.ClassSym{plan.cls}
	}
	plan.ambiguous, plan.cls, plan.classes = true, nil, append(plan.classes, k)
}

// clFits reports whether collection literal x resolves, without errors
// but in its lambdas, for parameter type p, which has no variables.
func (c *Checker) clFits(x *syntax.Call, p types.Type) (fits bool) {
	n, sink, flow := len(c.errs), c.sink, c.markFlow()
	defer func() {
		c.errs, c.sink = c.errs[:n], sink
		if !fits {
			// The assignments of the lambdas of a literal that isn't
			// a p: those of the one that is are its check's.
			c.resetFlow(flow)
		}
	}()
	r := c.clArgFor(x, p)
	spans := lambdaSpans(x)
	for _, e := range c.errs[n:] {
		if !slices.ContainsFunc(spans, func(sp syntax.Span) bool { return sp.Contains(e.Pos) }) {
			return false
		}
	}
	if r.t.K == types.Invalid {
		return false
	}
	if slices.ContainsFunc(x.Args, isLambdaElem) && c.clFitsButLambdas(x, p) {
		return true
	}
	trial := r.sys.clone()
	trial.lambdas = nil
	m := len(trial.errs)
	if trial.sub(r.t, p); !trial.ok {
		return false
	}
	trial.complete()
	return trial.ok && len(trial.errs) == m && c.subtype(trial.final(r.t), p)
}

// refAmbiguity reports whether e is the ambiguity of a callable
// reference among the elements of literal x, which kotlinc postpones as
// it does a lambda, while it resolves the call x is an argument of.
func refAmbiguity(x *syntax.Call, e *syntax.Error) bool {
	if e.Name != "OVERLOAD_RESOLUTION_AMBIGUITY" {
		return false
	}
	for _, a := range x.Args {
		if l, ok := a.(*syntax.Lambda); ok && l.Ref != nil && syntax.StartPos(l) == e.Pos || ok && l.Ref != nil && l.P == e.Pos {
			return true
		}
	}
	return false
}

// clAnnotationResolution reports whether the literals of annotation
// arguments are resolved as collection literals, by their expected type
// (CollectionLiteralsBasedAnnotationResolution, which CollectionLiterals
// needs), rather than as the legacy array literals.
func (c *Checker) clAnnotationResolution() bool {
	return c.u.features.On(langfeat.CollectionLiterals) || c.u.features.On(langfeat.CollectionLiteralsBasedAnnotationResolution)
}

// clOnlyResults reports whether every value lambda l results in, its last
// expression and those of its returns, through the branches of an if or a
// when, is a collection literal, [it] or return@l []. K2 leaves such
// literals postponed while it chooses a candidate by the lambda's result
// type: none has a type to choose by then. It returns the literals, or
// nil if l has another result.
func clOnlyResults(l *syntax.Lambda) []*syntax.Call {
	var lits []*syntax.Call
	var leaf func(e syntax.Expr) bool
	block := func(b *syntax.Block) bool {
		if b == nil || len(b.Stmts) == 0 {
			return false
		}
		es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt)
		return ok && leaf(es.X)
	}
	leaf = func(e syntax.Expr) bool {
		switch e := e.(type) {
		case *syntax.Call:
			if e.Literal || e.CL {
				lits = append(lits, e)
				return true
			}
		case *syntax.If:
			return e.Else != nil && block(e.Then) && block(e.Else)
		case *syntax.When:
			if len(e.Branches) == 0 || !e.Branches[len(e.Branches)-1].Else {
				return false
			}
			for _, b := range e.Branches {
				if !block(b.Body) {
					return false
				}
			}
			return true
		case *syntax.Jump:
			return true // a value of the returns below, or none
		}
		return false
	}
	if !block(l.Body) {
		return nil
	}
	ok := true
	syntax.Inspect(l.Body, func(n any) bool {
		switch n := n.(type) {
		case *syntax.LocalFun, *syntax.LocalClass, *syntax.ObjectExpr:
			return false
		case *syntax.Lambda:
			return n.Label != l.Label
		case *syntax.Jump:
			if n.Kind == syntax.RETURN && n.Label == l.Label && (n.X == nil || !leaf(n.X)) {
				ok = false
			}
		}
		return ok
	})
	if !ok {
		return nil
	}
	return lits
}

// clBranchArg reports whether argument a of a call is an if or a when
// whose branches are collection literals, at any depth (see clDeep).
func (c *Checker) clBranchArg(a syntax.Expr) bool {
	if !c.clOn() || c.annotDefault || c.annotArgs > 0 {
		return false
	}
	switch x := a.(type) {
	case *syntax.If:
		return x.Else != nil && (c.clDeep(x.Then) || c.clDeep(x.Else))
	case *syntax.When:
		return branchValue(x) && slices.ContainsFunc(x.Branches, func(br *syntax.WhenBranch) bool { return c.clDeep(br.Body) })
	}
	return false
}

// clBranchProbe checks argument a of a call of several candidates, an if
// or a when that clBranchArg holds of, for the data flow, and returns the
// join of its branches' types but its literals': as kotlinc's synthetic
// call's postponed literals, they don't make a candidate inapplicable,
// but its other branches do, f(Set<Int>) of f(if (c) [1] else s), not
// f(String). Its diagnostics are taken back: it is checked again for the
// candidate chosen (see clBranchArgFor), or without an expected type
// (see clBranchFallback).
func (c *Checker) clBranchProbe(a syntax.Expr) types.Type {
	n, nw := len(c.errs), len(c.warns)
	savedSink := c.sink
	c.sink = nil
	c.value(a, noWant)
	c.sink = savedSink
	c.errs = c.errs[:n]
	for _, w := range c.warns[nw:] {
		delete(c.warned, warnKey{w.Pos, w.Name, w.Msg})
	}
	c.warns = c.warns[:nw]
	return c.clOtherBranches(a)
}

// clOtherBranches returns the join of the types of the branches of if or
// when e, checked, but those that are collection literals, at any depth:
// Nothing if all are.
func (c *Checker) clOtherBranches(e syntax.Expr) types.Type {
	var bodies []*syntax.Block
	switch x := e.(type) {
	case *syntax.If:
		bodies = []*syntax.Block{x.Then, x.Else}
	case *syntax.When:
		for _, br := range x.Branches {
			bodies = append(bodies, br.Body)
		}
	}
	t := types.NothingType
	for _, b := range bodies {
		bt := types.NothingType
		switch {
		case c.clBranch(b) != nil:
		case len(b.Stmts) == 1 && c.clDeep(b):
			bt = c.clOtherBranches(b.Stmts[0].(*syntax.ExprStmt).X)
		case b.T.K != types.Invalid:
			bt = b.T
		default:
			return types.InvalidType
		}
		j, ok := c.joinBranches(t, bt, noWant, e.Pos())
		if !ok {
			return types.InvalidType
		}
		t = j
	}
	return t
}

// clBranchArgFor checks argument a, which clBranchArg holds of, again for
// the candidate chosen, whose parameter for it is p, in system sys: its
// literals resolve by p.
func (c *Checker) clBranchArgFor(a syntax.Expr, sys *system, p types.Type) types.Type {
	if !p.HasVars() {
		return c.value(a, p)
	}
	inner := newSystem(c)
	c.branchSink, c.branchArg = inner, true
	t := c.value(a, noWant)
	c.branchSink, c.branchArg = nil, false
	inner.fixups = append(inner.fixups, func(s *system) { a.SetType(s.final(t)) })
	sys.merge(inner)
	sys.sub(t, p)
	return t
}

// clBranchFallback checks the arguments of call x, x.Args[i] for i in
// args, which clBranchArg holds of, without an expected type, as kotlinc
// once no candidate, or several, take them, and reports whether a
// literal's call couldn't be inferred.
func (c *Checker) clBranchFallback(x *syntax.Call, args []int) bool {
	uninferred := false
	for _, i := range args {
		n := len(c.errs)
		c.value(x.Args[i], noWant)
		uninferred = uninferred || slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Name == "CANNOT_INFER_PARAMETER_TYPE" })
	}
	return uninferred
}

// clVacant reports whether branch b of an if or when is a collection
// literal whose elements, if any, are such literals too, as [] and [[]]:
// one that nothing in it infers the elements of.
func (c *Checker) clVacant(b *syntax.Block) bool {
	lit := c.clBranch(b)
	return lit != nil && clVacantLit(lit)
}

func clVacantLit(x *syntax.Call) bool {
	for _, a := range x.Args {
		if e, ok := a.(*syntax.Call); !ok || !(e.Literal || e.CL) || !clVacantLit(e) {
			return false
		}
	}
	return true
}

// clRefBounds returns p, the parameter type of a candidate collection
// literal x is passed for, with its variables replaced by their declared
// bounds, if x has callable references and those bounds are function
// types without variables, or else the invalid type: as kotlinc resolves
// the references by those bounds, Z::d of f([Z::d]) for
// <T : () -> Int> f(x: List<T>), X.d, not Y.d. clArgFor checks x for
// it if a reference is ambiguous without.
func (c *Checker) clRefBounds(x *syntax.Call, p types.Type) types.Type {
	if !p.HasVars() || !slices.ContainsFunc(x.Args, func(a syntax.Expr) bool { l, ok := a.(*syntax.Lambda); return ok && l.Ref != nil }) {
		return types.InvalidType
	}
	sub := types.Subst{}
	ok := true
	p.Has(func(u types.Type) bool {
		if u.K != types.TypeVar {
			return false
		}
		bs := u.Param().Bounds
		if len(bs) != 1 || bs[0].HasVars() || bs[0].HasParams() || !bs[0].Flex().IsFunc() {
			ok = false
			return true
		}
		sub[u.Param()] = types.Arg{T: bs[0]}
		return false
	})
	if !ok {
		return types.InvalidType
	}
	return sub.Apply(p)
}
