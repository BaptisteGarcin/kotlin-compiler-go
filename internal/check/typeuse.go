package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Nullability inside the types of Java declarations, under
// Library.JavaTypes: the type annotations on type arguments, array
// elements and wildcards' bounds (classfile.TypeNull), as
// List<@Nullable String> or @NotNull T [], and jSpecify's null-marked
// code (@NullMarked), whose types are not platform types where they
// aren't annotated: a class type isn't null and a type parameter's use is
// as its argument is, as K2 reads them.

// nullKind is what nullability annotations make a type.
type nullKind uint8

const (
	nullNone        nullKind = iota // no annotation, or conflicting ones
	nullNotNull                     // @NotNull
	nullNullable                    // @Nullable
	nullUnspecified                 // jSpecify's @NullnessUnspecified: a platform type
)

// javaUnspecified are the descriptors of jSpecify's @NullnessUnspecified,
// of its 1.0 release's package and its earlier versions'.
var javaUnspecified = map[string]bool{
	"Lorg/jspecify/annotations/NullnessUnspecified;": true,
	"Lorg/jspecify/nullness/NullnessUnspecified;":    true,
}

// nullKindOf returns what the nullability annotations among as make a type.
func nullKindOf(as []string) nullKind {
	notNull, nullable, unspecified := false, false, false
	for _, a := range as {
		if nn, ok := javaNullability[a]; ok {
			notNull, nullable = notNull || nn, nullable || !nn
		}
		unspecified = unspecified || javaUnspecified[a]
	}
	switch {
	case notNull && !nullable:
		return nullNotNull
	case nullable && !notNull:
		return nullNullable
	case unspecified && !notNull && !nullable:
		return nullUnspecified
	}
	return nullNone
}

// javaMutability are the mutability annotations kotlinc reads on Java
// declarations, by descriptor: true for those that make a Java collection
// type the read-only collection (READ_ONLY_ANNOTATIONS), false for the
// mutable one (MUTABLE_ANNOTATIONS). At report level warn they stand as
// warnReadOnlyDesc and warnMutableDesc (see annotationView).
var javaMutability = map[string]bool{
	"Lorg/jetbrains/annotations/ReadOnly;":         true,
	"Lorg/jetbrains/annotations/Unmodifiable;":     true,
	"Lorg/jetbrains/annotations/UnmodifiableView;": true,
	"Lkotlin/annotations/jvm/ReadOnly;":            true,
	"Lorg/jetbrains/annotations/Mutable;":          false,
	"Lkotlin/annotations/jvm/Mutable;":             false,
}

// The descriptors that stand for the mutability annotations of report
// level warn among a Java declaration's (see annotationView), which no
// class has.
const (
	warnReadOnlyDesc = "L!warn/ReadOnly;"
	warnMutableDesc  = "L!warn/Mutable;"
)

// mutabilityOf returns whether the mutability annotations among as make a
// Java collection type read-only, mutable, or neither: none, or both.
func mutabilityOf(as []string) (readOnly, mutable bool) {
	for _, a := range as {
		if ro, ok := javaMutability[a]; ok {
			readOnly, mutable = readOnly || ro, mutable || !ro
		}
	}
	return readOnly && !mutable, mutable && !readOnly
}

// warnMutOf returns the mutability, for warnings, that the annotations
// among as of report level warn give a Java collection type t.
func warnMutOf(as []string, t types.Type) types.WarnMut {
	if !javaCollection(t) || !t.P && !t.F {
		return types.WarnMutNone
	}
	readOnly, mutable := slices.Contains(as, warnReadOnlyDesc), slices.Contains(as, warnMutableDesc)
	switch {
	case readOnly && !mutable:
		return types.WarnReadOnly
	case mutable && !readOnly:
		return types.WarnMutable
	}
	return types.WarnMutNone
}

// withMutability returns t, a type of a Java declaration, as the
// mutability annotations among as make it, as K2 enhances it: a Java
// collection, which is both the mutable collection and the read-only one,
// the read-only one alone, List<T>! for @Unmodifiable List<T>, or the
// mutable one (types.Type.Q). Its nullability is left as it is.
func withMutability(as []string, t types.Type) types.Type {
	if !javaCollection(t) || !t.P && !t.F {
		return t
	}
	switch readOnly, mutable := mutabilityOf(as); {
	case readOnly:
		t.C, t.F = t.C.ReadOnly, false
	case mutable && t.P:
		t.Q = true
	case mutable:
		t.F = false
	}
	return t
}

