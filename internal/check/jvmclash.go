package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The JVM signature clashes of a class's members with its inherited ones,
// and with the methods and fields that kotlinc adds to it: a getter's
// with a function's, getX(), an erasure's with a bridge's, foo$default's,
// an object's INSTANCE field's.

// jvmMember is a method, or a field, that a class or a file facade has
// on the JVM.
type jvmMember struct {
	sig     string // its JVM name and descriptor, or "field " and its name and descriptor
	pos     syntax.Pos
	fun     *types.FunSym // the function, or the accessor of an extension or a delegated property
	prop    *types.VarSym // the property that it is an accessor of, if it isn't an extension
	extProp string        // the name of the extension property that it is an accessor of
	setter  bool          // it is a property's setter
	static  bool
	private bool
	synth   bool // a method that kotlinc adds: foo$default, a @JvmOverloads overload, values()
	// block is set for an inherited static of a superclass's companion
	// block, which only the statics of the class's own blocks clash with.
	block bool
	// via is the Java method that overrides an inherited Kotlin member,
	// which Kotlin sees as that member.
	via *types.FunSym
}

// accessor reports whether m is a property's getter or setter.
func (m *jvmMember) accessor() bool { return m.prop != nil || m.extProp != "" }

// field reports whether m is a field.
func (m *jvmMember) field() bool { return strings.HasPrefix(m.sig, "field ") }

// objectFinals are the final methods of java.lang.Object, which no class
// or file facade may declare.
var objectFinals = map[string]bool{
	"notify()V": true, "notifyAll()V": true, "wait()V": true, "wait(J)V": true, "wait(JI)V": true,
	"getClass()Ljava/lang/Class;": true,
}

// classMembers returns the JVM methods, and the fields that may clash, of
// class d: its functions, its properties' accessors, delegation's methods
// and the methods and fields kotlinc adds.
func (c *Checker) classMembers(d *syntax.ClassDecl) []jvmMember {
	cls := d.Sym
	var out []jvmMember
	for _, cp := range d.CtorParams {
		if cp.PropSym != nil {
			out = c.propMembers(out, cp.PropSym, cp.Visibility == syntax.Private, cp.Start(cp.P), cp.Start(cp.P), cp.Start(cp.P))
		}
	}
	var members func(ms []syntax.Decl)
	members = func(ms []syntax.Decl) {
		for _, m := range ms {
			switch m := m.(type) {
			case *syntax.FunDecl:
				if m.Sym != nil && !m.Expect {
					out = c.funMembers(out, m, cls)
				}
			case *syntax.PropDecl:
				if m.Sym == nil || m.Expect {
					continue
				}
				if m.Recv == nil {
					pos, gp, sp := propPositions(m)
					if m.Sym.CompanionBlock {
						pos, gp, sp = keywordPositions(m, pos, gp, sp)
					}
					out = c.propMembers(out, m.Sym, m.Visibility == syntax.Private, pos, gp, sp)
				} else if m.Getter != nil && m.Getter.Sym != nil {
					out = extPropMembers(out, m)
				}
			case *syntax.CompanionBlock:
				members(m.Members) // statics of the class
			}
		}
	}
	members(d.Members)
	for _, dl := range d.Delegated {
		f := dl.Sym
		if f == nil {
			continue
		}
		desc := jvmDesc(f)
		if desc == "" {
			continue
		}
		m := jvmMember{sig: types.InstanceJVM(f) + desc, pos: d.P, fun: f, extProp: dl.ExtProp}
		if dl.ExtProp == "" {
			for _, p := range cls.Props {
				if p.Decl == dl || p.Getter == f || p.Setter == f {
					m.prop, m.setter = p, p.Setter == f
					break
				}
			}
		} else {
			m.setter = f.Name != types.GetterName(dl.ExtProp)
		}
		out = append(out, m)
	}
	if d.Data {
		// copy$default, of the copy that kotlinc generates: all its
		// parameters have default values.
		for _, f := range cls.Methods["copy"] {
			if f.Decl == nil && len(f.Params) > 0 {
				// The copy itself, which a declared copy(vararg x: Int)
				// clashes with for data class D(val x: IntArray).
				if desc := jvmDesc(f); desc != "" {
					out = append(out, jvmMember{sig: types.InstanceJVM(f) + desc, pos: d.P, fun: f})
				}
				out = append(out, defaultsMember(f, cls, false, d.P))
			}
		}
	}
	if d.Enum {
		e := "L" + cls.Name + ";"
		out = append(out,
			jvmMember{sig: "values()[" + e, pos: d.P, static: true, synth: true},
			jvmMember{sig: "valueOf(Ljava/lang/String;)" + e, pos: d.P, static: true, synth: true})
	}
	if d.Object && !d.Anonymous && cls.CompanionOf == nil {
		out = append(out, jvmMember{sig: "field INSTANCE:L" + cls.Name + ";", pos: d.P, static: true, synth: true})
	}
	return out
}

// keywordPositions returns propPositions' positions of property d, pos,
// get and set, with the property's own at its val or var keyword: a
// static of a companion block or a @JvmStatic copy, which kotlinc
// reports without annotations and modifiers.
func keywordPositions(d *syntax.PropDecl, pos, get, set syntax.Pos) (syntax.Pos, syntax.Pos, syntax.Pos) {
	if get == pos {
		get = d.P
	}
	if set == pos {
		set = d.P
	}
	return d.P, get, set
}

// propPositions returns where kotlinc reports a clash of property d,
// and of its getter and setter: at the start of the accessor if it is
// written, else of the property.
func propPositions(d *syntax.PropDecl) (pos, get, set syntax.Pos) {
	pos = d.Start(d.P)
	get, set = pos, pos
	if d.Getter != nil {
		get = accessorStart(d, d.Getter, d.Setter, false)
	}
	if d.Setter != nil {
		set = accessorStart(d, d.Setter, d.Getter, true)
	}
	return pos, get, set
}

