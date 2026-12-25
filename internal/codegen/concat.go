package codegen

import (
	"slices"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// String concatenation, as kotlinc compiles string templates, String +,
// String.plus, a String's += and the toString of data classes and value
// classes: its FlattenStringConcatenationLowering collects the arguments
// of nested concatenations and toString calls, and folds the adjacent
// constants; its JvmStringConcatenationLowering makes one argument
// String.valueOf, and the others, by -Xstring-concat, StringBuilder
// appends (inline, the default below Java 9) or a call of
// StringConcatFactory (indy-with-constants, the default from 9, or indy),
// which its StringConcatGenerator emits.

// The -Xstring-concat modes (Options.StringConcat).
const (
	ConcatInline            = "inline"
	ConcatIndy              = "indy"
	ConcatIndyWithConstants = "indy-with-constants"
)

// maxConcatDepth is the number of arguments from which kotlinc appends to
// a StringBuilder in a local, in windows of as many, rather than in one
// chain of calls (its MAX_STRING_CONCAT_DEPTH).
const maxConcatDepth = 23

// maxConcatSlots is the number of parameter slots of a StringConcatFactory
// call, at which kotlinc concatenates those so far and goes on with the
// result as the next call's first argument: the factory takes at most 200.
const maxConcatSlots = 199

// concatItem is an argument of a concatenation: a constant's text, or a
// value of type t, which x computes or push pushes (as desc(t), or a value
// class's underlying value, as types.Repr).
type concatItem struct {
	isConst bool
	s       string
	x       syntax.Expr
	t       types.Type
	push    func()
}

func constItem(s string) concatItem { return concatItem{isConst: true, s: s} }

func valueItem(t types.Type, push func()) concatItem { return concatItem{t: t, push: push} }

// concatMode returns the -Xstring-concat mode of the class files: indy
// needs Java 9.
func (g *gen) concatMode() string {
	if g.shared.opts.JVMTarget < cf.Java9 {
		return ConcatInline
	}
	if m := g.shared.opts.StringConcat; m != "" {
		return m
	}
	return ConcatIndyWithConstants
}

// stringConcat generates a concatenation, x: a string template, String +
// or String.plus.
func (g *gen) stringConcat(x syntax.Expr) {
	g.concat(g.concatItems(x), false)
}

// concatItems returns the arguments of concatenation x, flattened and
// with adjacent constants folded, as kotlinc's.
func (g *gen) concatItems(x syntax.Expr) []concatItem {
	var items []concatItem
	var add func(e syntax.Expr)
	add = func(e syntax.Expr) {
		kept, _ := g.explain.of(e)
		if kept != nil && e != x {
			items = append(items, concatItem{x: e, t: e.Type()})
			return
		}
		if s, ok := concatConst(e); ok && (kept == nil || !partsShown(g, e)) {
			items = append(items, constItem(s))
			return
		}
		switch e := e.(type) {
		case *syntax.StringLit:
			for _, p := range e.Parts {
				if p.X == nil {
					items = append(items, constItem(p.Lit))
				} else {
					add(p.X)
				}
			}
			return
		case *syntax.Binary:
			if stringPlus(e) {
				add(e.X)
				add(e.Y)
				return
			}
		case *syntax.Call:
			if r := concatRecv(e); r != nil {
				add(r)
				if e.Builtin == types.StrPlus {
					add(e.Args[0])
				}
				return
			}
		}
		items = append(items, concatItem{x: e, t: e.Type()})
	}
	add(x)
	return foldConcat(items)
}

// partsShown reports whether power-assert shows a part of template e.
func partsShown(g *gen, e syntax.Expr) bool {
	l, ok := e.(*syntax.StringLit)
	return ok && slices.ContainsFunc(l.Parts, func(p syntax.TmplPart) bool {
		if p.X == nil {
			return false
		}
		shown, _ := g.explain.of(p.X)
		return shown != nil
	})
}

// foldConcat joins adjacent constants.
func foldConcat(items []concatItem) []concatItem {
	var out []concatItem
	for _, it := range items {
		if n := len(out); it.isConst && n > 0 && out[n-1].isConst {
			out[n-1].s = cf.JoinSurrogates(out[n-1].s + it.s)
			continue
		}
		out = append(out, it)
	}
	return out
}

// concatConst returns the text of e, if a constant, as a template shows
// it.
func concatConst(e syntax.Expr) (string, bool) {
	if _, ok := e.(*syntax.NullLit); ok {
		return "null", true
	}
	v, ok := constOf(e, 0)
	if !ok {
		return "", false
	}
	return constString(v, e.Type())
}

// stringPlus reports whether x is String + Any?, which concatenates.
func stringPlus(x *syntax.Binary) bool {
	return x.Op == syntax.PLUS && x.Call == nil && x.OpType == types.StringType
}

// concatRecv returns the receiver of call x if a concatenation takes it
// in place of x: String.plus's, and that of a toString() that isn't a
// super call (Any.toString, an override, or Any?.toString), whose value
// the concatenation converts.
func concatRecv(x *syntax.Call) syntax.Expr {
	m, ok := x.Fun.(*syntax.Member)
	if !ok || m.Safe || x.Invoke {
		return nil
	}
	if _, ok := m.X.(*syntax.Super); ok {
		return nil
	}
	if types.Unboxed(m.X.Type()) && x.Builtin != types.StrPlus {
		// A value class's toString-impl, whose String is concatenated,
		// as kotlinc's.
		return nil
	}
	switch {
	case x.Builtin == types.StrPlus && len(x.Args) == 1:
		return m.X
	case x.Builtin == types.ToString && len(x.Args) == 0:
		return m.X
	case x.Builtin == types.NotBuiltin && x.Sym != nil && x.Sym.Name == "toString" && len(x.Args) == 0 &&
		len(x.Sym.Params) == 0 && !x.Sym.Ext && len(x.Sym.Contexts) == 0 && x.Sym.Owner != nil &&
		x.Sym.Ret.NonNull() == types.StringType:
		return m.X
	}
	return nil
}

// concatNormal returns the type an argument of type t is concatenated
// as: a type parameter's bound for a String or primitive bound, as
// kotlinc's normalizeArgument, and Int for Byte and Short, which no
// valueOf or append takes, where plain.
func concatNormal(t types.Type, plain bool) types.Type {
	if t = types.HeldAs(t); t.IsParam() {
		if t.Param().ErasureBound().NonNull() == types.StringType {
			return types.StringType.Nullable()
		}
		return t
	}
	if plain && (t.K == types.Byte || t.K == types.Short) && !t.N {
		return types.IntType
	}
	return t
}

// pushItem pushes item it as type as.
func (g *gen) pushItem(it concatItem, as types.Type) {
	if it.x != nil {
		g.exprAs(it.x, as)
		return
	}
	it.push()
	g.coerce(it.t, as)
}

// valueString converts the value of value class type t on the stack, its
// underlying value, to a String with the class's toString-impl: "null"
// for null.
func (g *gen) valueString(t types.Type) {
	t = types.HeldAs(t)
	end := cf.NewJoin("Ljava/lang/String;")
	if t.N {
		nonNull := cf.NewLabel()
		g.code.Op(cf.DUP)
		g.code.Jump(cf.IFNONNULL, nonNull)
		g.code.Op(cf.POP)
		g.code.Sconst("null")
		g.code.Jump(cf.GOTO, end)
		g.code.Place(nonNull)
	}
	g.code.Invoke(cf.INVOKESTATIC, t.C.Name, "toString-impl", "("+desc(types.Repr(t.NonNull()))+")Ljava/lang/String;")
	g.code.Place(end)
}

// concat generates the concatenation of items. With onStack, the first
// item's value is already on the stack.
func (g *gen) concat(items []concatItem, onStack bool) {
	if !onStack {
		switch len(items) {
		case 0:
			g.code.Sconst("")
			return
		case 1:
			g.concatOne(items[0])
			return
		}
	}
	switch g.concatMode() {
	case ConcatInline:
		g.concatPlain(items, onStack)
	default:
		g.concatIndy(items, onStack)
	}
}

// concatOne converts a single item to a String: a value class with its
// toString-impl, others with String.valueOf.
func (g *gen) concatOne(it concatItem) {
	if it.isConst {
		g.code.Sconst(it.s)
		return
	}
	if types.Unboxed(it.t) {
		g.pushItem(it, it.t)
		g.valueString(it.t)
		return
	}
	t := concatNormal(it.t, true)
	if t.IsPrimitive() {
		g.pushItem(it, t)
		g.code.Invoke(cf.INVOKESTATIC, "java/lang/String", "valueOf", "("+desc(t)+")Ljava/lang/String;")
		return
	}
	if t.K == types.Unit && !t.N {
		t = types.AnyType
	}
	g.pushItem(it, t)
	g.code.Invoke(cf.INVOKESTATIC, "java/lang/String", "valueOf", "(Ljava/lang/Object;)Ljava/lang/String;")
}

// concatPlain appends items to a StringBuilder.
func (g *gen) concatPlain(items []concatItem, onStack bool) {
	sb := "java/lang/StringBuilder"
	g.code.New(sb)
	g.code.Op(cf.DUP)
	g.code.Invoke(cf.INVOKESPECIAL, sb, "<init>", "()V")
	tmp := -1
	if len(items) >= maxConcatDepth {
		tmp = g.code.AllocLocal("L" + sb + ";")
		g.code.Local(cf.ASTORE, tmp)
	}
	for i, it := range items {
		if tmp >= 0 && i%maxConcatDepth == 0 {
			if i > 0 {
				g.code.Op(cf.POP)
			}
			g.code.Local(cf.ALOAD, tmp)
		}
		if i == 0 && onStack {
			// The value below the builder: kotlinc's is computed after it.
			g.code.Op(cf.SWAP)
			g.code.Invoke(cf.INVOKEVIRTUAL, sb, "append", "("+plainAppend(it.t)+")L"+sb+";")
			continue
		}
		g.appendItem(it)
	}
	if tmp >= 0 {
		g.code.Op(cf.POP)
		g.code.Local(cf.ALOAD, tmp)
		g.code.Retire(tmp)
	}
	g.code.Invoke(cf.INVOKEVIRTUAL, sb, "toString", "()Ljava/lang/String;")
}

// plainAppend returns the descriptor of the parameter of the
// StringBuilder.append that takes a value of type t, as kotlinc picks it
// by the Kotlin type: String, a primitive, or Any? for others (a
// CharSequence or an array too).
func plainAppend(t types.Type) string {
	switch {
	case types.Unboxed(t):
		return "Ljava/lang/Object;" // the String of its toString-impl
	case t.Flex().NonNull() == types.StringType:
		return "Ljava/lang/String;"
	case t.IsPrimitive():
		return printDesc(t)
	}
	return "Ljava/lang/Object;"
}

// appendItem appends item it to the StringBuilder on the stack.
func (g *gen) appendItem(it concatItem) {
	sb := "java/lang/StringBuilder"
	if it.isConst {
		if u := cf.Units(it.s); len(u) == 1 {
			g.code.Iconst(int32(u[0])) // append(C), as kotlinc's
			g.code.Invoke(cf.INVOKEVIRTUAL, sb, "append", "(C)L"+sb+";")
			return
		}
		g.code.Sconst(it.s)
		g.code.Invoke(cf.INVOKEVIRTUAL, sb, "append", "(Ljava/lang/String;)L"+sb+";")
		return
	}
	if types.Unboxed(it.t) {
		g.pushItem(it, it.t)
		g.valueString(it.t)
		g.code.Invoke(cf.INVOKEVIRTUAL, sb, "append", "(Ljava/lang/Object;)L"+sb+";")
		return
	}
	t := concatNormal(it.t, true)
	d := plainAppend(t)
	switch {
	case t.K == types.Unit && !t.N:
		t = types.AnyType
	case d != "Ljava/lang/Object;" && !t.IsPrimitive():
		t = types.StringType.Nullable()
	}
	g.pushItem(it, t)
	g.code.Invoke(cf.INVOKEVIRTUAL, sb, "append", "("+d+")L"+sb+";")
}

// An indyItem is a parameter of a StringConcatFactory call, a constant
// in its recipe or one of its constants (the bootstrap method's
// arguments), as kotlinc's StringConcatGenerator.Item.
type indyItem struct {
	kind int
	s    string // a constant's text
	desc string // a parameter's
}

const (
	indyParam = iota
	indyConst
	indyInlined
)

// concatIndy concatenates items with StringConcatFactory.
func (g *gen) concatIndy(items []concatItem, onStack bool) {
	withConsts := g.concatMode() == ConcatIndyWithConstants
	var params []*indyItem
	slots, flushed := 0, false
	param := func(d string) {
		flushed = false
		params = append(params, &indyItem{kind: indyParam, desc: d})
		slots += size(descType(d))
		if slots >= maxConcatSlots {
			g.indyCall(params, withConsts)
			params = []*indyItem{{kind: indyParam, desc: "Ljava/lang/String;"}}
			slots, flushed = 1, true
		}
	}
	for i, it := range items {
		switch {
		case i == 0 && onStack:
			param(desc(it.t))
		case it.isConst && withConsts:
			flushed = false
			kind := indyInlined
			if strings.ContainsAny(it.s, "\x01\x02") {
				kind = indyConst // in the recipe's place, \u0002
			}
			params = append(params, &indyItem{kind: kind, s: it.s})
		case it.isConst:
			g.code.Sconst(it.s)
			param("Ljava/lang/String;")
		default:
			param(g.pushIndy(it))
		}
	}
	if !flushed {
		g.indyCall(params, withConsts)
	}
}

// descType returns a type of descriptor d's size.
func descType(d string) types.Type {
	if d == "J" || d == "D" {
		return types.LongType
	}
	return types.IntType
}

// pushIndy pushes item it as a StringConcatFactory call takes it, and
// returns its descriptor: the value's own JVM type, as kotlinc's, with a
// value class's toString-impl, kotlin.Unit for Unit, and a generic
// call's value as its function returns it.
func (g *gen) pushIndy(it concatItem) string {
	t := it.t
	switch {
	case types.Unboxed(t):
		g.pushItem(it, t)
		g.valueString(t)
		return "Ljava/lang/String;"
	case t.K == types.Unit && !t.N:
		g.pushItem(it, types.AnyType)
		return "Lkotlin/Unit;"
	}
	if c := genericCall(it.x); c != nil {
		// A generic function's value, as it returns it: kotlinc doesn't
		// cast or unbox it.
		if boxedResult(c, types.AnyType.Nullable()) {
			g.exprAs(c, t.Nullable())
		} else {
			g.exprAs(it.x, t)
			if t.IsPrimitive() {
				g.box(t)
			}
		}
		return desc(types.Erase(types.JVMRet(c.Sym)))
	}
	if m, ok := it.x.(*syntax.Member); ok {
		if d := genericGetter(m); d != "" {
			// A generic property's value, as its getter returns it.
			g.exprAs(m, t)
			if t.IsPrimitive() {
				g.box(t)
			}
			return d
		}
	}
	t = concatNormal(t, false)
	g.pushItem(it, t)
	return desc(types.Erase(t))
}

// genericGetter returns the descriptor of the result of the getter that
// x calls, if a type parameter's, which it returns as a reference.
func genericGetter(x *syntax.Member) string {
	if x.Safe || x.Call != nil || x.Object != nil {
		return ""
	}
	if _, ok := x.X.(*syntax.Super); ok {
		return ""
	}
	var t types.Type
	switch f := x.Getter; {
	case f != nil && !f.Ext && !f.Static && !f.Impl && f.Ret.IsParam():
		t = types.JVMRet(f)
	case f == nil && x.Prop != nil && x.Prop.Owner != nil && types.GetterType(x.Prop).IsParam():
		t = types.GetterType(x.Prop)
	default:
		return ""
	}
	if d := desc(types.Erase(t)); d[0] == 'L' || d[0] == '[' {
		return d
	}
	return ""
}

// genericCall returns x, or the call of index x, if a call of a function
// whose result is a type parameter's, which the JVM method returns as a
// reference.
func genericCall(x syntax.Expr) *syntax.Call {
	if i, ok := x.(*syntax.Index); ok {
		x = i.Call
	}
	c, ok := x.(*syntax.Call)
	if !ok || c == nil || c.Sym == nil || c.Ctor != nil || c.Builtin != types.NotBuiltin || c.SAM || !c.Sym.Ret.IsParam() || types.HeldAs(c.Sym.Ret).IsPrimitive() {
		return nil
	}
	if m, ok := c.Fun.(*syntax.Member); ok && m.Safe {
		return nil
	}
	if d := desc(types.Erase(types.JVMRet(c.Sym))); d[0] != 'L' && d[0] != '[' {
		return nil
	}
	return c
}

// indyCall emits the StringConcatFactory call of params.
func (g *gen) indyCall(params []*indyItem, withConsts bool) {
	p := g.code.Pool()
	var sb strings.Builder
	sb.WriteByte('(')
	for _, it := range params {
		if it.kind == indyParam {
			sb.WriteString(it.desc)
		}
	}
	sb.WriteString(")Ljava/lang/String;")
	site := sb.String()
	const factory = "java/lang/invoke/StringConcatFactory"
	if !withConsts {
		bsm := p.Bootstrap(p.MethodHandle(cf.RefInvokeStatic, p.Method(factory, "makeConcat",
			"(Ljava/lang/invoke/MethodHandles$Lookup;Ljava/lang/String;Ljava/lang/invoke/MethodType;)Ljava/lang/invoke/CallSite;")))
		g.code.InvokeDynamic(bsm, "makeConcat", site)
		return
	}
	items := fitRecipe(params)
	var recipe strings.Builder
	for _, it := range items {
		switch it.kind {
		case indyParam:
			recipe.WriteByte(1)
		case indyConst:
			recipe.WriteByte(2)
		default:
			recipe.WriteString(it.s)
		}
	}
	args := []uint16{p.String(recipe.String())}
	for _, it := range items {
		if it.kind == indyConst {
			args = append(args, p.String(it.s))
		}
	}
	bsm := p.Bootstrap(p.MethodHandle(cf.RefInvokeStatic, p.Method(factory, "makeConcatWithConstants",
		"(Ljava/lang/invoke/MethodHandles$Lookup;Ljava/lang/String;Ljava/lang/invoke/MethodType;Ljava/lang/String;[Ljava/lang/Object;)Ljava/lang/invoke/CallSite;")),
		args...)
	g.code.InvokeDynamic(bsm, "makeConcatWithConstants", site)
}

// fitRecipe returns the items of a call whose constants fit in constant
// pool strings, as kotlinc's fitRestrictions: a longer constant becomes
// constants of its parts, and while the recipe is too long the longest
// constant inlined in it becomes a constant.
func fitRecipe(items []*indyItem) []*indyItem {
	var out []*indyItem
	for _, it := range items {
		if it.kind == indyParam || cf.ModifiedUTF8Len(it.s) <= cf.MaxStringConstant {
			out = append(out, it)
			continue
		}
		for _, part := range cf.SplitString(it.s) {
			out = append(out, &indyItem{kind: indyConst, s: part})
		}
	}
	recipeLen := func() int {
		n := 0
		for _, it := range out {
			if it.kind == indyInlined {
				n += cf.ModifiedUTF8Len(it.s)
			} else {
				n++
			}
		}
		return n
	}
	for recipeLen() > cf.MaxStringConstant {
		var longest *indyItem
		for _, it := range items {
			if it.kind == indyInlined && (longest == nil || cf.ModifiedUTF8Len(it.s) > cf.ModifiedUTF8Len(longest.s)) {
				longest = it
			}
		}
		if longest == nil {
			break
		}
		longest.kind = indyConst
	}
	return out
}
