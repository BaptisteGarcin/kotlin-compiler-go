package classfile

import "strings"

// TypeNull is a nullability annotation, or a mutability one, on a type in a field's, method's
// or class's signature, as a type annotation (JVMS 4.7.20) has it: on a
// type argument, an array's element type or a wildcard's bound, as
// List<@Nullable String> or @NonNull T [], or at the top of a member's
// type, as jSpecify's @Nullable, which is a type annotation only, is
// there. The checker reads them (check.Library.JavaTypes).
type TypeNull struct {
	// Target is the kind of type it annotates: TargetField, TargetReturn,
	// TargetParam, TargetSupertype, or TargetClassTypeParamBound or
	// TargetTypeParamBound inside a type parameter's bound, as
	// Collection<@NotNull Object> of K extends Collection<@NotNull Object>
	// (one at the top of a bound is among BoundAnnotations).
	Target byte
	// Index is a TargetParam's parameter, among those the source
	// declares, a TargetSupertype's interface (65535 for the
	// superclass), or a bound's type parameter.
	Index int
	// Bound is a bound's place among its type parameter's bounds, as
	// TypeAnnotation's.
	Bound int
	// Path is where in that type the annotated type is.
	Path []PathStep
	// Desc is the annotation's descriptor: a nullability annotation's, or
	// another's that may say a type's nullability (OtherTypeNull), which
	// the checker judges.
	Desc string
}

// typeNullNames are the simple names of the annotations TypeNulls keeps.
var typeNullNames = map[string]bool{"NotNull": true, "Nullable": true, "NonNull": true, "Nonnull": true,
	"CheckForNull": true, "PossiblyNull": true, "NullableDecl": true, "NonNullDecl": true,
	"NullnessUnspecified": true,
	// The mutability annotations, which K2 reads alike.
	"ReadOnly": true, "Mutable": true, "Unmodifiable": true, "UnmodifiableView": true}

// IsTypeNullName reports whether an annotation's simple name may be that
// of a nullability annotation that a TypeNull records.
func IsTypeNullName(simple string) bool { return typeNullNames[simple] }

// OtherTypeNull reports whether a type annotation of descriptor d, whose
// simple name isn't that of a nullability annotation, may still say a
// type's nullability: one of a class outside the JDK and Kotlin, which
// may be a nickname or a default of JSR-305's type qualifier, as Spring's
// or a project's @NullableApi, that the checker reads from its class.
func OtherTypeNull(d string) bool {
	return len(d) > 2 && d[0] == 'L' && !strings.HasPrefix(d, "Ljava/") && !strings.HasPrefix(d, "Ljdk/") &&
		!strings.HasPrefix(d, "Lkotlin/") && !strings.HasPrefix(d, "Lsun/")
}

// typeNulls returns those of the type annotations as that a TypeNull
// records: the nullability annotations on a field's, method's result's,
// parameter's or supertype's type, or inside a type parameter's bound,
// and the others that may be (OtherTypeNull).
func typeNulls(out []TypeNull, as []TypeAnnotation) []TypeNull {
	for _, a := range as {
		switch a.Target {
		case TargetField, TargetReturn, TargetParam, TargetSupertype:
		case TargetClassTypeParamBound, TargetTypeParamBound:
			if len(a.Path) == 0 {
				continue
			}
		default:
			continue
		}
		d := a.Annotation.Type
		if len(d) < 3 || !typeNullNames[d[strings.LastIndexByte(d, '/')+1:len(d)-1]] && !OtherTypeNull(d) {
			continue
		}
		out = append(out, TypeNull{Target: a.Target, Index: a.Index, Bound: a.Bound, Path: a.Path, Desc: d})
	}
	return out
}

// jSpecify's annotations of null-marked code, in the package of its 1.0
// release and in that of its earlier versions.
var (
	nullMarkedDescs   = map[string]bool{"Lorg/jspecify/annotations/NullMarked;": true, "Lorg/jspecify/nullness/NullMarked;": true}
	nullUnmarkedDescs = map[string]bool{"Lorg/jspecify/annotations/NullUnmarked;": true, "Lorg/jspecify/nullness/NullUnmarked;": true}
)

// NullMarkedOf returns what jSpecify's annotations among as, a class's,
// package's, module's or method's descriptors, make its code: 1 for
// @NullMarked, -1 for @NullUnmarked, 0 for neither or both, which leaves
// it to the enclosing class, package or module, as K2 reads conflicting
// ones (moduleAnnotations/*/NullUnmarkedAndNullMarkedConflictA.kt).
func NullMarkedOf(as ...[]string) int8 {
	marked, unmarked := false, false
	for _, l := range as {
		for _, a := range l {
			marked = marked || nullMarkedDescs[a]
			unmarked = unmarked || nullUnmarkedDescs[a]
		}
	}
	switch {
	case marked == unmarked:
		return 0
	case unmarked:
		return -1
	}
	return 1
}
