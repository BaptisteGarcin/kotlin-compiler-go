package codegen

import (
	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/kmeta"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// noArgMessage is why Kotlin code can't call the constructor.
const noArgMessage = "No-arg constructor is hidden from direct usage"

// noArgMeta returns the constructor in the class's metadata, where Kotlin
// reads that it is hidden.
func noArgMeta() *kmeta.Constructor {
	return &kmeta.Constructor{
		Flags: kmeta.MakeFlags(true, kmeta.Public, 0, 0) | kmeta.CtorSecondary,
		JVM:   kmeta.JVMSig{Name: "<init>", Desc: "()V"},
		Annotations: []*kmeta.Annotation{
			{Class: "kotlin/Deprecated", Args: []kmeta.AnnotationArg{
				{Name: "message", Value: kmeta.AnnotationValue{Kind: kmeta.ValueString, Str: noArgMessage}},
				{Name: "level", Value: kmeta.AnnotationValue{Kind: kmeta.ValueEnum, Class: "kotlin/DeprecationLevel", Str: "HIDDEN"}},
			}},
			{Class: "java/lang/Deprecated"},
		},
	}
}

// noArgConstructor generates the constructor without parameters that the
// no-arg compiler plugin gives a class, for reflection: it calls the
// superclass's, and leaves the fields unset unless the plugin is told to
// run the initializers.
func (g *gen) noArgConstructor(cd *syntax.ClassDecl) {
	cls := cd.Sym
	g.code = g.cls.NewMethod(cf.AccPublic, "<init>", "()V")
	m := g.cls.LastMethod()
	m.Annotate(cf.Annotation{Type: "Lkotlin/Deprecated;", Values: []cf.ElementPair{
		{Name: "message", Value: cf.ElementValue{Tag: 's', Const: noArgMessage}},
		{Name: "level", Value: cf.ElementValue{Tag: 'e', Enum: [2]string{"Lkotlin/DeprecationLevel;", "HIDDEN"}}},
	}}, true)
	m.Annotate(cf.Annotation{Type: "Ljava/lang/Deprecated;"}, true)
	g.prefix = "_init_$lambda"
	g.retType = types.UnitType
	g.loops, g.tries = nil, nil
	g.code.AllocLocal("L" + cls.Name + ";")
	g.line(cd.P)
	g.code.Local(cf.ALOAD, 0)
	switch x := cd.NoArg.Super; {
	case x.Sym != nil:
		g.ctorCall(x)
	default:
		super := "java/lang/Object"
		if cls.Super != nil {
			super = cls.Super.Name
		}
		g.code.Invoke(cf.INVOKESPECIAL, super, "<init>", "()V")
	}
	if cd.NoArg.Initializers {
		g.bodyInitializers(cd)
	}
	g.code.Op(cf.RETURN)
	g.check()
}

// declMods returns the modifiers of a property's declaration.
func declMods(d any) syntax.Modifiers {
	switch d := d.(type) {
	case *syntax.PropDecl:
		return d.Modifiers
	case *syntax.CtorParam:
		return d.Modifiers
	}
	return syntax.Modifiers{}
}
