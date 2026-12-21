package check

import (
	"fmt"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// declareAlias creates the symbol of a typealias, at the top level of the
// file's package or nested in outer.
func (c *Checker) declareAlias(d *syntax.TypeAliasDecl, outer *types.ClassSym) *types.AliasSym {
	a := &types.AliasSym{Name: d.Name, Pkg: c.file.Package, Outer: outer, Decl: d,
		Private: d.Visibility == syntax.Private, Internal: d.Visibility == syntax.Internal}
	for _, p := range d.TypeParams {
		if len(p.Bounds) > 0 {
			c.errorf(p.P, "BOUND_ON_TYPE_ALIAS_PARAMETER_NOT_ALLOWED", "bounds are not allowed on type alias parameters")
		}
		if p.Reified {
			c.errorf(p.P, "REIFIED_TYPE_PARAMETER_ON_ALIAS_ERROR", "applying reified modifier to a type parameter of a type alias makes no sense")
		}
	}
	a.TypeParams = c.declareTypeParams(d.TypeParams, a, false)
	d.Sym = a
	c.u.aliasFile[a] = c
	c.aliases = append(c.aliases, d)
	return a
}

// localTypeAlias declares typealias s of a block, which the code after it
// in the block sees, and resolves its right side there, as K2 does with
// LocalTypeAliases. Without it, as in K2, it is reported, and declared
// all the same.
func (c *Checker) localTypeAlias(s *syntax.LocalTypeAlias) {
	d := s.Decl
	if !c.u.features.On(langfeat.LocalTypeAliases) {
		c.experimentalFeature(d.P, "local type aliases", "-Xlocal-type-aliases")
	}
	a := &types.AliasSym{Name: d.Name, Pkg: c.file.Package, Decl: d, Local: true}
	for _, p := range d.TypeParams {
		if len(p.Bounds) > 0 {
			c.errorf(p.P, "BOUND_ON_TYPE_ALIAS_PARAMETER_NOT_ALLOWED", "bounds are not allowed on type alias parameters")
		}
		if p.Reified {
			c.errorf(p.P, "REIFIED_TYPE_PARAMETER_ON_ALIAS_ERROR", "applying reified modifier to a type parameter of a type alias makes no sense")
		}
	}
	a.TypeParams = c.declareTypeParams(d.TypeParams, a, false)
	d.Sym = a
	c.u.aliasFile[a] = c
	if c.scope != nil {
		// In scope in its own right side, typealias A = A, which is
		// recursive, but not in those of the typealiases before it.
		for _, k := range c.scope.classes {
			if k.Decl.(*syntax.ClassDecl).Name == d.Name {
				c.localRedeclaration(d.P, d.Name)
				c.localRedeclaration(k.Decl.(*syntax.ClassDecl).P, d.Name)
			}
		}
		for _, b := range c.scope.aliases {
			if b.Name == d.Name {
				c.localRedeclaration(d.P, d.Name)
				c.localRedeclaration(b.Decl.(*syntax.TypeAliasDecl).P, d.Name)
			}
		}
		c.scope.aliases = append(c.scope.aliases, a)
	}
	c.resolveAlias(a)
	c.localAliasChecks(d)
	c.declAnnotations(d, nil)
}

// localClassAliases checks the typealiases of the local class or object
// expression's class being declared and of its nested classes (c.classes),
// which are local, as K2's: without LocalTypeAliases, reported, and
// resolved where the class is, before its members' types.
func (c *Checker) localClassAliases() {
	for _, cd := range c.classes {
		for _, m := range cd.Members {
			d, ok := m.(*syntax.TypeAliasDecl)
			if !ok || d.Sym == nil {
				continue
			}
			d.Sym.Local = true
			if !c.u.features.On(langfeat.LocalTypeAliases) {
				c.experimentalFeature(d.P, "local type aliases", "-Xlocal-type-aliases")
			}
		}
	}
	for _, cd := range c.classes {
		for _, m := range cd.Members {
			if d, ok := m.(*syntax.TypeAliasDecl); ok && d.Sym != nil {
				c.resolveAlias(d.Sym)
				c.localAliasChecks(d)
			}
		}
	}
}

// exprTypeAliases reports, without LocalTypeAliases, the local typealiases
// that recovery from a syntax error keeps where an expression is expected
// (File.LocalTypeAliases), val b = typealias B = A, as K2 does.
func (c *Checker) exprTypeAliases() {
	if c.u.features.On(langfeat.LocalTypeAliases) || len(c.file.LocalTypeAliases) == 0 {
		return
	}
	var ps []syntax.Pos
	for x := range c.file.LocalTypeAliases {
		ps = append(ps, x.Pos())
	}
	slices.SortFunc(ps, comparePos)
	for _, p := range ps {
		c.experimentalFeature(p, "local type aliases", "-Xlocal-type-aliases")
	}
}

// localAliasCtor checks the constructor call x through local typealias a
// of class cls whose expansion captures the type parameters of the code
// around it, as K2: the class's own type arguments are inferred, as with
// no type arguments written (C(x) of typealias C = Cell<T>), and one it
// takes from the code around the class, of a local class, can't be
// (CANNOT_INFER_PARAMETER_TYPE, LT() of typealias LT = L).
func (c *Checker) localAliasCtor(x *syntax.Call, a *types.AliasSym, cls *types.ClassSym, p syntax.Pos, want types.Type, sink *system) (types.Type, bool) {
	if !a.Local || a.Captures == "" || len(x.TypeArgs) > 0 || len(a.TypeParams) > 0 || a.Type.K != types.Class || a.Type.C != cls || a.Type.A == nil {
		return types.Type{}, false
	}
	own := len(cls.TypeParams) - cls.OuterParams
	outer := false
	for i, arg := range a.Type.A.List {
		if i >= own && i < len(cls.TypeParams) && arg.V != types.Star && arg.T.Has(func(u types.Type) bool { return u.IsParam() }) {
			c.cannotInfer(p, cls.TypeParams[i].Name)
			outer = true
		}
	}
	if outer {
		c.args(x, nil)
		return types.InvalidType, true
	}
	return c.construct(x, cls, p, want, sink), true
}

// cannotInfer reports CANNOT_INFER_PARAMETER_TYPE of type parameter name
// at p, once.
func (c *Checker) cannotInfer(p syntax.Pos, name string) {
	msg := fmt.Sprintf("cannot infer type for type parameter '%s'. Specify it explicitly.", name)
	if !c.hasErrorAt(p, msg) {
		c.errorf(p, "CANNOT_INFER_PARAMETER_TYPE", "%s", msg)
	}
}

// localRedeclaration reports a local class or typealias at p whose name
// another of its scope has, as K2's REDECLARATION, once.
func (c *Checker) localRedeclaration(p syntax.Pos, name string) {
	if !c.hasErrorAt(p, "conflicting declarations") {
		c.errorf(p, "REDECLARATION", "conflicting declarations: %s", name)
	}
}

// localAliasChecks checks typealias d of a block or of a local class, once
// its right side is resolved where it is declared, as checkAliasBounds and
// aliasArrayNothing check the file's: its expansion mustn't use the type
// parameters of the code around it (TYPEALIAS_EXPANSION_CAPTURES_OUTER_TYPE_PARAMETERS,
// as K2 reports them, by the fully expanded type).
func (c *Checker) localAliasChecks(d *syntax.TypeAliasDecl) {
	a := d.Sym
	if a == nil || !a.Resolved || a.Type.K == types.Invalid || d.Type == nil {
		return
	}
	if !d.Inner && a.Captures == "" {
		var captured []*types.TypeParamSym
		a.Type.Has(func(t types.Type) bool {
			if t.IsParam() && t.Param().Owner != any(a) && !slices.Contains(captured, t.Param()) {
				captured = append(captured, t.Param())
			}
			return false
		})
		if len(captured) > 0 {
			a.Captures = capturedParams(captured, func(*types.TypeParamSym) bool { return false })
			c.errorf(d.Type.P, "TYPEALIAS_EXPANSION_CAPTURES_OUTER_TYPE_PARAMETERS", "type alias expansion captures outer type parameters: %s", a.Captures)
		}
	}
	saved, savedCls := c.tparams, c.lookupCls
	c.tparams, c.lookupCls = c.aliasParams(a), c.aliasLookup(a)
	c.checkAliasBound(d)
	c.tparams, c.lookupCls = saved, savedCls
	c.aliasArrayNothing(d)
}

// aliasParams returns the type parameters typealias a's right side sees:
// its own, and those of the code around a local one, which its expansion
// captures (see localAliasChecks), and the class's of an inner one, an
// error, as in K2.
func (c *Checker) aliasParams(a *types.AliasSym) []*types.TypeParamSym {
	d := a.Decl.(*syntax.TypeAliasDecl)
	switch {
	case d.Inner && a.Outer != nil:
		return slices.Concat(a.TypeParams, a.Outer.TypeParams)
	case a.Local && a.Outer == nil:
		return slices.Concat(a.TypeParams, c.tparams)
	case a.Local:
		// Of a local class: the type parameters of the code around it,
		// which the class sees last.
		return slices.Concat(a.TypeParams, a.Outer.TypeParams[len(a.Outer.TypeParams)-a.Outer.OuterParams:])
	}
	return a.TypeParams
}

// aliasLookup returns the class whose nested classes typealias a's right
// side sees by their simple names: its class's, or, for one of a block,
// those of the code around it.
func (c *Checker) aliasLookup(a *types.AliasSym) *types.ClassSym {
	if a.Local && a.Outer == nil {
		return c.lookupCls
	}
	return a.Outer
}

// resolveAliases resolves the right sides of the file's typealiases, in
// the file's scope. One alias can stand for another, which is resolved
// first, in its own file's scope.
func (c *Checker) resolveAliases() {
	for _, d := range c.aliases {
		c.resolveAlias(d.Sym)
	}
}

// resolveAlias resolves a typealias's right side once. An alias that
// expands to itself is an error, as with kotlinc.
func (c *Checker) resolveAlias(a *types.AliasSym) {
	if a.Resolved {
		return
	}
	d := a.Decl.(*syntax.TypeAliasDecl)
	if a.Resolving {
		// Each alias of the cycle is an error: A and B of typealias A =
		// B and typealias B = A.
		cycle := c.u.aliasStack
		if i := slices.Index(cycle, a); i >= 0 {
			cycle = cycle[i:]
		} else {
			cycle = []*types.AliasSym{a}
		}
		for _, x := range cycle {
			if x.Resolved {
				continue
			}
			c.u.aliasFile[x].errorf(x.Decl.(*syntax.TypeAliasDecl).P, "RECURSIVE_TYPEALIAS_EXPANSION", "recursive type alias in expansion: %s", x.Name)
			x.Type, x.Resolved = types.InvalidType, true
		}
		return
	}
	if owner := c.u.aliasFile[a]; owner != c {
		owner.resolveAlias(a)
		return
	}
	a.Resolving = true
	c.u.aliasStack = append(c.u.aliasStack, a)
	savedParams, savedCls, savedChecks, savedNested := c.tparams, c.lookupCls, c.noBoundChecks, c.nestedAlias
	// An inner typealias, an error, sees its class's type parameters, as
	// in K2: typealias TSDA = C<T>.D in a C<T> (see outerAliasType).
	c.tparams, c.lookupCls, c.noBoundChecks, c.nestedAlias = c.aliasParams(a), c.aliasLookup(a), true, nil
	if a.Outer != nil && !d.Inner {
		c.nestedAlias = a
	}
	n := len(c.errs)
	t := c.resolveType(d.Type)
	if hasErrorType(t) && len(c.errs) > n && !a.Resolved {
		a.ErrorArgs = onlyArgErrors(d.Type, c.errs[n:])
	}
	c.tparams, c.lookupCls, c.noBoundChecks, c.nestedAlias = savedParams, savedCls, savedChecks, savedNested
	c.u.aliasStack = c.u.aliasStack[:len(c.u.aliasStack)-1]
	a.Resolving = false
	if !a.Resolved { // not already invalid as part of a cycle
		a.Type, a.Resolved = t, true
	}
	// Its parameters' bounds, BOUND_ON_TYPE_ALIAS_PARAMETER_NOT_ALLOWED,
	// are still resolved, as in K2, once the alias is: R<T : List<R>> is
	// WRONG_NUMBER_OF_TYPE_ARGUMENTS of R too (boundsViolationRecursive.kt).
	if slices.ContainsFunc(d.TypeParams, func(p *syntax.TypeParam) bool { return len(p.Bounds) > 0 }) {
		savedParams, savedCls, savedChecks := c.tparams, c.lookupCls, c.noBoundChecks
		c.tparams, c.lookupCls, c.noBoundChecks = c.aliasParams(a), c.aliasLookup(a), true
		for _, p := range d.TypeParams {
			for _, b := range p.Bounds {
				c.resolveType(b)
			}
		}
		c.tparams, c.lookupCls, c.noBoundChecks = savedParams, savedCls, savedChecks
	}
}

// onlyArgErrors reports whether errs, those of resolving type ref, are
// all unresolved names in its type arguments, its outer type's included:
// Foo<X> or Outer<T>.Inner<X> of an unresolved X, but not X<Int>.
func onlyArgErrors(ref *syntax.TypeRef, errs []*syntax.Error) bool {
	if ref.Ret != nil || ref.Known != nil {
		return false
	}
	in := map[syntax.Pos]bool{}
	var walk func(r *syntax.TypeRef)
	walk = func(r *syntax.TypeRef) {
		if r == nil {
			return
		}
		in[r.P] = true
		for _, a := range r.Args {
			walk(a.Type)
		}
		for _, p := range r.Params {
			walk(p)
		}
		walk(r.Recv)
		walk(r.Ret)
		walk(r.Outer)
	}
	var args func(r *syntax.TypeRef)
	args = func(r *syntax.TypeRef) {
		for _, a := range r.Args {
			walk(a.Type)
		}
		if r.Outer != nil {
			args(r.Outer)
		}
	}
	args(ref)
	for _, e := range errs {
		if e.Name != "UNRESOLVED_REFERENCE" || !in[e.Pos] {
			return false
		}
	}
	return true
}

// aliasClass returns the class a typealias expands to, if it expands to a
// class type: Alias(x) calls its constructor, Alias.x reads its companion.
func (c *Checker) aliasClass(a *types.AliasSym) *types.ClassSym {
	c.resolveAlias(a)
	return a.Class()
}

// lookupAlias finds one of the program's typealiases by its simple or
// qualified name: Alias, a.b.Alias or Outer.Alias.
func (c *Checker) lookupAlias(name string) *types.AliasSym {
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		return c.findClassifier(name).alias
	}
	prefix, last := name[:i], name[i+1:]
	if p := c.u.Pkgs[prefix]; p != nil {
		if a := p.Aliases[last]; a != nil {
			return a
		}
	}
	if c.lookupAlias(prefix) != nil {
		return nil // C.Self.Self, through typealias Self = C
	}
	if cls := c.lookupClass(prefix); cls != nil {
		cls.Ensure()
		if a := cls.Aliases[last]; a != nil {
			return a
		}
	}
	if c.u.ext.kotlin {
		return c.u.ext.pkgAlias(prefix, last)
	}
	return nil
}