// typeUse enhances the type of a Java declaration, or of a class's
// supertype, by the nullability type annotations inside it and the
// defaults of null-marked code.
type typeUse struct {
	// nulls are the declaration's type's annotations: their descriptors,
	// by path.
	nulls map[string][]string
	// marked is set for a type in jSpecify's null-marked code.
	marked bool
	// topKind is what the declaration's annotations make the top of its
	// type, which they have already made it (see apply).
	topKind nullKind
	// t reads JSR-305's nicknames and defaults among nulls, which make
	// types as the annotations kotlinc always reads do at report level
	// strict (see jsr305Kind); nil leaves them out.
	t *classTable
	// def is what the defaults of JSR-305's qualifier of report level
	// strict around the declaration, and on the top of its type, make
	// the types inside it that no annotation says the nullability of:
	// @TypeQualifierDefault(TYPE_USE), as Spring's @NonNullApi on a
	// class, reaches the type arguments and array elements of its
	// members' types, as in K2.
	def nullKind
}

// pathKey returns a map key for a type annotation's path.
func pathKey(path []classfile.PathStep) string {
	var b strings.Builder
	for _, s := range path {
		b.WriteByte('0' + s.Kind)
		b.WriteByte(s.Arg)
	}
	return b.String()
}

// add records annotation descriptor d at path, with the leading array
// step of a vararg parameter's path, whose type is its element's, cut:
// one on the array itself is left out.
func (u *typeUse) add(path []classfile.PathStep, d string, vararg bool) {
	if vararg {
		if len(path) == 0 || path[0].Kind != classfile.PathArray {
			return
		}
		path = path[1:]
	}
	if u.nulls == nil {
		u.nulls = map[string][]string{}
	}
	k := pathKey(path)
	u.nulls[k] = append(u.nulls[k], d)
}

// active reports whether u changes any type.
func (u *typeUse) active() bool { return u.marked || len(u.nulls) > 0 || u.def != nullNone }

// kindAt returns what the annotations at path make the type there, and
// what they make the types inside it that no annotation of their own says
// the nullability of: def, unless one of them is a default of JSR-305 of
// report level strict for TYPE_USE (see jsr305Kind).
func (u *typeUse) kindAt(path []classfile.PathStep, def nullKind) (nullKind, nullKind) {
	as := u.nulls[pathKey(path)]
	if k := nullKindOf(as); k != nullNone || u.t == nil {
		return k, def
	}
	k, d, ok := u.t.jsr305Kind(as)
	if ok {
		def = d
	}
	return k, def
}

// apply returns t, the type of a Java declaration read from its signature
// (or a part of it at path), enhanced by u. The top of a declaration's
// type is left to its declaration annotations (enhance), but for
// null-marked code's default, which top sets: a type that annotations
// made non-null or nullable there is no longer a platform type, and keeps
// what they made it.
func (u *typeUse) apply(t types.Type, path []classfile.PathStep, top bool) types.Type {
	return u.applyIn(t, path, top, u.def)
}

// applyIn is apply, with def what the defaults around the type at path
// make it and the types inside it, where no annotation says (see
// typeUse.def).
func (u *typeUse) applyIn(t types.Type, path []classfile.PathStep, top bool, def nullKind) types.Type {
	if !top && t.P && t.K == types.Class && t.C == types.ArrayClass && t.A.Get(0).V == types.Inv {
		// An array inside another type still takes arrays of subtypes,
		// Array<(out) Any>, whatever its and its elements' nullability.
		t = u.applyIn1(t, path, top, def)
		t.F = true
		return t
	}
	return u.applyIn1(t, path, top, def)
}

