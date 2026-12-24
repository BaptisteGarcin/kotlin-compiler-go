package codegen

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/kmeta"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// metaAnnotations returns the annotations among as that p places and that
// metadata keeps, as kotlinc 2.5 writes them there besides the class file
// (AnnotationsInMetadata): those written on the declaration whose
// retention isn't SOURCE, one by one, a repeated one without its
// container. kotlinc 2.5 reads a declaration's annotations from its
// metadata if they are there, so these must be all of them.
func metaAnnotations(as []syntax.Annotation, p placement) []*kmeta.Annotation {
	var out []*kmeta.Annotation
	for i := range as {
		a := &as[i]
		if a.Class == nil || a.Implicit || a.Class.Retention == types.RetentionSource || !p.places(a, a.Class) {
			continue
		}
		out = append(out, annotationMetaOf(a))
	}
	return out
}

// annotationMetaOf converts a checked annotation for metadata, as kotlinc
// writes it there: class literals by their Kotlin classes, as
// Array<String>::class by kotlin/String and its array dimensions, and
// unsigned values marked unsigned.
func annotationMetaOf(a *syntax.Annotation) *kmeta.Annotation {
	out := &kmeta.Annotation{Class: classID(a.Class)}
	for _, v := range a.Values {
		var mv kmeta.AnnotationValue
		if v.Array {
			mv = kmeta.AnnotationValue{Kind: kmeta.ValueArray, Elems: []kmeta.AnnotationValue{}}
			elem := types.VarargElem(v.Type)
			for _, e := range v.Elems {
				mv.Elems = append(mv.Elems, elementMetaOf(elem, e))
			}
		} else {
			mv = elementMetaOf(v.Type, v.Elems[0])
		}
		out.Args = append(out.Args, kmeta.AnnotationArg{Name: v.Name, Value: mv})
	}
	return out
}

// elementMetaOf converts a value of an annotation's argument, of type t,
// for metadata.
func elementMetaOf(t types.Type, e syntax.AnnotationElem) kmeta.AnnotationValue {
	if e.Nested != nil {
		return kmeta.AnnotationValue{Kind: kmeta.ValueAnnotation, Ann: annotationMetaOf(e.Nested)}
	}
	if cl, ok := e.X.(*syntax.ClassLit); ok {
		c, dims := cl.Class.NonNull(), 0
		for c.K == types.Class && c.C == types.ArrayClass && c.A.Len() == 1 && c.A.List[0].V != types.Star {
			c, dims = c.A.List[0].T.NonNull(), dims+1
		}
		if kt := (&metaScope{}).typ(types.Erase(c)); kt.Class != "" {
			return kmeta.AnnotationValue{Kind: kmeta.ValueClass, Class: kt.Class, ArrayDims: dims}
		}
	}
	v := elementMeta(elementOf(t, e))
	if u := t.NonNull(); v.Kind == kmeta.ValueEnum && u.K == types.Class && u.C != nil {
		v.Class = classID(u.C)
	}
	if u := t.NonNull(); u.K == types.Class && u.C != nil && types.IsValue(u) {
		switch u.C.Name {
		case "kotlin/UByte", "kotlin/UShort", "kotlin/UInt", "kotlin/ULong":
			v.Unsigned = true
		}
	}
	return v
}

// classAnnotationsMeta sets the annotations of class cd, and of its enum
// entries, in its metadata c.
func classAnnotationsMeta(c *kmeta.Class, cd *syntax.ClassDecl) {
	c.Annotations = metaAnnotations(cd.AllAnnotations(), all)
	if len(cd.Entries) != len(c.EnumEntries) {
		return
	}
	for i, e := range cd.Entries {
		if as := metaAnnotations(e.Annotations, all); as != nil {
			for len(c.EntryAnnotations) < i {
				c.EntryAnnotations = append(c.EntryAnnotations, nil)
			}
			c.EntryAnnotations = append(c.EntryAnnotations, as)
		}
	}
}

// propAnnotationsMeta sets the annotations of property kp, declared by pd,
// or else by constructor parameter cp, with annotations as, placed as
// class files have them.
func propAnnotationsMeta(kp *kmeta.Property, as []syntax.Annotation, pd *syntax.PropDecl, cp *syntax.CtorParam) {
	prop, field := placement{"property", onProperty}, placement{"field", onField}
	if pd == nil && cp != nil {
		prop, field = placement{"property", onCtorProperty}, placement{"field", onCtorField}
	}
	kp.Annotations = metaAnnotations(as, prop)
	kp.FieldAnnotations = metaAnnotations(as, field)
	kp.DelegateAnnotations = metaAnnotations(as, site("delegate"))
	kp.GetterAnnotations = metaAnnotations(accessorFirst(as), site("get"))
	kp.SetterAnnotations = metaAnnotations(accessorFirst(as), site("set"))
	if pd == nil {
		return
	}
	kp.RecvAnnotations = metaAnnotations(pd.RecvAnnotations, site("receiver"))
	// An accessor's own annotations come first, as kotlinc writes them.
	if pd.Getter != nil {
		kp.GetterAnnotations = append(metaAnnotations(pd.Getter.Annotations, all), kp.GetterAnnotations...)
	}
	if pd.Setter != nil {
		kp.SetterAnnotations = append(metaAnnotations(pd.Setter.Annotations, all), kp.SetterAnnotations...)
	}
	if sp := kp.SetterParam; sp != nil {
		if !bodilessSetter(pd) {
			sp.Annotations = metaAnnotations(as, site("setparam"))
		}
		if pd.Setter != nil && len(pd.Setter.Params) == 1 {
			sp.Annotations = append(sp.Annotations, metaAnnotations(pd.Setter.Params[0].Annotations, all)...)
		}
		if sp.Annotations != nil {
			sp.Flags |= kmeta.FlagAnnotations
		}
	}
}

// bodilessSetter reports whether property p declares its setter without
// a body, as "private set", whose parameter kotlinc doesn't give p's
// @setparam: annotations. One without modifiers or annotations, "set",
// kc doesn't see.
func bodilessSetter(p *syntax.PropDecl) bool {
	if p == nil || p.Setter != nil {
		return false
	}
	return slices.Contains(p.AccessorSets, true) || slices.ContainsFunc(p.Annotations, func(a syntax.Annotation) bool {
		return a.Accessor && a.Target == "set"
	})
}

// accessorFirst returns a property's annotations as, those written on
// its accessors without bodies first, as kotlinc writes them on the
// accessors.
func accessorFirst(as []syntax.Annotation) []syntax.Annotation {
	if !slices.ContainsFunc(as, func(a syntax.Annotation) bool { return a.Accessor }) {
		return as
	}
	out := make([]syntax.Annotation, 0, len(as))
	for _, own := range []bool{true, false} {
		for _, a := range as {
			if a.Accessor == own {
				out = append(out, a)
			}
		}
	}
	return out
}
