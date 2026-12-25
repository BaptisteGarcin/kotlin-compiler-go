package check

import (
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// refDelegate sets RefDelegate on property d, a class's or a top-level
// one, if it is delegated to a property reference whose getValue and
// setValue are the standard library's, as kotlinc's
// PropertyReferenceDelegationLowering optimizes it: val x by ::p, s::p
// or O::p, of a property without context parameters, with at most a
// bound receiver. Its field then holds the receiver, x$receiver, only if
// the accessors can't evaluate it again (see stableRecv).
func refDelegate(d *syntax.PropDecl) {
	f := d.Field
	if f == nil || f.Sym == nil || d.Sym == nil || d.Recv != nil || len(d.Sym.Contexts) > 0 || d.Getter == nil {
		return
	}
	switch o := d.Sym.Owner; {
	case d.Sym.Kind == types.Global:
	case d.Sym.Kind == types.Prop && o != nil && !o.Value && !o.Interface && !o.Annotation:
	default:
		return
	}
	l, ok := f.Init.(*syntax.Lambda)
	if !ok || l.Ref == nil || l.KProp == nil || l.KFun != nil || len(l.Ctx) > 0 || len(l.ParamSyms()) > 0 || len(refContexts(l)) > 0 {
		return
	}
	k := l.KProp
	switch {
	case k.Getter != nil && (k.Getter.Ext || len(k.Getter.Contexts) > 0):
		return // an extension property's
	case k.Getter == nil && (k.Prop == nil || len(k.Prop.Contexts) > 0):
		return
	case d.Mutable && k.Set == nil:
		return
	}
	if !stdRefAccessor(d.Getter.ExprBody) || d.Setter != nil && !stdRefAccessor(d.Setter.ExprBody) {
		return // a getValue of the program's
	}
	if len(f.Annotations) > 0 {
		return // @delegate: annotations, on the field kotlinc then keeps
	}
	keeps := k.Bound && !stableRecv(l.Ref.BoundExpr)
	if keeps && d.Sym.Owner != nil && d.Sym.Owner.CompanionOf != nil {
		return // a companion's receiver field, which kc doesn't place in the outer class
	}
	d.RefDelegate = l
	d.Getter.RefDelegate = d
	if d.Setter != nil {
		d.Setter.RefDelegate = d
	}
	// The field: x$receiver, or the receiver's evaluation where the
	// property is initialized, without one.
	f.KeepsRecv = keeps
	switch b := l.Ref.BoundExpr; {
	case keeps:
		f.Name = d.Name + "$receiver"
		f.Sym.Name, f.Sym.Type = f.Name, l.Ref.Bound.Type
		f.Init = b
	case k.Bound && !pure(b):
		f.Init = b
	default:
		f.Init = nil
	}
}

// pure reports whether evaluating receiver x, which stableRecv accepts,
// has no effect that kotlinc keeps: this, but not this@Outer, or a
// constant.
func pure(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.This:
		return x.Recv == nil // this@Outer reads the outer instance's field
	case *syntax.IntLit, *syntax.StringLit, *syntax.BoolLit, *syntax.CharLit, *syntax.FloatLit:
		return true
	}
	return false
}

// refContexts returns the context arguments that reference l binds.
func refContexts(l *syntax.Lambda) []*types.VarSym {
	if l.KProp == nil || l.KProp.Prop == nil {
		return nil
	}
	return l.KProp.Prop.Contexts
}

// stdRefAccessor reports whether x is a call of the standard library's
// getValue or setValue of a property reference, which reads or writes
// the property.
func stdRefAccessor(x syntax.Expr) bool {
	call, ok := x.(*syntax.Call)
	return ok && call.Sym != nil && call.Sym.Facade == "kotlin/PropertyReferenceDelegatesKt"
}

// stableRecv reports whether receiver x of a property reference that a
// property is delegated to, evaluated once where the property is
// initialized, has the same value when its accessors evaluate it again,
// as kotlinc's PropertyReferenceDelegationLowering judges it: this, an
// object, a constant, or the read of a final property with a backing
// field and the default getter, whose receiver is one too.
func stableRecv(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.This:
		return true // the instance, or an outer class's, this@Outer
	case *syntax.IntLit, *syntax.StringLit, *syntax.BoolLit, *syntax.CharLit, *syntax.FloatLit:
		return true
	case *syntax.Ident:
		if x.Object != nil {
			return true
		}
		return x.Getter == nil && finalField(x.Sym)
	case *syntax.Member:
		if x.Object != nil {
			return true
		}
		return x.Getter == nil && x.Field == nil && !x.Safe && finalField(x.Prop) && stableRecv(x.X)
	}
	return false
}

// finalField reports whether p is a final val of a class or top-level
// with a backing field and the default getter.
func finalField(p *types.VarSym) bool {
	if p == nil || p.Mutable || p.Getter != nil || p.Abstract || p.Delegate != nil || !p.HasField() || len(p.Contexts) > 0 {
		return false
	}
	switch p.Kind {
	case types.Global:
		return true
	case types.Prop:
		return p.Final || p.Owner != nil && p.Owner.Final
	}
	return false
}
