package codegen

import (
	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Type annotations, as kotlinc writes them in RuntimeVisibleTypeAnnotations
// and RuntimeInvisibleTypeAnnotations attributes: those of type
// parameters, on their classes and methods.

// typeAdder adds a type annotation to a class or member.
type typeAdder func(a cf.TypeAnnotation, visible bool)

// typeParamAnnotations adds the annotations of type parameters tps that
// class files keep, as type annotations of target (TargetClassTypeParam
// or TargetTypeParam), the first type parameter's index being from.
func typeParamAnnotations(add typeAdder, tps []*syntax.TypeParam, target byte, from int) {
	for i, tp := range tps {
		for j := range tp.Annotations {
			if a := &tp.Annotations[j]; keptTypeAnnotation(a) {
				add(cf.TypeAnnotation{Target: target, Index: from + i, Annotation: annotationOf(a)}, a.Class.Retention == types.RetentionRuntime)
			}
		}
	}
}

// keptTypeAnnotation reports whether class files keep annotation a, of a
// type or a type parameter.
func keptTypeAnnotation(a *syntax.Annotation) bool {
	return a.Class != nil && !a.Moved && a.Target == "" && a.Class.Retention != types.RetentionSource
}

// classTypeAnnotations adds the type annotations of class cd to c: those
// of its type parameters.
func classTypeAnnotations(c *cf.Class, cd *syntax.ClassDecl) {
	typeParamAnnotations(c.AnnotateType, cd.TypeParams, cf.TargetClassTypeParam, 0)
}
