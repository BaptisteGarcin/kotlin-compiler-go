package lower

import (
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
	"github.com/barteo/kotlin-compiler-go/psi"
)

// typeRef lowers a TYPE_REFERENCE, or any node holding a type with its
// modifiers, parentheses and '?': NULLABLE_TYPE, FUNCTION_TYPE_RECEIVER.
func (l *lowerer) typeRef(n psi.NodeRef) *syntax.TypeRef {
	t, as := l.typeWith(n, false)
	if len(as) > 0 {
		l.failAt(as[0].P, "this annotation is not applicable to target 'type usage' and use-site target '@receiver'")
	}
	return t
}

// recvType lowers the receiver type of an extension, and returns the
// annotations before it with the use-site target receiver, which are the
// receiver parameter's.
func (l *lowerer) recvType(n psi.NodeRef) (*syntax.TypeRef, []syntax.Annotation) {
	return l.typeWith(n, true)
}

func (l *lowerer) typeWith(n psi.NodeRef, recv bool) (*syntax.TypeRef, []syntax.Annotation) {
	var (
		elem      psi.NodeRef
		quest     psi.NodeRef
		mods      []psi.NodeRef
		recvAs    []syntax.Annotation
		leading   = true // still before the type's other annotations
		suspendAt psi.NodeRef
	)
	for _, c := range kids(n) {
		switch c.NumericKind() {
		case psi.KindMODIFIER_LIST:
			mods = append(mods, c)
		case psi.KindUSER_TYPE, psi.KindFUNCTION_TYPE, psi.KindNULLABLE_TYPE, psi.KindDYNAMIC_TYPE,
			psi.KindINTERSECTION_TYPE, psi.KindUNION_TYPE, psi.KindTYPE_REFERENCE:
			elem = c
		case psi.KindQUEST:
			quest = c
		case psi.KindLPAR, psi.KindRPAR:
		case psi.KindERROR_ELEMENT:
			if !l.recovering || !missingType(c) {
				l.unexpected(c)
			}
		default:
			l.unexpected(c)
		}
	}
	unsafe, composable, noInfer, exact := false, false, false, false
	var wild syntax.Wildcards
	var as []syntax.Annotation
	for _, m := range mods {
		for _, c := range kids(m) {
			switch c.NumericKind() {
			case psi.KindANNOTATION_ENTRY:
				a := l.annotation(c)
				if a.Target == "receiver" {
					if !recv || !leading {
						l.failAt(a.P, "this annotation is not applicable to target 'type usage' and use-site target '@receiver'")
					}
					recvAs = append(recvAs, a)
					continue
				}
				leading = false
				as = append(as, a)
				unsafe = unsafe || a.Is("UnsafeVariance")
				noInfer = noInfer || a.Name == "NoInfer" || a.Is("internal.NoInfer")
				exact = exact || a.Is("internal.Exact")
				composable = composable || syntax.IsComposable(a)
				if w := syntax.WildcardsOf([]syntax.Annotation{a}); w != syntax.DefaultWildcards {
					wild = w
				}
			case psi.KindANNOTATION:
				leading = false
				as = append(as, l.bracketAnnotations(c)...)
			case psi.KindSUSPEND_KEYWORD:
				suspendAt = c
			default:
				l.unexpected(c)
			}
		}
	}
	if !elem.Valid() && l.recovering && has(n, psi.KindERROR_ELEMENT) && len(kids(n)) == 1 &&
		(n.Parent().NumericKind() == psi.KindCONTEXT_RECEIVER || n.Parent().NumericKind() == psi.KindVALUE_PARAMETER) {
		// An empty type of a function type's parameter or a context
		// receiver, (, ) -> Unit: an error type to FIR, which takes any
		// value. Any?, since kc's checker drops a whole function type
		// with an invalid part, and the errors of its calls with it.
		any := types.AnyType.Nullable()
		return &syntax.TypeRef{P: l.pos(child(n, psi.KindERROR_ELEMENT)), Known: &any}, recvAs
	}
	if !elem.Valid() && l.recovering && has(n, psi.KindERROR_ELEMENT) {
		// An annotated type with nothing after it, List<@A(x)>: an
		// error type, whose annotations kotlinc resolves.
		return &syntax.TypeRef{P: l.pos(child(n, psi.KindERROR_ELEMENT)), Known: &types.InvalidType, Annotations: as}, recvAs
	}
	if !elem.Valid() {
		l.fail(n, "expected a type")
	}
	t := l.typeElem(elem, recv)
	if quest.Valid() {
		// T?? is a nullable type of a nullable type, outside
		// parentheses: kotlinc warns of the second ?.
		switch first := kids(n)[0]; {
		case t.Quest == syntax.Pos{}:
			t.Quest = l.pos(quest)
		case first == elem && elem.NumericKind() == psi.KindNULLABLE_TYPE && t.Redundant == syntax.Pos{}:
			t.Redundant = l.pos(quest)
		}
		t.Nullable = true
	}
	if suspendAt.Valid() {
		if t.Ret == nil {
			l.fail(suspendAt, "expected a function type after 'suspend'")
		}
		if elem.NumericKind() != psi.KindFUNCTION_TYPE {
			l.errorLater(l.pos(suspendAt), "modifier 'suspend' is not applicable to 'nullable type'")
		}
		t.P, t.Suspend = l.pos(suspendAt), true
	}
	if as != nil {
		t.Annotations = append(as, t.Annotations...)
	}
	t.UnsafeVariance = t.UnsafeVariance || unsafe
	t.NoInfer = t.NoInfer || noInfer
	t.Exact = t.Exact || exact
	t.Composable = t.Composable || composable
	if wild != syntax.DefaultWildcards {
		t.Wildcards = wild
	}
	return t, recvAs
}

