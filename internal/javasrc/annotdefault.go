package javasrc

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// annotationDefault returns the default value of annotation method m of
// class c, whose descriptor is desc, as its class file's AnnotationDefault
// holds it: a constant of a primitive type or String, an enum entry, a
// class literal, an annotation, or an array of them. One that names a
// class the sources don't resolve, or an annotation whose elements they
// don't know, as a Kotlin one compiled with them, is an element value of
// no kind, which says that there is one.
func (s *Set) annotationDefault(c *Class, m *Method, desc string) *classfile.ElementValue {
	i := strings.IndexByte(desc, ')')
	if i < 0 {
		return &classfile.ElementValue{}
	}
	v, ok := s.defaultValue(c, m.DefaultValue, desc[i+1:], 0)
	if !ok {
		return &classfile.ElementValue{}
	}
	return &v
}

// defaultValue returns the value of toks, an annotation method's default
// of type descriptor t, if annotationDefault computes it.
func (s *Set) defaultValue(c *Class, toks []token, t string, depth int) (classfile.ElementValue, bool) {
	if len(toks) == 0 || depth > 4 {
		return classfile.ElementValue{}, false
	}
	if elem, ok := strings.CutPrefix(t, "["); ok {
		v := classfile.ElementValue{Tag: '['}
		if toks[0].kind != tPunct || toks[0].text != "{" {
			// A single element for an array: default "x".
			e, ok := s.defaultValue(c, toks, elem, depth+1)
			v.Elems = []classfile.ElementValue{e}
			return v, ok
		}
		if last := toks[len(toks)-1]; last.kind != tPunct || last.text != "}" {
			return v, false
		}
		for _, part := range splitElements(toks[1 : len(toks)-1]) {
			e, ok := s.defaultValue(c, part, elem, depth+1)
			if !ok {
				return v, false
			}
			v.Elems = append(v.Elems, e)
		}
		return v, true
	}
	k := byte(0)
	switch t {
	case "Z", "C", "B", "S", "I", "J", "F", "D":
		k = t[0]
	case "Ljava/lang/String;":
		k = 'T'
	}
	if k != 0 {
		e := &evaluator{s: s, r: &resolver{s: s, c: c}, toks: joinOps(toks), seen: map[*Field]bool{}, kotlin: &[]string{}}
		cv, ok := e.expr()
		if !ok || e.pos != len(e.toks) {
			return classfile.ElementValue{}, false
		}
		if cv, ok = assign(cv, k); !ok {
			return classfile.ElementValue{}, false
		}
		switch k {
		case 'T':
			return classfile.ElementValue{Tag: 's', Const: cv.s}, true
		case 'F':
			return classfile.ElementValue{Tag: 'F', Const: float32(cv.f)}, true
		case 'D':
			return classfile.ElementValue{Tag: 'D', Const: cv.f}, true
		}
		return classfile.ElementValue{Tag: k, Const: cv.i}, true
	}
	if !strings.HasPrefix(t, "L") {
		return classfile.ElementValue{}, false
	}
	if t == "Ljava/lang/Class;" {
		d := (&resolver{s: s, c: c}).classLiteralDesc(toks)
		return classfile.ElementValue{Tag: 'c', Class: d}, d != ""
	}
	if toks[0].kind == tPunct && toks[0].text == "@" {
		return s.annotationValue(c, toks, t, depth)
	}
	// An enum entry, E.A or A: names joined by dots.
	for i, tok := range toks {
		if i%2 == 0 && tok.kind != tIdent || i%2 == 1 && (tok.kind != tPunct || tok.text != ".") {
			return classfile.ElementValue{}, false
		}
	}
	last := toks[len(toks)-1]
	if len(toks)%2 == 0 || last.text == "class" {
		return classfile.ElementValue{}, false
	}
	return classfile.ElementValue{Tag: 'e', Enum: [2]string{t, last.text}}, true
}

// AnnotationClasses is what an Outside that knows the methods of the class
// path's annotations implements, whose types their arguments in a default
// value have.
type AnnotationClasses interface {
	// Element returns the descriptor of the type of an annotation
	// class's element, or "" if it knows none.
	Element(class, name string) string
}

// elementDesc returns the descriptor of the type of annotation class's
// element name, or "".
func (s *Set) elementDesc(class, name string) string {
	if c := s.classes[class]; c != nil {
		for _, m := range c.Methods {
			if c.Kind == KindAnnotation && m.Name == name && len(m.Params) == 0 && m.Ret != nil {
				return (&resolver{s: s, c: c}).desc(m.Ret)
			}
		}
		return ""
	}
	if o, ok := s.Outside.(AnnotationClasses); ok {
		return o.Element(class, name)
	}
	return ""
}

