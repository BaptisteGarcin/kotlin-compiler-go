package check

import (
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// expectIgnorability reports ACTUAL_IGNORABILITY_NOT_MATCH_EXPECT of the
// actual declarations of c's file whose return value statuses don't match
// their expect declarations', as K2's
// FirMustUseReturnValueStatusComponent.isExpectActualIgnorabilityCompatible
// judges them, once returnValueStatuses has computed them: a must-use
// expect declaration needs a must-use actual one, and another an actual
// one that isn't must-use. A member that the actual class inherits, or of
// a typealias's class, may also be unspecified, or stand for an
// unspecified expect one. Neither is judged if it returns Unit, Nothing
// or an error type. An actual class's member that stands for an expect
// one without being declared actual is reported on the class.
func (c *Checker) expectIgnorability() {
	if c.u.returnValues == ReturnValueDisable {
		return
	}
	for _, p := range c.expectPairs {
		es, ok := p.ec.expectReturnValue(p.e, p.eclasses)
		if !ok || expectIgnorableType(p.e) {
			continue
		}
		var as types.ReturnValue
		var at types.Type
		switch {
		case p.a != nil:
			var known bool
			as, at, known = actualReturnValue(p.a, p.acls)
			if !known {
				continue
			}
		case p.sym != nil:
			switch s := p.sym.(type) {
			case *types.FunSym:
				as, at = c.returnValueOf(s), s.Ret
			case *types.VarSym:
				as, at = s.ReturnValue, s.Type
			}
		}
		if ignorableType(at) {
			continue
		}
		if !p.direct && (es == types.ReturnUnspecified || as == types.ReturnUnspecified) {
			continue
		}
		if es == types.ReturnMustUse && as == types.ReturnMustUse || es != types.ReturnMustUse && as != types.ReturnMustUse {
			continue
		}
		c.warnf(p.at, "ACTUAL_IGNORABILITY_NOT_MATCH_EXPECT",
			"Ignorability statuses for 'expect' and 'actual' declarations are different. 'expect' declaration %s is '%s' and 'actual' declaration %s is '%s'. Different statuses may result in inconsistent and incorrect warnings.",
			p.expectDesc(), statusName(es), p.actualDesc(), statusName(as))
	}
}

// expectReturnValue returns the return value status of expect
// declaration d of c's file, a member of classes (outermost first), as
// computeReturnValue would compute it, from its annotations, its
// classes' and its file's: the expect declarations that an actual one
// matches aren't declarations of the program, which returnValueStatuses
// computes. It returns false for an override, which inherits its status.
func (c *Checker) expectReturnValue(d syntax.Decl, classes []*syntax.ClassDecl) (types.ReturnValue, bool) {
	var mods *syntax.Modifiers
	switch d := d.(type) {
	case *syntax.FunDecl:
		mods = &d.Modifiers
	case *syntax.PropDecl:
		mods = &d.Modifiers
	case *syntax.SecondaryCtor:
		mods = &d.Modifiers
	default:
		return 0, false
	}
	if mods.Override {
		return 0, false
	}
	if c.rvAnnotated(mods.Annotations, "", ignorableAnnotations) {
		return types.ReturnIgnorable, true
	}
	if c.u.returnValues == ReturnValueFull || c.rvAnnotated(mods.Annotations, "", mustUseAnnotations) {
		return types.ReturnMustUse, true
	}
	for i := len(classes) - 1; i >= 0; i-- {
		if c.rvAnnotated(classes[i].Annotations, "", mustUseAnnotations) {
			return types.ReturnMustUse, true
		}
	}
	if c.rvAnnotated(c.file.Annotations, "file", mustUseAnnotations) {
		return types.ReturnMustUse, true
	}
	return types.ReturnUnspecified, true
}

// actualReturnValue returns the return value status and the type of
// actual declaration a, a member of class acls or top-level, or false if
// it isn't resolved.
func actualReturnValue(a syntax.Decl, acls *syntax.ClassDecl) (types.ReturnValue, types.Type, bool) {
	switch a := a.(type) {
	case *syntax.FunDecl:
		if a.Sym != nil {
			return a.Sym.ReturnValue, a.Sym.Ret, true
		}
	case *syntax.PropDecl:
		if a.Sym != nil {
			return a.Sym.ReturnValue, a.Sym.Type, true
		}
	case *syntax.SecondaryCtor:
		if a.Sym != nil {
			return a.Sym.ReturnValue, types.Type{K: types.Class}, true
		}
		// The primary constructor, as primaryCtor makes it.
		if acls != nil && acls.Sym != nil && acls.Sym.Ctor != nil {
			return acls.Sym.Ctor.ReturnValue, types.Type{K: types.Class}, true
		}
	}
	return 0, types.Type{}, false
}

// ignorableType reports whether t is a type whose values K2 never
// reports unused: an error type, Nothing, Unit or java.lang.Void.
func ignorableType(t types.Type) bool {
	switch t.K {
	case types.Invalid, types.Nothing:
		return true
	case types.Unit:
		return !t.N
	case types.Class:
		return !t.N && t.C != nil && t.C.Name == "java/lang/Void"
	}
	return false
}

// expectIgnorableType reports whether expect declaration d is written to
// return Unit or Nothing, which ignorableType doesn't judge of the actual
// declaration if its type is inferred.
func expectIgnorableType(d syntax.Decl) bool {
	var t *syntax.TypeRef
	switch d := d.(type) {
	case *syntax.FunDecl:
		if d.Ret == nil {
			return true // Unit
		}
		t = d.Ret
	case *syntax.PropDecl:
		t = d.Type
	}
	if t == nil || t.Nullable || t.Ret != nil || t.Args != nil {
		return false
	}
	switch t.Name {
	case "Unit", "kotlin.Unit", "Nothing", "kotlin.Nothing":
		return true
	}
	return false
}

// statusName names status s as K2's messages do.
func statusName(s types.ReturnValue) string {
	switch s {
	case types.ReturnMustUse:
		return "must-use"
	case types.ReturnIgnorable:
		return "ignorable"
	}
	return "unspecified (implicitly ignorable)"
}

// expectDesc describes p's expect declaration as K2's messages do:
// 'expect fun x(): String' defined in 'Foo'.
func (p expectPair) expectDesc() string {
	in := ""
	if len(p.eclasses) > 0 {
		in = p.eclasses[len(p.eclasses)-1].Name
	}
	return describeDecl("expect ", p.e, in)
}

// actualDesc describes p's actual declaration as K2's messages do.
func (p expectPair) actualDesc() string {
	if p.a != nil {
		prefix := ""
		if isActualDecl(p.a) {
			prefix = "actual "
		}
		return describeDecl(prefix, p.a, p.owner)
	}
	var b strings.Builder
	switch s := p.sym.(type) {
	case *types.FunSym:
		b.WriteString("fun " + s.Name + "(")
		for i, q := range s.Params {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(q.Name + ": " + q.Type.String())
		}
		b.WriteString("): " + s.Ret.String())
	case *types.VarSym:
		b.WriteString("val " + s.Name + ": " + s.Type.String())
	}
	return quoteIn(b.String(), p.owner)
}

// describeDecl describes declaration d as written, a member of class in
// (empty at top level), with the modifier prefix.
func describeDecl(prefix string, d syntax.Decl, in string) string {
	var b strings.Builder
	b.WriteString(prefix)
	switch d := d.(type) {
	case *syntax.FunDecl:
		b.WriteString("fun " + d.Name)
		writeParamsText(&b, d.Params)
		b.WriteString(": ")
		if d.Ret == nil {
			b.WriteString("Unit")
		} else {
			writeTypeText(&b, d.Ret)
		}
	case *syntax.PropDecl:
		b.WriteString(valVar(d.Mutable) + " " + d.Name)
		if d.Type != nil {
			b.WriteString(": ")
			writeTypeText(&b, d.Type)
		}
	case *syntax.SecondaryCtor:
		b.WriteString("constructor")
		writeParamsText(&b, d.Params)
		if in != "" {
			b.WriteString(": " + in)
		}
	}
	return quoteIn(b.String(), in)
}

func quoteIn(s, in string) string {
	if in == "" {
		return "'" + s + "'"
	}
	return "'" + s + "' defined in '" + in + "'"
}

func writeParamsText(b *strings.Builder, ps []*syntax.Param) {
	b.WriteByte('(')
	for i, p := range ps {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(p.Name + ": ")
		writeTypeText(b, p.Type)
	}
	b.WriteByte(')')
}

// writeTypeText writes type t as written, with simple names.
func writeTypeText(b *strings.Builder, t *syntax.TypeRef) {
	if t == nil {
		return
	}
	if t.Ret != nil {
		if t.Recv != nil {
			writeTypeText(b, t.Recv)
			b.WriteByte('.')
		}
		b.WriteByte('(')
		for i, p := range t.Params {
			if i > 0 {
				b.WriteString(", ")
			}
			writeTypeText(b, p)
		}
		b.WriteString(") -> ")
		writeTypeText(b, t.Ret)
		if t.Nullable {
			b.WriteByte('?')
		}
		return
	}
	b.WriteString(lastPart(t.Name))
	if t.Args != nil {
		b.WriteByte('<')
		for i, a := range t.Args {
			if i > 0 {
				b.WriteString(", ")
			}
			if a.Type == nil {
				b.WriteByte('*')
			}
			writeTypeText(b, a.Type)
		}
		b.WriteByte('>')
	}
	if t.Nullable {
		b.WriteByte('?')
	}
}
