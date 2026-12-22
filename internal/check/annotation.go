package check

import (
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Annotation classes are declared, and their parameters checked, but kc
// ignores annotations: an annotation class compiles to an annotation
// interface whose abstract methods are its parameters.

// throws returns the classes that @Throws(A::class, ...) among
// modifiers m names, by internal name, for the method's Exceptions
// attribute. A class it can't find is left out.
func (c *Checker) throws(m *syntax.Modifiers) []string {
	a := m.Find("", "Throws")
	if a == nil {
		return nil
	}
	out := []string{} // @Throws() is one all the same: see FunSym.Throws
	for _, arg := range a.Args {
		var name strings.Builder
		for _, t := range arg.Toks {
			if t.Kind == syntax.COLON_COLON {
				break
			}
			name.WriteString(t.Text)
		}
		if cls := c.lookupClass(name.String()); cls != nil {
			out = append(out, cls.Name)
		}
	}
	return out
}

// throwingMethods returns the Exceptions of the methods of a Kotlin
// class of the class path that declare checked exceptions, by name and
// descriptor. As kotlinc 2.5 does (KT-89698), a function of the class is
// taken as annotated @Throws with them: @Throws is SOURCE-retained, so
// the attribute is all a class file keeps of it. A Java class's methods
// are taken as they are, without (javac's throws clauses aren't @Throws).
func throwingMethods(info *classfile.Info) map[string][]string {
	var m map[string][]string
	for _, f := range info.Methods {
		if len(f.Throws) > 0 {
			if m == nil {
				m = map[string][]string{}
			}
			m[f.Name+f.Desc] = f.Throws
		}
	}
	return m
}

// declaredAnnotation returns the retention and targets of an annotation
// class of the program, from its @Retention and @Target: RUNTIME and the
// default targets without them. Without Kotlin's @Retention, a
// @java.lang.annotation.Retention gives the retention, as in kotlinc.
func declaredAnnotation(m *syntax.Modifiers) (types.Retention, types.Targets) {
	ret, targets := types.RetentionRuntime, types.DefaultTargets
	javaRet, kotlinRet := types.NoRetention, false
	names := func(a *syntax.Annotation) []string {
		var out []string
		for _, arg := range a.Args {
			for _, t := range arg.Toks {
				if t.Kind == syntax.IDENT {
					out = append(out, t.Text)
				}
			}
		}
		return out
	}
	for i := range m.Annotations {
		a := &m.Annotations[i]
		switch {
		case a.Target != "":
		case a.Name == "Retention" || a.Name == "kotlin.annotation.Retention":
			kotlinRet = true
			for _, n := range names(a) {
				if r := types.RetentionOf(n); r != types.NoRetention {
					ret = r
				}
			}
		case a.Name == "java.lang.annotation.Retention":
			for _, n := range names(a) {
				if r := types.RetentionOf(n); r != types.NoRetention {
					javaRet = r
				}
			}
		case a.Name == "Target" || a.Name == "kotlin.annotation.Target":
			targets = types.KotlinTargets(names(a))
		}
	}
	if !kotlinRet && javaRet != types.NoRetention {
		ret = javaRet
	}
	return ret, targets
}

// recordComponentAnnotation reports whether Java applies the program's
// annotation class of modifiers m to record components: if its
// @java.lang.annotation.Target, written qualified, has RECORD_COMPONENT,
// or else it has no Kotlin @Target either, from which kotlinc writes
// one that hasn't.
func recordComponentAnnotation(m *syntax.Modifiers) bool {
	kotlin := false
	for i := range m.Annotations {
		a := &m.Annotations[i]
		switch {
		case a.Target != "":
		case a.Name == "java.lang.annotation.Target":
			for _, arg := range a.Args {
				for _, t := range arg.Toks {
					if t.Kind == syntax.IDENT && t.Text == "RECORD_COMPONENT" {
						return true
					}
				}
			}
			return false
		case a.Name == "Target" || a.Name == "kotlin.annotation.Target":
			kotlin = true
		}
	}
	return !kotlin
}

// resolveAnnotationTargets gives the program's annotation classes whose
// @Target has an argument of another class than AnnotationTarget no
// targets, as K2, which reports the argument's type: @Target(
// AnnotationTarget.TYPE) where AnnotationTarget is a nested enum of the
// class's supertype (ARGUMENT_TYPE_MISMATCH). declaredAnnotation read
// the targets from the arguments' names alone. Only a qualified argument
// is resolved, by its qualifier.
func (c *Checker) resolveAnnotationTargets() {
	saved := c.lookupCls
	defer func() { c.lookupCls = saved }()
	for _, d := range c.classes {
		if !d.Annotation || d.Sym == nil {
			continue
		}
		c.lookupCls = d.Sym.Outer // as the class's own annotations are resolved
		for i := range d.Annotations {
			a := &d.Annotations[i]
			if a.Target != "" || a.Name != "Target" && a.Name != "kotlin.annotation.Target" {
				continue
			}
			if c.requiredTargetAmbiguous(a, c.lookupClass(a.Name)) {
				// Read as kotlin.annotation.Target, as K2 does before
				// it resolves types: its arguments' names are the
				// targets.
				continue
			}
			for _, arg := range a.Args {
				q, ok := argQualifier(arg.Toks)
				if !ok {
					continue
				}
				if cls := c.lookupClass(q); cls != nil && cls.Name != "kotlin/annotation/AnnotationTarget" {
					d.Sym.Targets = 0
				}
			}
		}
	}
}

// argQualifier returns the qualifier of an argument written as a
// qualified name, a.b.C.X's a.b.C.
func argQualifier(toks []syntax.Token) (string, bool) {
	if len(toks) < 3 || len(toks)%2 == 0 {
		return "", false
	}
	var sb strings.Builder
	for i, t := range toks {
		want := syntax.IDENT
		if i%2 == 1 {
			want = syntax.DOT
		}
		if t.Kind != want {
			return "", false
		}
		if i < len(toks)-2 {
			sb.WriteString(t.Text)
		}
	}
	return sb.String(), true
}

// annotationClass checks the declaration of an annotation class, with
// kotlinc's messages.
func (c *Checker) annotationClass(d *syntax.ClassDecl) {
	switch {
	case d.Interface:
		c.errorf(d.P, "WRONG_MODIFIER_TARGET", "modifier 'annotation' is not applicable to 'interface'")
	case d.Object:
		c.errorf(d.P, "WRONG_MODIFIER_TARGET", "modifier 'annotation' is not applicable to 'object'")
	}
	for _, m := range []struct {
		set  bool
		name string
	}{{d.Open, "open"}, {d.Abstract, "abstract"}, {d.Sealed, "sealed"}, {d.Data, "data"}, {d.Enum, "enum"}} {
		if m.set {
			c.errorf(d.P, "WRONG_MODIFIER_TARGET", "modifier '%s' is not applicable to 'annotation class'", m.name)
		}
	}
	if len(d.Supers) > 0 {
		c.errorf(d.Supers[0].Type.P, "SUPERTYPES_FOR_ANNOTATION_CLASS", "annotation class cannot have supertypes")
	}
	if ret, targets := declaredAnnotation(&d.Modifiers); ret != types.RetentionSource && targets&types.TargetExpression != 0 {
		// Class files don't keep an expression's annotations.
		p := d.P
		if a := d.Find("", "Retention"); a != nil {
			p = a.P
		} else if a := d.Find("", "Target"); a != nil {
			p = a.P
		}
		c.errorf(p, "RESTRICTED_RETENTION_FOR_EXPRESSION_ANNOTATION_ERROR", "expression annotations with retention other than SOURCE are prohibited")
	}
	for _, m := range d.Members {
		var p syntax.Pos
		switch m := m.(type) {
		case *syntax.ClassDecl:
			continue // nested classes are allowed
		case *syntax.FunDecl:
			p = m.P
		case *syntax.PropDecl:
			p = m.P
		case *syntax.InitBlock:
			p = m.P
		case *syntax.SecondaryCtor:
			p = m.P
		case *syntax.CompanionBlock:
			// Its members, as kotlinc reports them.
			blockMembers(m, func(bm syntax.Decl) {
				switch bm := bm.(type) {
				case *syntax.FunDecl:
					c.errorf(bm.P, "ANNOTATION_CLASS_MEMBER", "members are prohibited in annotation classes")
				case *syntax.PropDecl:
					c.errorf(bm.P, "ANNOTATION_CLASS_MEMBER", "members are prohibited in annotation classes")
				}
			})
			continue
		}
		c.errorf(p, "ANNOTATION_CLASS_MEMBER", "members are prohibited in annotation classes")
	}
}

// annotationParam checks a parameter of an annotation class's
// constructor, which becomes one of its abstract methods.
func (c *Checker) annotationParam(cls *types.ClassSym, cp *syntax.CtorParam) {
	switch {
	case !cp.IsProp:
		c.errorf(cp.P, "MISSING_VAL_ON_ANNOTATION_PARAMETER", "'val' keyword is missing in annotation parameter")
	case cp.Mutable:
		c.errorf(cp.P, "VAR_ANNOTATION_PARAMETER", "an annotation parameter cannot be 'var'")
	}
	switch t := cp.Sym.Type; {
	case t.K == types.Invalid && cp.Type != nil && cp.Type.Known != nil:
		// No type written, val x = 1 in a file with syntax errors: as
		// K2, whose error type isn't one an annotation can have.
		c.errorf(cp.Type.P, "INVALID_TYPE_OF_ANNOTATION_MEMBER", "invalid type of annotation member")
	case t.K == types.Invalid:
	case t.N:
		c.errorf(cp.Type.P, "NULLABLE_TYPE_OF_ANNOTATION_MEMBER", "annotation parameters cannot be nullable")
	case !annotationType(t, true):
		c.errorf(cp.Type.P, "INVALID_TYPE_OF_ANNOTATION_MEMBER", "invalid type of annotation member")
	}
	cls.AnnotationParams = append(cls.AnnotationParams, cp.Sym)
}

// annotationCycles reports the parameters of annotation class d whose
// types lead back to it. It runs once all classes' parameters are
// resolved.
func (c *Checker) annotationCycles(d *syntax.ClassDecl) {
	for _, cp := range d.CtorParams {
		if t := cp.Sym.Type; t.K == types.Class && !t.N && annotationCycle(t.C, d.Sym, map[*types.ClassSym]bool{}) {
			c.errorf(cp.P, "CYCLE_IN_ANNOTATION_PARAMETER_ERROR", "type of this annotation parameter refers back to its annotation class")
		}
	}
}

// annotationCycle reports whether annotation class k, the type of an
// annotation parameter, has parameters of annotation classes, not arrays
// of them, that lead to annotation class cls: an annotation with it
// couldn't be written.
func annotationCycle(k, cls *types.ClassSym, seen map[*types.ClassSym]bool) bool {
	if k == cls {
		return true
	}
	if !k.Annotation || seen[k] {
		return false
	}
	seen[k] = true
	for _, p := range k.AnnotationParams {
		if t := p.Type; t.K == types.Class && !t.N && annotationCycle(t.C, cls, seen) {
			return true
		}
	}
	return false
}

// annotationType reports whether an annotation parameter can have type
// t: a primitive or unsigned integer type, String, an enum, KClass, an
// annotation, or an array of one of them (an unsigned array, as UIntArray,
// of unsigned integers).
func annotationType(t types.Type, arrays bool) bool {
	if t.N {
		return false
	}
	switch t.K {
	case types.Bool, types.Int, types.Long, types.Double, types.Char, types.Float, types.Byte, types.Short, types.String:
		return true
	case types.Class:
		cls := t.C
		switch {
		case cls.Array:
			// Array<Int> is not IntArray, which an annotation takes.
			e := types.ArrayElem(t)
			return arrays && annotationType(e, false) && !isUnsigned(e) && !(cls == types.ArrayClass && e.IsPrimitive())
		case types.IsUnsignedArray(cls):
			return arrays
		case isUnsigned(t):
			return true
		case cls.Annotation, cls.Entries != nil, cls.KotlinName == "kotlin/reflect/KClass":
			return true
		}
		cls.Ensure()
		// A Java annotation interface has a retention once loaded.
		return cls.Retention != types.NoRetention || cls.Super != nil && cls.Super.Name == "java/lang/Enum"
	}
	return false
}

// annotationConstruct checks an instantiation of a Kotlin annotation
// class, A(x): its constructor takes the annotation's parameters, and
// codegen writes a class that implements the annotation, as kotlinc
// does. A library's annotation's omitted arguments are the
// AnnotationDefault values of its class file.
func (c *Checker) annotationConstruct(x *syntax.Call, cls *types.ClassSym, p syntax.Pos, want types.Type, sink *system) types.Type {
	if cls.Java != nil {
		c.unsupported(p, "annotation instantiation", "creating instances of the standard library's mapped annotation classes is not supported")
		c.args(x, nil)
		return types.InvalidType
	}
	params := c.annotationParams(cls)
	f := &types.FunSym{Name: "<init>", Owner: cls, Params: params, Ret: cls.This(), Resolved: true}
	return c.annotationResolve(x, cls, f, cls.TypeParams, p, want, sink)
}

// javaAnnotationConstruct checks an instantiation of a Java annotation
// interface, J(x), which kotlinc compiles as a Kotlin annotation's: its
// constructor takes the annotation's methods, the value method first and
// its array as a vararg, as in FIR, and its omitted arguments are their
// AnnotationDefault values. Kotlin 2.5 warns of its positional arguments
// but the value method's (an error from 2.6, KTLC-418).
func (c *Checker) javaAnnotationConstruct(x *syntax.Call, cls *types.ClassSym, p syntax.Pos, want types.Type, sink *system) types.Type {
	f := c.javaAnnotationCtor(cls)
	t := c.annotationResolve(x, cls, f, nil, p, want, sink)
	if x.Sym == f && c.u.ext.kotlin {
		args := make([]javaArg, 0, len(x.Args))
		for i, a := range x.Args {
			args = append(args, javaArg{named: x.Name(i) != "", value: x.Name(i) == "value", p: argStartPos(a)})
		}
		// A positional argument after a named one is the call's error.
		for i := range args {
			if args[i].named {
				args = args[:i]
				break
			}
		}
		c.javaPositional(cls, args, func() bool { return true })
	}
	return t
}

// argStartPos returns where argument a starts: that of String::class
// too, which is the ::'s.
func argStartPos(a syntax.Expr) syntax.Pos {
	if l, ok := a.(*syntax.ClassLit); ok {
		switch {
		case l.X != nil:
			return syntax.StartPos(l.X)
		case l.Ref != nil:
			return l.Ref.P
		}
	}
	return syntax.StartPos(a)
}

// javaAnnotationCtor returns the constructor that instantiates Java
// annotation cls, whose parameters are its methods, with their defaults.
func (c *Checker) javaAnnotationCtor(cls *types.ClassSym) *types.FunSym {
	var params []*types.VarSym
	for _, q := range c.annotationParams(cls) {
		v := *q
		_, v.Default = cls.AnnotationDefaults[q.Name]
		v.Vararg = q.Name == "value" && q.Type.IsArray()
		params = append(params, &v)
	}
	return &types.FunSym{Name: "<init>", Owner: cls, Params: params, Ret: types.ClassType(cls), Resolved: true}
}

// annotationResolve resolves instantiation x of annotation class cls,
// whose constructor is f, and reports the omitted arguments of a class
// path annotation whose defaults kc can't create.
func (c *Checker) annotationResolve(x *syntax.Call, cls *types.ClassSym, f *types.FunSym, tparams []*types.TypeParamSym, p syntax.Pos, want types.Type, sink *system) types.Type {
	params := f.Params
	x.Ctor = cls
	saved := c.ctorArgs
	c.ctorArgs = true
	defer func() { c.ctorArgs = saved }()
	t := c.resolve(x, []callee{{f: f, tparams: tparams}}, want, sink)
	if x.Sym == f && cls.External {
		x.Elements = c.annotationElements(cls, params)
		passed := make([]bool, len(params))
		for i := range x.Args {
			j := i
			if x.ArgMap != nil {
				j = x.ArgMap[i]
			}
			if j >= 0 && j < len(passed) {
				passed[j] = true
			}
		}
		for j, q := range params {
			if !passed[j] && q.Default && !x.Elements.Known(cls.AnnotationDefaults[q.Name], q.Type) {
				if v := cls.AnnotationDefaults[q.Name]; v != nil && v.Tag == 0 {
					c.unsupported(p, "Java source annotation default", "omitting arguments of an annotation of the program's Java sources is not supported: pass %s", q.Name)
				} else {
					c.unsupported(p, "library annotation default", "omitting arguments of a library's annotation class is not supported")
				}
				break
			}
		}
	}
	return t
}

// javaAnnotationDefault checks a Java annotation created in an annotation
// class's parameter default, = Retention(SOURCE), which kotlinc writes as
// an AnnotationDefault: its constructor takes the annotation's methods,
// the value method's array as a vararg, as in FIR.
func (c *Checker) javaAnnotationDefault(x *syntax.Call, cls *types.ClassSym, want types.Type, sink *system) types.Type {
	f := c.javaAnnotationCtor(cls)
	x.Ctor = cls
	x.Elements = c.annotationElements(cls, f.Params)
	return c.resolve(x, []callee{{f: f}}, want, sink)
}

// annotationElements returns the parameters of the Java annotations whose
// instances the default values of external annotation class cls, whose
// parameters are params, hold, and those of the default values of the
// annotations in them, whose classes codegen writes for all their uses.
func (c *Checker) annotationElements(cls *types.ClassSym, params []*types.VarSym) types.Elements {
	if !cls.External {
		return nil
	}
	var out types.Elements
	seen := map[*types.ClassSym]bool{cls: true}
	var value func(v *classfile.ElementValue, t types.Type)
	defaults := func(cls *types.ClassSym, params []*types.VarSym) {
		for _, p := range params {
			if v := cls.AnnotationDefaults[p.Name]; v != nil {
				value(v, p.Type)
			}
		}
	}
	value = func(v *classfile.ElementValue, t types.Type) {
		switch {
		case v.Tag == '[':
			for i := range v.Elems {
				value(&v.Elems[i], types.VarargElem(t))
			}
		case v.Tag == '@' && t.K == types.Class && v.Ann != nil && t.C.Java == nil:
			params := t.C.AnnotationParams
			if !t.C.KotlinAnnotation() {
				params = c.javaAnnotationCtor(t.C).Params
			}
			for _, p := range params {
				for i := range v.Ann.Values {
					if v.Ann.Values[i].Name == p.Name {
						value(&v.Ann.Values[i].Value, p.Type)
					}
				}
			}
			if seen[t.C] {
				return
			}
			seen[t.C] = true
			if !t.C.KotlinAnnotation() {
				if out == nil {
					out = types.Elements{}
				}
				out[t.C] = params
			}
			defaults(t.C, params)
		}
	}
	defaults(cls, params)
	return out
}

// localAnnotationClass reports a local class d that is an annotation
// class, which Kotlin doesn't allow.
func (c *Checker) localAnnotationClass(d *syntax.ClassDecl) {
	if d.Annotation {
		c.errorf(d.P, "LOCAL_ANNOTATION_CLASS_ERROR", "annotation class cannot be local")
	}
}
