package check

import (
	"cmp"
	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"slices"
	"strings"
	"unicode"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Annotation arguments and the default values of annotation parameters
// must be compile-time constants, which kotlinc evaluates: literals,
// const vals, enum entries, class literals, annotations, arrays of
// constants, and operators and the standard library's intrinsic
// functions on constant primitives and strings. kc doesn't evaluate them
// here: it only rejects what can't be constant, and accepts what it isn't
// sure of.

// constRules are the rules of constant expressions, Kotlin 2.5's, with
// IntrinsicConstEvaluation: they may call the functions and read the
// properties of the standard library that kotlinc's table of intrinsics
// has (constIntrinsics), and read the names of enum entries and of
// callable references.
type constRules struct {
	refs map[*syntax.Member]*syntax.Lambda // Checker.refNames
}

// rules returns the rules of the module's constant expressions.
func (c *Checker) rules() constRules { return constRules{c.refNames} }

// nonConst returns the part of x, checked, that isn't a compile-time
// constant: x, or an element of an array, or nil if x may be constant.
func (c *Checker) nonConst(x syntax.Expr) syntax.Expr {
	return c.rules().nonConst(x, 0)
}

// constInit reports the initializer of const property d if it isn't a
// compile-time constant, as kotlinc's CONST_VAL_WITH_NON_CONST_INITIALIZER
// and NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION.
func (c *Checker) constInit(d *syntax.PropDecl) {
	if !d.Const || d.Sym == nil || d.DelegateOf != nil || d.Mutable || d.BackingField != nil {
		// One with an explicit backing field is reported as such.
		return
	}
	if t := d.Sym.Type; t.K != types.Invalid && (!constType(t) || t.N || t.K == types.Null || t.K == types.Nothing) {
		c.errorf(modPos(d.Written, "const", d.P), "TYPE_CANT_BE_USED_FOR_CONST_VAL", "const 'val' has type '%s'. Only primitive types and String are allowed", t)
		d.Sym.ConstBad = true
		return
	}
	if d.Init == nil {
		if d.Field == nil && d.Getter == nil && d.AccessorP.Line == 0 && !d.Expect && !d.External {
			c.errorf(modPos(d.Written, "const", d.P), "CONST_VAL_WITHOUT_INITIALIZER", "const 'val' should have an initializer")
		}
		return
	}
	if d.Init.Type().K == types.Invalid {
		if u, ok := d.Init.(*syntax.Unary); ok && (u.Op == syntax.INC || u.Op == syntax.DEC) {
			// 1++, which isn't a variable: as K2, not a constant either.
			c.errorf(d.Init.Pos(), "CONST_VAL_WITH_NON_CONST_INITIALIZER", "const 'val' initializer must be a constant value")
		} else if callInit(d.Init) {
			// A call with errors, "".foo() or 60 * x of an unresolved x,
			// is no constant to K2, which ignores only an unresolved
			// property read.
			c.errorf(syntax.StartPos(d.Init), "CONST_VAL_WITH_NON_CONST_INITIALIZER", "const 'val' initializer must be a constant value")
		}
		return
	}
	k := c.rules()
	c.constTrimMargins(d.Init)
	bad := k.nonConst(d.Init, 0)
	if bad == nil {
		var path []*types.VarSym
		if c.constCycle(d.Sym, d.Init, map[*types.VarSym]bool{d.Sym: true}, 0, &path) {
			bad = d.Init // const val a = b + 1 with const val b = a + 1
			// The other const vals of the cycle, checked before this
			// one, are reported too, if they are in this file.
			for _, v := range path {
				if pd, ok := v.Decl.(*syntax.PropDecl); ok && pd != d && !v.ConstBad && pd.Init != nil && propIn(c.file.Decls, pd) {
					v.ConstBad = true
					c.errorf(pd.Init.Pos(), "CONST_VAL_WITH_NON_CONST_INITIALIZER", "const 'val' initializer must be a constant value")
				}
			}
		}
	}
	if bad != nil {
		d.Sym.ConstBad = true
	}
	switch {
	case bad == nil:
	case k.blankTrimMargin(bad):
		// "".trimMargin(" "), which throws: as kotlinc's evaluator, with
		// a warning too.
		c.warnf(syntax.StartPos(bad), "TRIM_MARGIN_BLANK_PREFIX", "'trimMargin' call with a blank margin prefix throws an exception")
		c.errorf(syntax.StartPos(d.Init), "CONST_VAL_WITH_NON_CONST_INITIALIZER", "const 'val' initializer must be a constant value")
	case k.nonConstRef(bad):
		c.errorf(bad.Pos(), "NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "only 'const val' can be used in constant expressions")
	case controlFlow(bad):
		// kotlinc's evaluator doesn't evaluate an if or a when, wherever
		// in the initializer: at it.
		c.errorf(syntax.StartPos(bad), "CONST_VAL_WITH_CONTROL_FLOW_IN_INITIALIZER", "const 'val' initializer cannot contain controlflow")
	case k.inRefReceiver(d.Init, bad):
		// K(1)::p.name: at the receiver's part that isn't a constant.
		c.errorf(syntax.StartPos(bad), "CONST_VAL_WITH_NON_CONST_INITIALIZER", "const 'val' initializer must be a constant value")
	default:
		// At the initializer's start, as kotlinc: """...""".trimIndent()'s first line.
		c.errorf(syntax.StartPos(d.Init), "CONST_VAL_WITH_NON_CONST_INITIALIZER", "const 'val' initializer must be a constant value")
	}
}

// callInit reports whether x is a function call, an operator's too, which
// a const val's initializer with errors is reported as.
func callInit(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Call:
		return true
	case *syntax.Unary:
		return x.Op == syntax.MINUS || x.Op == syntax.PLUS || x.Op == syntax.NOT
	case *syntax.Binary:
		switch x.Op {
		case syntax.PLUS, syntax.MINUS, syntax.STAR, syntax.SLASH, syntax.PERCENT, syntax.RANGE, syntax.RANGE_LT:
			return true
		}
	}
	return false
}

// controlFlow reports whether x, not a constant as nonConst found it, is
// an if or a when, which kotlinc's evaluator reports as control flow it
// doesn't support (ControlFlowNotSupportedError).
func controlFlow(x syntax.Expr) bool {
	switch x.(type) {
	case *syntax.If, *syntax.When:
		return true
	}
	return false
}

// nonConstRef reports whether x, not a constant as nonConst found it,
// reads a variable or property that isn't a const val, also in a string
// template: "a$i". kotlinc reports those as NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION.
func (k constRules) nonConstRef(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Ident:
		if x.Sym == nil && x.Member != nil {
			return k.nonConstRef(x.Member) // a property of this
		}
		return x.Sym != nil && k.couldBeConst(x.Sym)
	case *syntax.Member:
		if x.Field != nil && x.Field.CompanionBlock {
			return k.couldBeConst(x.Field) // a companion block's property
		}
		return x.Prop != nil && k.couldBeConst(x.Prop)
	case *syntax.Checked:
		return k.nonConstRef(x.X)
	case *syntax.StringLit:
		for _, p := range x.Parts {
			if p.X == nil {
				continue
			}
			if !constType(p.X.Type()) {
				// But a val that can't be read there, as "$prop" before
				// the instance exists, which has no type.
				return p.X.Type().K == types.Invalid && k.nonConstRef(p.X)
			}
			if r := k.nonConst(p.X, 1); r != nil {
				return k.nonConstRef(r)
			}
		}
	}
	return false
}