// accessorStart returns where accessor a of property d begins, at its
// annotations and modifiers, which the property keeps: those written
// before a, and after the property's other accessor if it comes first.
func accessorStart(d *syntax.PropDecl, a, other *syntax.FunDecl, setter bool) syntax.Pos {
	s := a.Start(a.P)
	from := d.P
	if other != nil && other.P.Before(a.P) {
		from = other.P
	}
	at := func(q syntax.Pos) {
		if from.Before(q) && q.Before(s) {
			s = q
		}
	}
	for _, an := range d.Annotations {
		if an.Accessor || an.OnAccessor {
			at(an.P)
		}
	}
	for i, ws := range d.AccessorMods {
		if i < len(d.AccessorSets) && d.AccessorSets[i] == setter {
			for _, w := range ws {
				at(w.P)
			}
		}
	}
	return s
}

// propMembers appends the accessors of property p, which private says is
// declared private, and its field if it is public and named INSTANCE.
func (c *Checker) propMembers(out []jvmMember, p *types.VarSym, private bool, pos, getPos, setPos syntax.Pos) []jvmMember {
	ensureVar(p)
	if p.Composable || p.Type.K == types.Invalid {
		return out
	}
	if p.Name == "INSTANCE" && !private && (p.JvmField || p.Lateinit && !p.SetterPrivate) {
		if fd, ok := types.Desc(types.FieldType(p)); ok {
			out = append(out, jvmMember{sig: "field INSTANCE:" + fd, pos: pos, prop: p})
		}
	}
	if p.Private || p.JvmField || p.Const {
		return out
	}
	ctx, ok := types.ParamsDesc(p.Contexts)
	if !ok {
		return out
	}
	ctx = ctx[:len(ctx)-1]
	if gd, ok := types.Desc(types.GetterType(p)); ok {
		out = append(out, jvmMember{sig: types.GetterJVM(p) + ctx + ")" + gd, pos: getPos, prop: p, private: private, static: p.StaticGetter && p.Owner != nil && p.Owner.CompanionOf == nil})
	}
	if p.Mutable && !p.SetterPrivate {
		if fd, ok := types.ParamDesc(types.FieldType(p)); ok {
			out = append(out, jvmMember{sig: types.SetterJVM(p) + ctx + fd + ")V", pos: setPos, prop: p, setter: true, private: private,
				static: p.StaticSetter && p.Owner != nil && p.Owner.CompanionOf == nil})
		}
	}
	return out
}

// extPropMembers appends the accessors of extension property d.
func extPropMembers(out []jvmMember, d *syntax.PropDecl) []jvmMember {
	private := d.Visibility == syntax.Private
	get := d.Getter.Sym
	if desc := jvmDesc(get); desc != "" {
		out = append(out, jvmMember{sig: types.InstanceJVM(get) + desc, pos: accessorStart(d, d.Getter, d.Setter, false), fun: get, extProp: d.Name, private: private})
	}
	if set := get.ExtSetter; set != nil {
		pos := d.Start(d.P)
		if d.Setter != nil {
			pos = accessorStart(d, d.Setter, d.Getter, true)
		}
		if desc := jvmDesc(set); desc != "" {
			out = append(out, jvmMember{sig: types.InstanceJVM(set) + desc, pos: pos, fun: set, extProp: d.Name, setter: true,
				private: private || d.SetterVis == syntax.Private})
		}
	}
	return out
}

// funMembers appends function d of class cls (nil in a file facade), and
// the methods kotlinc adds for it: name$default, which takes the values
// of its parameters, a mask of those omitted and a marker, and the
// overloads of @JvmOverloads.
func (c *Checker) funMembers(out []jvmMember, d *syntax.FunDecl, cls *types.ClassSym) []jvmMember {
	f := d.Sym
	ensureFun(f)
	if f.Composable {
		return out
	}
	desc := jvmDesc(f)
	if desc == "" {
		return out
	}
	static := cls == nil || f.Static
	pos := d.Start(d.P)
	if f.CompanionBlock {
		// A companion block's static, which kotlinc reports at its fun
		// keyword, without annotations and modifiers.
		pos = d.P
	}
	out = append(out, jvmMember{sig: types.InstanceJVM(f) + desc, pos: pos, fun: f, static: static, private: d.Visibility == syntax.Private})
	versions := map[string]bool{}
	if !f.Abstract && (cls == nil || !cls.Interface && !cls.Value) {
		// The overloads of the older versions of @IntroducedAt.
		for _, l := range versionLevels(d.Params, nil) {
			g := *f
			g.Params = nil
			for i, p := range f.Params {
				if i >= len(l.Omitted) || !l.Omitted[i] {
					g.Params = append(g.Params, p)
				}
			}
			if desc := jvmDesc(&g); desc != "" {
				out = append(out, jvmMember{sig: types.InstanceJVM(f) + desc, pos: pos, static: static, synth: true})
				versions[desc] = true
			}
		}
	}
	var defaults []int
	for i, p := range d.Params {
		if p.Default != nil {
			defaults = append(defaults, i)
		}
	}
	if len(defaults) == 0 || cls != nil && (cls.Interface || cls.Value) || d.Override {
		return out
	}
	out = append(out, defaultsMember(f, cls, static, pos))
	if d.Find("", "JvmOverloads") == nil {
		return out
	}
	// Without each parameter with a default value and the ones after it
	// that have one.
	for n := len(defaults) - 1; n >= 0; n-- {
		g := *f
		g.Params = nil
		for i, p := range f.Params {
			if !containsInt(defaults[n:], i) {
				g.Params = append(g.Params, p)
			}
		}
		// Not one that a version's overload is, which kotlinc writes
		// instead (CONFLICT_VERSION_AND_JVM_OVERLOADS_ANNOTATION).
		if desc := jvmDesc(&g); desc != "" && !versions[desc] {
			out = append(out, jvmMember{sig: types.InstanceJVM(f) + desc, pos: pos, static: static, synth: true})
		}
	}
	return out
}