// typeElem lowers a type element: a user type, a function type, a
// nullable or intersection type, or a type reference in parentheses.
func (l *lowerer) typeElem(n psi.NodeRef, recv bool) *syntax.TypeRef {
	switch n.NumericKind() {
	case psi.KindTYPE_REFERENCE, psi.KindNULLABLE_TYPE:
		t, _ := l.typeWith(n, false)
		return t
	case psi.KindUSER_TYPE:
		return l.userType(n)
	case psi.KindDYNAMIC_TYPE:
		return record(l, &syntax.TypeRef{P: l.pos(n), Name: "dynamic"}, n)
	case psi.KindINTERSECTION_TYPE:
		ks := kids(n)
		var left, right psi.NodeRef
		for _, c := range ks {
			if c.NumericKind() == psi.KindTYPE_REFERENCE {
				if !left.Valid() {
					left = c
				} else {
					right = c
				}
			}
		}
		t := l.typeRef(left)
		if t.And != nil {
			// (T & Any) & Any: the left part is itself an intersection.
			t = &syntax.TypeRef{P: l.pos(left), Left: t}
		}
		t.And = l.typeRef(right)
		return t
	case psi.KindUNION_TYPE:
		// A | E1 | E2: the union of a value's type and errors.
		u := &syntax.TypeRef{}
		for _, c := range kids(n) {
			if c.NumericKind() == psi.KindTYPE_REFERENCE {
				u.Union = append(u.Union, l.typeRef(c))
			}
		}
		u.P = u.Union[0].P
		return u
	case psi.KindFUNCTION_TYPE:
		ft := &syntax.TypeRef{P: l.pos(n)}
		record(l, ft, n)
		var recvNode psi.NodeRef
		for _, c := range kids(n) {
			switch c.NumericKind() {
			case psi.KindCONTEXT_PARAMETER_LIST:
				// A context function type: context(A, B) R.(C) -> T.
				ft.Contexts = []*syntax.TypeRef{}
				for _, k := range kids(c) {
					switch k.NumericKind() {
					case psi.KindCONTEXT_RECEIVER:
						ft.Contexts = append(ft.Contexts, l.typeRef(child(k, psi.KindTYPE_REFERENCE)))
					case psi.KindVALUE_PARAMETER:
						tr := child(k, psi.KindTYPE_REFERENCE)
						if !tr.Valid() {
							l.fail(k, "expected a context parameter type")
						}
						l.errorLater(l.pos(k), syntax.NamedContextInTypeMsg)
						ft.Contexts = append(ft.Contexts, l.typeRef(tr))
					}
				}
				if len(ft.Contexts) == 0 {
					l.fail(child(c, psi.KindRPAR), "expected a context parameter type")
				}
			case psi.KindFUNCTION_TYPE_RECEIVER:
				recvNode = c
			case psi.KindVALUE_PARAMETER_LIST:
				ft.Params = []*syntax.TypeRef{}
				for _, p := range kids(c) {
					if p.NumericKind() == psi.KindVALUE_PARAMETER {
						l.functionTypeParamExtras(p)
						name := ""
						if id := child(p, psi.KindIDENTIFIER); id.Valid() {
							ft.Named = append(ft.Named, l.pos(id))
							name = ident(id)
						}
						ft.Names = append(ft.Names, name)
						ft.Params = append(ft.Params, l.typeRef(child(p, psi.KindTYPE_REFERENCE)))
					}
				}
				if len(ft.Params) == 0 {
					ft.Params, ft.Names = nil, nil
				}
			case psi.KindTYPE_REFERENCE:
				ft.Ret = l.typeRef(c)
			}
		}
		if recvNode.Valid() {
			ft.Recv = l.typeRef(child(recvNode, psi.KindTYPE_REFERENCE))
		}
		if ft.Ret == nil {
			l.fail(n, "expected '->'")
		}
		return ft
	}
	l.unexpected(n)
	return nil
}