// couldBeConst reports whether reading v, not a const val, is what
// kotlinc's evaluator reports as NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION
// (FirExpressionEvaluator's validate): a local variable, val or var, of
// any type but an enum, or a val of a class or file initialized with a
// literal. Other properties are only not constant.
func (k constRules) couldBeConst(v *types.VarSym) bool {
	if constVar(v) || v.Type.K == types.Class && v.Type.C.Entries != nil {
		return false // an enum's value is ANNOTATION_ARGUMENT_MUST_BE_ENUM_CONST
	}
	if v.Kind == types.Local {
		return true
	}
	if v.Mutable || v.Kind != types.Global && v.Kind != types.Prop {
		return false
	}
	d, ok := v.Decl.(*syntax.PropDecl)
	return ok && d.DelegateOf == nil && !d.Mutable && literalExpr(d.Init)
}

// literalExpr reports whether x is a literal to kotlinc's raw FIR: a
// number, character, Boolean or null, a string without templates, or an
// integer literal with a sign, which it folds.
func literalExpr(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.IntLit, *syntax.DoubleLit, *syntax.FloatLit, *syntax.CharLit, *syntax.BoolLit, *syntax.NullLit:
		return true
	case *syntax.StringLit:
		for _, p := range x.Parts {
			if p.X != nil {
				return false
			}
		}
		return true
	case *syntax.Unary:
		lit, ok := x.X.(*syntax.IntLit)
		return ok && (x.Op == syntax.MINUS || x.Op == syntax.PLUS) && !lit.Long && !lit.Unsigned
	}
	return false
}

