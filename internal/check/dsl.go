package check

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// DSL markers: an annotation class annotated @DslMarker marks the classes
// it annotates, and their subclasses. A use that takes a marked implicit
// value, as its receiver or a context argument, is an error when another
// implicit value with the same marker is nearer, or of the same level, as
// in kotlinc: the outer receiver of nested builders has to be explicit.
// A type's own markers count too, those annotating it where it's
// written, (@M A).() -> Unit, or the typealias it's written with.

// dslKey is a use for dslUse: a call or a property read, and which value
// it takes, -1 its receiver, -2 a member extension's dispatch receiver, -3
// the receiver argument a function value is invoked with, or the index of
// a context argument.
type dslKey struct {
	x syntax.Expr
	k int
}

// classAnnotations resolves the classes of the annotations of a class of
// the program, as as, for dslMarkers.
func (c *Checker) classAnnotations(as []syntax.Annotation) []*types.ClassSym {
	var out []*types.ClassSym
	for i := range as {
		a := &as[i]
		if a.Name == "" || a.Target != "" {
			continue
		}
		if cls := c.lookupClass(a.Name); cls != nil {
			out = append(out, cls)
		}
	}
	return out
}

// typeMarkers returns t, the type ref is resolved to, with the DSL
// markers of ref's annotations and of the typealias it's written with.
// Those of a function type with a receiver, @M A.() -> Unit, are its
// receiver's too.
func (c *Checker) typeMarkers(ref *syntax.TypeRef, t types.Type) types.Type {
	if ref.Known != nil {
		return t
	}
	ms := c.annotationMarkers(ref.Annotations)
	if ref.Ret == nil && ref.Outer == nil && ref.And == nil {
		if a, ok := c.u.typeUses.Load(ref); ok {
			if a, _ := a.(*types.AliasSym); a != nil {
				if d, _ := a.Decl.(*syntax.TypeAliasDecl); d != nil {
					ms = append(ms, c.annotationMarkers(d.Annotations)...)
				}
			}
		}
	}
	if len(ms) == 0 {
		return t
	}
	if n := len(ref.Contexts); ref.Ret != nil && (n > 1 || n == 1 && ref.Recv != nil) {
		// The marker of a function type is that of its receiver and of
		// its context parameters, all at once.
		for i := range ref.Annotations {
			if len(c.annotationMarkers(ref.Annotations[i:i+1])) > 0 {
				c.warnf(ref.Annotations[i].P, "DSL_MARKER_PROPAGATES_TO_MANY", "the '@DslMarker' annotation is implicitly propagated to the extension receiver and all context parameters of this function type. Annotate each of them explicitly instead")
				break
			}
		}
	}
	if n := len(ref.Contexts); ref.Ret != nil && t.A != nil && (n > 0 || ref.Recv != nil && t.IsExtFunc()) {
		// The function type's context parameters and receiver, its
		// first arguments, carry the marker too.
		if ref.Recv != nil && t.IsExtFunc() {
			n++
		}
		args := slices.Clone(t.A.List)
		for i := 0; i < n && i < len(args); i++ {
			args[i].T = args[i].T.WithMarkers(ms)
		}
		t.A = types.MakeArgs(args)
	}
	return t.WithMarkers(ms)
}

// annotationMarkers returns the names of the DSL markers among
// annotations as.
func (c *Checker) annotationMarkers(as []syntax.Annotation) []string {
	if len(as) == 0 {
		return nil
	}
	var ms []string
	for _, a := range c.classAnnotations(as) {
		if isDslMarker(a) || declaredDslMarker(a) {
			ms = append(ms, a.Name)
		}
	}
	return ms
}

// declaredDslMarker reports whether annotation class a of the program is
// declared @DslMarker, as a typealias may be resolved before a's own
// annotations are.
//
// It reads only the names of a's annotations: a may be another file's,
// whose worker sets their Class and Values as the bodies are checked in
// parallel, so the annotations aren't copied.
func declaredDslMarker(a *types.ClassSym) bool {
	d, _ := a.Decl.(*syntax.ClassDecl)
	if d == nil {
		return false
	}
	for i := range d.Annotations {
		if d.Annotations[i].Is("DslMarker") {
			return true
		}
	}
	return false
}