// functionTypeParamExtras reports what a function type's parameter p
// can't have, which kotlinc's grammar accepts: modifiers, annotations,
// val or var, and a default value, as (vararg x: Int = 0) -> Unit. kc's
// parser rejects them; the type is lowered without them.
func (l *lowerer) functionTypeParamExtras(p psi.NodeRef) {
	// Walked without kids, which allocates, for every parameter of every
	// function type.
	for c := p.FirstChild(); c.Valid(); c = c.NextSibling() {
		switch c.NumericKind() {
		case psi.KindMODIFIER_LIST:
			for _, m := range kids(c) {
				l.errorLater(l.pos(m), "unsupported [modifier on parameter in function type]")
			}
		case psi.KindVAL_KEYWORD, psi.KindVAR_KEYWORD:
			l.errorLater(l.pos(c), "unsupported ['%s' on parameter in function type]", c.Text())
		case psi.KindEQ:
			if x := next(c); x.Valid() {
				l.errorLater(l.pos(x), "unsupported [default value of parameter in function type]")
			}
		}
	}
}

// userType lowers a USER_TYPE: a.b.C<T>, or Outer<A>.Inner<B>, whose
// outer type is that of the generic class it is in.
func (l *lowerer) userType(n psi.NodeRef) *syntax.TypeRef {
	type seg struct {
		name string
		pos  syntax.Pos
		args psi.NodeRef
	}
	var segs []seg
	var flatten func(u psi.NodeRef)
	flatten = func(u psi.NodeRef) {
		var s seg
		for _, c := range kids(u) {
			switch c.NumericKind() {
			case psi.KindUSER_TYPE:
				flatten(c)
			case psi.KindREFERENCE_EXPRESSION:
				if t := first(c); t.Text() != "_" || !placeholderType(n) {
					l.underscoreRef(t)
				}
				s.name, s.pos = ident(first(c)), l.pos(first(c))
			case psi.KindTYPE_ARGUMENT_LIST:
				s.args = c
			case psi.KindDOT:
			case psi.KindERROR_ELEMENT:
				if !l.recovering || !missingType(c) {
					l.unexpected(c)
				}
				return // A. is its qualifier A, as for FIR
			default:
				l.unexpected(c)
			}
		}
		segs = append(segs, s)
	}
	flatten(n)
	ref := &syntax.TypeRef{P: l.pos(n), Name: segs[0].name, Parts: []syntax.Pos{segs[0].pos}, Placeholder: placeholderType(n)}
	i := 0
	for segs[i].args == (psi.NodeRef{}) && i+1 < len(segs) {
		i++
		ref.Name += "." + segs[i].name
		ref.Parts = append(ref.Parts, segs[i].pos)
	}
	if segs[i].args.Valid() {
		ref.ArgsP = l.pos(segs[i].args)
		ref.Args = l.typeArgs(segs[i].args)
	}
	for ref.Args != nil && i+1 < len(segs) {
		outer := ref
		i++
		ref = &syntax.TypeRef{P: outer.P, Name: outer.Name + "." + segs[i].name, Outer: outer, Parts: []syntax.Pos{segs[i].pos}}
		for !segs[i].args.Valid() && i+1 < len(segs) {
			i++
			ref.Name += "." + segs[i].name
			ref.Parts = append(ref.Parts, segs[i].pos)
		}
		if segs[i].args.Valid() {
			ref.ArgsP = l.pos(segs[i].args)
			ref.Args = l.typeArgs(segs[i].args)
		}
	}
	return record(l, ref, n)
}