// constCycle reports whether the const vals that x reads, and those
// their initializers read, read the one being checked, in seen.
func (c *Checker) constCycle(self *types.VarSym, x syntax.Expr, seen map[*types.VarSym]bool, depth int, path *[]*types.VarSym) bool {
	found := false
	syntax.Inspect(x, func(n any) bool {
		if found || depth > 64 {
			return false
		}
		var v *types.VarSym
		switch n := n.(type) {
		case *syntax.Ident:
			v = n.Sym
		case *syntax.Member:
			v = cmp.Or(n.Prop, n.Field)
		case *syntax.Lambda, *syntax.ObjectExpr:
			return false
		}
		if v != nil && v.MaybeConst && !seen[v] {
			// A Java source's static final field that reads Kotlin
			// const vals, which may read it back.
			seen[v] = true
			found = c.javaConstCycle(self, v, seen, depth+1, path)
			if found {
				*path = append(*path, v)
			}
			return !found
		}
		if v == nil || !v.Const {
			return true
		}
		if v == self {
			found = true
			return false
		}
		if seen[v] {
			return true
		}
		seen[v] = true
		if pd, ok := v.Decl.(*syntax.PropDecl); ok && pd.Init != nil && pd.Init.Type().K != types.Invalid {
			found = c.constCycle(self, pd.Init, seen, depth+1, path)
			if found {
				*path = append(*path, v)
			}
		}
		return !found
	})
	return found
}