func containsInt(s []int, n int) bool {
	for _, x := range s {
		if x == n {
			return true
		}
	}
	return false
}

// defaultsMember returns the static method name$default of function f of
// class cls: it takes the instance first, unless f is static, then f's
// parameters, the masks of those omitted and a marker.
func defaultsMember(f *types.FunSym, cls *types.ClassSym, static bool, pos syntax.Pos) jvmMember {
	desc := jvmDesc(f)
	i := strings.IndexByte(desc, ')')
	if desc == "" || i < 0 {
		return jvmMember{}
	}
	var sb strings.Builder
	sb.WriteByte('(')
	if !static && cls != nil {
		sb.WriteString("L" + cls.Name + ";")
	}
	sb.WriteString(desc[1:i])
	sb.WriteString(strings.Repeat("I", types.MaskInts(types.DefaultBits(f))))
	sb.WriteString("Ljava/lang/Object;")
	sb.WriteString(desc[i:])
	return jvmMember{sig: types.InstanceJVM(f) + "$default" + sb.String(), pos: pos, static: true, synth: true}
}

// sameMember reports whether a and b, seen from a receiver of type this,
// are the same Kotlin member: of which one overrides the other, or both
// one of a third.
func (c *Checker) sameMember(this types.Type, a, b *jvmMember) bool {
	switch {
	case a.prop != nil && b.prop != nil:
		return a.prop.Name == b.prop.Name && a.setter == b.setter &&
			c.sameContextsIn(a.prop.Contexts, c.memberSubst(this, a.prop.Owner), b.prop.Contexts, c.memberSubst(this, b.prop.Owner))
	case a.prop != nil || b.prop != nil || a.fun == nil || b.fun == nil:
		return false
	case a.extProp != "" || b.extProp != "":
		return a.extProp == b.extProp && a.setter == b.setter && c.sameParams(this, a.fun, b.fun)
	}
	return a.fun.Name == b.fun.Name && c.sameParams(this, a.fun, b.fun)
}

// blockHides reports whether m, a function of a companion block of
// class this, has the Kotlin signature of g, an instance function the
// class inherits, which kotlinc takes for no clash: the static only
// hides it in the class's scope.
func (c *Checker) blockHides(this types.Type, m, g *jvmMember) bool {
	if !m.static || m.synth || m.fun == nil || !m.fun.CompanionBlock || g.fun == nil || g.prop != nil || m.fun.Name != g.fun.Name {
		return false
	}
	f := *m.fun
	f.Static = g.fun.Static
	return c.sameParams(this, &f, g.fun)
}

// overridesViaJava reports whether own function m of class cls overrides
// inherited function g through a Java method, which overrides both: Java
// ignores type parameters' bounds, so it may override g while m, whose
// bounds differ from g's, doesn't.
func (c *Checker) overridesViaJava(cls *types.ClassSym, m, g *jvmMember) bool {
	if m.fun == nil || g.fun == nil || m.fun.Name != g.fun.Name {
		return false
	}
	this := cls.This()
	for _, h := range c.overridden(cls, m.fun) {
		if h.Decl == nil && c.sameParams(this, h, g.fun) {
			return true
		}
	}
	return false
}

// javaNullabilityClash reports whether g and h, methods of the program's
// Java sources of which neither class inherits the other's, take a
// parameter that one annotates nullable and the other not-null: Kotlin
// sees two members.
func (c *Checker) javaNullabilityClash(g, h *jvmMember) bool {
	if g.fun == nil || h.fun == nil || g.via != nil || h.via != nil || len(g.fun.Params) != len(h.fun.Params) {
		return false
	}
	a, b := g.fun.Owner, h.fun.Owner
	if !c.u.ext.javaSource(a) || !c.u.ext.javaSource(b) || a.IsSubclassOf(b) || b.IsSubclassOf(a) {
		return false
	}
	for i, p := range g.fun.Params {
		q := h.fun.Params[i]
		if !p.Type.P && !q.Type.P && p.Type.N != q.Type.N {
			return true
		}
	}
	return false
}

// javaInherits reports whether a class of the program's Java sources
// among cls's supertypes inherits both a and b: their members' clash is
// that class's, which Java reports. A member of a itself or of b itself
// is no such member: a Java method of the JVM signature of an inherited
// member of other Kotlin types, foo(AtomicInteger) for foo(AtomicInt),
// doesn't override it, as Kotlin sees it.
func (c *Checker) javaInherits(cls, a, b *types.ClassSym) bool {
	if a == nil || b == nil {
		return false
	}
	found := false
	cls.Supertypes(func(s *types.ClassSym) bool {
		found = s != cls && s != a && s != b && c.u.ext.javaSource(s) && s.IsSubclassOf(a) && s.IsSubclassOf(b)
		return !found
	})
	return found
}

// joinedByJava reports whether own function m of class cls is no
// accidental override of inherited Java method g: it overrides g, or a
// member that a Java class among cls's supertypes inherits along with g,
// which Java joins, or nothing, which is reported instead.
func (c *Checker) joinedByJava(cls *types.ClassSym, m, g *jvmMember) bool {
	if m.fun == nil || g.fun == nil || g.via != nil || !c.u.ext.javaSource(g.fun.Owner) {
		return false
	}
	over := c.overridden(cls, m.fun)
	if fd, ok := m.fun.Decl.(*syntax.FunDecl); ok && fd.Override && len(over) == 0 {
		return true // it overrides nothing, which is reported instead
	}
	for _, h := range over {
		if h == g.fun || c.javaInherits(cls, h.Owner, g.fun.Owner) {
			return true
		}
	}
	return false
}

