package check

import (
	"github.com/barteo/kotlin-compiler-go/internal/kmeta"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The typealiases of inferred types. kotlinc keeps the typealias a type
// is written as as an attribute of the type, its abbreviation, which
// inference carries along: val r = f(), for an f returning an Id, is of
// type String abbreviated Id, and metadata keeps it. kc's types don't
// carry abbreviations, which the checker would have to ignore wherever it
// compares types; once the program is checked, abbrevPass works out
// those of the declarations whose types are inferred from the
// expressions they are inferred from, as kotlinc's inference would carry
// them, and records them on the declarations (types.Abbrev), for
// metadata.
//
// Where kotlinc's inference has more than one type to choose from, the
// branches of an if, or the arguments of listOf(a, b), its common
// supertype of equal types is the first, with the first's abbreviation;
// that of an if or a when with a branch of type Nothing has none.

// inferredAbbrevs records the abbreviations of the inferred types of the
// declarations of the checkers' files.
func inferredAbbrevs(checkers []*Checker) {
	p := &abbrevPass{
		ctors:    map[*syntax.Call]*types.AliasSym{},
		libCtors: map[*syntax.Call]*Checker{},
		memo:     map[any]*types.Abbrev{},
		params:   map[*types.VarSym]*types.Abbrev{},
	}
	if len(checkers) == 0 {
		return
	}
	p.c = checkers[0]
	for _, c := range checkers {
		for x, a := range c.aliasCtors {
			p.ctors[x] = a
		}
		for x := range c.libAliasCtors {
			p.libCtors[x] = c
		}
	}
	for _, c := range checkers {
		for _, d := range c.file.Decls {
			p.decl(d)
		}
	}
}

type abbrevPass struct {
	// ctors are the calls of typealiases' constructors, with their
	// aliases, and libCtors those through a library's alias, with the
	// checker of their file, which finds the alias.
	ctors    map[*syntax.Call]*types.AliasSym
	libCtors map[*syntax.Call]*Checker
	// memo holds the abbreviations worked out, by declaration, nil while
	// one is worked out (a cycle has none).
	memo map[any]*types.Abbrev
	// params are the abbreviations of the types of lambdas' parameters
	// that calls infer, it of f().let { it }.
	params map[*types.VarSym]*types.Abbrev
	// c is a checker of the program, which finds supertypes.
	c *Checker
}

// decl records the abbreviations of the inferred types of declaration d
// and of those in it.
func (p *abbrevPass) decl(d syntax.Decl) {
	switch d := d.(type) {
	case *syntax.PropDecl:
		if d.Sym != nil && d.Type == nil && d.Sym.Abbrev == nil {
			d.Sym.Abbrev = p.prop(d)
		}
		p.locals(d.Init)
		if d.Getter != nil {
			p.decl(d.Getter)
		}
		if d.Setter != nil {
			p.decl(d.Setter)
		}
	case *syntax.FunDecl:
		if d.Sym != nil && d.Ret == nil && d.ExprBody != nil && d.Sym.RetAbbrev == nil {
			d.Sym.RetAbbrev = p.fun(d)
		}
		for _, q := range d.Params {
			p.locals(q.Default)
		}
		if d.Body != nil {
			p.locals(d.Body)
		}
		p.locals(d.ExprBody)
	case *syntax.ClassDecl:
		p.class(d)
	}
}

func (p *abbrevPass) class(d *syntax.ClassDecl) {
	for _, m := range d.Members {
		p.decl(m)
	}
	syntax.InspectClass(d, func(n any) bool {
		p.local(n)
		return true
	})
}

// locals records those of the members of the local classes and object
// expressions in code n.
func (p *abbrevPass) locals(n any) {
	switch n := n.(type) {
	case nil:
		return
	case syntax.Expr:
		if n == nil {
			return
		}
	}
	syntax.Inspect(n, func(n any) bool {
		p.local(n)
		return true
	})
}

func (p *abbrevPass) local(n any) {
	switch n := n.(type) {
	case *syntax.LocalClass:
		if n.Decl != nil {
			p.class(n.Decl)
		}
	case *syntax.ObjectExpr:
		if n.Decl != nil {
			p.class(n.Decl)
		}
	}
}

// prop returns the abbreviation of the inferred type of property d.
func (p *abbrevPass) prop(d *syntax.PropDecl) *types.Abbrev {
	if a, ok := p.memo[d]; ok {
		return a
	}
	p.memo[d] = nil
	var a *types.Abbrev
	switch {
	case d.Sym == nil:
	case d.Init != nil:
		a = p.fit(p.expr(d.Init), d.Init.Type(), d.Sym.Type)
	case d.Getter != nil && d.Getter.ExprBody != nil:
		a = p.fit(p.expr(d.Getter.ExprBody), d.Getter.ExprBody.Type(), d.Sym.Type)
	}
	p.memo[d] = a
	return a
}

// fun returns the abbreviation of the inferred result type of function
// d, which has an expression body.
func (p *abbrevPass) fun(d *syntax.FunDecl) *types.Abbrev {
	if a, ok := p.memo[d]; ok {
		return a
	}
	p.memo[d] = nil
	var a *types.Abbrev
	if d.Sym != nil && d.ExprBody != nil {
		a = p.fit(p.expr(d.ExprBody), d.ExprBody.Type(), d.Sym.Ret)
	}
	p.memo[d] = a
	return a
}

// fit returns a, the abbreviation of a type from, for type to: from as
// smart casts, !! or ?: make it not null, or a use as nullable.
func (p *abbrevPass) fit(a *types.Abbrev, from, to types.Type) *types.Abbrev {
	switch {
	case a.Empty():
		return nil
	case from == to:
		return a
	case from.NonNull() == to.NonNull():
		return a.WithNullability(from.N, to.N)
	}
	return nil
}

// varAbbrev returns the abbreviation of the type of variable v.
func (p *abbrevPass) varAbbrev(v *types.VarSym) *types.Abbrev {
	if a, ok := p.params[v]; ok {
		return a
	}
	if v.Abbrev != nil {
		return v.Abbrev
	}
	switch d := v.Decl.(type) {
	case *syntax.PropDecl:
		if d.Type != nil {
			return p.ref(d.Type)
		}
		if d.Sym == v {
			return p.prop(d)
		}
	case *syntax.VarStmt:
		if d.Type != nil {
			return p.ref(d.Type)
		}
		if d.Init == nil || d.Sym != v || d.Delegate != nil {
			return nil
		}
		if a, ok := p.memo[d]; ok {
			return a
		}
		p.memo[d] = nil
		a := p.fit(p.expr(d.Init), d.Init.Type(), v.Type)
		p.memo[d] = a
		return a
	case *syntax.Param:
		if !d.Vararg {
			return p.ref(d.Type)
		}
	case *syntax.CtorParam:
		if !d.Param.Vararg {
			return p.ref(d.Param.Type)
		}
	case *syntax.LambdaParam:
		if d.Names == nil {
			return p.ref(d.Type)
		}
	}
	return nil
}

// funRet returns the abbreviation of the result type of function f, as
// declared: in terms of its type parameters.
func (p *abbrevPass) funRet(f *types.FunSym) *types.Abbrev {
	if f.RetAbbrev != nil {
		return f.RetAbbrev
	}
	if d, ok := f.Decl.(*syntax.FunDecl); ok && d.Sym == f {
		if d.Ret != nil {
			return p.ref(d.Ret)
		}
		return p.fun(d)
	}
	return nil
}

// ref returns the abbreviations type ref is written with, as metadata's
// decorate (codegen) finds them.
func (p *abbrevPass) ref(ref *syntax.TypeRef) *types.Abbrev {
	return p.refIn(ref, nil)
}

// abbrevScope is the scope of the right side of a typealias: the
// abbreviations of its type parameters' arguments, and their types.
type abbrevScope struct {
	args  map[string]*types.Abbrev
	subst types.Subst
}

func (env *abbrevScope) apply(t types.Type) types.Type {
	if env == nil || len(env.subst) == 0 {
		return t
	}
	return env.subst.ApplyExact(t)
}

func (p *abbrevPass) refIn(ref *syntax.TypeRef, env *abbrevScope) *types.Abbrev {
	if ref == nil {
		return nil
	}
	if env != nil && ref.Args == nil && ref.Ret == nil && ref.Outer == nil && ref.And == nil && ref.Alias == nil {
		if a, ok := env.args[ref.Name]; ok {
			return a
		}
	}
	out := &types.Abbrev{}
	if use := ref.Alias; use != nil {
		out.Alias, out.AliasNullable = use.Sym, ref.Nullable
		for i, a := range use.Args {
			if a.V != types.Star {
				a.T = env.apply(a.T)
			}
			out.AliasArgs = append(out.AliasArgs, a)
			var aa *types.Abbrev
			if a.V != types.Star && i < len(ref.Args) {
				aa = p.refIn(ref.Args[i].Type, env)
			}
			out.AliasArgAbbrevs = append(out.AliasArgAbbrevs, aa)
		}
		if d, ok := use.Sym.Decl.(*syntax.TypeAliasDecl); ok && d.Type != nil && len(d.TypeParams) == len(use.Args) {
			inner := &abbrevScope{args: map[string]*types.Abbrev{}, subst: types.Subst{}}
			for i, tp := range d.TypeParams {
				if i < len(ref.Args) && ref.Args[i].Type != nil {
					inner.args[tp.Name] = out.AliasArgAbbrevs[i]
				}
				if tp.Sym != nil {
					inner.subst[tp.Sym] = out.AliasArgs[i]
				}
			}
			if exp := p.refIn(d.Type, inner); exp != nil {
				out.Args = exp.Args
			}
		} else if use.Sym.Decl == nil && use.Sym.TypeParams == nil {
			// A library's alias of a class with the class's own type
			// parameters, ArrayList<E>: the arguments are the class's.
			for _, a := range ref.Args {
				out.Args = append(out.Args, p.refIn(a.Type, env))
			}
		}
		return out.OrNil()
	}
	switch {
	case ref.Ret != nil:
		for _, r := range ref.Contexts {
			out.Args = append(out.Args, p.refIn(r, env))
		}
		if ref.Recv != nil {
			out.Args = append(out.Args, p.refIn(ref.Recv, env))
		}
		for _, r := range ref.Params {
			out.Args = append(out.Args, p.refIn(r, env))
		}
		out.Args = append(out.Args, p.refIn(ref.Ret, env))
	case ref.And != nil || ref.Union != nil || ref.Outer != nil:
	default:
		for _, a := range ref.Args {
			out.Args = append(out.Args, p.refIn(a.Type, env))
		}
	}
	return out.OrNil()
}

// expr returns the abbreviation of the type of expression e.
func (p *abbrevPass) expr(e syntax.Expr) *types.Abbrev {
	switch e := e.(type) {
	case nil:
		return nil
	case *syntax.Ident:
		switch {
		case e == nil:
		case e.Call != nil:
			return p.expr(e.Call)
		case e.Member != nil:
			return p.expr(e.Member)
		case e.Sym != nil && e.Getter == nil:
			return p.fit(p.varAbbrev(e.Sym), e.Sym.Type, e.Type())
		}
	case *syntax.Member:
		return p.member(e)
	case *syntax.Call:
		if e == nil {
			return nil
		}
		return p.call(e)
	case *syntax.Index:
		if e.Call != nil && e.Call.Sym != nil && e.Call.Sym.Name == "get" {
			return p.callOf(e.Call, e.X, e.Args, e.Type())
		}
	case *syntax.Lambda:
		if e == nil {
			return nil
		}
		return p.lambda(e)
	case *syntax.This:
		if e.Recv != nil {
			return p.fit(p.varAbbrev(e.Recv), e.Recv.Type, e.Type())
		}
	case *syntax.NotNull:
		return p.fit(p.expr(e.X), e.X.Type(), e.Type())
	case *syntax.As:
		if e.Ref != nil {
			return p.ref(e.Ref).WithNullability(e.Ref.Nullable, e.Type().N)
		}
	case *syntax.Binary:
		if e.Op == syntax.ELVIS && e.Call == nil {
			return p.fit(p.expr(e.X), e.X.Type(), e.Type())
		}
	case *syntax.If:
		if e.Else == nil {
			return nil
		}
		return p.branches(e.Type(), e.Then, e.Else)
	case *syntax.When:
		if v := e.SubjSym; v != nil && e.Subject != nil {
			if _, ok := p.params[v]; !ok {
				if e.SubjType != nil {
					p.params[v] = p.ref(e.SubjType)
				} else {
					p.params[v] = p.fit(p.expr(e.Subject), e.Subject.Type(), v.Type)
				}
			}
		}
		bs := make([]*syntax.Block, len(e.Branches))
		for i, b := range e.Branches {
			bs[i] = b.Body
		}
		return p.branches(e.Type(), bs...)
	case *syntax.Try:
		if e.Finally != nil && len(e.Catches) == 0 {
			return p.branches(e.Type(), e.Body)
		}
		bs := []*syntax.Block{e.Body}
		for _, c := range e.Catches {
			bs = append(bs, c.Body)
		}
		return p.branches(e.Type(), bs...)
	}
	return nil
}

// branches returns the abbreviation of the type t of an if, a when or
// a try with branches bs: the first's, as kotlinc's common supertype of
// the branches' types has it, unless one of them is of type Nothing.
func (p *abbrevPass) branches(t types.Type, bs ...*syntax.Block) *types.Abbrev {
	if len(bs) == 0 {
		return nil
	}
	for _, b := range bs {
		if b == nil || b.T.K == types.Nothing {
			return nil
		}
	}
	x := blockValue(bs[0])
	if x == nil || x.Type() != t {
		return nil
	}
	return p.expr(x)
}

// blockValue returns the expression block b ends with, its value.
func blockValue(b *syntax.Block) syntax.Expr {
	if b == nil || len(b.Stmts) == 0 {
		return nil
	}
	if s, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok {
		return s.X
	}
	return nil
}

// member returns that of the type of x.f, a property.
func (p *abbrevPass) member(e *syntax.Member) *types.Abbrev {
	if e.Call != nil {
		return p.expr(e.Call)
	}
	t := e.Type()
	if e.Safe {
		if e.SafeT.K == types.Invalid {
			return nil
		}
		t = e.SafeT
	}
	var a *types.Abbrev
	switch {
	case e.Prop != nil:
		f := &types.FunSym{Ret: e.Prop.Type, RetAbbrev: p.varAbbrev(e.Prop), Owner: e.Prop.Owner}
		if a = p.result(f, e.X, nil, nil, nil, t); a == nil {
			return nil
		}
	case e.Getter != nil && e.Field == nil:
		a = p.result(e.Getter, e.X, nil, nil, nil, t)
	default:
		return nil
	}
	return p.fit(a, t, e.Type())
}

// call returns that of the type of call x.
func (p *abbrevPass) call(x *syntax.Call) *types.Abbrev {
	if x.Stmts != nil || x.Safe {
		return nil
	}
	if a := p.ctors[x]; a != nil {
		return p.aliasCtor(x, a)
	}
	if c := p.libCtors[x]; c != nil && x.Ctor != nil {
		name := ""
		switch f := x.Fun.(type) {
		case *syntax.Ident:
			name = f.Name
		case *syntax.Member:
			name = c.qualifiedName(f)
		}
		if name != "" {
			if a := c.forwardedBy(name, x.Ctor); a != nil {
				return p.aliasCtor(x, a)
			}
		}
		return nil
	}
	if x.Invoke {
		if x.Recv {
			return nil
		}
		ft := x.Fun.Type()
		if ft.K != types.Class || ft.C == nil || !ft.C.Func || ft.A.Len() == 0 {
			return nil
		}
		n := ft.A.Len() - 1
		return p.fit(p.expr(x.Fun).Arg(n), ft.A.Get(n).T, x.Type())
	}
	var recv syntax.Expr
	if m, ok := x.Fun.(*syntax.Member); ok && m.Static == nil && m.Object == nil {
		if m.Safe {
			return nil
		}
		recv = m.X
	}
	return p.callOf(x, recv, x.Args, x.Type())
}

// callOf returns that of the type t of call x, on receiver recv (nil if
// implicit), with arguments args.
func (p *abbrevPass) callOf(x *syntax.Call, recv syntax.Expr, args []syntax.Expr, t types.Type) *types.Abbrev {
	f := x.Sym
	if f == nil || x.SAM {
		return nil
	}
	if x.Ctor != nil {
		// A class's constructor: its result is the class's type.
		cls := x.Ctor
		f = &types.FunSym{TypeParams: cls.TypeParams, Params: f.Params, Ret: cls.This(), Owner: cls}
		if len(x.TypeArgs) == len(cls.TypeParams) {
			return p.result(f, nil, x.TypeArgs, nil, nil, t)
		}
		return p.result(f, nil, nil, args, x.ArgMap, t)
	}
	return p.result(f, recv, x.TypeArgs, args, x.ArgMap, t)
}

// result returns the abbreviation of type t, the result of a call of f,
// on receiver recv (nil if implicit), with type arguments targs (nil if
// inferred) and arguments args, passed to the parameters argMap gives
// (see syntax.Call.ArgMap).
func (p *abbrevPass) result(f *types.FunSym, recv syntax.Expr, targs []*syntax.TypeArg, args []syntax.Expr, argMap []int, t types.Type) *types.Abbrev {
	ret := p.funRet(f)
	if ret.Empty() && !hasParams(f.Ret) {
		return nil
	}
	env := map[*types.TypeParamSym]*types.Abbrev{}
	if len(targs) == len(f.TypeParams) {
		for i, a := range targs {
			if a.Type != nil && !a.Underscore {
				env[f.TypeParams[i]] = p.ref(a.Type)
			}
		}
	}
	if recv != nil {
		ra, rt := p.expr(recv), recv.Type()
		switch {
		case f.Ext:
			p.bind(f.Recv, ra, rt, env)
		case f.Owner != nil:
			p.bind(f.Owner.This(), ra, rt, env)
		}
	}
	var lambdas []int
	for i, arg := range args {
		k := i
		if i < len(argMap) {
			k = argMap[i]
		}
		if k < 0 || k >= len(f.Params) {
			continue
		}
		switch arg := arg.(type) {
		case *syntax.Lambda:
			if arg.Ref == nil {
				lambdas = append(lambdas, i)
				continue
			}
		case *syntax.Spread:
			continue
		}
		pt := f.Params[k].Type
		if f.Params[k].Vararg {
			pt = types.VarargElem(pt)
		}
		p.bind(pt, p.expr(arg), arg.Type(), env)
	}
	for _, i := range lambdas {
		k := i
		if i < len(argMap) {
			k = argMap[i]
		}
		lam := args[i].(*syntax.Lambda)
		pt := f.Params[k].Type
		if pt.K != types.Class || pt.C == nil || !pt.C.Func || pt.A.Len() == 0 {
			continue
		}
		// The lambda's parameters are of the types the arguments before
		// it infer.
		params := lambdaParams(lam)
		n := pt.A.Len() - 1
		if len(params) == n {
			for j, v := range params {
				if v == nil {
					continue
				}
				if q := pt.A.Get(j); q.V != types.Star && q.T.IsParam() {
					if a, ok := env[q.T.Param()]; ok && !a.Empty() {
						p.params[v] = a.WithNullability(false, q.T.N)
					}
				}
			}
		}
		if r := pt.A.Get(n); r.V != types.Star {
			if x := lambdaValue(lam); x != nil {
				p.bind(r.T, p.expr(x), x.Type(), env)
			}
		}
	}
	return p.inst(f.Ret, ret, t, env)
}

// lambdaParams returns the variables of lam's parameters, in the order
// of its function type's: contexts, receiver, the others; nil where one
// isn't a variable.
func lambdaParams(lam *syntax.Lambda) []*types.VarSym {
	vs := append([]*types.VarSym(nil), lam.Ctx...)
	if lam.Recv != nil {
		vs = append(vs, lam.Recv)
	}
	if lam.It != nil {
		return append(vs, lam.It)
	}
	for _, q := range lam.Params {
		if q.Names != nil {
			vs = append(vs, nil)
		} else {
			vs = append(vs, q.Sym)
		}
	}
	return vs
}

// lambdaValue returns the expression lam's body ends with, its value.
func lambdaValue(lam *syntax.Lambda) syntax.Expr {
	if lam.Anon && !lam.AnonExpr {
		return nil
	}
	return blockValue(lam.Body)
}

// lambda returns that of the function type of lam.
func (p *abbrevPass) lambda(lam *syntax.Lambda) *types.Abbrev {
	t := lam.Type()
	if lam.Ref != nil || t.K != types.Class || t.C == nil || !t.C.Func || t.A.Len() == 0 {
		return nil
	}
	n := t.A.Len() - 1
	out := &types.Abbrev{}
	for _, v := range lam.Ctx {
		out.Args = append(out.Args, p.varAbbrev(v))
	}
	switch {
	case lam.Anon && lam.AnonRecv != nil:
		out.Args = append(out.Args, p.ref(lam.AnonRecv))
	case lam.Recv != nil:
		out.Args = append(out.Args, nil)
	}
	if lam.It != nil {
		out.Args = append(out.Args, p.varAbbrev(lam.It))
	} else {
		for _, q := range lam.Params {
			if q.Names != nil || q.Sym == nil {
				out.Args = append(out.Args, nil)
			} else {
				out.Args = append(out.Args, p.varAbbrev(q.Sym))
			}
		}
	}
	if len(out.Args) != n {
		return nil
	}
	var ret *types.Abbrev
	switch {
	case lam.Anon && lam.AnonRet != nil:
		ret = p.ref(lam.AnonRet)
	default:
		if x := lambdaValue(lam); x != nil {
			ret = p.fit(p.expr(x), x.Type(), t.A.Get(n).T)
		}
	}
	out.Args = append(out.Args, ret)
	return out.OrNil()
}

// aliasCtor returns that of the type of x, a call of the constructor of
// the class typealias a expands to.
func (p *abbrevPass) aliasCtor(x *syntax.Call, a *types.AliasSym) *types.Abbrev {
	t := x.Type()
	if t.K == types.Invalid || a.Type.K == types.Invalid {
		return nil
	}
	out := &types.Abbrev{Alias: a}
	if a.Decl == nil && len(a.TypeParams) == 0 && t.K == types.Class && t.A.Len() > 0 {
		// A library's alias of a class with the class's own type
		// parameters, ArrayList<E>: its arguments are the class's.
		out.AliasArgs = t.A.List
		if len(x.TypeArgs) == t.A.Len() {
			for _, ta := range x.TypeArgs {
				aa := p.ref(ta.Type)
				out.AliasArgAbbrevs = append(out.AliasArgAbbrevs, aa)
				out.Args = append(out.Args, aa)
			}
		}
	} else if len(a.TypeParams) > 0 {
		s := types.Subst{}
		match(a.Type, t, s)
		for _, tp := range a.TypeParams {
			arg, ok := s[tp]
			if !ok {
				return nil
			}
			out.AliasArgs = append(out.AliasArgs, arg)
		}
	}
	return out
}

// hasParams reports whether type t has type parameters' types in it.
func hasParams(t types.Type) bool {
	if t.IsParam() {
		return true
	}
	if t.K == types.Class && t.A != nil {
		for _, a := range t.A.List {
			if a.V != types.Star && hasParams(a.T) {
				return true
			}
		}
	}
	return false
}

// match adds to s the types that type t, which has type parameters in
// it, is of them in type u.
func match(t, u types.Type, s types.Subst) {
	switch {
	case t.IsParam():
		if _, ok := s[t.Param()]; !ok {
			if t.N {
				u = u.NonNull()
			}
			s[t.Param()] = types.Arg{T: u}
		}
	case t.K == types.Class && u.K == types.Class && t.C == u.C && t.A.Len() == u.A.Len():
		for i := range t.A.Len() {
			if a, b := t.A.Get(i), u.A.Get(i); a.V != types.Star && b.V != types.Star {
				match(a.T, b.T, s)
			}
		}
	}
}

// bind adds to env the abbreviations of type t's type parameters, found
// in a, that of type u, which is t with them as types. The first one
// found of a parameter is its type's, if one is, or none.
func (p *abbrevPass) bind(t types.Type, a *types.Abbrev, u types.Type, env map[*types.TypeParamSym]*types.Abbrev) {
	switch {
	case t.IsParam():
		if _, ok := env[t.Param()]; !ok {
			n := u.N && !t.N
			env[t.Param()] = a.WithNullability(u.N, n).OrNil()
		}
	case t.K == types.Class && u.K == types.Class && t.C == u.C && t.A.Len() == u.A.Len():
		for i := range t.A.Len() {
			if x, y := t.A.Get(i), u.A.Get(i); x.V != types.Star && y.V != types.Star {
				p.bind(x.T, a.Arg(i), y.T, env)
			}
		}
	case t.K == types.Class && u.K == types.Class && t.C != u.C && t.A != nil && u.A.Len() == len(u.C.TypeParams):
		// u as t's class, MutableList<Id> as List<Id>: the abbreviations
		// of u's arguments, as its class's supertype's.
		sup, ok := p.c.asSuper(u.C.This(), t.C)
		if !ok {
			return
		}
		s, own := types.Subst{}, map[*types.TypeParamSym]*types.Abbrev{}
		for i, tp := range u.C.TypeParams {
			s[tp] = u.A.Get(i)
		}
		p.bind(u.C.This(), a, u, own)
		p.bind(t, p.instIn(sup, nil, s, own), s.ApplyExact(sup), env)
	}
}

// inst returns the abbreviation of type u, that a result type t with
// abbreviation a is with the call's type arguments, whose abbreviations
// env has.
func (p *abbrevPass) inst(t types.Type, a *types.Abbrev, u types.Type, env map[*types.TypeParamSym]*types.Abbrev) *types.Abbrev {
	s := types.Subst{}
	match(t, u, s)
	out := p.instIn(t, a, s, env)
	if out.Empty() {
		return nil
	}
	return p.fit(out, s.ApplyExact(t), u)
}

func (p *abbrevPass) instIn(t types.Type, a *types.Abbrev, s types.Subst, env map[*types.TypeParamSym]*types.Abbrev) *types.Abbrev {
	if t.IsParam() {
		arg, ok := s[t.Param()]
		if !ok {
			return nil
		}
		return env[t.Param()].WithNullability(arg.T.N, arg.T.N || t.N)
	}
	out := &types.Abbrev{}
	if a.Aliased() {
		out.Alias, out.Lib, out.AliasNullable = a.Alias, a.Lib, a.AliasNullable
		for i, x := range a.AliasArgs {
			var xa *types.Abbrev
			if x.V != types.Star {
				if unbound(x.T, s) {
					// A type parameter the result type doesn't have.
					out.Alias, out.Lib = nil, ""
					break
				}
				if i < len(a.AliasArgAbbrevs) {
					xa = a.AliasArgAbbrevs[i]
				}
				xa = p.instIn(x.T, xa, s, env)
				x.T = s.ApplyExact(x.T)
			}
			out.AliasArgs = append(out.AliasArgs, x)
			out.AliasArgAbbrevs = append(out.AliasArgAbbrevs, xa)
		}
		if !out.Aliased() {
			out.AliasArgs, out.AliasArgAbbrevs = nil, nil
		}
	}
	if t.K == types.Class && t.A != nil {
		for i, x := range t.A.List {
			var xa *types.Abbrev
			if x.V != types.Star {
				xa = p.instIn(x.T, a.Arg(i), s, env)
			}
			out.Args = append(out.Args, xa)
		}
	}
	return out.OrNil()
}

// unbound reports whether type t has a type parameter's type in it that
// s, the substitution of those of a result type, doesn't have, where t
// is a type argument of the result type's abbreviation.
func unbound(t types.Type, s types.Subst) bool {
	if t.IsParam() {
		_, ok := s[t.Param()]
		return !ok
	}
	if t.K == types.Class && t.A != nil {
		for _, a := range t.A.List {
			if a.V != types.Star && unbound(a.T, s) {
				return true
			}
		}
	}
	return false
}

// kabbrev returns what library type kt keeps of the typealiases it is
// written as, read from its metadata, in scope.
func (t *classTable) kabbrev(kt *kmeta.Type, scope tscope) *types.Abbrev {
	if !kHasAbbrev(kt) || kt.Upper != nil {
		return nil
	}
	out := &types.Abbrev{}
	if ab := kt.Abbrev; ab != nil && ab.Alias != "" {
		out.Lib, out.AliasNullable = ab.Alias, ab.Nullable
		for _, a := range ab.Args {
			arg := types.Arg{V: variance(a.Proj)}
			var aa *types.Abbrev
			if arg.V != types.Star {
				at, ok := t.ktype(a.Type, scope)
				if !ok {
					return nil
				}
				arg.T, aa = at, t.kabbrev(a.Type, scope)
			}
			out.AliasArgs = append(out.AliasArgs, arg)
			out.AliasArgAbbrevs = append(out.AliasArgAbbrevs, aa)
		}
	}
	if kt.Flags&kmeta.TypeSuspend == 0 && kt.Outer == nil {
		for _, a := range kt.Args {
			var aa *types.Abbrev
			if a.Proj != kmeta.Star {
				aa = t.kabbrev(a.Type, scope)
			}
			out.Args = append(out.Args, aa)
		}
	}
	return out.OrNil()
}

// kHasAbbrev reports whether kt has abbreviations in it.
func kHasAbbrev(kt *kmeta.Type) bool {
	if kt == nil {
		return false
	}
	if kt.Abbrev != nil {
		return true
	}
	for _, a := range kt.Args {
		if kHasAbbrev(a.Type) {
			return true
		}
	}
	return false
}
