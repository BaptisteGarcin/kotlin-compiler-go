package javasrc

import (
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// annotationDefault returns the default value of annotation method m of
// class c, whose descriptor is desc, as its class file's AnnotationDefault
// holds it: a constant of a primitive type or String, an enum entry, or
// an array of them. Another value, a class literal or an annotation, is
// an element value of no kind, which says that there is one.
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
	if !strings.HasPrefix(t, "L") || t == "Ljava/lang/Class;" {
		return classfile.ElementValue{}, false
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