// inheritedMembers returns the JVM methods that class cls inherits from
// its supertypes declared in the program, but not by value classes: their
// instance methods, of each one's own erasure, as its bridges have them.
func (c *Checker) inheritedMembers(cls *types.ClassSym) []jvmMember {
	var out, java []jvmMember
	cls.JVMSupertypes(func(s *types.ClassSym) bool {
		if s == cls {
			return true
		}
		if s.External {
			if c.u.ext.javaSource(s) {
				java = append(java, c.javaMembers(cls, s)...)
			} else if s.FromKotlin {
				out = append(out, libInlineMembers(s)...)
			}
			return true
		}
		sd, ok := s.Decl.(*syntax.ClassDecl)
		if !ok || s.Value || sd.Expect {
			return true
		}
		for _, m := range c.classMembers(sd) {
			if !m.private && !m.field() && (m.fun != nil || m.prop != nil) {
				switch {
				case !m.static:
					out = append(out, m)
				case !s.Interface && (m.fun != nil && m.fun.CompanionBlock || m.prop != nil && m.prop.CompanionBlock):
					m.block = true
					out = append(out, m)
				}
			}
		}
		return true
	})
	if len(java) == 0 {
		return out
	}
	// A Java method that overrides Kotlin members is those members, as
	// Kotlin sees it, and they aren't inherited past it: copies of them
	// through the same Java method are one member, not a clash.
	overridden := map[int]bool{}
	var vias []jvmMember
	for _, jm := range java {
		// Nor is a Java method that another one below it overrides.
		if !jm.static && slices.ContainsFunc(java, func(k jvmMember) bool {
			return !k.static && k.sig == jm.sig && k.fun.Owner != jm.fun.Owner && k.fun.Owner.IsSubclassOf(jm.fun.Owner)
		}) {
			continue
		}
		found := false
		for i := range out {
			m := &out[i]
			owner := m.owner()
			if !jm.static && jm.sig == m.sig && owner != nil && jm.fun.Owner != owner && jm.fun.Owner.IsSubclassOf(owner) && !atomicMismatch(&jm, m) && !kjkVarClash(m) {
				overridden[i] = true
				v := *m
				v.via = jm.fun
				vias = append(vias, v)
				found = true
			}
		}
		if !found {
			vias = append(vias, jm)
		}
	}
	kept := out[:0]
	for i, m := range out {
		if !overridden[i] {
			kept = append(kept, m)
		}
	}
	return append(kept, vias...)
}

// kjkVarClash reports whether m is an accessor of a var with a value or
// default accessors, which a Java method overriding it isn't, to kotlinc
// (KT-66392): a Kotlin class inheriting both clashes, and one
// overriding the property overrides the Java method by accident. An
// abstract var's or a val's accessors are overridden in Java.
func kjkVarClash(m *jvmMember) bool {
	return m.prop != nil && m.prop.Mutable && !m.prop.Abstract && m.extProp == ""
}

// owner returns the class that declares m.
func (m *jvmMember) owner() *types.ClassSym {
	switch {
	case m.prop != nil:
		return m.prop.Owner
	case m.fun != nil:
		return m.fun.Owner
	}
	return nil
}

// javaMembers returns the JVM methods that class cls inherits from s, a
// class of the program's Java sources: its instance methods, and the
// static ones of a class, which the JVM sees as inherited too, but not
// those that are private or package-private in another package.
func (c *Checker) javaMembers(cls, s *types.ClassSym) []jvmMember {
	var out []jvmMember
	add := func(f *types.FunSym, static bool) {
		if f.Private || f.Owner != s || f.PackagePrivate && packageOf(s) != packageOf(cls) {
			return
		}
		if d := jvmDesc(f); d != "" {
			out = append(out, jvmMember{sig: f.JVM() + d, fun: f, static: static})
		}
	}
	for _, fs := range s.Methods {
		for _, f := range fs {
			add(f, false)
		}
	}
	if !s.Interface {
		for _, fs := range s.Statics {
			for _, f := range fs {
				add(f, true)
			}
		}
	}
	return out
}

