package codegen

import "github.com/barteo/kotlin-compiler-go/internal/syntax"

// With -Xlambdas=class (Options.LambdasClass), kotlinc compiles a lambda
// of a function type to a class of its own, as it did before
// invokedynamic: Owner$f$1, which extends kotlin.jvm.internal.Lambda and
// implements the function type's interface, as a @JvmSerializableLambda's
// (see lambdaClass). One that captures nothing is the class's INSTANCE.
// Lambdas converted to Java or fun interfaces, and callable references
// converted to function types, are still invokedynamic call sites, as
// kotlinc's (-Xsam-conversions is another option).

// classLambda reports whether lambda x is an object of a class of its own
// because of -Xlambdas=class.
func (g *gen) classLambda(x *syntax.Lambda) bool {
	return (g.shared.opts.LambdasClass || g.oldAnnotated(x)) && x.SAM == nil && x.KFun == nil && x.KProp == nil && x.Ref == nil &&
		!x.Suspend && !x.Composable && !x.Inline && !varArity(x)
}

// samClassLambda reports whether lambda x, converted to a Java or fun
// interface, is an object of a class of its own that implements it
// because of -Xsam-conversions=class.
func (g *gen) samClassLambda(x *syntax.Lambda) bool {
	return (g.shared.opts.SAMClass || g.oldAnnotated(x)) && x.SAM != nil && x.KFun == nil && x.KProp == nil && x.Ref == nil &&
		!x.Suspend && !x.Composable && !x.Inline
}

// oldAnnotated reports whether lambda x is annotated and compiled at a
// language version before 2.3, at which it has a class with its
// annotations (JvmIndyAllowLambdasWithAnnotations).
func (g *gen) oldAnnotated(x *syntax.Lambda) bool {
	return !g.shared.opts.Language.Has("JvmIndyAllowLambdasWithAnnotations") && len(g.file.Annotated[x]) > 0
}

// classLambdaName returns the name of the class of lambda x, if
// classLambda, as kotlinc names it (see LambdaNames), or "" for
// lambdaClass to choose one: for a lambda of a copy of an inline function,
// and where kc's name for an object expression's class, or for another
// lambda's, is that name.
func (g *gen) classLambdaName(x *syntax.Lambda) string {
	if !g.classLambda(x) && !g.samClassLambda(x) || g.declaredInCopy(x) {
		return ""
	}
	name, ok := g.shared.opts.Lambdas[x]
	if !ok || g.file.Named[name] || g.lambdaNameUsed(name) {
		return ""
	}
	return name
}

// lambdaNameUsed reports whether a class of a lambda that lambdaClass
// generated in the file is named name.
func (g *gen) lambdaNameUsed(name string) bool { return g.shared.count["\x00class:"+name] > 0 }

// useLambdaName records that lambdaClass named a lambda's class name.
func (g *gen) useLambdaName(name string) { g.shared.count["\x00class:"+name]++ }

// inPrivateClass reports whether the code being generated is the method
// of a lambda's class that isn't public ABI (see lambdaCtx.private).
func (g *gen) inPrivateClass() bool { return g.lam != nil && g.lam.private }
