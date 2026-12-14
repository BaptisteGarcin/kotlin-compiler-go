package check

import (
	"cmp"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/kmeta"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// This file computes the return value statuses of the program's
// declarations as kotlinc's FIR does
// (FirMustUseReturnValueStatusComponent), which their metadata keeps,
// and those of Java methods, which their annotations give. The checkers
// that read them are in warn_returnvalue.go.

// ReturnValueMode is kotlinc's -Xreturn-value-checker: whether the
// return values of calls must be used, and which.
type ReturnValueMode uint8

const (
	// ReturnValueDisable checks nothing.
	ReturnValueDisable ReturnValueMode = iota
	// ReturnValueCheck, the default, reports the unused values of the calls of the
	// declarations marked must-use: in libraries, or in scopes of the
	// program annotated @MustUseReturnValues.
	ReturnValueCheck
	// ReturnValueFull also makes all the program's declarations
	// must-use, as if its files were annotated @MustUseReturnValues.
	ReturnValueFull
)

// ParseReturnValueMode returns the mode kotlinc's option value s names:
// disable, check, full or default, which is check.
func ParseReturnValueMode(s string) (ReturnValueMode, bool) {
	switch s {
	case "disable":
		return ReturnValueDisable, true
	case "check", "default":
		return ReturnValueCheck, true
	case "full":
		return ReturnValueFull, true
	}
	return ReturnValueDisable, false
}

// String returns the option value that names m.
func (m ReturnValueMode) String() string {
	switch m {
	case ReturnValueCheck:
		return "check"
	case ReturnValueFull:
		return "full"
	}
	return "disable"
}

// The annotations kotlinc takes as @MustUseReturnValues, by internal
// name, and as @IgnorableReturnValue.
var (
	mustUseAnnotations = map[string]bool{
		"kotlin/MustUseReturnValues":                         true,
		"com/google/errorprone/annotations/CheckReturnValue": true,
		"org/jetbrains/annotations/CheckReturnValue":         true,
		"org/springframework/lang/CheckReturnValue":          true,
		"org/jooq/CheckReturnValue":                          true,
		"edu/umd/cs/findbugs/annotations/CheckReturnValue":   true,
	}
	ignorableAnnotations = map[string]bool{
		"kotlin/IgnorableReturnValue":                            true,
		"com/google/errorprone/annotations/CanIgnoreReturnValue": true,
	}
)

// mustUseAnnotation reports whether the annotation of descriptor desc,
// La/b/C;, is one kotlinc takes as @MustUseReturnValues.
func mustUseAnnotation(desc string) bool {
	return mustUseAnnotations[strings.TrimSuffix(strings.TrimPrefix(desc, "L"), ";")]
}

// ignorableAnnotation reports whether the annotation of descriptor desc
// is one kotlinc takes as @IgnorableReturnValue.
func ignorableAnnotation(desc string) bool {
	return ignorableAnnotations[strings.TrimSuffix(strings.TrimPrefix(desc, "L"), ";")]
}

// jdkMustUse are the JDK members K2's predefined enhancements
// (predefinedEnhancementInfo.kt) make must-use, by class and name.
var jdkMustUse = map[string]map[string]bool{
	"java/lang/Iterable":      {"spliterator": true},
	"java/util/Collection":    {"stream": true, "parallelStream": true},
	"java/util/LinkedHashSet": {"getFirst": true, "getLast": true},
	"java/util/Optional":      {"empty": true, "of": true, "ofNullable": true, "get": true},
}

// anyMembers are the members of kotlin.Any, which is compiled as
// must-use: their overrides are, even with the checker disabled.
var anyMembers = map[string]int{"equals": 1, "hashCode": 0, "toString": 0}

// isAnyOverride reports whether f is an override of a member of Any, or
// Object's own.
func isAnyOverride(f *types.FunSym) bool {
	n, ok := anyMembers[f.Name]
	return ok && len(f.Params) == n && !f.Static && !f.Ext && f.Owner != nil
}

// javaReturnValue returns the status of a Java method f of class cls
// that its annotations, its class's and its package's give, or that the
// predefined enhancements do, as kotlinc's SignatureEnhancement computes
// it before it looks at what f overrides.
func (t *classTable) javaReturnValue(cls *types.ClassSym, f *types.FunSym, annots []string) types.ReturnValue {
	if cls.Name == "java/lang/Object" && isAnyOverride(f) {
		return types.ReturnMustUse // Any's, as Kotlin sees them
	}
	if jdkMustUse[cls.Name][f.Name] {
		return types.ReturnMustUse
	}
	if slices.ContainsFunc(annots, ignorableAnnotation) {
		return types.ReturnIgnorable
	}
	if slices.ContainsFunc(annots, mustUseAnnotation) {
		return types.ReturnMustUse
	}
	for k := cls; k != nil; {
		if k.MustUseReturnValues {
			return types.ReturnMustUse
		}
		i := strings.LastIndexByte(k.Name, '$')
		if i < 0 {
			break
		}
		k = t.class(k.Name[:i])
	}
	if slices.ContainsFunc(t.packageAnnotations(cls.Name), mustUseAnnotation) {
		return types.ReturnMustUse
	}
	return types.ReturnUnspecified
}

// javaMember reports whether f is a member of a Java class, whose status
// kotlinc computes as SignatureEnhancement does.
func javaMember(f *types.FunSym) bool {
	return f.Owner != nil && javaClass(f.Owner) && !f.Owner.FromKotlin && f.Owner.KotlinName == ""
}

// returnValueOf returns the status of f: its own, or for a Java method
// without one, that of the first member it overrides that has one, as
// kotlinc's SignatureEnhancement inherits it. depth bounds the search.
func (c *Checker) returnValueOf(f *types.FunSym) types.ReturnValue {
	return c.returnValueAt(f, 0)
}

func (c *Checker) returnValueAt(f *types.FunSym, depth int) types.ReturnValue {
	if f == nil {
		return types.ReturnUnspecified
	}
	rv := f.ReturnValue
	if c.u.returnValues == ReturnValueDisable && javaMember(f) {
		// The disabled checker computes nothing for Java, but the
		// predefined enhancements and Any's.
		if rv != types.ReturnUnspecified && !(f.Owner.Name == "java/lang/Object" && isAnyOverride(f)) && !jdkMustUse[f.Owner.Name][f.Name] {
			rv = types.ReturnUnspecified
		}
	}
	if rv != types.ReturnUnspecified || f.Static || f.Name == "<init>" || depth > 8 {
		return rv
	}
	// A member of a Java class that is a built-in Kotlin one, or of its
	// mutable view, has the built-in member's status.
	if s := c.builtinMemberReturnValue(f); s != types.ReturnUnspecified {
		return s
	}
	if !javaMember(f) {
		return rv
	}
	if isAnyOverride(f) {
		return types.ReturnMustUse // an override of Any's
	}
	for _, g := range c.overridden(f.Owner, f) {
		if s := c.returnValueAt(g, depth+1); s != types.ReturnUnspecified {
			return s
		}
	}
	return types.ReturnUnspecified
}

// returnValueStatuses computes the return value statuses of the
// declarations of the files of checkers that aren't local, those of the
// classes' supertypes first, which their overrides inherit.
func returnValueStatuses(checkers []*Checker) {
	if len(checkers) == 0 {
		return
	}
	u := checkers[0].u
	u.rvOwners = map[*types.ClassSym]*rvClass{}
	u.rvDone = map[any]bool{}
	u.rvExpects = map[*types.FunSym]expectPair{}
	for _, c := range checkers {
		for _, p := range c.expectPairs {
			var f *types.FunSym
			switch {
			case p.a != nil:
				if d, ok := p.a.(*syntax.FunDecl); ok {
					f = d.Sym
				}
			case p.sym != nil:
				f, _ = p.sym.(*types.FunSym)
			}
			if f != nil && f.Owner != nil {
				u.rvExpects[f] = p
			}
		}
	}
	u.rvAnnotations = map[*syntax.ClassDecl][]syntax.Annotation{}
	// The local classes and object expressions, which c.classes may
	// lack, and the local functions, the only declarations kotlinc
	// computes as local: a local class's members aren't, but don't take
	// the file's status.
	locals := make([][]*syntax.ClassDecl, len(checkers))
	localFuns := make([][]*syntax.FunDecl, len(checkers))
	for i, c := range checkers {
		for _, d := range c.classes {
			if d.Sym != nil {
				u.rvOwners[d.Sym] = &rvClass{c, d}
			}
		}
		if c.file.NoLocals {
			continue // nothing for the walk to find
		}
		walkCode(c.file.Decls, func(n any) bool {
			var d *syntax.ClassDecl
			switch n := n.(type) {
			case *syntax.LocalFun:
				localFuns[i] = append(localFuns[i], n.Decl)
			case *syntax.LocalClass:
				d = n.Decl
				u.rvAnnotations[d] = n.Annotations
			case *syntax.ObjectExpr:
				// @MustUseReturnValues object { ... }
				d = n.Decl
				u.rvAnnotations[d] = c.file.Annotated[n]
			}
			if d != nil && d.Sym != nil {
				locals[i] = append(locals[i], d)
				if u.rvOwners[d.Sym] == nil {
					u.rvOwners[d.Sym] = &rvClass{c, d}
				}
			}
			return true
		})
	}
	for _, c := range checkers {
		for _, d := range c.file.Decls {
			switch d := d.(type) {
			case *syntax.FunDecl:
				c.setFunReturnValue(d, nil, false)
			case *syntax.PropDecl:
				c.setPropReturnValue(d, nil, false)
			}
		}
		for _, d := range c.classes {
			c.classReturnValues(d, false)
		}
	}
	for i, c := range checkers {
		for _, d := range locals[i] {
			c.classReturnValues(d, false)
		}
		for _, d := range localFuns[i] {
			c.setFunReturnValue(d, nil, true)
		}
	}
}

// rvClass is a class of the program and the checker of its file.
type rvClass struct {
	c *Checker
	d *syntax.ClassDecl
}

// classReturnValues computes the statuses of the members of class d,
// once its supertypes' are. A local class's members are local
// declarations to kotlinc if local is set.
func (c *Checker) classReturnValues(d *syntax.ClassDecl, local bool) {
	cls := d.Sym
	if cls == nil || c.u.rvDone[cls] {
		return
	}
	c.u.rvDone[cls] = true
	cls.MustUseReturnValues = c.rvAnnotated(d.Annotations, "", mustUseAnnotations) || c.rvAnnotated(c.u.rvAnnotations[d], "", mustUseAnnotations)
	cls.Supertypes(func(s *types.ClassSym) bool {
		if o := c.u.rvOwners[s]; o != nil && s != cls {
			o.c.classReturnValues(o.d, false)
		}
		return true
	})
	for _, m := range d.Members {
		switch m := m.(type) {
		case *syntax.FunDecl:
			c.setFunReturnValue(m, d, local)
		case *syntax.PropDecl:
			c.setPropReturnValue(m, d, local)
		case *syntax.SecondaryCtor:
			if m.Sym != nil {
				m.Sym.ReturnValue = c.computeReturnValue(m.Annotations, d, nil, false, types.ReturnUnspecified, local, false)
			}
		}
	}
	for _, cp := range d.CtorParams {
		if cp.IsProp && cp.PropSym != nil && !c.u.rvDone[cp.PropSym] {
			c.u.rvDone[cp.PropSym] = true
			o, has := c.overriddenPropReturnValue(cls, cp.PropSym)
			cp.PropSym.ReturnValue = c.computeReturnValue(cp.Modifiers.Annotations, d, nil, has, o, local, false)
		}
	}
	if cls.Ctor != nil {
		cls.Ctor.ReturnValue = c.computeReturnValue(d.CtorMods.Annotations, d, nil, false, types.ReturnUnspecified, local, false)
	}
	// The members the compiler synthesizes: a data class's componentN
	// and copy, an enum class's values, valueOf and entries, and equals,
	// hashCode and toString, which override Any's.
	synth := func(f *types.FunSym) {
		if f.Owner != cls || c.u.rvDone[f] {
			return
		}
		c.u.rvDone[f] = true
		if isAnyOverride(f) {
			f.ReturnValue = types.ReturnMustUse
			return
		}
		if f.Decl != nil {
			// A member delegated to an interface's implementation, by i,
			// which has the status of the member it implements, as
			// kotlinc's metadata of it.
			if over := c.overridden(cls, f); len(over) > 0 {
				f.ReturnValue = c.returnValueOf(over[0])
			}
			return
		}
		f.ReturnValue = c.computeReturnValue(nil, d, nil, false, types.ReturnUnspecified, local, true)
	}
	for _, fs := range cls.Methods {
		for _, f := range fs {
			synth(f)
		}
	}
	for _, fs := range cls.Statics {
		for _, f := range fs {
			synth(f)
		}
	}
	for _, p := range cls.Props {
		if c.u.rvDone[p] {
			continue
		}
		c.u.rvDone[p] = true
		if p.Decl != nil {
			// A property delegated to an interface's implementation.
			if o, has := c.overriddenPropReturnValue(cls, p); has {
				p.ReturnValue = o
			}
			continue
		}
		p.ReturnValue = c.computeReturnValue(nil, d, nil, false, types.ReturnUnspecified, local, false)
	}
}

// setFunReturnValue computes the status of function d, a member of class
// cd (nil at top level).
func (c *Checker) setFunReturnValue(d *syntax.FunDecl, cd *syntax.ClassDecl, local bool) {
	f := d.Sym
	if f == nil || c.u.rvDone[f] {
		return
	}
	c.u.rvDone[f] = true
	var o types.ReturnValue
	has := false
	if cd != nil && cd.Sym != nil && !f.Static {
		if isAnyOverride(f) {
			o, has = types.ReturnMustUse, true
		} else if over := c.overridden(cd.Sym, f); len(over) > 0 {
			o, has = c.returnValueOf(over[0]), true
			if p, ok := c.u.rvExpects[over[0]]; ok && c.inCommon {
				// Common code overrides the expect member, not the
				// actual one: interface B : A { override fun foo() } of a
				// @MustUseReturnValues expect A keeps foo must-use in the
				// platform module too.
				if es, ok := p.ec.expectReturnValue(p.e, p.eclasses); ok {
					o = es
				}
			}
		}
	}
	f.ReturnValue = c.computeReturnValue(d.Annotations, cd, nil, has, o, local, true)
}

// setPropReturnValue computes the status of property d, a member of
// class cd (nil at top level).
func (c *Checker) setPropReturnValue(d *syntax.PropDecl, cd *syntax.ClassDecl, local bool) {
	p := d.Sym
	if p == nil || c.u.rvDone[p] {
		return
	}
	c.u.rvDone[p] = true
	var o types.ReturnValue
	has := false
	if cd != nil && cd.Sym != nil && d.Recv == nil {
		o, has = c.overriddenPropReturnValue(cd.Sym, p)
	}
	p.ReturnValue = c.computeReturnValue(d.Annotations, cd, nil, has, o, local, false)
	if d.Getter != nil && d.Getter.Sym != nil {
		d.Getter.Sym.ReturnValue = p.ReturnValue
	}
}

// overriddenPropReturnValue returns the status of the first property of
// cls's supertypes that p overrides, and whether there is one.
func (c *Checker) overriddenPropReturnValue(cls *types.ClassSym, p *types.VarSym) (types.ReturnValue, bool) {
	over := c.overriddenProps(cls, p)
	if len(over) == 0 {
		return types.ReturnUnspecified, false
	}
	return over[0].rv, true
}

// computeReturnValue is kotlinc's computeMustUseReturnValueForCallable:
// the status of a declaration annotated as, a member of class cd (nil at
// top level) or an accessor of a property annotated prop, that overrides
// a member of status over if overrides is set. A local declaration is
// must-use only if it is a function and the checker's mode is full.
func (c *Checker) computeReturnValue(as []syntax.Annotation, cd *syntax.ClassDecl, prop []syntax.Annotation, overrides bool, over types.ReturnValue, local, fun bool) types.ReturnValue {
	mode := c.u.returnValues
	if mode == ReturnValueDisable {
		if overrides {
			return over
		}
		return types.ReturnUnspecified
	}
	if c.rvAnnotated(as, "", ignorableAnnotations) {
		// A local function's too: kotlinc reads its annotations when it
		// reports its calls.
		return types.ReturnIgnorable
	}
	if local {
		if fun && mode == ReturnValueFull {
			return types.ReturnMustUse
		}
		return types.ReturnUnspecified
	}
	if overrides && over == types.ReturnMustUse {
		return types.ReturnMustUse
	}
	if mode == ReturnValueFull && !overrides {
		return types.ReturnMustUse
	}
	if c.rvAnnotated(as, "", mustUseAnnotations) || c.rvAnnotated(prop, "", mustUseAnnotations) {
		return types.ReturnMustUse
	}
	// The classes cd is in, up to a local class or object expression:
	// kotlinc doesn't look past one, to its outer classes or the file.
	inLocal := false
	if cd != nil {
		for k := cd.Sym; k != nil && !inLocal; k = k.Outer {
			if c.classMustUse(k) {
				return types.ReturnMustUse
			}
			inLocal = k.Local
		}
	}
	if !inLocal && c.rvAnnotated(c.file.Annotations, "file", mustUseAnnotations) {
		return types.ReturnMustUse
	}
	if overrides {
		return over
	}
	return types.ReturnUnspecified
}

// classMustUse reports whether class k is annotated @MustUseReturnValues
// or alike.
func (c *Checker) classMustUse(k *types.ClassSym) bool {
	if o := c.u.rvOwners[k]; o != nil {
		return o.c.rvAnnotated(o.d.Annotations, "", mustUseAnnotations) || o.c.rvAnnotated(c.u.rvAnnotations[o.d], "", mustUseAnnotations)
	}
	return k.MustUseReturnValues
}

// rvAnnotated reports whether one of the annotations as with use-site
// target target is of a class in names.
func (c *Checker) rvAnnotated(as []syntax.Annotation, target string, names map[string]bool) bool {
	for i := range as {
		if a := &as[i]; a.Target == target && names[c.rvAnnotationClass(a)] {
			return true
		}
	}
	return false
}

// rvAnnotationClass returns the internal name of the class of annotation
// a, or its name as written, with slashes, if it doesn't resolve.
func (c *Checker) rvAnnotationClass(a *syntax.Annotation) string {
	if cls := cmp.Or(a.Class, a.Source); cls != nil {
		return cls.Name
	}
	if a.Name == "" {
		return ""
	}
	if cls := c.lookupClass(a.Name); cls != nil {
		return cls.Name
	}
	return strings.ReplaceAll(a.Name, ".", "/")
}

// builtinMemberReturnValue returns the status of f, a member of a Java
// class that kotlinc maps to a built-in Kotlin class, as java.lang.Enum
// to kotlin.Enum, from the member of the Kotlin class: a function of f's
// name, or the property f gets.
func (c *Checker) builtinMemberReturnValue(f *types.FunSym) types.ReturnValue {
	if f.Owner == nil {
		return types.ReturnUnspecified
	}
	name, ok := platformMapped[f.Owner.Name]
	if !ok {
		return types.ReturnUnspecified
	}
	// kotlin.collections.Map.Entry is kotlin/collections/Map.Entry.
	parts := strings.Split(name, ".")
	i := 0
	for i < len(parts)-1 && parts[i][0] >= 'a' && parts[i][0] <= 'z' {
		i++
	}
	builtins := c.u.ext.builtinClasses()
	// MutableList's own members first, then List's, which it inherits.
	for _, n := range []string{f.Owner.KotlinName, strings.Join(parts[:i], "/") + "/" + strings.Join(parts[i:], ".")} {
		if k := builtins[n]; k != nil {
			if s := builtinClassMember(k, f); s != types.ReturnUnspecified {
				return s
			}
		}
	}
	return types.ReturnUnspecified
}

// builtinClassMember returns the status of the member of built-in class
// k that f is: a function of f's name, or the property f gets.
func builtinClassMember(k *kmeta.Class, f *types.FunSym) types.ReturnValue {
	for _, g := range k.Funcs {
		if g.Name == f.Name && len(g.Params) == len(f.Params) && g.Recv == nil {
			return types.ReturnValue(g.ReturnValue())
		}
	}
	if len(f.Params) == 0 {
		for _, p := range k.Props {
			if p.Recv == nil && (p.Name == f.Name || "get"+strings.ToUpper(p.Name[:1])+p.Name[1:] == f.Name) {
				return types.ReturnValue(p.ReturnValue())
			}
		}
	}
	return types.ReturnUnspecified
}