// placeholderType reports whether the USER_TYPE n is _ without
// back-ticks or a qualifier, as _ or _<T> (see TypeRef.Placeholder).
func placeholderType(n psi.NodeRef) bool {
	ks := kids(n)
	return len(ks) >= 1 && ks[0].NumericKind() == psi.KindREFERENCE_EXPRESSION && first(ks[0]).Text() == "_" &&
		(len(ks) == 1 || len(ks) == 2 && ks[1].NumericKind() == psi.KindTYPE_ARGUMENT_LIST)
}

// typeArgs lowers a TYPE_ARGUMENT_LIST: <A, out B, in C, *>.
func (l *lowerer) typeArgs(n psi.NodeRef) []*syntax.TypeArg {
	args := []*syntax.TypeArg{}
	for _, c := range kids(n) {
		if c.NumericKind() != psi.KindTYPE_PROJECTION {
			continue
		}
		a := record(l, &syntax.TypeArg{P: l.pos(c)}, c)
		if has(c, psi.KindMUL) {
			a.Variance = types.Star
			// List<out *>: as kotlinc, the star, with its modifiers
			// reported.
			for _, k := range kids(child(c, psi.KindMODIFIER_LIST)) {
				if k.IsLeaf() {
					l.errorLater(l.pos(k), "modifier '%s' is not applicable to 'star projection'", k.Text())
				}
			}
		} else {
			if m := child(c, psi.KindMODIFIER_LIST); m.Valid() {
				var vp syntax.Pos
				for _, k := range kids(m) {
					switch k.NumericKind() {
					case psi.KindIN_KEYWORD:
						syntax.VarianceMod(&a.Variance, &vp, types.In, l.pos(k), l)
					case psi.KindOUT_KEYWORD:
						syntax.VarianceMod(&a.Variance, &vp, types.Out, l.pos(k), l)
					}
				}
			}
			tr := child(c, psi.KindTYPE_REFERENCE)
			a.Type = l.typeRef(tr)
			if a.Variance == types.Inv && syntax.UnderscoreType(a.Type, strings.HasSuffix(tr.Text(), "_") && !strings.HasSuffix(tr.Text(), "`_")) {
				a.Underscore = true
			}
			if m := child(c, psi.KindMODIFIER_LIST); m.Valid() {
				l.projectionAnnotations(m, a.Type)
			}
		}
		args = append(args, a)
	}
	return args
}

// projectionAnnotations applies the annotations in a type projection's
// modifiers to its type, as those before the type.
func (l *lowerer) projectionAnnotations(m psi.NodeRef, t *syntax.TypeRef) {
	for _, c := range kids(m) {
		if c.NumericKind() != psi.KindANNOTATION_ENTRY {
			continue
		}
		a := l.annotation(c)
		t.UnsafeVariance = t.UnsafeVariance || a.Is("UnsafeVariance")
		t.NoInfer = t.NoInfer || a.Name == "NoInfer" || a.Is("internal.NoInfer")
		t.Exact = t.Exact || a.Is("internal.Exact")
		t.Composable = t.Composable || syntax.IsComposable(a)
		if w := syntax.WildcardsOf([]syntax.Annotation{a}); w != syntax.DefaultWildcards {
			t.Wildcards = w
		}
	}
}

