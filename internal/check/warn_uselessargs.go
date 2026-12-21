package check

import (
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// This file has the useless type arguments that kotlinc 2.5 only warns
// of, as its ForbidUselessTypeArgumentsIn26 makes them errors in Kotlin
// 2.6 (KTLC-390). The others are in inner.go (argsOnPackage),
// warn_classliteral.go and warn_getclassargs.go.

// ktlc390 ends the messages of the warnings that become errors in Kotlin
// 2.6 with ForbidUselessTypeArgumentsIn26.
const ktlc390 = ". This will become an error in language version 2.6. See: https://youtrack.jetbrains.com/issue/KTLC-390"

// ktlc390Errors are the errors that the KTLC-390 warnings become with
// ForbidUselessTypeArgumentsIn26.
var ktlc390Errors = map[string]string{
	"TYPE_ARGUMENTS_NOT_ALLOWED_WARNING":                  "TYPE_ARGUMENTS_NOT_ALLOWED",
	"EXPLICIT_TYPE_ARGUMENTS_IN_PROPERTY_ACCESS_WARNING":  "EXPLICIT_TYPE_ARGUMENTS_IN_PROPERTY_ACCESS",
	"WRONG_NUMBER_OF_TYPE_ARGUMENTS_IN_GET_CLASS_WARNING": "WRONG_NUMBER_OF_TYPE_ARGUMENTS",
	"CLASS_LITERAL_LHS_NOT_A_CLASS_WARNING":               "CLASS_LITERAL_LHS_NOT_A_CLASS",
}

// uselessArgs reports name, one of the KTLC-390 warnings, with the
// message format and args: kotlinc 2.5's warning, whose message ktlc390
// ends, or, with ForbidUselessTypeArgumentsIn26, the error it becomes.
func (c *Checker) uselessArgs(p syntax.Pos, name, format string, args ...any) {
	if c.u.features.On(langfeat.ForbidUselessTypeArgumentsIn26) {
		c.errorf(p, ktlc390Errors[name], format, args...)
		return
	}
	c.warnf(p, name, format+ktlc390, args...)
}

// uselessPropTypeArgs reports whether x, a name written with type
// arguments but without a call, Unit<Int>, is one whose type arguments
// kotlinc only warns of (EXPLICIT_TYPE_ARGUMENTS_IN_PROPERTY_ACCESS_WARNING)
// where it reports EXPLICIT_TYPE_ARGUMENTS_IN_PROPERTY_ACCESS for the
// others: its FirStandaloneQualifierChecker, before 2.6, reports the
// error unless the qualifier's type is Unit, which it is for the Unit
// object, and for a typealias to an object, whose type arguments leave
// it a qualifier without a value. A typealias to a class's companion
// object, as C<Int> for C's, still errs.
func (c *Checker) uselessPropTypeArgs(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Ident:
		if x.Sym != nil {
			return false // a variable
		}
		if x.Unit {
			return true // Unit, or a typealias to it
		}
		if a := c.lookupAlias(x.Name); a != nil {
			cls := a.Class()
			return cls != nil && x.Object == cls && ensured(cls).Object
		}
	case *syntax.Member:
		return x.Prop == nil && x.Object != nil && x.Object.Name == "kotlin/Unit"
	}
	return false
}

// uselessPropArgWarnings reports the type arguments uselessPropTypeArgs
// and typedStatic found.
func (c *Checker) uselessPropArgWarnings() {
	for _, p := range c.uselessPropArgs {
		c.uselessArgs(p, "EXPLICIT_TYPE_ARGUMENTS_IN_PROPERTY_ACCESS_WARNING", "object access cannot have explicit type arguments")
	}
	for p, block := range c.typedStatics {
		if block {
			c.errorf(p, "TYPE_ARGUMENTS_NOT_ALLOWED", "type arguments are not allowed when static member is accessed")
			continue
		}
		c.uselessArgs(p, "TYPE_ARGUMENTS_NOT_ALLOWED_WARNING", "type arguments are not allowed when static member is accessed")
	}
}

// annotationSegmentArgs reports the type arguments written on the package
// segments of annotation a's name, as argsOnPackage does those of a type,
// and returns the type arguments of its class: @p<Int>.q.A only warns,
// @p.q<Int>.A is an error, and neither are A's.
func (c *Checker) annotationSegmentArgs(a *syntax.Annotation) []*syntax.TypeArg {
	args := a.TypeArgs
	for i, s := range a.SegmentArgs {
		if !c.u.isPackage(s.Name) || c.lookupClass(s.Name) != nil || c.lookupAlias(s.Name) != nil {
			continue // a class's, which are reported as the class's
		}
		next, _, _ := strings.Cut(strings.TrimPrefix(a.Name, s.Name+"."), ".")
		if c.u.isPackage(s.Name + "." + next) {
			c.uselessArgs(s.P, "TYPE_ARGUMENTS_NOT_ALLOWED_WARNING", "type arguments are not allowed for packages")
		} else {
			c.errorf(s.P, "TYPE_ARGUMENTS_NOT_ALLOWED", "type arguments are not allowed for packages")
		}
		if i == len(a.SegmentArgs)-1 && len(args) > 0 && len(s.Args) > 0 && &args[0] == &s.Args[0] {
			args = nil // the last segment has none
		}
	}
	return args
}
