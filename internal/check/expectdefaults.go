package check

import (
	"fmt"
	"math"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// An actual annotation class, or the class an actual typealias names,
// may give a parameter a default value its expect class gives too, but
// only the same one (ACTUAL_ANNOTATION_CONFLICTING_DEFAULT_ARGUMENT_VALUE,
// at the actual default value, or at a typealias's actual modifier); one
// the expect class gives and the typealias's Java annotation doesn't is
// the default of the annotation's uses through the typealias. Values are
// compared as constants, enum entries and arrays of them: others are the
// same as any.

// expectAnnotationParams returns the parameters of the expect annotation
// classes at the top level of files, by package and name, pkg:Name.
func expectAnnotationParams(files []*syntax.File) map[string][]*syntax.Param {
	out := map[string][]*syntax.Param{}
	for _, f := range files {
		for _, ds := range [][]syntax.Decl{f.Expects, f.Decls} {
			for _, d := range ds {
				if cd, ok := d.(*syntax.ClassDecl); ok && cd.Expect && cd.Annotation {
					out[f.Package+":"+cd.Name] = ctorParams(cd.CtorParams)
				}
			}
		}
	}
	return out
}

// expectAliasDefault reports whether the annotation named name, of a class
// of the class path, is so through an actual typealias whose expect
// annotation class gives parameter param a default value.
func (c *Checker) expectAliasDefault(name, param string) bool {
	if name == "" || len(c.u.expectAnnotParams) == 0 {
		return false
	}
	al := c.lookupAlias(name)
	d, ok := aliasDecl(al)
	if !ok || !d.Actual {
		return false
	}
	for _, p := range c.u.expectAnnotParams[al.Pkg+":"+al.Name] {
		if p.Name == param && p.Default != nil {
			return true
		}
	}
	return false
}

// expectAnnotationDefaults reports the actual annotation classes and
// typealiases of c's file whose default values differ from their expect
// classes'.
func (c *Checker) expectAnnotationDefaults() {
	for _, p := range c.expectPairs {
		e, ok := p.e.(*syntax.ClassDecl)
		if !ok || !e.Annotation {
			continue
		}
		eps := ctorParams(e.CtorParams)
		switch a := p.a.(type) {
		case *syntax.ClassDecl:
			for _, ap := range ctorParams(a.CtorParams) {
				ep := expectParamNamed(eps, ap.Name)
				if ep == nil || ep.Default == nil || ap.Default == nil || ep.Default == ap.Default || ap.Sym == nil {
					continue
				}
				ak, aok := defaultKeys(ap.Default)
				ek, eok := p.ec.expectDefaultKeys(ep.Default, ap.Sym.Type)
				if aok && eok && ak != ek {
					c.errorf(syntax.StartPos(ap.Default), "ACTUAL_ANNOTATION_CONFLICTING_DEFAULT_ARGUMENT_VALUE", "default argument value inside 'actual' annotation class is different from the one in its 'expect' declaration")
				}
			}
		case *syntax.TypeAliasDecl:
			if a.Sym == nil || !a.Sym.Resolved || a.Sym.Type.K != types.Class || a.Sym.Type.C == nil {
				continue
			}
			target := a.Sym.Type.C
			target.Ensure()
			params := c.annotationParams(target)
			for _, ep := range eps {
				jv := target.AnnotationDefaults[ep.Name]
				if ep.Default == nil || jv == nil {
					continue
				}
				var t types.Type
				for _, v := range params {
					if v.Name == ep.Name {
						t = v.Type
					}
				}
				ak, aok := elementKeys(*jv)
				ek, eok := p.ec.expectDefaultKeys(ep.Default, t)
				if aok && eok && ak != ek {
					c.errorf(actualModPos(a), "ACTUAL_ANNOTATION_CONFLICTING_DEFAULT_ARGUMENT_VALUE", "default argument value of '%s' of the class actual typealias %s names is different from the one in its 'expect' declaration", ep.Name, declName(a))
					break
				}
			}
		}
	}
}

func expectParamNamed(ps []*syntax.Param, name string) *syntax.Param {
	for _, p := range ps {
		if p.Name == name {
			return p
		}
	}
	return nil
}

// expectDefaultKeys checks default value x of a parameter of an expect
// annotation class of c's file, of type t, quietly, and returns its key
// as defaultKeys does.
func (c *Checker) expectDefaultKeys(x syntax.Expr, t types.Type) (string, bool) {
	if t.K == types.Invalid {
		return "", false
	}
	c.quietly(func() {
		saved := c.state
		c.state = state{scope: &scope{}}
		c.annotArgs++
		c.value(x, t)
		c.annotArgs--
		c.state = saved
	})
	return defaultKeys(x)
}

// defaultKeys returns a key of checked default value x of an annotation
// class's parameter that is the same for the same value, or false if it
// isn't known: a constant, an enum entry, or an array of them.
func defaultKeys(x syntax.Expr) (string, bool) {
	if elems, ok := syntax.ArrayElems(x); ok {
		var b strings.Builder
		b.WriteByte('[')
		for _, e := range elems {
			k, ok := defaultKeys(e)
			if !ok {
				return "", false
			}
			b.WriteString(k + ",")
		}
		b.WriteByte(']')
		return b.String(), true
	}
	if _, ok := x.(*syntax.ClassLit); ok {
		return "", false
	}
	return elemKey(syntax.AnnotationElem{X: x})
}

// elementKeys returns the key of v, a default value of a class file, as
// defaultKeys does.
func elementKeys(v classfile.ElementValue) (string, bool) {
	switch v.Tag {
	case '[':
		var b strings.Builder
		b.WriteByte('[')
		for _, e := range v.Elems {
			k, ok := elementKeys(e)
			if !ok {
				return "", false
			}
			b.WriteString(k + ",")
		}
		b.WriteByte(']')
		return b.String(), true
	case 'e':
		return "ref:" + strings.TrimSuffix(strings.TrimPrefix(v.Enum[0], "L"), ";") + "." + v.Enum[1], true
	case 'B', 'C', 'I', 'S', 'Z', 'J', 'F', 'D', 's':
		return constKey(v.Const)
	}
	return "", false
}

// constKey returns a key of constant v, as codegen computes constants,
// that is the same for the same value.
func constKey(v any) (string, bool) {
	switch v := v.(type) {
	case int64:
		return fmt.Sprintf("i:%d", v), true
	case float64:
		return fmt.Sprintf("d:%x", math.Float64bits(v)), true
	case float32:
		return fmt.Sprintf("f:%x", math.Float32bits(v)), true
	case string:
		return fmt.Sprintf("s:%q", v), true
	case bool:
		return fmt.Sprintf("b:%v", v), true
	}
	return "", false
}

// actualDefaultArguments reports the default values written on the
// parameters of the actual functions and constructors of c's file, which
// only their expect declarations may give
// (ACTUAL_FUNCTION_WITH_DEFAULT_ARGUMENTS); an actual annotation class's
// constructor may.
func (c *Checker) actualDefaultArguments() {
	for _, p := range c.expectPairs {
		if p.a == nil || !isActualDecl(p.a) || p.acls != nil && p.acls.Annotation {
			continue
		}
		var ps []*syntax.Param
		switch a := p.a.(type) {
		case *syntax.FunDecl:
			ps = a.Params
		case *syntax.SecondaryCtor:
			ps = a.Params
		}
		for _, q := range ps {
			if q.Default == nil || c.u.expectDefaults[q.Default] {
				continue
			}
			at := q.P
			if len(q.Annotations) > 0 && q.Annotations[0].P.Before(at) {
				at = q.Annotations[0].P
			}
			c.errorf(at, "ACTUAL_FUNCTION_WITH_DEFAULT_ARGUMENTS", "actual function cannot have default argument values, they should be declared in the expected function")
		}
	}
}