// dslMarkers returns the names of the DSL markers of values of type t:
// its own, and those of its class and of the class's supertypes, or of a
// type parameter's bounds.
func (c *Checker) dslMarkers(t types.Type) []string {
	if own := t.Markers(); len(own) > 0 {
		t.M = 0
		out := slices.Clone(own)
		for _, m := range c.dslMarkers(t) {
			if !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
		return out
	}
	switch t.K {
	case types.TypeParam, types.TypeVar:
		var out []string
		for _, b := range t.Param().Bounds {
			for _, m := range c.dslMarkers(b) {
				if !slices.Contains(out, m) {
					out = append(out, m)
				}
			}
		}
		return out
	case types.Class:
	default:
		return nil
	}
	if ms, ok := c.markers[t.C]; ok {
		return ms
	}
	var out []string
	t.C.Supertypes(func(s *types.ClassSym) bool {
		for _, a := range s.Annotations {
			if !slices.Contains(out, a.Name) && isDslMarker(a) {
				out = append(out, a.Name)
			}
		}
		return true
	})
	if c.markers == nil {
		c.markers = map[*types.ClassSym][]string{}
	}
	c.markers[t.C] = out
	return out
}

// isDslMarker reports whether annotation class a is annotated @DslMarker.
func isDslMarker(a *types.ClassSym) bool {
	a.Ensure()
	for _, m := range a.Annotations {
		if m.Name == "kotlin/DslMarker" {
			return true
		}
	}
	return false
}

// implicitVal is an implicit value in scope: a receiver or a context
// parameter, or the class's this, whose sym is nil. Level 0 is the
// innermost; a lambda's or a function's receiver and context parameters
// are of one level.
type implicitVal struct {
	sym   *types.VarSym
	t     types.Type
	level int
}

// implicitVals returns the implicit values in scope, innermost first, in
// contextValue's order.
func (c *Checker) implicitVals() []implicitVal {
	var out []implicitVal
	i, j := len(c.recvs)-1, len(c.ctxs)-1
	level := -1
	var last [2]int
	for i >= 0 || j >= 0 {
		var r *implicitRecv
		var lv [2]int
		if j >= 0 && (i < 0 || c.ctxs[j].at > i) {
			r = &c.ctxs[j]
			lv = [2]int{r.depth, r.at}
			j--
		} else {
			r = &c.recvs[i]
			lv = [2]int{r.depth, i}
			i--
		}
		if level < 0 || lv != last {
			level, last = level+1, lv
		}
		out = append(out, implicitVal{r.sym, r.sym.Type, level})
	}
	if c.cls != nil {
		out = append(out, implicitVal{nil, c.cls.This(), level + 1})
	}
	return out
}

// dslViolation reports whether implicit value v, or the class's this if
// v is nil, has a DSL marker that another implicit value as near or
// nearer has too.
func (c *Checker) dslViolation(v *types.VarSym) bool {
	var ms []string
	switch {
	case v != nil:
		ms = c.dslMarkers(v.Type)
	case c.cls != nil:
		ms = c.dslMarkers(c.cls.This())
	}
	if len(ms) == 0 {
		return false
	}
	vals := c.implicitVals()
	k := slices.IndexFunc(vals, func(iv implicitVal) bool { return iv.sym == v })
	if k < 0 {
		return false
	}
	for i, w := range vals {
		if i == k || w.level > vals[k].level {
			continue
		}
		for _, m := range c.dslMarkers(w.t) {
			if slices.Contains(ms, m) {
				return true
			}
		}
	}
	return false
}

// dslUse records use key, of name at p, if it takes implicit value v (nil:
// the class's this) where dslViolation says it can't, to report it once
// checked if still says it resolves as it did. As with shadowedUse, the
// error must not make the calls that try candidates try another.
func (c *Checker) dslUse(key dslKey, v *types.VarSym, name string, p syntax.Pos, still func() bool) {
	delete(c.dslUses, key)
	if !c.dslViolation(v) {
		return
	}
	if c.dslUses == nil {
		c.dslUses = map[dslKey]shadowedUse{}
	}
	c.dslUses[key] = shadowedUse{name, p, still}
}

// dslCall checks the implicit receivers that call x of callee cl takes.
func (c *Checker) dslCall(x *syntax.Call, cl *callee) {
	f := cl.f
	if f.Static || f.Name == "<init>" {
		return
	}
	still := func() bool { return x.Sym == f }
	switch fn := x.Fun.(type) {
	case *syntax.Member:
		c.dslMember(x, fn, f.Ext, f.Owner, f.Name, still)
	case *syntax.Ident:
		if !f.Ext && f.Owner != nil && c.cls != nil && c.cls.IsSubclassOf(f.Owner) {
			c.dslUse(dslKey{x, -1}, nil, f.Name, fn.P, still)
		}
	}
}

// dslImplicitCall reports whether call x is on an implicit receiver,
// written f(1), that dslViolation says it can't take.
func (c *Checker) dslImplicitCall(x *syntax.Call) bool {
	m, ok := x.Fun.(*syntax.Member)
	if !ok {
		return false
	}
	th, _ := m.X.(*syntax.This)
	return th != nil && th.Implicit && c.dslViolation(th.Recv)
}

// dslInvoke checks implicit value v, nil for the class's this, that
// call x passes as the receiver of a function value, block() for block:
// A.() -> Unit, or for the value of an extension property, f() for this.f.
func (c *Checker) dslInvoke(x *syntax.Call, v *types.VarSym) {
	var name string
	var p syntax.Pos
	switch fn := x.Fun.(type) {
	case *syntax.Ident:
		name, p = fn.Name, fn.P
	case *syntax.Member:
		name, p = fn.Name, fn.P // an extension property's value: f() for this.f
	default:
		return
	}
	if len(x.Args) == 0 {
		return
	}
	this := x.Args[0]
	c.dslUse(dslKey{x, -3}, v, name, p, func() bool { return len(x.Args) > 0 && x.Args[0] == this })
}

// dslProp checks the implicit receiver of x, a property read.
func (c *Checker) dslProp(x *syntax.Ident) {
	still := func() bool { return x.Member == nil }
	switch m := x.Member; {
	case m == nil:
		if p := x.Sym; p != nil && p.Kind == types.Prop && p.Owner != nil && c.cls != nil && c.cls.IsSubclassOf(p.Owner) {
			c.dslUse(dslKey{x, -1}, nil, x.Name, x.P, func() bool { return x.Member == nil && x.Sym == p })
		}
	case m.Prop != nil && m.Prop.Owner != nil:
		still = func() bool { return x.Member == m }
		c.dslMember(x, m, false, m.Prop.Owner, x.Name, still)
	case m.Getter != nil && (!m.Getter.Static || m.Getter.Ext):
		still = func() bool { return x.Member == m }
		c.dslMember(x, m, m.Getter.Ext, m.Getter.Owner, x.Name, still)
	}
}

// dslTarget checks the implicit receiver of x, a property assigned.
func (c *Checker) dslTarget(x *syntax.Member) {
	p, g := x.Prop, x.Getter
	still := func() bool { return x.Prop == p && x.Getter == g }
	switch {
	case p != nil && p.Owner != nil:
		c.dslMember(x, x, false, p.Owner, x.Name, still)
	case g != nil && !g.Static:
		c.dslMember(x, x, g.Ext, g.Owner, x.Name, still)
	}
}

// dslMember checks the implicit receivers of use x, of m, a member of
// class owner or, if ext, an extension: its receiver, and a member
// extension's dispatch receiver.
func (c *Checker) dslMember(x syntax.Expr, m *syntax.Member, ext bool, owner *types.ClassSym, name string, still func() bool) {
	recv := m.X
	if ch, ok := recv.(*syntax.Checked); ok {
		recv = ch.X // an extension property invoked: f() for this.f
	}
	if th, _ := recv.(*syntax.This); th != nil && th.Implicit {
		c.dslUse(dslKey{x, -1}, th.Recv, name, m.P, still)
	}
	if !ext || owner == nil || m.Dispatch != nil {
		return
	}
	switch {
	case m.DispatchThis != nil:
		if m.DispatchThis.Implicit {
			c.dslUse(dslKey{x, -2}, m.DispatchThis.Recv, name, m.P, still)
		}
	case c.cls != nil && c.cls.IsSubclassOf(owner):
		c.dslUse(dslKey{x, -2}, nil, name, m.P, still)
	}
}

// dslContext checks context argument k, v, of call x of f: named by its
// property, for an accessor's.
func (c *Checker) dslContext(x *syntax.Call, k int, v syntax.Expr, f *types.FunSym) {
	th, ok := v.(*syntax.This)
	if !ok {
		return
	}
	name, p := f.Name, x.P
	if prop, ok := c.accessed[x]; ok {
		name = prop
	}
	switch fn := x.Fun.(type) {
	case *syntax.Ident:
		p = fn.P
	case *syntax.Member:
		p = fn.P
	}
	c.dslUse(dslKey{x, k}, th.Recv, name, p, func() bool { return k < len(x.Ctx) && x.Ctx[k] == v })
}

// dslErrors reports the uses that dslUse recorded, once per use.
func (c *Checker) dslErrors() {
	if c.file.SuppressDSL {
		return
	}
	// Once per use and per position, in a stable order: an invoked
	// property's receivers and its value's receiver are uses at one place.
	keys := slices.Collect(maps.Keys(c.dslUses))
	slices.SortFunc(keys, func(a, b dslKey) int {
		pa, pb := c.dslUses[a].p, c.dslUses[b].p
		return cmp.Or(cmp.Compare(pa.Line, pb.Line), cmp.Compare(pa.Col, pb.Col), cmp.Compare(b.k, a.k), strings.Compare(c.dslUses[a].name, c.dslUses[b].name))
	})
	seen := map[syntax.Expr]bool{}
	at := map[syntax.Pos]bool{}
	for _, key := range keys {
		u := c.dslUses[key]
		if !seen[key.x] && !at[u.p] && u.still() {
			seen[key.x], at[u.p] = true, true
			c.errorf(u.p, "DSL_SCOPE_VIOLATION", "'%s' cannot be called in this context with an implicit receiver: use an explicit receiver if necessary", u.name)
		}
	}
}