// classClashes reports the JVM signature clashes of class d: its members'
// with each other's, with those it inherits that they don't override, and
// those of members it inherits from different supertypes.
func (c *Checker) classClashes(d *syntax.ClassDecl) {
	cls := d.Sym
	if cls == nil || d.Expect || d.Annotation {
		return
	}
	c.ctorClashes(d)
	if cls.Value {
		return
	}
	own := c.classMembers(d)
	if comp := cls.Companion; comp != nil && len(companionBlocks(d)) > 0 {
		// The static copies of the companion object's @JvmStatic
		// members, which clash with its companion blocks' statics.
		own = append(own, c.jvmStaticCopies(comp)...)
	}
	c.sameContainer(own)
	c.copiedFieldClashes(d)
	if c.bigArityFuns(cls) {
		c.errorf(d.P, "CONFLICTING_INHERITED_JVM_DECLARATIONS", "inherited platform declarations clash: class '%s' implements several function types with more than 22 parameters", cls.DisplayName())
	}
	inherited := c.inheritedMembers(cls)
	this := cls.This()
	ownSigs := map[string]bool{}
	ownCount := map[string]int{}
	for i := range own {
		ownCount[own[i].sig]++
	}
	defaultImpls := "" // the signature of a clash in DefaultImpls
	for i := range own {
		m := &own[i]
		ownSigs[m.sig] = true
		if m.private || m.field() {
			continue
		}
		if m.fun != nil && !m.accessor() && !m.static && !m.synth && c.mixedOverrideClash(cls, m) {
			continue
		}
		if !cls.Interface && !m.static && objectFinals[m.sig] {
			c.errorf(m.pos, "ACCIDENTAL_OVERRIDE", "accidental override: the following declarations have the same JVM signature (%s)", m.sig)
			continue
		}
		if ownCount[m.sig] > 1 {
			// Its own declarations clash: kotlinc reports only that
			// (CONFLICTING_JVM_DECLARATIONS), as for two delegated
			// members of the same signature.
			continue
		}
		for j := range inherited {
			g := &inherited[j]
			if g.block {
				// A superclass's companion block static: a static of the
				// class's blocks hides one of the same Kotlin signature,
				// and clashes with another, or with an overload kotlinc
				// adds.
				if g.sig == m.sig && m.static && (m.synth || !c.sameMember(this, m, g)) {
					c.errorf(m.pos, "ACCIDENTAL_OVERRIDE", "accidental override: the following declarations have the same JVM signature (%s)", m.sig)
					break
				}
				continue
			}
			if g.sig == m.sig && !g.static && c.blockHides(this, m, g) {
				continue
			}
			if g.sig == m.sig && (g.static || inlineMember(g) || !c.sameMember(this, m, g) && !c.overridesViaJava(cls, m, g) && !c.joinedByJava(cls, m, g)) {
				c.errorf(m.pos, "ACCIDENTAL_OVERRIDE", "accidental override: the following declarations have the same JVM signature (%s)", m.sig)
				if cls.Interface && withBody(m) && withBody(g) && defaultImpls == "" {
					defaultImpls = m.sig
				}
				break
			}
		}
	}
	if cls.Interface {
		// Members with bodies that clash clash again in the interface's
		// DefaultImpls class too, which kotlinc reports at the interface.
		seen := map[string]bool{}
		for i := range own {
			if m := &own[i]; withBody(m) && !m.private {
				if seen[m.sig] && defaultImpls == "" {
					defaultImpls = m.sig
				}
				seen[m.sig] = true
			}
		}
		if defaultImpls != "" {
			c.errorf(d.P, "CONFLICTING_JVM_DECLARATIONS", "platform declaration clash: the following declarations have the same JVM signature (%s)", defaultImpls)
		}
	}
	if comp := cls.Companion; comp != nil {
		c.jvmStaticClashes(comp, inherited, this)
	}
	// Members inherited from different supertypes, which the class
	// doesn't declare one of. As kotlinc's JVM backend, one that a member
	// of the class (declared or delegated) overrides with another
	// signature is that member's bridge there: a bridge and a member
	// inherited as it is don't clash, as the bridge overrides it, but two
	// bridges of different members do.
	bridgedBy := func(g *jvmMember) int {
		for k := range own {
			if o := &own[k]; o.sig != g.sig && !o.static && !o.private && !o.field() && c.sameMember(this, o, g) {
				return k
			}
		}
		return -1
	}
	for i := range inherited {
		g := &inherited[i]
		if ownSigs[g.sig] || g.static {
			continue
		}
		bg := bridgedBy(g)
		for j := i + 1; j < len(inherited); j++ {
			h := &inherited[j]
			if h.sig != g.sig || h.static {
				continue
			}
			if bh := bridgedBy(h); bg >= 0 || bh >= 0 {
				if bg >= 0 && bh >= 0 && bg != bh {
					c.errorf(d.P, "CONFLICTING_INHERITED_JVM_DECLARATIONS", "inherited platform declarations clash: the following declarations have the same JVM signature (%s)", g.sig)
					return
				}
				continue
			}
			if h.sig == g.sig && !h.static && !(g.via != nil && g.via == h.via) && !c.javaInherits(cls, g.owner(), h.owner()) && !(g.fun != nil && g.fun == h.fun || g.prop != nil && g.prop == h.prop && g.setter == h.setter) && (!c.sameMember(this, g, h) || c.javaNullabilityClash(g, h)) {
				c.errorf(d.P, "CONFLICTING_INHERITED_JVM_DECLARATIONS", "inherited platform declarations clash: the following declarations have the same JVM signature (%s)", g.sig)
				return
			}
		}
	}
}

// libInlineMembers returns the inline functions and inline property
// getters of s, a Kotlin class of the class path, that its subclasses
// inherit: an override of one is an accidental override (see
// inlineMember). Its other members aren't read here.
func libInlineMembers(s *types.ClassSym) []jvmMember {
	var out []jvmMember
	for _, fs := range s.Methods {
		for _, f := range fs {
			if f.Declared == nil || f.Private || f.Static || f.Ext || f.Owner != s {
				continue
			}
			if d := jvmDesc(f); d != "" {
				out = append(out, jvmMember{sig: types.InstanceJVM(f) + d, fun: f})
			}
		}
	}
	for _, p := range s.Props {
		if g := p.Getter; g != nil && g.Declared != nil && !g.Private && p.Owner == s {
			if d := jvmDesc(g); d != "" {
				out = append(out, jvmMember{sig: g.JVM() + d, prop: p})
			}
		}
	}
	slices.SortFunc(out, func(a, b jvmMember) int { return strings.Compare(a.sig, b.sig) })
	return out
}

