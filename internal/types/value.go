package types

import (
	"crypto/md5"
	"encoding/base64"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// Value classes, @JvmInline value class Code(val code: Int), are on the
// JVM the value of their one property, the underlying value: a Code is an
// int. Where the value class's type isn't known, as an Any, an interface
// or a type argument, the value is boxed, an instance of the class.

// IsValue reports whether t is a value class type, nullable or not.
func IsValue(t Type) bool {
	return t.K == Class && t.C.Value && t.C.Underlying != nil
}

// RecursiveValue reports whether the underlying value of value class c
// is, through value classes of value classes and type parameters bounded
// by one, of value class c, which
// kotlinc rejects: c's representation would have no end.
func RecursiveValue(c *ClassSym) bool {
	seen := map[*ClassSym]bool{}
	for d := c; d != nil && d.Value && d.Underlying != nil && !seen[d]; {
		seen[d] = true
		t := HeldAs(d.Underlying.Type) // V's, of a T : V
		if t.K != Class {
			return false
		}
		if t.C == c {
			return true
		}
		d = t.C
	}
	return false
}

// Unboxed reports whether values of type t are held unboxed, as their
// underlying values: those of a value class type, and of the nullable
// type too if the underlying value is a reference that can't be null, so
// that null tells them apart. So are those of a type parameter bounded by
// one (see HeldAs).
func Unboxed(t Type) bool {
	t = HeldAs(t)
	if !IsValue(t) || t.B {
		return false
	}
	if !t.N {
		return true
	}
	r := Repr(t.C.Underlying.Type) // through value classes of value classes
	return !MayBeNull(r) && !r.IsPrimitive()
}

// Repr returns the type that represents values of type t on the JVM: the
// underlying type for an unboxed value class type, the primitive type for
// a type parameter bounded by one, t for others.
func Repr(t Type) Type {
	t = HeldAs(t)
	if !Unboxed(t) {
		return t
	}
	r := Repr(t.C.Underlying.Type)
	if t.N {
		r = r.Nullable()
	}
	return r
}

// Boxed returns the boxed form of value class type t, or of a type
// parameter bounded by one.
func Boxed(t Type) Type {
	t = HeldAs(t)
	t.B = true
	return t
}

// BoxedDesc returns the descriptor of the boxed form of values of type t:
// for a value class, its instances, whether t is unboxed or not.
func BoxedDesc(t Type) string {
	t = HeldAs(t)
	if IsValue(t) {
		return "L" + t.C.Name + ";"
	}
	d, _ := Desc(t.Nullable())
	return d
}

// mangledName returns the JVM name of a function of the program: as
// kotlinc names it, its name and a hash of its parameters' types if any
// is a value class other than Result, or of its result too if it is a
// member that returns one. A member of a value class without such a hash
// has the suffix -impl: it is a static method that takes the instance
// first.
func mangledName(f *FunSym) string {
	member := f.Owner != nil // an object's @JvmStatic function too
	retMangles := member && IsValue(HeldAs(f.Ret)) && !f.ComposableGetter
	mangle := retMangles
	if f.Ext && Mangles(f.Recv) {
		mangle = true
	}
	for _, p := range f.Params {
		if Mangles(p.Type) {
			mangle = true
		}
	}
	switch {
	case mangle:
		var ps []Type
		if f.Ext {
			ps = append(ps, f.Recv)
		}
		for _, p := range f.Params {
			ps = append(ps, defaultType(f, p))
		}
		if f.Suspend {
			ps = append(ps, AnyType) // the continuation
		}
		if f.Composable {
			// The Composer, the change flags and the masks of the
			// omitted arguments, as with kotlinc's Compose plugin.
			for range 1 + f.Changed + f.Defaults {
				ps = append(ps, AnyType)
			}
		}
		var ret *Type
		if retMangles {
			ret = &f.Ret
		}
		return f.Name + "-" + Mangle(ps, ret)
	case member && f.Owner.Value && !f.ComposableGetter:
		// A composable getter keeps its name, as with kotlinc's plugin.
		return f.Name + "-impl"
	}
	return f.Name
}

// NullDefault reports whether the method for omitted arguments, or a
// composable function that takes them itself (see TakesMasks), takes
// parameter p, which has a default value, as one of a nullable type, null
// if it is omitted: one of a value class, or of a type parameter bounded
// by one or by a primitive type. A value class over a primitive isn't, and
// neither is a type parameter bounded by another, U : T.
func NullDefault(p *VarSym) bool {
	if !p.Default {
		return false
	}
	t := HeldAs(p.Type)
	if p.Type.IsParam() {
		return !p.Type.Param().ErasureBound().IsParam() && (t.IsPrimitive() || IsValue(t))
	}
	return IsValue(t) && !primitiveUnder(t)
}

// BoxedDefault reports whether p, for which NullDefault holds, is boxed
// there: one held unboxed whose nullable type isn't, as its underlying
// value can't stand for null, as Result's Any?.
func BoxedDefault(p *VarSym) bool {
	if !NullDefault(p) {
		return false
	}
	t := HeldAs(p.Type)
	return t.IsPrimitive() || Unboxed(t) && !Unboxed(t.Nullable())
}

// primitiveUnder reports whether the underlying value of value class type
// t is a primitive to kotlinc: through other value classes, but not
// through a type parameter bounded by one.
func primitiveUnder(t Type) bool {
	for t.K == Class && IsValue(t) {
		if t.N {
			return false
		}
		t = t.C.Underlying.Type
	}
	h := HeldAs(t)
	return h.IsPrimitive()
}

// BoxDefaults returns descriptor d, which takes params last, or before a
// continuation, with those that BoxedDefault reports boxed.
func BoxDefaults(d string, params []*VarSym) string {
	pds := classfile.DescParams(d)
	at := len(pds) - len(params)
	for i, p := range params {
		if pd, _ := ParamDesc(p.Type); at > 0 && pds[at+i] != pd {
			at-- // a suspend function's: its continuation is last
			break
		}
	}
	for i, p := range params {
		if BoxedDefault(p) {
			pds[at+i] = BoxedDesc(HeldAs(p.Type))
		}
	}
	return "(" + strings.Join(pds, "") + d[strings.IndexByte(d, ')'):]
}

// TakesMasks reports whether f is a composable function that takes the
// masks of its omitted arguments itself: as Compose's compiler plugin
// does, it takes those that BoxedDefault reports boxed, and its name's
// hash has those that NullDefault reports as nullable.
func TakesMasks(f *FunSym) bool { return f.Composable && f.Defaults > 0 }

// defaultType returns the type of parameter p of f in the hash of f's
// name.
func defaultType(f *FunSym, p *VarSym) Type {
	if TakesMasks(f) && NullDefault(p) {
		return p.Type.Nullable()
	}
	return p.Type
}

// ComposeDefaultsJVM returns the JVM name of the method that computes the
// omitted arguments of f, an open composable function (see
// FunSym.ComposeDefaults): name$default, with a hash of its parameters'
// types, f's, its class, f's receiver and the Composer and ints, if f's
// own name has one. With compat, it is that of the method that takes
// arguments as f declares them: see ComposeCompat.
func ComposeDefaultsJVM(f *FunSym, compat bool) string {
	g := FunSym{Name: f.Name + "$default", Owner: f.Owner, Ret: f.Ret, Module: f.Module, Composable: true, Changed: f.Changed, Defaults: DefaultInts(len(f.Params))}
	g.Params = append(g.Params, f.Params...)
	g.Params = append(g.Params, &VarSym{Type: AnyType})
	if f.Ext {
		g.Params = append(g.Params, &VarSym{Type: f.Recv})
	}
	if compat {
		return CompatJVM(&g)
	}
	return g.JVM()
}

// CompatJVM returns the JVM name of the method that takes the masks of
// f's omitted arguments, but its parameters as f declares them: see
// ComposeCompat.
func CompatJVM(f *FunSym) string {
	g := *f
	g.JVMName = ""
	g.Params = make([]*VarSym, len(f.Params))
	for i, p := range f.Params {
		g.Params[i] = &VarSym{Type: p.Type}
	}
	return g.JVM()
}

// ComposeCompat reports whether Compose's compiler plugin keeps, hidden,
// the method of composable function f that takes the masks of omitted
// arguments, but its parameters as f declares them, for code compiled
// when it took those: f is public and a parameter with a default value is
// of a value class whose underlying value is a reference that isn't
// nullable, or of a type parameter bounded by a value class.
func ComposeCompat(f *FunSym) bool {
	for _, p := range f.Params {
		t := HeldAs(p.Type)
		if !p.Default || !IsValue(t) || t.N {
			continue
		}
		if p.Type.IsParam() {
			return true
		}
		if u := Repr(t); !primitiveUnder(t) && !MayBeNull(u) {
			return true
		}
	}
	return false
}

// Mangles reports whether a parameter of type t gives a function a
// mangled name: as with kotlinc, one of a value class other than
// kotlin.Result, whose functions keep their names, or a type parameter
// bounded by one.
func Mangles(t Type) bool {
	t = HeldAs(t)
	return IsValue(t) && t.C.KotlinName != "kotlin/Result"
}

// InstanceJVM returns the JVM name of the instance method of member f:
// for a value class's member, which is a static method, that of the
// method that overrides a supertype's, without -impl.
func InstanceJVM(f *FunSym) string {
	name := f.JVM()
	if f.Owner != nil && f.Owner.Value && strings.HasSuffix(name, "-impl"+f.Module) {
		return strings.TrimSuffix(name, "-impl"+f.Module) + f.Module
	}
	return name
}

// Mangle returns the hash that kotlinc appends to the name of a function
// whose parameters' types are params (an extension's receiver first) and
// whose result, if ret isn't nil, has a value class type. It is the first
// 5 bytes of the MD5 of the types, in base64: each value class type as
// L<qualified name>; with ? if nullable, the others as _, then the result
// after a colon.
func Mangle(params []Type, ret *Type) string {
	var sb strings.Builder
	for _, t := range params {
		sb.WriteString(mangleElem(t))
	}
	if ret != nil {
		sb.WriteByte(':')
		sb.WriteString(mangleElem(*ret))
	}
	sum := md5.Sum([]byte(sb.String()))
	s := base64.StdEncoding.EncodeToString(sum[:5])[:7]
	return strings.NewReplacer("/", "_", "+", "-").Replace(s)
}

func mangleElem(t Type) string {
	null := t.N
	if t.K == TypeParam && !t.D {
		null = HeldAs(t).N // a T : V? is nullable, and a T & Any isn't
	}
	t = HeldAs(t)
	if !IsValue(t) {
		return "_"
	}
	name := t.C.KotlinName
	if name == "" {
		name = t.C.Name
	}
	s := "L" + strings.NewReplacer("/", ".", "$", ".").Replace(name)
	if null {
		s += "?"
	}
	return s + ";"
}

// GetterJVM returns the JVM name of the getter of property p: for a class
// property of a value class type, with a hash, and for a property of a
// value class other than its underlying one, the static method's, with
// -impl.
func GetterJVM(p *VarSym) string {
	if p.JVMGetter != "" {
		return p.JVMGetter
	}
	name := GetterName(p.Name)
	switch {
	case p.Owner != nil && IsValue(HeldAs(p.Type)) && !p.Composable:
		name += "-" + Mangle(nil, &p.Type)
	case p.Owner != nil && p.Owner.Value && p != p.Owner.Underlying && !p.Composable:
		name += "-impl"
	}
	return name + p.Module
}

// SetterJVM returns the JVM name of the setter of class property p.
func SetterJVM(p *VarSym) string {
	if p.JVMSetter != "" {
		return p.JVMSetter
	}
	name := SetterName(p.Name)
	if IsValue(HeldAs(p.Type)) {
		name += "-" + Mangle([]Type{p.Type}, nil)
	}
	if p.Module == "" {
		return name + p.SetterModule
	}
	return name + p.Module
}