// typeParams lowers a TYPE_PARAMETER_LIST: <T, out U : Bound>.
func (l *lowerer) typeParams(n psi.NodeRef) []*syntax.TypeParam {
	if !n.Valid() {
		return nil
	}
	var ps []*syntax.TypeParam
	for _, c := range kids(n) {
		if c.NumericKind() != psi.KindTYPE_PARAMETER {
			continue
		}
		name := child(c, psi.KindIDENTIFIER)
		if !name.Valid() {
			// <break>, a keyword for its name, which the recovering
			// lowering keeps as FIR does, with a name no code can use.
			tp := record(l, &syntax.TypeParam{P: l.pos(c), Name: "<no name provided>"}, c)
			ps = append(ps, tp)
			continue
		}
		tp := record(l, &syntax.TypeParam{P: l.pos(name), Name: ident(name)}, c)
		if s := name.Text(); s != "" && strings.Trim(s, "_") == "" {
			l.errorLater(l.pos(name), "names _, __, ___, ... are reserved in Kotlin")
		}
		if m := child(c, psi.KindMODIFIER_LIST); m.Valid() {
			var vp syntax.Pos
			for _, k := range kids(m) {
				switch k.NumericKind() {
				case psi.KindREIFIED_KEYWORD:
					tp.Reified = true
				case psi.KindIN_KEYWORD:
					syntax.VarianceMod(&tp.Variance, &vp, types.In, l.pos(k), l)
				case psi.KindOUT_KEYWORD:
					syntax.VarianceMod(&tp.Variance, &vp, types.Out, l.pos(k), l)
				case psi.KindANNOTATION_ENTRY:
					a := l.annotation(k) // kc writes no type annotations
					tp.Annotations = append(tp.Annotations, a)
					tp.OnlyInput = tp.OnlyInput || a.Is("internal.OnlyInputTypes") // for the inference
				case psi.KindANNOTATION:
					tp.Annotations = append(tp.Annotations, l.bracketAnnotations(k)...)
				case psi.KindCONTEXT_PARAMETER_LIST:
					l.fail(child(k, psi.KindLPAR), "expected '>', found '('")
				}
			}
		}
		if b := child(c, psi.KindTYPE_REFERENCE); b.Valid() {
			tp.Bounds = []*syntax.TypeRef{l.typeRef(b)}
			tp.DeclBound = true
		}
		ps = append(ps, tp)
	}
	return ps
}

// whereClause adds the bounds of a TYPE_CONSTRAINT_LIST to tps.
func (l *lowerer) whereClause(n psi.NodeRef, tps []*syntax.TypeParam) {
	if !n.Valid() {
		return
	}
	for _, c := range kids(n) {
		if c.NumericKind() != psi.KindTYPE_CONSTRAINT {
			continue
		}
		for _, k := range kids(c) {
			if k.NumericKind() == psi.KindANNOTATION_ENTRY {
				l.annotation(k)
				l.errorLater(l.pos(k), "type parameter annotations are not allowed inside where clauses")
			}
		}
		ref := child(c, psi.KindREFERENCE_EXPRESSION)
		name := ident(first(ref))
		var tp *syntax.TypeParam
		for _, q := range tps {
			if q.Name == name {
				tp = q
			}
		}
		if tp == nil {
			// As kotlinc, the declaration is kept, without the bound.
			l.errorLater(l.pos(ref), "'%s' does not refer to a type parameter of this declaration", name)
			continue
		}
		tp.Bounds = append(tp.Bounds, l.typeRef(child(c, psi.KindTYPE_REFERENCE)))
		tp.WhereBound = true
	}
}

// ---- annotations and modifiers ----

// annotation lowers an ANNOTATION_ENTRY.
func (l *lowerer) annotation(n psi.NodeRef) syntax.Annotation {
	a := syntax.Annotation{P: l.pos(n)}
	l.annots[a.P] = n.ID()
	if t := child(n, psi.KindANNOTATION_TARGET); t.Valid() {
		a.Target = t.Text()
	}
	callee := child(n, psi.KindCONSTRUCTOR_CALLEE)
	u := child(child(callee, psi.KindTYPE_REFERENCE), psi.KindUSER_TYPE)
	a.Placeholder = placeholderType(u)
	segs := l.segments(u)
	for i, s := range segs {
		if a.Name != "" {
			a.Name += "."
		}
		a.Name += ident(first(s))
		if ta := child(s.Parent(), psi.KindTYPE_ARGUMENT_LIST); ta.Valid() {
			a.TypeArgs = l.typeArgs(ta)
			if i < len(segs)-1 {
				a.SegmentArgs = append(a.SegmentArgs, syntax.SegmentArg{Name: a.Name, P: l.pos(ta), Args: a.TypeArgs})
			}
		}
	}
	if args := child(n, psi.KindVALUE_ARGUMENT_LIST); args.Valid() {
		a.Args = l.annotationArgs(args)
	}
	inv, sh, dsl := syntax.Suppressions(&a)
	l.suppressInvisible = l.suppressInvisible || inv
	l.suppressShadowed = l.suppressShadowed || sh
	l.suppressDSL = l.suppressDSL || dsl
	l.introducedAt = l.introducedAt || a.Is("IntroducedAt")
	return a
}