// javaConstCycle reports whether the Kotlin const vals that Java field v
// reads (see types.VarSym.ConstReads) read the one being checked, as
// constCycle: const val FOO = Bar.BAR + 1 with a Java
// static final int BAR = Foo.FOO + 1.
func (c *Checker) javaConstCycle(self, v *types.VarSym, seen map[*types.VarSym]bool, depth int, path *[]*types.VarSym) bool {
	if depth > 64 {
		return false
	}
	for _, r := range v.ConstReads {
		k := c.kotlinConstField(r)
		if k == nil {
			continue
		}
		if k == self {
			return true
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		if pd, ok := k.Decl.(*syntax.PropDecl); ok && pd.Init != nil && pd.Init.Type().K != types.Invalid && c.constCycle(self, pd.Init, seen, depth+1, path) {
			*path = append(*path, k)
			return true
		}
	}
	return false
}

// kotlinConstField returns the program's const val whose static field is
// r, Class.field of the class's internal name: of the class, an object,
// a class's companion, or a file facade.
func (c *Checker) kotlinConstField(r string) *types.VarSym {
	class, name, ok := strings.Cut(r, ".")
	if !ok {
		return nil
	}
	find := func(ps []*types.VarSym) *types.VarSym {
		for _, p := range ps {
			if p.Name == name && p.Const {
				return p
			}
		}
		return nil
	}
	if cls := c.u.sourceClass(class); cls != nil {
		if p := find(cls.Props); p != nil {
			return p
		}
		if cls.Companion != nil {
			return find(cls.Companion.Props)
		}
		return nil
	}
	pkg := ""
	if i := strings.LastIndexByte(class, '/'); i >= 0 {
		pkg = strings.ReplaceAll(class[:i], "/", ".")
	}
	if p := c.u.Pkgs[pkg]; p != nil {
		if v := p.Vars[name]; v != nil && v.Const && v.Facade == class {
			return v
		}
	}
	return nil
}

func (k constRules) nonConst(x syntax.Expr, depth int) syntax.Expr {
	if x == nil || depth > 64 {
		return nil
	}
	nonConst := k.nonConst
	switch x := x.(type) {
	case *syntax.IntLit, *syntax.DoubleLit, *syntax.FloatLit, *syntax.CharLit, *syntax.BoolLit, *syntax.NullLit:
		return nil
	case *syntax.StringLit:
		for _, p := range x.Parts {
			if p.X == nil {
				continue
			}
			if !constType(p.X.Type()) {
				return x // "${A::class}"
			}
			if r := nonConst(p.X, depth+1); r != nil {
				if k.nonConstRef(r) {
					return r // "$local": as kotlinc reports it, at local
				}
				return x
			}
		}
		return nil
	case *syntax.Ident:
		switch {
		case x.Sym != nil:
			if !constVar(x.Sym) || x.Sym.ConstBad {
				return x // const val copy = bad, with bad's initializer not constant
			}
		case x.Member != nil: // an imported member, or this.X
			if nonConst(x.Member, depth+1) != nil {
				return x
			}
		}
		return nil
	case *syntax.Member:
		switch {
		case x.Prop != nil:
			if !constVar(x.Prop) || x.Prop.ConstBad {
				return x
			}
			if id, ok := x.X.(*syntax.Ident); ok && id.Sym != nil {
				return x // a const read through a variable: v.CONST
			}
		case x.Field != nil:
			if !constVar(x.Field) || x.Field.ConstBad {
				return x
			}
		case x.Static != nil || x.Object != nil:
		case x.Builtin == types.RefName:
			// ::f.name, whose X is the name, or the reference if its
			// receiver is evaluated.
			// x::m.name: kotlinc 2.5 evaluates the receiver of a member,
			// an object or a constant, and doesn't of an extension.
			l, ok := x.X.(*syntax.Lambda)
			if !ok {
				l, ok = k.refs[x]
			}
			if ok {
				if l.Ref == nil {
					return x
				}
				if r := l.Ref.BoundExpr; r != nil && !objectRef(r) && !refExtension(l) {
					if bad := k.nonConst(r, depth+1); bad != nil {
						return bad // (i++)::toString.name
					}
				}
			}
		case x.Builtin != 0:
			// "abc".length, 'a'.code
			if x.Safe || !constType(x.X.Type()) {
				return x
			}
			if r := nonConst(x.X, depth+1); r != nil {
				return r // o.length: as kotlinc reports it, at o
			}
		case x.Getter != nil:
			if !x.Safe && x.Getter.Name == "name" && len(x.Getter.Params) == 0 && enumEntryName(x.X) != "" {
				return nil // E.A.name, Enum's name()
			}
			return x // a Java getter
		}
		return nil
	case *syntax.Index:
		return k.nonConstIndex(x, depth)
	case *syntax.Unary:
		switch x.Op {
		case syntax.INC, syntax.DEC:
			return x
		}
		if !constType(x.X.Type()) || nonConst(x.X, depth+1) != nil {
			return x
		}
		return nil
	case *syntax.Binary:
		switch x.Op {
		case syntax.RANGE, syntax.RANGE_LT, syntax.ELVIS, syntax.EQ_EQ_EQ, syntax.NOT_EQ_EQ:
			return x // 1 === 2 isn't evaluated either
		}
		// "1" + MyEnum.A, A::class == B::class
		if !constType(x.X.Type()) || !constType(x.Y.Type()) {
			return x
		}
		if r := nonConst(x.X, depth+1); r != nil {
			return r
		}
		if r := nonConst(x.Y, depth+1); r != nil {
			return r
		}
		xt, yt := x.X.Type(), x.Y.Type()
		if x.Op == syntax.PLUS && xt.K == types.String && !xt.N {
			if yt.K == types.Null || yt.K == types.Nothing {
				return x // "1" + null
			}
			return nil // "1" + 2u
		}
		if xt.K == types.Null || yt.K == types.Null || xt.K == types.Nothing || yt.K == types.Nothing {
			return x
		}
		if x.Call != nil && x.Call.Sym != nil && x.Call.Sym.Decl != nil {
			return x // an operator function of the program's
		}
		if isUnsigned(xt) || isUnsigned(yt) {
			switch x.Op {
			case syntax.EQ, syntax.NE:
			default:
				if key, ok := binaryKey(x); !ok || !constIntrinsics[key] {
					return x
				}
				if (x.Op == syntax.SLASH || x.Op == syntax.PERCENT) && unsignedZero(x.Y, 0) {
					return x // 1u / 0u, which throws
				}
			}
			return nil
		}
		if (x.Op == syntax.SLASH || x.Op == syntax.PERCENT) && integralConst(xt) && integralConst(yt) && zeroDivisor(x.Y) {
			return x // 1 / 0, which kotlinc can't evaluate
		}
		return nil
	case *syntax.Call:
		return k.nonConstCall(x, depth)
	case *syntax.ClassLit:
		if x.Bound || x.Class.IsParam() {
			return x // v::class, T::class
		}
		for t := x.Class; t.K == types.Class && t.C == types.ArrayClass; {
			if t = types.ArrayElem(t); t.IsParam() {
				return x // Array<T>::class, also of a reified T
			}
		}
		return nil
	case *syntax.Spread:
		return nonConst(x.X, depth+1)
	case *syntax.Checked:
		return nonConst(x.X, depth+1)
	case *syntax.If, *syntax.When, *syntax.Lambda, *syntax.ObjectExpr, *syntax.This, *syntax.Try,
		*syntax.PropRef, *syntax.Is, *syntax.As, *syntax.NotNull:
		return x
	}
	return nil
}

// nonConstCall is nonConst of a call: an array of constants, an
// annotation, or a call of the standard library that kotlinc evaluates
// (constCall) on constants, such as 1.toLong() or "a".uppercase().
func (k constRules) nonConstCall(x *syntax.Call, depth int) syntax.Expr {
	args := func() syntax.Expr {
		for _, a := range x.Args {
			if r := k.nonConst(a, depth+1); r != nil {
				return r
			}
		}
		return nil
	}
	switch {
	case x.Invoke || x.SAM || x.Recv:
		return x
	case syntax.IsArrayOf(x):
		return args() // each element: arrayOf(a, *b, elements = c)
	case x.Ctor != nil:
		if isUnsigned(types.ClassType(x.Ctor)) && len(x.Args) == 1 {
			return args() // UInt(1), as kotlinc evaluates it
		}
		if x.Ctor.Retention == types.NoRetention {
			return x
		}
		return args() // an annotation, A(1)
	}
	m, member := x.Fun.(*syntax.Member)
	if member && (m.Static != nil || m.Safe || !constType(m.X.Type())) {
		return x // B::class.toString()
	}
	if !k.constCall(x) {
		return x // f(), a function's result, or one kotlinc doesn't evaluate
	}
	if member {
		if r := k.nonConst(m.X, depth+1); r != nil {
			return r // as kotlinc reports it: ui and ui
		}
	}
	if r := args(); r != nil {
		return r
	}
	for _, a := range x.Args {
		if t := a.Type(); !constType(t) || t.N || t.K == types.Null || t.K == types.Nothing {
			return x // "a".plus(null)
		}
	}
	name := ""
	if x.Sym != nil {
		name = x.Sym.Name
	} else if member {
		name = m.Name
	}
	switch name {
	case "div", "rem", "floorDiv", "mod":
		if member && len(x.Args) == 1 {
			if at := x.Args[0].Type(); integralConst(m.X.Type()) && integralConst(at) && zeroDivisor(x.Args[0]) || isUnsigned(at) && unsignedZero(x.Args[0], 0) {
				return x // 0.div(0)
			}
		}
	case "trimMargin":
		if k.blankTrimMargin(x) {
			return x // which throws
		}
	case "get":
		if member && len(x.Args) == 1 && outOfBounds(m.X, x.Args[0]) {
			return x // "abc".get(3), which throws
		}
	case "Char":
		if len(x.Args) == 1 {
			if v, ok := arithValue(uncheck(x.Args[0])); ok && (v < 0 || v > 0xffff) {
				return x // Char(-1), which throws
			}
		}
	}
	return nil
}

// nonConstIndex is nonConst of an index: a String's char at a constant
// index, which kotlinc evaluates as String.get.
func (k constRules) nonConstIndex(x *syntax.Index, depth int) syntax.Expr {
	if x.Call != nil && x.Call.Sym != nil && x.Call.Sym.Decl != nil {
		return x // an operator function of the program
	}
	if t := x.X.Type(); t.K != types.String || t.N || len(x.Args) != 1 || x.Args[0].Type().K != types.Int {
		return x
	}
	if r := k.nonConst(x.X, depth+1); r != nil {
		return r
	}
	if r := k.nonConst(x.Args[0], depth+1); r != nil {
		return r
	}
	if outOfBounds(x.X, x.Args[0]) {
		return x // "abc"[3], which throws
	}
	return nil
}

// outOfBounds reports whether index i of string s, both constants, is
// known to be out of its bounds.
func outOfBounds(s, i syntax.Expr) bool {
	str, ok1 := constString(uncheck(s), 0)
	v, ok2 := arithValue(uncheck(i))
	if !ok2 {
		if lit, ok := uncheck(i).(*syntax.IntLit); ok {
			v, ok2 = lit.Val, true
		}
	}
	return ok1 && ok2 && (v < 0 || v >= int64(len(cf.Units(str))))
}

// blankTrimMargin reports whether x is a call of the standard library's
// trimMargin with a blank constant prefix, which throws.
func (k constRules) blankTrimMargin(x syntax.Expr) bool {
	call, ok := x.(*syntax.Call)
	if !ok || call.Sym == nil || call.Sym.Name != "trimMargin" || call.Sym.Decl != nil || len(call.Args) != 1 {
		return false
	}
	s, ok := constString(uncheck(call.Args[0]), 0)
	return ok && strings.TrimFunc(s, kotlinWhitespace) == ""
}

// constTrimMargins marks the calls of trimMargin in x, a constant
// expression, which kotlinc evaluates: a
// blank prefix is reported as the evaluation fails (blankTrimMargin),
// not by trimMarginWarning.
func (c *Checker) constTrimMargins(x syntax.Expr) {
	syntax.Inspect(x, func(n any) bool {
		switch n := n.(type) {
		case *syntax.Lambda, *syntax.ObjectExpr:
			return false
		case *syntax.Call:
			if n.Sym != nil && n.Sym.Name == "trimMargin" {
				if c.constTrims == nil {
					c.constTrims = map[*syntax.Call]bool{}
				}
				c.constTrims[n] = true
			}
		}
		return true
	})
}

// kotlinWhitespace reports whether r is whitespace to Kotlin on the JVM,
// as isWhitespace: to Character.isWhitespace or isSpaceChar.
func kotlinWhitespace(r rune) bool {
	return unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp) || '\t' <= r && r <= '\r' || 0x1c <= r && r <= 0x1f
}