// inlineMember reports whether inherited member m is an inline function
// or an inline property's accessor, the program's or the class path's.
// kotlinc's JVM backend takes one for a method that can't be overridden,
// which only a suppressed DECLARATION_CANT_BE_INLINED leaves open, so
// an override's method of its signature is an accidental override.
func inlineMember(m *jvmMember) bool {
	switch {
	case m.fun != nil:
		if d, ok := m.fun.Decl.(*syntax.FunDecl); ok {
			return d.Inline
		}
		return m.fun.Declared != nil
	case m.prop != nil:
		if d, ok := m.prop.Decl.(*syntax.PropDecl); ok {
			return d.Inline || !m.setter && d.InlineGetter || m.setter && d.InlineSetter
		}
		a := m.prop.Getter
		if m.setter {
			a = m.prop.Setter
		}
		return a != nil && a.Declared != nil
	}
	return false
}

// withBody reports whether interface member m, not static, has a body,
// which its DefaultImpls class has a static method for.
func withBody(m *jvmMember) bool {
	switch {
	case m.static || m.synth || m.field():
		return false
	case m.prop != nil:
		return !m.prop.Abstract
	case m.fun != nil:
		return !m.fun.Abstract
	}
	return false
}

// jvmStaticClashes reports the @JvmStatic functions of companion object
// comp whose static methods in its outer class, of type this, have the
// JVM signature of an instance method the outer class inherits.
func (c *Checker) jvmStaticClashes(comp *types.ClassSym, inherited []jvmMember, this types.Type) {
	cd, ok := comp.Decl.(*syntax.ClassDecl)
	if !ok {
		return
	}
	for _, m := range cd.Members {
		fd, ok := m.(*syntax.FunDecl)
		if !ok || fd.Sym == nil || fd.Find("", "JvmStatic") == nil || fd.Visibility == syntax.Private {
			continue
		}
		desc := jvmDesc(fd.Sym)
		if desc == "" {
			continue
		}
		sig := types.InstanceJVM(fd.Sym) + desc
		for _, g := range inherited {
			if g.sig == sig {
				// At its fun keyword: the static method that kotlinc adds to the
				// outer class starts there, without annotations and modifiers.
				c.errorf(fd.P, "ACCIDENTAL_OVERRIDE", "accidental override: the following declarations have the same JVM signature (%s)", sig)
				break
			}
		}
	}
}

// sameContainer reports the members of one class or file facade that
// have the same JVM signature.
func (c *Checker) sameContainer(ms []jvmMember) {
	seen := map[string]*jvmMember{}
	reported := map[*jvmMember]bool{}
	for i := range ms {
		m := &ms[i]
		if m.sig == "" {
			continue
		}
		first := seen[m.sig]
		if first == nil {
			seen[m.sig] = m
			continue
		}
		if m.fun != nil && first.fun != nil && c.u.conflicted[m.fun] && c.u.conflicted[first.fun] {
			continue // conflicting overloads, reported as such
		}
		// At every member of the group, as the backend reports it; a
		// method that kotlinc adds at the function it adds it for, or at
		// the class.
		sig := strings.TrimPrefix(m.sig, "field ")
		if !reported[first] && first.pos != m.pos {
			reported[first] = true
			c.errorf(first.pos, "CONFLICTING_JVM_DECLARATIONS", "platform declaration clash: the following declarations have the same JVM signature (%s)", sig)
		}
		c.errorf(m.pos, "CONFLICTING_JVM_DECLARATIONS", "platform declaration clash: the following declarations have the same JVM signature (%s)", sig)
	}
}

// copiedFieldClashes reports the fields of class d's companion object
// that kotlinc copies into d's class under a name that clashes: it renames
// the field of a companion property named as one of d's with $1, which a
// field of the companion may already have.
func (c *Checker) copiedFieldClashes(d *syntax.ClassDecl) {
	cls := d.Sym
	if cls.Companion == nil || cls.Interface {
		return
	}
	fields := func(ms []syntax.Decl) ([]*syntax.PropDecl, map[string]*syntax.PropDecl) {
		var list []*syntax.PropDecl
		byName := map[string]*syntax.PropDecl{}
		for _, m := range ms {
			if pd, ok := m.(*syntax.PropDecl); ok && pd.Sym != nil && pd.Recv == nil && pd.Sym.HasField() {
				list = append(list, pd)
				byName[pd.Name] = pd
			}
		}
		return list, byName
	}
	var comp *syntax.ClassDecl
	for _, m := range d.Members {
		if cd, ok := m.(*syntax.ClassDecl); ok && cd.Sym == cls.Companion {
			comp = cd
		}
	}
	if comp == nil {
		return
	}
	_, outer := fields(d.Members)
	list, inComp := fields(comp.Members)
	for _, pd := range list {
		o := outer[pd.Name]
		q := inComp[pd.Name+"$1"]
		if o == nil || q == nil {
			continue
		}
		fd, ok := types.Desc(types.FieldType(pd.Sym))
		if qd, qok := types.Desc(types.FieldType(q.Sym)); !ok || !qok || qd != fd {
			continue
		}
		sig := q.Name + fd
		c.errorf(q.P, "CONFLICTING_JVM_DECLARATIONS", "platform declaration clash: the following declarations have the same JVM signature (%s)", sig)
		c.errorf(o.P, "CONFLICTING_JVM_DECLARATIONS", "platform declaration clash: the following declarations have the same JVM signature (%s)", sig)
	}
}

// bigArityFuns reports whether class cls implements function types of
// more than one arity above 22: on the JVM, they are all FunctionN.
func (c *Checker) bigArityFuns(cls *types.ClassSym) bool {
	n := 0
	for _, s := range cls.Interfaces {
		if s.Func && !s.Suspend && !s.Composable && s.Name == "kotlin/jvm/functions/FunctionN" {
			n++
		}
	}
	return n > 1
}