// segments returns the REFERENCE_EXPRESSIONs of a USER_TYPE's names, in
// order.
func (l *lowerer) segments(u psi.NodeRef) []psi.NodeRef {
	var out []psi.NodeRef
	for _, c := range kids(u) {
		switch c.NumericKind() {
		case psi.KindUSER_TYPE:
			out = append(out, l.segments(c)...)
		case psi.KindREFERENCE_EXPRESSION:
			out = append(out, c)
		}
	}
	return out
}

// annotationArgs lowers an annotation's VALUE_ARGUMENT_LIST to its
// arguments' tokens.
func (l *lowerer) annotationArgs(n psi.NodeRef) []syntax.AnnotationArg {
	var args []syntax.AnnotationArg
	for _, c := range kids(n) {
		if c.NumericKind() != psi.KindVALUE_ARGUMENT {
			continue
		}
		var arg syntax.AnnotationArg
		start := first(c)
		if start.NumericKind() == psi.KindVALUE_ARGUMENT_NAME {
			arg.Name = ident(first(first(start)))
			start = next(next(start)) // after the '='
		}
		psi.WalkNodes(c, func(k psi.NodeRef) bool {
			if k.NumericKind() == psi.KindCALL_EXPRESSION {
				if list := child(k, psi.KindVALUE_ARGUMENT_LIST); list.Valid() {
					l.annots[l.pos(list)] = k.ID()
				}
			}
			return true
		})
		if start.Valid() {
			from := l.tokenStart(start)
			toks, _ := syntax.TokenizeArgAt(l.path, l.src[from:c.Range().End], l.posAt(from))
			arg.Toks = syntax.AnnotationArgToks(toks)
			if len(arg.Toks) == 1 && arg.Toks[0].Kind == syntax.IDENT {
				arg.Imported = l.importAliases[arg.Toks[0].Text]
			}
			if l.recovering && (declInExpr(c) || namedFunArg(start) || refCallError(start).Valid()) {
				func() {
					defer func() {
						if r := recover(); r != nil {
							if _, ok := r.(bailout); !ok {
								panic(r)
							}
						}
					}()
					arg.X = l.expr(start)
					if e := refCallError(start); e.Valid() {
						// A::f(x) { }: as FIR, which resolves the
						// arguments kotlinc's parser took for part of
						// the reference, a call of it.
						arg.X = l.callOn(arg.X, nil, e)
					}
				}()
			}
		}
		args = append(args, arg)
	}
	return args
}

// modifiers lowers a MODIFIER_LIST, as kc's parser reads a declaration's
// modifiers. n may be invalid: no modifiers.
func (l *lowerer) modifiers(n psi.NodeRef) syntax.Modifiers {
	if !n.Valid() {
		return syntax.Modifiers{}
	}
	return l.modifiersOf(kids(n))
}

// modifiersOf lowers the children of a MODIFIER_LIST.
func (l *lowerer) modifiersOf(cs []psi.NodeRef) syntax.Modifiers {
	var m syntax.Modifiers
	variance := "" // the first of in and out written, where they don't apply
	for _, c := range cs {
		switch c.NumericKind() {
		case psi.KindANNOTATION_ENTRY:
			a := l.annotation(c)
			if a.Target == "" && a.Is("JvmInline") {
				m.JvmInline = true
			}
			m.Annotations = append(m.Annotations, a)
		case psi.KindANNOTATION:
			m.Annotations = append(m.Annotations, l.bracketAnnotations(c)...)
		case psi.KindCONTEXT_PARAMETER_LIST:
			if m.Contexts != nil {
				l.fail(c, "repeated context parameter lists")
			}
			m.Contexts, m.ContextP = l.contextParams(c), l.pos(c)
		case psi.KindFUN_KEYWORD:
			// fun interface: the class sets Fun.
		default: // a modifier keyword, or a companion object's detached name (see detachName)
			if !c.IsLeaf() {
				l.fail(c, "'%s' is not supported", c.Text())
			}
			if t := c.Text(); !m.Set(t, l.pos(c)) {
				// in, out or reified, which only type parameters take, as
				// kotlinc's WRONG_MODIFIER_TARGET; the second of in and out
				// is incompatible with the first, as kotlinc's modifier
				// checker finds before the target. The declaration is kept,
				// so that its other modifiers and its body are checked.
				switch {
				case variance != "" && (t == "in" || t == "out") && t != variance:
					l.errorLater(l.pos(c), "modifier '%s' is incompatible with '%s'", t, variance)
				default:
					if variance == "" && (t == "in" || t == "out") {
						variance = t
					}
					l.errorLater(l.pos(c), "modifier '%s' is not applicable here", t)
				}
			}
		}
	}
	return m
}

