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
