package classfile

// Writing type annotations (JVMS 4.7.20): the RuntimeVisibleTypeAnnotations
// and RuntimeInvisibleTypeAnnotations attributes of a class or member,
// which kotlinc writes for the annotations of type parameters, and with
// -Xemit-jvm-type-annotations for those of the types in signatures.

// AnnotateType adds a type annotation to the class: an annotation of one
// of its type parameters, their bounds, or its supertypes.
func (c *Class) AnnotateType(a TypeAnnotation, visible bool) { c.anns.addType(a, visible) }

// AnnotateType adds a type annotation to the member: an annotation of a
// type in its signature.
func (m MemberRef) AnnotateType(a TypeAnnotation, visible bool) { m.m.anns.addType(a, visible) }

// A TypeAnnotator adds type annotations of a class or member, with add,
// once its class is written: from the generic signature it has then, sig,
// or its descriptor if it has none (a class's superclass and interfaces).
// The paths of annotations of types in a signature follow the signature's
// structure, its wildcards and arrays.
type TypeAnnotator func(sig string, add func(TypeAnnotation, bool))

// AnnotateTypes adds a TypeAnnotator of the class.
func (c *Class) AnnotateTypes(f TypeAnnotator) { c.anns.typesLater = append(c.anns.typesLater, f) }

// AnnotateTypes adds a TypeAnnotator of the member.
func (m MemberRef) AnnotateTypes(f TypeAnnotator) {
	m.m.anns.typesLater = append(m.m.anns.typesLater, f)
}

// annotateTypes runs a's TypeAnnotators, once, with signature sig.
func (a *annotations) annotateTypes(sig string) {
	later := a.typesLater
	a.typesLater = nil
	for _, f := range later {
		f(sig, a.addType)
	}
}

// signature returns the class's generic signature, or the signature its
// superclass and interfaces make if it has none.
func (c *Class) signature() string {
	if c.Signature != "" || len(c.anns.typesLater) == 0 {
		return c.Signature
	}
	sig := "L" + c.Super + ";"
	for _, i := range c.Interfaces {
		sig += "L" + i + ";"
	}
	return sig
}

// FindMethod returns the class's method of a name and descriptor.
func (c *Class) FindMethod(name, desc string) (MemberRef, bool) {
	for _, m := range c.methods {
		if m.nameStr == name && m.descriptor == desc {
			return MemberRef{m}, true
		}
	}
	return MemberRef{}, false
}

// FindField returns the class's field of a name and descriptor.
func (c *Class) FindField(name, desc string) (MemberRef, bool) {
	for _, f := range c.fields {
		if f.nameStr == name && f.descriptor == desc {
			return MemberRef{f}, true
		}
	}
	return MemberRef{}, false
}

func (a *annotations) addType(t TypeAnnotation, visible bool) {
	if visible {
		a.typeVisible = append(a.typeVisible, t)
	} else {
		a.typeInvisible = append(a.typeInvisible, t)
	}
}

// appendTypeAnnotationAttrs appends the type annotation attributes of as
// and returns how many it appended.
func (c *Class) appendTypeAnnotationAttrs(b []byte, as annotations) ([]byte, int) {
	n := 0
	enc := func(name string, list []TypeAnnotation) {
		if len(list) == 0 {
			return
		}
		var at int
		b, at = beginAttr(b)
		b = u2(b, uint16(len(list)))
		for _, a := range list {
			b = c.typeAnnotation(b, a)
		}
		endAttr(b, at, c.Utf8(name))
		n++
	}
	enc("RuntimeVisibleTypeAnnotations", as.typeVisible)
	enc("RuntimeInvisibleTypeAnnotations", as.typeInvisible)
	return b, n
}

// typeAnnotation appends a type_annotation structure.
func (c *Class) typeAnnotation(b []byte, a TypeAnnotation) []byte {
	b = append(b, a.Target)
	switch a.Target {
	case TargetClassTypeParam, TargetTypeParam, TargetParam:
		b = append(b, byte(a.Index))
	case TargetClassTypeParamBound, TargetTypeParamBound:
		b = append(b, byte(a.Index), byte(a.Bound))
	case TargetSupertype, TargetThrows:
		b = u2(b, uint16(a.Index))
	}
	b = append(b, byte(len(a.Path)))
	for _, s := range a.Path {
		b = append(b, s.Kind, s.Arg)
	}
	return c.annotation(b, a.Annotation)
}