// contextParams lowers a CONTEXT_PARAMETER_LIST of a declaration, as kc's
// parser reads context(a: A, _: B): every entry must be named.
func (l *lowerer) contextParams(n psi.NodeRef) []*syntax.Param {
	ps := []*syntax.Param{}
	for _, c := range kids(n) {
		switch c.NumericKind() {
		case psi.KindCONTEXT_RECEIVER:
			if tr := child(c, psi.KindTYPE_REFERENCE); l.recovering && tr.Valid() && len(kids(tr)) == 1 && missingType(first(tr)) {
				// context(, s: String): as FIR, an anonymous context
				// parameter of an error type, which psi reports.
				ps = append(ps, record(l, &syntax.Param{P: l.pos(c), Name: "_", Type: &syntax.TypeRef{P: l.pos(c), Known: &types.InvalidType}}, c))
				continue
			}
			tr := child(c, psi.KindTYPE_REFERENCE)
			if !tr.Valid() {
				l.fail(c, "context parameters must be named: use '_' for an anonymous one, context(_: Type)")
			}
			// context(String): as kotlinc, reported, and kept as an
			// anonymous context parameter of the type.
			l.errorLater(l.pos(c), "context parameters must be named: use '_' for an anonymous one, context(_: Type)")
			ps = append(ps, record(l, &syntax.Param{P: l.pos(c), Name: "_", Type: l.typeRef(tr)}, c))
			continue
		case psi.KindVALUE_PARAMETER:
		default:
			continue
		}
		p := &syntax.Param{}
		if mods := child(c, psi.KindMODIFIER_LIST); mods.Valid() {
			for _, k := range kids(mods) {
				switch k.NumericKind() {
				case psi.KindANNOTATION_ENTRY:
					p.Annotations = append(p.Annotations, l.annotation(k))
				case psi.KindANNOTATION:
					p.Annotations = append(p.Annotations, l.bracketAnnotations(k)...)
				case psi.KindNOINLINE_KEYWORD:
					p.Noinline = true
				case psi.KindCROSSINLINE_KEYWORD:
					p.Crossinline = true
				case psi.KindCONTEXT_PARAMETER_LIST:
					l.unexpected(k)
				default: // a modifier keyword
					l.errorLater(l.pos(k), "modifier '%s' is not applicable to 'context parameter'", k.Text())
				}
			}
		}
		name := child(c, psi.KindIDENTIFIER)
		if !name.Valid() {
			l.fail(c, "context parameters must be named: use '_' for an anonymous one, context(_: Type)")
		}
		if k := prev(name); k.NumericKind() == psi.KindVAL_KEYWORD || k.NumericKind() == psi.KindVAR_KEYWORD {
			syntax.ValOnParam(k.Text(), "function", l.pos(k), l)
		}
		tr := child(c, psi.KindTYPE_REFERENCE)
		if !tr.Valid() {
			l.failAt(l.end(name), "expected ':'")
		}
		p.P, p.Name, p.Type = l.pos(name), ident(name), l.typeRef(tr)
		if eq := child(c, psi.KindEQ); eq.Valid() {
			l.errorLater(p.P, "context parameters cannot have default values")
			l.expr(exprAfter(c, psi.KindEQ))
		}
		ps = append(ps, record(l, p, c))
	}
	if len(ps) == 0 {
		if ks := kids(n); l.recovering && len(ks) > 0 && unclosedPropContext(ks[len(ks)-1]) {
			// context(val a: String): the property's, of none (see
			// unclosedPropContext).
			return nil
		}
		l.fail(child(n, psi.KindRPAR), "expected a context parameter")
	}
	return ps
}