// ctorClashes reports the constructors of class d that have the same JVM
// descriptor but not the same parameter types: one that takes a value
// class's instance takes its underlying value, and List<A> is List<B>.
func (c *Checker) ctorClashes(d *syntax.ClassDecl) {
	type ctor struct {
		f        *types.FunSym
		pos      syntax.Pos
		reported bool
	}
	seen := map[string]*ctor{}
	// The JVM descriptor's parameters start with an inner class's outer
	// instance, or an enum entry's name and ordinal.
	lead := ""
	switch cls := d.Sym; {
	case cls == nil:
	case cls.Inner && cls.Outer != nil:
		lead, _ = types.Desc(cls.Outer.This())
	case cls.Entries != nil:
		lead = "Ljava/lang/String;I"
	}
	full := func(desc string) string { return "(" + lead + desc[1:] }
	add := func(f *types.FunSym, pos syntax.Pos) {
		if f == nil {
			return
		}
		desc, ok := types.ParamsDesc(f.Params)
		if !ok {
			return
		}
		if g := seen[desc]; g != nil && len(g.f.Params) == len(f.Params) {
			for i, p := range f.Params {
				if !c.sameType(p.Type, g.f.Params[i].Type) {
					// At each of them, as the backend reports it.
					if !g.reported {
						g.reported = true
						c.errorf(g.pos, "CONFLICTING_JVM_DECLARATIONS", "platform declaration clash: the following declarations have the same JVM signature (<init>%sV)", full(desc))
					}
					c.errorf(pos, "CONFLICTING_JVM_DECLARATIONS", "platform declaration clash: the following declarations have the same JVM signature (<init>%sV)", full(desc))
					return
				}
			}
			return
		}
		seen[desc] = &ctor{f: f, pos: pos}
	}
	if d.HasPrimary {
		add(d.Ctor, d.P)
	}
	for _, sc := range d.Secondaries() {
		add(sc.Sym, sc.P)
	}
	// The overloads the code generator writes, which clash with a
	// constructor of their parameters' types, or with each other: those of
	// the older versions of @IntroducedAt, and of @JvmOverloads, which
	// kotlinc reports a clash of when they coincide (not a local class's,
	// which can't have the former, nor a value class's).
	if cls := d.Sym; cls == nil || cls.Value || cls.Local || cls.Anonymous {
		return
	}
	msg := "platform declaration clash: the following declarations have the same JVM signature (<init>%sV)"
	overload := func(f *types.FunSym, omitted func(i int) bool, pos syntax.Pos) {
		var kept []*types.VarSym
		for i, p := range f.Params {
			if !omitted(i) {
				kept = append(kept, p)
			}
		}
		desc, ok := types.ParamsDesc(kept)
		if !ok {
			return
		}
		g := seen[desc]
		if g == nil {
			seen[desc] = &ctor{f: f, pos: pos}
			return
		}
		if !g.reported {
			g.reported = true
			c.errorf(g.pos, "CONFLICTING_JVM_DECLARATIONS", msg, full(desc))
		}
		if g.pos != pos {
			c.errorf(pos, "CONFLICTING_JVM_DECLARATIONS", msg, full(desc))
		}
	}
	wrappers := func(f *types.FunSym, ps []*syntax.Param, cps []*syntax.CtorParam, pos syntax.Pos) {
		if f == nil || len(ps) != len(f.Params) {
			return
		}
		for _, l := range versionLevels(ps, cps) {
			overload(f, func(i int) bool { return l.Omitted[i] }, pos)
		}
	}
	// Without each parameter with a default value and the ones after it
	// that have one, as funMembers.
	jvmOverloads := func(m *syntax.Modifiers, f *types.FunSym, ps []*syntax.Param, pos syntax.Pos) {
		if f == nil || len(ps) != len(f.Params) || m.Find("", "JvmOverloads") == nil {
			return
		}
		var defaults []int
		for i, p := range ps {
			if p.Default != nil {
				defaults = append(defaults, i)
			}
		}
		for n := len(defaults) - 1; n >= 0; n-- {
			overload(f, func(i int) bool { return containsInt(defaults[n:], i) }, pos)
		}
	}
	var primary []*syntax.Param
	if d.HasPrimary {
		primary = make([]*syntax.Param, len(d.CtorParams))
		for i, cp := range d.CtorParams {
			primary[i] = &cp.Param
		}
		wrappers(d.Ctor, primary, d.CtorParams, d.P)
	}
	for _, sc := range d.Secondaries() {
		wrappers(sc.Sym, sc.Params, nil, sc.P)
	}
	if d.HasPrimary {
		jvmOverloads(&d.CtorMods, d.Ctor, primary, d.P)
	}
	for _, sc := range d.Secondaries() {
		jvmOverloads(&sc.Modifiers, sc.Sym, sc.Params, sc.P)
	}
	c.markerCtorClashes(d, lead)
}

// markerCtorClashes reports the constructors of class d that take value
// classes and whose public synthetic constructors, which take the
// underlying values and an unused DefaultConstructorMarker last, have the
// same JVM signature: kotlinc reports it once, at the class. lead is what
// the descriptors take first, as in ctorClashes.
func (c *Checker) markerCtorClashes(d *syntax.ClassDecl, lead string) {
	fs := []*types.FunSym{}
	if d.HasPrimary {
		fs = append(fs, d.Ctor)
	}
	for _, sc := range d.Secondaries() {
		fs = append(fs, sc.Sym)
	}
	seen := map[string]bool{}
	for _, f := range fs {
		// Of a private constructor of a final class, kotlinc writes the
		// marker constructor only for another class's calls.
		if f == nil || f.Private && d.Sym.Final || !slices.ContainsFunc(f.Params, func(p *types.VarSym) bool { return types.Mangles(p.Type) }) {
			continue
		}
		desc, ok := types.ParamsDesc(f.Params)
		if !ok {
			continue
		}
		sig := "<init>(" + lead + desc[1:len(desc)-1] + "Lkotlin/jvm/internal/DefaultConstructorMarker;)V"
		if seen[sig] {
			pos := d.NameP
			if pos.Line == 0 {
				pos = d.P
			}
			c.errorf(pos, "CONFLICTING_JVM_DECLARATIONS", "platform declaration clash: the following declarations have the same JVM signature (%s)", sig)
			return
		}
		seen[sig] = true
	}
}