func (u *typeUse) applyIn1(t types.Type, path []classfile.PathStep, top bool, def nullKind) types.Type {
	kind := nullNone
	if !top {
		kind, def = u.kindAt(path, def)
		t = withMutability(u.nulls[pathKey(path)], t)
	}
	if t.K == types.Class && t.A != nil {
		args := slices.Clone(t.A.List)
		changed := false
		for i, a := range args {
			if a.V == types.Star || a.Raw {
				continue
			}
			p := append(slices.Clip(path), classfile.PathStep{Kind: classfile.PathTypeArg, Arg: byte(i)})
			if t.C == types.ArrayClass {
				p = append(slices.Clip(path), classfile.PathStep{Kind: classfile.PathArray})
			} else if a.V != types.Inv {
				p = append(p, classfile.PathStep{Kind: classfile.PathWildcard})
			}
			if n := u.applyIn(a.T, p, false, def); n != a.T {
				args[i].T, changed = n, true
			}
		}
		if changed {
			t.A = types.MakeArgs(args)
		}
	}
	if top {
		if u.marked && u.topKind == nullNone {
			return nullMarkedType(t)
		}
		return t
	}
	if kind == nullNone {
		kind = def
	}
	switch kind {
	case nullNotNull:
		if !javaCollection(t) || !t.P {
			return t.NonNull()
		}
		return t
	case nullNullable:
		return nullableJava(t)
	case nullUnspecified:
		if javaCollection(t) || t.N && !t.P {
			return t
		}
		return t.Platform()
	}
	if u.marked {
		return nullMarkedType(t)
	}
	return t
}

// nullMarkedType returns t, a platform type in null-marked code that no
// annotation says the nullability of, as K2 reads it: a type parameter's
// use as its argument is, another type non-null, but a Java collection,
// which stays a platform type, being both the mutable collection and the
// read-only one.
func nullMarkedType(t types.Type) types.Type {
	switch {
	case !t.P || javaCollection(t):
		return t
	case t.K == types.TypeParam:
		return types.ParamType(t.Param())
	}
	return nonNullJava(t)
}

// typeUseOf returns the typeUse of a Java declaration's type: the type
// annotations of member m with target and index, those of its declaration
// annotations decl whose classes are type annotations too where the type
// is an array, which javac writes on its element type and K2 reads there,
// as jSpecify's and the JetBrains annotations' of Java 8 and later
// (array is the number of array types around the element, which a vararg
// parameter's, whose type is the element's, counts), and null-marked code
// as marked says.
//
// The defaults of JSR-305 of report level strict for TYPE_USE among
// scopes, the nearest that has one, and among the annotations on the top
// of the type, decl and those of nulls there, give the types inside it
// that no annotation says the nullability of theirs (typeUse.def).
func (t *classTable) typeUseOf(nulls []classfile.TypeNull, target byte, index int, decl []string, array int, vararg, marked bool, scopes []jsr305Scope) typeUse {
	u := typeUse{marked: marked}
	var top []string
	for _, n := range nulls {
		if n.Target == target && n.Index == index {
			if len(n.Path) > 0 {
				u.add(n.Path, n.Desc, vararg)
			} else {
				top = append(top, n.Desc)
			}
		}
	}
	if t.javaTypes && !t.jsr.Default() {
		u.t = t
		u.def = t.strictTypeUseDefault(slices.Concat(decl, top), scopes)
	}
	if array > 0 {
		elem := make([]classfile.PathStep, array)
		for _, d := range decl {
			if _, ok := javaNullability[d]; (ok || javaUnspecified[d]) && t.typeAnnotationClass(d) {
				u.add(elem, d, vararg)
			}
		}
	}
	return u
}

// topTypeNulls returns the descriptors of those of nulls with target and
// index that are at the top of the type, which a class file has as type
// annotations only for annotation classes that are only type annotations,
// as jSpecify's: they are as the declaration's annotations are.
func topTypeNulls(nulls []classfile.TypeNull, target byte, index int) []string {
	var out []string
	for _, n := range nulls {
		if n.Target == target && n.Index == index && len(n.Path) == 0 {
			out = append(out, n.Desc)
		}
	}
	return out
}

// typeAnnotationClass reports whether the annotation class of descriptor d
// applies to types (TYPE_USE), as the class path has it, or, where it
// doesn't have it, as jSpecify's and the Checker Framework's do.
func (t *classTable) typeAnnotationClass(d string) bool {
	name := d[1 : len(d)-1]
	if isType, ok := t.redeclaredAnnotation(name); ok {
		return isType
	}
	if t.cp != nil && t.cp.Has(name) {
		// Read from its class file rather than loaded, which a class's
		// loading mustn't do of another (see sigParser).
		if info, err := t.cp.Load(name); err == nil {
			return slices.Contains(info.JavaTargets, "TYPE_USE") || slices.Contains(info.KotlinTargets, "TYPE")
		}
	}
	return strings.HasPrefix(name, "org/jspecify/") || strings.HasPrefix(name, "org/checkerframework/checker/nullness/qual/")
}