// missingType reports whether the psi node e is an empty error element
// where a type or the last name of a qualified type is missing: A. or
// List<@A(x)>, which the lowering of a type leaves out as FIR does.
func missingType(e psi.NodeRef) bool {
	if e.NumericKind() != psi.KindERROR_ELEMENT || next(e).Valid() {
		return false
	}
	if f := first(e); f.Valid() {
		// (if) -> y: a keyword for a function type's parameter type,
		// an error type to FIR.
		p := e.Parent()
		return f.IsLeaf() && strings.HasSuffix(f.Kind(), "_KEYWORD") && !next(f).Valid() && !prev(e).Valid() &&
			p.NumericKind() == psi.KindTYPE_REFERENCE && funTypeParam(p.Parent())
	}
	switch p := e.Parent(); p.NumericKind() {
	case psi.KindUSER_TYPE:
		return prev(e).NumericKind() == psi.KindDOT
	case psi.KindTYPE_REFERENCE:
		if !prev(e).Valid() {
			// (, ) -> Unit or context(, String): an empty type in a
			// function type's parameters or a context list, an error type.
			switch q := p.Parent(); q.NumericKind() {
			case psi.KindCONTEXT_RECEIVER:
				return true
			case psi.KindTYPE_PROJECTION:
				// A<, A< at the end of the file: an error type argument.
				return !prev(q).Valid() || prev(q).NumericKind() == psi.KindLT || prev(q).NumericKind() == psi.KindCOMMA
			case psi.KindVALUE_PARAMETER:
				// Or a function's parameter, fun map(f : ) = 1, which FIR
				// keeps of an error type: map(1) takes it.
				return funTypeParam(q) || q.Parent().Parent().NumericKind() == psi.KindFUN
			case psi.KindFUNCTION_TYPE:
				// (a: A) {: the return type after a missing ->.
				return true
			}
		}
		return prev(e).NumericKind() == psi.KindMODIFIER_LIST
	case psi.KindTYPE_ARGUMENT_LIST:
		// A<B with no '>': FIR keeps its arguments.
		return prev(e).NumericKind() == psi.KindTYPE_PROJECTION && !has(p, psi.KindGT)
	}
	return false
}

// funTypeParam reports whether n is a function type's parameter.
func funTypeParam(n psi.NodeRef) bool {
	return n.NumericKind() == psi.KindVALUE_PARAMETER && n.Parent().NumericKind() == psi.KindVALUE_PARAMETER_LIST &&
		n.Parent().Parent().NumericKind() == psi.KindFUNCTION_TYPE
}

// brokenFunType reports whether the psi error element e is where a
// function type misses its -> or the end of its parameters, (a: A b, or
// (a: A fun) R, whose parameters and return type FIR keeps, with the
// tokens in e left out.
func brokenFunType(e psi.NodeRef) bool {
	if e.NumericKind() != psi.KindERROR_ELEMENT {
		return false
	}
	switch p := e.Parent(); p.NumericKind() {
	case psi.KindFUNCTION_TYPE:
		return !first(e).Valid() && prev(e).NumericKind() == psi.KindVALUE_PARAMETER_LIST && next(e).NumericKind() == psi.KindTYPE_REFERENCE
	case psi.KindVALUE_PARAMETER_LIST:
		if p.Parent().NumericKind() != psi.KindFUNCTION_TYPE {
			return false
		}
		// Only tokens: no expression or declaration FIR would check.
		for c := e.FirstChild(); c.Valid(); c = c.NextSibling() {
			if !c.IsLeaf() {
				return false
			}
		}
		return true
	}
	return false
}

// namedFunArg reports whether n, an annotation's argument, is a named
// function, @A(override fun f() {}) where recovery read a class's member as
// the argument: as FIR, an anonymous function with a name.
func namedFunArg(n psi.NodeRef) bool {
	return n.NumericKind() == psi.KindFUN && has(n, psi.KindIDENTIFIER)
}

// refCallError returns the error element of the arguments that kotlinc's
// parser took for part of callable reference n, A::f(x) { }, or an
// invalid node.
func refCallError(n psi.NodeRef) psi.NodeRef {
	if n.NumericKind() != psi.KindCALLABLE_REFERENCE_EXPRESSION {
		return psi.NodeRef{}
	}
	e := child(n, psi.KindERROR_ELEMENT)
	if !refError(e) || !has(e, psi.KindVALUE_ARGUMENT_LIST) {
		return psi.NodeRef{}
	}
	return e
}

// declInExpr reports whether n holds a class or an object declaration
// in expression position, which kc's parser of annotation arguments
// can't read: "a" open class C {} of a dangling file annotation.
func declInExpr(n psi.NodeRef) bool {
	found := false
	psi.WalkNodes(n, func(k psi.NodeRef) bool {
		switch k.NumericKind() {
		case psi.KindCLASS, psi.KindOBJECT_DECLARATION:
			if inExpressionContext(k) {
				found = true
			}
		}
		return !found
	})
	return found
}
