package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The all-open compiler plugin (kotlin-spring is it with a preset) opens
// the classes that have one of its annotations, and their members, unless
// they are written with a modality: Spring and Hibernate subclass them. The
// no-arg plugin (kotlin-jpa) gives such a class a constructor without
// parameters, for reflection, which Kotlin code doesn't see.
//
// Both take a class as annotated, as AbstractSimpleClassPredicateMatching-
// Service does, if it has one of the annotations, or one annotated with
// one, at any depth, or if one of its supertypes is, the program's or the
// class path's.

// AllOpenPresets and NoArgPresets are the annotations of the plugins'
// presets, by name, as the plugins' SUPPORTED_PRESETS.
var (
	AllOpenPresets = map[string][]string{
		"spring": {
			"org.springframework.stereotype.Component",
			"org.springframework.transaction.annotation.Transactional",
			"org.springframework.scheduling.annotation.Async",
			"org.springframework.cache.annotation.Cacheable",
			"org.springframework.boot.test.context.SpringBootTest",
			"org.springframework.validation.annotation.Validated",
		},
		"quarkus": {
			"javax.enterprise.context.ApplicationScoped",
			"javax.enterprise.context.RequestScoped",
		},
		"micronaut": {
			"io.micronaut.aop.Around",
			"io.micronaut.aop.Introduction",
			"io.micronaut.aop.InterceptorBinding",
			"io.micronaut.aop.InterceptorBindingDefinitions",
		},
		"jpa": jpaAnnotations,
	}
	NoArgPresets = map[string][]string{"jpa": jpaAnnotations}

	jpaAnnotations = []string{
		"javax.persistence.Entity",
		"javax.persistence.Embeddable",
		"javax.persistence.MappedSuperclass",
		"jakarta.persistence.Entity",
		"jakarta.persistence.Embeddable",
		"jakarta.persistence.MappedSuperclass",
	}
)

// pluginMatcher tells the classes that a plugin's annotations match.
type pluginMatcher struct {
	names   map[string]bool // the annotations' JVM names
	classes map[*types.ClassSym]bool
	annots  map[*types.ClassSym]bool
	// decls are the program's classes with their files' checkers, before
	// their supertypes and annotations are resolved.
	decls map[*types.ClassSym]pluginDecl
}

type pluginDecl struct {
	c  *Checker
	cd *syntax.ClassDecl
}

// newPluginMatcher returns the matcher of the annotations with these
// qualified names, or nil without any.
func newPluginMatcher(names []string, checkers []*Checker) *pluginMatcher {
	if len(names) == 0 {
		return nil
	}
	m := &pluginMatcher{names: map[string]bool{}, classes: map[*types.ClassSym]bool{}, annots: map[*types.ClassSym]bool{},
		decls: map[*types.ClassSym]pluginDecl{}}
	for _, n := range names {
		m.names[strings.ReplaceAll(n, ".", "/")] = true
	}
	for _, c := range checkers {
		for _, cd := range c.classes {
			m.decls[cd.Sym] = pluginDecl{c, cd}
		}
	}
	return m
}

// annotation reports whether annotation class a is one of the matcher's or
// is annotated with one, at any depth.
func (m *pluginMatcher) annotation(c *Checker, a *types.ClassSym) bool {
	if m.names[strings.ReplaceAll(a.Name, "$", "/")] {
		return true
	}
	if v, ok := m.annots[a]; ok {
		return v
	}
	m.annots[a] = false // for annotations that annotate each other
	v := slices.ContainsFunc(m.annotationsOf(c, a), func(k *types.ClassSym) bool { return m.annotation(c, k) })
	m.annots[a] = v
	return v
}

// annotationsOf returns the classes of cls's annotations.
func (m *pluginMatcher) annotationsOf(c *Checker, cls *types.ClassSym) []*types.ClassSym {
	if cd, ok := cls.Decl.(*syntax.ClassDecl); ok {
		if d, ok := m.decls[cls]; ok {
			var out []*types.ClassSym
			d.c.inHeader(cd, func() { out = d.c.classAnnotations(cd.Annotations) })
			return out
		}
		// A local class's own are its statement's, resolved before it.
		out := slices.Clone(cls.Annotations)
		for i := range cd.StmtAnnotations {
			switch a := &cd.StmtAnnotations[i]; {
			case a.Class != nil:
				out = append(out, a.Class)
			case a.Source != nil:
				out = append(out, a.Source)
			}
		}
		return out
	}
	var out []*types.ClassSym
	for _, a := range c.classAnnotationValues(cls) {
		name := strings.TrimSuffix(strings.TrimPrefix(a.Type, "L"), ";")
		if strings.HasPrefix(name, "java/lang/") || strings.HasPrefix(name, "kotlin/") {
			continue
		}
		if k := c.u.ext.class(name); k != nil {
			out = append(out, k)
		} else if m.names[strings.ReplaceAll(name, "$", "/")] {
			out = append(out, &types.ClassSym{Name: name}) // not on the class path
		}
	}
	// A Java source's have values only if they are written with some.
	cls.Ensure()
	return append(out, cls.Annotations...)
}

