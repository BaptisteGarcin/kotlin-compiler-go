package codegen

import (
	"fmt"
	"slices"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// boxClass returns the class that boxes primitives of kind k, and "" if
// k isn't primitive.
func boxClass(k types.Kind) string { return types.PrimOf(k).Box }

func (g *gen) box(t types.Type) {
	t = types.HeldAs(t)
	c := boxClass(t.K)
	g.code.Invoke(cf.INVOKESTATIC, c, "valueOf", "("+desc(t.NonNull())+")L"+c+";")
}

func (g *gen) unbox(t types.Type) {
	t = types.HeldAs(t)
	p := types.PrimOf(t.K)
	g.code.Invoke(cf.INVOKEVIRTUAL, p.Box, p.Unbox, "()"+desc(t.NonNull()))
}

// coerce converts the value on the stack from type from to type to.
// The checker guarantees from is assignable to to, a smart cast of it,
// or a numeric type that widens to it.
func (g *gen) coerce(from, to types.Type) {
	from, to = types.HeldAs(from), types.HeldAs(to)
	if from.K == types.Nothing && !from.N {
		// A call that returns Nothing never returns: on the JVM it has a
		// result, a java.lang.Void, but the code after it is unreachable.
		if g.code.Reachable() {
			g.nothingValue(false)
		}
		return
	}
	if from.K == types.Null && to.K != types.Null && size(to) > 0 && g.code.Reachable() && g.code.StackTop().Tag() == cf.VObject {
		// A generic call's result inferred as Nothing?: the erased value,
		// null, needs to's class.
		if d := desc(to); d != objectDesc && !to.IsPrimitive() {
			g.code.Checkcast(className(d))
		}
		return
	}
	if to.K == types.Null && g.code.Reachable() {
		// A Nothing? value, null, as a java.lang.Void: a parameter of
		// type Nothing? is one.
		if top := g.code.StackTop(); top.Tag() == cf.VObject && top.Class() != "java/lang/Void" {
			g.code.Checkcast("java/lang/Void")
		}
	}
	if from == to || from.K == types.Null || from.K == types.Invalid {
		return
	}
	if from.K == types.Unit && size(to) > 0 {
		// Unit as a value, as a generic call's argument: kotlin.Unit.
		if g.shared.opts.Stdlib {
			g.code.FieldInsn(cf.GETSTATIC, "kotlin/Unit", "INSTANCE", "Lkotlin/Unit;")
		} else {
			g.code.Op(cf.ACONST_NULL)
		}
		return
	}
	if to.K == types.Unit {
		g.pop(from)
		return
	}
	if to.K == types.Nothing {
		// A generic call inferred to return Nothing, as run { throw e }:
		// its erased result is never produced.
		g.pop(from)
		g.nothingValue(false)
		return
	}
	if types.Unboxed(from) || types.Unboxed(to) {
		g.coerceValue(from, to)
		return
	}
	if from.IsParam() {
		// The value has from's erasure, which may be wider than to.
		if to.IsParam() {
			to = types.Erase(to)
		}
		g.castErased(types.Erase(from), to)
		return
	}
	if from.IsArray() && to.IsArray() && from.HasParams() {
		// An Array<T> is an array of T's erasure: Object[] for Array<Int>.
		if d := desc(to); d != desc(from) {
			g.code.Checkcast(d)
		}
		return
	}
	fp, tp := from.IsPrimitive(), to.IsPrimitive()
	switch {
	case fp && tp:
		g.convert(from, to)
	case fp:
		g.box(from)
	case tp:
		if boxClass(from.K) != "" {
			g.unbox(from)
			g.coerce(from.NonNull(), to) // Int! to Long
		}
	default:
		g.castToSuper(from, to)
	}
}

// castToSuper casts the value on the stack, of type from, to a class or
// interface type to that it is a subtype of, as kotlinc does where a
// value is used as another type: the verifier then takes the value as
// that class without loading the two to compare them, so the code still
// verifies against a version of the value's class that no longer extends
// it, and fails only where it runs. R8 checks the types where branches
// join, as the verifier doesn't for interfaces: without the cast, the
// result of if (b) c else Impl() for an interface Impl implements, and
// which R8's library classes lack, doesn't type check, and R8 makes the
// method throw. A value is cast to an interface only if it is of a class
// known to implement it: a lambda's class may implement only its
// function type.
func (g *gen) castToSuper(from, to types.Type) {
	if to.K != types.Class || to.C == nil || !g.code.Reachable() {
		return
	}
	d := desc(to)
	if d[0] != 'L' || d == objectDesc {
		return
	}
	top := g.code.StackTop()
	if top.Tag() != cf.VObject || top.Class() == className(d) {
		return
	}
	if to.C.Interface && (from.K != types.Class || from.C == nil || from.C.Interface || top.Class() != className(desc(from)) || !from.C.IsSubclassOf(to.C)) {
		return
	}
	g.code.Checkcast(className(d))
}

// castErased converts a value read as the erasure of a type parameter to
// type to: a cast to its class, then unboxing for primitives.
func (g *gen) castErased(erased, to types.Type) {
	to = types.HeldAs(to)
	if to.K == types.Nothing || to.K == types.Null || to.K == types.Any {
		return
	}
	if types.IsValue(to) {
		g.castBox(erased, to)
		if types.Unboxed(to) {
			g.unboxValue(to)
		}
		return
	}
	ref := to.Nullable()
	if !g.code.Reachable() {
		g.castErasedOps(erased, to, ref)
		return
	}
	top := g.code.StackTop()
	at := g.code.Pos()
	g.castErasedOps(erased, to, ref)
	if end := g.code.Pos(); end > at {
		g.erasedCast = erasedCast{g.code, at, end, top, erased}
	}
}

func (g *gen) castErasedOps(erased, to, ref types.Type) {
	if to.IsPrimitive() && desc(ref) != desc(erased) {
		// As kotlinc: a Long read as an Int? is unboxed by Number.intValue.
		switch to.K {
		case types.Bool, types.Char:
			g.code.Checkcast(boxClass(to.K))
			g.unbox(to)
		default:
			d := desc(to)
			if desc(erased) != "Ljava/lang/Number;" {
				g.code.Checkcast("java/lang/Number")
			}
			g.code.Invoke(cf.INVOKEVIRTUAL, "java/lang/Number", types.PrimOf(to.K).Unbox, "()"+d)
		}
		return
	}
	if d := desc(ref); d != desc(erased) && g.code.Reachable() {
		g.code.Checkcast(className(d))
	}
	if to.IsPrimitive() {
		g.unbox(to)
	}
}

// erasedCast is the checkcast and the unboxing that castErased emitted
// from offset at to end of code, of a value of type top on the stack, the
// erasure erased.
type erasedCast struct {
	code    *cf.Code
	at, end int
	top     cf.VType
	erased  types.Type
}

// uncastErased removes the checkcast and the unboxing of a generic call's
// result or another erased value if they are the last instructions:
// kotlinc casts and unboxes the value only where it is used. It returns
// the erasure the value is left as, or false.
func (g *gen) uncastErased() (types.Type, bool) {
	e := g.erasedCast
	if e.code != g.code || !g.code.Uncast(e.at, e.end, e.top) {
		return types.Type{}, false
	}
	g.erasedCast = erasedCast{}
	return e.erased, true
}

// exprAs generates x and converts it to type t.
func (g *gen) exprAs(x syntax.Expr, t types.Type) {
	if x.Type().P && checked(t) && x != g.javaArg {
		// A platform value used as a non-null type is checked in each
		// branch, where it has its own text, as with kotlinc.
		switch x := x.(type) {
		case *syntax.If:
			g.ifValue(x, t)
			return
		case *syntax.When:
			g.when(x, t, true)
			return
		}
	}
	if c, ok := x.(*syntax.Call); ok && boxedResult(c, t) {
		// The boxed value of a generic call, used as a boxed value, isn't
		// unboxed: it may be null after an unchecked cast, as kotlinc.
		xt := c.T
		c.T = xt.Nullable()
		defer func() { c.T = xt }()
	}
	g.expr(x)
	g.checkPlatform(x, t)
	g.coerce(x.Type(), t)
}

// boxedResult reports whether call x returns a primitive, as the value of
// its function's type parameter, which is boxed on the JVM, used as t, a
// reference: uncheckedCastNull<Int>() as an Int?.
func boxedResult(x *syntax.Call, t types.Type) bool {
	f := x.Sym
	if f == nil || x.Ctor != nil || x.Builtin != 0 || x.Invoke || x.SAM || !x.T.IsPrimitive() || t.IsPrimitive() || size(t) == 0 {
		return false
	}
	if m, ok := x.Fun.(*syntax.Member); ok && m.Safe {
		return false
	}
	return f.Ret.IsParam() && desc(types.JVMRet(f))[0] == 'L'
}

// coerceRecv is coerce for the receiver of an extension: an extension of
// Unit, Unit.f(), takes kotlin.Unit, which a Unit expression doesn't leave.
func (g *gen) coerceRecv(from, to types.Type) {
	if from.K == types.Unit && to.K == types.Unit && !to.N {
		g.code.FieldInsn(cf.GETSTATIC, "kotlin/Unit", "INSTANCE", "Lkotlin/Unit;")
		return
	}
	g.coerce(from, to)
}

// ifValue generates an if expression, leaving its value as type t.
func (g *gen) ifValue(x *syntax.If, t types.Type) {
	els, end := cf.NewLabel(), join(t)
	g.cond(x.Cond, els, false)
	g.grouped(x.Groups, g.siteKey(x.P, "if", 0), func() { g.block(x.Then, t, true) })
	g.code.Jump(cf.GOTO, end)
	g.code.Place(els)
	g.grouped(x.Groups, g.siteKey(x.P, "if", 1), func() { g.block(x.Else, t, true) })
	g.code.Place(end)
}

// expr generates x, leaving a value of type x.Type() on the stack
// (nothing for Unit and Nothing).
func (g *gen) expr(x syntax.Expr) {
	if g.explain != nil && g.explained != x {
		if e, i := g.explain.of(x); e != nil {
			g.explainedExpr(x, e, i)
			return
		}
	}
	g.explained = nil
	switch x := x.(type) {
	case *syntax.Ident:
		g.ident(x)
	case *syntax.This:
		if x.Obj != nil {
			g.objectRef(x.Obj) // in a class's header
			return
		}
		if x.Recv != nil {
			if x.Recv.Type.K == types.Unit && !x.Recv.Type.N && !x.Cast {
				return // a Unit value is nothing on the stack
			}
			// A lambda's receiver, its first parameter.
			g.loadStorage(x.Recv)
			if x.Cast {
				g.smartCast(x.Recv.Type, x.T)
			} else {
				g.coerce(x.Recv.Type, x.T)
			}
			return
		}
		g.loadThis()
		if x.Cast {
			g.smartCast(g.thisClass().This(), x.T)
		}
	case *syntax.Is:
		g.expr(x.X)
		g.instanceOf(x.X.Type(), x.Target)
		if x.Not {
			g.code.Iconst(1)
			g.code.Op(cf.IXOR)
		}
	case *syntax.As:
		g.as(x)
	case *syntax.Try:
		g.try(x, x.T, true)
	case *syntax.Lambda:
		g.refReceiver(x)
		if x.Inline && x.Template && !g.regenerates() {
			// Passed as an object to the template it would be inlined
			// into. The AST may be shared with other files' copies of an
			// inline function: see inlineMu.
			g.lockInline()
			x.Inline = false
			g.lambda(x)
			x.Inline = true
			g.unlockInline()
			return
		}
		if x.Inline {
			// Inlined where the function invokes it: the argument is unused.
			g.code.Op(cf.ACONST_NULL)
			return
		}
		g.lambda(x)
	case *syntax.IntLit:
		g.intLit(x)
	case *syntax.DoubleLit:
		g.code.Dconst(x.Val)
	case *syntax.FloatLit:
		g.code.Fconst(x.Val)
	case *syntax.CharLit:
		g.code.Iconst(int32(x.Val))
	case *syntax.BoolLit:
		if x.Val {
			g.code.Iconst(1)
		} else {
			g.code.Iconst(0)
		}
	case *syntax.NullLit:
		g.code.Op(cf.ACONST_NULL)
	case *syntax.StringLit:
		g.stringLit(x)
	case *syntax.Checked:
		if x.Delegate != nil {
			g.loadDelegate(x.Delegate)
			break
		}
		if x.SAM != nil {
			g.samWrap(x)
			break
		}
		g.expr(x.X)
		if from := x.X.Type(); from.K == types.TypeParam && x.T.K != types.TypeParam {
			g.coerce(from, x.T) // T : Int as an Int: see builtinBound
		}
	case *syntax.Unary:
		if x.Call != nil {
			g.call(x.Call) // an operator function
			return
		}
		if v, ok := literalUnaryLong(x); ok {
			g.code.Lconst(v) // val n: Long = -(1 shl 31), computed as Ints
			return
		}
		switch x.Op {
		case syntax.MINUS:
			g.operandAs(x.X, x.T)
			g.code.Op(negOp(x.T))
		case syntax.PLUS:
			g.operandAs(x.X, x.T)
		case syntax.INC, syntax.DEC:
			if n := len(x.Stmts); n > 0 {
				// x = x.inc(), then the value.
				g.stmts(x.Stmts[:n-1])
				g.expr(x.Stmts[n-1].(*syntax.ExprStmt).X)
				break
			}
			g.incDecValue(x)
		default:
			g.boolValue(x)
		}
	case *syntax.Binary:
		g.binary(x)
	case *syntax.Member:
		g.member(x)
	case *syntax.ClassLit:
		g.classLit(x)
	case *syntax.Call:
		if n := len(x.Stmts); n > 0 {
			// r?.(f)(b): val t = r; if (t != null) (f)(t, b) else null.
			g.stmts(x.Stmts[:n-1])
			g.expr(x.Stmts[n-1].(*syntax.ExprStmt).X)
			break
		}
		g.call(x)
	case *syntax.Index:
		g.call(x.Call)
	case *syntax.NotNull:
		g.notNull(x)
	case *syntax.If:
		g.ifValue(x, x.T)
	case *syntax.When:
		g.when(x, x.T, true)
	case *syntax.Jump:
		g.jump(x)
	case *syntax.PropRef:
		g.propRef(x)
	case *syntax.ObjectExpr:
		g.objectExpr(x)
	default:
		panic(fmt.Sprintf("unsupported expression %T", x))
	}
}

func (g *gen) ident(x *syntax.Ident) {
	if x.Unit {
		return // a Unit value is nothing on the stack
	}
	if x.Call != nil {
		g.call(x.Call) // a property with context parameters: getP()
		return
	}
	if l, _ := g.forwarded(x); l != nil {
		// An inlined lambda passed on to an inline function, which
		// inlines it: the argument is unused.
		g.code.Op(cf.ACONST_NULL)
		return
	}
	if g.passedOn[x] {
		g.code.Op(cf.ACONST_NULL) // the copy reads the parameter itself: see passedOnArg
		return
	}
	if x.Object != nil {
		g.objectRef(x.Object)
		return
	}
	if x.Member != nil {
		// A member of this's smart-cast type.
		g.member(x.Member)
		return
	}
	if f := x.Getter; f != nil {
		// A property inherited from a Java or Kotlin class.
		g.loadThis()
		g.composeArgs(f, nil, nil)
		g.invokeJava(f, g.thisClass().This())
		g.coerce(types.JVMRet(f), x.T)
		return
	}
	sym := x.Sym
	if sym.Delegate != nil {
		// A local delegated property: its delegate's getValue.
		get := sym.Decl.(*syntax.VarStmt).Get
		g.expr(get)
		g.coerce(get.T, x.T)
		return
	}
	switch sym.Kind {
	case types.Local, types.Param:
		if sym.Type.K == types.Unit && !sym.Type.N && !sym.Boxed() {
			break // a Unit value is nothing on the stack: it of a Flow<Unit>'s collect { }
		}
		g.loadStorage(sym)
		if sym.Boxed() {
			g.boxIndex(sym)
			g.boxGet(sym)
		}
		g.lateinit(sym)
	case types.Global:
		g.global(sym)
	case types.Static:
		if sym.Constant != nil {
			// A Java constant, which kotlinc inlines as javac does.
			g.pushConst(sym.Constant, sym.Type)
			break
		}
		if g.enumEntryThis(sym.Owner, sym.Name) {
			break
		}
		g.code.FieldInsn(cf.GETSTATIC, sym.Owner.Name, sym.Name, desc(sym.Type))
	case types.BackingField:
		if sym.OuterOf != nil {
			// In a local class or an object in the accessor: the
			// accessor's this, which the class captured.
			g.loadStorage(sym.OuterOf)
			g.outerField(sym.Prop, false)
			break
		}
		if g.fieldElsewhere(sym.Prop) {
			g.loadThis()
			g.outerField(sym.Prop, false)
			break
		}
		g.backingField(sym.Prop, true)
	case types.Prop:
		if sym.Const {
			g.constProp(sym)
			break
		}
		if sym.StaticField() && g.directGet(sym) {
			g.staticField(cf.GETSTATIC, sym)
			g.lateinit(sym)
			g.coerce(types.FieldType(sym), sym.Type)
			break
		}
		g.loadThis()
		if t := g.thisClass(); sym.Owner.Value && t == sym.Owner && types.Unboxed(t.This()) {
			g.valueGet(sym)
		} else if g.directGet(sym) {
			g.code.FieldInsn(cf.GETFIELD, sym.Owner.Name, sym.Name, desc(types.FieldType(sym)))
			g.lateinit(sym)
			g.coerce(types.FieldType(sym), sym.Type)
		} else if t := g.thisClass(); sym.Getter != nil && g.thisUnboxed() && g.inheritedImplGet(sym.Getter, t.This()) {
			// An interface's property, of which the value class has a
			// static method.
		} else {
			g.boxThis() // a value class's, for an inherited property
			g.getProp(g.thisClass(), sym)
		}
	}
	if x.Cast {
		g.smartCast(sym.Type, x.T)
		return
	}
	g.coerce(sym.Type, x.T) // smart cast from T? to T
}

// smartCast converts a value read as type from to the type a smart cast
// gives it, of another class: a cast, and unboxing for a primitive.
func (g *gen) smartCast(from, to types.Type) {
	if types.Unboxed(to) {
		if !types.Unboxed(from) {
			g.castBox(from, to)
			g.unboxValue(to)
		}
		return
	}
	if to.IsPrimitive() {
		if from.IsPrimitive() {
			g.coerce(from, to)
			return
		}
		if box := boxClass(to.K); desc(from) != "L"+box+";" {
			g.code.Checkcast(box)
		}
		g.unbox(to)
		return
	}
	if d := desc(to.Nullable()); d != desc(from) {
		g.code.Checkcast(className(d))
	}
}

// instanceClass returns the class that values of type t, not a type
// parameter, are instances of on the JVM: a box class for primitives.
func instanceClass(t types.Type) string {
	if c := boxClass(t.K); c != "" {
		return c
	}
	if types.IsValue(types.HeldAs(t)) || t.K == types.Unit {
		return types.ClassName(t)
	}
	return className(desc(t.Nullable()))
}

// instanceOf replaces the value on the stack, of type from, with whether
// it is an instance of t, 1 or 0. For a nullable t, null is one.
func (g *gen) instanceOf(from, t types.Type) {
	from, t = types.HeldAs(from), g.reify(t)
	switch {
	case from.IsPrimitive():
		g.box(from)
	case types.Unboxed(from):
		g.boxValue(from)
	case from.K == types.Unit:
		g.coerce(from, types.AnyType) // kotlin.Unit
	}
	cls := instanceClass(t)
	if g.reifiedParam(t) {
		// The copies check the type argument, null included.
		g.reifiedMarker(t, reifiedIs)
		g.code.InstanceOf(cls)
		return
	}
	if !types.MayBeNull(t) {
		g.isInstance(t, cls)
		return
	}
	notNull, end := cf.NewLabel(), cf.NewLabel()
	g.code.Op(cf.DUP)
	g.code.Jump(cf.IFNONNULL, notNull)
	g.code.Op(cf.POP)
	g.code.Iconst(1)
	g.code.Jump(cf.GOTO, end)
	g.code.Place(notNull)
	g.isInstance(t, cls)
	g.code.Place(end)
}

// mutableIntrinsics are the names TypeIntrinsics' functions give the
// mutable collection types: isMutableList and asMutableList check that a
// List isn't a read-only Kotlin one, which is a KMappedMarker but not a
// KMutableList.
var mutableIntrinsics = map[string]string{
	"kotlin/collections/MutableIterable":         "MutableIterable",
	"kotlin/collections/MutableCollection":       "MutableCollection",
	"kotlin/collections/MutableList":             "MutableList",
	"kotlin/collections/MutableSet":              "MutableSet",
	"kotlin/collections/MutableMap":              "MutableMap",
	"kotlin/collections/MutableMap.MutableEntry": "MutableMapEntry",
	"kotlin/collections/MutableIterator":         "MutableIterator",
	"kotlin/collections/MutableListIterator":     "MutableListIterator",
}

// mutableIntrinsic returns TypeIntrinsics' name for t if it is a
// mutable collection type, or "".
func mutableIntrinsic(t types.Type) string {
	if t.K != types.Class || t.C.ReadOnly == nil {
		return ""
	}
	return mutableIntrinsics[t.C.KotlinName]
}

// isInstance replaces the object on the stack with whether it is an
// instance of t, whose JVM class is cls.
func (g *gen) isInstance(t types.Type, cls string) {
	if m := mutableIntrinsic(t); m != "" {
		g.code.Invoke(cf.INVOKESTATIC, "kotlin/jvm/internal/TypeIntrinsics", "is"+m, "(Ljava/lang/Object;)Z")
		return
	}
	if n, ok := functionArity(t); ok {
		g.code.Iconst(int32(n))
		g.code.Invoke(cf.INVOKESTATIC, "kotlin/jvm/internal/TypeIntrinsics", "isFunctionOfArity", "(Ljava/lang/Object;I)Z")
		return
	}
	if t.IsSuspendFunc() {
		// As with kotlinc, a SuspendFunction whose arity counts the
		// continuation.
		no, end := cf.NewLabel(), cf.NewLabel()
		g.code.Op(cf.DUP)
		g.code.InstanceOf("kotlin/coroutines/jvm/internal/SuspendFunction")
		g.code.Jump(cf.IFEQ, no)
		g.code.Iconst(int32(t.A.Len()))
		g.code.Invoke(cf.INVOKESTATIC, "kotlin/jvm/internal/TypeIntrinsics", "isFunctionOfArity", "(Ljava/lang/Object;I)Z")
		g.code.Jump(cf.GOTO, end)
		g.code.Place(no)
		g.code.Op(cf.POP)
		g.code.Iconst(0)
		g.code.Place(end)
		return
	}
	g.code.InstanceOf(cls)
}

// functionArity returns the number of parameters of a function type of
// the standard library's, of a composable one's JVM type. As with
// kotlinc, TypeIntrinsics checks and casts to it, comparing a
// FunctionBase's arity too.
func functionArity(t types.Type) (int, bool) {
	if t.K != types.Class || !t.C.Func || t.C.Suspend || !strings.HasPrefix(t.C.Name, types.KotlinFunctionPackage) {
		return 0, false
	}
	n := len(t.C.TypeParams) - 1
	if t.C.Composable {
		// Its JVM type's: with the Composer and the change flags.
		return n + 1 + types.ChangedInts(n+1), true
	}
	return n, true
}

// as generates x as T and x as? T. A cast to a non-null type throws a
// NullPointerException for null, as with kotlinc. A cast to a type
// parameter is unchecked: it casts to the parameter's erasure.
func (g *gen) as(x *syntax.As) {
	from, to := x.X.Type(), g.reify(x.Target)
	if held := types.HeldAs(x.Target); x.Target.IsParam() && (held.IsPrimitive() || types.Unboxed(held)) && !x.Safe {
		// To T : Int, whose box is unboxed after the cast.
		defer g.unboxHeld(held)
	}
	switch {
	case x.Target.IsParam() && to.IsPrimitive():
		// In a copy of an inline function, where values of type T are
		// boxed, as in seed as T with T Int.
		to = to.Nullable()
	case x.Target.IsParam() && !to.IsParam() && types.Unboxed(to):
		to = types.Boxed(to) // a value class's, boxed too
	}
	g.expr(x.X)
	if from.K == types.Unit {
		g.coerce(from, types.AnyType) // kotlin.Unit
		from = types.AnyType
	}
	if g.castChecks(x, from, to) {
		g.checkCastNotNull(to)
		if nn := from.NonNull(); from.IsPrimitive() || !nn.IsPrimitive() {
			from = nn
		}
		// Else a platform value, as a Java generic's Boolean!, which is
		// still its box.
	}
	if from.IsPrimitive() {
		if from == to {
			g.coerce(from, x.T) // boxed for as?
			return
		}
		g.box(from)
		from = from.Nullable()
	}
	if types.Unboxed(from) {
		if from == to {
			g.coerce(from, x.T)
			return
		}
		g.boxValue(from)
		from = types.AnyType
		if types.MayBeNull(x.X.Type()) {
			from = from.Nullable()
		}
	}
	if g.reifiedParam(to) && x.Safe && g.lam != nil && g.lam.class {
		// In a lambda's class, which copiers copy with the type argument
		// in place of the marked operations' classes: an instanceof and
		// a cast, as as? to a class is.
		ok, end := cf.NewLabel(), join(boxedType(x.T))
		nn := to
		nn.N = false
		g.code.Op(cf.DUP)
		g.reifiedMarker(nn, reifiedIs)
		g.code.InstanceOf(instanceClass(to))
		g.code.Jump(cf.IFNE, ok)
		g.code.Op(cf.POP)
		g.code.Op(cf.ACONST_NULL)
		g.code.Jump(cf.GOTO, end)
		g.code.Place(ok)
		g.reifiedMarker(nn, reifiedAs)
		g.code.Checkcast(instanceClass(to))
		g.code.Place(end)
		if types.Unboxed(x.T) {
			g.unboxValue(x.T)
		}
		return
	}
	if g.reifiedParam(to) {
		// The copies cast to the type argument, safely for as?.
		kind := reifiedAs
		if x.Safe {
			kind = reifiedSafeAs
		}
		g.reifiedMarker(to, kind)
		g.code.Checkcast(instanceClass(to))
		if x.Safe && types.Unboxed(x.T) {
			g.unboxValue(x.T)
		}
		return
	}
	if to.IsParam() && (!x.Safe || desc(to) == objectDesc) {
		if d := types.BoxedDesc(to); d != desc(from) {
			g.code.Checkcast(className(d))
		}
		return
	}
	cls := instanceClass(to) // as? T checks T's erasure, as kotlinc
	if x.Safe {
		// The box or null, which an unboxed value class's value unboxes
		// after.
		ok, end := cf.NewLabel(), join(x.T)
		if types.Unboxed(x.T) {
			end = join(types.Boxed(x.T))
		}
		g.code.Op(cf.DUP)
		g.isInstance(to, cls)
		g.code.Jump(cf.IFNE, ok)
		g.code.Op(cf.POP)
		g.code.Op(cf.ACONST_NULL)
		g.code.Jump(cf.GOTO, end)
		g.code.Place(ok)
		g.code.Checkcast(cls)
		g.code.Place(end)
		if types.Unboxed(x.T) {
			g.unboxValue(x.T)
		}
		return
	}
	if m := mutableIntrinsic(to); m != "" {
		g.code.Invoke(cf.INVOKESTATIC, "kotlin/jvm/internal/TypeIntrinsics", "as"+m, "(Ljava/lang/Object;)L"+cls+";")
	} else if n, ok := functionArity(to); ok {
		g.code.Iconst(int32(n))
		g.code.Invoke(cf.INVOKESTATIC, "kotlin/jvm/internal/TypeIntrinsics", "beforeCheckcastToFunctionOfArity", "(Ljava/lang/Object;I)Ljava/lang/Object;")
		g.code.Checkcast(cls)
	} else if to.K != types.Any && cls != className(desc(from)) {
		g.code.Checkcast(cls)
	}
	switch {
	case to.IsPrimitive():
		g.unbox(to)
	case types.Unboxed(to):
		g.unboxValue(to)
	case x.T.K == types.Unit:
		g.code.Op(cf.POP) // x as Unit, which has no value
	}
}

// kotlinName returns a type's name as kotlinc writes it in messages:
// kotlin.Int, java.util.ArrayList<kotlin.String>.
func kotlinName(t types.Type) string {
	var s string
	switch t.K {
	case types.Int, types.Long, types.Double, types.Char, types.Float, types.Byte, types.Short,
		types.String, types.Any, types.Unit, types.Nothing:
		s = "kotlin." + t.NonNull().String()
	case types.Bool:
		s = "kotlin.Boolean"
	case types.Class:
		name := t.C.KotlinName
		switch {
		case t.IsSuspendFunc():
			name = fmt.Sprintf("kotlin/coroutines/SuspendFunction%d", t.A.Len()-1)
		case t.IsFunc():
			name = fmt.Sprintf("kotlin/Function%d", t.A.Len()-1)
		case name == "":
			name = t.C.Name
			if k, ok := kotlinOfJava[name]; ok {
				name = k // kotlin.CharSequence
			}
		}
		s = strings.NewReplacer("/", ".", "$", ".").Replace(name)
		if t.IsExtFunc() {
			s = "@[ExtensionFunctionType] " + s
		}
		if t.A != nil {
			args := make([]string, len(t.A.List))
			for i, a := range t.A.List {
				switch a.V {
				case types.Star:
					args[i] = "*"
				case types.In:
					args[i] = "in " + kotlinName(a.T)
				case types.Out:
					args[i] = "out " + kotlinName(a.T)
				default:
					args[i] = kotlinName(a.T)
				}
			}
			s += "<" + strings.Join(args, ", ") + ">"
		}
	default:
		s = t.NonNull().String()
	}
	if types.MayBeNull(t) {
		s += "?"
	}
	return s
}

// global reads a top-level property: its field, or its getter.
func (g *gen) global(p *types.VarSym) {
	ft := types.FieldType(p)
	d := desc(ft)
	switch {
	case p.Suspend:
		g.coroutineContext()
	case p.Getter != nil:
		g.composeArgs(p.Getter, nil, nil)
		g.callStatic(p.Getter, p.Facade, p.Getter.JVM(), composeGetterDesc(p, "()"+d))
	case p.Const:
		g.constProp(p)
	case p.Lateinit && !p.Private && !p.JvmField:
		g.invokeHost(p.Facade, types.GetterJVM(p), "()"+d, p.InterfaceStatic) // which checks it
	case g.globalField(p):
		g.code.FieldInsn(cf.GETSTATIC, p.FieldClass(), p.Name, d)
		g.lateinit(p)
	case p.Private:
		g.shared.access[p] |= 1
		g.invokeHost(accessorClass(p), privateGetter(p), "()"+d, p.InterfaceStatic)
		g.lateinit(p)
	case p.Composable && p.Facade == composablesKt && p.Name == "currentComposer":
		// An intrinsic: its getter only throws.
		g.loadComposer()
	case p.Composable:
		// A composable getter of the class path.
		g.loadComposer()
		g.code.Iconst(0)
		g.code.Invoke(cf.INVOKESTATIC, p.Facade, types.GetterJVM(p), composeGetterDesc(p, "()"+d))
	default:
		g.invokeHost(p.Facade, types.GetterJVM(p), "()"+d, p.InterfaceStatic)
	}
	g.coerce(ft, p.Type)
}

// globalField reports whether code reads and writes top-level property
// p's field rather than call its accessors: in its file facade, as
// kotlinc does, but for a public inline function's body, whose copies in
// other classes call the accessors of a property that isn't private, or
// a const's or @JvmField property's, which have none.
func (g *gen) globalField(p *types.VarSym) bool {
	if p.Const || p.JvmField {
		return true
	}
	if !g.inFieldClass(p) || g.publicInline && (!p.Private || p.InterfaceStatic && p.Part != "") {
		return false
	}
	g.forCopies(p, 3)
	return true
}

// forCopies registers the accessors of private property p, getter (1)
// and setter (2), that copies of the inline function being generated
// call in other classes, where they can't use its field: kotlinc's
// access$getX$p. An object expression's member's copies are in copies of
// its class, with its fields.
func (g *gen) forCopies(p *types.VarSym, bits uint8) {
	if !g.publicInline || !p.Private || g.owner != nil && g.owner.Anonymous && p.Owner == g.owner {
		return
	}
	if !p.Mutable {
		bits &= 1
	}
	g.shared.access[p] |= bits
}

// printDesc returns the descriptor of the overload of StringBuilder.append,
// String.valueOf or PrintStream.println that takes a primitive of type t:
// an int for a Byte or Short, which have none of their own.
func printDesc(t types.Type) string {
	if t.K == types.Byte || t.K == types.Short {
		return "I"
	}
	return desc(t)
}

// appendDesc returns the StringBuilder.append overload for type t.
func appendDesc(t types.Type) string {
	switch {
	case t.IsPrimitive():
		return "(" + printDesc(t) + ")Ljava/lang/StringBuilder;"
	case t.K == types.String:
		return "(Ljava/lang/String;)Ljava/lang/StringBuilder;"
	}
	return "(Ljava/lang/Object;)Ljava/lang/StringBuilder;"
}

func (g *gen) newStringBuilder() {
	g.code.New("java/lang/StringBuilder")
	g.code.Op(cf.DUP)
	g.code.Invoke(cf.INVOKESPECIAL, "java/lang/StringBuilder", "<init>", "()V")
}

func (g *gen) stringLit(x *syntax.StringLit) { g.stringConcat(x) }

// join returns the label where branches meet that each leave a value of
// type t on the stack. For a reference type, the frame there needs t: the
// branches' own types may differ.
func join(t types.Type) *cf.Label {
	if size(t) == 1 && loadOp(t) == cf.ALOAD {
		return cf.NewJoin(desc(t))
	}
	return cf.NewLabel()
}

// boolValue materializes a condition as 0 or 1.
func (g *gen) boolValue(x syntax.Expr) {
	f, end := cf.NewLabel(), cf.NewLabel()
	g.cond(x, f, false)
	g.code.Iconst(1)
	g.code.Jump(cf.GOTO, end)
	g.code.Place(f)
	g.code.Iconst(0)
	g.code.Place(end)
}

func (g *gen) binary(x *syntax.Binary) {
	if x.Call != nil && x.Op != syntax.IN && x.Op != syntax.NOT_IN && !isComparison(x.Op) {
		g.call(x.Call) // an operator function: plus, rangeTo, ...
		return
	}
	switch x.Op {
	case syntax.PLUS, syntax.MINUS, syntax.STAR, syntax.SLASH, syntax.PERCENT:
		if x.Call != nil {
			g.call(x.Call) // an operator function
			return
		}
		if x.OpType.K == types.Nothing {
			// An operand never completes: the code after it is dead.
			g.expr(x.X)
			g.expr(x.Y)
			return
		}
		if x.OpType == types.StringType {
			g.stringConcat(x)
			return
		}
		if v, ok := literalArithLong(x); ok {
			g.code.Lconst(v) // val n: Long = 2147483647 + 1, computed as Ints
			return
		}
		g.operandAs(x.X, x.OpType)
		g.exprAs(x.Y, x.OpType)
		g.code.Op(arithOp(x.OpType, x.Op))
		if x.T.K == types.Char && x.OpType.K == types.Int {
			g.code.Op(cf.I2C) // a Char plus or minus an Int wraps to 16 bits
		}
	case syntax.ELVIS:
		g.elvis(x)
	default:
		g.boolValue(x)
	}
}

func isComparison(k syntax.Kind) bool {
	return k == syntax.LT || k == syntax.GT || k == syntax.LE || k == syntax.GE
}

func (g *gen) elvis(x *syntax.Binary) {
	xt, res := x.X.Type(), x.T
	g.expr(x.X)
	if !types.MayBeNull(xt) && !nullableRef(xt) {
		g.coerce(xt, res) // never null: the right side is not evaluated
		return
	}
	// The right side runs in a replace group if the checker says so, and
	// the code that skips it in an empty one.
	right := func() {
		g.grouped(x.Groups, g.siteKey(x.P, "elvis", 0), func() { g.exprAs(x.Y, res) })
	}
	if xt.K == types.Null {
		g.code.Op(cf.POP)
		right()
		return
	}
	nonNull, end := cf.NewLabel(), join(res)
	g.code.Op(cf.DUP)
	g.code.Jump(cf.IFNONNULL, nonNull)
	g.code.Op(cf.POP)
	right()
	g.code.Jump(cf.GOTO, end)
	g.code.Place(nonNull)
	g.grouped(x.Groups, g.siteKey(x.P, "elvis", 1), func() {})
	switch {
	case res.K == types.Unit:
		g.pop(xt) // the left side's kotlin.Unit
	case res.IsPrimitive() && xt.K == types.TypeParam:
		g.coerce(xt.NonNull(), res) // x ?: 0 for T : Int?
	case res.IsPrimitive():
		g.unbox(xt)
	case types.Unboxed(res) && !types.Unboxed(xt):
		g.unboxValue(res.NonNull())
	}
	g.code.Place(end)
}

// nullableRef reports whether a value of type t that isn't null to
// Kotlin is a reference all the same, which kotlinc checks with ?: and
// == null: reflection, Java serialization and Gson can leave it null.
func nullableRef(t types.Type) bool {
	return !t.IsPrimitive() && !types.Unboxed(t) && t.K != types.Nothing && t.K != types.Unit && t.K != types.Null
}

func (g *gen) notNull(x *syntax.NotNull) {
	xt := x.X.Type()
	g.expr(x.X)
	if !types.MayBeNull(xt) {
		return
	}
	if xt.K == types.Null {
		g.code.Op(cf.POP)
		g.throwNPE()
		return
	}
	// As kotlinc, an erased value is checked before its cast, to the
	// non-null type: f()!! with T Int? unboxes by Number.intValue.
	erased, uncast := g.uncastErased()
	g.code.Op(cf.DUP)
	if g.shared.opts.Stdlib {
		g.code.Invoke(cf.INVOKESTATIC, intrinsics, "checkNotNull", "(Ljava/lang/Object;)V")
	} else {
		ok := cf.NewLabel()
		g.code.Jump(cf.IFNONNULL, ok)
		g.throwNPE()
		g.code.Place(ok)
	}
	switch {
	case uncast:
		g.castErased(erased, x.T)
	case x.T.IsPrimitive():
		g.unbox(xt)
	case types.Unboxed(x.T) && !types.Unboxed(xt):
		g.unboxValue(x.T)
	}
}

func (g *gen) throwNPE() {
	g.code.New("java/lang/NullPointerException")
	g.code.Op(cf.DUP)
	g.code.Invoke(cf.INVOKESPECIAL, "java/lang/NullPointerException", "<init>", "()V")
	g.code.Op(cf.ATHROW)
}

// safeCall generates member access or call m on its receiver. With a safe
// call on a nullable receiver, a null receiver yields null instead of
// calling body, and each runs in a replace group if the checker says so.
// body consumes the receiver and pushes a value of type memberType.
func (g *gen) safeCall(m *syntax.Member, memberType, result types.Type, body func()) {
	recv, safe := m.X, m.Safe
	rt := recv.Type()
	g.expr(recv)
	if !safe || !types.MayBeNull(rt) && !g.safeCallChecks(recv, rt) {
		switch nn := rt.NonNull(); {
		case rt.P && nn.IsPrimitive():
			g.unbox(rt) // a boxed platform value used as a primitive
		case rt.P && types.Unboxed(nn) && !types.Unboxed(rt):
			g.castBox(rt, nn)
			g.unboxValue(nn)
		}
		body()
		g.coerce(memberType, result)
		return
	}
	if rt.K == types.Null {
		g.code.Op(cf.POP)
		if result.K != types.Unit || result.N {
			g.code.Op(cf.ACONST_NULL)
		}
		return
	}
	// The call of a suspension point on the receiver, whose stack was
	// spilled before it: the values go back below the result on both
	// paths, after the join.
	var p *suspendPoint
	if sm := g.sm; sm != nil && len(sm.points) > 0 {
		top := sm.points[len(sm.points)-1]
		if m, ok := callFun(top.call).(*syntax.Member); ok && m.X == recv && len(top.stack) > 0 {
			p = top
			p.late = true
		}
	}
	if c := g.safeEq; c != nil && c.m == m && p == nil && !m.Groups && !m.Nothing && memberType.IsPrimitive() && !types.MayBeNull(memberType) {
		// In a?.b == v: b's value, or a jump for null.
		c.used = true
		ok := cf.NewLabel()
		g.code.Op(cf.DUP)
		g.code.Jump(cf.IFNONNULL, ok)
		g.code.Op(cf.POP)
		g.code.Jump(cf.GOTO, c.null)
		g.code.Place(ok)
		g.unboxSafeReceiver(rt)
		body()
		g.coerce(memberType, c.t)
		return
	}
	isNull, end := cf.NewLabel(), join(result)
	g.code.Op(cf.DUP)
	g.code.Jump(cf.IFNULL, isNull)
	g.unboxSafeReceiver(rt)
	g.grouped(m.Groups, g.siteKey(m.P, "safe", 0), func() {
		body()
		if m.Nothing {
			g.coerce(memberType, types.NothingType) // never returns
			return
		}
		g.coerce(memberType, result)
	})
	g.code.Jump(cf.GOTO, end)
	g.code.Place(isNull)
	g.code.Op(cf.POP)
	g.grouped(m.Groups, g.siteKey(m.P, "safe", 1), func() {})
	if result.K != types.Unit || result.N {
		g.code.Op(cf.ACONST_NULL) // a Unit? is null too
	}
	g.code.Place(end)
	if p != nil {
		g.unspillBelow(p.stack, result)
	}
}

// unboxSafeReceiver unboxes the non-null receiver of type rt of a safe
// call, which the null check left boxed: a primitive, or a value class
// whose members take its underlying value.
func (g *gen) unboxSafeReceiver(rt types.Type) {
	switch nn := rt.NonNull(); {
	case nn.IsPrimitive():
		g.unbox(rt)
	case types.Unboxed(nn) && !types.Unboxed(rt):
		g.unboxValue(nn)
	}
}

// callFun returns the function expression of a call, or nil.
func callFun(x *syntax.Call) syntax.Expr {
	if x == nil {
		return nil
	}
	return x.Fun
}

// unspillBelow puts the values spilled to locals back on the stack, below
// the value of type t on top of it.
func (g *gen) unspillBelow(stack []int, t types.Type) {
	c := g.code
	if t.K == types.Unit || !c.Reachable() {
		c.Unspill(stack)
		return
	}
	d := desc(t)
	tmp := c.AllocLocal(d)
	c.Local(storeOpOf(d), tmp)
	c.Unspill(stack)
	c.Local(loadOpOf(d), tmp)
	c.Retire(tmp)
}

// heldRecv returns the type of the receiver of the member call m, as its
// expression's code leaves it on the stack: m.T, the type whose member it
// is, but for a value of T : Int, T : Comparable<Int>, an int, or of a
// T : V, T : Named, a V's underlying value, one of whose bounds m.T may be.
func heldRecv(m *syntax.Member) types.Type {
	t, as := m.X.Type().NonNull(), m.T.NonNull()
	if t.IsPrimitive() && !as.IsPrimitive() || types.Unboxed(t) && !types.Unboxed(as) {
		return t
	}
	return m.T
}

// boundReceiver casts a receiver of a type parameter's type, on the
// stack, to the class of member f if f is of another bound than the
// first, which the receiver erases to: Variant's serializedName of an E
// where E : Enum<E>, E : Variant. It returns the receiver's type.
func (g *gen) boundReceiver(rt types.Type, f *types.FunSym) types.Type {
	if rt.IsPrimitive() && f.Owner != nil && f.Owner.Name != "java/lang/Object" {
		// A value of T : Int, T : Comparable<Int>, boxed (see
		// boxReceiver), whose member is the interface's.
		if g.code.Reachable() {
			g.code.Checkcast(f.Owner.Name)
		}
		return types.ClassType(f.Owner)
	}
	if !rt.IsParam() || f.Owner == nil {
		return rt
	}
	if e := types.Erase(rt); e.K == types.Class && !e.C.IsSubclassOf(f.Owner) && f.Owner.Name != "java/lang/Object" {
		g.code.Checkcast(f.Owner.Name)
		return types.ClassType(f.Owner)
	}
	return rt
}

// invokeJava calls the instance method f, of Java or of the program, on a
// receiver of type rt already on the stack, below the arguments. As with
// kotlinc, the method is referenced through the receiver's static type.
func (g *gen) invokeJava(f *types.FunSym, rt types.Type) {
	if rt.IsParam() {
		rt = types.Erase(rt)
	}
	d := funDesc(f)
	if f.Protected && !f.Static && g.protectedAccess(f.Owner, f.JVM(), d) {
		return
	}
	if rt.K == types.Class && rt.C.Interface {
		g.code.InvokeInterface(rt.C.Name, f.JVM(), d)
		return
	}
	owner := "java/lang/Object"
	switch {
	case rt.K == types.Class:
		owner = rt.C.Name
	case rt.K == types.StringType.K && f.Owner != nil && f.Owner.Name == "java/lang/String":
		owner = "java/lang/String" // String's subSequence
	}
	g.code.Invoke(cf.INVOKEVIRTUAL, owner, f.JVM(), d)
}

// accessorCall returns the call of accessor f of extension property x
// that a copy of its body, if f is an inline accessor of the class path,
// takes its reified type arguments from, or nil if f has none.
func accessorCall(x *syntax.Member, f *types.FunSym) *syntax.Call {
	if x.Reified == nil {
		return nil
	}
	c := &syntax.Call{Fun: x, Sym: f, Reified: x.Reified}
	c.P, c.T = x.P, f.Ret
	return c
}

func (g *gen) member(x *syntax.Member) {
	if x.Call != nil {
		g.call(x.Call) // a property with context parameters: x.getP()
		return
	}
	if cl, ok := x.X.(*syntax.ClassLit); ok && cl.Java {
		g.classLit(cl) // X::class.java
		return
	}
	if name := enumName(x); name != "" {
		// E.A.name, which kotlinc computes without reading E.A, and so
		// without initializing E.
		g.code.Sconst(name)
		return
	}
	if x.Object != nil {
		g.objectRef(x.Object)
		return
	}
	if s, ok := x.X.(*syntax.Super); ok {
		// super.p calls the supertype's getter directly.
		g.superThis(s)
		if x.Getter != nil {
			g.composeArgs(x.Getter, nil, nil)
			f := g.superFun(s, x.Getter)
			g.invokeSuperBody(s, f)
			g.coerce(types.JVMRet(f), x.T)
			return
		}
		g.composeGetterRead(x.Prop)
		f := g.superGetter(s, x.Prop)
		g.invokeSuperBody(s, f)
		g.coerce(types.JVMRet(f), x.T)
		return
	}
	switch {
	case x.Entries:
		// A Java enum's entries, as kotlinc's EntriesMappings make them.
		g.code.Invoke(cf.INVOKESTATIC, x.Getter.Owner.Name, x.Getter.Name, x.Getter.Desc)
		g.code.Invoke(cf.INVOKESTATIC, "kotlin/enums/EnumEntriesKt", "enumEntries", "([Ljava/lang/Enum;)Lkotlin/enums/EnumEntries;")
		return
	case x.Getter != nil && x.Getter.Static && !x.Getter.Ext:
		// A static getter: E.entries.
		g.code.Invoke(cf.INVOKESTATIC, x.Getter.Owner.Name, x.Getter.Name, x.Getter.Desc)
		g.coerce(types.JVMRet(x.Getter), x.T)
		return
	case x.Field != nil:
		f := x.Field
		if x.EvalX {
			g.expr(x.X)
			g.pop(x.X.Type())
		}
		if f.Kind == types.Global {
			// A companion block's property, C.x (see HostCompanionStatics).
			g.global(f)
			if x.Cast {
				g.smartCast(f.Type, x.T) // its explicit backing field's type
			} else {
				g.coerce(f.Type, x.T)
			}
			return
		}
		if f.Constant != nil {
			g.pushConst(f.Constant, f.Type) // a Java constant, inlined
		} else if !g.enumEntryThis(x.Static, f.Name) {
			g.code.FieldInsn(cf.GETSTATIC, x.Static.Name, f.Name, desc(f.Type))
		}
		g.coerce(f.Type, x.T)
		return
	case x.Getter != nil && x.Getter.Ext && syntax.SourceInline(x.Getter) != nil:
		// An extension property with reified type parameters: a copy of
		// its getter, as of a call of an inline function.
		m := *x
		m.T = x.X.Type()
		if x.Safe {
			m.T = m.T.NonNull()
		}
		call := &syntax.Call{Fun: &m, Sym: x.Getter, Reified: x.Reified}
		call.P, call.T = x.P, x.T
		g.inlineSource(call, syntax.SourceInline(x.Getter))
		return
	case x.Getter != nil && x.Getter.Ext && x.Getter.Owner != nil:
		// An extension property declared in a class: its getter is a
		// method of this, or of the object in scope.
		f := x.Getter
		rt := x.X.Type()
		var impl *types.ClassSym // a value class, whose static method is called
		dispatch := func() {
			if impl = g.implDispatch(x, f, false); impl == nil {
				g.dispatch(x, f.Owner)
			}
		}
		if x.Safe {
			rt = rt.NonNull()
		} else if !f.Static {
			dispatch()
		}
		g.safeCall(x, types.JVMRet(f), x.T, func() {
			if x.Safe && !f.Static {
				dispatch()
				g.swapUnder(rt)
			}
			g.checkRecv(x.X, x.Safe, f.Recv)
			g.coerceRecv(rt, f.Recv)
			if impl != nil {
				name, d, _ := g.inheritedImpl(impl, f)
				g.code.Invoke(cf.INVOKESTATIC, impl.Name, name, d)
				return
			}
			g.composeGetterArgs(x, f) // which a copy of a composable getter takes too
			if b := inlineBody(f, nil); b != nil {
				g.inline(b, accessorCall(x, f)) // inline-only, of the class path
				return
			}
			g.callMethod(f, f.Owner, f.JVM(), funDesc(f))
		})
		return
	case x.Getter != nil && x.Getter.Ext:
		// An extension property: its getter is a static method. Without
		// ?., the receiver may be null if the getter takes null.
		f := x.Getter
		rt := x.X.Type()
		if x.Safe {
			rt = rt.NonNull()
		}
		g.safeCall(x, types.JVMRet(f), x.T, func() {
			g.checkRecv(x.X, x.Safe, f.Recv)
			g.coerceRecv(rt, f.Recv)
			g.composeGetterArgs(x, f)               // which a copy of a composable getter takes too
			g.invokeFun(accessorCall(x, f), f, nil) // copied if inline-only
		})
		return
	case x.Getter != nil && x.Getter.Builtin == types.ArraySize:
		g.safeCall(x, types.IntType, x.T, func() { g.code.Op(cf.ARRAYLENGTH) })
		return
	case x.Getter != nil:
		rt := x.X.Type().NonNull()
		g.safeCall(x, types.JVMRet(x.Getter), x.T, func() {
			if x.Getter.Impl {
				g.invokeFun(nil, x.Getter, nil)
				return
			}
			if g.inheritedImplGet(x.Getter, rt) {
				return
			}
			if f := x.Getter; types.Unboxed(rt) && f.Owner == rt.C && !f.Owner.External {
				// The value class's own, CharSequence's length that it
				// delegates: a static method, which takes the value.
				g.code.Invoke(cf.INVOKESTATIC, f.Owner.Name, f.JVM(), "("+desc(f.Owner.Underlying.Type)+funDesc(f)[1:])
				return
			}
			g.boxReceiver(rt)
			rt := g.boundReceiver(rt, x.Getter)
			g.composeArgs(x.Getter, nil, nil)
			g.invokeJava(x.Getter, rt)
			if o := x.Getter.Owner; o != nil && o.KotlinAnnotation() {
				g.kotlinClasses(cf.RetDesc(x.Getter.Desc), x.Getter.Ret)
			} else if o != nil && o.External && o.Retention != types.NoRetention {
				g.kotlinClasses(cf.RetDesc(x.Getter.Desc), x.T) // a Java annotation's Class element
			}
		})
		return
	}
	if x.Builtin == types.RefName {
		if l, ok := x.X.(*syntax.Lambda); ok {
			// The name of a reference whose receiver has effects, which
			// are kept.
			if l.Ref.Shown {
				g.expr(l)
				g.code.Op(cf.POP)
			} else {
				g.refReceiver(l)
			}
			g.code.Sconst(l.RefName())
			return
		}
		g.expr(x.X) // ::f.name: the constant
		return
	}
	if x.Builtin == types.IsInitialized {
		// this::x.isInitialized: whether the field is assigned.
		// From another class, as a lambda's, a private field is read
		// with its static accessor.
		p := x.Prop
		d := desc(types.FieldType(p))
		switch {
		case p.Kind == types.Global && p.Private && !g.inFieldClass(p):
			g.shared.access[p] |= 1
			g.invokeHost(accessorClass(p), privateGetter(p), "()"+d, p.InterfaceStatic)
		case p.Kind == types.Global:
			g.code.FieldInsn(cf.GETSTATIC, p.FieldClass(), p.Name, d)
		case p.Private:
			g.expr(x.X)
			g.outerField(p, false)
		default:
			g.expr(x.X)
			g.getField(p)
		}
		yes, done := cf.NewLabel(), cf.NewLabel()
		g.code.Jump(cf.IFNONNULL, yes)
		g.code.Iconst(0)
		g.code.Jump(cf.GOTO, done)
		g.code.Place(yes)
		g.code.Iconst(1)
		g.code.Place(done)
		return
	}
	if x.Builtin == types.StrLength {
		g.safeCall(x, types.IntType, x.T, func() {
			g.code.Invoke(cf.INVOKEVIRTUAL, "java/lang/String", "length", "()I")
		})
		return
	}
	if x.Builtin == types.CharCode {
		g.safeCall(x, types.IntType, x.T, func() {}) // a Char is its code on the JVM
		return
	}
	p := x.Prop
	if p.Kind == types.Global {
		// A top-level property by its qualified name: a.b.x.
		g.global(p)
		if x.Cast {
			g.smartCast(p.Type, x.T) // after a.b.x is T
		} else {
			g.coerce(p.Type, x.T)
		}
		return
	}
	if p.Const && !x.Safe && objectQualifier(x.X) {
		// O.x, a const of an object named: inlined, without O's
		// initialization.
		g.constProp(p)
		g.coerce(p.Type, x.T)
		return
	}
	this := isThis(x.X)
	direct := this && g.directGet(p)
	cls := recvClass(x.X.Type())
	result := x.T
	if x.Cast {
		result = p.Type // then smart cast, below
	}
	g.safeCall(x, p.Type, result, func() {
		if p.Owner != nil && p.Owner.Value && types.Unboxed(x.X.Type().NonNull()) {
			g.valueGet(p)
			return
		}
		if rt := x.X.Type().NonNull(); types.Unboxed(rt) {
			if p.Getter != nil && g.inheritedImplGet(p.Getter, rt) {
				return // an interface's, which the class has a static method of
			}
			g.boxValue(rt) // an inherited property, of the box
		}
		switch {
		case direct:
			g.getField(p)
			g.lateinit(p)
		case x.X.Type().NonNull().IsParam() && p.Owner != nil && cls != nil && !cls.IsSubclassOf(p.Owner):
			// A property of another bound than the first.
			g.code.Checkcast(p.Owner.Name)
			g.getProp(p.Owner, p)
		default:
			g.getProp(cls, p)
		}
	})
	if x.Cast {
		g.smartCast(p.Type, x.T)
	}
}

// dispatch loads the dispatch receiver of a member extension: the object
// it is declared in, or this.
func (g *gen) dispatch(m *syntax.Member, owner *types.ClassSym) {
	switch {
	case m.DispatchThis != nil:
		g.expr(m.DispatchThis)
		if t := m.DispatchThis.Type(); types.Unboxed(t) && !owner.Value {
			g.boxValue(t) // a value class's value, for an interface's member
		}
	case m.Dispatch != nil:
		g.objectRef(m.Dispatch)
	default:
		g.loadThis()
		if owner != g.owner {
			g.boxThis()
		}
	}
}

// invokeSpecial calls a supertype's method directly, as super.f() does.
func (g *gen) invokeSpecial(cls *types.ClassSym, name, d string) {
	switch {
	case g.superAccess(cls, name, d):
	case cls.Interface:
		g.code.InvokeSpecialInterface(cls.Name, name, d)
	default:
		g.code.Invoke(cf.INVOKESPECIAL, cls.Name, name, d)
	}
}

// superThis pushes the receiver of a member of super s: this, or the
// outer class's instance for super@Outer.
func (g *gen) superThis(s *syntax.Super) {
	if s.Outer != nil {
		g.expr(s.Outer)
		return
	}
	g.loadThis()
	g.boxThis()
}

// boxThis boxes this, which loadThis pushed, if it is a value class's
// value, as in the class's static methods: its supertypes' members take
// the box.
func (g *gen) boxThis() {
	if g.thisUnboxed() {
		g.boxValue(g.thisClass().This())
	}
}

// thisUnboxed reports whether this, which loadThis pushed, is a value
// class's value, unboxed, as in the class's static methods.
func (g *gen) thisUnboxed() bool {
	if o := g.thisClass(); o != nil && o.Value && types.Unboxed(o.This()) {
		top := g.code.StackTop()
		return top.Tag() != cf.VObject || top.Class() != o.Name
	}
	return false
}

// invokeSuper calls method name of super s's supertype, with descriptor
// d, on the receiver superThis pushed below the arguments: for
// super@Outer, through the outer class's accessor, as kotlinc does.
func (g *gen) invokeSuper(s *syntax.Super, name, d string) {
	if s.Outer == nil {
		if s.Cls.Name == "java/lang/Cloneable" && name == "clone" {
			// Cloneable declares no clone method on the JVM: its body
			// is Object's, as kotlinc calls it.
			g.code.Invoke(cf.INVOKESPECIAL, "java/lang/Object", name, d)
			return
		}
		g.invokeSpecial(s.Cls, name, d)
		return
	}
	host := s.Outer.Recv.Type.C
	m := privateMethod{class: host.Name, name: name, desc: d, super: s.Cls.Name, iface: s.Cls.Interface}
	g.shared.methods[m] = true
	g.code.Invoke(cf.INVOKESTATIC, host.Name, m.accessor(), "(L"+host.Name+";"+d[1:])
}

// invokeSuperBody calls the body of member f of super s's supertype, as
// superFun returns it, as invokeSuper does, or, of an interface compiled
// without JVM default methods, its DefaultImpls class's static method,
// which takes the receiver first.
func (g *gen) invokeSuperBody(s *syntax.Super, f *types.FunSym) {
	if impls := superImpls(s, f.Owner); impls != nil && !f.Abstract {
		g.code.Invoke(cf.INVOKESTATIC, impls.Name+"$DefaultImpls", f.JVM(), "(L"+impls.Name+";"+funDesc(f)[1:])
		return
	}
	g.invokeSuper(s, f.JVM(), funDesc(f))
}

// superImpls is the interface whose DefaultImpls class has the body of
// super s's member of owner, or nil: s's own, compiled without JVM default
// methods, or, as with kotlinc, owner, compiled so, from which s's
// interface, compiled with them, inherits it and so has no default
// method to call.
func superImpls(s *syntax.Super, owner *types.ClassSym) *types.ClassSym {
	switch {
	case s.Cls.HasDefaultImpls():
		return s.Cls
	case s.Cls.Interface && owner != nil && owner != s.Cls && owner.Interface && owner.HasDefaultImpls():
		return owner
	}
	return nil
}

func (g *gen) args(x *syntax.Call, f *types.FunSym) {
	h := g.holdArgs(x.Args)
	for i, a := range x.Args {
		h.before(g, a)
		if javaMember(f) {
			g.javaArg = a
		}
		g.argAs(a, paramType(f, i))
		if types.TakesMasks(f) {
			g.boxDefault(f.Params[i])
		}
	}
	h.release(g)
	g.continuationArg(x)
	g.line(x.Pos()) // the call, after arguments on other lines
}

// javaMember reports whether f is a method or constructor of a Java
// class, not one that Kotlin sees as its own type.
func javaMember(f *types.FunSym) bool {
	c := f.Owner
	return c != nil && c.External && c.KotlinName == "" && c.Java == nil && !c.FromKotlin
}

// paramType returns the type of the argument that a call of f passes for
// parameter j: a box for a Result that f takes boxed (see BoxedParams).
func paramType(f *types.FunSym, j int) types.Type {
	t := f.Params[j].Type
	if slices.Contains(f.BoxedParams, j) {
		if t.IsPrimitive() {
			return t.Nullable() // a Java method's @NonNull Long
		}
		return types.Boxed(t)
	}
	if f.Desc != "" && types.Unboxed(t) {
		t = types.HeldAs(t)
		// A Java method's parameter of a value class type takes the box.
		if jvm := cf.DescParams(f.Desc); len(jvm) >= len(f.Params) && jvm[len(jvm)-len(f.Params)+j] == "L"+t.C.Name+";" {
			return types.Boxed(t)
		}
	}
	return t
}

// superCall reports whether x calls a supertype's member, super.f().
func superCall(x *syntax.Call) bool {
	m, ok := x.Fun.(*syntax.Member)
	if !ok {
		return false
	}
	_, ok = m.X.(*syntax.Super)
	return ok
}

// argAs pushes argument a of a parameter of type t: a Unit one is a
// kotlin.Unit on the JVM.
func (g *gen) argAs(a syntax.Expr, t types.Type) {
	g.exprAs(a, t)
	if t.K == types.Unit && !t.N {
		g.coerce(types.UnitType, types.AnyType)
	}
}

// passedArg returns argument i of call x: a named argument of a vararg
// parameter passes its array, as a spread one does.
func passedArg(x *syntax.Call, i int, vararg bool) syntax.Expr {
	a := x.Args[i]
	if _, spread := a.(*syntax.Spread); vararg && !spread && x.Name(i) != "" {
		sp := &syntax.Spread{X: a}
		sp.P, sp.T = a.Pos(), a.Type()
		return sp
	}
	return a
}

// callArgs pushes the arguments of a call of f in the order of its
// parameters: those for a vararg parameter in an array, and zeros for
// omitted ones, whose bits it sets in the returned mask. A composable
// function takes the mask itself, after its Composer: see composeArgs.
func (g *gen) callArgs(x *syntax.Call, f *types.FunSym) argMask {
	if df := composeDefaultsOf(f); df != nil && !superCall(x) {
		g.composeDefaultsArgs(x, f, df)
		return composeDefaultsMask
	}
	mask := g.valueArgs(x, f)
	if f.Composable {
		g.composeArgs(f, mask, g.composeCallArgs(x, f, mask))
		return nil
	}
	return mask
}

// valueArgs pushes the arguments of a call of f that its parameters
// declare, as callArgs does, and returns the mask of the omitted ones.
func (g *gen) valueArgs(x *syntax.Call, f *types.FunSym) argMask {
	if x.ArgMap == nil {
		g.args(x, f)
		return nil
	}
	if o := f.DefaultsOf; o != nil && omits(x, f) && !f.Impl {
		// The $default of the function whose default values f inherits
		// takes its parameters: T's erasure, a box, for f's IC.
		f = o
	}
	// Whether a default value is used, which makes it a call of f$default: a
	// vararg parameter without one that gets no arguments is an empty array.
	// So is a composable function's that takes the masks.
	boxes := types.TakesMasks(f)
	for j, p := range f.Params {
		boxes = boxes || !f.Composable && (p.Default || !p.Vararg) && !slices.Contains(x.ArgMap, j)
	}
	jvm := cf.DescParams(funDesc(f))
	if f.Impl {
		jvm = jvm[1:] // a class-path value class's member takes the value first
	}
	jvm = jvm[len(f.Contexts):]
	if f.Ext {
		jvm = jvm[1:]
	}
	// Arguments are evaluated in the order they are written. Named ones
	// out of the parameters' order go to locals first, and so does the
	// array of a vararg parameter's arguments, where they are written:
	// f(1, 2, b = x, a = y) evaluates 1 and 2 before x.
	stored := map[int]int{} // argument: local
	varargs := -1           // the array's local
	for i, a := range x.Args {
		if slot, ok := g.preArgs[a]; ok {
			// Evaluated before an explicit context argument.
			stored[i] = slot
			delete(g.preArgs, a)
		}
	}
	if !inOrder(x.ArgMap) {
		for i, a := range x.Args {
			if _, ok := stored[i]; ok {
				continue
			}
			p := f.Params[x.ArgMap[i]]
			if p.Vararg {
				if varargs < 0 {
					var args []syntax.Expr
					for k := range x.Args {
						if x.ArgMap[k] == x.ArgMap[i] {
							args = append(args, passedArg(x, k, true))
						}
					}
					d, elem := varargDesc(x, p, jvm[x.ArgMap[i]])
					g.varargs(args, d, elem)
					varargs = g.code.AllocLocal(d)
					g.code.Local(cf.ASTORE, varargs)
				}
				continue
			}
			g.argAs(a, paramType(f, x.ArgMap[i]))
			stored[i] = g.code.AllocLocal(paramDesc(p.Type))
			g.code.Local(storeOp(p.Type), stored[i])
		}
	}
	var mask argMask
	var h *heldArgs
	if len(stored) == 0 {
		h = g.holdArgs(x.Args)
	}
	for j, p := range f.Params {
		var args []syntax.Expr
		arg := -1
		for i := range x.Args {
			if x.ArgMap[i] == j {
				args = append(args, passedArg(x, i, p.Vararg))
				arg = i
			}
		}
		switch {
		case p.Vararg && len(args) > 0 && varargs >= 0:
			g.code.Local(cf.ALOAD, varargs)
			g.code.Retire(varargs)
		case p.Vararg && (len(args) > 0 || !p.Default):
			d, elem := varargDesc(x, p, jvm[j])
			h.before(g, args...)
			g.varargs(args, d, elem)
		case len(args) == 0:
			// Omitted, or a vararg parameter with a default value that
			// gets no arguments.
			if boxes {
				g.omit(p)
			} else {
				g.zero(jvm[j])
			}
			mask.set(len(f.Contexts) + j) // as kotlinc's, the contexts count
		default:
			if slot, ok := stored[arg]; ok {
				g.code.Local(loadOp(p.Type), slot)
				g.code.Retire(slot)
			} else {
				h.before(g, args[0])
				g.argAs(args[0], paramType(f, j))
			}
			if boxes {
				g.boxDefault(p)
			}
		}
	}
	h.release(g)
	g.continuationArg(x)
	g.line(x.Pos())
	return mask
}

// heldArgs keeps the arguments of a call that are evaluated in locals
// while later ones inline code. Inlined code starts with the stack moved
// to locals (see spillStack), so in f(a.map { }, b.map { }, ...) each
// argument would move all those before it, and back: code that grows
// with the square of the arguments, too large for a method with a few
// dozen (kotlinc's codegen/box/coroutines/kt51530.kt). Before an argument
// that inlines code, the arguments evaluated since the last one go to
// locals instead, and release puts them all back, in order, after the
// last: code that grows with the arguments.
type heldArgs struct {
	depth int   // the stack's depth before the arguments
	slots []int // the arguments in locals, topmost first, as Spill's
}

// holdArgs returns a heldArgs for a call's arguments, or nil (whose
// methods do nothing) unless two or more of them inline code: with one,
// the inlined code moving the arguments before it is no larger.
func (g *gen) holdArgs(args []syntax.Expr) *heldArgs {
	n := 0
	for _, a := range args {
		if a != nil && inlinesCode([]syntax.Expr{a}) {
			n++
		}
	}
	if n < 2 {
		return nil
	}
	return &heldArgs{depth: g.code.Depth()}
}

// before moves the arguments evaluated since the last move to locals, if
// the arguments about to be evaluated inline code.
func (h *heldArgs) before(g *gen, args ...syntax.Expr) {
	if h == nil || g.code.Depth() == h.depth || !inlinesCode(args) {
		return
	}
	h.hold(g)
}

func (h *heldArgs) hold(g *gen) {
	slots, ok := g.code.SpillAbove(h.depth)
	if !ok {
		panic("an object under construction among a call's arguments")
	}
	h.slots = append(slots, h.slots...)
}

// release puts the arguments back on the stack, after the last one.
func (h *heldArgs) release(g *gen) {
	if h == nil || len(h.slots) == 0 {
		return
	}
	h.hold(g)
	g.code.Unspill(h.slots)
	h.slots = nil
}

// omits reports whether call x leaves out an argument of f's. A call
// without ArgMap passes them all, in order.
func omits(x *syntax.Call, f *types.FunSym) bool {
	if x.ArgMap == nil {
		return false
	}
	for j := range f.Params {
		if !slices.Contains(x.ArgMap, j) {
			return true
		}
	}
	return false
}

// varargDesc returns the descriptor of the array that the arguments of
// vararg parameter p are passed in, and its elements' type: an array of
// the call's type arguments, as with kotlinc, or of the erasure of p's.
func varargDesc(x *syntax.Call, p *types.VarSym, jvm string) (string, types.Type) {
	if t := x.Vararg; t.IsArray() && !t.HasVars() && !t.HasParams() {
		switch e := types.StoredElem(t); e.K {
		case types.Nothing, types.Null, types.Unit, types.Invalid:
		default:
			return desc(t), e
		}
	}
	if !p.Type.IsArray() {
		return jvm, types.VarargElem(p.Type) // an unsigned array's, unboxed
	}
	return jvm, types.StoredElem(p.Type)
}

// inOrder reports whether arguments go to parameters in increasing order.
func inOrder(amap []int) bool {
	for i := 1; i < len(amap); i++ {
		if amap[i] < amap[i-1] {
			return false
		}
	}
	return true
}

// zero pushes the zero value of a JVM type, for an omitted argument.
func (g *gen) zero(d string) {
	switch d[0] {
	case 'I', 'Z', 'C', 'B', 'S':
		g.code.Iconst(0)
	case 'J':
		g.code.Lconst(0)
	case 'F':
		g.code.Fconst(0)
	case 'D':
		g.code.Dconst(0)
	default:
		g.code.Op(cf.ACONST_NULL)
	}
}

// invokeStatic calls a static method of owner: f itself, or with omitted
// arguments (a mask with bits set), its $default variant, which takes the
// masks and an unused marker after the arguments. A member function's
// $default takes the receiver first.
func (g *gen) invokeStatic(owner string, f *types.FunSym, mask argMask, iface bool) {
	name, d := f.JVM(), funDesc(f)
	if mask.any() {
		g.pushMask(mask, types.DefaultBits(f))
		d = defaultsDesc(d, f.Params, types.DefaultBits(f), objMarker)
		name += "$default"
	}
	switch {
	case iface:
		g.code.InvokeStaticInterface(owner, name, d)
	case !mask.any():
		g.callStatic(f, owner, name, d)
	default:
		g.invokeHost(owner, name, d, f.InterfaceStatic)
	}
}

// invokeMember calls a Java method or a member of a Kotlin class on a
// receiver of type rt, below the arguments. With omitted arguments, it
// calls the static $default variant.
func (g *gen) invokeMember(f *types.FunSym, rt types.Type, mask argMask) {
	if !mask.any() {
		g.invokeJava(f, rt)
		return
	}
	g.invokeDefault(f, mask)
}

// invokeDefault calls the static name$default method of a method, which
// takes the receiver first, then the arguments, the masks of the omitted
// ones and an unused marker: a value class's takes the value. An override
// calls the one of the method whose default values it inherits.
func (g *gen) invokeDefault(f *types.FunSym, mask argMask) {
	if o := f.DefaultsOf; o != nil {
		// The overridden function's $default, whose result may be of a
		// class the override's narrows, as T's erasure.
		ret := func(f *types.FunSym) string {
			d := funDesc(f)
			return cf.RetDesc(d)
		}
		switch want := ret(f); {
		case want == ret(o):
		case (want[0] == 'L' || want[0] == '[') && !types.Unboxed(types.JVMRet(f)):
			defer g.code.Checkcast(className(want))
		default:
			// A primitive or a value class's value, which T's boxes.
			defer g.coerce(types.Erase(types.JVMRet(o)), types.JVMRet(f))
		}
		f = o
	}
	if f.ComposeDefaults {
		g.code.Invoke(cf.INVOKESTATIC, f.Owner.Name+"$ComposeDefaultImpls", types.ComposeDefaultsJVM(f, false), composeDefaultsDesc(f))
		return
	}
	g.pushMask(mask, types.DefaultBits(f))
	self := "L" + f.Owner.Name + ";"
	if f.Owner.Value {
		self = desc(f.Owner.Underlying.Type)
	}
	d := defaultsDesc("("+self+funDesc(f)[1:], f.Params, types.DefaultBits(f), objMarker)
	switch {
	case f.Owner.HasDefaultImpls():
		// A Kotlin interface compiled without default methods: the
		// method is in its DefaultImpls class.
		g.code.Invoke(cf.INVOKESTATIC, f.Owner.Name+"$DefaultImpls", f.JVM()+"$default", d)
	case f.Owner.Interface:
		g.code.InvokeStaticInterface(f.Owner.Name, f.JVM()+"$default", d)
	default:
		g.code.Invoke(cf.INVOKESTATIC, f.Owner.Name, f.JVM()+"$default", d)
	}
}

func (g *gen) call(x *syntax.Call) {
	g.call1(x)
	if x.CastFrom.K != types.Invalid && g.code.Reachable() {
		g.smartCast(x.CastFrom, x.T)
	}
}

// leftAs returns the type that call1 leaves x's result as.
func leftAs(x *syntax.Call) types.Type {
	if x.CastFrom.K != types.Invalid {
		return x.CastFrom
	}
	return x.T
}

// call1 generates call x, but for the cast of its result to one of the
// types that its receiver's other types give it.
func (g *gen) call1(x *syntax.Call) {
	if x.Explain != nil {
		saved := g.explain
		g.explain = &explains{x.Explain, saved}
		defer func() { g.explain = saved }()
	}
	if x.Value != nil {
		g.expr(x.Value)
		g.coerce(x.Value.Type(), x.T)
		return
	}
	if g.valueEqualsCall(x) {
		return
	}
	if len(g.shared.serializers) > 0 && isSerializerCall(x) {
		if v := g.paramSerializer(x.Reified[0]); v != nil {
			g.expr(v)
			g.coerce(v.Type(), x.T)
			return
		}
	}
	if unconverted(x) != syntax.Expr(x) {
		if l, _ := g.forwarded(x); l != nil {
			g.code.Op(cf.ACONST_NULL) // see ident
			return
		}
		if fv := g.shared.inlinedConvs[x]; fv != nil {
			// The converted value goes to $f's local; the placeholder is
			// dropped (see convertedArg).
			ch, _, _ := conversion(x)
			g.exprAs(ch, fv.Type)
			g.setSlot(fv, g.code.AllocLocal(desc(fv.Type)))
			g.code.Local(cf.ASTORE, g.slot(fv))
			g.code.Op(cf.ACONST_NULL)
			return
		}
	}
	if x.Group {
		// An inline function's call whose lambda calls composables, in
		// a replace group: see composeFlow.
		g.grouped(true, g.siteKey(x.P, "call", 0), func() { g.ungroupedCall(x) })
		return
	}
	g.ungroupedCall(x)
}

// ungroupedCall generates call x, but for the group of an inline
// function's call.
func (g *gen) ungroupedCall(x *syntax.Call) {
	if s, ok := constTrim(x, 0); ok {
		g.code.Sconst(s) // as kotlinc's, a constant
		return
	}
	if g.assertCall(x) {
		return
	}
	if t := g.tail; x.Tail && t != nil && x.Sym == t.fd.Sym && len(g.srcInl) == 0 && (len(g.inl) == 0 || g.compose == nil) {
		g.tailCall(x, t)
		return
	}
	if x.Tail && x.Sym.Suspend {
		// Not a suspension point of the state machine: see suspensionPoint.
		panic("tail call of suspend function " + x.Sym.Name + " not generated as a jump")
	}
	if x.Builtin == types.UnsafeCoerce {
		// The value is the same on the JVM: see check.coerceCall.
		g.expr(x.Args[0])
		return
	}
	if x.Builtin == types.SuspendIntrinsic {
		g.suspendIntrinsic(x)
		return
	}
	if syntax.SourceInline(x.Sym) == nil {
		// A copy of the program's inline function has the suspension
		// points of its body.
		if p := g.suspendStart(x, x.Sym); p != nil {
			defer g.suspendEnd(p)
		}
	}
	switch x.Builtin {
	case types.Require, types.Check, types.ErrorCall, types.Todo, types.RequireNotNull, types.CheckNotNull:
		g.assertion(x)
		return
	case types.ArrayNew, types.ArrayInit, types.ArrayLiteral:
		g.arrayFactory(x)
		return
	case types.EnumValues, types.EnumValueOf:
		g.enumIntrinsic(x)
		return
	case types.TypeOf:
		g.typeOf(g.reify(x.Reified[0]))
		return
	case types.ComposeKey:
		g.composeKey(x)
		return
	case types.ToChar, types.NewString:
		if _, ok := x.Fun.(*syntax.Ident); ok {
			if x.Builtin == types.ToChar { // Char(code)
				g.exprAs(x.Args[0], types.IntType)
				g.code.Op(cf.I2C)
				return
			}
			g.code.New("java/lang/String") // String(chars) or String()
			g.code.Op(cf.DUP)
			if len(x.Args) == 0 {
				g.code.Invoke(cf.INVOKESPECIAL, "java/lang/String", "<init>", "()V")
				return
			}
			g.exprAs(x.Args[0], types.ArrayOf(types.CharType))
			g.code.Invoke(cf.INVOKESPECIAL, "java/lang/String", "<init>", "([C)V")
			return
		}
	}
	if d := syntax.SourceInline(x.Sym); d != nil {
		g.inlineSource(x, d) // the program's inline function
		return
	}
	if m, ok := x.Fun.(*syntax.Member); ok {
		if s, ok := m.X.(*syntax.Super); ok {
			f := g.superFun(s, x.Sym)
			g.superThis(s)
			g.contextArgs(x, f)
			g.callArgs(x, f)
			g.invokeSuperBody(s, f)
			g.coerce(types.JVMRet(f), leftAs(x))
			return
		}
	}
	switch {
	case x.Builtin == types.Println || x.Builtin == types.Print:
		// As kotlinc's inlined println, an argument that suspends comes
		// first, so that System.out isn't saved with the locals.
		late := g.argsSuspend(x.Args)
		out := func(t types.Type) {
			if !late {
				return
			}
			g.code.FieldInsn(cf.GETSTATIC, "java/lang/System", "out", "Ljava/io/PrintStream;")
			if size(t) == 2 {
				g.code.Op(cf.DUP_X2)
				g.code.Op(cf.POP)
			} else {
				g.code.Op(cf.SWAP)
			}
		}
		if !late {
			g.code.FieldInsn(cf.GETSTATIC, "java/lang/System", "out", "Ljava/io/PrintStream;")
		}
		name := "println"
		if x.Builtin == types.Print {
			name = "print"
		}
		if len(x.Args) == 0 {
			g.code.Invoke(cf.INVOKEVIRTUAL, "java/io/PrintStream", name, "()V")
			return
		}
		if d := x.Sym.Desc; d != "" {
			// kotlin.io.println(message): its body calls the PrintStream
			// method with the same parameter.
			g.args(x, x.Sym)
			out(x.Sym.Params[0].Type)
			if d == "(B)V" || d == "(S)V" {
				d = "(I)V"
			}
			g.code.Invoke(cf.INVOKEVIRTUAL, "java/io/PrintStream", name, d)
			return
		}
		a := x.Args[0]
		g.expr(a)
		t := a.Type()
		if types.Unboxed(t) {
			g.boxValue(t)
			t = types.AnyType.Nullable()
		}
		out(t)
		var d string
		switch {
		case t.IsPrimitive():
			d = printDesc(t)
		case t.K == types.String:
			d = "Ljava/lang/String;"
		default:
			d = "Ljava/lang/Object;"
		}
		g.code.Invoke(cf.INVOKEVIRTUAL, "java/io/PrintStream", name, "("+d+")V")

	case x.SAM:
		g.expr(x.Args[0])

	case x.Builtin == types.NewInstance:
		// mutableListOf() and the like: a constructor.
		g.code.New(x.Sym.Facade)
		g.code.Op(cf.DUP)
		g.code.Invoke(cf.INVOKESPECIAL, x.Sym.Facade, "<init>", "()V")

	case x.Sym != nil && x.Sym.Ext && x.Sym.Owner != nil:
		// An extension declared in a class: a method of this, or of the
		// object in scope, which takes the extension receiver first.
		f := x.Sym
		m := x.Fun.(*syntax.Member)
		rt := m.T
		under := m.Safe || x.CtxAt != nil // the receiver is evaluated first
		var impl *types.ClassSym          // a value class, whose static method is called
		dispatch := func() {
			if impl = g.implDispatch(m, f, omits(x, f)); impl == nil {
				g.dispatch(m, f.Owner)
			}
		}
		if !under {
			if !f.Static {
				dispatch()
			}
			g.contextArgs(x, f)
		}
		g.safeCall(m, types.JVMRet(f), leftAs(x), func() {
			if under {
				// This goes below the receiver, unboxed if primitive.
				if !f.Static {
					dispatch()
					g.swapUnder(m.X.Type().NonNull())
				}
				g.contextsUnder(x, f, m.X.Type().NonNull())
			}
			g.checkRecv(m.X, m.Safe, f.Recv)
			g.coerceRecv(rt, f.Recv)
			if impl != nil {
				g.callArgs(x, f)
				name, d, _ := g.inheritedImpl(impl, f)
				g.code.Invoke(cf.INVOKESTATIC, impl.Name, name, d)
			} else if mask := g.callArgs(x, f); f.Static {
				g.invokeStatic(f.Owner.Name, f, mask, false) // an object's @JvmStatic extension
			} else if mask.any() {
				g.invokeDefault(f, mask)
			} else {
				g.callMethod(f, f.Owner, f.JVM(), funDesc(f))
			}
			g.returned(f)
		})

	case x.Sym != nil && x.Sym.Ext && localOf(x.Sym) != nil:
		// A local extension function, x.g(): x is its first argument.
		g.callLocal(x, localOf(x.Sym))

	case x.Sym != nil && x.Sym.Ext:
		f := x.Sym
		m := x.Fun.(*syntax.Member)
		rt := m.T
		under := m.Safe || x.CtxAt != nil // the receiver is evaluated first
		if !under {
			g.contextArgs(x, f)
		}
		g.safeCall(m, types.JVMRet(f), leftAs(x), func() {
			if under {
				g.contextsUnder(x, f, m.X.Type().NonNull())
			}
			if g.hashCodeOf(f, rt) {
				return
			}
			g.checkRecv(m.X, m.Safe, f.Recv)
			g.coerceRecv(rt, f.Recv)
			mask := g.callArgs(x, f)
			switch f.Builtin {
			case types.MapSet:
				// map[key] = value is map.put(key, value).
				g.code.InvokeInterface("java/util/Map", "put", "(Ljava/lang/Object;Ljava/lang/Object;)Ljava/lang/Object;")
				g.code.Op(cf.POP)
				return
			case types.EntryKey:
				g.code.InvokeInterface("java/util/Map$Entry", "getKey", "()Ljava/lang/Object;")
				return
			case types.EntryValue:
				g.code.InvokeInterface("java/util/Map$Entry", "getValue", "()Ljava/lang/Object;")
				return
			case types.ToTypedArray:
				g.toTypedArray(x.T)
				return
			case types.ThenToString:
				g.invokeStatic(f.Facade, f, mask, false)
				g.code.Invoke(cf.INVOKEVIRTUAL, "java/lang/Object", "toString", "()Ljava/lang/String;")
				return
			}
			g.invokeFun(x, f, mask)
			g.returned(f)
		})

	case x.Invoke:
		if l, ctx := g.inlinedInvoke(x); l != nil {
			g.invokeInlined(x, l, ctx)
			return
		}
		f := x.Sym
		g.expr(x.Fun)
		if f.Owner.VarArity() {
			g.argArray(x, f)
			g.code.InvokeInterface(f.Owner.Name, f.Name, f.Desc)
			g.coerce(types.JVMRet(f), leftAs(x))
			return
		}
		g.args(x, f)
		g.composeArgs(f, nil, g.invokeArgs(x))
		g.code.InvokeInterface(f.Owner.Name, f.Name, funDesc(f))
		g.coerce(types.JVMRet(f), leftAs(x))

	case x.Builtin == types.ArrayGet || x.Builtin == types.ArraySet || x.Builtin == types.ArrayClone:
		m := x.Fun.(*syntax.Member)
		rt := m.T.NonNull()
		g.safeCall(m, arrayMemberType(x.Builtin, rt), x.T, func() { g.arrayMember(x, rt) })

	case x.Builtin != types.NotBuiltin:
		if v, ok := literalCallLong(x); ok {
			g.code.Lconst(v) // val n: Long = 2147483647.plus(1), computed as Ints
			return
		}
		m := x.Fun.(*syntax.Member)
		if concatRecv(x) != nil && x.Builtin == types.StrPlus {
			g.stringConcat(x) // with the receiver's and argument's arguments
			return
		}
		rt := m.T // receiver type, non-null
		ret := builtinRet(x)
		g.safeCall(m, ret, x.T, func() {
			if rt.IsPrimitive() && g.code.Reachable() && g.code.StackTop().Tag() == cf.VObject {
				// The receiver's box, where its expression has the type
				// of a type parameter inferred as the primitive type.
				g.castErased(types.AnyType.Nullable(), rt)
			}
			g.checkBuiltinRecv(x, m)
			g.builtinMember(x, rt)
			g.checkBuiltinResult(x)
		})

	case x.Ctor != nil && (x.Ctor.KotlinAnnotation() || javaAnnotationClass(x.Ctor)):
		g.annotationNew(x)

	case x.Ctor != nil && x.Ctor.Value:
		g.valueCtorCall(x)

	case x.Ctor != nil:
		d := ctorJVMDesc(x.Sym)
		var mask argMask
		if g.argsSuspend(x.Args) || inlinesCode(x.Args) {
			// The object under construction can't be stored while the
			// arguments suspend, or in the locals that inlined code
			// moves the stack to (see spillStack): they are evaluated
			// first, as kotlinc does.
			mask = g.argsFirst(x, x.Ctor.Name)
		} else {
			g.code.New(x.Ctor.Name)
			g.code.Op(cf.DUP)
			g.outerArg(x)
			mask = g.callArgs(x, x.Sym)
		}
		if mask.any() {
			// The constructor for omitted arguments takes masks and a marker.
			g.pushMask(mask, len(x.Sym.Params))
			d = defaultsDesc(d, x.Sym.Params, len(x.Sym.Params), ctorMarker)
		} else if g.viaMarker(x.Sym) {
			g.useMarker(x.Sym)
			d = g.marker(d)
		}
		g.code.Invoke(cf.INVOKESPECIAL, x.Ctor.Name, "<init>", d)

	case localOf(x.Sym) != nil:
		g.callLocal(x, localOf(x.Sym))

	case x.Sym.Static:
		f := x.Sym
		owner := f.Owner // an object's @JvmStatic member
		if m, ok := x.Fun.(*syntax.Member); ok && m.Static != nil {
			owner = m.Static
		}
		g.contextArgs(x, f)
		mask := g.callArgs(x, f)
		if b := inlineBody(f, mask); b != nil && f.CompanionBlock {
			// A library's inline companion block function: copied, as a
			// top-level one is (see invokeFun).
			if mask.any() {
				g.pushMask(mask, types.DefaultBits(f))
			}
			g.inline(b, x)
			if f.Suspend {
				g.inlinedSuspend(x)
			}
		} else {
			g.invokeStatic(owner.Name, f, mask, owner.Interface)
		}
		g.coerce(types.JVMRet(f), leftAs(x))

	case x.Sym.Owner != nil && x.Sym.Owner.External:
		f := x.Sym
		m, ok := x.Fun.(*syntax.Member)
		if !ok {
			// An inherited method, called on the implicit this.
			g.loadThis()
			if g.inheritedImplCall(x, f, g.thisClass().This()) {
				g.coerce(types.JVMRet(f), leftAs(x))
				return
			}
			g.boxReceiver(g.thisClass().This())
			g.contextArgs(x, f)
			if f.Inline != nil {
				g.invokeFun(x, f, g.callArgs(x, f)) // copied: a reified one
			} else {
				g.invokeMember(f, g.thisClass().This(), g.callArgs(x, f))
			}
			g.coerce(types.JVMRet(f), leftAs(x))
			return
		}
		g.safeCall(m, types.JVMRet(f), leftAs(x), func() {
			if f.Impl || f.Inline != nil {
				// A class-path value class's member: a static method; or
				// an inline member with reified type parameters, copied.
				g.contextArgs(x, f)
				g.invokeFun(x, f, g.callArgs(x, f))
				return
			}
			if f.SelfStatic {
				// The serialization plugin's write$Self of a superclass
				// from another module: a static method that takes the
				// instance first.
				g.callArgs(x, f)
				g.code.Invoke(cf.INVOKESTATIC, f.Owner.Name, f.Name, "(L"+f.Owner.Name+";"+f.Desc[1:])
				return
			}
			if g.inheritedImplCall(x, f, heldRecv(m)) || g.hashCodeOf(f, heldRecv(m)) {
				return
			}
			g.boxReceiver(heldRecv(m))
			rt := g.boundReceiver(m.T, f)
			g.contextArgs(x, f)
			g.invokeMember(f, rt, g.callArgs(x, f))
		})

	case x.Sym.Owner != nil:
		f := x.Sym
		d := "(" + leadDesc(f) + sigDesc(f)[1:]
		invoke := func(cls *types.ClassSym, rt types.Type) {
			if f.Owner.Value {
				// A value class's member: a static method that takes the
				// value first, or with omitted arguments its $default; an
				// override's is the overridden function's, of an
				// interface, which takes the box.
				if o := f.DefaultsOf; o != nil && !o.Owner.Value && omits(x, f) {
					g.boxValue(f.Owner.This())
				}
				g.contextArgs(x, f)
				if mask := g.callArgs(x, f); mask.any() {
					g.invokeDefault(f, mask)
					return
				}
				g.code.Invoke(cf.INVOKESTATIC, f.Owner.Name, f.JVM(), "("+desc(f.Owner.Underlying.Type)+d[1:])
				return
			}
			if g.inheritedImplCall(x, f, rt) {
				return
			}
			g.boxReceiver(rt)
			if f.Owner.VarArity() {
				g.argArray(x, f)
				g.code.InvokeInterface(f.Owner.Name, f.Name, f.Desc)
				return
			}
			g.contextArgs(x, f)
			mask := g.callArgs(x, f)
			switch {
			case f.Owner.Func && f.Suspend:
				// A suspend function type's invoke, of FunctionN+1: it
				// takes the continuation as an Object too.
				g.code.InvokeInterface(f.Owner.Name, f.Name, "("+strings.Repeat(objectDesc, len(f.Params)+1)+")"+objectDesc)
			case f.Owner.Func && f.Composable:
				// A composable function type's invoke, which takes the
				// Composer and the change flags as Objects too.
				g.code.InvokeInterface(f.Owner.Name, f.Name, f.Desc)
			case f.Owner.Func:
				g.code.InvokeInterface(f.Owner.Name, f.Name, d)
			case mask.any():
				g.invokeDefault(f, mask)
			default:
				g.callMethod(f, cls, f.JVM(), d)
			}
		}
		if m, ok := x.Fun.(*syntax.Member); ok {
			cls := recvClass(m.T)
			g.safeCall(m, types.JVMRet(f), leftAs(x), func() {
				if t := heldRecv(m); t != m.T {
					if g.inheritedImplCall(x, f, t) {
						return // Any's toString or hashCode of a value class
					}
					g.boxHeld(t)
				}
				invoke(cls, m.T.NonNull())
			})
			return
		}
		g.loadThis() // implicit this
		invoke(g.thisClass(), g.thisClass().This())
		g.coerce(types.JVMRet(f), leftAs(x))

	default:
		f := x.Sym
		g.contextArgs(x, f)
		g.invokeFun(x, f, g.callArgs(x, f))
		g.returned(f)
		g.coerce(types.JVMRet(f), leftAs(x))
	}
}

// contextArgs pushes the context arguments of call x of f, which takes
// them first.
func (g *gen) contextArgs(x *syntax.Call, f *types.FunSym) {
	if x.CtxAt != nil {
		g.explicitContextArgs(x, f)
		return
	}
	for i, a := range x.Ctx {
		g.argAs(a, f.Contexts[i].Type)
	}
}

// explicitContextArgs pushes the context arguments of call x of f, some
// of which it passes by name, f(v, c = x) (see syntax.Call.CtxAt): those
// and the value arguments written before them are evaluated first, in the
// order written, into locals; valueArgs then takes the value arguments
// from theirs (preArgs). An argument of a vararg parameter is evaluated
// with the others, where valueArgs evaluates it, and so are all those of
// a copy of the program's inline function, whose parameters take them
// (see inlineBody).
func (g *gen) explicitContextArgs(x *syntax.Call, f *types.FunSym) {
	last := -1
	for _, at := range x.CtxAt {
		last = max(last, at)
	}
	copied := syntax.SourceInline(f) != nil
	slots := make([]int, len(x.Ctx))
	vi := 0 // the next value argument
	for pos := 0; pos <= last; pos++ {
		if k := slices.Index(x.CtxAt, pos); k >= 0 {
			t := f.Contexts[k].Type
			g.argAs(x.Ctx[k], t)
			slots[k] = g.code.AllocLocal(paramDesc(t))
			g.code.Local(storeOp(t), slots[k])
			continue
		}
		if vi >= len(x.Args) {
			continue
		}
		i := vi
		vi++
		j := x.ArgMap[i]
		p := f.Params[j]
		if p.Vararg || copied {
			continue
		}
		if g.preArgs == nil {
			g.preArgs = map[syntax.Expr]int{}
		}
		g.argAs(x.Args[i], paramType(f, j))
		slot := g.code.AllocLocal(paramDesc(p.Type))
		g.code.Local(storeOp(p.Type), slot)
		g.preArgs[x.Args[i]] = slot
	}
	for k, a := range x.Ctx {
		t := f.Contexts[k].Type
		if x.CtxAt[k] < 0 {
			g.argAs(a, t)
			continue
		}
		g.code.Local(loadOp(t), slots[k])
		g.code.Retire(slots[k])
	}
}

// contextsUnder pushes the context arguments of call x of f below its
// receiver on the stack, of type t: that of a safe call, evaluated first.
func (g *gen) contextsUnder(x *syntax.Call, f *types.FunSym, t types.Type) {
	if len(x.Ctx) == 0 {
		return
	}
	slot := g.code.AllocLocal(desc(t))
	g.code.Local(storeOp(t), slot)
	g.contextArgs(x, f)
	g.code.Local(loadOp(t), slot)
	g.code.Retire(slot)
}

// returned handles the result of a call of a function that returns
// Nothing, which never returns: on the JVM it has a result, but the code
// after it is unreachable.
func (g *gen) returned(f *types.FunSym) {
	if f.Ret.K == types.Nothing && !strings.HasSuffix(funDesc(f), ")V") && g.code.Reachable() {
		g.nothingValue(true)
	}
}

// nothingValue ends the code after a call whose value is Nothing, which
// on the JVM can return, as a generic function's that unsafely casts its
// value: as kotlinc's, it throws a KotlinNothingValueException, after
// popping the value if pop is set.
func (g *gen) nothingValue(pop bool) {
	if pop {
		g.code.Op(cf.POP)
	}
	if !g.shared.opts.Stdlib {
		g.code.Op(cf.ACONST_NULL)
		g.code.Op(cf.ATHROW)
		return
	}
	const exc = "kotlin/KotlinNothingValueException"
	g.code.New(exc)
	g.code.Op(cf.DUP)
	g.code.Invoke(cf.INVOKESPECIAL, exc, "<init>", "()V")
	g.code.Op(cf.ATHROW)
}

// builtinRet returns the type of the value a builtin member call leaves.
func builtinRet(x *syntax.Call) types.Type {
	switch x.Builtin {
	case types.StrIsEmpty:
		return types.BoolType
	case types.ToInt:
		return types.IntType
	case types.ToLong:
		return types.LongType
	case types.ToDouble:
		return types.DoubleType
	case types.ToFloat:
		return types.FloatType
	case types.ToByte:
		return types.ByteType
	case types.ToShort:
		return types.ShortType
	case types.ToChar, types.StrGet:
		return types.CharType
	case types.StrToCharArray:
		return types.ArrayOf(types.CharType)
	case types.CharMethod:
		if m := types.CharMethods[x.Fun.(*syntax.Member).Name]; strings.HasPrefix(m, "is") {
			return types.BoolType
		}
		return types.CharType
	case types.Bitwise:
		return x.Fun.(*syntax.Member).T
	case types.OperatorFun:
		_, res, _ := types.OperatorFunType(x.Fun.(*syntax.Member).Name, x.Fun.(*syntax.Member).T, operatorArg(x))
		return res
	}
	return types.StringType
}

// operatorArg returns the type of the argument of a number's or Char's
// operator function called by name, Invalid for a unary one.
func operatorArg(x *syntax.Call) types.Type {
	if len(x.Args) == 0 {
		return types.InvalidType
	}
	return x.Args[0].Type().Flex()
}

// builtinMember emits a call on a receiver of type rt already on the stack.
func (g *gen) builtinMember(x *syntax.Call, rt types.Type) {
	const str = "java/lang/String"
	switch x.Builtin {
	case types.StrUppercase, types.StrLowercase:
		name := "toUpperCase"
		if x.Builtin == types.StrLowercase {
			name = "toLowerCase"
		}
		// Kotlin's uppercase()/lowercase() are locale-independent.
		g.code.FieldInsn(cf.GETSTATIC, "java/util/Locale", "ROOT", "Ljava/util/Locale;")
		g.code.Invoke(cf.INVOKEVIRTUAL, str, name, "(Ljava/util/Locale;)Ljava/lang/String;")
	case types.StrIsEmpty:
		g.code.Invoke(cf.INVOKEVIRTUAL, str, "isEmpty", "()Z")
	case types.StrSubstring:
		for _, a := range x.Args {
			g.exprAs(a, types.IntType)
		}
		if len(x.ArgMap) == 2 && x.ArgMap[0] == 1 {
			// substring(endIndex = e, startIndex = s): evaluated as
			// written, then passed in the parameters' order.
			g.code.Op(cf.SWAP)
		}
		if len(x.Args) == 1 {
			g.code.Invoke(cf.INVOKEVIRTUAL, str, "substring", "(I)Ljava/lang/String;")
		} else {
			g.code.Invoke(cf.INVOKEVIRTUAL, str, "substring", "(II)Ljava/lang/String;")
		}
	case types.ToString:
		switch {
		case types.MayBeNull(rt):
			// Any?.toString(): "null" for null, and a value class's
			// toString for its value.
			if types.Unboxed(rt) {
				g.boxValue(rt)
			}
			g.code.Invoke(cf.INVOKESTATIC, str, "valueOf", "(Ljava/lang/Object;)Ljava/lang/String;")
		case rt != types.StringType:
			g.code.Invoke(cf.INVOKESTATIC, str, "valueOf", "("+printDesc(rt)+")Ljava/lang/String;")
		}
	case types.ToInt, types.ToLong, types.ToDouble, types.ToFloat, types.ToByte, types.ToShort, types.ToChar:
		if rt == types.StringType {
			g.code.Invoke(cf.INVOKESTATIC, "java/lang/Integer", "parseInt", "(Ljava/lang/String;)I")
			return
		}
		if numberClass(rt.C) != nil {
			// Number.toChar(), which is toInt().toChar().
			g.code.Invoke(cf.INVOKEVIRTUAL, "java/lang/Number", "intValue", "()I")
			rt = types.IntType
		}
		g.convert(rt, builtinRet(x))
	case types.StrGet:
		g.exprAs(x.Args[0], types.IntType)
		g.code.Invoke(cf.INVOKEVIRTUAL, str, "charAt", "(I)C")
	case types.StrToCharArray:
		g.code.Invoke(cf.INVOKEVIRTUAL, str, "toCharArray", "()[C")
	case types.StrPlus:
		// s?.plus(x): the receiver, on the stack, and x's arguments.
		g.concat(append([]concatItem{{t: rt}}, g.concatItems(x.Args[0])...), true)
	case types.CharMethod:
		m := types.CharMethods[x.Fun.(*syntax.Member).Name]
		g.code.Invoke(cf.INVOKESTATIC, "java/lang/Character", m, "(C)"+desc(builtinRet(x)))
	case types.Bitwise:
		g.bitwise(x.Fun.(*syntax.Member).Name, rt, x.Args)
	case types.OperatorFun:
		g.operatorFun(x.Fun.(*syntax.Member).Name, rt, x)
	}
}

// negOp returns the instruction that negates a value of type t, which is
// Int, Long, Float or Double.
func negOp(t types.Type) byte { return [4]byte{cf.INEG, cf.LNEG, cf.FNEG, cf.DNEG}[stackKind(t)] }

// operatorFun emits a number's or Char's operator function name, called
// by name, on the receiver of type rt on the stack, as the operator:
// 1.plus(2) is 1 + 2, b.inc() is b + 1 as a Byte, and a.compareTo(b)
// is Double.compare(a, b) for Doubles, as kotlinc writes it.
func (g *gen) operatorFun(name string, rt types.Type, x *syntax.Call) {
	op, res, _ := types.OperatorFunType(name, rt, operatorArg(x))
	g.convert(rt, op)
	switch name {
	case "unaryPlus":
	case "unaryMinus":
		g.code.Op(negOp(op))
	case "inc", "dec":
		k := syntax.PLUS
		if name == "dec" {
			k = syntax.MINUS
		}
		g.addOne(op, k)
	case "compareTo":
		g.exprAs(x.Args[0], op)
		switch op.K {
		case types.Long:
			g.code.Op(cf.LCMP)
		case types.Float:
			g.code.Invoke(cf.INVOKESTATIC, "java/lang/Float", "compare", "(FF)I")
		case types.Double:
			g.code.Invoke(cf.INVOKESTATIC, "java/lang/Double", "compare", "(DD)I")
		default:
			g.code.Invoke(cf.INVOKESTATIC, "java/lang/Integer", "compare", "(II)I")
		}
		return
	default:
		g.exprAs(x.Args[0], op)
		g.code.Op(arithOp(op, arithFuns[name]))
	}
	g.convert(op, res)
}

// arithFuns are the operators of the arithmetic functions.
var arithFuns = map[string]syntax.Kind{
	"plus": syntax.PLUS, "minus": syntax.MINUS, "times": syntax.STAR, "div": syntax.SLASH, "rem": syntax.PERCENT,
}

// bitwiseOps are the instructions of the bitwise functions, for an Int
// and a Long receiver.
var bitwiseOps = map[string][2]byte{
	"and": {cf.IAND, cf.LAND}, "or": {cf.IOR, cf.LOR}, "xor": {cf.IXOR, cf.LXOR},
	"shl": {cf.ISHL, cf.LSHL}, "shr": {cf.ISHR, cf.LSHR}, "ushr": {cf.IUSHR, cf.LUSHR},
	"inv": {cf.IXOR, cf.LXOR}, "not": {cf.IXOR},
}

// bitwise emits Int's or Long's bitwise function name on the receiver on
// the stack: inv() is xor with -1, as kotlinc writes it, and Boolean's
// not() xor with 1.
func (g *gen) bitwise(name string, rt types.Type, args []syntax.Expr) {
	long := rt.K == types.Long
	switch {
	case name == "not":
		g.code.Iconst(1)
	case name == "inv" && long:
		g.code.Lconst(-1)
	case name == "inv":
		g.code.Iconst(-1)
	case name == "shl" || name == "shr" || name == "ushr":
		g.exprAs(args[0], types.IntType)
	default:
		g.exprAs(args[0], rt)
	}
	op := bitwiseOps[name][0]
	if long {
		op = bitwiseOps[name][1]
	}
	g.code.Op(op)
}

// convert converts a primitive on the stack from type from to type to, as
// Kotlin's conversion functions do: Long.toInt() keeps the low 32 bits,
// Double.toInt() rounds toward zero and saturates, and a conversion to
// Byte, Short or Char then keeps the low bits of the Int.
func (g *gen) convert(from, to types.Type) {
	if op := convOps[stackKind(from)][stackKind(to)]; op != 0 {
		g.code.Op(op)
	}
	switch {
	case to.K == types.Byte && from.K != types.Byte:
		g.code.Op(cf.I2B)
	case to.K == types.Short && from.K != types.Short && from.K != types.Byte:
		g.code.Op(cf.I2S)
	case to.K == types.Char && from.K != types.Char:
		g.code.Op(cf.I2C)
	}
}

// stackKind returns the kind of value a primitive is on the JVM's operand
// stack, which instruction families are in the order of: 0 for an int, 1
// a long, 2 a float and 3 a double.
func stackKind(t types.Type) int {
	switch t.K {
	case types.Long:
		return 1
	case types.Float:
		return 2
	case types.Double:
		return 3
	}
	return 0
}

// convOps are the instructions that convert between the stack kinds, by
// stackKind.
var convOps = [4][4]byte{
	{0, cf.I2L, cf.I2F, cf.I2D},
	{cf.L2I, 0, cf.L2F, cf.L2D},
	{cf.F2I, cf.F2L, 0, cf.F2D},
	{cf.D2I, cf.D2L, cf.D2F, 0},
}

// whenBody generates the body of a when's branch: the subject, if it is a
// temporary, is dead there.
func (g *gen) whenBody(subj *types.VarSym, b *syntax.Block, t types.Type, value bool) {
	if subj == nil || g.sm == nil {
		g.block(b, t, value)
		return
	}
	if name, _ := g.code.Named(g.slot(subj)); name == "" && !g.code.Retired(g.slot(subj)) {
		g.code.Retire(g.slot(subj))
		defer g.code.Unretire(g.slot(subj))
	}
	g.block(b, t, value)
}

// noWhenBranchThrower is the class of the standard library's
// throwNoWhenBranchMatchedException, which the checker names as a When's
// NoMatch when Kotlin 2.5 calls it (see internal/check's).
const noWhenBranchThrower = "kotlin/internal/ThrowNoWhenBranchMatchedExceptionKt"

func (g *gen) when(x *syntax.When, t types.Type, value bool) {
	var subj *types.VarSym
	if x.Subject != nil {
		subj = x.SubjSym
		if subj.UnitLocal() {
			// A subject of type Unit, whose conditions test a value: as
			// kotlinc, the kotlin.Unit object in a local, which reading
			// a when (val x = …)'s x needn't load (see UnitLocal).
			g.exprAs(x.Subject, subj.Type)
			obj := *subj
			obj.Type = types.ClassType(unitClass)
			subj = &obj
			g.setSlot(subj, g.code.AllocLocal(desc(subj.Type)))
			g.named(subj)
			g.code.FieldInsn(cf.GETSTATIC, "kotlin/Unit", "INSTANCE", "Lkotlin/Unit;")
		} else {
			g.setSlot(subj, g.code.AllocLocal(desc(subj.Type)))
			g.named(subj)
			g.exprAs(x.Subject, subj.Type)
		}
		g.code.Local(storeOp(subj.Type), g.slot(subj))
	}
	end := cf.NewLabel()
	if value {
		end = join(t)
	}
	// Each branch runs in a replace group if the checker says so, and no
	// branch matching in an empty one.
	// An enum subject's ordinal, mapped by $WhenMappings, as kotlinc
	// compares it: ord is its local.
	ord := -1
	var enum *types.ClassSym
	if subj != nil && !subj.UnitLocal() && g.mappingsOwner() != "" {
		if enum = mappedEnum(x); enum != nil {
			ord = g.enumOrdinal(x, enum)
		}
	}
	body := func(i int, b *syntax.Block) {
		g.grouped(x.Groups, g.siteKey(x.P, "when", i), func() {
			// The ordinal, too, is dead in the bodies: kotlinc's is on
			// the stack, so state machines don't save it.
			if ord >= 0 && g.sm != nil && !g.code.Retired(ord) {
				g.code.Retire(ord)
				defer g.code.Unretire(ord)
			}
			g.whenBody(subj, b, t, value)
		})
	}
	matched := false
	switched := g.explain == nil && g.whenSwitch(x, ord, body, end)
	for i, br := range x.Branches {
		if br.Else && br.Guard == nil {
			body(i, br.Body)
			matched = true
			break
		}
		if switched {
			continue
		}
		next, bodyStart := cf.NewLabel(), cf.NewLabel()
		for j := range br.Conds {
			c := &br.Conds[j]
			last := j == len(br.Conds)-1
			// Jump to the body if any condition holds; to the next branch
			// if the last one fails.
			target, jumpIf := bodyStart, true
			if last {
				target, jumpIf = next, false
			}
			switch {
			case c.Is || c.NotIs:
				g.code.Local(loadOp(subj.Type), g.slot(subj))
				g.instanceOf(subj.Type, c.Target)
				if e, k := g.explain.of(c); e != nil {
					if c.NotIs {
						g.code.Iconst(1)
						g.code.Op(cf.IXOR)
					}
					g.keepValue(types.BoolType, e, k)
					if c.NotIs {
						g.code.Iconst(1)
						g.code.Op(cf.IXOR)
					}
				}
				if c.Is == jumpIf {
					g.code.Jump(cf.IFNE, target)
				} else {
					g.code.Jump(cf.IFEQ, target)
				}
			case (c.In || c.NotIn) && c.Call != nil:
				// X.contains(subject)
				g.exprAs(c.Call, types.BoolType)
				if c.In == jumpIf {
					g.code.Jump(cf.IFNE, target)
				} else {
					g.code.Jump(cf.IFEQ, target)
				}
			case c.In || c.NotIn:
				r := c.X.(*syntax.Binary)
				g.inRange(nil, func() { g.code.Local(loadOp(subj.Type), g.slot(subj)) }, subj.Type, r, c.In, target, jumpIf)
			case ord >= 0 && isEnumKey(c.X, enum):
				k, _ := enumKey(c.X, enum, g.enumIndex)
				g.code.Local(cf.ILOAD, ord)
				g.code.Iconst(k)
				if jumpIf {
					g.code.Jump(cf.IF_ICMPEQ, target)
				} else {
					g.code.Jump(cf.IF_ICMPNE, target)
				}
			case subj != nil:
				load := func() { g.code.Local(loadOp(subj.Type), g.slot(subj)) }
				lt := subj.Type
				if c.SubjType.K != types.Invalid {
					lt = c.SubjType
					load = func() {
						g.code.Local(loadOp(subj.Type), g.slot(subj))
						g.castErased(subj.Type, lt)
					}
				}
				g.equals(load, true, lt, c.X, c.OpType, syntax.EQ, target, jumpIf)
			default:
				g.cond(c.X, target, jumpIf)
			}
		}
		g.code.Place(bodyStart)
		if br.Guard != nil {
			g.cond(br.Guard, next, false)
		}
		body(i, br.Body)
		g.code.Jump(cf.GOTO, end)
		g.code.Place(next)
	}
	if !matched && x.NoMatch == "" {
		g.grouped(x.Groups, g.siteKey(x.P, "when", len(x.Branches)), func() {})
	}
	if x.NoMatch == noWhenBranchThrower && subj != nil {
		// Kotlin 2.5: the standard library throws the exception, with
		// the subject, boxed, in its message.
		g.code.Local(loadOp(subj.Type), g.slot(subj))
		g.coerce(subj.Type, types.AnyType)
		g.code.Invoke(cf.INVOKESTATIC, noWhenBranchThrower, "throwNoWhenBranchMatchedException", "(Ljava/lang/Object;)Ljava/lang/Void;")
		g.nothingValue(true)
	} else if x.NoMatch != "" {
		// An exhaustive when without else: no branch matching is a bug.
		g.code.New(x.NoMatch)
		g.code.Op(cf.DUP)
		g.code.Invoke(cf.INVOKESPECIAL, x.NoMatch, "<init>", "()V")
		g.code.Op(cf.ATHROW)
	}
	g.code.Place(end)
	// The ordinal is dead after the when, as kotlinc's, which is on the
	// stack only while the conditions are tested.
	g.code.Retire(ord)
}

func (g *gen) jump(x *syntax.Jump) {
	switch x.Kind {
	case syntax.THROW:
		g.expr(x.X)
		g.code.Op(cf.ATHROW)
	case syntax.RETURN:
		if x.Lambda != nil && x.Lambda.Inline {
			g.inlineReturn(x)
			return
		}
		if n := len(g.srcInl); n > 0 && x.Lambda == nil {
			g.srcReturn(x, g.srcInl[n-1]) // from a copy of an inline function
			return
		}
		// The value is computed before the finally blocks of the tries
		// the return leaves run.
		t := g.retType
		inLambda := g.lam != nil && !g.lam.fun
		if inLambda {
			g.lambdaValue(x.X) // return@label
		} else if x.X != nil {
			g.exprAs(x.X, t)
		}
		if x.ToMarker && g.code.Reachable() {
			defer g.toMarker(g.compose.marker)()
		}
		ended := false // the composable code's groups
		if g.hasFinally(0) && g.code.Reachable() {
			tmp := -1
			if size(t) > 0 && (x.X != nil || !inLambda) {
				tmp = g.code.AllocLocal(desc(t))
				g.code.Local(storeOp(t), tmp)
			}
			ended = g.leaveGrouped(0, 0, !inLambda)
			if tmp >= 0 {
				g.code.Local(loadOp(t), tmp)
				g.code.Retire(tmp)
			}
		}
		if inLambda {
			if ended {
				saved := g.compose.groups
				g.compose.groups = nil
				defer func() { g.compose.groups = saved }()
			}
			g.lambdaFinish()
			return
		}
		if g.valueCtor {
			g.loadThis() // a value class's constructor returns the value
			t = g.owner.Underlying.Type
		}
		if ended {
			g.code.Op(returnOp(t))
			return
		}
		g.ret(t)
	case syntax.BREAK, syntax.CONTINUE:
		i := len(g.loops) - 1
		for i > 0 && g.loops[i].node != x.Loop {
			i--
		}
		loop := g.loops[i]
		ended := g.leaveGrouped(g.loopTries(i), loop.groups, false)
		if g.code.Reachable() && g.code.Depth() < loop.depth {
			panic("a break or continue leaves an inlined function whose code spilled the stack")
		}
		g.code.PopTo(loop.depth) // values an inlined lambda's code left
		if !ended {
			g.endGroups(loop.groups)
		}
		if x.Kind == syntax.BREAK {
			g.code.Jump(cf.GOTO, loop.brk)
		} else {
			g.code.Jump(cf.GOTO, loop.cont)
		}
	}
}

// tailCall generates a tailrec function's call of itself in tail
// position, as kotlinc does: the arguments, in the order of the
// parameters and with zeros for omitted ones, are stored in the
// parameters, a new receiver of an extension function in its receiver,
// the omitted ones get their default values, which can read the new
// values of the parameters before them, and the code jumps back to the
// start of the body.
func (g *gen) tailCall(x *syntax.Call, t *tailrec) {
	f, fd := x.Sym, t.fd
	m, recv := x.Fun.(*syntax.Member)
	if recv {
		if isThis(m.X) || fd.RecvSym == nil {
			recv = false
		}
	}
	g.contextArgs(x, f)
	if recv {
		g.exprAs(m.X, f.Recv)
	}
	mask := g.callArgs(x, f)
	for i := len(f.Params) - 1; i >= 0; i-- {
		g.storeArg(f, i, mask)
	}
	if recv {
		g.code.Local(storeOp(fd.RecvSym.Type), g.slot(fd.RecvSym))
	}
	for i := len(f.Contexts) - 1; i >= 0; i-- {
		p := f.Contexts[i]
		g.code.Local(storeOp(p.Type), g.slot(p))
	}
	for i, p := range f.Params {
		if mask.has(len(f.Contexts)+i) && fd.Params[i].Default != nil {
			g.argAs(fd.Params[i].Default, p.Type)
			g.code.Local(storeOp(p.Type), g.slot(p))
		}
	}
	// From an inlined lambda's return: the finally blocks of the inlined
	// bodies' trys run, and the values their code left are dropped.
	g.leaveTries(0)
	g.code.PopTo(0)
	g.code.Jump(cf.GOTO, t.start)
}

// isThis reports whether x is this, of the class or a receiver, rather
// than an object a class's header names this.
func isThis(x syntax.Expr) bool {
	t, ok := x.(*syntax.This)
	return ok && t.Obj == nil
}