// expandAlias resolves a reference to a typealias: the type it stands
// for, with the reference's type arguments.
func (c *Checker) expandAlias(a *types.AliasSym, ref *syntax.TypeRef) types.Type {
	t, _ := c.expandAliasArgs(a, ref)
	return t
}

// expandAliasArgs is expandAlias that also returns the type arguments it
// expanded the alias with, nil if it didn't.
func (c *Checker) expandAliasArgs(a *types.AliasSym, ref *syntax.TypeRef) (types.Type, []types.Arg) {
	c.resolveAlias(a)
	if a.Captures != "" {
		// typealias B = Generic<A>, of a typealias A = Inner that
		// captures: so does B's expansion.
		c.aliasCaptures(a.Captures)
	}
	if ref.Args == nil && ref == c.bareRef && len(a.TypeParams) > 0 && a.Type.K == types.Class {
		if !bareTypeAlias(a) {
			// MMTT of typealias MMTT<T> = MutableMap<T, T>, whose
			// arguments K2 can't infer from the subject's.
			c.errorf(ref.P, "NO_TYPE_ARGUMENTS_ON_RHS", "%s expected for typealias %s; use %s<*> if you don't want to pass type arguments", countArgs(len(a.TypeParams)), a.Name, a.Name)
			return types.InvalidType, nil
		}
		t := c.bareType(a.Type.C, ref, c.bareSubject)
		if a.Type.N {
			t = t.Nullable() // NL of typealias NL<T> = List<T>?
		}
		return t, nil
	}
	if len(ref.Args) != len(a.TypeParams) {
		p := ref.P
		if ref.Args != nil {
			p = ref.Args[0].P
		}
		c.errorf(p, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s", aliasArgsMsg(a))
		return types.InvalidType, nil
	}
	args := make([]types.Arg, len(ref.Args))
	for i, r := range ref.Args {
		args[i] = types.Arg{V: r.Variance}
		if r.Variance == types.Star {
			continue
		}
		if args[i].T = c.resolveType(r.Type); args[i].T.K == types.Invalid {
			return types.InvalidType, nil
		}
	}
	for i, arg := range args {
		if (arg.V == types.In || arg.V == types.Out) && projectionConflicts(a.Type, a.TypeParams[i], arg.V) {
			if ref == c.classLitRef {
				args[i] = types.Arg{V: types.Star}
				continue
			}
			c.errorf(ref.Args[i].P, "CONFLICTING_PROJECTION_IN_TYPEALIAS_EXPANSION", "conflicting projection in typealias expansion: typealias %s uses %s where '%s' conflicts with the variance", a.Name, a.TypeParams[i].Name, arg.V)
			// As in K2, the argument is then a star.
			args[i] = types.Arg{V: types.Star}
		}
	}
	for i, arg := range args {
		if (arg.V == types.In || arg.V == types.Out) && ref != c.classLitRef && projectionRedundant(a.Type, a.TypeParams[i], arg.V) {
			c.redundantProjection(ref.Args[i].P)
		}
	}
	t := a.Expand(args)
	if t.K == types.Invalid {
		return t, nil
	}
	if c.recvAlias != nil && c.recvAlias.a == a {
		// recv.P() of an inner typealias P = Pair<T, T> of a C<T>: of
		// the receiver's type arguments, as K2 takes them.
		t = c.recvAlias.sub.Apply(t)
	}
	if !c.noBoundChecks {
		known := make([]bool, len(args))
		for i := range known {
			known[i] = args[i].V != types.Star && !args[i].T.HasVars()
		}
		c.expansionBounds(a, args, known, ref, nil, nil)
	}
	return c.nullable(t, ref), args
}

// bareAlias reports whether typealias a may be written without its type
// arguments in an is or as, as its class may: it expands to a class whose
// type arguments are its own type parameters, each once, as in
// typealias L<T> = List<T>.
func bareAlias(a *types.AliasSym) bool {
	t := a.Type
	if len(a.TypeParams) == 0 || t.K != types.Class || t.N || t.A == nil || len(t.A.List) != len(a.TypeParams) {
		return false
	}
	seen := map[*types.TypeParamSym]bool{}
	for _, arg := range t.A.List {
		if arg.V != types.Inv || !arg.T.IsParam() || arg.T.N || seen[arg.T.Param()] {
			return false
		}
		seen[arg.T.Param()] = true
	}
	return true
}

// bareTypeAlias reports whether typealias a may be written without its
// type arguments in an is or as, standing for its class written so, as in
// K2: each type argument of its expansion is a star or one of its own
// type parameters, unprojected and once. List<*> of typealias LStar<T>
// and List<X> of typealias MyList<T, X> are, MutableMap<T, T>,
// MutableMap<String, T> and MutableList<out T> aren't.
func bareTypeAlias(a *types.AliasSym) bool {
	t := a.Type
	if t.K != types.Class || t.A == nil {
		return false
	}
	seen := map[*types.TypeParamSym]bool{}
	for _, arg := range t.A.List {
		if arg.V == types.Star {
			continue
		}
		if arg.V != types.Inv || !arg.T.IsParam() || arg.T.N || seen[arg.T.Param()] || !slices.Contains(a.TypeParams, arg.T.Param()) {
			return false
		}
		seen[arg.T.Param()] = true
	}
	return true
}

// projectionConflicts reports whether type parameter p of a typealias,
// given the projection v, is an argument of a class in t whose variance
// is the opposite: TA<in Any> for TA<K> = Generic<K> and Generic<out T>.
func projectionConflicts(t types.Type, p *types.TypeParamSym, v types.Variance) bool {
	if t.K != types.Class || t.A == nil {
		return false
	}
	for i, a := range t.A.List {
		if a.V == types.Star {
			continue
		}
		if a.T.IsParam() && a.T.Param() == p {
			w := a.V
			if w == types.Inv && i < len(t.C.TypeParams) {
				w = t.C.TypeParams[i].Var
			}
			if w != types.Inv && w != v {
				return true
			}
			// In<out T>, which kotlinc reports, and then In3<in Int>
			// of typealias In3<T> = In<out T>: the class's own variance
			// conflicts too.
			if i < len(t.C.TypeParams) {
				if d := t.C.TypeParams[i].Var; d != types.Inv && d != v {
					return true
				}
			}
			continue
		}
		if projectionConflicts(a.T, p, v) {
			return true
		}
	}
	return false
}

// projectionRedundant reports whether the expansion t of a typealias
// passes its parameter p, given the projection v, to a class's type
// parameter declared with variance v: List<out String> for TL<out String>
// with typealias TL<T> = List<T>.
func projectionRedundant(t types.Type, p *types.TypeParamSym, v types.Variance) bool {
	if t.K != types.Class || t.A == nil {
		return false
	}
	for i, a := range t.A.List {
		if a.V == types.Star {
			continue
		}
		if a.T.IsParam() && a.T.Param() == p {
			if i < len(t.C.TypeParams) && t.C.TypeParams[i].Var == v && (a.V == types.Inv || a.V == v) {
				return true
			}
			continue
		}
		if projectionRedundant(a.T, p, v) {
			return true
		}
	}
	return false
}

// redundantProjection warns of a use-site projection that repeats the

// projection checks the projection of type argument a for type parameter
// p of class cls: in or out against the other variance conflicts, and the
// same one is redundant.
func (c *Checker) projection(a *syntax.TypeArg, p *types.TypeParamSym, cls *types.ClassSym) {
	switch {
	case a.Variance == types.Inv || a.Variance == types.Star:
	case p.Var != types.Inv && a.Variance != p.Var:
		c.errorf(a.P, "CONFLICTING_PROJECTION", "projection is conflicting with variance of the corresponding type parameter of %s", cls.DisplayName())
	case a.Variance == p.Var:
		c.redundantProjection(a.P)
	}
}

// declared variance of its type parameter, as kotlinc does.
func (c *Checker) redundantProjection(p syntax.Pos) {
	c.warnf(p, "REDUNDANT_PROJECTION", "projection is redundant: the corresponding type parameter has the same variance")
}

// aliasConstruct checks Alias(args), a call of the constructor of the
// class that a typealias expands to. The expansion is the call's expected
// type when it is known, which infers the class's type arguments that the
// alias fixes: Names() is an ArrayList<String> for typealias Names =
// ArrayList<String>. Type arguments of the call are the alias's.
func (c *Checker) aliasConstruct(x *syntax.Call, a *types.AliasSym, cls *types.ClassSym, p syntax.Pos, want types.Type, sink *system) types.Type {
	c.checkAliasVisible(a, p)
	if c.aliasCtors == nil {
		c.aliasCtors = map[*syntax.Call]*types.AliasSym{}
	}
	c.aliasCtors[x] = a
	if t, ok := c.localAliasCtor(x, a, cls, p, want, sink); ok {
		return t
	}
	if args, ok := c.aliasTypeArgs[x]; ok {
		// Checked again: the class's type arguments, as rewritten.
		x.TypeArgs = args
		return c.construct(x, cls, p, want, sink)
	}
	if c.inferAliasArgs[x] || len(x.TypeArgs) == 0 && len(a.TypeParams) > 0 && !bareAlias(a) && a.Type.K == types.Class && a.Type.C == cls {
		// Alias(x) infers the alias's type arguments, as Alias<_>(x),
		// and the class's are those the alias gives: Int for A of
		// TA { "s" } for typealias TA<K> = Foo<Int, K>, also when the
		// call is checked again.
		if c.inferAliasArgs == nil {
			c.inferAliasArgs = map[*syntax.Call]bool{}
		}
		if !c.inferAliasArgs[x] && slices.ContainsFunc(a.Type.A.List, func(a types.Arg) bool { return a.V != types.Inv }) {
			// DO(1) of typealias DO<T> = D<out T>, as with its type
			// arguments written.
			c.errorf(p, "CONSTRUCTOR_OR_SUPERTYPE_ON_TYPEALIAS_WITH_TYPE_PROJECTION_ERROR", "type alias with projections in its expansion can't be used as a constructor or a supertype: %s", a.Type)
			if c.capturedBoundFails(a.Type, cls) {
				// K2's substituted constructor, of the projections'
				// captured types, takes none of its type arguments.
				for _, tp := range a.TypeParams {
					c.errorf(p, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", tp.Name)
				}
				c.errorf(p, "INAPPLICABLE_CANDIDATE", "inapplicable candidate: the constructor of %s, whose type arguments aren't within their bounds", a.Type)
				c.args(x, nil)
				return types.InvalidType
			}
		}
		c.inferAliasArgs[x] = true
		x.TypeArgs = nil
		for range a.TypeParams {
			x.TypeArgs = append(x.TypeArgs, &syntax.TypeArg{P: p, Underscore: true})
		}
	}
	if hasUnderscore(x.TypeArgs) {
		if !c.aliasUnderscores(x, a, cls, p) {
			c.args(x, nil)
			return types.InvalidType
		}
		return c.construct(x, cls, p, want, sink)
	}
	if len(a.TypeParams) == 0 || len(x.TypeArgs) > 0 {
		ref := &syntax.TypeRef{P: p, Name: a.Name, Args: x.TypeArgs}
		savedRef, savedCall := c.ctorAliasRef, c.ctorAliasCall
		c.ctorAliasRef, c.ctorAliasCall = ref, x
		t := c.expandAlias(a, ref)
		c.ctorAliasRef, c.ctorAliasCall = savedRef, savedCall
		if t.K == types.Invalid {
			c.args(x, nil)
			return t
		}
		if innerOuter(t, cls).K != types.Invalid {
			if c.aliasInners == nil {
				c.aliasInners = map[*syntax.Call]types.Type{}
			}
			c.aliasInners[x] = t
		}
		if t.K == types.Class && t.C == cls && t.A != nil && slices.ContainsFunc(t.A.List, func(a types.Arg) bool { return a.V != types.Inv }) {
			// CIn() of typealias CIn = C<in Int>; CT<*>() of typealias
			// CT<T> = C<T> is a projected type argument of the call.
			c.errorf(p, aliasProjectionError(x.TypeArgs, "PROJECTION_ON_NON_CLASS_TYPE_ARGUMENT"), "type alias with projections in its expansion can't be used as a constructor or a supertype: %s", t)
			c.args(x, nil)
			return types.InvalidType
		}
		if len(x.TypeArgs) > 0 && t.K == types.Class && t.C == cls && !t.HasVars() {
			// The explicit type arguments are the class's, not just
			// the expected type: PR<Int, String>(1, "") is an error for
			// typealias PR<T1, T2> = Pair<T2, T1>.
			pos := x.TypeArgs[0].P
			own := len(cls.TypeParams) - cls.OuterParams
			out := make([]*syntax.TypeArg, min(own, t.A.Len()))
			for i := range out {
				at := t.A.Get(i).T
				out[i] = &syntax.TypeArg{P: pos, Type: &syntax.TypeRef{P: pos, Known: &at}}
			}
			if c.aliasTypeArgs == nil {
				c.aliasTypeArgs = map[*syntax.Call][]*syntax.TypeArg{}
			}
			c.aliasTypeArgs[x] = out
			x.TypeArgs = out
			return c.construct(x, cls, p, want, sink)
		}
		x.TypeArgs = nil
		want = t
		if !t.HasVars() {
			// Complete, as an argument too: atomic(Core<E>(capacity)).
			sink = nil
		}
	}
	return c.construct(x, cls, p, want, sink)
}

// hasUnderscore reports whether type arguments of a call include _, one
// the call infers.
func hasUnderscore(args []*syntax.TypeArg) bool {
	return slices.ContainsFunc(args, func(a *syntax.TypeArg) bool { return a.Underscore })
}

// aliasUnderscores rewrites the type arguments of Alias<A, _>(x), a call
// of the constructor of class cls that typealias a expands to, as the
// class's own: those the alias's _ are in are _ too, and the call infers
// them, as in Alias<_>("OK") for typealias Alias<T> = Box<T>. It reports
// false, after an error, if the arguments don't fit the alias.
func (c *Checker) aliasUnderscores(x *syntax.Call, a *types.AliasSym, cls *types.ClassSym, p syntax.Pos) bool {
	// Each _ is a placeholder, which the expansion shows the uses of.
	holes := map[*types.TypeParamSym]bool{}
	args := make([]*syntax.TypeArg, len(x.TypeArgs))
	for i, ta := range x.TypeArgs {
		args[i] = ta
		if ta.Underscore {
			// Named as the alias's type parameter where the call infers
			// them all, as K2 names the one it can't infer.
			h := &types.TypeParamSym{Name: "_", Owner: aliasHole}
			if c.inferAliasArgs[x] && i < len(a.TypeParams) {
				h.Name = a.TypeParams[i].Name
			}
			holes[h] = true
			t := types.ParamType(h)
			args[i] = &syntax.TypeArg{P: ta.P, Type: &syntax.TypeRef{P: ta.P, Known: &t}}
		}
	}
	// The placeholders have no bounds to check.
	saved := c.noBoundChecks
	c.noBoundChecks = true
	t := c.expandAlias(a, &syntax.TypeRef{P: p, Name: a.Name, Args: args})
	c.noBoundChecks = saved
	if t.K == types.Invalid {
		return false
	}
	if t.K != types.Class || t.C != cls {
		c.errorf(x.TypeArgs[0].P, "", "type arguments with _ are not supported for typealias %s", a.Name)
		return false
	}
	pos := x.TypeArgs[0].P
	own := len(cls.TypeParams) - cls.OuterParams // an inner class's outer ones aren't the call's
	out := make([]*syntax.TypeArg, min(own, t.A.Len()))
	for i := range out {
		arg := t.A.Get(i)
		if arg.V == types.Star || arg.T.Has(func(u types.Type) bool { return u.IsParam() && holes[u.Param()] }) {
			out[i] = &syntax.TypeArg{P: pos, Underscore: true}
			if arg.V == types.Inv && !(arg.T.IsParam() && holes[arg.T.Param()]) {
				dep := holeDep(arg.T, t, cls, holes)
				out[i].Type = &syntax.TypeRef{P: pos, Known: &dep} // see relateUnderscores
			}
			continue
		}
		at := arg.T
		out[i] = &syntax.TypeArg{P: pos, Type: &syntax.TypeRef{P: pos, Known: &at}}
	}
	x.TypeArgs = out
	return true
}

// checkAliasBounds checks the type arguments of the file's typealiases'
// right sides against their classes' bounds, once those are resolved:
// TC<T, Any> for class TC<T, C : Collection<T>>, as kotlinc's
// UPPER_BOUND_VIOLATED, and those of the typealiases they name, as
// UPPER_BOUND_VIOLATED_IN_TYPEALIAS_EXPANSION. An argument that mentions
// the typealias's own parameters, which have no bounds, isn't checked,
// as TC<T, C> isn't: its uses are.
func (c *Checker) checkAliasBounds() {
	savedParams, savedCls := c.tparams, c.lookupCls
	for _, d := range c.aliases {
		if d.Sym == nil || d.Sym.Local {
			continue // checked where it is declared (localAliasChecks)
		}
		c.tparams, c.lookupCls = d.Sym.TypeParams, d.Sym.Outer
		c.checkAliasBound(d)
	}
	c.tparams, c.lookupCls = savedParams, savedCls
	c.abbreviatedNothing()
}

// checkAliasBound is checkAliasBounds of typealias d, in the scope of its
// right side.
func (c *Checker) checkAliasBound(d *syntax.TypeAliasDecl) {
	a := d.Sym
	if r := d.Type; a != nil && a.Resolved && a.Type.D && r != nil && r.Name == "dynamic" && len(r.Args) == 0 && r.Outer == nil && r.Ret == nil {
		// typealias Dyn = dynamic, which is UNSUPPORTED too.
		c.errorf(r.P, "TYPEALIAS_SHOULD_EXPAND_TO_CLASS", "typealias should expand to a class, an interface or an object, not dynamic")
	}
	if a == nil || !a.Resolved || a.Type.K == types.Invalid || d.Type == nil {
		return
	}
	if d.Actual && !c.u.notMultiplatform {
		c.actualAlias(d)
	}
	if a.Type.K == types.Class && compilerRequiredAnnotations[a.Type.C.Name] {
		c.errorf(d.Type.P, "TYPEALIAS_EXPANDS_TO_COMPILER_REQUIRED_ANNOTATION_ERROR", "typealias to a compiler-required annotation '%s' is not allowed. Remove the typealias and use the annotation directly", strings.ReplaceAll(a.Type.C.Name, "/", "."))
	}
	own := func(t types.Type) bool {
		return t.Has(func(u types.Type) bool { return u.IsParam() && u.Param().Owner == a })
	}
	// A bound that mentions them is met if some arguments meet it:
	// List<String> is within List<T>, but Any isn't within
	// Collection<T>.
	stars := types.Subst{}
	for _, p := range a.TypeParams {
		stars[p] = types.Arg{V: types.Star}
	}
	if r := d.Type; a.Type.IsParam() && len(r.Args) == 0 && r.Ret == nil && r.Outer == nil && r.Known == nil && c.lookupTypeParam(r.Name) != nil {
		c.errorf(r.P, "TYPEALIAS_SHOULD_EXPAND_TO_CLASS", "typealias should expand to a class, an interface or an object, not a type parameter")
	}
	c.refBounds(a.Type, d.Type, own, stars)
}

// compilerRequiredAnnotations are the annotations kotlinc reads before it
// resolves types, which a typealias can't stand for
// (TYPEALIAS_EXPANDS_TO_COMPILER_REQUIRED_ANNOTATION_ERROR), by internal
// name: its requiredAnnotations for the JVM.
var compilerRequiredAnnotations = map[string]bool{
	"kotlin/Deprecated":            true,
	"kotlin/annotation/Target":     true,
	"kotlin/DeprecatedSinceKotlin": true,
	"kotlin/SinceKotlin":           true,
	"kotlin/WasExperimental":       true,
	"kotlin/EqualityBound":         true,
	"kotlin/IntroducedAt":          true,
	"java/lang/annotation/Target":  true,
	"java/lang/Deprecated":         true,
	"kotlin/jvm/JvmName":           true,
	"kotlin/jvm/JvmRecord":         true,
	"kotlin/jvm/JvmInline":         true,
}

// refBounds checks the type arguments of type t, written as ref, and of
// the types among them, against their bounds, but those skip reports,
// with erase applied to the bounds.
func (c *Checker) refBounds(t types.Type, ref *syntax.TypeRef, skip func(types.Type) bool, erase types.Subst) {
	if ref == nil || t.K != types.Class || t.A == nil || ref.Ret != nil || ref.Known != nil || ref.Outer != nil {
		return
	}
	if a := c.lookupAlias(ref.Name); a != nil {
		c.resolveAlias(a)
		if len(ref.Args) != len(a.TypeParams) || a.Type.K == types.Invalid {
			return
		}
		args, known := aliasArgs(a, t)
		c.expansionBounds(a, args, known, ref, skip, erase)
		for i, r := range ref.Args {
			if known[i] && r.Type != nil && args[i].V != types.Star {
				c.refBounds(args[i].T, r.Type, skip, erase)
			}
		}
		return
	}
	if len(ref.Args) != len(t.A.List) {
		return
	}
	c.argBounds(t, func(i int) syntax.Pos { return ref.Args[i].P }, skip, erase, nil, nil, nil)
	for i, r := range ref.Args {
		if a := t.A.Get(i); r.Type != nil && a.V != types.Star {
			c.refBounds(a.T, r.Type, skip, erase)
		}
	}
}

// aliasArgs returns the type arguments of a use of typealias a that
// expands to t, and which of them t shows: those of the parameters its
// right side uses.
func aliasArgs(a *types.AliasSym, t types.Type) ([]types.Arg, []bool) {
	args := make([]types.Arg, len(a.TypeParams))
	known := make([]bool, len(a.TypeParams))
	var match func(p, u types.Type)
	match = func(p, u types.Type) {
		if p.IsParam() && p.Param().Owner == a {
			if i := p.Param().Index; i < len(args) && !known[i] {
				if p.N {
					u = u.NonNull()
				}
				args[i], known[i] = types.Arg{T: u}, true
			}
			return
		}
		if p.K != types.Class || u.K != types.Class || p.A == nil || u.A == nil || p.C != u.C || p.A.Len() != u.A.Len() {
			return
		}
		for i, x := range p.A.List {
			if y := u.A.Get(i); x.V != types.Star && y.V != types.Star {
				match(x.T, y.T)
			}
		}
	}
	match(a.Type, t)
	return args, known
}

// expansionBounds checks the type arguments of the generic types of
// typealias a's right side, with the arguments args of its use ref that
// are known, against their bounds. An error in an argument that is one
// of a's parameters is reported on ref's argument for it, others on ref.
func (c *Checker) expansionBounds(a *types.AliasSym, args []types.Arg, known []bool, ref *syntax.TypeRef, skip func(types.Type) bool, erase types.Subst) {
	s := types.Subst{}
	// The bounds that mention the unknown arguments are erased as those
	// of the typealias's right side are (see checkAliasBounds).
	stars := types.Subst{}
	for p, x := range erase {
		stars[p] = x
	}
	for i, p := range a.TypeParams {
		if known[i] {
			s[p] = args[i]
		} else {
			stars[p] = types.Arg{V: types.Star}
		}
	}
	erase = stars
	unknown := func(t types.Type) bool {
		return skip != nil && skip(t) || t.Has(func(u types.Type) bool { return u.K == types.TypeVar || u.IsParam() && u.Param().Owner == a })
	}
	// As K2 names them, the violations in the class the typealias
	// expands to are in its expansion, not those in the type arguments
	// of that class: TK of OneList<Any> for typealias OneList<X> =
	// List<TK<X, X>> is UPPER_BOUND_VIOLATED.
	var walk func(t types.Type, top bool)
	walk = func(t types.Type, top bool) {
		if t.K != types.Class || t.A == nil {
			return
		}
		in := a
		if !top {
			in = nil
		}
		at := func(i int) syntax.Pos {
			if x := t.A.Get(i); x.V != types.Star && x.T.IsParam() && x.T.Param().Owner == a && x.T.Param().Index < len(ref.Args) {
				return ref.Args[x.T.Param().Index].P
			}
			return ref.P
		}
		var warn func(int) bool
		if ref == c.ctorAliasRef {
			// Of a constructor call, a violation that isn't of one of
			// the alias's arguments is only a warning, as in K2.
			warn = func(i int) bool { return at(i) == ref.P }
		}
		// An argument that the use doesn't write, which the right side
		// has, warns by Java annotations as kotlinc's
		// UPPER_BOUND_VIOLATED_IN_TYPEALIAS_EXPANSION_BASED_ON_JAVA_ANNOTATIONS.
		expanded := func(i int) bool { return at(i) == ref.P }
		c.argBounds(s.ApplyExact(t), at, unknown, erase, in, warn, expanded)
		for _, x := range t.A.List {
			if x.V != types.Star {
				walk(x.T, false)
			}
		}
	}
	walk(a.Type, true)
}

// argBounds checks the type arguments of class type t, but those skip
// reports, against the bounds of its class's type parameters, and
// reports an error at(i) for argument i out of them; erase, if set, is
// applied to the bounds, and alias, if set, is the typealias whose
// expansion t is part of. If warn reports so for argument i, it is
// kotlinc's UPPER_BOUND_VIOLATED_IN_TYPEALIAS_EXPANSION of the
// constructor call ctorAliasCall instead (a deprecation warning before
// Kotlin 2.5, ForbidUpperBoundsViolationOnTypeOperatorAndParameterBounds).
// An argument within its bounds is checked against what Java annotations
// kotlinc only warns by make them (warnBoundViolated): of a typealias's
// expansion, one that expanded reports the use doesn't write is kotlinc's
// UPPER_BOUND_VIOLATED_IN_TYPEALIAS_EXPANSION_BASED_ON_JAVA_ANNOTATIONS.
func (c *Checker) argBounds(t types.Type, at func(int) syntax.Pos, skip func(types.Type) bool, erase types.Subst, alias *types.AliasSym, warn func(int) bool, expanded func(int) bool) {
	ps := t.C.TypeParams
	if t.K != types.Class || t.A == nil || len(ps) != len(t.A.List) {
		return
	}
	s := classSubst(t)
	for i, a := range t.A.List {
		if a.V == types.Star || a.T.K == types.Invalid || skip != nil && skip(a.T) {
			continue
		}
		held := true
		for _, b := range ps[i].Bounds {
			if b = s.Apply(b); erase != nil {
				b = erase.Apply(b)
			}
			if !c.subtype(a.T, b) {
				if warn != nil && warn(i) {
					c.errorf(at(i), "UPPER_BOUND_VIOLATED_IN_TYPEALIAS_EXPANSION", "type argument is not within its bounds in the expansion of a typealias: type parameter '%s' must be subtype of '%s', but actual: '%s'", ps[i].Name, b, a.T)
					if c.aliasDeprecated == nil {
						c.aliasDeprecated = map[*syntax.Call]bool{}
					}
					c.aliasDeprecated[c.ctorAliasCall] = true
					break
				}
				if alias != nil {
					c.errorf(at(i), "UPPER_BOUND_VIOLATED_IN_TYPEALIAS_EXPANSION", "type argument is not within its bounds in the expansion of typealias %s: type parameter '%s' must be subtype of '%s', but actual: '%s'", alias.Name, ps[i].Name, b, a.T)
				} else {
					c.errorf(at(i), "UPPER_BOUND_VIOLATED", "type argument is not within its bounds: type parameter '%s' must be subtype of '%s', but actual: '%s'", ps[i].Name, b, a.T)
				}
				held = false
				break
			}
		}
		if held {
			c.warnBoundViolatedAs(at(i), ps[i], a.T, expanded != nil && expanded(i))
		}
	}
}

// abbreviatedNothing reports the file's functions and properties whose
// declared type is a typealias for Nothing, which kotlinc wants written
// as Nothing (ABBREVIATED_NOTHING_RETURN_TYPE and _PROPERTY_TYPE).
func (c *Checker) abbreviatedNothing() {
	saved := c.lookupCls
	var walk func(decls []syntax.Decl, cls *types.ClassSym)
	walk = func(decls []syntax.Decl, cls *types.ClassSym) {
		for _, d := range decls {
			c.lookupCls = cls
			switch d := d.(type) {
			case *syntax.FunDecl:
				if c.nothingAlias(d.Ret) {
					c.errorf(d.P, "ABBREVIATED_NOTHING_RETURN_TYPE", "'Nothing' return type needs to be specified explicitly")
				}
			case *syntax.PropDecl:
				if c.nothingAlias(d.Type) {
					c.errorf(d.P, "ABBREVIATED_NOTHING_PROPERTY_TYPE", "'Nothing' property type needs to be specified explicitly")
				}
			case *syntax.ClassDecl:
				walk(d.Members, d.Sym)
			}
		}
	}
	walk(c.file.Decls, nil)
	c.lookupCls = saved
}

// nothingAlias reports whether ref names a typealias for Nothing.
func (c *Checker) nothingAlias(ref *syntax.TypeRef) bool {
	if ref == nil || ref.Name == "" || ref.Nullable || ref.Ret != nil || ref.Known != nil || len(ref.Args) > 0 {
		return false
	}
	a := c.lookupAlias(ref.Name)
	if a == nil {
		return false
	}
	c.resolveAlias(a)
	return a.Type.K == types.Nothing && !a.Type.N
}

// inferredAliasBounds reports constructor call x through a typealias
// whose type arguments it infers, Test(1, 2) of typealias Test<A, B> =
// Hr<A, B, Foo<A>, Bar<B>>, if a class in its type's type arguments,
// Bar<Int> for class Bar<B : CharSequence>, has an argument out of its
// bounds: K2's UPPER_BOUND_VIOLATED, a deprecation warning before Kotlin
// 2.5 (DontIgnoreUpperBoundViolatedOnImplicitArguments). The type's own
// arguments are the call's, which inference keeps within its class's
// bounds.
func (c *Checker) inferredAliasBounds(x *syntax.Call) {
	if !c.inferAliasArgs[x] {
		return
	}
	t := x.Type()
	if t.K != types.Class || t.A == nil || t.HasVars() {
		return
	}
	var walk func(t types.Type) bool
	walk = func(t types.Type) bool {
		if t.K != types.Class || t.A == nil || len(t.C.TypeParams) != len(t.A.List) {
			return false
		}
		s := classSubst(t)
		for i, a := range t.A.List {
			if a.V == types.Star || a.T.K == types.Invalid || a.T.IsParam() {
				continue
			}
			for _, b := range t.C.TypeParams[i].Bounds {
				if b = s.Apply(b); b.K != types.Invalid && !b.HasVars() && !c.subtype(a.T, b) {
					c.errorf(calleePos(x), "UPPER_BOUND_VIOLATED", "type argument is not within its bounds: type parameter '%s' must be subtype of '%s', but actual: '%s'", t.C.TypeParams[i].Name, b, a.T)
					return true
				}
			}
		}
		for _, a := range t.A.List {
			if a.V != types.Star && walk(a.T) {
				return true
			}
		}
		return false
	}
	for _, a := range t.A.List {
		if a.V != types.Star && walk(a.T) {
			return
		}
	}
}

// aliasCaptures reports the nested typealias whose right side is being
// resolved, if any, as capturing the outer classes' type parameters
// params, as kotlinc's TYPEALIAS_EXPANSION_CAPTURES_OUTER_TYPE_PARAMETERS:
// typealias TA = Inner, of an inner class of a generic class, is
// C<T>.Inner, with no T in scope. It reports whether there is one.
func (c *Checker) aliasCaptures(params string) bool {
	a := c.nestedAlias
	if a == nil || c.lookupCls != a.Outer {
		return false
	}
	if a.Captures == "" {
		a.Captures = params
		c.errorf(a.Decl.(*syntax.TypeAliasDecl).Type.P, "TYPEALIAS_EXPANSION_CAPTURES_OUTER_TYPE_PARAMETERS", "type alias expansion captures outer type parameters: %s", params)
	}
	return true
}

// aliasArgsMsg is the message of the error of a reference to typealias a
// with another number of type arguments than it has.
func aliasArgsMsg(a *types.AliasSym) string {
	if len(a.TypeParams) == 0 {
		return "no type arguments expected for typealias " + a.Name
	}
	return fmt.Sprintf("%s expected for typealias %s%s", countArgs(len(a.TypeParams)), a.Name, types.TypeParamsString(a.TypeParams))
}

// capturedBoundFails reports whether t, a typealias's expansion to class
// cls with projected type arguments, has a type argument out of a bound
// that is another of cls's type parameters, whose argument is projected,
// as K2 checks the bounds of the captured types of the constructor it
// substitutes: Bound<out List<T>, in T> of a class Bound<X, Y : X>, whose
// Y can't be a subtype of the capture of out List<T>, nor of in List<T>
// (typealias/typeAliasConstructorCrazyProjections.kt). An argument that
// is one of the typealias's type parameters is a variable K2 constrains.
func (c *Checker) capturedBoundFails(t types.Type, cls *types.ClassSym) bool {
	if t.K != types.Class || t.C != cls || t.A == nil {
		return false
	}
	for i, tp := range cls.TypeParams {
		if i >= t.A.Len() {
			break
		}
		for _, b := range tp.Bounds {
			if b.K != types.TypeParam || b.Param().Owner != any(cls) {
				continue
			}
			j := slices.Index(cls.TypeParams, b.Param())
			if j < 0 || j >= t.A.Len() {
				continue
			}
			aj, ai := t.A.Get(j), t.A.Get(i)
			if aj.V == types.Inv {
				continue
			}
			upper := ai.T
			if ai.V == types.In || ai.V == types.Star {
				upper = types.AnyType.Nullable()
			}
			if upper.IsParam() || upper.K == types.Invalid {
				continue
			}
			switch aj.V {
			case types.Out, types.Star:
				// Only Nothing is a subtype of the capture of out X.
				if upper.K != types.Nothing {
					return true
				}
			case types.In:
				if !c.subtype(upper, aj.T) {
					return true
				}
			}
		}
	}
	return false
}

// aliasProjectionError names the error of a constructor call or a
// supertype through a typealias whose expansion has projected type
// arguments, as K2 does: other, the projection's own, where the written
// type arguments project (CT<*>() for typealias CT<T> = C<T>), else
// CONSTRUCTOR_OR_SUPERTYPE_ON_TYPEALIAS_WITH_TYPE_PROJECTION_ERROR (CIn()
// for typealias CIn = C<in Int>).
func aliasProjectionError(written []*syntax.TypeArg, other string) string {
	if slices.ContainsFunc(written, func(a *syntax.TypeArg) bool { return a.Variance != types.Inv }) {
		return other
	}
	return "CONSTRUCTOR_OR_SUPERTYPE_ON_TYPEALIAS_WITH_TYPE_PROJECTION_ERROR"
}