// class reports whether the plugin takes cls as annotated.
func (m *pluginMatcher) class(c *Checker, cls *types.ClassSym) bool {
	if v, ok := m.classes[cls]; ok {
		return v
	}
	m.classes[cls] = false // for a cycle
	v := slices.ContainsFunc(m.annotationsOf(c, cls), func(a *types.ClassSym) bool { return m.annotation(c, a) }) ||
		slices.ContainsFunc(m.supers(cls), func(s *types.ClassSym) bool { return m.class(c, s) })
	m.classes[cls] = v
	return v
}

// supers returns the direct supertypes' classes of cls.
func (m *pluginMatcher) supers(cls *types.ClassSym) []*types.ClassSym {
	if cd, ok := cls.Decl.(*syntax.ClassDecl); ok && cls.Supers == nil {
		d, ok := m.decls[cls]
		if !ok {
			return nil
		}
		var out []*types.ClassSym
		d.c.inHeader(cd, func() {
			for _, st := range cd.Supers {
				if st.Type.Name == "" {
					continue
				}
				if k := d.c.lookupClass(st.Type.Name); k != nil {
					out = append(out, k)
				}
			}
		})
		return out
	}
	cls.Ensure()
	out := slices.Clone(cls.Interfaces)
	if cls.Super != nil && cls.Super.Name != "java/lang/Object" {
		out = append(out, cls.Super)
	}
	return out
}

// inHeader runs f with names resolving as in the header of class cd: see
// resolveSupertypes.
func (c *Checker) inHeader(cd *syntax.ClassDecl, f func()) {
	tparams, lookup, supers := c.tparams, c.lookupCls, c.supersOf
	c.tparams, c.lookupCls, c.supersOf = cd.Sym.TypeParams, cd.Sym.Outer, cd.Sym
	defer func() { c.tparams, c.lookupCls, c.supersOf = tparams, lookup, supers }()
	f()
}

// pluginKind reports whether cd is of the kind of class the plugins are
// for: FIR's ClassKind.CLASS.
func pluginKind(cd *syntax.ClassDecl) bool {
	return !cd.Interface && !cd.Object && !cd.Enum && !cd.EnumEntry && !cd.Annotation && !cd.Anonymous
}

// openAnnotated opens the program's classes the all-open plugin matches.
// It runs before their supertypes are resolved, as their subclasses are
// then checked not to extend a final class, and again after, for those
// matched through a supertype that a name resolves to only then: one that
// their outer class inherits.
func openAnnotated(u *Universe, checkers []*Checker) {
	m := newPluginMatcher(u.allOpen, checkers)
	if m == nil {
		return
	}
	u.openMatch = m
	for _, c := range checkers {
		for _, cd := range c.classes {
			if pluginKind(cd) && m.class(c, cd.Sym) {
				openClass(cd)
			}
		}
	}
	forgetLookups(checkers)
}

// openInherited is openAnnotated's second run.
func openInherited(u *Universe, checkers []*Checker) {
	m := u.openMatch
	if m == nil {
		return
	}
	clear(m.classes)
	for _, c := range checkers {
		for _, cd := range c.classes {
			if pluginKind(cd) && m.class(c, cd.Sym) {
				openClass(cd)
			}
		}
	}
}

// forgetLookups drops the classes names resolved to before the supertypes
// were, whose nested classes are in scope only after.
func forgetLookups(checkers []*Checker) {
	for _, c := range checkers {
		clear(c.classCache)
		clear(c.starCache)
	}
}