// unsignedZero reports whether x, an unsigned divisor, is the literal 0u
// or a const val of it.
func unsignedZero(x syntax.Expr, depth int) bool {
	if depth > 64 {
		return false
	}
	var sym *types.VarSym
	switch x := uncheck(x).(type) {
	case *syntax.IntLit:
		return x.Unsigned && x.Val == 0
	case *syntax.Ident:
		sym = x.Sym
	case *syntax.Member:
		sym = cmp.Or(x.Prop, x.Field)
	}
	if sym == nil || !sym.Const {
		return false
	}
	if v, ok := sym.Constant.(int64); ok {
		return v == 0
	}
	pd, ok := sym.Decl.(*syntax.PropDecl)
	return ok && pd.Init != nil && unsignedZero(pd.Init, depth+1)
}

// constCall reports whether x is a call of the standard library that
// kotlinc's evaluator computes: one of its table of intrinsics.
func (k constRules) constCall(x *syntax.Call) bool {
	if x.Sym != nil && x.Sym.Decl != nil {
		return false // a function of the program
	}
	id, a, b, ok := constCallee(x)
	return ok && constIntrinsics[intrinsicKey(id, a, b)]
}

// intrinsicKey returns the key of constIntrinsics of the function or
// property id, with the compile-time types a of its receiver and b of
// its first parameter, either of which may be "".
func intrinsicKey(id, a, b string) string {
	switch {
	case a != "" && b != "":
		return id + "(" + a + ", " + b + ")"
	case a != "":
		return id + "(" + a + ")"
	}
	return id + "(" + b + ")"
}

