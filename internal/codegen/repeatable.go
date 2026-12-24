package codegen

import (
	"slices"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/kmeta"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Repeatable annotations: Java reads several annotations of a class on a
// declaration only in one of its container, the class its
// java.lang.annotation.Repeatable names. For an annotation class of the
// program annotated @kotlin.annotation.Repeatable, and not
// @JvmRepeatable, kotlinc generates the container, a nested annotation
// class Container, which the annotation class's @Repeatable names.

// containerOf returns the container of repeatable annotation class cls,
// or nil if it has none: the class path's, or one of the program's,
// which @JvmRepeatable names or kotlinc generates.
func containerOf(cls *types.ClassSym) *types.ClassSym {
	if cls.Container != nil {
		return cls.Container
	}
	cd, ok := cls.Decl.(*syntax.ClassDecl)
	if !ok || !cls.Annotation {
		return nil
	}
	kotlin := false
	for i := range cd.Annotations {
		a := &cd.Annotations[i]
		if a.Target != "" || a.Class == nil {
			continue
		}
		switch a.Class.Name {
		case "kotlin/annotation/Repeatable":
			kotlin = true
		case "java/lang/annotation/Repeatable":
			if len(a.Values) == 1 && len(a.Values[0].Elems) == 1 {
				if lit, ok := a.Values[0].Elems[0].X.(*syntax.ClassLit); ok && lit.Class.K == types.Class {
					return lit.Class.C
				}
			}
			return nil
		}
	}
	if !kotlin {
		return nil
	}
	return &types.ClassSym{Name: cls.Name + "$Container", Annotation: true, Retention: cls.Retention}
}

// repeatableContainer generates the container of annotation class cd, c,
// if kotlinc generates one, and names it in c's
// java.lang.annotation.Repeatable, as kotlinc writes them: an annotation
// class that holds an array of cd's annotations in its value, with cd's
// @Target, @Retention and @java.lang.annotation.Inherited.
func (g *gen) repeatableContainer(c *cf.Class, cd *syntax.ClassDecl) {
	k := containerOf(cd.Sym)
	if k == nil || k.Decl != nil || k.Name != c.Name+"$Container" { // not kotlinc's
		return
	}
	const access = cf.AccPublic | cf.AccInterface | cf.AccAbstract | cf.AccAnnotation
	cc := g.newClass(access, k.Name, "java/lang/Object")
	cc.Interfaces = []string{"java/lang/annotation/Annotation"}
	cc.SourceFile = g.file.Path[strings.LastIndexByte(g.file.Path, '/')+1:]
	cc.AddAbstractMethod(cf.AccPublic|cf.AccAbstract, "value", "()[L"+c.Name+";")
	e := cf.InnerClassEntry{Inner: k.Name, Outer: c.Name, Simple: "Container", Access: access | cf.AccStatic}
	cc.InnerClasses = append(cc.InnerClasses, e)
	c.InnerClasses = append(c.InnerClasses, e)
	copied := []string{"kotlin/annotation/Target", "kotlin/annotation/Retention", "java/lang/annotation/Inherited"}
	for i := range cd.Annotations {
		a := &cd.Annotations[i]
		if a.Target == "" && a.Class != nil && slices.Contains(copied, a.Class.Name) {
			cc.Annotate(annotationOf(a), a.Class.Retention == types.RetentionRuntime)
		}
	}
	cc.Annotate(cf.Annotation{Type: "Lkotlin/jvm/internal/RepeatableContainer;"}, true)
	javaMetaAnnotations(cc, cd, false)
	h := kmeta.WriteSynthetic()
	h.XI |= kmeta.XIPublicSynthetic
	g.annotateMeta(cc, h)
	g.shared.classes[k.Name] = cc
	g.shared.later = append(g.shared.later, k.Name)
	c.Annotate(cf.Annotation{Type: "Ljava/lang/annotation/Repeatable;", Values: []cf.ElementPair{{Name: "value",
		Value: cf.ElementValue{Tag: 'c', Class: "L" + k.Name + ";"}}}}, true)
}
