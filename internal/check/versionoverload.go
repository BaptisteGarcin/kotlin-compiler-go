package check

import (
	"github.com/barteo/kotlin-compiler-go/internal/mavenver"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// Version overloading, @IntroducedAt("v") on optional parameters, has
// kotlinc generate an overload of the function without the parameters of
// each newer version. kotlinc 2.5's FirVersionOverloadsChecker requires
// the function not to be local and, unless it is a constructor, to be in
// a final class, and not an annotation class; the versions to ascend; the
// parameters that have one to be optional, by their own default value or
// one they inherit, and not vararg, and no parameter without one after
// them to be required unless it is a trailing lambda; and the default
// values not to use newer parameters. It warns of @JvmOverloads beside
// them (CONFLICT_VERSION_AND_JVM_OVERLOADS_ANNOTATION), whose overloads
// may clash with theirs. versionOverloads checks those of the file's
// functions and constructors.
// The opt-in, ExperimentalVersionOverloading, follows the standard
// library, whose @IntroducedAt is @WasExperimental: it needs none.

// versionSite is where a function with parameters is declared.
type versionSite struct {
	cls   *syntax.ClassDecl // the class it is a member or constructor of, or nil
	local bool              // in a function, or a local class or object expression
	ctor  bool
}

// versionOverloads checks the version overloads of the file's
// declarations.
func (c *Checker) versionOverloads() {
	if c.file.NoIntroducedAt {
		return // no parameter has @IntroducedAt
	}
	c.versionDecls(c.file.Decls, nil, false)
}

func (c *Checker) versionDecls(ds []syntax.Decl, cls *syntax.ClassDecl, local bool) {
	site := versionSite{cls: cls, local: local}
	for _, d := range ds {
		switch d := d.(type) {
		case *syntax.FunDecl:
			c.versionFun(d, site)
			c.versionLocals(d, local)
		case *syntax.PropDecl:
			c.versionLocals(d.Init, local)
			for _, acc := range []*syntax.FunDecl{d.Getter, d.Setter} {
				if acc != nil {
					c.versionFun(acc, site)
					c.versionLocals(acc, local)
				}
			}
		case *syntax.InitBlock:
			c.versionLocals(d.Body, local)
		case *syntax.SecondaryCtor:
			c.versionParams(&d.Modifiers, d.P, d.Params, nil, versionSite{cls: cls, local: local, ctor: true})
			c.versionLocals(d.Body, local)
		case *syntax.ClassDecl:
			if len(d.CtorParams) > 0 {
				ps := make([]*syntax.Param, len(d.CtorParams))
				for i, cp := range d.CtorParams {
					ps[i] = &cp.Param
				}
				c.versionParams(&d.CtorMods, d.P, ps, d.CtorParams, versionSite{cls: d, local: local, ctor: true})
				for _, cp := range d.CtorParams {
					c.versionLocals(cp.Default, local)
				}
			}
			c.versionDecls(d.Members, d, local)
		}
	}
}

// versionLocals checks the local functions, local classes and object
// expressions in n, the body of a function or an initializer.
func (c *Checker) versionLocals(n any, local bool) {
	if d, ok := n.(*syntax.FunDecl); ok {
		if d == nil {
			return
		}
		for _, p := range d.Params {
			c.versionLocals(p.Default, local)
		}
		c.versionLocals(d.Body, local)
		c.versionLocals(d.ExprBody, local)
		return
	}
	if x, ok := n.(syntax.Expr); ok && x == nil {
		return
	}
	syntax.Inspect(n, func(n any) bool {
		switch n := n.(type) {
		case *syntax.LocalFun:
			c.versionFun(n.Decl, versionSite{local: true})
		case *syntax.LocalClass:
			c.versionDecls([]syntax.Decl{n.Decl}, nil, true)
		case *syntax.ObjectExpr:
			c.versionDecls(n.Decl.Members, n.Decl, true)
		}
		return true
	})
}

// versionFun checks the version overloads of function d.
func (c *Checker) versionFun(d *syntax.FunDecl, site versionSite) {
	if d == nil {
		return
	}
	c.versionParams(&d.Modifiers, d.P, d.Params, nil, site)
}

// introducedAt returns the @IntroducedAt of annotations anns.
func introducedAt(anns []syntax.Annotation) *syntax.Annotation {
	for i := range anns {
		if a := &anns[i]; a.Is("IntroducedAt") && (a.Target == "" || a.Target == "param") {
			return a
		}
	}
	return nil
}

// versionParams checks the version overloads of the function or
// constructor at p with modifiers m and parameters ps, which are those
// of the constructor ctor if it is a primary one.
func (c *Checker) versionParams(m *syntax.Modifiers, p syntax.Pos, ps []*syntax.Param, ctor []*syntax.CtorParam, site versionSite) {
	anns := make([]*syntax.Annotation, len(ps))
	found := false
	for _, cp := range m.Contexts {
		if a := introducedAt(cp.Annotations); a != nil {
			c.errorf(a.P, "INVALID_VERSIONING_ON_RECEIVER_OR_CONTEXT_PARAMETER_POSITION", "'@IntroducedAt' cannot be used on receiver or context parameters")
			found = true
		}
	}
	for i, q := range ps {
		anns[i] = introducedAt(q.Annotations)
		if anns[i] == nil && ctor != nil {
			anns[i] = introducedAt(ctor[i].Modifiers.Annotations)
		}
		found = found || anns[i] != nil
	}
	if !found {
		return
	}
	suppressed := func(name string) bool {
		return suppresses(c.file.Annotations, name) || suppresses(m.Annotations, name) ||
			site.cls != nil && suppresses(site.cls.Annotations, name)
	}
	for i := range m.Annotations {
		if a := &m.Annotations[i]; a.Is("JvmOverloads") {
			c.warnf(a.P, "CONFLICT_VERSION_AND_JVM_OVERLOADS_ANNOTATION", "'@JvmOverloads' annotation may generate conflicting overloads with the '@IntroducedAt' annotation")
		}
	}

	cls := site.cls
	switch {
	case site.local:
		c.errorf(p, "INVALID_VERSIONING_ON_LOCAL_FUNCTION", "local functions cannot have '@IntroducedAt' parameters")
	case !site.ctor && cls != nil && (cls.Open || cls.Abstract || cls.Sealed || cls.Interface):
		c.errorf(p, "INVALID_VERSIONING_ON_NONFINAL_CLASS", "functions with '@IntroducedAt' parameters must be in final classes")
	case cls != nil && cls.Annotation:
		c.errorf(p, "INVALID_VERSIONING_ON_ANNOTATION_CLASS", "annotation class constructors cannot have '@IntroducedAt' parameters")
	}

	// optional reports whether q has a default value, its own or one an
	// overridden function gives it.
	optional := func(q *syntax.Param) bool {
		return q.Default != nil || q.Sym != nil && q.Sym.Default
	}
	versions := map[any]mavenver.Version{}
	var highest *mavenver.Version
	for i, q := range ps {
		a := anns[i]
		if a == nil {
			last := i == len(ps)-1 && q.Type != nil && q.Type.Ret != nil
			if !optional(q) && highest != nil && !last {
				c.errorf(q.P, "INVALID_NON_OPTIONAL_PARAMETER_POSITION", "a parameter without '@IntroducedAt' after one with it must be optional")
			}
			continue
		}
		s, _ := a.Str("version")
		v := mavenver.Parse(s)
		if q.Sym != nil {
			versions[q.Sym] = v
		}
		switch {
		case q.Vararg || ctor != nil && ctor[i].Modifiers.Vararg:
			c.errorf(a.P, "INVALID_VERSIONING_ON_VARARG", "'@IntroducedAt' cannot be used on vararg parameters")
		case ctor != nil && ctor[i].IsProp && cls != nil && (cls.Value || cls.Inline) && !c.fullValue(cls):
			c.errorf(a.P, "INVALID_VERSIONING_ON_VALUE_CLASS_PARAMETER", "'@IntroducedAt' cannot be used on value class properties")
		case !optional(q) && !m.Actual:
			c.errorf(a.P, "INVALID_VERSIONING_ON_NON_OPTIONAL", "'@IntroducedAt' can only be used on optional parameters")
		}
		if highest == nil || highest.Compare(v) <= 0 {
			highest = &v
		} else if !suppressed("NON_ASCENDING_VERSION_ANNOTATION") {
			c.errorf(a.P, "NON_ASCENDING_VERSION_ANNOTATION", "version %s of '@IntroducedAt' is lower than the earlier %s", s, highest.S)
		}
	}

	for i, q := range ps {
		if q.Default == nil {
			continue
		}
		var own *mavenver.Version
		if q.Sym != nil {
			if v, ok := versions[q.Sym]; ok {
				own = &v
			}
		} else if anns[i] != nil {
			continue
		}
		syntax.Inspect(q.Default, func(n any) bool {
			if n, ok := n.(*syntax.Ident); ok && n.Sym != nil {
				if v, ok := versions[n.Sym]; ok && (own == nil || own.Compare(v) < 0) {
					c.errorf(n.P, "INVALID_DEFAULT_VALUE_DEPENDENCY", "a default value cannot use a parameter of a newer version")
				}
			}
			return true
		})
	}
}

// versionLevels returns the older versions of a function or constructor
// with parameters ps, those of the primary constructor ctor if it isn't
// nil, which the code generator writes overloads for (see
// mavenver.Levels).
func versionLevels(ps []*syntax.Param, ctor []*syntax.CtorParam) []mavenver.Level {
	versions := make([]*string, len(ps))
	for i, q := range ps {
		a := introducedAt(q.Annotations)
		if a == nil && ctor != nil {
			a = introducedAt(ctor[i].Modifiers.Annotations)
		}
		if a != nil {
			s, _ := a.Str("version")
			versions[i] = &s
		}
	}
	return mavenver.Levels(versions)
}