// constCallee returns the callable id of the function x calls, as
// kotlinc's evaluator names it, "kotlin/Int.plus" or "kotlin/text/trim",
// and the compile-time types of its receiver and its first parameter
// (compileTimeType), if it is one of the standard library that kotlinc
// may evaluate: a member of a constant type, or a function of a kotlin
// package on one, or Char(code).
func constCallee(x *syntax.Call) (id, a, b string, ok bool) {
	if len(x.Args) > 1 {
		return "", "", "", false
	}
	if len(x.Args) == 1 {
		pt := x.Args[0].Type()
		if x.Sym != nil && len(x.Sym.Params) > 0 && !x.Sym.Params[0].Type.IsParam() { // not Boolean.compareTo(T)
			pt = x.Sym.Params[0].Type // Any, of String.plus and equals
		} else if x.Builtin == types.StrPlus {
			pt = types.AnyType.Nullable()
		}
		if b = compileTimeType(pt); b == "" {
			return "", "", "", false
		}
	}
	m, member := x.Fun.(*syntax.Member)
	if !member {
		// Char(65), the only function without a receiver kotlinc
		// evaluates.
		if f := x.Sym; f != nil && f.Name == "Char" && f.Owner == nil && x.Builtin == types.ToChar && b == "INT" {
			return "kotlin/Char", "", b, true
		}
		return "", "", "", false
	}
	rt := m.X.Type()
	cls := constClass(rt)
	if cls == "" {
		return "", "", "", false
	}
	a = compileTimeType(rt)
	name := m.Name
	switch f := x.Sym; {
	case f == nil:
		switch x.Builtin {
		case types.StrUppercase, types.StrLowercase:
			return "kotlin/text/" + name, a, b, true
		case types.CharMethod, types.StrSubstring, types.StrIsEmpty, types.StrToCharArray, types.ThenToString, types.NotBuiltin:
			return "", "", "", false
		}
		return "kotlin/" + cls + "." + name, a, b, true
	case f.Ext:
		pkg := f.Pkg
		if pkg == "" {
			if i := strings.LastIndexByte(f.Facade, '/'); i >= 0 {
				pkg = f.Facade[:i]
			}
		} else {
			pkg = strings.ReplaceAll(pkg, ".", "/")
		}
		if pkg != "kotlin" && !strings.HasPrefix(pkg, "kotlin/") {
			return "", "", "", false
		}
		r := compileTimeType(f.Recv)
		if r == "" && f.Facade == "kotlin/CompareToKt" {
			// Comparable<T>.compareTo, which kc resolves a Boolean's
			// compareTo to, which kotlinc resolves to its member.
			return "kotlin/" + cls + "." + f.Name, a, b, true
		}
		if r != "" {
			a = r
		}
		return pkg + "/" + f.Name, a, b, true
	case f.Owner != nil:
		switch o := f.Owner.Name; {
		case o == "kotlin/"+cls, o == "java/lang/String", o == "java/lang/Object", o == "java/lang/Comparable":
			return "kotlin/" + cls + "." + f.Name, a, b, true
		}
	}
	return "", "", "", false
}

