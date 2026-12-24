package codegen

import (
	"slices"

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

// With -Xemit-jvm-type-annotations, kotlinc also writes the annotations
// of the types in declarations' signatures as type annotations: of
// fields, of methods' results, parameters (an extension's receiver
// first) and type parameters' bounds, and of classes' supertypes and type
// parameters' bounds, each at its place in the type as the class file's
// generic signature has it: List<@A String> at its type argument, of
// java.util.List<? extends String> in the wildcard's bound too.
// kc writes those of types written in source, not of inferred types.

// signatureTypeAnnotations adds the type annotations of the types in the
// signatures of the file's declarations, with -Xemit-jvm-type-annotations.
func (g *gen) signatureTypeAnnotations() {
	if !g.shared.opts.EmitTypeAnnotations {
		return
	}
	if c := g.shared.classes[g.file.Class()]; c != nil {
		membersTypeAnnotations(c, nil, nil, g.file.Decls)
	}
	var visit func(cd *syntax.ClassDecl)
	visit = func(cd *syntax.ClassDecl) {
		if cd.Sym == nil {
			return
		}
		if c := g.shared.classes[cd.Sym.Name]; c != nil {
			var outer *cf.Class // where a companion's properties' fields are
			if o := cd.Sym.CompanionOf; o != nil {
				outer = g.shared.classes[o.Name]
			}
			classSignatureTypeAnnotations(c, cd)
			membersTypeAnnotations(c, outer, g.shared.classes[cd.Sym.Name+"$DefaultImpls"], cd.Members)
			ctorTypeAnnotations(c, cd)
			for _, cp := range cd.CtorParams {
				if cp.IsProp && cp.PropSym != nil {
					propTypeAnnotations(c, nil, nil, cp.PropSym, cp.Type)
				}
			}
		}
		for _, m := range cd.Members {
			if nd, ok := m.(*syntax.ClassDecl); ok {
				visit(nd)
			}
		}
	}
	for _, d := range g.file.Decls {
		if cd, ok := d.(*syntax.ClassDecl); ok {
			visit(cd)
		}
	}
}

// classSignatureTypeAnnotations adds the type annotations of class cd's
// supertypes and of its type parameters' bounds to c.
func classSignatureTypeAnnotations(c *cf.Class, cd *syntax.ClassDecl) {
	cls := cd.Sym
	if cls.Outer != nil && cls.Inner || cls.Local || cls.Anonymous {
		return // its signature has its outer classes' type parameters
	}
	c.AnnotateTypes(func(sig string, add func(cf.TypeAnnotation, bool)) {
		p := sigParser{s: sig}
		tps := p.typeParams()
		super := p.typ()
		var ifaces []*sigType
		for p.ok() && p.more() {
			ifaces = append(ifaces, p.typ())
		}
		if !p.ok() {
			return
		}
		boundTypeAnnotations(add, cf.TargetClassTypeParamBound, cd.TypeParams, tps)
		i := 0
		for _, st := range cd.Supers {
			if st.Type == nil || st.T.K != types.Class || st.T.C == nil {
				continue
			}
			ta := cf.TypeAnnotation{Target: cf.TargetSupertype, Index: 65535}
			node := super
			if st.T.C.Interface {
				if i >= len(ifaces) {
					return
				}
				ta.Index, node = i, ifaces[i]
				i++
			}
			if "L"+node.class+";" != desc(types.Erase(st.T)) {
				continue
			}
			walkTypeAnnotations(add, ta, st.Type, node)
		}
	})
}

// boundTypeAnnotations adds the type annotations of the bounds of type
// parameters decls, as targets of their signature's type parameters tps.
func boundTypeAnnotations(add func(cf.TypeAnnotation, bool), target byte, decls []*syntax.TypeParam, tps []sigTypeParam) {
	if len(decls) != len(tps) {
		return
	}
	for i, tp := range decls {
		if tp.Sym == nil || len(tp.Bounds) != len(tp.Sym.Bounds) {
			continue
		}
		iface := 1
		for j, ref := range tp.Bounds {
			b := tp.Sym.Bounds[j]
			slot := 0
			if b.K == types.Class && b.C != nil && b.C.Interface {
				slot, iface = iface, iface+1
			}
			if slot >= len(tps[i].bounds) || tps[i].bounds[slot] == nil {
				continue
			}
			walkTypeAnnotations(add, cf.TypeAnnotation{Target: target, Index: i, Bound: slot}, ref, tps[i].bounds[slot])
		}
	}
}

// membersTypeAnnotations adds the type annotations of the signatures of
// functions and properties decls, declared in c, to their methods and
// fields there, and in outer, a companion's class, and impls, an
// interface's DefaultImpls.
func membersTypeAnnotations(c, outer, impls *cf.Class, decls []syntax.Decl) {
	for _, d := range decls {
		switch d := d.(type) {
		case *syntax.FunDecl:
			f := d.Sym
			if f == nil || f.Suspend || f.Composable {
				continue
			}
			if m, ok := c.FindMethod(f.JVM(), funDesc(f)); ok {
				m.AnnotateTypes(func(sig string, add func(cf.TypeAnnotation, bool)) {
					funTypeAnnotations(add, d, sig, 0)
				})
			}
			if impls != nil && (d.Body != nil || d.ExprBody != nil) {
				// Its body's copy in DefaultImpls.
				if m, ok := impls.FindMethod(f.JVM(), "(L"+c.Name+";"+funDesc(f)[1:]); ok {
					m.AnnotateTypes(func(sig string, add func(cf.TypeAnnotation, bool)) {
						funTypeAnnotations(add, d, sig, 1)
					})
				}
			}
		case *syntax.PropDecl:
			if d.Sym != nil && d.DelegateOf == nil && d.Recv == nil && len(d.Sym.Contexts) == 0 && d.Type != nil {
				propTypeAnnotations(c, outer, impls, d.Sym, d.Type)
			}
		}
	}
}

// ctorTypeAnnotations adds the type annotations of the signature of the
// primary constructor of class cd, c, and of a data class's copy and
// componentN, which have its parameters' types.
func ctorTypeAnnotations(c *cf.Class, cd *syntax.ClassDecl) {
	cls := cd.Sym
	// An inner class's constructor's generic signature leaves out the
	// outer instance it takes first; one without isn't annotated.
	if cls.Ctor == nil || !cd.HasPrimary || cls.Local || cls.Anonymous || cls.Entries != nil || cls.Value || cd.EnumEntry ||
		len(cls.Ctor.Params) != len(cd.CtorParams) {
		return
	}
	ctorParams := func(sig string, add func(cf.TypeAnnotation, bool)) {
		p := sigParser{s: sig}
		p.typeParams()
		params, _ := p.method()
		if !p.ok() || len(params) != len(cd.CtorParams) {
			return
		}
		for i, cp := range cd.CtorParams {
			paramTypeAnnotations(add, cf.TypeAnnotation{Target: cf.TargetParam, Index: i}, cp.Type, params[i], cp.Param.Vararg)
		}
	}
	if m, ok := c.FindMethod("<init>", ctorDesc(cd)); ok {
		m.AnnotateTypes(ctorParams)
	}
	if !cd.Data {
		return
	}
	if m, ok := c.FindMethod("copy", methodDesc(cls.Ctor.Params, cls.This())); ok {
		m.AnnotateTypes(ctorParams)
	}
	for i, cp := range cd.CtorParams {
		if p := cp.PropSym; p != nil {
			if m, ok := c.FindMethod(componentName(i), "()"+desc(types.GetterType(p))); ok {
				m.AnnotateTypes(returnTypeAnnotations(cp.Type))
			}
		}
	}
}

// returnTypeAnnotations returns the TypeAnnotator of a method without
// parameters that returns a value of type ref.
func returnTypeAnnotations(ref *syntax.TypeRef) cf.TypeAnnotator {
	return func(sig string, add func(cf.TypeAnnotation, bool)) {
		sp := sigParser{s: sig}
		sp.typeParams()
		if params, ret := sp.method(); sp.ok() && len(params) == 0 {
			walkTypeAnnotations(add, cf.TypeAnnotation{Target: cf.TargetReturn}, ref, ret)
		}
	}
}

// funTypeAnnotations adds the type annotations of the signature sig of
// function fd's method, which takes from parameters before fd's: a
// DefaultImpls method takes the interface's instance first.
func funTypeAnnotations(add func(cf.TypeAnnotation, bool), fd *syntax.FunDecl, sig string, from int) {
	p := sigParser{s: sig}
	tps := p.typeParams()
	params, ret := p.method()
	if !p.ok() || len(params) < from {
		return
	}
	params = params[from:]
	boundTypeAnnotations(add, cf.TargetTypeParamBound, fd.TypeParams, tps)
	if fd.Ret != nil {
		walkTypeAnnotations(add, cf.TypeAnnotation{Target: cf.TargetReturn}, fd.Ret, ret)
	}
	var refs []*syntax.TypeRef
	var vararg []bool
	for _, q := range fd.Sym.Contexts {
		var ref *syntax.TypeRef
		if pd, ok := q.Decl.(*syntax.Param); ok {
			ref = pd.Type
		}
		refs, vararg = append(refs, ref), append(vararg, false)
	}
	if fd.Sym.Ext {
		refs, vararg = append(refs, fd.Recv), append(vararg, false)
	}
	for _, q := range fd.Params {
		refs, vararg = append(refs, q.Type), append(vararg, q.Vararg)
	}
	if len(refs) != len(params) {
		return // with parameters of its own: a Composer, a DefaultImpls' $this
	}
	for i, ref := range refs {
		paramTypeAnnotations(add, cf.TypeAnnotation{Target: cf.TargetParam, Index: from + i}, ref, params[i], vararg[i])
	}
}

// paramTypeAnnotations adds the type annotations of a parameter's type
// ref, written for node: those of a vararg parameter's element type
// annotate its array too, as kotlinc writes them.
func paramTypeAnnotations(add func(cf.TypeAnnotation, bool), ta cf.TypeAnnotation, ref *syntax.TypeRef, node *sigType, vararg bool) {
	if vararg {
		if node.array == nil {
			return
		}
		walkTypeAnnotations(add, ta, ref, &sigType{}) // the array: none of ref's arguments
		ta.Path, node = []cf.PathStep{{Kind: cf.PathArray}}, node.array
	}
	walkTypeAnnotations(add, ta, ref, node)
}

// propTypeAnnotations adds the type annotations of the type ref of
// property p, declared in c, to its field and accessors there, its field
// in outer if c has none, and its getter's body in impls.
func propTypeAnnotations(c, outer, impls *cf.Class, p *types.VarSym, ref *syntax.TypeRef) {
	fd := desc(types.FieldType(p))
	f, ok := c.FindField(p.Name, fd)
	if !ok && outer != nil {
		f, ok = outer.FindField(p.Name, fd)
	}
	if ok {
		f.AnnotateTypes(func(sig string, add func(cf.TypeAnnotation, bool)) {
			sp := sigParser{s: sig}
			if t := sp.typ(); sp.ok() && !sp.more() {
				walkTypeAnnotations(add, cf.TypeAnnotation{Target: cf.TargetField}, ref, t)
			}
		})
	}
	if m, ok := c.FindMethod(types.GetterJVM(p), "()"+desc(types.GetterType(p))); ok {
		m.AnnotateTypes(returnTypeAnnotations(ref))
	}
	if impls != nil {
		if m, ok := impls.FindMethod(types.GetterJVM(p), "(L"+c.Name+";)"+desc(types.GetterType(p))); ok {
			m.AnnotateTypes(func(sig string, add func(cf.TypeAnnotation, bool)) {
				sp := sigParser{s: sig}
				sp.typeParams()
				if params, ret := sp.method(); sp.ok() && len(params) == 1 {
					walkTypeAnnotations(add, cf.TypeAnnotation{Target: cf.TargetReturn}, ref, ret)
				}
			})
		}
	}
	if !p.Mutable {
		return
	}
	if m, ok := c.FindMethod(types.SetterJVM(p), "("+fd+")V"); ok {
		m.AnnotateTypes(func(sig string, add func(cf.TypeAnnotation, bool)) {
			sp := sigParser{s: sig}
			sp.typeParams()
			if params, _ := sp.method(); sp.ok() && len(params) == 1 {
				walkTypeAnnotations(add, cf.TypeAnnotation{Target: cf.TargetParam}, ref, params[0])
			}
		})
	}
}

// walkTypeAnnotations adds the annotations of type ref, and of the types
// in it, as type annotations like ta at their places in the type of a
// signature that ref is written for, node.
func walkTypeAnnotations(add func(cf.TypeAnnotation, bool), ta cf.TypeAnnotation, ref *syntax.TypeRef, node *sigType) {
	if ref == nil || node == nil {
		return
	}
	for i := range ref.Annotations {
		a := &ref.Annotations[i]
		if !keptTypeAnnotation(a) {
			continue
		}
		switch a.Class.Name {
		case "androidx/compose/runtime/Composable":
			continue // which Compose's plugin keeps in the type
		}
		at := ta
		at.Path = slices.Clip(ta.Path)
		at.Annotation = annotationOf(a)
		add(at, a.Class.Retention == types.RetentionRuntime)
	}
	if ref.Alias != nil || ref.Outer != nil || ref.And != nil || ref.Union != nil {
		return // whose structure isn't the signature's
	}
	step := func(t *syntax.TypeRef, n *sigType, s ...cf.PathStep) {
		next := ta
		next.Path = append(slices.Clip(ta.Path), s...)
		walkTypeAnnotations(add, next, t, n)
	}
	if ref.Ret != nil && ref.Name == "" {
		// A function type: FunctionN of its context parameters, receiver
		// and parameters, and its result. It is an extension's if it has
		// a receiver, which kotlinc writes as a type annotation too.
		if ref.Suspend || node.outer {
			return
		}
		if ref.Recv != nil {
			add(cf.TypeAnnotation{Target: ta.Target, Index: ta.Index, Bound: ta.Bound, Path: slices.Clip(ta.Path),
				Annotation: cf.Annotation{Type: "Lkotlin/ExtensionFunctionType;"}}, true)
		}
		args := append(slices.Clip(ref.Contexts), ref.Params...)
		if ref.Recv != nil {
			args = append(append(slices.Clip(ref.Contexts), ref.Recv), ref.Params...)
		}
		args = append(args, ref.Ret)
		if len(args) != len(node.args) {
			return
		}
		first := len(ref.Contexts) // the first of Params
		if ref.Recv != nil {
			first++
		}
		for i, t := range args {
			n := node.args[i]
			if n.wild == '*' {
				continue
			}
			s := []cf.PathStep{{Kind: cf.PathTypeArg, Arg: byte(i)}}
			if n.wild != 0 {
				s = append(s, cf.PathStep{Kind: cf.PathWildcard})
			}
			if j := i - first; j >= 0 && j < len(ref.Names) && ref.Names[j] != "" && t != nil {
				// A named parameter's name, which kotlinc writes first.
				add(cf.TypeAnnotation{Target: ta.Target, Index: ta.Index, Bound: ta.Bound, Path: append(slices.Clip(ta.Path), s...),
					Annotation: cf.Annotation{Type: "Lkotlin/ParameterName;", Values: []cf.ElementPair{{Name: "name", Value: cf.ElementValue{Tag: 's', Const: ref.Names[j]}}}}}, true)
			}
			step(t, n.t, s...)
		}
		return
	}
	if node.array != nil {
		// Array<T>: the array's element.
		if len(ref.Args) == 1 && ref.Args[0].Type != nil {
			step(ref.Args[0].Type, node.array, cf.PathStep{Kind: cf.PathArray})
		}
		return
	}
	if node.outer || len(ref.Args) != len(node.args) {
		return
	}
	for i, a := range ref.Args {
		n := node.args[i]
		if a.Type == nil || n.wild == '*' {
			continue
		}
		s := []cf.PathStep{{Kind: cf.PathTypeArg, Arg: byte(i)}}
		if n.wild != 0 {
			s = append(s, cf.PathStep{Kind: cf.PathWildcard})
		}
		step(a.Type, n.t, s...)
	}
}

// sigType is a type of a generic signature or descriptor: a class type
// with its type arguments, an array of its element type, a type variable
// or a primitive type.
type sigType struct {
	class string // a class type's class's internal name
	args  []sigArg
	array *sigType // an array's element type
	// outer is set on a type of an inner class written with its outer
	// class's type arguments, Outer<A>.Inner<B>.
	outer bool
}

// sigArg is a type argument: its wildcard, '*', '+', '-' or 0, and type.
type sigArg struct {
	wild byte
	t    *sigType
}

// sigTypeParam is a formal type parameter of a signature, with its bounds:
// the class bound first, nil if it has none, then its interface bounds.
type sigTypeParam struct {
	bounds []*sigType
}

// sigParser parses generic signatures and descriptors (JVMS 4.7.9.1).
type sigParser struct {
	s   string
	i   int
	bad bool
}

func (p *sigParser) ok() bool   { return !p.bad }
func (p *sigParser) more() bool { return p.i < len(p.s) && p.s[p.i] != '^' }

func (p *sigParser) peek() byte {
	if p.i < len(p.s) {
		return p.s[p.i]
	}
	p.bad = true
	return 0
}

func (p *sigParser) next() byte {
	c := p.peek()
	if !p.bad {
		p.i++
	}
	return c
}

// typeParams parses a signature's formal type parameters, if it has any.
func (p *sigParser) typeParams() []sigTypeParam {
	if p.i >= len(p.s) || p.s[p.i] != '<' {
		return nil
	}
	p.i++
	var out []sigTypeParam
	for !p.bad && p.peek() != '>' {
		for !p.bad && p.peek() != ':' {
			p.i++ // the name
		}
		var tp sigTypeParam
		p.i++
		if c := p.peek(); c != ':' && c != '>' && !p.bad {
			tp.bounds = append(tp.bounds, p.typ())
		} else {
			tp.bounds = append(tp.bounds, nil)
		}
		for !p.bad && p.peek() == ':' {
			p.i++
			tp.bounds = append(tp.bounds, p.typ())
		}
		out = append(out, tp)
	}
	p.next()
	return out
}

// method parses a method's parameters and result.
func (p *sigParser) method() (params []*sigType, ret *sigType) {
	if p.next() != '(' {
		p.bad = true
		return nil, nil
	}
	for !p.bad && p.peek() != ')' {
		params = append(params, p.typ())
	}
	p.next()
	return params, p.typ()
}

// typ parses a type.
func (p *sigParser) typ() *sigType {
	switch c := p.next(); c {
	case '[':
		return &sigType{array: p.typ()}
	case 'T':
		for !p.bad && p.next() != ';' {
		}
		return &sigType{}
	case 'L':
		t := &sigType{}
		start := p.i
		for !p.bad {
			switch p.peek() {
			case '<':
				t.class = p.s[start:p.i]
				p.i++
				t.args = nil
				for !p.bad && p.peek() != '>' {
					switch w := p.peek(); w {
					case '*':
						p.i++
						t.args = append(t.args, sigArg{wild: '*'})
					case '+', '-':
						p.i++
						t.args = append(t.args, sigArg{wild: w, t: p.typ()})
					default:
						t.args = append(t.args, sigArg{t: p.typ()})
					}
				}
				p.i++
			case '.':
				t.outer = true
				p.i++
			case ';':
				if t.class == "" {
					t.class = p.s[start:p.i]
				}
				p.i++
				return t
			default:
				p.i++
			}
		}
		return t
	case 'B', 'C', 'D', 'F', 'I', 'J', 'S', 'Z', 'V':
		return &sigType{}
	}
	p.bad = true
	return &sigType{}
}
