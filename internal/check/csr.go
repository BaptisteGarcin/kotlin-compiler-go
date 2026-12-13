package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Context-sensitive resolution (ContextSensitiveResolutionUsingExpectedType,
// experimental in Kotlin 2.5, KT-16768): a simple name that resolves to
// nothing is looked up as a member of the class of its expected type, val
// c: Color = RED reads Color.RED, and the type name of an is or an as that
// resolves to nothing among the nested classes of the subject's sealed
// class, is Left reads is Either.Left. As kotlinc's
// ContextSensitiveResolutionUtils.kt and ExpectedTypeClassRepresentative.kt.

// csrOn reports whether context-sensitive resolution is on.
func (c *Checker) csrOn() bool {
	return c.u.features.On(langfeat.ContextSensitiveResolutionUsingExpectedType)
}

// csrClass returns the class whose members a name may resolve to by
// expected type t (getClassRepresentativeForResolutionByExpectedType): the
// class of a class type, nullable or not, or of the bound of a type
// parameter with a single one, or the component of an intersection that is
// a subclass of all the others, or of the type a builder's variable is
// fixed to on demand. Another type variable, a type parameter with
// several bounds or another type has none.
func (c *Checker) csrClass(t types.Type) *types.ClassSym {
	return c.csrClass1(t, 0)
}

func (c *Checker) csrClass1(t types.Type, depth int) *types.ClassSym {
	if depth > 16 {
		return nil
	}
	switch t.K {
	case types.Int, types.Long, types.Double, types.Float, types.Byte, types.Short, types.Char, types.String, types.Bool:
		// A built-in type's companion object stands for its class.
		return c.builtinCompanion(t.NonNull().String())
	case types.Class:
		if t.C.Anonymous {
			return nil
		}
		return t.C
	case types.TypeParam:
		p := t.Param()
		if p.Intersection {
			var cls []*types.ClassSym
			for _, b := range p.Bounds {
				k := c.csrClass1(b, depth+1)
				if k == nil {
					return nil
				}
				cls = append(cls, k)
			}
			return c.mostSpecificClass(cls)
		}
		if len(p.Bounds) != 1 {
			return nil
		}
		return c.csrClass1(p.Bounds[0], depth+1)
	case types.TypeVar:
		// A builder's variable, as K2 resolves the name against the type
		// that its constraints so far give it: X of yield(X) after
		// yield(m) of a MyEnum m in generate { }.
		if r := c.stub(t.NonNull()); r != nil {
			if v, ok := r.semiFix(t.Param()); ok && !v.HasVars() {
				return c.csrClass1(v, depth+1)
			}
		}
	}
	return nil
}

// mostSpecificClass returns the class of cls that is a subclass of all
// the others, or nil (chooseMostSpecificClass).
func (c *Checker) mostSpecificClass(cls []*types.ClassSym) *types.ClassSym {
	for _, k := range cls {
		all := true
		for _, o := range cls {
			if k != o && !c.isSubclass(types.ClassType(k), o) {
				all = false
				break
			}
		}
		if all {
			return k
		}
	}
	return nil
}

// csrChain returns the classes a name is looked up in for class cls: cls,
// then each class it is nested in that is sealed and that it inherits
// from, while there are such (getParentChainForContextSensitiveResolution).
// With onlySealed, as for types, cls itself only if it is sealed.
func (c *Checker) csrChain(cls *types.ClassSym, onlySealed bool) []*types.ClassSym {
	var out []*types.ClassSym
	for k := cls; k != nil; {
		k.Ensure()
		if !onlySealed || k.Sealed || k.JavaSealed {
			out = append(out, k)
		}
		o := k.Outer
		if o == nil || o == k || !c.isSubclass(types.ClassType(k), o) {
			break
		}
		k, onlySealed = o, true
	}
	return out
}

// csrValue resolves simple name x, which resolves to nothing, as a member
// of the class of its expected type want, or of a sealed class that class
// is nested in: an enum entry or a static field, a nested object, or a
// property of the companion object, such as one it inherits or an
// extension of it. It reports false, with no error, if there is none.
func (c *Checker) csrValue(x *syntax.Ident, want types.Type) (types.Type, bool) {
	if !c.csrOn() {
		return types.InvalidType, false
	}
	if c.csrUntargeted[x] {
		return types.InvalidType, false
	}
	var t types.Type
	var ok bool
	if lows, found := c.csrBranches[x]; found {
		t, ok = c.csrBranchValue(x, want, lows)
	} else if lr := c.csrLambdaTail(x); lr != nil {
		t, ok = c.csrBranchValue(x, want, lr.types)
	} else if cls := c.csrClass(want); want.K != types.Invalid && cls != nil {
		t, ok = c.csrValueIn(x, cls)
	} else {
		return types.InvalidType, false
	}
	if ok && c.csrArgTails[x] && t.K != types.Invalid && want.K != types.Invalid && !want.HasVars() && !c.subtype(t, want) {
		// See csrArgTail.
		c.errorf(x.P, "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is '%s', but '%s' was expected", t, want)
		if c.csrMismatches == nil {
			c.csrMismatches = map[*syntax.Ident]types.Type{}
		}
		c.csrMismatches[x] = t
		return types.InvalidType, true
	}
	return t, ok
}

// csrBranchTails returns the simple names that end the lambdas of block
// b's value, a branch's, through the arguments of its calls: Y of
// id(id { Y }). As a branch of an if or a when without an expected type
// is an argument of K2's synthetic call, whose variable the lambda's
// postponed name blocks from fixing, the other branches' type doesn't
// resolve them: Y of when { a -> fun(): E = E.X; else -> id(id { Y }) }.
func csrBranchTails(b *syntax.Block) []*syntax.Ident {
	var out []*syntax.Ident
	var walk func(x syntax.Expr, inLambda bool)
	walk = func(x syntax.Expr, inLambda bool) {
		switch x := x.(type) {
		case *syntax.Ident:
			if inLambda && !x.Grouped {
				out = append(out, x)
			}
		case *syntax.Call:
			for _, a := range x.Args {
				walk(a, inLambda)
			}
		case *syntax.Lambda:
			if x.Ref == nil && x.Body != nil && len(x.Body.Stmts) > 0 {
				if es, ok := x.Body.Stmts[len(x.Body.Stmts)-1].(*syntax.ExprStmt); ok {
					walk(es.X, true)
				}
			}
		}
	}
	if b != nil && len(b.Stmts) > 0 {
		if es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok {
			walk(es.X, false)
		}
	}
	return out
}

// csrArgTail notes the simple names that end x's branches, through
// nested ones and a lambda's result, and x itself if it is one and self
// is set, as values that K2 checks against their expected type as
// arguments of its synthetic call of the construct: stringProp of
// receive<MyClass>(if (b) MyClass() else stringProp) is
// ARGUMENT_TYPE_MISMATCH where it is, and the if isn't reported (see
// csrValue). A try passes its expected type so wherever it is (tryExpr),
// an if, a when or a lambda only inside a call's system, as an argument
// (call) or the operand of a !!, K2's checkNotNull(x).
func (c *Checker) csrArgTail(x syntax.Expr, self, ifs bool) {
	if !c.csrOn() {
		return
	}
	var tails func(x syntax.Expr, self bool)
	block := func(b *syntax.Block) {
		if b == nil || len(b.Stmts) == 0 {
			return
		}
		if es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok {
			tails(es.X, true)
		}
	}
	tails = func(x syntax.Expr, self bool) {
		switch x := x.(type) {
		case *syntax.Ident:
			if self && !x.Grouped {
				if c.csrArgTails == nil {
					c.csrArgTails = map[*syntax.Ident]bool{}
				}
				c.csrArgTails[x] = true
			}
		case *syntax.Lambda:
			if ifs {
				block(x.Body) // receive<MyClass> { stringProp }
			}
		case *syntax.Try:
			block(x.Body)
			for _, cb := range x.Catches {
				block(cb.Body)
			}
		case *syntax.If:
			if ifs {
				block(x.Then)
				block(x.Else)
			}
		case *syntax.When:
			if ifs {
				for _, b := range x.Branches {
					block(b.Body)
				}
			}
		}
	}
	tails(x, self)
}

// csrBranch notes the types of an if's or a when's branches before body,
// lows, for a simple name body ends with whose value is used: as kotlinc
// resolves the branches as the arguments of a call of fun <T>
// select(vararg branches: T): T, the name resolves by the classes of
// lows, T's lower bounds, as by the branches' expected type, its upper
// one: Right of val s = if (b) MySealed.Left else Right (see
// csrBranchValue). It returns the function that forgets them.
func (c *Checker) csrBranch(body *syntax.Block, valueUsed bool, lows ...types.Type) func() {
	if !c.csrOn() || !valueUsed || body == nil || len(lows) == 0 {
		return func() {}
	}
	id, ok := tailExpr(body).(*syntax.Ident)
	if !ok || id.Grouped {
		return func() {}
	}
	if c.csrBranches == nil {
		c.csrBranches = map[*syntax.Ident][]types.Type{}
	}
	c.csrBranches[id] = lows
	return func() { delete(c.csrBranches, id) }
}

// csrLambdaTail returns the innermost lambda's result if x is the simple
// name it ends with and values it returns before give its result
// variable lower bounds (see lambdaResult.csrTail).
func (c *Checker) csrLambdaTail(x *syntax.Ident) *lambdaResult {
	if len(c.lrets) == 0 {
		return nil
	}
	lr := c.lrets[len(c.lrets)-1]
	if lr.csrTail != x || len(lr.types) == 0 {
		return nil
	}
	return lr
}

// csrBranchValue resolves simple name x, which ends a branch after
// branches of types lows, by those and expected type want: by the
// classes of lows, and want's, that it resolves against, if all resolve
// it to one declaration (see csrAtomClasses).
func (c *Checker) csrBranchValue(x *syntax.Ident, want types.Type, lows []types.Type) (types.Type, bool) {
	var cls []*types.ClassSym
	add := func(t types.Type) {
		if t.K == types.Nothing || t.K == types.Invalid {
			return
		}
		if k := c.csrClass(t); k != nil && !slices.Contains(cls, k) && c.csrProbeIn(x, k) != nil {
			cls = append(cls, k)
		}
	}
	for _, t := range lows {
		add(t)
	}
	if want.K != types.Invalid {
		add(want)
	}
	if len(cls) == 0 {
		return types.InvalidType, false
	}
	var syms []any
	for _, k := range cls {
		syms = append(syms, c.csrProbeIn(x, k))
	}
	if !csrAgree(syms) {
		return types.InvalidType, false
	}
	return c.csrValueIn(x, cls[0])
}

// csrValueIn is csrValue against class cls.
func (c *Checker) csrValueIn(x *syntax.Ident, cls *types.ClassSym) (types.Type, bool) {
	for _, k := range c.csrChain(cls, false) {
		if k != cls && c.csrStaticShadowed(x.Name, k) {
			continue
		}
		if t, ok := c.csrMember(x, k); ok {
			if c.csrResolved == nil {
				c.csrResolved = map[*syntax.Ident]bool{}
			}
			c.csrResolved[x] = true
			return t, true
		}
	}
	return types.InvalidType, false
}

// csrMember checks x as k.name, as csrValue does for one class.
func (c *Checker) csrMember(x *syntax.Ident, k *types.ClassSym) (types.Type, bool) {
	n, nw := len(c.errs), len(c.warns)
	rollback := func() { c.errs, c.warns = c.errs[:n], c.warns[:nw] }
	if len(c.visibleStaticFields(k, x.Name)) > 0 || k.Entries != nil && k.Fields[x.Name] != nil || len(c.companionVarsOf(k, x.Name)) > 0 {
		id := &syntax.Ident{Name: k.DisplayName(), Implicit: true}
		id.P = x.P
		m := &syntax.Member{X: id, Name: x.Name}
		m.P = x.P
		t := c.staticField(m, k)
		if len(c.errs) == n && t.K != types.Invalid {
			m.SetType(t)
			x.Member = m
			return t, true
		}
		rollback()
	}
	if nested := c.nestedOf(k, x.Name); nested != nil {
		nested.Ensure()
		obj := nested
		if !obj.Object {
			obj = nested.Companion
		}
		if obj != nil {
			c.checkClassVisible(obj, x.P)
			if len(c.errs) == n && c.usable(obj, x.P) {
				return objectValue(x, obj), true
			}
			rollback()
		}
	}
	comp := k.Companion
	if k.Object {
		comp = k // an object's own members: MAX_VALUE of Int's companion
	}
	if comp != nil {
		m := &syntax.Member{X: implicitObject(comp, x.P), Name: x.Name}
		m.P = x.P
		t := c.expr(m, noWant)
		if g := m.Getter; g != nil && g.Recv.K != types.Invalid {
			// An extension property, only of the class or its companion
			// (isValidContextSensitiveResolutionToExtension): not Any.bar.
			if r := c.classOf(g.Recv.NonNull()); r != k && r != comp || c.csrExtClash(x.Name, k, comp) {
				rollback()
				return types.InvalidType, false
			}
			// Nor one declared in an object only an import brings in,
			// import ColorExt.EXT: its dispatch receiver would be a
			// qualifier, not an implicit receiver.
			if d := m.Dispatch; d != nil && d != c.cls && !slices.Contains(c.scopeObjects(), d) {
				rollback()
				return types.InvalidType, false
			}
		}
		if len(c.errs) == n && t.K != types.Invalid {
			x.Member, x.CSR = m, true
			return t, true
		}
		rollback()
	}
	return types.InvalidType, false
}

// csrExtClash reports whether both a member extension property of a
// class the code is in and a top-level one extend class k or its
// companion comp with a property named name, which kotlinc resolves by
// neither (KT-89779): bar of foo(bar) for a val MyClass.Companion.bar of
// class A's and the file's.
func (c *Checker) csrExtClash(name string, k, comp *types.ClassSym) bool {
	of := func(gs []*types.FunSym) bool {
		return slices.ContainsFunc(gs, func(g *types.FunSym) bool {
			r := c.classOf(g.Recv.NonNull())
			return r != nil && (r == k || r == comp)
		})
	}
	member := false
	for _, e := range c.enclosingClasses() {
		if of(memberExtProps(e, name)) {
			member = true
			break
		}
	}
	return member && (of(c.userExtProps[name]) || of(c.pkg.ExtProps[name]))
}

// csrType resolves the type name of an is or an as that resolves to
// nothing, ref, a simple name, as a class nested in the subject's class,
// if that is sealed, or in a sealed class the subject's class is nested in
// and inherits from, that inherits from it: Left of when (e) { is Left ->
// } for an e: Either. It returns nil if there is none.
func (c *Checker) csrType(ref *syntax.TypeRef) *types.ClassSym {
	if !c.csrOn() || ref != c.bareRef || strings.Contains(ref.Name, ".") {
		return nil
	}
	cls := c.csrSubjectClass(c.bareSubject)
	if cls == nil {
		return nil
	}
	for _, k := range c.csrChain(cls, true) {
		// Only the sealed class's inheritors, not its other nested
		// classes, as K2 resolves the name among them.
		if nested := c.nestedOf(k, ref.Name); nested != nil && c.isSubclass(types.ClassType(nested), k) {
			if c.csrTypes == nil {
				c.csrTypes = map[*syntax.TypeRef]bool{}
			}
			c.csrTypes[ref] = true
			return nested
		}
	}
	return nil
}

// csrSym returns what simple name x resolved to, to tell whether two
// resolutions agree.
func csrSym(x *syntax.Ident) any {
	switch {
	case x.Object != nil:
		return x.Object
	case x.Member == nil:
		return nil
	case x.Member.Field != nil:
		return x.Member.Field
	case x.Member.Prop != nil:
		return x.Member.Prop
	case x.Member.Getter != nil:
		return x.Member.Getter
	case x.Member.Object != nil:
		return x.Member.Object
	}
	return x.Member
}

// csrAtom is a simple name passed for a parameter of type p with
// variables, which context-sensitive resolution resolves once the bounds
// of the variables are known (see system.resolveCSRAtoms), as kotlinc's
// ConeSimpleNameForContextSensitiveResolution.
type csrAtom struct {
	x *syntax.Ident
	p types.Type
	// compared is set on an argument of a call compared with a value,
	// a == id(X): the value's type, the call's expected type, bounds no
	// variable for x (see csrCompared).
	compared bool
}

// csrCompared checks y, compared with a value whose type is want (a ==
// y, or a when's value condition y), by want. Only a simple name y
// resolves by it (see csrValue), as kotlinc: not X of a == id(X).
func (c *Checker) csrCompared(y syntax.Expr, want types.Type) types.Type {
	if _, ok := y.(*syntax.Ident); ok || !c.csrOn() {
		return c.value(y, want)
	}
	saved := c.csrComparedCall
	c.csrComparedCall = y
	defer func() { c.csrComparedCall = saved }()
	return c.value(y, want)
}

// csrAtomArg returns argument a as a simple name for context-sensitive
// resolution: a name, not in parentheses, that resolves to nothing
// without an expected type. It leaves a unchecked.
func (c *Checker) csrAtomArg(a syntax.Expr) (*syntax.Ident, bool) {
	if !c.csrOn() {
		return nil, false
	}
	id, ok := a.(*syntax.Ident)
	if !ok || id.Grouped || id.Underscore || id.Object != nil || id.Member != nil || id.Sym != nil {
		return nil, false
	}
	n := len(c.errs)
	saved := *id
	_, valued := c.classValues[id]
	t := c.expr(id, noWant)
	failed := false
	for _, e := range c.errs[n:] {
		if e.Pos == id.P && csrNoCandidate[e.Name] {
			failed = true
		}
	}
	if o := id.Object; t.K != types.Invalid && o != nil && (c.hiddenObject(o) || !c.classVisible(o)) {
		failed = true // an object hidden by @Deprecated(level = HIDDEN)
	}
	c.errs = c.errs[:n]
	*id = saved
	if !valued {
		delete(c.classValues, id)
	}
	return id, failed
}

// csrInstead resolves simple name x by expected type want (see csrValue)
// where the declaration it was checked as, of type t, is one it may not
// use: an imported member extension of another receiver, import
// ColorExt.EXT of a val MyColor.Companion.EXT in object ColorExt. It
// reports false, leaving x and t's errors as they are, if it is not, or
// x resolves to nothing by want either.
func (c *Checker) csrInstead(x *syntax.Ident, want types.Type, t types.Type) (types.Type, bool) {
	if !c.csrOn() || c.dotRecv != nil && c.dotRecv.X == syntax.Expr(x) {
		return t, false
	}
	n := -1
	for i := len(c.errs) - 1; i >= 0 && c.errs[i].Pos == x.P; i-- {
		if csrNoCandidate[c.errs[i].Name] {
			n = i
		}
	}
	if n < 0 {
		return t, false
	}
	errs := slices.Clone(c.errs[n:])
	saved := *x
	c.errs = c.errs[:n]
	*x = syntax.Ident{Name: saved.Name}
	x.P = saved.P
	if t, ok := c.csrValue(x, want); ok {
		return t, true
	}
	*x = saved
	c.errs = append(c.errs[:n], errs...)
	return t, false
}

// csrNoCandidate are the errors of a simple name that mean it resolves to
// no declaration it may use, which context-sensitive resolution then
// looks for (shouldBeResolvedInContextSensitiveMode).
var csrNoCandidate = map[string]bool{
	"UNRESOLVED_REFERENCE":                true,
	"UNRESOLVED_REFERENCE_WRONG_RECEIVER": true,
	"NO_COMPANION_OBJECT":                 true,
	"FUNCTION_CALL_EXPECTED":              true,
	"INVISIBLE_REFERENCE":                 true,
	"DEPRECATION_ERROR":                   true,
}

// csrProbe returns what simple name x resolves to by expected type want
// (see csrValue), or nil, leaving x unchecked.
func (c *Checker) csrProbe(x *syntax.Ident, want types.Type) any {
	if cls := c.csrClass(want); cls != nil {
		return c.csrProbeIn(x, cls)
	}
	return nil
}

// csrAgree reports whether syms, what each candidate kept resolves a
// simple name to, are one declaration: foo(X) for foo(MyEnum1) and
// foo(MyEnum2), both with an entry X, leaves X unresolved, as kotlinc.
func csrAgree(syms []any) bool {
	for _, s := range syms[1:] {
		if s != syms[0] {
			return false
		}
	}
	return true
}

// csrProbeIn returns what simple name x resolves to against class cls
// (see csrValueIn), or nil, leaving x unchecked.
func (c *Checker) csrProbeIn(x *syntax.Ident, cls *types.ClassSym) any {
	n := len(c.errs)
	saved := *x
	_, wasResolved := c.csrResolved[x]
	var sym any
	if _, ok := c.csrValueIn(x, cls); ok {
		sym = csrSym(x)
	}
	c.errs = c.errs[:n]
	*x = saved
	if !wasResolved {
		delete(c.csrResolved, x)
	}
	return sym
}

// csrAtomClasses returns the classes atom a may resolve against in s: the
// class of its parameter's type, or, for a type variable, the classes of
// its known bounds that a resolves against, the lower ones and the most
// specific upper one, or every upper one if none is (kotlinc's
// StateProducerForAtomWithExpectedTypeAsStaticReceiver).
func (c *Checker) csrAtomClasses(s *system, a csrAtom) []*types.ClassSym {
	pt := s.apply(a.p).NonNull() // T? of assign(value: T?) is T's
	tv := s.unfixedVar(pt)
	if pt.K != types.TypeVar || tv == nil {
		if k := c.csrClass(pt); k != nil {
			return []*types.ClassSym{k}
		}
		return nil
	}
	add := func(set []*types.ClassSym, t types.Type) []*types.ClassSym {
		if t = s.apply(t); t.HasVars() {
			return set
		}
		if k := c.csrClass(t); k != nil && !slices.Contains(set, k) && c.csrProbeIn(a.x, k) != nil {
			set = append(set, k)
		}
		return set
	}
	var lows, ups []*types.ClassSym
	// The bounds of the variables tv is bounded by, S <: T of
	// select(MySealed.Left, id(Right)) for id's S, are its own: T's
	// lower MySealed.Left and its upper MySealed.
	seen := map[*tvar]bool{}
	var collect func(tv *tvar)
	collect = func(tv *tvar) {
		if seen[tv] {
			return
		}
		seen[tv] = true
		for _, l := range tv.lower {
			lows = add(lows, l)
		}
		if !a.compared || len(seen) > 1 {
			for _, u := range tv.upper {
				if uv := s.unfixedVar(u); uv != nil {
					collect(uv)
				} else {
					ups = add(ups, u)
				}
			}
		}
		for _, b := range tv.v.Bounds {
			ups = add(ups, b) // T of fun <T : MyEnum> f(t: T)
		}
	}
	collect(tv)
	out := lows
	if k := c.mostSpecificClass(ups); k != nil {
		ups = []*types.ClassSym{k}
	}
	for _, k := range ups {
		if !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// resolveCSRAtoms resolves the simple names passed for parameters with
// variables, against the classes their bounds give (csrAtomClasses), and
// constrains the parameters by their types: InheritorObject of
// consume(id(InheritorObject)) for a consume(MyClass). All the classes
// must give the same declaration. A name that resolves to none is
// UNRESOLVED_REFERENCE, and one whose type doesn't fit,
// ARGUMENT_TYPE_MISMATCH.
func (s *system) resolveCSRAtoms() {
	c := s.c
	for len(s.csrAtoms) > 0 {
		a := s.csrAtoms[0]
		s.csrAtoms = s.csrAtoms[1:]
		classes := c.csrAtomClasses(s, a)
		var cls *types.ClassSym
		var sym any
		for _, k := range classes {
			ks := c.csrProbeIn(a.x, k)
			if ks == nil {
				continue
			}
			if cls == nil {
				cls, sym = k, ks
			} else if ks != sym {
				cls = nil
				break
			}
		}
		var t types.Type
		ok := false
		if cls != nil {
			t, ok = c.csrValueIn(a.x, cls)
		}
		if !ok {
			// Its errors without an expected type.
			if t = c.value(a.x, noWant); t.K == types.Invalid {
				continue
			}
		}
		a.x.SetType(t)
		trial := s.clone()
		if trial.sub(t, a.p); trial.ok {
			*s = *trial
		} else {
			c.errorf(a.x.P, "ARGUMENT_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", t, s.apply(a.p))
		}
	}
}

// csrCandidates keeps, of candidates cs of call x, those that the simple
// names atoms (see csrAtom), arguments x.Args[i] for i in atoms, may
// resolve for: by a parameter type that is not a type variable, against
// its class, as kotlinc finds a candidate inapplicable whose argument
// resolves to nothing. Candidates kept that resolve a name to different
// declarations keep none. A name whose parameter has no variables in any
// candidate kept is checked against the first one's, ts[i] its type, and
// left out of atoms. If none is kept, the names are reported as
// resolving to nothing, and it reports false.
func (c *Checker) csrCandidates(x *syntax.Call, cs []*candidate, ts []types.Type, atoms *[]int) ([]*candidate, bool) {
	var kept []*candidate
	syms := make([][]any, len(x.Args))
	for _, cd := range cs {
		got := map[int]any{}
		fits := true
		for _, i := range *atoms {
			// Iterable<T> has a class, Iterable, as MyEnum has; only a
			// variable, T, waits for its bounds (see csrAtomClasses).
			if p := cd.params[i]; p.K != types.TypeVar {
				if got[i] = c.csrProbe(x.Args[i].(*syntax.Ident), p); got[i] == nil {
					fits = false
					break
				}
			}
		}
		if fits {
			kept = append(kept, cd)
			for i, sym := range got {
				syms[i] = append(syms[i], sym)
			}
		}
	}
	if slices.ContainsFunc(syms, func(s []any) bool { return len(s) > 1 && !csrAgree(s) }) {
		kept = nil
	}
	if len(kept) == 0 {
		for _, i := range *atoms {
			ts[i] = c.value(x.Args[i], noWant)
		}
		return nil, false
	}
	var rest []int
	for _, i := range *atoms {
		if slices.ContainsFunc(kept, func(cd *candidate) bool { return cd.params[i].HasVars() }) {
			rest = append(rest, i)
			continue
		}
		ts[i] = c.value(x.Args[i], kept[0].params[i])
	}
	*atoms = rest
	return kept, true
}

// csrPlainCandidates returns, of candidates cs of call x, those that the
// simple names among its arguments that resolve only by an expected type
// resolve for, by their parameters' types, and, for each name, the type
// of its parameter in the first: overload(EnumValue1) calls
// overload(arg: MyEnum), not overload(arg: MyClass). It returns nil if
// no argument is such a name, none of the candidates fits them, or those
// that fit resolve one to different declarations.
func (c *Checker) csrPlainCandidates(x *syntax.Call, cs []callee) ([]callee, map[syntax.Expr]types.Type) {
	if !c.csrOn() {
		return nil, nil
	}
	var atoms []int
	for i, a := range x.Args {
		if _, ok := c.csrAtomArg(a); ok {
			atoms = append(atoms, i)
		}
	}
	if len(atoms) == 0 {
		return nil, nil
	}
	var kept []callee
	syms := make([][]any, len(x.Args))
	for _, cl := range cs {
		got := make([]any, len(atoms))
		fits := true
		for j, i := range atoms {
			if got[j] = c.csrProbe(x.Args[i].(*syntax.Ident), cl.argType(i, x.Args)); got[j] == nil {
				fits = false
				break
			}
		}
		if fits {
			kept = append(kept, cl)
			for j, i := range atoms {
				syms[i] = append(syms[i], got[j])
			}
		}
	}
	if len(kept) == 0 || slices.ContainsFunc(syms, func(s []any) bool { return len(s) > 1 && !csrAgree(s) }) {
		return nil, nil
	}
	wants := map[syntax.Expr]types.Type{}
	for _, i := range atoms {
		wants[x.Args[i]] = kept[0].argType(i, x.Args)
	}
	return kept, wants
}

// csrAmbiguity reports simple name y, compared with a value of type xt
// (a == y, or a when's value condition), that resolved without
// context-sensitive resolution to another declaration than the members of
// the first class in xt's chain (see csrChain) with members of its name:
// CONTEXT_SENSITIVE_RESOLUTION_AMBIGUITY, as kotlinc's
// FirContextSensitiveResolutionAmbiguityCheckerForEqualities. The members
// are a sealed class's nested classes, the static fields and enum
// entries, and the companion object's own properties.
func (c *Checker) csrAmbiguity(y syntax.Expr, xt types.Type) {
	id, ok := y.(*syntax.Ident)
	if !ok || !c.csrOn() || c.csrResolved[id] || y.Type().K == types.Invalid {
		return
	}
	if c.entryLocals[id.Sym] {
		// As K2, a local variable of an inferred type initialized with
		// an enum entry is no ambiguity: when (s) { FIRST -> ... } for
		// a val FIRST = Sample.THIRD. One declared a Sample, a parameter
		// or one initialized otherwise is.
		return
	}
	resolved := csrIdentSyms(id)
	if len(resolved) == 0 {
		return
	}
	cls := c.csrClass(xt)
	if cls == nil {
		return
	}
	for _, k := range c.csrChain(cls, false) {
		cands := c.csrCandidateSyms(k, id.Name)
		if len(cands) == 0 {
			continue
		}
		if !slices.ContainsFunc(resolved, func(s any) bool { return slices.Contains(cands, s) }) {
			c.errorf(id.P, "CONTEXT_SENSITIVE_RESOLUTION_AMBIGUITY", "ambiguity between candidates resolved with and without the expected type: %s", id.Name)
		}
		return
	}
}

// csrIdentSyms returns the declarations simple name x may stand for.
func csrIdentSyms(x *syntax.Ident) []any {
	var out []any
	if x.Sym != nil {
		out = append(out, x.Sym)
	}
	if o := x.Object; o != nil {
		out = append(out, o)
		if o.CompanionOf != nil {
			out = append(out, o.CompanionOf)
		}
	}
	if m := x.Member; m != nil {
		for _, s := range []*types.VarSym{m.Prop, m.Field} {
			if s != nil {
				out = append(out, s)
			}
		}
		if m.Object != nil {
			out = append(out, m.Object)
		}
	}
	return out
}

// csrCandidateSyms returns the members of class k named name that
// context-sensitive resolution may find, for csrAmbiguity.
func (c *Checker) csrCandidateSyms(k *types.ClassSym, name string) []any {
	var out []any
	if k.Sealed || k.JavaSealed {
		if n := c.nestedOf(k, name); n != nil {
			out = append(out, n)
		}
	}
	if f := k.Fields[name]; f != nil {
		out = append(out, f)
	}
	for _, f := range c.visibleStaticFields(k, name) {
		if !slices.Contains(out, any(f)) {
			out = append(out, f)
		}
	}
	if comp := k.Companion; comp != nil {
		if p := c.memberProp(comp, name); p != nil && p.Owner == comp {
			out = append(out, p)
		}
	}
	return out
}

// csrTypeAmbiguity reports the simple type name ref of an is or an as,
// of type t, that resolved without context-sensitive resolution to
// another class than the classes of its name nested in the first sealed
// class in the subject's chain with such: as kotlinc's
// FirContextSensitiveResolutionAmbiguityCheckerForTypeOperators.
func (c *Checker) csrTypeAmbiguity(ref *syntax.TypeRef, t types.Type, subject types.Type) {
	if !c.csrOn() || c.csrTypes[ref] || ref.Ret != nil || ref.Name == "" || strings.Contains(ref.Name, ".") || t.K == types.Invalid || t.IsParam() {
		return
	}
	cls := c.csrSubjectClass(subject)
	if cls == nil {
		return
	}
	for _, k := range c.csrChain(cls, true) {
		n := c.nestedOf(k, ref.Name)
		if n == nil {
			continue
		}
		if t.K != types.Class || t.C != n {
			c.errorf(ref.P, "CONTEXT_SENSITIVE_RESOLUTION_AMBIGUITY", "ambiguity between candidates resolved with and without the expected type: %s", ref.Name)
		}
		return
	}
}

// csrSubjectClass returns the class the type of the subject of an is or
// an as stands for, subject, for context-sensitive resolution: as in K2,
// whose type is the intersection of the subject's declared type and its
// smart casts (c.csrKnown), the most specific of their classes. Any adds
// none.
func (c *Checker) csrSubjectClass(subject types.Type) *types.ClassSym {
	var cls []*types.ClassSym
	for _, t := range append([]types.Type{subject}, c.csrKnown...) {
		if t.K == types.Any {
			continue
		}
		k := c.csrClass(t)
		if k == nil {
			return nil
		}
		if !slices.Contains(cls, k) {
			cls = append(cls, k)
		}
	}
	if len(cls) == 1 {
		return cls[0]
	}
	return c.mostSpecificClass(cls)
}

// finishCSRPartials completes on their own the systems of partials, the
// generic calls passed to an overloaded call, if any of them waits for a
// simple name's expected type (see resolveCSRAtoms), and reports whether
// it did: their names resolve then to nothing, and their variables are
// not inferred.
func (c *Checker) finishCSRPartials(partials []*system) bool {
	if !slices.ContainsFunc(partials, func(s *system) bool { return len(s.csrAtoms) > 0 }) {
		return false
	}
	for _, s := range partials {
		s.finish()
	}
	return true
}

// csrStaticShadowed reports whether a static property named name of
// class k, a companion block's or a companion extension, which context-
// sensitive resolution finds in a supertype of the expected type's class,
// gives way to an extension property of the name, of any receiver, that
// the file sees: kotlinc's bar is unresolved then (KT-89822).
func (c *Checker) csrStaticShadowed(name string, k *types.ClassSym) bool {
	if len(k.StaticProps[name]) == 0 && len(c.companionVarsOf(k, name)) == 0 {
		return false
	}
	if len(c.userExtProps[name]) > 0 || len(c.pkg.ExtProps[name]) > 0 {
		return true
	}
	for _, p := range c.userStars {
		if len(p.ExtProps[name]) > 0 {
			return true
		}
	}
	return false
}