// binaryKey returns the key of constIntrinsics of the function that
// operator x calls: kotlin/UInt.plus(UINT, UINT) for 1u + 2u.
func binaryKey(x *syntax.Binary) (string, bool) {
	if x.Call == nil || x.Call.Sym == nil || len(x.Call.Sym.Params) != 1 {
		return "", false
	}
	f := x.Call.Sym
	cls, a, b := constClass(x.X.Type()), compileTimeType(x.X.Type()), compileTimeType(f.Params[0].Type)
	if cls == "" || b == "" {
		return "", false
	}
	return intrinsicKey("kotlin/"+cls+"."+f.Name, a, b), true
}

// constClass returns the name of the class of constant type t in the
// kotlin package, "Int" or "UInt", or "" if t isn't one or may be null.
func constClass(t types.Type) string {
	if t.N {
		return ""
	}
	switch t.K {
	case types.Bool:
		return "Boolean"
	case types.Int:
		return "Int"
	case types.Long:
		return "Long"
	case types.Double:
		return "Double"
	case types.Char:
		return "Char"
	case types.Float:
		return "Float"
	case types.Byte:
		return "Byte"
	case types.Short:
		return "Short"
	case types.String:
		return "String"
	}
	if isUnsigned(t) {
		return strings.TrimPrefix(t.C.Name, "kotlin/")
	}
	return ""
}

// compileTimeType returns kotlinc's CompileTimeType of t, as its table
// of intrinsics keys them: "INT", "UINT", "STRING", or "ANY" for Any,
// or "" for other types.
func compileTimeType(t types.Type) string {
	if t.K == types.Any {
		return "ANY"
	}
	t.N = false
	if c := constClass(t); c != "" {
		return strings.ToUpper(c)
	}
	return ""
}

// objectRef reports whether x names an object, which a reference's name
// reads, O::f.name, as kotlinc evaluates it: the object's initializer
// runs.
func objectRef(x syntax.Expr) bool {
	switch x := uncheck(x).(type) {
	case *syntax.Ident:
		return x.Object != nil && x.Sym == nil
	case *syntax.Member:
		return x.Object != nil
	}
	return false
}

// inRefReceiver reports whether x, not a constant as nonConst found it, is
// a part of the receiver of a bound reference x::m.name in root.
func (k constRules) inRefReceiver(root, x syntax.Expr) bool {
	found := false
	syntax.Inspect(root, func(n any) bool {
		m, ok := n.(*syntax.Member)
		if found || !ok || m.Builtin != types.RefName {
			return !found
		}
		l, ok := m.X.(*syntax.Lambda)
		if !ok {
			l = k.refs[m]
		}
		if l != nil && l.Ref != nil && l.Ref.BoundExpr != nil {
			syntax.Inspect(l.Ref.BoundExpr, func(n any) bool {
				found = found || n == any(x)
				return !found
			})
		}
		return !found
	})
	return found
}

// refExtension reports whether reference l names an extension function
// or property.
func refExtension(l *syntax.Lambda) bool {
	if l.KProp != nil {
		return l.KProp.Getter != nil && l.KProp.Getter.Ext
	}
	if n := len(l.Body.Stmts); n > 0 {
		if s, ok := l.Body.Stmts[n-1].(*syntax.ExprStmt); ok {
			if c, ok := uncheck(s.X).(*syntax.Call); ok && c.Sym != nil {
				return c.Sym.Ext
			}
		}
	}
	return false
}

// enumEntryName returns the name of the enum entry x reads, E.A or A
// imported, maybe under another name, or "" if x isn't one.
func enumEntryName(x syntax.Expr) string {
	var v *types.VarSym
	switch x := uncheck(x).(type) {
	case *syntax.Ident:
		if x.Sym == nil && x.Member != nil {
			return enumEntryName(x.Member)
		}
		v = x.Sym
	case *syntax.Member:
		v = cmp.Or(x.Field, x.Prop)
	}
	if v == nil || v.Kind != types.Static || v.Owner == nil || v.Owner.Entries == nil && !isEnumEntry(v.Owner, v.Name) {
		return ""
	}
	if !slices.Contains(v.Owner.Entries, v.Name) {
		return ""
	}
	return v.Name
}

