package check

import (
	"fmt"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// kc compiles multiplatform code for the JVM only: an actual declaration
// is an ordinary one, and the parser leaves expect declarations out of the
// program (syntax.File.Expects). ExpectView puts those without an actual
// declaration back, and matchExpects checks them against the actual ones.

// expectActual checks the program's expect declarations' bodies, and
// reports the expect and actual modifiers of a compilation that isn't
// multiplatform. matchExpects matches them, once signatures are resolved.
func expectActual(checkers []*Checker) {
	if len(checkers) > 0 && checkers[0].u.notMultiplatform {
		for _, c := range checkers {
			for _, d := range c.file.Expects {
				c.notMultiplatform(d)
				if cd, ok := d.(*syntax.ClassDecl); ok && !slices.Contains(c.file.Decls, d) {
					// Not declared, which reports these where it is.
					c.expectMembers(cd)
				}
			}
			for _, d := range c.file.Decls {
				c.notMultiplatform(d)
			}
		}
		sameModuleExpects(checkers)
	}
	for _, c := range checkers {
		for _, d := range c.file.Expects {
			c.checkExpect(d)
		}
		for _, d := range c.file.Decls {
			if isExpect(d) && !slices.Contains(c.file.Expects, d) {
				c.checkExpect(d)
			}
		}
	}
}

// notMultiplatform reports the expect and actual modifiers written on d
// and its members, as kotlinc does where the compilation isn't
// multiplatform (without -Xmulti-platform).
func (c *Checker) notMultiplatform(d syntax.Decl) {
	var m *syntax.Modifiers
	var members []syntax.Decl
	switch d := d.(type) {
	case *syntax.FunDecl:
		m = &d.Modifiers
	case *syntax.PropDecl:
		m = &d.Modifiers
	case *syntax.TypeAliasDecl:
		m = &d.Modifiers
	case *syntax.SecondaryCtor:
		m = &d.Modifiers
	case *syntax.ClassDecl:
		m, members = &d.Modifiers, d.Members
	case *syntax.CompanionBlock:
		members = d.Members
	}
	if m != nil {
		for _, w := range m.Written {
			if w.Name == "expect" || w.Name == "actual" {
				c.errorf(w.P, "NOT_A_MULTIPLATFORM_COMPILATION", "'expect' and 'actual' declarations can be used only in multiplatform projects (-Xmulti-platform)")
			}
		}
	}
	for _, d := range members {
		c.notMultiplatform(d)
	}
}

// actual reports whether d is marked actual.
func actual(d syntax.Decl) bool {
	switch d := d.(type) {
	case *syntax.FunDecl:
		return d.Actual
	case *syntax.PropDecl:
		return d.Actual
	case *syntax.ClassDecl:
		return d.Actual
	case *syntax.TypeAliasDecl:
		return d.Actual
	}
	return false
}

// checkExpect reports an expect declaration with a body or an
// initializer, also among an expect class's members.
func (c *Checker) checkExpect(d syntax.Decl) {
	switch d := d.(type) {
	case *syntax.FunDecl:
		if d.Body != nil || d.ExprBody != nil {
			c.errorf(d.P, "EXPECTED_DECLARATION_WITH_BODY", "'expect' declaration cannot have a body")
		}
	case *syntax.PropDecl:
		switch {
		case d.Init != nil:
			c.errorf(d.P, "EXPECTED_PROPERTY_INITIALIZER", "'expect' property cannot have an initializer")
		case d.Getter != nil && (d.Getter.Body != nil || d.Getter.ExprBody != nil):
			c.errorf(d.P, "EXPECTED_DECLARATION_WITH_BODY", "'expect' declaration cannot have a body")
		}
	case *syntax.TypeAliasDecl:
		c.errorf(d.Modifiers.PosOf("expect", d.P), "WRONG_MODIFIER_TARGET", "modifier 'expect' is not applicable to 'typealias'")
	case *syntax.ClassDecl:
		final := finalExpectClass(d)
		for _, m := range d.Members {
			switch m := m.(type) {
			case *syntax.InitBlock:
				c.errorf(m.P, "EXPECTED_DECLARATION_WITH_BODY", "'expect' declaration cannot have a body")
			case *syntax.TypeAliasDecl:
				if m.Expect {
					c.checkExpect(m)
				} else if m.Type != nil {
					c.errorf(m.Modifiers.Start(m.P), "EXPECTED_TYPEALIAS", "typealias in an 'expect' class must be 'actual' in the 'actual' class")
				}
			default:
				if mods := declModifiers(m); final && mods != nil && mods.Visibility == syntax.Protected {
					c.errorf(mods.PosOf("protected", declNamePos(m)), "WRONG_MODIFIER_CONTAINING_DECLARATION", "modifier 'protected' is not applicable inside 'final expect class'")
				}
				c.checkExpect(m)
			}
		}
	}
}

// finalExpectClass reports whether expect class d is final, whose members
// can't be protected: not open, abstract or sealed, nor an interface or
// an object, nor an enum class with entries with bodies or abstract
// members.
func finalExpectClass(d *syntax.ClassDecl) bool {
	if d.Open || d.Abstract || d.Sealed || d.Interface || d.Object || d.Annotation {
		return false
	}
	if d.Enum {
		for _, e := range d.Entries {
			if e.Body != nil {
				return false
			}
		}
		for _, m := range d.Members {
			if mods := declModifiers(m); mods != nil && mods.Abstract {
				return false
			}
		}
	}
	return true
}

// expectMembers reports the expect modifier written on the members of a
// class, an expect class's too, whose members are expect without it.
func (c *Checker) expectMembers(d *syntax.ClassDecl) {
	for _, m := range d.Members {
		if mods := declModifiers(m); mods == nil || mods.ExpectP.Line == 0 {
			continue
		}
		switch m := m.(type) {
		case *syntax.FunDecl:
			if m.Expect {
				c.errorf(m.ExpectP, "WRONG_MODIFIER_TARGET", "modifier 'expect' is not applicable to 'member function'")
			}
		case *syntax.PropDecl:
			if m.Expect {
				c.errorf(m.ExpectP, "WRONG_MODIFIER_TARGET", "modifier 'expect' is not applicable to 'member property'")
			}
		case *syntax.ClassDecl:
			if m.Expect {
				c.errorf(m.ExpectP, "WRONG_MODIFIER_TARGET", "modifier 'expect' is not applicable to 'nested class'")
			}
		}
	}
}

// inheritDefaults gives the parameters of actual functions and
// constructors the default values of their expect declarations', which
// Kotlin's actual declarations inherit and can't repeat: okio's actual
// ByteString.indexOf(other, fromIndex) has fromIndex = 0 of its expect
// declaration. The values are checked where the actual declarations are.
func inheritDefaults(files []*syntax.File) map[syntax.Expr]bool {
	expects := map[string][]*syntax.Param{}
	var collect func(prefix string, ds []syntax.Decl)
	collect = func(prefix string, ds []syntax.Decl) {
		for _, d := range ds {
			switch d := d.(type) {
			case *syntax.FunDecl:
				expects[expectFunKey(prefix, d.Name, d.Recv, d.Params)] = d.Params
			case *syntax.ClassDecl:
				p := prefix + d.Name + "."
				if d.CtorParams != nil {
					expects[expectFunKey(p, "<init>", nil, ctorParams(d.CtorParams))] = ctorParams(d.CtorParams)
				}
				for _, m := range d.Members {
					if s, ok := m.(*syntax.SecondaryCtor); ok {
						expects[expectFunKey(p, "<init>", nil, s.Params)] = s.Params
					}
				}
				collect(p, d.Members)
			}
		}
	}
	for _, f := range files {
		collect(f.Package+":", f.Expects)
	}
	if len(expects) == 0 {
		return nil
	}
	inherited := map[syntax.Expr]bool{}
	inherit := func(key string, ps []*syntax.Param) {
		e := expects[key]
		for i, p := range ps {
			if i < len(e) && p.Default == nil && e[i].Default != nil {
				p.Default = e[i].Default
				inherited[p.Default] = true
			}
		}
	}
	var visit func(prefix string, ds []syntax.Decl, actualCls bool)
	visit = func(prefix string, ds []syntax.Decl, actualCls bool) {
		for _, d := range ds {
			switch d := d.(type) {
			case *syntax.FunDecl:
				if d.Actual || actualCls {
					inherit(expectFunKey(prefix, d.Name, d.Recv, d.Params), d.Params)
				}
			case *syntax.SecondaryCtor:
				if d.Actual || actualCls {
					inherit(expectFunKey(prefix, "<init>", nil, d.Params), d.Params)
				}
			case *syntax.ClassDecl:
				p := prefix + d.Name + "."
				act := d.Actual || actualCls
				if act && d.CtorParams != nil {
					ps := ctorParams(d.CtorParams)
					inherit(expectFunKey(p, "<init>", nil, ps), ps)
				}
				visit(p, d.Members, act)
			}
		}
	}
	for _, f := range files {
		visit(f.Package+":", f.Decls, false)
	}
	return inherited
}

func ctorParams(cps []*syntax.CtorParam) []*syntax.Param {
	ps := make([]*syntax.Param, len(cps))
	for i, cp := range cps {
		ps[i] = &cp.Param
	}
	return ps
}

// expectFunKey identifies a function or constructor among expect and actual
// declarations by its name and the types of its receiver and parameters,
// as written.
func expectFunKey(prefix, name string, recv *syntax.TypeRef, ps []*syntax.Param) string {
	var b strings.Builder
	b.WriteString(prefix)
	b.WriteString(name)
	b.WriteByte('(')
	writeTypeRef(&b, recv)
	for _, p := range ps {
		b.WriteByte(',')
		if p.Vararg {
			b.WriteString("...")
		}
		writeTypeRef(&b, p.Type)
	}
	b.WriteByte(')')
	return b.String()
}

func writeTypeRef(b *strings.Builder, t *syntax.TypeRef) {
	if t == nil {
		return
	}
	if t.Recv != nil {
		writeTypeRef(b, t.Recv)
		b.WriteByte('.')
	}
	if t.Ret != nil {
		b.WriteByte('(')
		for _, p := range t.Params {
			writeTypeRef(b, p)
			b.WriteByte(',')
		}
		b.WriteString(")->")
		writeTypeRef(b, t.Ret)
	}
	// The last part of a qualified name, which the files may import.
	b.WriteString(t.Name[strings.LastIndexByte(t.Name, '.')+1:])
	if t.Args != nil {
		b.WriteByte('<')
		for _, a := range t.Args {
			if a.Type == nil {
				b.WriteByte('*')
			}
			writeTypeRef(b, a.Type)
			b.WriteByte(',')
		}
		b.WriteByte('>')
	}
	if t.Nullable {
		b.WriteByte('?')
	}
}

// ExpectView makes the expect declarations of files without an actual
// declaration among them declarations of the program, in the place they
// are written, as K2 has them in the session of their fragment: code in
// a common fragment resolves to them, and the platform's doesn't see what
// they lack. Those with an actual declaration stay out of the program, as
// the actual one stands for them. They all stay in File.Expects, which
// matchExpects matches. Code generation leaves out the declarations it
// puts in the program (Expect).
func ExpectView(files []*syntax.File) {
	type at struct {
		d syntax.Decl
		f *syntax.File
	}
	actuals := map[matchKey][]at{}
	aliases := map[string]string{}
	for _, f := range files {
		for _, d := range f.Decls {
			if k, ok := topKey(f.Package, d); ok && actual(d) {
				actuals[k] = append(actuals[k], at{d, f})
				if a, ok := d.(*syntax.TypeAliasDecl); ok && a.Type != nil {
					aliases[a.Name] = lastPart(a.Type.Name)
				}
			}
		}
	}
	m := &matcher{aliases: aliases, nested: nestedAliases(files), tops: topAliases(files)}
	for _, f := range files {
		for _, d := range f.Expects {
			k, ok := topKey(f.Package, d)
			if !ok {
				continue
			}
			paired := false
			for _, a := range actuals[k] {
				switch d.(type) {
				case *syntax.ClassDecl, *syntax.TypeAliasDecl:
					paired = true
				default:
					paired = paired || m.same(a.f, f, func(expect bool) string {
						if expect {
							return m.shape(d, nil)
						}
						return m.shape(a.d, nil)
					})
				}
			}
			if paired {
				continue
			}
			p := declNamePos(d)
			i := slices.IndexFunc(f.Decls, func(o syntax.Decl) bool {
				q := declNamePos(o)
				return q.Line > p.Line || q.Line == p.Line && q.Col > p.Col
			})
			if i < 0 {
				i = len(f.Decls)
			}
			f.Decls = slices.Insert(f.Decls, i, d)
			switch d := d.(type) {
			case *syntax.ClassDecl:
				markExpectMembers(d)
			case *syntax.PropDecl:
				expectAccessors(d)
			}
		}
	}
}

// DropExpects leaves the expect declarations that ExpectView put in the
// program out of files, for code generation: the JVM has their actual
// declarations, or nothing.
func DropExpects(files []*syntax.File) {
	for _, f := range files {
		if len(f.Expects) > 0 {
			f.Decls = slices.DeleteFunc(f.Decls, isExpect)
		}
	}
}

// markExpectMembers marks the members of expect class d, its constructors
// and the members of its nested classes expect, as they are without the
// modifier.
func markExpectMembers(d *syntax.ClassDecl) {
	d.CtorMods.Expect = true
	mark := func(m syntax.Decl) {
		switch m := m.(type) {
		case *syntax.FunDecl:
			m.Expect = true
		case *syntax.PropDecl:
			m.Expect = true
			expectAccessors(m)
		case *syntax.SecondaryCtor:
			m.Expect = true
		case *syntax.ClassDecl:
			m.Expect = true
			markExpectMembers(m)
		}
	}
	for _, m := range d.Members {
		if b, ok := m.(*syntax.CompanionBlock); ok {
			for _, bm := range b.Members {
				mark(bm)
			}
			continue
		}
		mark(m)
	}
}

// expectAccessors gives expect extension property d the accessors it
// declares without bodies: an extension property has no field, so the
// checker resolves the types of one with a getter only.
func expectAccessors(d *syntax.PropDecl) {
	if d.Recv == nil || d.Getter != nil {
		return
	}
	d.Getter = &syntax.FunDecl{P: d.P, Name: "get", Property: d.Name, Ret: d.Type}
	if d.Mutable && d.Setter == nil {
		d.Setter = &syntax.FunDecl{P: d.P, Name: "set", Property: d.Name, Params: []*syntax.Param{{P: d.P, Name: "value"}}}
	}
}

// expectClass reports whether class s is an expect class of the program.
func expectClass(s *types.ClassSym) bool {
	d, ok := s.Decl.(*syntax.ClassDecl)
	return ok && s != nil && d.Expect
}

// OptionalExpect is an annotation class marked @OptionalExpectation
// without an actual class, of File.
type OptionalExpect struct {
	File *syntax.File
	Decl *syntax.ClassDecl
}

// OptionalExpects returns the annotation classes of files marked
// @OptionalExpectation that ExpectView made declarations of the program
// for want of an actual class: kotlinc writes them in the module's
// .kotlin_module file, from which other modules' common code sees them.
func OptionalExpects(files []*syntax.File) []OptionalExpect {
	var out []OptionalExpect
	for _, f := range files {
		if len(f.Expects) == 0 {
			continue
		}
		for _, d := range f.Decls {
			if cd, ok := d.(*syntax.ClassDecl); ok && isExpect(d) && optionalExpectation(d) {
				out = append(out, OptionalExpect{f, cd})
			}
		}
	}
	return out
}

// unhideActuals makes the top-level actual functions of a multiplatform
// module that are deprecated with level HIDDEN, where their expect
// functions aren't, visible: K2 resolves the common fragments' calls to
// the expect function, which the actual one then stands for, and only
// the platform's code doesn't see it. The checker resolves common code
// against the actual function, so it can't be hidden; the opt-in walker
// reports the platform's uses as unresolved (u.hiddenActuals).
func unhideActuals(checkers []*Checker) {
	if len(checkers) == 0 || len(checkers[0].u.fragments) == 0 {
		return
	}
	u := checkers[0].u
	m := &matcher{aliases: map[string]string{}, nested: nestedAliases(checkerFiles(checkers)), tops: topAliases(checkerFiles(checkers))}
	visible := map[matchKey]map[string]bool{}
	for _, c := range checkers {
		for _, d := range c.file.Expects {
			fd, ok := d.(*syntax.FunDecl)
			if !ok || fd.Hidden() {
				continue
			}
			if k, ok := topKey(c.file.Package, d); ok {
				if visible[k] == nil {
					visible[k] = map[string]bool{}
				}
				m.in = c.file
				visible[k][m.shape(d, nil)] = true
			}
		}
	}
	if len(visible) == 0 {
		return
	}
	for _, c := range checkers {
		for _, d := range c.file.Decls {
			fd, ok := d.(*syntax.FunDecl)
			if !ok || !fd.Actual || fd.Sym == nil || !fd.Sym.Hidden {
				continue
			}
			m.in = c.file
			if k, ok := topKey(c.file.Package, d); ok && visible[k][m.shape(d, nil)] {
				fd.Sym.Hidden = false
				if u.hiddenActuals == nil {
					u.hiddenActuals = map[*types.FunSym]bool{}
				}
				u.hiddenActuals[fd.Sym] = true
			}
		}
	}
}

// sameModuleExpects reports, in a compilation that isn't multiplatform,
// each top-level expect declaration and the actual one of the same
// package that corresponds to it, at their names, as K2 does: a class,
// an interface or an object of its name, a property of its name, or a
// function of its name and parameter types, as written.
func sameModuleExpects(checkers []*Checker) {
	type decl struct {
		c *Checker
		p syntax.Pos
	}
	key := func(c *Checker, d syntax.Decl) (string, syntax.Pos, bool) {
		pkg := c.file.Package + "/"
		switch d := d.(type) {
		case *syntax.ClassDecl:
			return pkg + "class " + d.Name, d.NameP, d.NameP.Line > 0
		case *syntax.PropDecl:
			if d.Recv != nil {
				return "", syntax.Pos{}, false
			}
			return pkg + "val " + d.Name, d.NameP, d.NameP.Line > 0
		case *syntax.FunDecl:
			if d.Recv != nil || len(d.TypeParams) > 0 {
				return "", syntax.Pos{}, false
			}
			k := pkg + "fun " + d.Name + "("
			for _, p := range d.Params {
				if p.Type == nil {
					return "", syntax.Pos{}, false
				}
				k += writtenType(p.Type) + ","
			}
			return k + ")", d.NameP, d.NameP.Line > 0
		}
		return "", syntax.Pos{}, false
	}
	expects, actuals := map[string][]decl{}, map[string][]decl{}
	for _, c := range checkers {
		for _, d := range c.file.Expects {
			if k, p, ok := key(c, d); ok {
				expects[k] = append(expects[k], decl{c, p})
			}
		}
		for _, d := range c.file.Decls {
			if !actual(d) {
				continue
			}
			if k, p, ok := key(c, d); ok {
				actuals[k] = append(actuals[k], decl{c, p})
			}
		}
	}
	for k, es := range expects {
		as := actuals[k]
		if len(as) == 0 {
			continue
		}
		name := k[strings.LastIndex(k, " ")+1:]
		if i := strings.Index(name, "("); i >= 0 {
			name = name[:i]
		}
		for _, d := range append(es, as...) {
			d.c.errorf(d.p, "EXPECT_AND_ACTUAL_IN_THE_SAME_MODULE", "%s: 'expect' and corresponding 'actual' are declared in the same module", name)
		}
	}
}

// writtenType spells t as written, for matching declarations by their
// parameters' types.
func writtenType(t *syntax.TypeRef) string {
	if t == nil {
		return "*"
	}
	s := t.Name
	if t.Recv != nil {
		s += writtenType(t.Recv) + "."
	}
	if t.Ret != nil {
		s += "("
		for _, p := range t.Params {
			s += writtenType(p) + ","
		}
		s += ")->" + writtenType(t.Ret)
	}
	if len(t.Args) > 0 {
		s += "<"
		for _, a := range t.Args {
			s += fmt.Sprint(a.Variance) + writtenType(a.Type) + ","
		}
		s += ">"
	}
	if t.Nullable {
		s += "?"
	}
	return s
}
