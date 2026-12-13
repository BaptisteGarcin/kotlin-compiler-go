package javasrc

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// typeNulls appends to out the nullability annotations of the types
// inside type t, the type of a field, a method's result or parameter, or
// a supertype, as javac writes them in type annotations with target and
// index (classfile.TypeNull): those of its array dimensions, of its
// element type (java.lang.@Nullable String) and of its type arguments,
// and theirs, at path in t. A declaration's own annotations, before t,
// are its Annotations or ParamAnnotations, as a class file's declaration
// annotations, which the checker reads as type annotations where their
// class is one.
func (r *resolver) typeNulls(out []classfile.TypeNull, target byte, index int, t *Type, path []classfile.PathStep) []classfile.TypeNull {
	if t == nil {
		return out
	}
	at := func(as []*Annotation, path []classfile.PathStep) {
		for _, d := range r.typeNullDescs(as) {
			out = append(out, classfile.TypeNull{Target: target, Index: index, Path: path, Desc: d})
		}
	}
	for i := range t.Dims {
		at(t.dimAnnotations(i), steps(path, classfile.PathStep{Kind: classfile.PathArray}, i))
	}
	elem := steps(path, classfile.PathStep{Kind: classfile.PathArray}, t.Dims)
	at(t.Annotations, elem)
	if t.Prim != "" || len(t.Segs) == 0 {
		return out
	}
	n, tp := r.classType(t)
	if tp != nil {
		return out
	}
	args := t.Segs[len(t.Segs)-1].Args
	if len(args) == 0 {
		return out
	}
	// An inner class's type arguments are its own, inside its outer
	// classes': Outer<A>.Inner<B>'s B is at a step into the nested type.
	elem = steps(elem, classfile.PathStep{Kind: classfile.PathNested}, r.innerDepth(n))
	for i, a := range args {
		p := append(clipped(elem), classfile.PathStep{Kind: classfile.PathTypeArg, Arg: byte(i)})
		at(a.Annotations, p) // a wildcard's own, List<@NotNull ?>
		if a.Wild == '*' || a.Type == nil {
			continue
		}
		if a.Wild != 0 {
			p = append(p, classfile.PathStep{Kind: classfile.PathWildcard})
		}
		out = r.typeNulls(out, target, index, a.Type, p)
	}
	return out
}

// steps returns path followed by n steps s.
func steps(path []classfile.PathStep, s classfile.PathStep, n int) []classfile.PathStep {
	out := clipped(path)
	for range n {
		out = append(out, s)
	}
	return out
}

// clipped returns a copy of path that appending to doesn't share.
func clipped(path []classfile.PathStep) []classfile.PathStep {
	return append([]classfile.PathStep(nil), path...)
}

// innerDepth returns the number of steps into a nested type that class n's
// type arguments are at in a type annotation's path: the number of its
// classes, it and those it is in, that are inner classes, as far as the
// Java sources tell.
func (r *resolver) innerDepth(n string) int {
	d := 0
	for c := r.s.classes[n]; c != nil && !static(c); c = c.Outer {
		d++
	}
	return d
}

// ownNullMarked returns what jSpecify's annotations among as, a class's,
// package's or method's own, make its code (classfile.NullMarkedOf).
func (r *resolver) ownNullMarked(as []*Annotation) int8 {
	marked, unmarked := false, false
	for _, a := range as {
		marked = marked || r.jspecify(a, "NullMarked")
		unmarked = unmarked || r.jspecify(a, "NullUnmarked")
	}
	switch {
	case marked == unmarked:
		return 0
	case unmarked:
		return -1
	}
	return 1
}

// typeNullDescs returns the descriptors of those of the type annotations
// as that may say a type's nullability: the nullability annotations, and
// others of classes outside the JDK and Kotlin, which may be nicknames or
// defaults of JSR-305's type qualifier (classfile.OtherTypeNull).
func (r *resolver) typeNullDescs(as []*Annotation) []string {
	out := r.nullability(as)
	for _, d := range r.withOthers(nil, as) {
		if classfile.OtherTypeNull(d) && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}
