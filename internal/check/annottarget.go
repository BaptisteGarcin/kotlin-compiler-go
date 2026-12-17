package check

import (
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Where an annotation can be written is checked as kotlinc does, for the
// annotation classes whose targets kc knows (types.ClassSym.TargetsKnown):
// the program's, and the class path's Kotlin ones and Java ones with a
// @Target. An annotation without a use-site target must have one of the
// targets of the element it is on; one with a use-site target, @get:A,
// that target's, and the element must have it.

// siteKind is the kind of element annotations are written on.
type siteKind uint8

const (
	siteUnchecked siteKind = iota
	siteClass
	siteEnumEntry
	siteCtor
	siteFun
	siteProp     // a property
	siteCtorProp // a constructor's val or var parameter
	siteParam    // a value parameter
	siteTypealias
	siteFile
	siteLocal // a local variable, or a catch block's parameter
	siteExpr  // an expression or another statement
	siteInit  // an init block

	siteType      // a type: @A T
	siteTypeParam // a type parameter
	siteRecv      // an extension's receiver: @receiver:A T.f()
)

// recvSite is the site of an extension's receiver, whose annotations
// with the use-site target @receiver: go to the receiver parameter.
var recvSite = annotSite{siteRecv, types.TargetValueParameter, "type usage", false, false, false, false}

// annotSite is an element annotations are written on: its kind, the
// targets an annotation on it may have, and kotlinc's name for it.
type annotSite struct {
	kind    siteKind
	targets types.Targets
	name    string
	// bound is set on the types of a type parameter's bounds, where, as
	// kotlinc, annotations' targets are checked but not their repeats:
	// where X : @A @A Comparable<X> is accepted.
	bound bool
	// outerThis is set on the supertypes of an inner class, whose
	// annotations' arguments see the instance members of its outer
	// class, their owner, and on an inner typealias, which sees those of
	// the class it is in.
	outerThis bool
	// header is set on a constructor and its parameters, whose
	// annotations' arguments, as kotlinc's, don't see the instance
	// members of the class (but those of an inner class's outer class).
	header bool
	// block is set on a control structure's block, @A { ... }, whose
	// annotations' targets kotlinc doesn't check (KT-52175), but their
	// use-site targets.
	block bool
}

// inHeader returns site s of a constructor's header: the constructor or
// one of its parameters.
func inHeader(s annotSite) annotSite {
	s.header = true
	return s
}

var (
	ctorSite      = annotSite{siteCtor, types.TargetConstructor, "constructor", false, false, true, false}
	paramSite     = annotSite{siteParam, types.TargetValueParameter, "value parameter", false, false, false, false}
	typealiasSite = annotSite{siteTypealias, types.TargetTypealias, "typealias", false, false, false, false}
	fileSite      = annotSite{siteFile, types.TargetFile, "file", false, false, false, false}
	enumEntrySite = annotSite{siteEnumEntry, types.TargetProperty | types.TargetField, "enum entry", false, false, false, false}
	localVarSite  = annotSite{siteLocal, types.TargetLocalVariable, "local variable", false, false, false, false}
	catchSite     = annotSite{siteLocal, types.TargetValueParameter | types.TargetLocalVariable, "value parameter", false, false, false, false}
	localFunSite  = annotSite{siteFun, types.TargetFunction, "local function", false, false, false, false}
	exprSite      = annotSite{siteExpr, types.TargetExpression, "expression", false, false, false, false}
	// A lambda and an anonymous function are functions too, and an object
	// expression a class.
	lambdaSite     = annotSite{siteExpr, types.TargetFunction | types.TargetExpression, "expression", false, false, false, false}
	objectExprSite = annotSite{siteExpr, types.TargetClass | types.TargetExpression, "expression", false, false, false, false}
	initSite       = annotSite{siteInit, 0, "initializer", false, false, false, false}
	blockSite      = annotSite{kind: siteExpr, targets: types.TargetExpression, name: "expression", block: true}
)

func classSite(d *syntax.ClassDecl) annotSite {
	s := annotSite{siteClass, types.TargetClass, "class", false, false, false, false}
	switch {
	case d.Annotation:
		s.targets |= types.TargetAnnotationClass
		s.name = "annotation class"
	case d.Enum:
		s.name = "enum class"
	case d.Interface:
		s.name = "interface"
	case d.Companion:
		s.name = "companion object"
	case d.Object:
		s.name = "object"
	}
	return s
}

func funSite(owner *types.ClassSym) annotSite {
	if owner == nil {
		return annotSite{siteFun, types.TargetFunction, "top level function", false, false, false, false}
	}
	return annotSite{siteFun, types.TargetFunction, "member function", false, false, false, false}
}

// propSite is the site of a property, whose annotations without a use-site
// target go to the property or else its field. kc doesn't check which
// properties have fields.
func propSite(owner *types.ClassSym) annotSite {
	if owner == nil {
		return annotSite{siteProp, types.TargetProperty | types.TargetField, "top level property", false, false, false, false}
	}
	return annotSite{siteProp, types.TargetProperty | types.TargetField, "member property", false, false, false, false}
}

// ctorParamSite is the site of a parameter of class cls's primary
// constructor: a property's also has the property's targets, but an
// annotation class's properties have no fields.
func ctorParamSite(cls *types.ClassSym, cp *syntax.CtorParam) annotSite {
	if !cp.IsProp {
		return inHeader(paramSite)
	}
	s := annotSite{siteCtorProp, types.TargetValueParameter | types.TargetProperty | types.TargetField, "value parameter", false, false, true, false}
	if cls != nil && cls.Annotation {
		s.targets &^= types.TargetField
	}
	return s
}

// useSiteTargets are the targets that use-site targets require.
var useSiteTargets = map[string]types.Targets{
	"field": types.TargetField, "delegate": types.TargetField, "property": types.TargetProperty,
	"get": types.TargetGetter, "set": types.TargetSetter, "setparam": types.TargetValueParameter,
	"param": types.TargetValueParameter, "file": types.TargetFile,
	"receiver": types.TargetValueParameter,
}

// annotationTarget checks where annotation a, of annotation class cls, is
// written: on site.
func (c *Checker) annotationTarget(a *syntax.Annotation, cls *types.ClassSym, site annotSite) {
	if site.kind == siteUnchecked || !cls.TargetsKnown {
		return
	}
	if site.kind == siteExpr && isJavaClass(cls) {
		return // kotlinc doesn't check a Java annotation on an expression
	}
	switch {
	case site.kind == siteExpr && a.Target != "":
		c.useSiteOnExpr(a, cls, site)
	case a.Accessor && site.kind == siteProp:
		// @A get(): the getter's.
		t, name := types.TargetGetter, "getter"
		if a.Target == "set" {
			t, name = types.TargetSetter, "setter"
		}
		if cls.Targets&t == 0 {
			c.errorf(a.P, "WRONG_ANNOTATION_TARGET", "this annotation is not applicable to target '%s'", name)
		}
	case a.Target == "":
		if cls.Targets&site.targets == 0 {
			c.errorf(a.P, "WRONG_ANNOTATION_TARGET", "this annotation is not applicable to target '%s'", site.name)
		}
	case site.kind == siteFile && a.Target != "file":
		// @get:A before the package directive: a file annotation of
		// another target, as K2 reports it.
		switch a.Target {
		case "all":
			c.errorf(a.P, "INAPPLICABLE_ALL_TARGET", "'@all:' annotations cannot be applied to elements other than properties")
			return
		case "get", "set", "property", "setparam":
			c.errorf(a.P, "INAPPLICABLE_TARGET_ON_PROPERTY", "'@%s:' annotations can only be applied to property declarations.", a.Target)
		case "param":
			c.errorf(a.P, "INAPPLICABLE_PARAM_TARGET", "'@param:' annotations could be applied only to primary constructor parameters")
		case "receiver":
			c.errorf(a.P, "WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET", "this annotation is not applicable to target 'declaration' and use-site target '@receiver'")
		}
		c.errorf(a.P, "WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET", "this annotation is not applicable to target 'file' and use-site target '@%s'", a.Target)
	case a.Target == "all":
		// A property's are checked by allTargets, and the other
		// declarations' by noAllTarget.
		if site.kind == siteType {
			c.errorf(a.P, "WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET", "this annotation is not applicable to target '%s' and use-site target '@all'", site.name)
		}
	default:
		switch site.kind {
		case siteClass, siteCtor, siteFun, siteEnumEntry:
			switch a.Target {
			case "get", "set", "property", "setparam":
				// As kotlinc, besides the target the annotation's class
				// may not have there.
				c.errorf(a.P, "INAPPLICABLE_TARGET_ON_PROPERTY", "'@%s:' annotations can only be applied to property declarations.", a.Target)
			case "param":
				// A function's is reported with its other annotations
				// (see noParamTarget).
				if site.kind != siteFun {
					c.errorf(a.P, "INAPPLICABLE_PARAM_TARGET", "'@param:' annotations could be applied only to primary constructor parameters")
				}
			}
		}
		want, ok := useSiteTargets[a.Target]
		if !ok || !c.useSiteApplies(a.Target, site) {
			return
		}
		if cls.Targets&want == 0 || !useSiteOn(a.Target, site) {
			c.errorf(a.P, "WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET", "this annotation is not applicable to target '%s' and use-site target '@%s'", site.name, a.Target)
		}
	}
}

// useSiteApplies reports whether kc checks use-site target u on site: on
// a property or a constructor's property, a file, or the elements that
// kotlinc reports it on, not those it reports another error for, as
// @param: on a function.
func (c *Checker) useSiteApplies(u string, site annotSite) bool {
	if u == "file" {
		// @file: on a declaration: kotlinc reports both that it isn't on
		// the file (INAPPLICABLE_FILE_TARGET) and its target.
		switch site.kind {
		case siteFile, siteProp, siteCtorProp, siteClass, siteCtor, siteFun, siteParam, siteType:
			return true
		}
		return false
	}
	switch site.kind {
	case siteProp:
		return u != "param" && u != "file"
	case siteCtorProp:
		return u != "file"
	case siteFile:
		return u == "file"
	case siteClass:
		return u != "file"
	case siteCtor:
		return u != "file" && u != "set"
	case siteFun:
		switch u {
		case "field", "delegate", "property", "get", "set", "setparam":
			return true
		}
	case siteParam:
		switch u {
		case "field", "delegate", "property", "get":
			return true
		}
	case siteType:
		return true // kotlinc reports any use-site target on a type
	case siteRecv:
		return u == "receiver"
	}
	return false
}

// useSiteOn reports whether site has use-site target u.
func useSiteOn(u string, site annotSite) bool {
	switch site.kind {
	case siteProp:
		return u != "param"
	case siteCtorProp:
		return true
	case siteFile:
		return u == "file"
	case siteRecv:
		return u == "receiver"
	}
	return false
}

// repeatKey identifies the annotations of one class on one target of an
// element, which only a repeatable class can have several of.
type repeatKey struct {
	cls    *types.ClassSym
	target string
}

// repeated reports annotation a, of annotation class cls, on site if
// another annotation among seen has the same class and target, and
// records it.
func (c *Checker) repeated(a *syntax.Annotation, cls *types.ClassSym, site annotSite, seen map[repeatKey]*syntax.Annotation) {
	if site.kind == siteUnchecked || site.bound || !cls.TargetsKnown && !javaRepeatChecked(a, cls, site) || repeatable(cls) {
		return
	}
	if a.Target == "all" {
		// @all: is on each of the property's elements it applies to.
		if site.kind != siteProp && site.kind != siteCtorProp {
			return
		}
		reported := false
		for _, t := range [...]string{"param", "property", "field", "get", "setparam"} {
			if t == "param" && site.kind != siteCtorProp || cls.Targets&useSiteTargets[t] == 0 {
				continue
			}
			k := repeatKey{cls, t}
			if prev := seen[k]; prev != nil && !reported {
				reported = c.repeatedAt(a, prev, t) == a
			}
			seen[k] = c.laterRepeat(a, seen[k], t)
		}
		return
	}
	target := a.Target
	if target == "" {
		switch site.kind {
		case siteProp:
			// A property's go to the property, or else to its field.
			switch {
			case cls.Targets&types.TargetProperty != 0:
				target = "property"
			case cls.Targets&types.TargetField != 0:
				target = "field"
			}
		case siteCtorProp:
			// A constructor property's go to the parameter, or else to
			// the property, or else to its field.
			switch {
			case cls.Targets&types.TargetValueParameter != 0:
				target = "param"
			case cls.Targets&types.TargetProperty != 0:
				target = "property"
			case cls.Targets&types.TargetField != 0:
				target = "field"
			default:
				target = "param"
			}
		}
	}
	if a.OnAccessor {
		return // inapplicable there (INAPPLICABLE_TARGET_ON_PROPERTY)
	}
	k := repeatKey{cls, target}
	if prev := seen[k]; prev != nil {
		c.repeatedAt(a, prev, target)
	}
	seen[k] = c.laterRepeat(a, seen[k], target)
}
