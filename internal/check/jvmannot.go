package check

import (
	"cmp"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The JVM annotations of kotlin.jvm have rules of their own, which
// kotlinc's JVM checkers enforce: where @JvmOverloads, @JvmStatic,
// @Synchronized, @JvmSynthetic and @Strictfp can be written, which names
// @JvmName gives, and which packages @JvmPackageName does. jvmAnnotation
// checks those of one annotation by where it is written, and
// jvmMemberAnnotations those that depend on the declaration's class.

// jvmAnnotation checks annotation a, of class cls, written on site.
func (c *Checker) jvmAnnotation(a *syntax.Annotation, cls *types.ClassSym, site annotSite) {
	if !strings.HasPrefix(cls.Name, "kotlin/jvm/") {
		return
	}
	switch strings.TrimPrefix(cls.Name, "kotlin/jvm/") {
	case "JvmName":
		if s, ok := a.Str("name"); ok && !validJvmName(s) {
			c.errorf(a.P, "ILLEGAL_JVM_NAME", "illegal JVM name")
		}
		if site == localFunSite {
			c.errorf(a.P, "INAPPLICABLE_JVM_NAME", inapplicableJvmName)
		}
	case "JvmPackageName":
		if s, ok := a.Str("name"); ok && site == fileSite {
			c.jvmPackageName(a, s)
		}
		// kc doesn't check the arguments of this internal annotation as
		// an expression; a package's name isn't one.
		if arg := a.Arg(0, "name"); arg != nil && len(arg.Toks) == 1 && arg.Toks[0].Kind == syntax.IDENT {
			if name := arg.Toks[0].Text; !c.isVar(name) && (c.u.isPackage(name) || c.u.ext.hasPackageTree(name)) {
				c.errorf(arg.Toks[0].Pos, "EXPRESSION_EXPECTED_PACKAGE_FOUND", "expression expected, but package name found")
			}
		}
	case "Strictfp":
		if site.kind == siteClass || site == objectExprSite {
			c.errorf(a.P, "STRICTFP_ON_CLASS", "'@Strictfp' annotation on classes is unsupported yet")
		}
	case "JvmOverloads":
		if site == localFunSite {
			c.errorf(a.P, "OVERLOADS_LOCAL", "'@JvmOverloads' annotation cannot be used on local declarations")
		}
	case "JvmExposeBoxed":
		if name, pos, named := exposedName(a); named {
			if site.kind == siteClass || site.kind == siteCtor {
				c.errorf(pos, "INAPPLICABLE_JVM_EXPOSE_BOXED_WITH_NAME", "'@JvmExposeBoxed' with name is applicable only to functions, getters and setters")
			}
			if name != "" && !validJvmName(name) {
				c.errorf(pos, "ILLEGAL_JVM_NAME", "illegal JVM name")
			} else if name != "" {
				c.exposeBoxedJavaName(name, pos)
			}
		}
		if site == localFunSite {
			c.errorf(a.P, "JVM_EXPOSE_BOXED_CANNOT_EXPOSE_LOCALS", "'@JvmExposeBoxed' cannot expose local functions")
		}
	case "JvmStatic":
		if site == localFunSite {
			c.errorf(a.P, "JVM_STATIC_NOT_IN_OBJECT_OR_COMPANION", "only members in named objects and companion objects can be annotated with '@JvmStatic'")
		}
	}
}

// validJvmName reports whether s can name a method or a class on the
// JVM: it isn't empty, and has none of the characters the class file
// format reserves.
func validJvmName(s string) bool {
	return s != "" && !strings.ContainsAny(s, ".;[/<>\\")
}

// jvmPackageName checks name, the value of @file:JvmPackageName a.
func (c *Checker) jvmPackageName(a *syntax.Annotation, name string) {
	switch {
	case name == "":
		c.errorf(a.P, "JVM_PACKAGE_NAME_CANNOT_BE_EMPTY", "'@JvmPackageName' annotation value cannot be empty")
		return
	case !validPackageName(name):
		c.errorf(a.P, "JVM_PACKAGE_NAME_MUST_BE_VALID_NAME", "'@JvmPackageName' annotation value must be a valid dot-qualified name of a package")
		return
	}
	if c.file != nil {
		for _, d := range c.file.Decls {
			if _, ok := d.(*syntax.ClassDecl); ok {
				// kotlinc's "is not supported for files with class
				// declarations", reworded: kc's "not supported" are
				// features it lacks.
				c.errorf(a.P, "JVM_PACKAGE_NAME_NOT_SUPPORTED_IN_FILES_WITH_CLASSES", "'@JvmPackageName' annotation cannot be used in files with class declarations")
				return
			}
		}
	}
}

// validPackageName reports whether s is a dot-qualified name of Java
// identifiers.
func validPackageName(s string) bool {
	for _, part := range strings.Split(s, ".") {
		if part == "" {
			return false
		}
		for i, r := range part {
			letter := r == '_' || r == '$' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r > 0x7f
			if !letter && (i == 0 || r < '0' || r > '9') {
				return false
			}
		}
	}
	return true
}

// inapplicableJvmName is the message of INAPPLICABLE_JVM_NAME.
const inapplicableJvmName = "'@JvmName' annotation is not applicable to this declaration"

// renamesVirtual reports whether @JvmName can't rename a function of
// owner with modifiers m (INAPPLICABLE_JVM_NAME): an override, or one
// that can be overridden, whose overrides would keep the JVM name it
// overrides.
func renamesVirtual(m syntax.Modifiers, owner *types.ClassSym) bool {
	return owner != nil && m.Override || overridable(m, owner)
}

// overridable reports whether a member of owner with modifiers m can be
// overridden, as a property's accessors, which kotlinc checks for
// INAPPLICABLE_JVM_NAME, can be: they aren't overrides themselves.
func overridable(m syntax.Modifiers, owner *types.ClassSym) bool {
	if owner == nil || m.Visibility == syntax.Private || owner.Final && !owner.Interface {
		return false
	}
	return owner.Interface || m.Open || m.Abstract || m.Override && !m.Final
}

// jvmMemberAnnotations checks the JVM annotations of declaration d, in
// class owner (nil at top level), that depend on what owner is.
func (c *Checker) jvmMemberAnnotations(d syntax.Decl, owner *types.ClassSym) {
	c.jvmNameInValueClass(d, owner)
	switch d := d.(type) {
	case *syntax.SecondaryCtor:
		if owner != nil && !owner.Annotation {
			c.overloads(&d.Modifiers, owner, slices.ContainsFunc(d.Params, func(p *syntax.Param) bool { return p.Default != nil }))
		}
	case *syntax.FunDecl:
		c.overloads(&d.Modifiers, owner, slices.ContainsFunc(d.Params, func(p *syntax.Param) bool { return p.Default != nil }))
		c.synchronized(&d.Modifiers, owner, "", d.Inline, d.Suspend)
		if a := d.Find("", "JvmName"); a != nil && d.AccessorOf == nil && renamesVirtual(d.Modifiers, owner) {
			c.errorf(a.P, "INAPPLICABLE_JVM_NAME", inapplicableJvmName)
		}
	case *syntax.PropDecl:
		if overridable(d.Modifiers, owner) {
			for _, a := range []*syntax.Annotation{d.Find("get", "JvmName"), d.Find("set", "JvmName")} {
				if a != nil {
					c.errorf(a.P, "INAPPLICABLE_JVM_NAME", inapplicableJvmName)
				}
			}
			for _, acc := range []*syntax.FunDecl{d.Getter, d.Setter} {
				if acc == nil {
					continue
				}
				if a := acc.Find("", "JvmName"); a != nil {
					c.errorf(a.P, "INAPPLICABLE_JVM_NAME", inapplicableJvmName)
				}
			}
		}
		for i, acc := range []*syntax.FunDecl{d.Getter, d.Setter} {
			if acc != nil {
				c.synchronized(&acc.Modifiers, owner, "", d.Inline || acc.Inline || i == 0 && d.InlineGetter || i == 1 && d.InlineSetter, false)
			}
		}
		c.accessorOverloads(&d.Modifiers, owner)
		c.synchronized(&d.Modifiers, owner, "get", d.Inline || d.InlineGetter, false)
		c.synchronized(&d.Modifiers, owner, "set", d.Inline || d.InlineSetter, false)
		c.jvmFieldApplicable(d, owner)
		if d.Field != nil {
			if a := d.Find("delegate", "JvmSynthetic"); a != nil {
				c.errorf(a.P, "JVM_SYNTHETIC_ON_DELEGATE", "'@JvmSynthetic' annotation cannot be used on delegated properties")
			}
		}
	case *syntax.ClassDecl:
		if a := d.CtorMods.Find("", "JvmOverloads"); a != nil && d.Annotation {
			c.errorf(a.P, "OVERLOADS_ANNOTATION_CLASS_CONSTRUCTOR_ERROR", "'@JvmOverloads' annotation cannot be used on constructors of annotation classes")
		} else if a != nil && d.Sym != nil && !localClass(d.Sym) {
			c.uselessOverloads(a, &d.CtorMods, slices.ContainsFunc(d.CtorParams, func(p *syntax.CtorParam) bool { return p.Default != nil }))
		}
		for _, cp := range d.CtorParams {
			// On the property or its accessors (@get:JvmStatic), as kotlinc
			// reports it of an accessor of a class's member too.
			for _, target := range []string{"", "get", "set"} {
				if a := cp.Modifiers.Find(target, "JvmStatic"); a != nil && cp.IsProp {
					c.errorf(a.P, "JVM_STATIC_NOT_IN_OBJECT_OR_COMPANION", "only members in named objects and companion objects can be annotated with '@JvmStatic'")
				}
			}
			if cp.IsProp {
				c.accessorOverloads(&cp.Modifiers, owner)
			}
			if a := cp.Modifiers.Find("", "JvmField"); a != nil && cp.IsProp && cp.PropSym != nil {
				switch {
				case cp.Visibility == syntax.Private:
					c.errorf(a.P, "INAPPLICABLE_JVM_FIELD", "JvmField has no effect on a private property")
				case cp.Open || cp.Override:
					c.errorf(a.P, "INAPPLICABLE_JVM_FIELD", "JvmField cannot be applied to a property that overrides some other property or can be overridden")
				case c.valueClassType(cp.PropSym.Type):
					c.errorf(a.P, "INAPPLICABLE_JVM_FIELD", "JvmField cannot be applied to a property of an inline class type")
				}
			}
		}
	}
}

// jvmFieldApplicable checks where property d, in class owner (nil at top
// level), is annotated @JvmField, which needs a field it can make public:
// one of a final property with default accessors, not delegated, const or
// lateinit, of a type that isn't a value class.
func (c *Checker) jvmFieldApplicable(d *syntax.PropDecl, owner *types.ClassSym) {
	a := d.Find("", "JvmField")
	if a == nil {
		if a = d.Find("delegate", "JvmField"); a == nil {
			return
		}
	}
	inapplicable := func(why string) { c.errorf(a.P, "INAPPLICABLE_JVM_FIELD", "JvmField %s", why) }
	const ifaceFields = "could be applied only if all interface companion properties are 'public final val' with '@JvmField' annotation"
	// A companion block's property, a static field of its class, also
	// in an interface.
	blk := d.Sym != nil && d.Sym.CompanionBlock
	if blk && owner != nil && owner.Interface {
		defer func() {
			if !c.interfaceCompanionFields(owner) {
				inapplicable(ifaceFields)
			}
		}()
	}
	switch {
	case d.Field != nil:
		inapplicable("cannot be applied to a delegated property")
	case d.Abstract || owner != nil && owner.Interface && !blk || d.Sym != nil && !d.Sym.HasField():
		if a.Target != "" {
			// Without one, it's reported as any annotation of fields is
			// on a property without one, by annotationTarget.
			c.errorf(a.P, "WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET", "this annotation is not applicable to target 'member property without backing field'")
		}
	case d.Const:
		inapplicable("cannot be applied to a const property")
	case d.Lateinit:
		inapplicable("cannot be applied to a lateinit property")
	case d.Visibility == syntax.Private:
		inapplicable("has no effect on a private property")
	case d.Open || d.Override:
		inapplicable("cannot be applied to a property that overrides some other property or can be overridden")
	case d.Getter != nil || d.Setter != nil || d.AccessorP.Line != 0:
		inapplicable("cannot be applied to a property with a custom accessor")
	case owner != nil && owner.CompanionOf != nil && owner.CompanionOf.Annotation:
		inapplicable("cannot be applied to a property of a companion object of an annotation class")
	case owner != nil && owner.CompanionOf != nil && owner.CompanionOf.Interface && !c.interfaceCompanionFields(owner.CompanionOf):
		inapplicable(ifaceFields)
	case d.Sym != nil && c.valueClassType(d.Sym.Type):
		inapplicable("cannot be applied to a property of an inline class type")
	}
}

// interfaceCompanionFields reports whether every property of interface
// iface's companion object and companion blocks is a public final val
// with @JvmField, as kotlinc requires of any of them to be a field.
func (c *Checker) interfaceCompanionFields(iface *types.ClassSym) bool {
	var members []syntax.Decl
	if comp := iface.Companion; comp != nil {
		if cd, ok := comp.Decl.(*syntax.ClassDecl); ok {
			members = append(members, cd.Members...)
		}
	}
	if id, ok := iface.Decl.(*syntax.ClassDecl); ok {
		for _, b := range companionBlocks(id) {
			members = append(members, b.Members...)
		}
	}
	for _, m := range members {
		if pd, ok := m.(*syntax.PropDecl); ok && (pd.Mutable || pd.Visibility != syntax.Public || pd.Open || pd.Find("", "JvmField") == nil) {
			return false
		}
	}
	return true
}

// valueClassType reports whether t is a value class's type, which a
// @JvmField can't expose: its field holds the underlying value.
func (c *Checker) valueClassType(t types.Type) bool {
	t = t.Flex()
	return t.K == types.Class && t.C != nil && !t.N && ensured(t.C).Value
}

// overloads checks the @JvmOverloads of a function or a secondary
// constructor of owner (nil at top level) with modifiers m, one of whose
// parameters has a default value if defaults is set.
func (c *Checker) overloads(m *syntax.Modifiers, owner *types.ClassSym, defaults bool) {
	a := m.Find("", "JvmOverloads")
	if a == nil {
		return
	}
	switch {
	case owner == nil:
		c.uselessOverloads(a, m, defaults)
	case owner.Interface:
		c.errorf(a.P, "OVERLOADS_INTERFACE", "'@JvmOverloads' annotation cannot be used on interface methods")
	case m.Abstract:
		c.errorf(a.P, "OVERLOADS_ABSTRACT", "'@JvmOverloads' annotation cannot be used on abstract methods")
	case localClass(owner):
		c.errorf(a.P, "OVERLOADS_LOCAL", "'@JvmOverloads' annotation cannot be used on local declarations")
	default:
		c.uselessOverloads(a, m, defaults)
	}
}

// accessorOverloads checks the @get:JvmOverloads and @set:JvmOverloads
// of a property of owner with modifiers m, as kotlinc's
// FirJvmOverloadsChecker, which checks accessors as functions: those of
// an interface's, an abstract or a local class's property are its errors
// (annotationsOnUseSiteTargets.kt), with the annotation's target's;
// others add no overloads, as an accessor's parameters have no default
// values.
func (c *Checker) accessorOverloads(m *syntax.Modifiers, owner *types.ClassSym) {
	for _, target := range []string{"get", "set"} {
		a := m.Find(target, "JvmOverloads")
		switch {
		case a == nil:
		case owner != nil && owner.Interface:
			c.errorf(a.P, "OVERLOADS_INTERFACE", "'@JvmOverloads' annotation cannot be used on interface methods")
		case m.Abstract:
			c.errorf(a.P, "OVERLOADS_ABSTRACT", "'@JvmOverloads' annotation cannot be used on abstract methods")
		case owner != nil && localClass(owner):
			c.errorf(a.P, "OVERLOADS_LOCAL", "'@JvmOverloads' annotation cannot be used on local declarations")
		default:
			c.uselessOverloads(a, m, false)
		}
	}
}

// uselessOverloads warns of @JvmOverloads annotation a, of a declaration
// with modifiers m, that adds no overloads: a private declaration's, and
// that of one without default values.
func (c *Checker) uselessOverloads(a *syntax.Annotation, m *syntax.Modifiers, defaults bool) {
	switch {
	case m.Visibility == syntax.Private:
		c.warnf(a.P, "OVERLOADS_PRIVATE", "'@JvmOverloads' annotation has no effect on private declarations")
	case !defaults:
		c.warnf(a.P, "OVERLOADS_WITHOUT_DEFAULT_ARGUMENTS", "'@JvmOverloads' annotation has no effect for methods without default arguments")
	}
}

// synchronized checks the @Synchronized, with use-site target target, of
// a function or accessor of owner (nil at top level or in a block) with
// modifiers m, inline if it is inline or an inline property's accessor,
// suspend if it is a suspend function, as kotlinc's
// FirSynchronizedAnnotationChecker does: it reports the first of these.
func (c *Checker) synchronized(m *syntax.Modifiers, owner *types.ClassSym, target string, inline, suspend bool) {
	a := m.Find(target, "Synchronized")
	if a == nil {
		return
	}
	switch {
	case inline:
		// SYNCHRONIZED_ON_INLINE: an inline function's body is copied
		// into its callers without the lock.
		c.warnf(a.P, "SYNCHRONIZED_ON_INLINE", "'@Synchronized' annotation has no effect on inline functions")
	case suspend:
		// A suspend function may resume on another thread, which
		// can't release the monitor.
		c.errorf(a.P, "SYNCHRONIZED_ON_SUSPEND_ERROR", synchronizedOnSuspend)
	case owner == nil:
	case owner.Annotation:
		c.errorf(a.P, "SYNCHRONIZED_IN_ANNOTATION_ERROR", "'@Synchronized' annotation cannot be used on annotation parameters")
	case owner.Interface:
		c.errorf(a.P, "SYNCHRONIZED_IN_INTERFACE", "'@Synchronized' annotation cannot be used on interface members")
	case owner.Value:
		// Its methods are static ones, on the unboxed value.
		c.errorf(a.P, "SYNCHRONIZED_ON_VALUE_CLASS_ERROR", "'@Synchronized' annotation has no effect on value classes")
	case m.Abstract:
		c.errorf(a.P, "SYNCHRONIZED_ON_ABSTRACT", "'@Synchronized' annotation cannot be used on abstract functions")
	}
}

// synchronizedOnSuspend is kotlinc's SYNCHRONIZED_ON_SUSPEND_ERROR.
const synchronizedOnSuspend = "'@Synchronized' annotation is not applicable to 'suspend' functions and lambdas"

// synchronizedLambda reports @Synchronized, among annotations as, on a
// suspend lambda l, as kotlinc does (SYNCHRONIZED_ON_SUSPEND_ERROR).
func (c *Checker) synchronizedLambda(l *syntax.Lambda, as []syntax.Annotation) {
	if !l.Suspend && !l.SuspendMod {
		return
	}
	if a := c.findAnnotation(as, "", "Synchronized", "kotlin/jvm/Synchronized"); a != nil {
		n := len(c.errs)
		c.errorf(a.P, "SYNCHRONIZED_ON_SUSPEND_ERROR", synchronizedOnSuspend)
		c.dropRepeatedErrors(n)
	}
}

// volatile checks the @Volatile among the annotations as of a property,
// mutable or not, delegated or not, as kotlinc does: Java's volatile
// fields are mutable ones (VOLATILE_ON_VALUE), and a delegated property
// has none of its own (VOLATILE_ON_DELEGATE). @field: and @delegate:
// ones count.
func (c *Checker) volatile(as []syntax.Annotation, mutable, delegated bool) {
	for i := range as {
		a := &as[i]
		if a.Target != "" && a.Target != "field" && a.Target != "delegate" {
			continue
		}
		if cls := cmp.Or(a.Class, a.Source); cls == nil || cls.Name != "kotlin/jvm/Volatile" {
			continue
		}
		if delegated {
			c.errorf(a.P, "VOLATILE_ON_DELEGATE", "'@Volatile' annotation cannot be used on delegated properties")
		}
		if !mutable {
			c.errorf(a.P, "VOLATILE_ON_VALUE", "'@Volatile' annotation cannot be used on immutable properties")
		}
	}
}

// projectedAnnotationParams reports the parameters of annotation class d
// whose array types have projected type arguments, as Array<out A>.
func (c *Checker) projectedAnnotationParams(d *syntax.ClassDecl) {
	for _, cp := range d.CtorParams {
		t := cp.Type
		if t == nil || t.Name != "Array" && t.Name != "kotlin.Array" {
			continue
		}
		for _, arg := range t.Args {
			if arg.Variance == types.Out || arg.Variance == types.In {
				c.errorf(t.P, "PROJECTION_IN_TYPE_OF_ANNOTATION_MEMBER_ERROR", "projections are not allowed in types of annotation members")
				break
			}
		}
	}
}

// multifileSynthetic reports the parts of a multi-file class that aren't
// annotated @file:JvmSynthetic when another part is, as kotlinc's
// NOT_ALL_MULTIFILE_CLASS_PARTS_ARE_JVM_SYNTHETIC: the facade is either
// synthetic or not.
func multifileSynthetic(checkers []*Checker) {
	synthetic := map[string]bool{}
	for _, c := range checkers {
		if f := c.file; f.Part != "" && fileAnnotation(f, "JvmSynthetic") != nil {
			synthetic[f.Facade] = true
		}
	}
	for _, c := range checkers {
		f := c.file
		if f.Part == "" || !synthetic[f.Facade] || fileAnnotation(f, "JvmSynthetic") != nil {
			continue
		}
		if a := fileAnnotation(f, "JvmMultifileClass"); a != nil {
			c.errorf(a.P, "NOT_ALL_MULTIFILE_CLASS_PARTS_ARE_JVM_SYNTHETIC", "not all parts of the multi-file class are annotated @JvmSynthetic")
		}
	}
}

// fileAnnotation returns file f's annotation of simple name name, or nil.
func fileAnnotation(f *syntax.File, name string) *syntax.Annotation {
	for i := range f.Annotations {
		if a := &f.Annotations[i]; a.Is(name) {
			return a
		}
	}
	return nil
}

// exposeBoxed checks @JvmExposeBoxed on the declarations among ds, in
// class owner (nil at top level), as kotlinc's FirJvmExposeBoxedChecker
// does: a private declaration, or one in a private class if outer, can't
// have it, as Java can't call it; nor can an interface, or an open,
// abstract, synthetic, suspend or reified function; and a function whose
// boxed form would clash with it needs a name of its own.
//
// It also records, on their symbols, the declarations @JvmExposeBoxed
// exposes (see exposure): those it annotates, and those of a class it
// annotates, if propagated, as all are with -Xjvm-expose-boxed.
func (c *Checker) exposeBoxed(ds []syntax.Decl, owner *types.ClassSym, outer, propagated bool) {
	report := func(as []syntax.Annotation, private bool, target string) {
		if !private {
			return
		}
		for _, a := range as {
			if a.Is("JvmExposeBoxed") && a.Target == target {
				c.errorf(a.P, "JVM_EXPOSE_BOXED_CANNOT_EXPOSE_PRIVATE", "'@JvmExposeBoxed' cannot be applied to a private declaration")
			}
		}
	}
	for _, d := range ds {
		switch d := d.(type) {
		case *syntax.FunDecl:
			report(d.Annotations, outer || d.Visibility == syntax.Private, "")
			if d.Sym == nil {
				continue
			}
			a := d.Find("", "JvmExposeBoxed")
			f := exposedFun{name: d.Name, owner: owner, mods: &d.Modifiers, ret: d.Sym.Ret, contexts: d.Sym.Contexts,
				suspend: d.Suspend, reified: slices.ContainsFunc(d.TypeParams, func(tp *syntax.TypeParam) bool { return tp.Reified })}
			if d.Sym.Ext {
				f.recv = d.Sym.Recv
			}
			for _, p := range d.Sym.Params {
				f.params = append(f.params, p.Type)
			}
			if a != nil {
				c.exposeBoxedFun(a, f)
			}
			var rename string
			d.Sym.Exposed, rename = f.exposure(a, propagated, outer || d.Visibility == syntax.Private, d.Sym.JVMName, d.Name)
			if rename != "" {
				d.Sym.JVMName = rename
			}
		case *syntax.PropDecl:
			private := outer || d.Visibility == syntax.Private
			getter := false
			for i, ms := range d.AccessorMods {
				if !d.AccessorSets[i] && slices.ContainsFunc(ms, func(m syntax.Mod) bool { return m.Name == "private" }) {
					getter = true
				}
			}
			report(d.Annotations, private || getter, "get")
			report(d.Annotations, private || d.SetterVis == syntax.Private, "set")
			if d.Sym == nil {
				continue
			}
			for _, target := range [...]string{"get", "set"} {
				a := d.Find(target, "JvmExposeBoxed")
				f := exposedFun{target: target, owner: owner, mods: &d.Modifiers, ret: d.Sym.Type, contexts: d.Sym.Contexts,
					reified: slices.ContainsFunc(d.TypeParams, func(tp *syntax.TypeParam) bool { return tp.Reified })}
				if d.Recv != nil && d.Recv.Known != nil {
					f.recv = *d.Recv.Known
				} else if d.Recv != nil {
					// An extension property's receiver, its accessors'.
					for _, acc := range []*syntax.FunDecl{d.Getter, d.Setter} {
						if acc != nil && acc.Sym != nil && acc.Sym.Ext {
							f.recv = acc.Sym.Recv
							break
						}
					}
				}
				if target == "set" {
					f.params, f.ret = []types.Type{d.Sym.Type}, types.UnitType
				}
				if a != nil {
					c.exposeBoxedFun(a, f)
				}
				switch {
				case target == "get":
					var rename string
					d.Sym.ExposedGetter, rename = f.exposure(a, propagated, private || getter, d.Sym.JVMGetter, types.GetterName(d.Name))
					if rename != "" {
						d.Sym.JVMGetter = rename
					}
				case d.Mutable:
					var rename string
					d.Sym.ExposedSetter, rename = f.exposure(a, propagated, private || d.SetterVis == syntax.Private, d.Sym.JVMSetter, types.SetterName(d.Name))
					if rename != "" {
						d.Sym.JVMSetter = rename
					}
				}
			}
		case *syntax.ClassDecl:
			private := outer || d.Visibility == syntax.Private
			report(d.Annotations, private, "")
			report(d.CtorMods.Annotations, private || d.CtorMods.Visibility == syntax.Private, "")
			c.exposeBoxedSealedCtors(d)
			for _, sc := range d.Secondaries() {
				report(sc.Annotations, private || sc.Visibility == syntax.Private, "")
			}
			classAnn := d.Find("", "JvmExposeBoxed")
			// The class's declarations are exposed if it has the
			// annotation, or all are, as with -Xjvm-expose-boxed.
			implied := classAnn != nil || c.u.jvmExposeBoxed
			if a := d.CtorMods.Find("", "JvmExposeBoxed"); a != nil && d.Sym != nil {
				c.uselessExposeBoxed(a, exposedFun{owner: d.Sym, params: varTypes(d.Sym.CtorParams), ctor: true})
			}
			for _, sc := range d.Secondaries() {
				if a := sc.Find("", "JvmExposeBoxed"); a != nil && sc.Sym != nil {
					c.uselessExposeBoxed(a, exposedFun{owner: d.Sym, params: varTypes(sc.Sym.Params), ctor: true})
				}
			}
			if classAnn != nil {
				if d.Interface {
					c.errorf(classAnn.P, "JVM_EXPOSE_BOXED_CANNOT_EXPOSE_OPEN_ABSTRACT", exposeBoxedOpen)
				}
				classAnn.Moved = true // kotlinc's class files keep it only on members
			}
			if d.Sym != nil && !d.Interface && !d.Annotation && !d.Object && d.Sym.Ctor != nil && d.Sym.Entries == nil {
				// The constructors: a value class's has the value class's
				// type as its result.
				ctor := func(m *syntax.Modifiers, f *types.FunSym) {
					e := exposedFun{owner: d.Sym, mods: m, ret: types.UnitType, ctor: true, params: varTypes(f.Params)}
					if d.Sym.Value {
						e.ret = d.Sym.This()
					}
					f.Exposed, _ = e.exposure(m.Find("", "JvmExposeBoxed"), implied, private || m.Visibility == syntax.Private, "", "<init>")
				}
				ctor(&d.CtorMods, d.Sym.Ctor)
				for _, sc := range d.Secondaries() {
					if sc.Sym != nil {
						ctor(&sc.Modifiers, sc.Sym)
					}
				}
			}
			if implied && d.Sym != nil && d.Sym.Data {
				// A data class's componentN and copy, which kotlinc
				// generates before it exposes the class's members.
				for name, fs := range d.Sym.Methods {
					if name != "copy" && !strings.HasPrefix(name, "component") {
						continue
					}
					for _, f := range fs {
						if f.Decl != nil {
							continue
						}
						e := exposedFun{owner: d.Sym, mods: &syntax.Modifiers{}, ret: f.Ret, params: varTypes(f.Params)}
						f.Exposed, _ = e.exposure(nil, true, private || f.Private, "", f.Name)
					}
				}
			}
			for _, cp := range d.CtorParams {
				// The properties of the primary constructor: a value
				// class's underlying one is an instance method of the box,
				// exposed only if it is of a value class itself.
				if !cp.IsProp || cp.PropSym == nil || d.Sym == nil {
					continue
				}
				v := cp.PropSym
				priv := private || cp.Visibility == syntax.Private
				for _, target := range [...]string{"get", "set"} {
					if target == "set" && !cp.Mutable {
						continue
					}
					f := exposedFun{target: target, owner: d.Sym, mods: &cp.Modifiers, ret: v.Type, underlying: d.Sym.Value}
					if target == "set" {
						f.params, f.ret = []types.Type{v.Type}, types.UnitType
					}
					a := cp.Find(target, "JvmExposeBoxed")
					if target == "get" {
						v.ExposedGetter, _ = f.exposure(a, implied, priv, v.JVMGetter, types.GetterName(v.Name))
					} else {
						v.ExposedSetter, _ = f.exposure(a, implied, priv, v.JVMSetter, types.SetterName(v.Name))
					}
				}
			}
			c.exposeBoxed(d.Members, d.Sym, private, implied)
		}
	}
}

const exposeBoxedOpen = "'@JvmExposeBoxed' cannot expose functions which are open or abstract, or member of an interface"

// exposedFun is what kotlinc's rules for @JvmExposeBoxed read of a
// function, or of a property's accessor.
type exposedFun struct {
	name     string // a function's
	target   string // an accessor's: get or set
	owner    *types.ClassSym
	mods     *syntax.Modifiers
	recv     types.Type
	contexts []*types.VarSym
	params   []types.Type
	ret      types.Type
	suspend  bool
	reified  bool // has a reified type parameter
	ctor     bool // a constructor
	// underlying is set on the accessor of a value class's underlying
	// property, an instance method of the box.
	underlying bool
}

// exposure returns how @JvmExposeBoxed exposes f, as kotlinc's
// shouldBeExposedByAnnotationOrFlag decides, or nil if it doesn't: a is
// f's annotation, if it has one, and propagated is set if f's class has
// one. private is set if f is effectively private, jvmName is the name
// @JvmName gives it, if any, and name its name otherwise. A function
// whose receivers and parameters aren't value classes is exposed only if
// it returns one in a class, or is annotated, so that the two can be told
// apart; and not if it is propagated and @JvmName unmangles it. An
// exposed function's annotation moves to its boxed form.
//
// rename is the name a's jvmName gives f where it has no value classes in
// its signature at all: kotlinc names f's method so, as @JvmName does.
func (f *exposedFun) exposure(a *syntax.Annotation, propagated, private bool, jvmName, name string) (e *types.Exposure, rename string) {
	explicit := a != nil
	given, _, named := "", syntax.Pos{}, false
	if explicit {
		given, _, named = exposedName(a)
	}
	if !explicit && !propagated || f.suspend || private || f.mods.Find(f.target, "JvmSynthetic") != nil {
		return nil, ""
	}
	if f.owner != nil && !f.ctor && (overridable(*f.mods, f.owner) || f.owner.Annotation) {
		return nil, ""
	}
	if f.ctor && f.owner.Sealed {
		return nil, ""
	}
	params := f.owner != nil && f.owner.Value && !f.ctor && !f.underlying || inlineClassType(f.recv) ||
		slices.ContainsFunc(f.params, inlineClassType) ||
		slices.ContainsFunc(f.contexts, func(p *types.VarSym) bool { return inlineClassType(p.Type) })
	if !params {
		if !inlineClassType(f.ret) {
			if named && given != "" && !f.ctor && jvmName == "" {
				return nil, given
			}
			return nil, ""
		}
		if !explicit && jvmName != "" || f.owner == nil && !explicit {
			return nil, ""
		}
	}
	e = &types.Exposure{Name: name}
	switch {
	case f.ctor:
		e.Name = "<init>"
	case named && given != "":
		e.Name = given
	case jvmName != "":
		e.Name = jvmName
	}
	switch {
	case named:
		e.Arg = &given
	case jvmName != "" || !explicit:
		e.Arg = &jvmName
	}
	if explicit {
		a.Moved = true
	}
	return e, ""
}

// inlineClassType reports whether t is, to kotlinc's rules for
// @JvmExposeBoxed, a value class type: whose erasure is one, a type
// parameter's bound too.
func inlineClassType(t types.Type) bool {
	return types.IsValue(types.Erase(t))
}

// overloadable reports whether f's boxed form can have f's name: some of
// its receivers or parameters are of a value class, so that the two
// differ in parameter types.
func (f *exposedFun) overloadable() bool {
	if types.IsValue(f.recv) || f.owner != nil && f.owner.Value {
		return true
	}
	for _, p := range f.contexts {
		if types.IsValue(p.Type) {
			return true
		}
	}
	return slices.ContainsFunc(f.params, types.IsValue)
}

// varTypes returns the types of vs.
func varTypes(vs []*types.VarSym) []types.Type {
	ts := make([]types.Type, len(vs))
	for i, v := range vs {
		ts[i] = v.Type
	}
	return ts
}

// uselessExposeBoxed warns of annotation a, @JvmExposeBoxed, on f, a
// function, an accessor or a constructor, that has no boxed form: it
// isn't a value class's member, and none of its receiver, parameters and
// result is a value class. If a gives a name, it only renames f, which
// @JvmName does.
func (c *Checker) uselessExposeBoxed(a *syntax.Annotation, f exposedFun) {
	value := func(t types.Type) bool {
		t = t.Flex()
		return t.K == types.Class && (t.C == nil || ensured(t.C).Value)
	}
	if f.owner != nil && f.owner.Value || value(f.recv) || value(f.ret) ||
		slices.ContainsFunc(f.params, value) || slices.ContainsFunc(f.contexts, func(p *types.VarSym) bool { return value(p.Type) }) {
		return
	}
	if _, _, named := exposedName(a); named && !f.ctor {
		// Not a constructor's, which @JvmName can't rename.
		c.warnf(a.P, "JVM_EXPOSE_BOXED_CAN_BE_REPLACED_WITH_JVM_NAME", "'@JvmExposeBoxed' can be replaced with '@JvmName'")
		return
	}
	c.warnf(a.P, "USELESS_JVM_EXPOSE_BOXED", "'@JvmExposeBoxed' is useless: the declaration has no value classes in its signature")
}

// exposeBoxedFun checks annotation a, @JvmExposeBoxed, on f.
func (c *Checker) exposeBoxedFun(a *syntax.Annotation, f exposedFun) {
	c.uselessExposeBoxed(a, f)
	name, pos, named := exposedName(a)
	overloadable := f.overloadable()
	if !named && !overloadable && types.IsValue(f.ret) && f.owner == nil {
		// The boxed form would differ only in its result type.
		c.errorf(a.P, "JVM_EXPOSE_BOXED_REQUIRES_NAME", "this declaration requires a name in the '@JvmExposeBoxed' annotation")
	}
	if f.mods.Find(f.target, "JvmSynthetic") != nil {
		c.errorf(a.P, "JVM_EXPOSE_BOXED_CANNOT_EXPOSE_SYNTHETIC", "'@JvmExposeBoxed' cannot expose synthetic functions")
	}
	if overridable(*f.mods, f.owner) {
		c.errorf(a.P, "JVM_EXPOSE_BOXED_CANNOT_EXPOSE_OPEN_ABSTRACT", exposeBoxedOpen)
	}
	if named && !overloadable {
		if jn := f.mods.Find(f.target, "JvmName"); jn != nil {
			if s, ok := jn.Str("name"); ok && s == name {
				c.errorf(pos, "JVM_EXPOSE_BOXED_CANNOT_BE_THE_SAME_AS_JVM_NAME", "the name in '@JvmExposeBoxed' cannot coincide with the one in '@JvmName'")
			}
		}
	}
	if f.reified {
		c.errorf(a.P, "JVM_EXPOSE_BOXED_CANNOT_EXPOSE_REIFIED", "'@JvmExposeBoxed' cannot expose inline functions with reified type parameters")
	}
	if f.suspend {
		c.errorf(a.P, "JVM_EXPOSE_BOXED_CANNOT_EXPOSE_SUSPEND", "suspend functions cannot be exposed by '@JvmExposeBoxed'")
	}
	if named && f.target == "" && name == f.name {
		c.errorf(pos, "JVM_EXPOSE_BOXED_CANNOT_BE_THE_SAME", "the name in '@JvmExposeBoxed' cannot coincide with that of the declaration")
	}
}

// exposedName returns the name annotation a, @JvmExposeBoxed, gives, a
// constant string, and where it is written; named is set if a has one.
func exposedName(a *syntax.Annotation) (name string, pos syntax.Pos, named bool) {
	arg := a.Arg(0, "jvmName")
	if arg == nil || len(arg.Toks) == 0 {
		return "", syntax.Pos{}, false
	}
	pos = arg.Toks[0].Pos
	if s, ok := a.Str("jvmName"); ok {
		return s, pos, true
	}
	for _, v := range a.Values {
		if v.Name == "jvmName" && len(v.Elems) == 1 && v.Elems[0].X != nil {
			s, _ := constString(v.Elems[0].X, 0)
			return s, pos, true
		}
	}
	return "", pos, true
}
