package check

import (
	"maps"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Definite assignment: a local or a class property declared without a
// value (types.VarSym.Deferred) must be assigned before it is read, and a
// val only once. The analysis walks a checked body as its code runs:
// branches are walked apart and joined, a loop's body twice, so that a val
// assigned in it is assigned again, and code after a jump is dead. A
// variable is definitely assigned after a join if it is on every path
// that reaches it, and maybe assigned if it is on any.

// daState is what is known at one point of the code.
type daState struct {
	def, maybe map[*types.VarSym]bool
	dead       bool // no path reaches this point
}

func newDAState() *daState {
	return &daState{def: map[*types.VarSym]bool{}, maybe: map[*types.VarSym]bool{}}
}

func (s *daState) clone() *daState {
	c := &daState{def: make(map[*types.VarSym]bool, len(s.def)), maybe: make(map[*types.VarSym]bool, len(s.maybe)), dead: s.dead}
	for v := range s.def {
		c.def[v] = true
	}
	for v := range s.maybe {
		c.maybe[v] = true
	}
	return c
}

// mergeMaybe adds what o maybe assigns to s.
func (s *daState) mergeMaybe(o *daState) {
	for v := range o.maybe {
		s.maybe[v] = true
	}
}

// join returns the state where the paths of states meet.
func join(states ...*daState) *daState {
	var out *daState
	for _, s := range states {
		switch {
		case s.dead:
		case out == nil:
			out = s.clone()
		default:
			for v := range out.def {
				if !s.def[v] {
					delete(out.def, v)
				}
			}
			out.mergeMaybe(s)
		}
	}
	if out == nil {
		// No path reaches the point: what all the dead ones assign is
		// assigned, as K2's analysis of dead code has it.
		for _, s := range states {
			if out == nil {
				out = s.clone()
				continue
			}
			for v := range out.def {
				if !s.def[v] {
					delete(out.def, v)
				}
			}
			out.mergeMaybe(s)
		}
		if out == nil {
			out = newDAState()
		}
		out.dead = true
	}
	return out
}

// deadCopy returns a copy of s that no path reaches, for a join: the
// state at the end of a loop that only a break leaves.
func deadCopy(s *daState) *daState {
	c := s.clone()
	c.dead = true
	return c
}

// assignment checks the definite assignment of a function body or of a
// class's constructor code.
type assignment struct {
	c       *Checker
	cls     *types.ClassSym       // the class whose properties are tracked, if any
	depth   map[*types.VarSym]int // tracked variables, by the lambda depth they are declared at
	lambdas int                   // the lambdas and local functions the code is in
	// foreign > 0 while the walk is in code that its own walk checks:
	// the members of a local class or an object expression, walked only
	// for the captured local vals they assign (see foreignMembers).
	foreign int
	quiet   int // >0 while a loop's body is walked the first time
	// reported are the reads reported as before assignment: each is, as
	// in kotlinc, but once, though the code may be walked again.
	reported map[syntax.Pos]bool
	loops    []*daLoop // the loops the code is in, innermost last
	once     []*daOnce // the lambdas called once that the code is in
	// inlineLoops are the lambdas of inline functions without contracts
	// that the code is in (see inlineLoop).
	inlineLoops []*daOnce
	// inited are the tracked properties with an initializer or a
	// delegate, which only reads are checked for.
	inited map[*types.VarSym]bool
	// delegated are those of inited with a delegate, whose reads by the
	// class's interface delegation kotlinc doesn't report.
	delegated map[*types.VarSym]bool
	inSupers  bool // walking the class's superclass call and delegates
	// objectSuper is set while walking an object's superclass call, whose
	// bare-name reads of the object's properties are reported as kotlinc
	// does (INSTANCE_ACCESS_BEFORE_SUPER_CALL, by selfCalls), not as reads
	// of uninitialized variables. A qualified Obj.x still is one.
	objectSuper bool
	bareMember  bool // walking a bare name's member expansion in objectSuper
	// consts are those of inited that are const, which only another
	// const's initializer (constInit) can read before they are assigned.
	consts    map[*types.VarSym]bool
	constInit bool
	// inPlaceLambdas are those of the lambdas the code is in that a
	// contract says are called in place, though maybe not once.
	inPlaceLambdas int
	// calledInPlace counts the lambdas the code is in that a contract
	// says are called in place, inlined or not: a val they assign is
	// reassigned, not captured, to kotlinc.
	calledInPlace int
	// concurrent counts, for the vals that more than one lambda of a
	// call assigns, each called once, the walks of those lambdas the
	// code is in: as K2 has it, they may run in either order, so each
	// assignment may be a reassignment (KT-59669).
	concurrent map[*types.VarSym]int
	// lastLambda is the state at the end of the lambda last walked.
	lastLambda *daState
	// libOnce counts the lambdas called once by functions of the class
	// path that the code is in: kotlinc doesn't report the properties
	// they read, as it does for its own functions'.
	libOnce int
	// rets are the states at the returns from the secondary constructor
	// walked, if one is.
	rets []*daState
	// comp is the companion object of the enum class whose constructor
	// code is walked, which isn't initialized before its entries are.
	comp *types.ClassSym
	// entries are the entries of the enum class whose constructor code
	// is walked that aren't created yet: all of them in the class's own
	// code, an entry and those after it in its arguments and its body.
	entries map[*types.VarSym]bool
	// inlined counts the lambdas walked that are passed to inline
	// functions, which run where they are for the entries' check.
	inlined int
	// tries are the variables assigned in the bodies of the try
	// expressions the code is in, innermost last, on any path: maybe
	// assigned in their catch blocks.
	tries []map[*types.VarSym]bool
	// lateinit are the class's lateinit properties, tracked to warn of
	// those its constructor code needn't defer (UNNECESSARY_LATEINIT):
	// lateRead are those it may read before assigning them, and
	// lateOther those it assigns in a lambda or a local class.
	lateinit, lateRead, lateOther map[*types.VarSym]bool
}

// postponedArg is a call's lambda argument k, analyzed after the
// call's other arguments, with the state before it.
type postponedArg struct {
	k      int
	l      *syntax.Lambda
	before *daState
}

// laterArgs reports whether args, a call's arguments after a lambda's,
// have one that isn't a lambda, which the lambda is analyzed after.
func laterArgs(args []syntax.Expr) bool {
	for _, arg := range args {
		if _, ok := arg.(*syntax.Lambda); !ok {
			return true
		}
	}
	return false
}

// lambdaArg walks lambda l, call x's argument k, that x doesn't call
// exactly once.
func (a *assignment) lambdaArg(x *syntax.Call, k int, l *syntax.Lambda, s *daState) {
	if l.InPlace {
		a.calledInPlace++
		defer func() { a.calledInPlace-- }()
	}
	if l.Inline && !l.Crossinline && !l.InPlace && x.Sym != nil && isInlineFun(x.Sym) {
		a.inlineLoop(l, s)
		return
	}
	if x.Sym != nil && (isInlineFun(x.Sym) || x.Sym.Declared != nil) {
		a.inlined++
		if l.InPlace {
			a.inPlaceLambdas++
		}
		a.expr(l, s)
		if l.InPlace {
			a.inPlaceLambdas--
		}
		a.inlined--
		a.atLeastOnce(x, k, s)
		return
	}
	a.expr(l, s)
	a.atLeastOnce(x, k, s)
}

// inlineLoop walks lambda l, passed to an inline function whose contract
// doesn't say how it calls it, as K2 does: as the function's code that
// may run any number of times, a loop, whose returns to l and end go
// round again. A val it assigns is reassigned only if the code that
// assigns it may run again: not in unknownRun { x = 1; return }.
func (a *assignment) inlineLoop(l *syntax.Lambda, s *daState) {
	if l.Ref != nil {
		a.expr(l.Ref.BoundExpr, s)
	}
	walk := func(in *daState) *daState {
		o := &daOnce{l: l}
		a.inlineLoops = append(a.inlineLoops, o)
		a.inlined++
		a.block(l.Body, in)
		a.inlined--
		a.inlineLoops = a.inlineLoops[:len(a.inlineLoops)-1]
		return join(append(o.returns, in)...)
	}
	a.quiet++
	first := walk(s.clone())
	a.quiet--
	second := s.clone()
	if !first.dead {
		second.mergeMaybe(first)
	}
	end := walk(second)
	// It may not run at all: what it assigns is maybe assigned after.
	s.mergeMaybe(end)
	a.lastLambda = nil
}

// daOnce records the states at the returns from a lambda that its
// function calls exactly once.
type daOnce struct {
	l       *syntax.Lambda
	returns []*daState
}

// atLeastOnce marks what the lambda that call x takes as its k-th
// argument, just walked, surely assigns as assigned after the call, if
// the callee's contract says it calls the lambda at least once.
func (a *assignment) atLeastOnce(x *syntax.Call, k int, s *daState) {
	ls := a.lastLambda
	a.lastLambda = nil
	f := x.Sym
	if ls == nil || f == nil || f.AtLeastOnce == nil || ls.dead {
		return
	}
	i := k
	if x.ArgMap != nil {
		i = x.ArgMap[k]
	}
	if i >= len(f.AtLeastOnce) || !f.AtLeastOnce[i] {
		return
	}
	for v, def := range ls.def {
		if def && a.depth[v] <= a.lambdas {
			s.def[v] = true
		}
	}
}

// calledOnce reports whether call x calls the lambda it takes as its
// argument k exactly once, as the callee's contract says.
func calledOnce(x *syntax.Call, k int) bool {
	f := x.Sym
	if f == nil || f.Once == nil {
		return false
	}
	i := k
	if x.ArgMap != nil {
		i = x.ArgMap[k]
	}
	return i < len(f.Once) && f.Once[i]
}

// calledAtMostOnce reports whether call x calls the lambda it takes as
// its argument k at most once, callsInPlace(f, AT_MOST_ONCE).
func calledAtMostOnce(x *syntax.Call, k int) bool {
	f := x.Sym
	if f == nil || f.AtMostOnce == nil {
		return false
	}
	i := k
	if x.ArgMap != nil {
		i = x.ArgMap[k]
	}
	return i >= 0 && i < len(f.AtMostOnce) && f.AtMostOnce[i]
}

// inPlace walks a lambda that the call it is passed to calls exactly
// once as if its body were the call's code: what it assigns is assigned
// after the call.
func (a *assignment) inPlace(x *syntax.Call, l *syntax.Lambda, s *daState) {
	o := &daOnce{l: l}
	a.once = append(a.once, o)
	lib := x.Sym.Decl == nil
	if lib {
		a.libOnce++
	}
	a.block(l.Body, s)
	if lib {
		a.libOnce--
	}
	a.once = a.once[:len(a.once)-1]
	*s = *join(append(o.returns, s)...)
}

// concurrentVals returns the tracked vals that two or more of the
// lambdas that call x calls exactly once assign.
func (a *assignment) concurrentVals(x *syntax.Call) []*types.VarSym {
	var ls []*syntax.Lambda
	for k, arg := range x.Args {
		if l, ok := arg.(*syntax.Lambda); ok && calledOnce(x, k) && l.Body != nil {
			ls = append(ls, l)
		}
	}
	if len(ls) < 2 {
		return nil
	}
	count := map[*types.VarSym]int{}
	var out []*types.VarSym
	for _, l := range ls {
		seen := map[*types.VarSym]bool{}
		syntax.Inspect(l.Body, func(n any) bool {
			st, ok := n.(*syntax.Assign)
			if !ok {
				return true
			}
			var v *types.VarSym
			switch t := st.Target.(type) {
			case *syntax.Ident:
				v = t.Sym
			case *syntax.Member:
				if ownThis(t.X) {
					v = t.Prop
				}
			}
			if v != nil && !v.Mutable && a.tracked(v) && !a.inited[v] && !seen[v] {
				seen[v] = true
				if count[v]++; count[v] == 2 {
					out = append(out, v)
				}
			}
			return true
		})
	}
	if out != nil && a.concurrent == nil {
		a.concurrent = map[*types.VarSym]int{}
	}
	return out
}

// notInlined reports whether one of the lambdas called once that the
// code is in isn't inlined: passed to a function that isn't inline, or
// for a noinline or crossinline parameter.
func (a *assignment) notInlined() bool {
	for _, o := range a.once {
		if !o.l.Inline || o.l.Crossinline {
			return true
		}
	}
	return false
}

// daLoop records the states at a loop's breaks and continues.
type daLoop struct {
	node          syntax.Stmt
	breaks, conts []*daState
}

func (c *Checker) newAssignment(cls *types.ClassSym) *assignment {
	return &assignment{c: c, cls: cls, depth: map[*types.VarSym]int{}, reported: map[syntax.Pos]bool{}}
}

// funAssignment checks a function's body.
func (c *Checker) funAssignment(d *syntax.FunDecl) {
	a := c.newAssignment(nil)
	s := newDAState()
	if d.Body != nil {
		a.block(d.Body, s)
	} else if d.ExprBody != nil {
		a.expr(d.ExprBody, s)
	}
}

// classAssignment checks that a class's properties declared without a
// value are assigned by its constructor code: the property initializers
// and init blocks, in order, then the body of each secondary constructor
// that calls the superclass's, if the class has no primary constructor.
// It also checks that a property with an initializer isn't read before
// the initializer runs: by the superclass's constructor call, a delegate,
// or the code before it.
func (c *Checker) classAssignment(d *syntax.ClassDecl) {
	a := c.newAssignment(d.Sym)
	var props []*syntax.PropDecl
	for _, m := range d.Members {
		if pd, ok := m.(*syntax.PropDecl); ok && pd.Sym != nil && pd.Sym.Deferred && pd.Recv == nil {
			props = append(props, pd)
			a.depth[pd.Sym] = 0
		}
	}
	var lates []*syntax.PropDecl
	if !d.Interface {
		for _, m := range d.Members {
			// Not a lateinit kotlinc rejects: a val, one with a value,
			// or of a nullable or primitive type. A member extension,
			// which it rejects too, it still judges: the accessors kc
			// gives one without a body don't count.
			if pd, ok := m.(*syntax.PropDecl); ok && pd.Sym != nil && (pd.Sym.Lateinit || pd.Lateinit && pd.Recv != nil) && pd.Field == nil &&
				pd.Mutable && pd.Init == nil && (pd.Getter == nil || pd.Recv != nil && !hasBody(pd.Getter)) && !pd.Sym.Type.N && !pd.Sym.Type.IsPrimitive() &&
				pd.Sym.Type.K != types.Invalid && pd.Sym.Type.K != types.TypeParam && !pd.Expect && !transient(pd) {
				if a.lateinit == nil {
					a.lateinit, a.lateRead, a.lateOther = map[*types.VarSym]bool{}, map[*types.VarSym]bool{}, map[*types.VarSym]bool{}
				}
				lates = append(lates, pd)
				a.lateinit[pd.Sym] = true
				a.depth[pd.Sym] = 0
			}
		}
	}
	a.trackInits(d.Members)
	s := newDAState()
	switch {
	case len(d.Entries) > 0:
		a.enumEntries(d)
	case d.EnumEntry && d.Sym.Super != nil:
		a.comp = d.Sym.Super.Companion // the entry's code runs first too
		a.entries = entriesFrom(d.Sym.Super, d.Name)
	}
	a.supers(d, s)
	a.inits(d.Members, s)
	a.comp = nil
	a.entries = nil
	missing := map[*syntax.PropDecl]bool{}
	check := func(end *daState) {
		for _, pd := range slices.Concat(props, lates) {
			if !end.def[pd.Sym] {
				missing[pd] = true
			}
		}
	}
	secs := d.Secondaries()
	if !d.HasPrimary {
		// The state at the end of each constructor: one that calls
		// this(...) starts where the one it calls ends, so a val both
		// assign is assigned again.
		ends := map[*syntax.SecondaryCtor]*daState{}
		var walk func(sc *syntax.SecondaryCtor) *daState
		walk = func(sc *syntax.SecondaryCtor) *daState {
			if end, ok := ends[sc]; ok {
				return end // nil while it is walked
			}
			ends[sc] = nil
			start := s.clone()
			if sc.ToThis {
				i := slices.IndexFunc(secs, func(o *syntax.SecondaryCtor) bool { return sc.Delegation != nil && o.Sym == sc.Delegation.Sym })
				if i < 0 {
					return nil
				}
				// One whose this(...) calls loop starts where the
				// class's initializers end, as kotlinc judges it.
				if delegatesToSuper(sc, secs) {
					t := walk(secs[i])
					if t == nil || t.dead {
						return t
					}
					start = t.clone()
				}
			}
			if sc.Body != nil {
				a.rets = []*daState{}
				a.block(sc.Body, start)
				start = join(append(a.rets, start)...)
				a.rets = nil
			}
			ends[sc] = start
			return start
		}
		for _, sc := range secs {
			cyclic := sc.ToThis && !delegatesToSuper(sc, secs)
			if !sc.ToThis && sc.Body == nil || cyclic && (sc.Body == nil || sc.Delegation == nil || sc.Delegation.Sym == nil) {
				// constructor() assigns nothing, and kotlinc doesn't
				// judge constructors whose this(...) doesn't resolve.
				for _, pd := range lates {
					missing[pd] = true
				}
			}
			end := walk(sc)
			// A constructor that always throws needn't assign.
			switch {
			case end == nil || end.dead:
			case !sc.ToThis && sc.Body != nil:
				check(end)
			case cyclic:
				// One whose this(...) calls loop must assign a lateinit
				// property itself for it to be unnecessary.
				for _, pd := range lates {
					if !end.def[pd.Sym] {
						missing[pd] = true
					}
				}
			}
		}
	} else {
		// Code after an initializer or an init block that never ends
		// doesn't run, as kotlinc reports.
		check(s)
		for _, sc := range secs {
			// After the primary constructor: a val it assigns is assigned
			// again.
			if sc.Body != nil {
				a.block(sc.Body, s.clone())
			}
		}
	}
	for _, pd := range props {
		// A compiler plugin's property: the generic $serializer's
		// typeSerial0, which its secondary constructor sets.
		if pd.Plugin {
			continue
		}
		if missing[pd] && !c.mustInit[pd.Sym] && !pd.Expect {
			if bf := pd.BackingField; bf != nil && len(pd.Contexts) == 0 {
				// kotlinc's EXPLICIT_FIELD_MUST_BE_INITIALIZED, at the
				// field, unless it has an initializer that what else
				// the property has keeps from being its own.
				if bf.Init == nil && pd.Getter == nil && pd.Setter == nil && !lateinitField(bf) {
					c.errorf(bf.P, "EXPLICIT_FIELD_MUST_BE_INITIALIZED", "an explicit backing field must be initialized")
				}
				continue
			}
			// As kotlinc, whether or not the property is open: its
			// getter with a body could be what makes it need no field.
			if pd.Getter != nil && hasBody(pd.Getter) {
				c.errorf(pd.P, "MUST_BE_INITIALIZED", "property must be initialized")
			} else {
				c.errorf(pd.P, "MUST_BE_INITIALIZED_OR_BE_ABSTRACT", "property must be initialized or be abstract")
			}
		} else if c.openDeferred[pd.Sym] && !c.mustInit[pd.Sym] && !pd.Expect {
			// Assigned by the constructors, but open: a subclass's
			// override would be assigned instead.
			if pd.Getter != nil && hasBody(pd.Getter) {
				c.errorf(pd.P, "MUST_BE_INITIALIZED_OR_BE_FINAL", "property must be initialized or be final")
			} else {
				c.errorf(pd.P, "MUST_BE_INITIALIZED_OR_FINAL_OR_ABSTRACT", "property must be initialized, be final, or be abstract")
			}
		}
	}
	for _, pd := range lates {
		if !missing[pd] && !a.lateRead[pd.Sym] && !a.lateOther[pd.Sym] {
			c.warnf(pd.PosOf("lateinit", pd.P), "UNNECESSARY_LATEINIT", "'lateinit' is unnecessary: definitely initialized in constructors.")
		}
	}
}

// delegatesToSuper reports whether secondary constructor sc, which calls
// this(...), reaches through secs one that calls the superclass's.
func delegatesToSuper(sc *syntax.SecondaryCtor, secs []*syntax.SecondaryCtor) bool {
	seen := map[*syntax.SecondaryCtor]bool{}
	for sc.ToThis {
		if seen[sc] || sc.Delegation == nil || sc.Delegation.Sym == nil {
			return false
		}
		seen[sc] = true
		i := slices.IndexFunc(secs, func(o *syntax.SecondaryCtor) bool { return o.Sym == sc.Delegation.Sym })
		if i < 0 {
			return false
		}
		sc = secs[i]
	}
	return true
}

// transient reports whether property pd is annotated @Transient, whose
// lateinit kotlinc doesn't judge.
func transient(pd *syntax.PropDecl) bool {
	for _, a := range pd.Annotations {
		if n := a.Name; n == "Transient" || strings.HasSuffix(n, ".Transient") {
			return true
		}
	}
	return false
}

// fileAssignment checks that a file's top-level properties aren't read
// before their initializers run, in order, in the file's class.
// Those declared without a value must be assigned by the initializers
// after them, in lambdas run in place (1.also { x = 2 }), as K2 checks
// them, or are reported (MUST_BE_INITIALIZED).
func (c *Checker) fileAssignment(decls []syntax.Decl) {
	a := c.newAssignment(nil)
	var props []*syntax.PropDecl
	for _, d := range decls {
		if pd, ok := d.(*syntax.PropDecl); ok && pd.Sym != nil && pd.Sym.Deferred && pd.Sym.Kind == types.Global &&
			pd.Recv == nil && pd.Init == nil && !pd.Lateinit && !pd.Expect && len(pd.Contexts) == 0 && pd.BackingField == nil &&
			!(pd.Mutable && pd.Setter != nil && hasBody(pd.Setter)) {
			props = append(props, pd)
			a.depth[pd.Sym] = 0
		}
	}
	a.trackInits(decls)
	if len(a.inited) == 0 && len(props) == 0 {
		return
	}
	s := newDAState()
	a.inits(decls, s)
	for _, pd := range props {
		if !s.def[pd.Sym] {
			c.errorf(pd.P, "MUST_BE_INITIALIZED", "property must be initialized")
		}
	}
}

// blockAssignment checks that the properties of class d's companion
// blocks aren't read before their initializers run, in order, in the
// class's static initializer: after the arguments of an enum's entries,
// which run first. A property of a block may read a const val of it
// declared later, but a const val may not.
func (c *Checker) blockAssignment(d *syntax.ClassDecl) {
	var decls []syntax.Decl
	for _, b := range companionBlocks(d) {
		blockMembers(b, func(m syntax.Decl) { decls = append(decls, m) })
	}
	a := c.newAssignment(nil)
	a.trackInits(decls)
	if len(a.inited) == 0 {
		return
	}
	s := newDAState()
	for _, e := range d.Entries {
		if e.Call != nil {
			for _, arg := range e.Call.Args {
				a.expr(arg, s)
			}
		}
	}
	a.inits(decls, s)
}

// trackInits tracks the properties among decls whose initializer or
// delegate sets their field: they are assigned once it has run.
func (a *assignment) trackInits(decls []syntax.Decl) {
	for _, m := range decls {
		pd, ok := m.(*syntax.PropDecl)
		if !ok || pd.Recv != nil {
			continue
		}
		v := pd.Sym
		switch {
		case pd.DelegateOf != nil:
			v = pd.DelegateOf.Sym
			if a.delegated == nil {
				a.delegated = map[*types.VarSym]bool{}
			}
			a.delegated[v] = true
		case pd.Init == nil || pd.Field != nil:
			continue
		}
		if v == nil || v.Deferred {
			continue
		}
		if v.Const || pd.Const {
			// A const, whose value is inlined where it is read: only a
			// const's initializer can read it too early, const val A = B
			// before const val B.
			if a.consts == nil {
				a.consts = map[*types.VarSym]bool{}
			}
			a.consts[v] = true
		}
		if a.inited == nil {
			a.inited = map[*types.VarSym]bool{}
		}
		a.inited[v] = true
		a.depth[v] = 0
	}
}

// inits walks the property initializers and init blocks among decls, in
// order.
func (a *assignment) inits(decls []syntax.Decl, s *daState) {
	for _, m := range decls {
		switch m := m.(type) {
		case *syntax.PropDecl:
			if m.Init == nil && s.dead && m.Sym != nil {
				// Declared after the code stops: kotlinc doesn't ask
				// that it be initialized.
				s.def[m.Sym] = true
			}
			if m.Init == nil {
				continue
			}
			a.constInit = m.Const
			a.expr(m.Init, s)
			a.constInit = false
			v := m.Sym
			if m.DelegateOf != nil {
				v = m.DelegateOf.Sym
			}
			if v != nil && a.inited[v] {
				s.def[v], s.maybe[v] = true, true
			}
		case *syntax.InitBlock:
			a.block(m.Body, s)
		}
	}
}

// ownThis reports whether x is this of the class, also as an object
// expression or a local class in it sees it, not the receiver of a lambda
// or an extension function: as in K2, a property is initialized only
// through the class's own this. Through another receiver, even one that
// is this (run { x = 1 }, with(this) { x = 1 }), it is reassigned, and its
// reads aren't checked.
func ownThis(x syntax.Expr) bool {
	th, ok := x.(*syntax.This)
	return ok && (th.Recv == nil || th.Recv.Kind != types.Param)
}

// tracked reports whether v is a variable whose assignment is checked.
func (a *assignment) tracked(v *types.VarSym) bool {
	_, ok := a.depth[v]
	return ok
}

// lateSetterOf returns the lateinit member extension property whose
// setter, which kc gives it, is f, or nil.
func (a *assignment) lateSetterOf(f *types.FunSym) *types.VarSym {
	for v := range a.lateinit {
		if pd, ok := v.Decl.(*syntax.PropDecl); ok && pd.Recv != nil && pd.Setter != nil && pd.Setter == f.Decl {
			return v
		}
	}
	return nil
}

// read checks a read of v.
func (a *assignment) read(v *types.VarSym, p syntax.Pos, s *daState) {
	if v != nil && a.lateinit[v] {
		// A read in a lambda that may run later doesn't count, as in
		// kotlinc; in one that runs in place, or a local class, it does.
		if !s.def[v] && !s.dead && (a.lambdas == 0 || a.inPlaceLambdas > 0 || len(a.once) > 0 || a.foreign > 0) {
			a.lateRead[v] = true
		}
		return
	}
	if v == nil || !a.tracked(v) || s.def[v] || a.quiet > 0 || a.reported[p] || a.foreign > 0 || a.bareMember {
		return // in dead code too, as kotlinc
	}
	if (v.Kind == types.Prop || v.Kind == types.Global) && a.lambdas > 0 {
		return // a lambda may run once the property is assigned
	}
	if a.inSupers && a.delegated[v] || a.libOnce > 0 && a.inited[v] || a.consts[v] && !a.constInit {
		return
	}
	a.reported[p] = true
	a.c.errorf(p, "UNINITIALIZED_VARIABLE", "variable '%s' must be initialized", v.Name)
}

// assign records an assignment of v.
func (a *assignment) assign(v *types.VarSym, p syntax.Pos, s *daState) {
	if v == nil || !a.tracked(v) {
		return
	}
	if a.inited[v] {
		return // assigned by its initializer, as other checks report
	}
	if a.lateinit[v] && (a.lambdas > 0 || a.foreign > 0 || a.inPlaceLambdas > 0 || len(a.once) > 0 || a.inlined > 0) {
		a.lateOther[v] = true
	}
	if a.foreign > 0 {
		if !v.Mutable && v.Kind == types.Local && a.lambdas > a.depth[v] && a.quiet == 0 && !s.dead {
			a.c.errorf(p, "CAPTURED_VAL_INITIALIZATION", "captured values cannot be initialized because of possible reassignments")
		}
		return
	}
	switch {
	case a.quiet > 0:
	case s.dead:
		// Code no path reaches, which kotlinc checks too.
		if !v.Mutable && s.maybe[v] && a.lambdas <= a.depth[v] {
			a.c.errorf(p, "VAL_REASSIGNMENT", "val cannot be reassigned")
		}
	case !v.Mutable && a.concurrent[v] > 0 && v.Kind == types.Prop:
		a.c.errorf(p, "CAPTURED_MEMBER_VAL_INITIALIZATION", "initialization of captured member values is prohibited because of possible reassignments")
	case !v.Mutable && a.concurrent[v] > 0:
		a.c.errorf(p, "CAPTURED_VAL_INITIALIZATION", "captured values cannot be initialized because of possible reassignments")
	case !v.Mutable && a.lambdas > a.depth[v] && a.lambdas-a.depth[v] <= a.calledInPlace:
		// In lambdas a contract says are called in place, but maybe more
		// than once, kotlinc reports the val as reassigned.
		a.c.errorf(p, "VAL_REASSIGNMENT", "val cannot be reassigned")
	case !v.Mutable && a.lambdas > a.depth[v] && v.Kind == types.Prop:
		a.c.errorf(p, "CAPTURED_MEMBER_VAL_INITIALIZATION", "initialization of captured member values is prohibited because of possible reassignments")
		return // as kotlinc, it doesn't count for the assignments after
	case !v.Mutable && a.lambdas > a.depth[v]:
		a.c.errorf(p, "CAPTURED_VAL_INITIALIZATION", "captured values cannot be initialized because of possible reassignments")
		return
	case !v.Mutable && v.Kind == types.Prop && a.notInlined():
		// The lambda's contract says it runs once, but in its own
		// method, which can't assign the class's final field.
		a.c.errorf(p, "NON_INLINE_MEMBER_VAL_INITIALIZATION", "initialization of captured member values must be inlined")
	case !v.Mutable && s.maybe[v]:
		a.c.errorf(p, "VAL_REASSIGNMENT", "val cannot be reassigned")
	}
	if !v.Mutable && v.Kind == types.Local {
		for _, o := range a.once {
			if (!o.l.Inline || o.l.Copied) && slices.Contains(o.l.Captures, v) {
				v.InitInLambda = true
			}
		}
	}
	if !s.dead {
		s.def[v] = true
	}
	s.maybe[v] = true
	for _, t := range a.tries {
		t[v] = true
	}
}

func (a *assignment) block(b *syntax.Block, s *daState) {
	if b == nil {
		return
	}
	for _, st := range b.Stmts {
		a.stmt(st, s)
	}
}

func (a *assignment) stmt(st syntax.Stmt, s *daState) {
	switch st := st.(type) {
	case *syntax.Block:
		a.block(st, s)
	case *syntax.ExprStmt:
		a.expr(st.X, s)
	case *syntax.VarStmt:
		if st.Init != nil {
			a.expr(st.Init, s)
		}
		if st.Delegate != nil {
			a.expr(st.Delegate, s)
		}
		if a.foreign > 0 {
			break // tracked by the member's own walk
		}
		if v := st.Sym; v != nil && v.Deferred {
			a.depth[v] = a.lambdas
			delete(s.def, v)
			delete(s.maybe, v)
		} else if v != nil && a.tracked(v) {
			s.def[v], s.maybe[v] = true, true // a do-while body's, as doLoop tracks
		}
	case *syntax.Destructure:
		for _, vs := range st.Stmts {
			a.stmt(vs, s)
		}
	case *syntax.Assign:
		a.assignStmt(st, s)
	case *syntax.LocalClass:
		a.foreignMembers(st.Decl, s, true)
	case *syntax.LocalFun:
		a.lambdas++
		fs := s.clone()
		if st.Decl.Body != nil {
			a.block(st.Decl.Body, fs)
		} else if st.Decl.ExprBody != nil {
			a.expr(st.Decl.ExprBody, fs)
		}
		a.lambdas--
		s.mergeMaybe(fs)
	case *syntax.While:
		if st.Do {
			a.doLoop(st, s)
			break
		}
		a.expr(st.Cond, s)
		a.loop(st, st.Body, s, isTrue(st.Cond))
	case *syntax.For:
		a.expr(st.Range, s)
		a.loop(st, st.Body, s, false)
	}
}

func isTrue(x syntax.Expr) bool {
	lit, ok := x.(*syntax.BoolLit)
	return ok && lit.Val
}

// loop walks a loop's body, which may run any number of times: twice, so
// that the second sees what the first assigns. After the loop, what it
// assigns is maybe assigned, unless the loop only ends by breaking.
func (a *assignment) loop(node syntax.Stmt, body *syntax.Block, s *daState, forever bool) {
	first := s.clone()
	a.quiet++
	l1 := &daLoop{node: node}
	a.loops = append(a.loops, l1)
	a.block(body, first)
	a.loops = a.loops[:len(a.loops)-1]
	a.quiet--
	second := s.clone()
	// Unless the body always breaks, when it doesn't run again.
	if !first.dead {
		second.mergeMaybe(first)
	}
	for _, c := range l1.conts {
		second.mergeMaybe(c)
	}
	l := &daLoop{node: node}
	a.loops = append(a.loops, l)
	a.block(body, second)
	a.loops = a.loops[:len(a.loops)-1]
	breaks := l.breaks
	if forever {
		*s = *join(append(breaks, deadCopy(s))...)
		return
	}
	s.mergeMaybe(second)
	for _, b := range breaks {
		s.mergeMaybe(b)
	}
}

// doLoop walks a do-while loop, whose body runs at least once: what it
// assigns before the condition is assigned after the loop.
func (a *assignment) doLoop(st *syntax.While, s *daState) {
	// The body's variables are in scope in the condition, which a
	// continue can reach before they are declared.
	var vars []*types.VarSym
	if st.Body != nil {
		for _, b := range st.Body.Stmts {
			if vs, ok := b.(*syntax.VarStmt); ok && vs.Sym != nil && !vs.Sym.Deferred && vs.Delegate == nil {
				vars = append(vars, vs.Sym)
				a.depth[vs.Sym] = a.lambdas
			}
		}
	}
	pass := func(in *daState) (end *daState, l *daLoop) {
		for _, v := range vars {
			delete(in.def, v)
		}
		l = &daLoop{node: st}
		a.loops = append(a.loops, l)
		a.block(st.Body, in)
		a.loops = a.loops[:len(a.loops)-1]
		end = join(append([]*daState{in}, l.conts...)...)
		a.expr(st.Cond, end)
		return end, l
	}
	if lit, ok := st.Cond.(*syntax.BoolLit); ok && !lit.Val {
		// do { } while (false) runs its body once.
		end, l := pass(s.clone())
		*s = *join(append([]*daState{end}, l.breaks...)...)
		return
	}
	a.quiet++
	first, _ := pass(s.clone())
	a.quiet--
	second := s.clone()
	if !first.dead {
		// The body may run again, unless it always breaks.
		second.mergeMaybe(first)
	}
	end, l := pass(second)
	if isTrue(st.Cond) {
		*s = *join(append(l.breaks, deadCopy(end))...)
		return
	}
	*s = *join(append([]*daState{end}, l.breaks...)...)
}

func (a *assignment) assignStmt(st *syntax.Assign, s *daState) {
	if st.Stmts != nil {
		for _, x := range st.Stmts {
			a.stmt(x, s)
		}
		return
	}
	var v *types.VarSym
	switch t := st.Target.(type) {
	case *syntax.Ident:
		if !a.c.castThisAssigns[t] {
			v = t.Sym
		}
	case *syntax.Member:
		if ownThis(t.X) {
			if !a.c.castThisAssigns[t] {
				v = t.Prop
				if v == nil && t.Setter != nil {
					// A member extension property of the class, x = v
					// of var Any.x, which kotlinc's lateinit check
					// counts too.
					v = a.lateSetterOf(t.Setter)
				}
			}
		} else {
			a.expr(t.X, s)
		}
	case *syntax.Index:
		a.expr(t.X, s)
		for _, x := range t.Args {
			a.expr(x, s)
		}
	}
	if st.Op != syntax.ASSIGN {
		a.read(v, st.P, s)
	}
	a.expr(st.Value, s)
	a.assign(v, st.Target.Pos(), s)
}

func (a *assignment) expr(x syntax.Expr, s *daState) {
	switch x := x.(type) {
	case nil:
		return
	case *syntax.Ident:
		if a.comp != nil && (x.Object == a.comp || x.Sym != nil && x.Sym.Kind == types.Prop && x.Sym.Owner == a.comp) {
			a.companion(x.P)
		}
		if x.Sym == nil && x.Member != nil {
			bare := a.bareMember
			a.bareMember = a.objectSuper
			a.expr(x.Member, s) // a member of an outer class or an object
			a.bareMember = bare
			break
		}
		a.entry(x.Sym, x.P)
		if !a.objectSuper {
			a.read(x.Sym, x.P, s)
		}
	case *syntax.StringLit:
		for _, p := range x.Parts {
			a.expr(p.X, s)
		}
	case *syntax.Unary:
		if x.Stmts != nil {
			for _, st := range x.Stmts {
				a.stmt(st, s)
			}
			break
		}
		a.expr(x.X, s)
		if id, ok := x.X.(*syntax.Ident); ok && (x.Op == syntax.INC || x.Op == syntax.DEC) {
			a.assign(id.Sym, id.P, s)
		}
	case *syntax.Binary:
		if x.Call != nil && slices.ContainsFunc(x.Call.Args, isLambdaArg) {
			// a..{ } of an operator rangeTo whose contract may say it
			// calls the lambda in place (AllowContractsOnSomeOperators).
			a.expr(x.Call, s)
			break
		}
		a.expr(x.X, s)
		switch x.Op {
		case syntax.AND, syntax.OR, syntax.ELVIS:
			// The right side may not run.
			y := s.clone()
			a.expr(x.Y, y)
			s.mergeMaybe(y)
		default:
			a.expr(x.Y, s)
		}
	case *syntax.ClassLit:
		if x.Bound {
			a.expr(x.X, s)
		}
	case *syntax.Checked:
		a.expr(x.X, s)
	case *syntax.Member:
		if x.Prop != nil && x.Prop.Const {
			// Inlined, but kotlinc still reports the enum's companion
			// as uninitialized, whose constant it is.
			if a.comp != nil {
				if id, ok := x.X.(*syntax.Ident); ok && id.Object == a.comp {
					a.companion(id.P)
				} else if x.Object == a.comp || x.Prop.Owner == a.comp {
					a.companion(x.P)
				}
			}
			break
		}
		if a.comp != nil && x.Object == a.comp {
			a.companion(x.P)
		}
		a.entry(x.Field, x.P)
		if x.Field != nil && x.Field.CompanionBlock {
			a.read(x.Field, x.P, s) // a companion block's property, by blockAssignment
		}
		if x.Static != nil || x.Object != nil {
			break
		}
		if ownThis(x.X) && x.Prop != nil {
			a.read(x.Prop, x.P, s)
			break
		}
		if a.cls != nil && a.cls.Object && x.Prop != nil && a.inited[x.Prop] && namesObject(x.X) == a.cls {
			a.read(x.Prop, x.P, s) // Obj.x in Obj's own constructor code
			break
		}
		a.expr(x.X, s)
	case *syntax.Index:
		a.expr(x.X, s)
		for _, arg := range x.Args {
			a.expr(arg, s)
		}
	case *syntax.Call:
		if _, ok := x.Fun.(*syntax.Ident); ok && a.comp != nil && x.Sym != nil && x.Sym.Owner == a.comp {
			a.companion(x.P)
		}
		switch f := x.Fun.(type) {
		case *syntax.Member:
			if id, ok := unchecked(f.X).(*syntax.Ident); ok && x.Operator && f.Name == "invoke" && x.Sym != nil && x.Sym.Ext && id.Sym != nil && id.Sym.Kind == types.Prop {
				// A property invoked by an extension invoke, foo() of
				// a val foo: String and an operator fun Any.invoke(),
				// isn't a read K2 checks: its own initializer may.
				break
			}
			a.expr(f, s)
		case *syntax.Ident:
			if x.Invoke {
				a.expr(f, s)
			}
		default:
			a.expr(f, s)
		}
		as := s
		if m, ok := x.Fun.(*syntax.Member); ok && m.Safe {
			as = s.clone() // the arguments don't run on null
		}
		concurrent := a.concurrentVals(x)
		var postponed []postponedArg
		// What one of the lambdas called once assigns isn't assigned in
		// the others, which may run first.
		var assigned []*types.VarSym
		for k, arg := range x.Args {
			if l, ok := arg.(*syntax.Lambda); ok && calledOnce(x, k) {
				for _, v := range concurrent {
					a.concurrent[v]++
				}
				var hidden []*types.VarSym
				for _, v := range assigned {
					if as.def[v] {
						delete(as.def, v)
						hidden = append(hidden, v)
					}
				}
				before := maps.Clone(as.def)
				a.inPlace(x, l, as)
				for v := range as.def {
					if !before[v] {
						assigned = append(assigned, v)
					}
				}
				if !as.dead {
					for _, v := range hidden {
						as.def[v] = true
					}
				}
				for _, v := range concurrent {
					a.concurrent[v]--
				}
				continue
			}
			if l, ok := arg.(*syntax.Lambda); ok && calledAtMostOnce(x, k) && len(concurrent) == 0 {
				// A lambda called at most once is walked as the call's
				// code that may not run, as in K2: the val it assigns is
				// maybe assigned after the call, not reassigned.
				before := as.clone()
				a.inPlace(x, l, as)
				*as = *join(as, before)
				continue
			}
			if l, ok := arg.(*syntax.Lambda); ok && !laterArgs(x.Args[k+1:]) {
				a.lambdaArg(x, k, l, as)
				continue
			}
			if l, ok := arg.(*syntax.Lambda); ok {
				// As in K2, a lambda is analyzed after the call's other
				// arguments, which may assign what it reads: f({ x.length
				// }, if (b) { x = ""; "" } else { x = ""; "" }). Not a
				// val that a lambda that isn't inlined reads, which it
				// may read once the call has it, wherever it runs.
				postponed = append(postponed, postponedArg{k, l, as.clone()})
				continue
			}
			a.expr(arg, as)
		}
		for _, p := range postponed {
			st := as.clone()
			if !p.l.Inline && !p.l.InlineArg {
				for v := range st.def {
					if !v.Mutable && !p.before.def[v] {
						delete(st.def, v)
					}
				}
			}
			base := maps.Clone(st.def)
			a.lambdaArg(x, p.k, p.l, st)
			as.mergeMaybe(st)
			for v := range st.def {
				if !base[v] {
					as.def[v] = true
				}
			}
		}
		if as != s {
			s.mergeMaybe(as)
		}
	case *syntax.Lambda:
		if x.Ref != nil {
			a.expr(x.Ref.BoundExpr, s)
		}
		a.lambdas++
		ls := s.clone()
		a.block(x.Body, ls)
		a.lambdas--
		s.mergeMaybe(ls)
		a.lastLambda = ls
	case *syntax.ObjectExpr:
		a.objectExpr(x.Decl, s)
	case *syntax.NotNull:
		a.expr(x.X, s)
	case *syntax.Spread:
		a.expr(x.X, s)
	case *syntax.If:
		a.expr(x.Cond, s)
		then, els := s.clone(), s.clone()
		a.block(x.Then, then)
		a.block(x.Else, els)
		*s = *join(then, els)
	case *syntax.When:
		a.when(x, s)
	case *syntax.Is:
		a.expr(x.X, s)
	case *syntax.As:
		a.expr(x.X, s)
	case *syntax.Try:
		entry := s.clone()
		body := s.clone()
		assigned := map[*types.VarSym]bool{}
		a.tries = append(a.tries, assigned)
		a.block(x.Body, body)
		a.tries = a.tries[:len(a.tries)-1]
		outs := []*daState{body}
		for _, c := range x.Catches {
			cs := entry.clone()
			cs.mergeMaybe(body)
			for v := range assigned {
				// Assigned before the body throws, also on a path that
				// then jumps out of it.
				cs.maybe[v] = true
			}
			a.block(c.Body, cs)
			outs = append(outs, cs)
		}
		end := join(outs...)
		if x.Finally != nil {
			// The finally block also runs when the body or a catch ends
			// early, by a jump or an exception: what they assign may not
			// be assigned in it.
			fs := entry.clone()
			for _, o := range outs {
				fs.mergeMaybe(o)
			}
			a.block(x.Finally, fs)
			a.quiet++
			a.block(x.Finally, end)
			a.quiet--
		}
		*s = *end
	case *syntax.Jump:
		a.expr(x.X, s)
		if x.Kind == syntax.RETURN && x.Lambda == nil && a.rets != nil && a.lambdas == 0 {
			a.rets = append(a.rets, s.clone())
		}
		for _, l := range a.once {
			if x.Kind == syntax.RETURN && x.Lambda == l.l {
				l.returns = append(l.returns, s.clone())
			}
		}
		for _, l := range a.inlineLoops {
			if x.Kind == syntax.RETURN && x.Lambda == l.l {
				l.returns = append(l.returns, s.clone())
			}
		}
		for _, l := range a.loops {
			switch {
			case l.node != x.Loop:
			case x.Kind == syntax.BREAK:
				l.breaks = append(l.breaks, s.clone())
			case x.Kind == syntax.CONTINUE:
				l.conts = append(l.conts, s.clone())
			}
		}
		s.dead = true
	}
	if t := x.Type(); t.K == types.Nothing && !s.dead {
		s.dead = true // a call that never returns
	}
}

func (a *assignment) when(x *syntax.When, s *daState) {
	a.expr(x.Subject, s)
	if v := x.SubjSym; v != nil && v.Deferred && a.foreign == 0 {
		// A subject variable without an initializer, recovered.
		a.depth[v] = a.lambdas
		delete(s.def, v)
		delete(s.maybe, v)
	}
	var outs []*daState
	els := false
	for _, b := range x.Branches {
		for _, c := range b.Conds {
			a.expr(c.X, s)
		}
		body := s.clone()
		if b.Guard != nil {
			// The guard runs after the conditions match: the body runs
			// after it, and the branches after it may run after it too.
			a.expr(b.Guard, body)
			s.mergeMaybe(body)
		}
		a.block(b.Body, body)
		outs = append(outs, body)
		els = els || b.Else
	}
	if !els && x.NoMatch == "" {
		outs = append(outs, s.clone()) // no branch matched
	}
	*s = *join(outs...)
}

// namesObject returns the object that x names, if it does.
func namesObject(x syntax.Expr) *types.ClassSym {
	switch x := x.(type) {
	case *syntax.Ident:
		return x.Object
	case *syntax.Member:
		return x.Object
	}
	return nil
}

// objectExpr walks the code an object expression runs where it is: its
// superclass's constructor call and delegates, its property initializers
// and init blocks. Its functions run later.
func (a *assignment) objectExpr(d *syntax.ClassDecl, s *daState) {
	if d == nil {
		return
	}
	a.supers(d, s)
	for _, m := range d.Members {
		switch m := m.(type) {
		case *syntax.PropDecl:
			if m.Init != nil && m.Getter == nil {
				a.expr(m.Init, s)
			}
		case *syntax.InitBlock:
			a.block(m.Body, s)
		}
	}
	a.foreignMembers(d, s, false)
}

// foreignMembers walks the members of a local class or object expression
// d that run later, as a lambda's body, for the captured local vals they
// assign, which kotlinc reports (CAPTURED_VAL_INITIALIZATION): its
// functions and accessors, and with all, as for a local class, its
// initializers, init blocks and constructors too. Their own walks check
// the rest. An object's initializers and init blocks run in place: see
// objectExpr.
func (a *assignment) foreignMembers(d *syntax.ClassDecl, s *daState, all bool) {
	if d == nil {
		return
	}
	a.lambdas++
	a.foreign++
	fun := func(f *syntax.FunDecl) {
		if f == nil {
			return
		}
		fs := s.clone()
		if f.Body != nil {
			a.block(f.Body, fs)
		} else if f.ExprBody != nil {
			a.expr(f.ExprBody, fs)
		}
	}
	for _, m := range d.Members {
		switch m := m.(type) {
		case *syntax.FunDecl:
			fun(m)
		case *syntax.PropDecl:
			fun(m.Getter)
			fun(m.Setter)
			if all && m.Init != nil {
				a.expr(m.Init, s.clone())
			}
		case *syntax.InitBlock:
			if all {
				a.block(m.Body, s.clone())
			}
		case *syntax.SecondaryCtor:
			if all {
				a.block(m.Body, s.clone())
			}
		}
	}
	a.foreign--
	a.lambdas--
}

// supers walks a class's superclass constructor call and the objects its
// interfaces are delegated to, which run before its own code.
func (a *assignment) supers(d *syntax.ClassDecl, s *daState) {
	call := d.SuperCall
	for _, st := range d.Supers {
		if call == nil && st.Call != nil {
			call = st.Call
		}
		a.inSupers = true
		a.expr(st.Delegate, s)
		a.inSupers = false
	}
	if call != nil {
		a.objectSuper = d.Object
		for _, arg := range call.Args {
			a.expr(arg, s)
		}
		a.objectSuper = false
	}
}

// enumEntries sets up the walk of an enum class's constructor code, which
// its companion object isn't initialized for, and walks the arguments of
// its entries without a body, which run first. The code of an entry with a
// body is walked with its class.
func (a *assignment) enumEntries(d *syntax.ClassDecl) {
	a.comp = d.Sym.Companion
	s := newDAState()
	for _, e := range d.Entries {
		if e.Call != nil && e.Body == nil {
			a.entries = entriesFrom(d.Sym, e.Name)
			for _, arg := range e.Call.Args {
				a.expr(arg, s)
			}
		}
	}
	a.entries = entriesFrom(d.Sym, "")
}

// entriesFrom returns the entries of enum class cls from the one named
// name on, or all of them if name is empty.
func entriesFrom(cls *types.ClassSym, name string) map[*types.VarSym]bool {
	i := 0
	if name != "" {
		i = slices.Index(cls.Entries, name)
		if i < 0 {
			return nil
		}
	}
	m := map[*types.VarSym]bool{}
	for _, n := range cls.Entries[i:] {
		if f := cls.Fields[n]; f != nil {
			m[f] = true
		}
	}
	return m
}

// entry reports a read of an enum entry that isn't created yet.
func (a *assignment) entry(v *types.VarSym, p syntax.Pos) {
	if v == nil || !a.entries[v] || a.quiet > 0 || a.lambdas > a.inlined {
		return
	}
	a.c.errorf(p, "UNINITIALIZED_ENUM_ENTRY", "enum entry '%s' is uninitialized here", v.Name)
}

// companion reports an access of the enum's companion object in its
// constructor code.
func (a *assignment) companion(p syntax.Pos) {
	if a.quiet > 0 || a.lambdas > a.inPlaceLambdas || a.libOnce > 0 {
		return
	}
	a.c.errorf(p, "UNINITIALIZED_ENUM_COMPANION", "companion object of enum class '%s' is uninitialized here", a.comp.Outer.Name)
}

// getterField reports whether property d's getter uses its backing field.
// In the expression body of the getter of a property declared without a
// type or a value, field isn't the backing field, which has no type yet:
// kotlinc resolves it as another name, as a property field of the class.
func getterField(d *syntax.PropDecl) bool {
	g := d.Getter
	if g != nil && d.Type == nil && d.Init == nil && g.ExprBody != nil {
		return false
	}
	return usesField(g)
}