// openClass opens class cd and its members, unless they are written with a
// modality. As in the plugin, a record isn't opened, but its members are,
// as a final class's.
func openClass(cd *syntax.ClassDecl) {
	if noWrittenModality(&cd.Modifiers) && cd.Find("", "JvmRecord") == nil {
		cd.Open, cd.Sym.Final = true, false
	}
	if cd.Local {
		return
	}
	for _, m := range cd.Members {
		switch m := m.(type) {
		case *syntax.FunDecl:
			openMember(&m.Modifiers)
		case *syntax.PropDecl:
			if m.DelegateOf == nil {
				openMember(&m.Modifiers)
			}
		}
	}
	for _, cp := range cd.CtorParams {
		if cp.IsProp {
			openMember(&cp.Modifiers)
		}
	}
}

func openMember(m *syntax.Modifiers) {
	switch {
	case !noWrittenModality(m) || m.Override: // an override is open already
	case m.Visibility == syntax.Private:
		m.OpenPrivate = true
	default:
		m.Open = true
	}
}

// noWrittenModality reports whether no modality is written among m.
func noWrittenModality(m *syntax.Modifiers) bool {
	return !m.Open && !m.Final && !m.Abstract && !m.Sealed
}

// openLocal opens a local class that the all-open plugin matches, whose
// supertypes are resolved, but not its members, as the plugin.
func (c *Checker) openLocal(cd *syntax.ClassDecl) {
	if m := c.localMatcher(c.u.openMatch); m != nil && pluginKind(cd) && m.class(c, cd.Sym) {
		openClass(cd)
	}
}

// localMatcher returns a matcher for local classes, which are checked in
// parallel: m's annotations without what it has computed.
func (c *Checker) localMatcher(m *pluginMatcher) *pluginMatcher {
	if m == nil {
		return nil
	}
	return &pluginMatcher{names: m.names, classes: map[*types.ClassSym]bool{}, annots: map[*types.ClassSym]bool{}}
}

// noArgConstructors gives the program's classes the no-arg plugin matches
// their constructor without parameters: see syntax.NoArg.
func noArgConstructors(u *Universe, checkers []*Checker) {
	m := newPluginMatcher(u.noArg, checkers)
	if m == nil {
		return
	}
	u.noArgMatch = m
	for _, c := range checkers {
		for _, cd := range c.classes {
			c.noArgConstructor(m, cd)
		}
	}
}

func (c *Checker) noArgConstructor(m *pluginMatcher, cd *syntax.ClassDecl) {
	if !pluginKind(cd) || !m.class(c, cd.Sym) {
		return
	}
	cls := cd.Sym
	bad := false
	switch {
	case cd.Inner:
		c.errorf(namePos(cd.NameP, cd.P), "NOARG_ON_INNER_CLASS_ERROR", "noarg constructor generation is not possible for inner classes")
		bad = true
	case cd.Local:
		c.errorf(namePos(cd.NameP, cd.P), "NOARG_ON_LOCAL_CLASS_ERROR", "noarg constructor generation is not possible for local classes")
		bad = true
	}
	if zeroCtor(cls) != nil || cls.Value {
		return
	}
	call := &syntax.Call{P: cd.P}
	if sc := cls.Super; sc != nil && sc.Name != "java/lang/Object" {
		sc.Ensure()
		f := zeroCtor(sc)
		if f == nil {
			if !m.class(c, sc) {
				c.errorf(namePos(cd.NameP, cd.P), "NO_NOARG_CONSTRUCTOR_IN_SUPERCLASS", "zero-argument constructor was not found in the superclass")
				return
			}
			f = &types.FunSym{Name: "<init>", Owner: sc, Ret: sc.This(), Resolved: true} // the plugin's
		}
		call.Ctor, call.Sym = sc, f
		if len(f.Params) > 0 {
			call.ArgMap = []int{} // all of them omitted
		}
	}
	if !bad {
		cd.NoArg = &syntax.NoArg{Super: call, Initializers: c.u.noArgInit}
	}
}

// zeroCtor returns the constructor of cls that can be called without
// arguments, as NoArgIrUtils' isZeroParameterConstructor has it: without
// parameters, or with default values for all of them if it is the primary
// one or is annotated @JvmOverloads; or nil.
func zeroCtor(cls *types.ClassSym) *types.FunSym {
	var out *types.FunSym
	for _, f := range userCtors(cls) {
		if len(f.Params) == 0 {
			return f
		}
		if out != nil || slices.ContainsFunc(f.Params, func(p *types.VarSym) bool { return !p.Default }) {
			continue
		}
		if sc, ok := f.Decl.(*syntax.SecondaryCtor); ok && sc.Find("", "JvmOverloads") == nil {
			continue
		}
		out = f
	}
	return out
}
