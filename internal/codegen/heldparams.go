package codegen

import (
	"reflect"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// LowerHeldParams replaces the type parameters bounded by a primitive
// type or a value class, T of <T : Int>, by the type in the types of the
// files' expressions, before any file is generated: a value of T is an
// int, as with kotlinc (see types.HeldAs), and its code is that of an
// Int's. The
// types of declarations, which signatures and metadata need, and those
// that name T as a type, as a reified T's, keep it.
func LowerHeldParams(files []*syntax.File) {
	for _, f := range files {
		if len(f.HeldParams) == 0 {
			continue
		}
		s := types.Subst{}
		for _, p := range f.HeldParams {
			s[p] = types.Arg{T: types.HeldAs(types.ParamType(p))}
		}
		lowerTypes(reflect.ValueOf(f), s, map[uintptr]bool{})
	}
}

var (
	typeType    = reflect.TypeFor[types.Type]()
	typeRefType = reflect.TypeFor[*syntax.TypeRef]()
	syntaxPkg   = reflect.TypeFor[syntax.File]().PkgPath()
)

// namedTypes are the fields that hold a type as the program names it, or
// a declaration's.
var namedTypes = map[string]bool{
	"SuperType.T": true, "AnnotationValue.Type": true, "FunDecl.EqualsBound": true, "InheritedBridge.Ret": true,
	"Member.Reified": true, "Call.Reified": true, "Call.ContractTypes": true, "CallableRef.Recv": true,
	"Is.Target": true, "As.Target": true, "WhenCond.Target": true,
}

// lowerTypes applies s to the types in the fields of the syntax nodes
// that v leads to, but for namedTypes. seen holds the nodes it has been
// to, as a node can point back to one around it.
func lowerTypes(v reflect.Value, s types.Subst, seen map[uintptr]bool) {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() || v.Type() == typeRefType || seen[v.Pointer()] {
			return
		}
		if e := v.Type().Elem(); e.Kind() != reflect.Struct || e.PkgPath() != syntaxPkg {
			return // a symbol
		}
		seen[v.Pointer()] = true
		lowerTypes(v.Elem(), s, seen)
	case reflect.Interface:
		if !v.IsNil() {
			lowerTypes(v.Elem(), s, seen)
		}
	case reflect.Slice:
		for i := range v.Len() {
			lowerTypes(v.Index(i), s, seen)
		}
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			lowerTypes(it.Value(), s, seen)
		}
	case reflect.Struct:
		t := v.Type()
		if t == typeType {
			if v.CanSet() {
				v.Set(reflect.ValueOf(s.ApplyExact(v.Interface().(types.Type))))
			}
			return
		}
		if t.PkgPath() != syntaxPkg {
			return
		}
		if t == reflect.TypeFor[syntax.ClassLit]() && !v.FieldByName("Bound").Bool() {
			return // T::class
		}
		for i := range v.NumField() {
			if !namedTypes[t.Name()+"."+t.Field(i).Name] {
				lowerTypes(v.Field(i), s, seen)
			}
		}
	}
}