// redeclaredAnnotation reports whether the annotation class of a Java
// source, internal name name, is a type annotation (TYPE) where a Kotlin
// source of the program redeclares it (an error): K2's symbol providers
// look in the Kotlin sources first, so the Kotlin class is the one it
// reads, by its targets. A @NotNull JSR-305 nickname of a Java method
// whose Kotlin redeclaration is a type annotation annotates the result
// array's element, not the array, which is nullable as in the method it
// overrides (jsr305/overrideWithTypeUseInClasspathWithArray.kt). ok is
// false if no Kotlin source redeclares it.
func (t *classTable) redeclaredAnnotation(name string) (isType, ok bool) {
	if t.cp == nil || !t.cp.IsSource(name) {
		return false, false
	}
	src := t.root().sources.Load()
	if src == nil {
		return false, false
	}
	c := (*src)(name)
	if c == nil || c.External || !c.Annotation {
		return false, false
	}
	return c.Targets&types.TargetType != 0, true
}

// withoutRedeclaredTypeAnnotations returns as without the annotations
// that redeclaredAnnotation finds are type annotations: of the element
// of an array type, not of the array.
func (t *classTable) withoutRedeclaredTypeAnnotations(as []string) []string {
	return slices.DeleteFunc(slices.Clone(as), func(d string) bool {
		if len(d) < 2 || d[0] != 'L' {
			return false
		}
		isType, ok := t.redeclaredAnnotation(d[1 : len(d)-1])
		return ok && isType
	})
}

// arrayDepth returns the number of array types around the element of t,
// a type read from a Java signature.
func arrayDepth(t types.Type) int {
	n := 0
	for t.K == types.Class && t.C == types.ArrayClass && t.A != nil {
		n++
		t = t.A.Get(0).T
	}
	if t.K == types.Class && t.C != nil && t.C.Array {
		n++ // a primitive array: its element is the primitive
	}
	return n
}

// withoutTypeAnnotations returns those of declaration annotations as that
// apply to the declaration's type itself, of an array, array levels deep:
// not those whose classes are type annotations, which apply to its
// element type (see typeUseOf).
func (t *classTable) withoutTypeAnnotations(as []string, array int) []string {
	if array == 0 {
		return as
	}
	var out []string
	for _, a := range as {
		if _, ok := javaNullability[a]; ok && t.typeAnnotationClass(a) {
			continue
		}
		out = append(out, a)
	}
	return out
}

// nullMarkedClass reports whether the members of Java class cls, read
// from info, are in jSpecify's null-marked code by default: the nearest
// of the class, the classes it is in, its package and its module
// annotated @NullMarked or @NullUnmarked is @NullMarked.
func (t *classTable) nullMarkedClass(name string, info *classfile.Info) bool {
	if info.NullMarked != 0 {
		return info.NullMarked > 0
	}
	if info.Inner != nil && info.Inner.Outer != "" {
		if oi, err := t.loadJava(info.Inner.Outer); err == nil {
			return t.nullMarkedClass(info.Inner.Outer, oi)
		}
	}
	return t.nullMarkedPackage(name)
}

// nullMarkedPackage reports whether the package of class name is in
// jSpecify's null-marked code by default: its package-info is annotated
// @NullMarked, or the module it is in is and its package-info isn't
// @NullUnmarked.
func (t *classTable) nullMarkedPackage(name string) bool {
	if t.cp == nil {
		return false
	}
	// The default package has no package-info.
	if i := strings.LastIndexByte(name, '/'); i >= 0 && t.cp.Has(name[:i+1]+"package-info") {
		if info, err := t.loadJava(name[:i+1] + "package-info"); err == nil && info.NullMarked != 0 {
			return info.NullMarked > 0
		}
	}
	m := t.moduleInfo(name)
	return m != nil && m.NullMarked > 0
}

// moduleInfo returns the module-info of the named Java module of class
// name, as loadJava reads a class, or nil if it isn't in one: its
// annotations, as jSpecify's @NullMarked, are around its packages'.
func (t *classTable) moduleInfo(name string) *classfile.Info {
	if t.cp == nil {
		return nil
	}
	m, err := t.cp.Module(name)
	if err != nil || m == nil {
		return nil
	}
	return t.javaView(m)
}