// jvmDesc returns f's method descriptor, as memberDesc does, or "" if any
// of its receiver, context parameters or parameters has no JVM type, as
// one whose class is unresolved: memberDesc then leaves the receiver or
// contexts out, and a descriptor without them could clash with another.
func jvmDesc(f *types.FunSym) string {
	if f.Desc == "" {
		if _, ok := types.ParamsDesc(f.Contexts); !ok {
			return ""
		}
		if f.Ext {
			if _, ok := types.ParamDesc(f.Recv); !ok {
				return ""
			}
		}
	}
	return memberDesc(f)
}

// erasedCollectionMethod reports whether f, a Java method, implements a
// member of Kotlin's collections that takes an element or a key with a
// parameter of type Object, which Kotlin sees as of that type:
// contains(Object) of a Java class that implements Collection<String> is
// its contains(String!) (see mapCollectionMembers).
func erasedCollectionMethod(f *types.FunSym) bool {
	switch f.Name {
	case "contains", "remove", "indexOf", "lastIndexOf", "containsKey", "containsValue", "get":
	default:
		return false
	}
	return len(f.Params) == 1 && f.Params[0].Type.K != types.Any && strings.HasPrefix(jvmDesc(f), "(Ljava/lang/Object;)")
}

// mixedOverrideClash reports whether own function m of class cls, an
// override, overrides both a method of the program's Java sources and an
// open one of another JVM signature that implements the same member of a
// Kotlin built-in type, which it reports: KA's contains(x: String) of
// class KA : A(), for a Java class A implements Collection<String> with
// contains(String) and contains(Object), or a get(index: Int) of a
// CharSequence's with get(int) and charAt(int). kotlinc compiles one
// method for both, which the JVM sees as overriding only one.
func (c *Checker) mixedOverrideClash(cls *types.ClassSym, m *jvmMember) bool {
	f := m.fun
	if fd, ok := f.Decl.(*syntax.FunDecl); !ok || !fd.Override || cls.Interface {
		return false
	}
	java := func(g *types.FunSym) bool {
		return g.Decl == nil && !g.Static && !g.Private && g.Owner != nil && c.u.ext.javaSource(g.Owner)
	}
	var plain, special *types.FunSym
	kind := "a function with erased parameters"
	for _, g := range c.overridden(cls, f) {
		switch {
		case !java(g):
		case erasedCollectionMethod(g):
			if !g.Final {
				special = g
			}
		case plain == nil:
			plain = g
		}
	}
	if plain == nil {
		return false
	}
	if special == nil {
		// The Java method of another name that implements f's member:
		// CharSequence's get is charAt, MutableList's removeAt remove.
		name, base, desc := "", "", ""
		switch {
		case len(f.Params) != 1 || f.Params[0].Type != types.IntType:
		case f.Name == "get":
			name, base, desc = "charAt", charSequence, "(I)C"
		case f.Name == "removeAt":
			name, base, desc = "remove", "java/util/List", "(I)"
		}
		if name == "" {
			return false
		}
		cls.Supertypes(func(s *types.ClassSym) bool {
			if s == cls || !c.u.ext.javaSource(s) || !c.isSubclassOf(s, base) {
				return true
			}
			for _, g := range s.Methods[name] {
				if java(g) && !g.Final && g.Owner == s && strings.HasPrefix(jvmDesc(g), desc) {
					special = g
				}
			}
			return special == nil
		})
		kind = "a renamed function"
	}
	if special == nil || special.JVM()+jvmDesc(special) == plain.JVM()+jvmDesc(plain) {
		return false
	}
	c.errorf(m.pos, "ACCIDENTAL_OVERRIDE_CLASH_BY_JVM_SIGNATURE", "this function accidentally overrides both '%s' defined in '%s' and %s '%s' defined in '%s' from JVM point of view because of mixed Java/Kotlin hierarchy",
		plain.Name, plain.Owner.DisplayName(), kind, special.Name, special.Owner.DisplayName())
	return true
}

// jvmStaticCopies returns the static methods that companion object comp's
// @JvmStatic functions and properties add to its outer class.
func (c *Checker) jvmStaticCopies(comp *types.ClassSym) []jvmMember {
	cd, ok := comp.Decl.(*syntax.ClassDecl)
	if !ok {
		return nil
	}
	var out []jvmMember
	for _, m := range cd.Members {
		n := len(out)
		switch m := m.(type) {
		case *syntax.FunDecl:
			if m.Sym != nil && m.Find("", "JvmStatic") != nil && m.Visibility != syntax.Private {
				out = c.funMembers(out, m, comp)
			}
		case *syntax.PropDecl:
			if m.Sym != nil && m.Recv == nil && m.Find("", "JvmStatic") != nil && m.Visibility != syntax.Private {
				pos, gp, sp := propPositions(m)
				pos, gp, sp = keywordPositions(m, pos, gp, sp)
				out = c.propMembers(out, m.Sym, false, pos, gp, sp)
			}
		}
		for i := n; i < len(out); i++ {
			out[i].static = true
			if fd, ok := m.(*syntax.FunDecl); ok {
				// At its fun keyword, as the static copy starts there.
				out[i].pos = fd.P
			}
		}
	}
	return out
}