// constString returns the value of a String literal without templates,
// or of a const val initialized with one.
func constString(x syntax.Expr, depth int) (string, bool) {
	if depth > 64 {
		return "", false
	}
	switch x := x.(type) {
	case *syntax.StringLit:
		var b strings.Builder
		for _, p := range x.Parts {
			if p.X != nil {
				return "", false
			}
			b.WriteString(p.Lit)
		}
		return b.String(), true
	case *syntax.Binary:
		if x.Op == syntax.PLUS {
			l, ok1 := constString(x.X, depth+1)
			r, ok2 := constString(x.Y, depth+1)
			if ok1 && ok2 {
				return l + r, true
			}
		}
	case *syntax.Ident:
		if v := x.Sym; v != nil {
			if s, ok := v.Constant.(string); ok {
				return s, true
			}
			if pd, ok := v.Decl.(*syntax.PropDecl); ok && v.Const {
				return constString(pd.Init, depth+1)
			}
		}
	case *syntax.Call:
		// blank.trim(), which kotlinc evaluates (constIntrinsics).
		m, ok := x.Fun.(*syntax.Member)
		f := x.Sym
		if !ok || m.X == nil || m.Safe || f == nil || f.Owner != nil || f.Facade == "" || !strings.HasPrefix(f.Facade, "kotlin/text/") || x.Invoke || len(x.Args) != 0 {
			break
		}
		cut, ok := constTrims[f.Name]
		if !ok {
			break
		}
		if s, ok := constString(uncheck(m.X), depth+1); ok {
			return cut(s, kotlinWhitespace), true
		}
	}
	return "", false
}

// constTrims are the standard library's String functions without
// arguments that trim a constant, which kotlinc evaluates in constant
// expressions, by name.
var constTrims = map[string]func(string, func(rune) bool) string{
	"trim":      strings.TrimFunc,
	"trimStart": strings.TrimLeftFunc,
	"trimEnd":   strings.TrimRightFunc,
}

// constVar reports whether reading v may be a constant: a const val, a
// static final field, or an enum entry, but not a local, a parameter or
// another property.
func constVar(v *types.VarSym) bool {
	switch {
	case v.Const || v.Constant != nil:
		return true
	case v.Kind == types.Static:
		return !v.Mutable && !javaNonConst(v)
	}
	return false
}

// constType reports whether values of type t can be constants: those of
// the primitive types, unsigned integer types and String.
func constType(t types.Type) bool {
	switch t.K {
	case types.Bool, types.Int, types.Long, types.Double, types.Char, types.Float, types.Byte, types.Short, types.String:
		return true
	case types.Null:
		return true
	case types.Nothing:
		return t.N // null
	case types.Class:
		return isUnsigned(t)
	}
	return false
}

// integralConst reports whether t is an integer type whose constants
// kotlinc evaluates: Int, Long, Short or Byte.
func integralConst(t types.Type) bool {
	switch t.K {
	case types.Int, types.Long, types.Short, types.Byte:
		return !t.N
	}
	return false
}

// zeroDivisor reports whether x, an integer divisor, is literal
// arithmetic whose value is 0, or a const val of 0.
func zeroDivisor(x syntax.Expr) bool {
	x = uncheck(x)
	if v, ok := arithValue(x); ok {
		return v == 0
	}
	var sym *types.VarSym
	switch x := x.(type) {
	case *syntax.Ident:
		sym = x.Sym
	case *syntax.Member:
		sym = cmp.Or(x.Prop, x.Field)
	}
	if sym == nil || !sym.Const {
		return false
	}
	if pd, ok := sym.Decl.(*syntax.PropDecl); ok && pd.Init != nil {
		if v, ok := arithValue(uncheck(pd.Init)); ok {
			return v == 0
		}
	}
	switch v := sym.Constant.(type) {
	case int32:
		return v == 0
	case int64:
		return v == 0
	}
	return false
}

// propIn reports whether property d is declared among ds, or in their
// classes.
func propIn(ds []syntax.Decl, d *syntax.PropDecl) bool {
	for _, x := range ds {
		switch x := x.(type) {
		case *syntax.PropDecl:
			if x == d {
				return true
			}
		case *syntax.ClassDecl:
			if propIn(x.Members, d) {
				return true
			}
		}
	}
	return false
}
