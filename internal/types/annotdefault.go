package types

import "github.com/barteo/kotlin-compiler-go/internal/classfile"

// Elements are the parameters of the Java annotation classes whose
// instances the default values of an annotation hold, as the checker
// gives them a constructor.
type Elements map[*ClassSym][]*VarSym

// Params returns the parameters of annotation class cls of the class
// path, and whether they are known.
func (e Elements) Params(cls *ClassSym) ([]*VarSym, bool) {
	if ps, ok := e[cls]; ok {
		return ps, true
	}
	return cls.AnnotationParams, cls.KotlinAnnotation()
}

// Value returns the value that annotation a, of class cls, has for its
// element name: its default value if a doesn't give it, or nil.
func (e Elements) Value(a *classfile.Annotation, cls *ClassSym, name string) *classfile.ElementValue {
	for i := range a.Values {
		if a.Values[i].Name == name {
			return &a.Values[i].Value
		}
	}
	return cls.AnnotationDefaults[name]
}

// Known reports whether v, the AnnotationDefault of a class-path
// annotation's parameter of type t, gives every value codegen creates: it
// isn't a Java source's that kc doesn't evaluate, and the annotations in
// it have values, or default values, for all their parameters.
func (e Elements) Known(v *classfile.ElementValue, t Type) bool { return e.known(v, t, 0) }

func (e Elements) known(v *classfile.ElementValue, t Type, depth int) bool {
	if v == nil || depth > 50 { // an annotation in its own default, an error in Java
		return false
	}
	switch v.Tag {
	case 0:
		return false
	case '@':
		if t.K != Class || v.Ann == nil {
			return false
		}
		ps, ok := e.Params(t.C)
		if !ok {
			return false
		}
		for _, p := range ps {
			if !e.known(e.Value(v.Ann, t.C, p.Name), p.Type, depth+1) {
				return false
			}
		}
	case '[':
		for i := range v.Elems {
			if !e.known(&v.Elems[i], VarargElem(t), depth+1) {
				return false
			}
		}
	}
	return true
}