// annotationValue returns the value of toks, an annotation, @A(x = 1), for
// an element whose type's descriptor is t, the annotation's.
func (s *Set) annotationValue(c *Class, toks []token, t string, depth int) (classfile.ElementValue, bool) {
	args := []token(nil)
	if i := slices.IndexFunc(toks, func(t token) bool { return t.kind == tPunct && t.text == "(" }); i >= 0 {
		if last := toks[len(toks)-1]; last.kind != tPunct || last.text != ")" {
			return classfile.ElementValue{}, false
		}
		args = toks[i+1 : len(toks)-1]
	}
	class := strings.TrimSuffix(t[1:], ";")
	ann := &classfile.Annotation{Type: t}
	for _, part := range splitElements(args) {
		name := "value"
		if len(part) > 2 && part[0].kind == tIdent && part[1].kind == tPunct && part[1].text == "=" {
			name, part = part[0].text, part[2:]
		}
		d := s.elementDesc(class, name)
		if d == "" {
			return classfile.ElementValue{}, false
		}
		v, ok := s.defaultValue(c, part, d, depth+1)
		if !ok {
			return classfile.ElementValue{}, false
		}
		ann.Values = append(ann.Values, classfile.ElementPair{Name: name, Value: v})
	}
	return classfile.ElementValue{Tag: '@', Ann: ann}, true
}

// classLiteralDesc returns the descriptor of the type that class literal
// toks, a.B[].class, names, or "" if it isn't one of a type r resolves.
func (r *resolver) classLiteralDesc(toks []token) string {
	n := len(toks) - 2
	if n < 1 || toks[n].text != "." || toks[n+1].kind != tIdent || toks[n+1].text != "class" {
		return ""
	}
	toks = toks[:n]
	t := &Type{}
	for len(toks) > 2 && toks[len(toks)-2].text == "[" && toks[len(toks)-1].text == "]" {
		toks = toks[:len(toks)-2]
		t.Dims++
	}
	if len(toks) == 1 && primDesc[toks[0].text] != "" {
		t.Prim = toks[0].text
		return r.desc(t)
	}
	if len(toks)%2 == 0 {
		return ""
	}
	for i, tok := range toks {
		switch {
		case i%2 == 1:
			if tok.kind != tPunct || tok.text != "." {
				return ""
			}
		case tok.kind != tIdent:
			return ""
		default:
			t.Segs = append(t.Segs, Seg{Name: tok.text})
		}
	}
	if class, tp := r.classType(t); tp != nil || !r.s.known(class) {
		return ""
	}
	return r.desc(t)
}

// splitElements splits toks, the elements of an array initializer, at
// the commas outside brackets, without a trailing empty element.
func splitElements(toks []token) [][]token {
	var out [][]token
	depth, start := 0, 0
	for i, t := range toks {
		if t.kind != tPunct {
			continue
		}
		switch t.text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
		case ",":
			if depth == 0 {
				out = append(out, toks[start:i])
				start = i + 1
			}
		}
	}
	if start < len(toks) {
		out = append(out, toks[start:])
	}
	return out
}

// annotationValues returns the arguments of annotation a, of a
// declaration of class c, as its class file's annotation would hold them:
// by name, value for one that is written without. A value is computed
// without the element's type, which the annotation's class, Kotlin's or
// another library's, may give: an integral, Boolean or Char constant, a
// String, or an array of them. Another, a floating-point number whose
// type the element decides, an enum entry, a class literal or an
// annotation, is an element value of no kind, which says that there is
// one.
func (s *Set) annotationValues(c *Class, a *Annotation) []classfile.ElementPair {
	var out []classfile.ElementPair
	for _, part := range splitElements(a.toks) {
		name := "value"
		if len(part) > 2 && part[0].kind == tIdent && part[1].kind == tPunct && part[1].text == "=" {
			name, part = part[0].text, part[2:]
		}
		out = append(out, classfile.ElementPair{Name: name, Value: s.untypedValue(c, part, 0)})
	}
	return out
}

// untypedValue returns the value of toks, an annotation's argument, as
// annotationValues computes it.
func (s *Set) untypedValue(c *Class, toks []token, depth int) classfile.ElementValue {
	if len(toks) == 0 || depth > 4 {
		return classfile.ElementValue{}
	}
	if toks[0].kind == tPunct && toks[0].text == "{" {
		if last := toks[len(toks)-1]; last.kind != tPunct || last.text != "}" {
			return classfile.ElementValue{}
		}
		v := classfile.ElementValue{Tag: '['}
		for _, part := range splitElements(toks[1 : len(toks)-1]) {
			v.Elems = append(v.Elems, s.untypedValue(c, part, depth+1))
		}
		return v
	}
	e := &evaluator{s: s, r: &resolver{s: s, c: c}, toks: joinOps(toks), seen: map[*Field]bool{}, kotlin: &[]string{}}
	cv, ok := e.expr()
	if !ok || e.pos != len(e.toks) {
		return classfile.ElementValue{}
	}
	switch cv.k {
	case 'T':
		return classfile.ElementValue{Tag: 's', Const: cv.s}
	case 'Z', 'C', 'B', 'S', 'I', 'J':
		return classfile.ElementValue{Tag: cv.k, Const: cv.i}
	}
	return classfile.ElementValue{}
}
