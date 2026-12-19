package check

import (
	"cmp"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Companion blocks, Kotlin 2.5's experimental CompanionBlocks: a class's
// companion { ... } declares its static members, called through the
// class, C.f(), and in its body. They are the class's own (FunSym and
// VarSym CompanionBlock, in ClassSym.Statics and StaticProps); their
// bodies see the class's static scope, as the arguments of its
// constructors' delegation calls do (staticCls), but not this.

// companionBlocks returns the companion blocks of class d, in order.
func companionBlocks(d *syntax.ClassDecl) []*syntax.CompanionBlock {
	var out []*syntax.CompanionBlock
	for _, m := range d.Members {
		if b, ok := m.(*syntax.CompanionBlock); ok {
			out = append(out, b)
		}
	}
	return out
}

// blockMembers calls fn for each declaration of companion block b and of
// the blocks nested in it, which are errors.
func blockMembers(b *syntax.CompanionBlock, fn func(syntax.Decl)) {
	for _, m := range b.Members {
		if n, ok := m.(*syntax.CompanionBlock); ok {
			blockMembers(n, fn)
			continue
		}
		fn(m)
	}
}

// resolveCompanionBlocks declares the members of class d's companion
// blocks, and reports the errors of the blocks themselves, as kotlinc's
// FirCompanionBlockChecker: the first block of a class where the feature
// is off, or of a class that can't have one, and the nested blocks.
func (c *Checker) resolveCompanionBlocks(d *syntax.ClassDecl) {
	blocks := companionBlocks(d)
	if len(blocks) == 0 {
		return
	}
	first := blocks[0].P
	c.file.CompanionStatics = true
	if !c.u.features.On(langfeat.CompanionBlocks) {
		c.errorf(first, "UNSUPPORTED_FEATURE", "%s", experimentalMsg("companion blocks", "-Xcompanion-blocks"))
	}
	switch {
	case d.EnumEntry:
		c.errorf(first, "ILLEGAL_COMPANION_BLOCK", "companion blocks are not allowed in enum entry")
	case d.Anonymous:
		c.errorf(first, "ILLEGAL_COMPANION_BLOCK", "companion blocks are not allowed in anonymous object")
	case d.Object:
		c.errorf(first, "ILLEGAL_COMPANION_BLOCK", "companion blocks are not allowed in object")
	}
	cls := d.Sym
	for _, b := range blocks {
		c.nestedBlocks(b)
		blockMembers(b, func(m syntax.Decl) { c.resolveBlockMember(cls, m) })
	}
}

// nestedBlocks reports the companion blocks nested in block b.
func (c *Checker) nestedBlocks(b *syntax.CompanionBlock) {
	for _, m := range b.Members {
		if n, ok := m.(*syntax.CompanionBlock); ok {
			c.errorf(n.P, "COMPANION_BLOCK_NESTED", "companion blocks cannot be nested")
			c.nestedBlocks(n)
		}
	}
}

// blockExt records name, of an extension member of a companion block of
// class cls, which isn't declared, for an import of it (see blockExts).
func (c *Checker) blockExt(cls *types.ClassSym, name string) {
	if c.u.blockExts == nil {
		c.u.blockExts = map[*types.ClassSym]map[string]bool{}
	}
	if c.u.blockExts[cls] == nil {
		c.u.blockExts[cls] = map[string]bool{}
	}
	c.u.blockExts[cls][name] = true
}

// blockExtReceiver resolves the receiver type of an extension member of
// a companion block, which isn't declared, for its errors: K2 still
// resolves it, so val MyColor.Companion.EXT in a companion block, which
// is no companion object, is UNRESOLVED_REFERENCE too
// (extensionInCompanionBlock.kt). One of a generic member, whose type
// parameters aren't declared either, is left alone.
func (c *Checker) blockExtReceiver(tps []*syntax.TypeParam, recv *syntax.TypeRef) {
	if len(tps) == 0 {
		c.resolveType(recv)
	}
}

// resolveBlockMember declares member m of a companion block of class
// cls.
func (c *Checker) resolveBlockMember(cls *types.ClassSym, m syntax.Decl) {
	illegal := func(p syntax.Pos, what string) {
		c.errorf(p, "ILLEGAL_COMPANION_BLOCK_MEMBER", "%s is not allowed in companion blocks", what)
	}
	switch m := m.(type) {
	case *syntax.FunDecl:
		if m.Recv != nil {
			// Not declared, as its body isn't checked. At its start, its
			// context parameters' too.
			c.errorf(m.Start(m.P), "COMPANION_BLOCK_MEMBER_EXTENSION", "extension members are not allowed in companion blocks")
			c.blockExt(cls, m.Name)
			c.blockExtReceiver(m.TypeParams, m.Recv)
			return
		}
		c.inBlock = true
		c.resolveFun(m, cls)
		if cls.Statics == nil {
			cls.Statics = map[string][]*types.FunSym{}
		}
		cls.Statics[m.Name] = append(cls.Statics[m.Name], m.Sym)
	case *syntax.PropDecl:
		if m.Recv != nil {
			c.errorf(m.Start(m.P), "COMPANION_BLOCK_MEMBER_EXTENSION", "extension members are not allowed in companion blocks")
			c.blockExt(cls, m.Name)
			c.blockExtReceiver(m.TypeParams, m.Recv)
			if m.Init != nil {
				// Not declared, but its initializer is an error anyway.
				if len(m.Contexts) > 0 {
					c.contextsWithField(m)
				}
				c.errorf(m.Init.Pos(), "EXTENSION_PROPERTY_WITH_BACKING_FIELD", "extension property cannot be initialized because it has no backing field")
			}
			return
		}
		c.inBlock = true
		c.resolveProp(m, cls)
		if m.DelegateOf != nil {
			// A delegate's field, which only the property's accessors name.
			if cls.StaticProps == nil {
				cls.StaticProps = map[string][]*types.VarSym{}
			}
			cls.StaticProps[m.Name] = append(cls.StaticProps[m.Name], m.Sym)
			return
		}
		if prev := cls.StaticProps[m.Name]; len(prev) > 0 && !altProp(prev[0], m) {
			c.errorf(m.P, "REDECLARATION", "conflicting declarations: %s", m.Name)
		}
		// A class's nested classes and enum entries are in its static
		// scope too.
		other := cls.Nested[m.Name]
		var otherP syntax.Pos
		if other != nil {
			if cd, ok := other.Decl.(*syntax.ClassDecl); ok {
				otherP = cd.P
			}
		} else if cd, ok := cls.Decl.(*syntax.ClassDecl); ok {
			for _, e := range cd.Entries {
				if e.Name == m.Name {
					otherP = e.P
				}
			}
		}
		if otherP.Line != 0 {
			c.errorf(m.P, "REDECLARATION", "conflicting declarations: %s", m.Name)
			c.errorf(otherP, "REDECLARATION", "conflicting declarations: %s", m.Name)
		}
		if cls.StaticProps == nil {
			cls.StaticProps = map[string][]*types.VarSym{}
		}
		cls.StaticProps[m.Name] = append(cls.StaticProps[m.Name], m.Sym)
		if m.Lateinit && cls.Interface {
			c.errorf(modPos(m.Written, "lateinit", m.P), "COMPANION_BLOCK_LATEINIT_IN_INTERFACE", "lateinit properties are not allowed in companion blocks of interfaces")
		}
		if m.Const && cls.Interface && m.Visibility == syntax.Private {
			c.errorf(m.P, "PRIVATE_CONST_IN_INTERFACE", "private const properties are not allowed in interfaces")
		}
	case *syntax.ClassDecl:
		illegal(m.P, "class")
	case *syntax.TypeAliasDecl:
		illegal(m.P, "type alias")
	case *syntax.SecondaryCtor:
		illegal(m.P, "constructor")
	case *syntax.InitBlock:
		illegal(m.P, "initializer")
	}
}

// checkCompanionBlocks checks the bodies of the members of class d's
// companion blocks.
func (c *Checker) checkCompanionBlocks(d *syntax.ClassDecl) {
	for _, b := range companionBlocks(d) {
		blockMembers(b, func(m syntax.Decl) {
			switch m := m.(type) {
			case *syntax.FunDecl:
				if m.Sym == nil {
					return
				}
				c.checkDefaults(m.Params, d.Sym, m.Sym)
				if !c.done[m] && (m.Body != nil || m.ExprBody != nil) {
					c.checkFun(m, d.Sym)
				}
			case *syntax.PropDecl:
				if m.Sym != nil {
					// Its type, which code generation needs if
					// nothing used it: val x get() = 1.
					ensureVar(m.Sym)
					c.checkProp(m, d.Sym)
				}
			}
		})
	}
}

// blockFunOwner returns the class of a function or an accessor d declared
// in one of its companion blocks, or nil.
func blockFunOwner(d *syntax.FunDecl) *types.ClassSym {
	if d.Sym != nil && d.Sym.CompanionBlock {
		return d.Sym.Owner
	}
	if p := d.AccessorOf; p != nil && p.CompanionBlock {
		return p.Owner
	}
	return nil
}

// blockPropOwner returns the class of a property d declared in one of
// its companion blocks, or of the field of its delegate, or nil.
func blockPropOwner(d *syntax.PropDecl) *types.ClassSym {
	if p := d.DelegateOf; p != nil && p.Sym != nil && p.Sym.CompanionBlock {
		return p.Sym.Owner
	}
	if d.Sym != nil && d.Sym.CompanionBlock {
		return d.Sym.Owner
	}
	return nil
}

// enterStatic makes the code being checked that of a static member of
// class k: its static scope is in scope, but neither this nor its type
// parameters are. It returns the function that restores lookupCls.
func (c *Checker) enterStatic(k *types.ClassSym, tparams []*types.TypeParamSym) func() {
	c.cls, c.this, c.staticCls, c.tparams, c.init = nil, nil, k, tparams, false
	c.inStaticMember = true
	saved := c.lookupCls
	c.lookupCls = k
	return func() { c.lookupCls = saved }
}

// hasBlockStatic reports whether fs has a companion block's function.
func hasBlockStatic(fs []*types.FunSym) bool {
	for _, f := range fs {
		if f.CompanionBlock {
			return true
		}
	}
	return false
}

// companionStaticNamed reports whether class cls has a companion block
// member named name, or a companion extension, which C::name refers to,
// as C.name finds them.
func (c *Checker) companionStaticNamed(cls *types.ClassSym, name string) bool {
	if cls == nil {
		return false
	}
	cls.Ensure()
	return hasBlockStatic(cls.Statics[name]) && c.blockStaticSeen(cls, name) || len(cls.StaticProps[name]) > 0 && c.blockStaticSeen(cls, name) ||
		len(c.companionExtsOf(cls, name)) > 0 || len(c.companionVarsOf(cls, name)) > 0
}

// blockStaticSeen reports whether the companion block members of class
// cls named name, if it has any, are candidates as other statics are.
// Where the feature is off they are still members, whose use is an error
// (see blockFeatureUse), but a member of the class's companion object of
// the name comes first, as in kotlinc.
func (c *Checker) blockStaticSeen(cls *types.ClassSym, name string) bool {
	if c.u.features.On(langfeat.CompanionBlocks) {
		return true
	}
	if !hasBlockStatic(cls.Statics[name]) && len(cls.StaticProps[name]) == 0 {
		return true
	}
	obj := cls.Companion
	return obj == nil || len(c.javaMethods(obj, name)) == 0 && !c.memberPropOf(obj, name)
}

// blockFeatureUse reports, where the feature is off, the use at p of a
// companion block's member, a function f or a property v.
func (c *Checker) blockFeatureUse(p syntax.Pos, f *types.FunSym, v *types.VarSym) {
	if c.u.features.On(langfeat.CompanionBlocks) {
		return
	}
	if f != nil && f.CompanionBlock || v != nil && v.CompanionBlock {
		c.errorf(p, "UNSUPPORTED_FEATURE", "%s", experimentalMsg("companion blocks", "-Xcompanion-blocks"))
	}
}

// blockProp checks name x, which no local has, as a property of a
// companion block of a class the code is in or of its superclasses: x is
// C.x.
func (c *Checker) blockProp(x *syntax.Ident) (types.Type, bool) {
	for k := c.firstEnclosing(); k != nil; k = c.nextEnclosing(k) {
		for s := k; s != nil; s = s.Super {
			if s.Ensure(); isJavaClass(s) {
				break
			}
			if len(s.StaticProps[x.Name]) == 0 || !c.blockStaticSeen(s, x.Name) {
				continue
			}
			id := &syntax.Ident{Name: s.DisplayName(), Implicit: true}
			id.P = x.P
			m := &syntax.Member{X: id, Name: x.Name}
			m.P = x.P
			x.Member = m
			t := c.staticField(m, s)
			m.SetType(t)
			return t, true
		}
	}
	return types.InvalidType, false
}

// companionExtDecl declares top-level declaration d if it is a companion
// extension, companion fun C.f() or companion val C.p, where
// CompanionExtensions is on, and reports whether it was. Its receiver
// moves to CompanionRecv: it is a function or property of the file that
// takes no receiver, as on the JVM, whose symbol's CompanionRecv
// resolveCompanionRecv sets. It is in the package's CompanionFuns or
// CompanionVars, where only calls on C find it.
func (c *Checker) companionExtDecl(d syntax.Decl) bool {
	if !c.u.features.On(langfeat.CompanionExtensions) {
		return false
	}
	pkg := c.pkg
	switch d := d.(type) {
	case *syntax.FunDecl:
		if !d.Companion || d.Recv == nil {
			return false
		}
		d.CompanionRecv, d.Recv = d.Recv, nil
		sym := &types.FunSym{Name: d.Name, JVMName: jvmName(&d.Modifiers, ""), Facade: c.declFacade(d.Visibility), Decl: d, Hidden: d.Hidden(),
			Private: privateMethod(&d.Modifiers, nil), Module: c.partSuffix(d.Visibility)}
		d.Sym = sym
		if pkg.CompanionFuns == nil {
			pkg.CompanionFuns = map[string][]*types.FunSym{}
		}
		pkg.CompanionFuns[d.Name] = append(pkg.CompanionFuns[d.Name], sym)
	case *syntax.PropDecl:
		if !d.Companion || d.Recv == nil {
			return false
		}
		d.CompanionRecv, d.Recv = d.Recv, nil
		staticDelegate(d)
		sym := &types.VarSym{Name: d.Name, Kind: types.Global, Mutable: d.Mutable, Facade: c.file.Class(), Decl: d,
			Const: d.Const, JvmField: d.Find("", "JvmField") != nil,
			JVMGetter: jvmName(&d.Modifiers, "get"), JVMSetter: jvmName(&d.Modifiers, "set")}
		sym.Private = d.Visibility == syntax.Private && d.Getter == nil && d.Setter == nil && d.Field == nil &&
			!sym.Const && !sym.JvmField
		d.Sym = sym
		if pkg.CompanionVars == nil {
			pkg.CompanionVars = map[string][]*types.VarSym{}
		}
		pkg.CompanionVars[d.Name] = append(pkg.CompanionVars[d.Name], sym)
	default:
		return false
	}
	c.file.CompanionStatics = true
	return true
}

// resolveCompanionRecv resolves the receiver t of a companion extension,
// annotated with @receiver: annotations if recvAnnotated is set, and
// returns its class, or nil. It names a class, or a typealias of one, as
// a qualifier does, without type arguments: C of class C<T> too. It can't
// be nullable, an object or a type parameter, nor annotated.
func (c *Checker) resolveCompanionRecv(t *syntax.TypeRef, recvAnnotated bool) *types.ClassSym {
	if recvAnnotated || len(t.Annotations) > 0 {
		p := t.P
		if len(t.Annotations) > 0 {
			p = t.Annotations[0].P
		}
		c.errorf(p, "COMPANION_EXTENSION_RECEIVER_ANNOTATED", "receivers of companion extensions cannot be annotated")
	}
	var cls *types.ClassSym
	if t.Name != "" && t.And == nil && c.lookupTypeParam(t.Name) == nil {
		if a := c.lookupAlias(t.Name); a != nil {
			cls = c.aliasClass(a)
		} else {
			cls = c.lookupClass(t.Name)
		}
	}
	if cls == nil || len(t.Args) > 0 {
		rt := c.resolveType(t)
		if rt.K == types.TypeParam {
			c.errorf(t.P, "COMPANION_EXTENSION_RECEIVER_IS_TYPE_PARAMETER", "receivers of companion extensions cannot be type parameters")
			return nil
		}
		if cls == nil {
			// A built-in type's, String's, by its JVM class.
			if cls = cmp.Or(c.classOf(rt), c.jvmClass(rt)); cls == nil {
				return nil
			}
		}
		if len(t.Args) > 0 {
			c.errorf(t.P, "COMPANION_EXTENSION_RECEIVER_WITH_TYPE_ARGUMENTS", "receivers of companion extensions cannot have type arguments")
		}
	}
	if t.Nullable {
		c.errorf(t.P, "COMPANION_EXTENSION_NULLABLE_RECEIVER", "receivers of companion extensions cannot be nullable")
	}
	if cls.Object {
		c.errorf(t.P, "COMPANION_EXTENSION_RECEIVER_IS_OBJECT", "receivers of companion extensions cannot be objects")
	}
	return cls
}

// companionExts returns the companion extension functions named name
// that the file sees: those of its package, and those its imports name,
// one by one, under an alias too, or with a star. Another file's private
// ones it doesn't see.
func (c *Checker) companionExts(name string) []*types.FunSym {
	var out []*types.FunSym
	c.companionImports(name, func(p *Package, n string) {
		for _, f := range p.CompanionFuns[n] {
			if !slices.Contains(out, f) && c.companionExtVisible(f.Decl) {
				out = append(out, f)
			}
		}
	})
	c.companionLibImports(name, func(pkg, n string) {
		out = append(out, c.u.ext.pkgFunsWhere(pkg, n, false, companionFuns, nil)...)
	})
	return out
}

// companionVars is companionExts for companion extension properties.
func (c *Checker) companionVars(name string) []*types.VarSym {
	var out []*types.VarSym
	c.companionImports(name, func(p *Package, n string) {
		for _, v := range p.CompanionVars[n] {
			if !slices.Contains(out, v) && c.companionExtVisible(v.Decl) {
				out = append(out, v)
			}
		}
	})
	c.companionLibImports(name, func(pkg, n string) {
		out = append(out, c.u.ext.pkgCompanionVars(pkg, n)...)
	})
	return out
}

// companionLibImports calls fn with each package of the class path whose
// companion extensions named n the file sees as name, as companionImports.
func (c *Checker) companionLibImports(name string, fn func(pkg, n string)) {
	if !c.u.features.On(langfeat.CompanionExtensions) || !c.u.ext.kotlin {
		return
	}
	seen := map[string]bool{}
	visit := func(pkg, n string) {
		if !seen[pkg+"."+n] {
			seen[pkg+"."+n] = true
			fn(pkg, n)
		}
	}
	visit(c.pkg.Name, name)
	for _, im := range c.file.Imports {
		if im.Star {
			visit(im.Path, name)
			continue
		}
		i := strings.LastIndexByte(im.Path, '.')
		if i < 0 {
			continue
		}
		if cmp.Or(im.Alias, im.Path[i+1:]) == name {
			visit(im.Path[:i], im.Path[i+1:])
		}
	}
}

// companionImports calls fn with each package whose companion extensions
// named n the file sees as name: its own, and those its imports bring.
func (c *Checker) companionImports(name string, fn func(p *Package, n string)) {
	if !c.u.features.On(langfeat.CompanionExtensions) {
		return
	}
	fn(c.pkg, name)
	for _, im := range c.file.Imports {
		if im.Star {
			if p := c.u.Pkgs[im.Path]; p != nil && p != c.pkg {
				fn(p, name)
			}
			continue
		}
		i := strings.LastIndexByte(im.Path, '.')
		if i < 0 {
			continue
		}
		local := cmp.Or(im.Alias, im.Path[i+1:])
		if p := c.u.Pkgs[im.Path[:i]]; local == name && p != nil {
			fn(p, im.Path[i+1:])
		}
	}
}

// companionExtVisible reports whether the file sees the companion
// extension declared by d: not another file's private one.
func (c *Checker) companionExtVisible(d any) bool {
	switch d := d.(type) {
	case *syntax.FunDecl:
		return d.Visibility != syntax.Private || d.Sym.Facade == c.file.Class()
	case *syntax.PropDecl:
		return d.Visibility != syntax.Private || d.Sym.Facade == c.file.Class()
	}
	return true
}

// companionExtsOf returns the companion extension functions of class
// cls named name: C.f() calls those declared for C itself, not for its
// superclasses.
func (c *Checker) companionExtsOf(cls *types.ClassSym, name string) []*types.FunSym {
	var out []*types.FunSym
	if cls.Object {
		return nil // an error, whose extensions no call finds
	}
	for _, f := range c.companionExts(name) {
		if f.CompanionRecv == cls {
			out = append(out, f)
		}
	}
	return out
}

// companionVarsOf is companionExtsOf for properties.
func (c *Checker) companionVarsOf(cls *types.ClassSym, name string) []*types.VarSym {
	var out []*types.VarSym
	if cls.Object {
		return nil
	}
	for _, v := range c.companionVars(name) {
		if v.CompanionRecv == cls {
			out = append(out, v)
		}
	}
	return out
}

// companionRecvOf returns the class of the receiver of the companion
// extension declared by d, which resolveFun or resolveProp resolved.
func (c *Checker) companionRecvOf(d any) *types.ClassSym {
	switch d := d.(type) {
	case *syntax.FunDecl:
		return d.Sym.CompanionRecv
	case *syntax.PropDecl:
		return d.Sym.CompanionRecv
	}
	return nil
}

// companionExtInScope returns the class the code is in, or an outer one,
// whose companion extensions named name, functions if fun is set, are in
// scope unqualified, f() for C.f(), or nil.
func (c *Checker) companionExtInScope(name string, fun bool) *types.ClassSym {
	if !c.u.features.On(langfeat.CompanionExtensions) {
		return nil
	}
	for k := c.firstEnclosing(); k != nil; k = c.nextEnclosing(k) {
		if fun && len(c.companionExtsOf(k, name)) > 0 || !fun && len(c.companionVarsOf(k, name)) > 0 {
			return k
		}
	}
	return nil
}

// staticScope reports whether the code has a class's static scope as an
// implicit receiver of sorts: in a class, its companion object or a
// companion block's member, or a companion extension's body, but not
// only in an object, nor at the top level.
func (c *Checker) staticScope() bool {
	for k := c.firstEnclosing(); k != nil; k = c.nextEnclosing(k) {
		if !k.Object || k.CompanionOf != nil {
			return true
		}
	}
	return false
}

// companionWrongRecv reports at p, as kotlinc does, the call (if fun is
// set) or the read of name that companion extensions named name, of
// other classes, would take: UNRESOLVED_REFERENCE_WRONG_RECEIVER. It
// reports whether there are such extensions.
func (c *Checker) companionWrongRecv(p syntax.Pos, name string, fun bool) bool {
	var d any
	if fun {
		if fs := c.companionExts(name); len(fs) > 0 {
			d = fs[0].Decl
		}
	} else if vs := c.companionVars(name); len(vs) > 0 {
		d = vs[0].Decl
	}
	if d == nil {
		return false
	}
	recv := "another class"
	if k := c.companionRecvOf(d); k != nil {
		recv = k.DisplayName()
	}
	c.errorf(p, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "unresolved reference: %s, a companion extension of %s", name, recv)
	return true
}

// companionExtProp checks name x, which no local has, as a companion
// extension property of a class the code is in: x is C.x.
func (c *Checker) companionExtProp(x *syntax.Ident) (types.Type, bool) {
	k := c.companionExtInScope(x.Name, false)
	if k == nil {
		return types.InvalidType, false
	}
	id := &syntax.Ident{Name: k.DisplayName(), Implicit: true}
	id.P = x.P
	m := &syntax.Member{X: id, Name: x.Name}
	m.P = x.P
	x.Member = m
	t := c.staticField(m, k)
	m.SetType(t)
	return t, true
}

// companionExtFunOwner returns the class of the companion extension
// whose body, or whose accessor's body, d is, or nil.
func companionExtFunOwner(d *syntax.FunDecl) *types.ClassSym {
	if d.Sym != nil && d.CompanionRecv != nil {
		return d.Sym.CompanionRecv
	}
	if p := d.AccessorOf; p != nil && p.Decl != nil {
		if pd, ok := p.Decl.(*syntax.PropDecl); ok && pd.CompanionRecv != nil {
			return p.CompanionRecv
		}
	}
	return nil
}

// enterCompanionExt makes the code being checked that of a companion
// extension of class k: as a companion block's member's, but for the
// members of k's companion object, which aren't in scope.
func (c *Checker) enterCompanionExt(k *types.ClassSym, tparams []*types.TypeParamSym) func() {
	restore := c.enterStatic(k, tparams)
	c.inCompanionExt = true
	return restore
}

// builtinQualifier returns the JVM class of the built-in type qualifier x
// names, String in String.p, which classRef doesn't find, for the
// companion extensions of the type (see resolveCompanionRecv), or nil.
func (c *Checker) builtinQualifier(x syntax.Expr) *types.ClassSym {
	id, ok := x.(*syntax.Ident)
	if !ok || !kotlinTypes[id.Name] || c.isVar(id.Name) || c.classRef(x) != nil || !c.u.features.On(langfeat.CompanionExtensions) {
		return nil
	}
	n := len(c.errs)
	t := c.resolveType(&syntax.TypeRef{P: id.P, Name: id.Name})
	c.errs = c.errs[:n]
	return c.jvmClass(t)
}

// staticDelegate makes the accessors of delegated companion extension
// property d, which the parser wrote for an extension property, pass the
// delegate null for thisRef, as a top-level property's: d has no receiver.
func staticDelegate(d *syntax.PropDecl) {
	if d.Field == nil || d.Ref == nil {
		return
	}
	d.Ref.Ext = false
	for _, a := range []*syntax.FunDecl{d.Getter, d.Setter} {
		if a == nil {
			continue
		}
		if call, ok := a.ExprBody.(*syntax.Call); ok && len(call.Args) > 0 {
			if t, ok := call.Args[0].(*syntax.This); ok {
				n := &syntax.NullLit{}
				n.P = t.P
				call.Args[0] = n
			}
		}
	}
}
