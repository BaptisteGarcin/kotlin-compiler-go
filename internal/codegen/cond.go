package codegen

import (
	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Conditions are generated as jumps: cond jumps to l if x evaluates to
// jumpIf and falls through otherwise.
func (g *gen) cond(x syntax.Expr, l *cf.Label, jumpIf bool) {
	if g.explain != nil {
		if e, _ := g.explain.of(x); e != nil && g.explaining != x {
			g.exprAs(x, types.BoolType)
			if jumpIf {
				g.code.Jump(cf.IFNE, l)
			} else {
				g.code.Jump(cf.IFEQ, l)
			}
			return
		}
	}
	switch x := x.(type) {
	case *syntax.BoolLit:
		if x.Val == jumpIf {
			g.code.Jump(cf.GOTO, l)
		}
		return
	case *syntax.Unary:
		if x.Op == syntax.NOT && x.Call == nil {
			g.cond(x.X, l, !jumpIf)
			return
		}
	case *syntax.Is:
		g.expr(x.X)
		g.instanceOf(x.X.Type(), x.Target)
		if x.Not == jumpIf {
			g.code.Jump(cf.IFEQ, l)
		} else {
			g.code.Jump(cf.IFNE, l)
		}
		return
	case *syntax.Binary:
		switch x.Op {
		case syntax.AND, syntax.OR:
			if x.Groups {
				g.groupedLogic(x)
				if jumpIf {
					g.code.Jump(cf.IFNE, l)
				} else {
					g.code.Jump(cf.IFEQ, l)
				}
				return
			}
			// a && b jumps on true only if both hold; a || b jumps on false
			// only if both fail. Otherwise each operand can jump directly.
			if (x.Op == syntax.AND) == jumpIf {
				skip := cf.NewLabel()
				g.cond(x.X, skip, !jumpIf)
				g.cond(x.Y, l, jumpIf)
				g.code.Place(skip)
			} else {
				g.cond(x.X, l, jumpIf)
				g.cond(x.Y, l, jumpIf)
			}
			return
		case syntax.EQ, syntax.NE, syntax.EQ_EQ_EQ, syntax.NOT_EQ_EQ:
			if g.safeEquals(x, l, jumpIf) {
				return
			}
			_, null := x.X.(*syntax.NullLit)
			g.equals(func() { g.expr(x.X) }, null, x.X.Type(), x.Y, x.OpType, x.Op, l, jumpIf)
			return
		case syntax.LT, syntax.GT, syntax.LE, syntax.GE:
			g.compare(x, l, jumpIf)
			return
		case syntax.IN, syntax.NOT_IN:
			if x.Call != nil {
				// y.contains(x)
				g.exprAs(x.Call, types.BoolType)
				if (x.Op == syntax.IN) == jumpIf {
					g.code.Jump(cf.IFNE, l)
				} else {
					g.code.Jump(cf.IFEQ, l)
				}
				return
			}
			vt := types.IntType
			if x.X.Type().Flex() == types.LongType {
				vt = types.LongType
			}
			slot := g.code.AllocLocal(desc(vt))
			eval := func() {
				g.exprAs(x.X, vt)
				g.code.Local(storeOp(vt), slot)
			}
			g.inRange(eval, func() { g.code.Local(loadOp(vt), slot) }, vt, x.Y.(*syntax.Binary), x.Op == syntax.IN, l, jumpIf)
			return
		}
	}
	g.exprAs(x, types.BoolType)
	if jumpIf {
		g.code.Jump(cf.IFNE, l)
	} else {
		g.code.Jump(cf.IFEQ, l)
	}
}

// groupedLogic pushes the value of a && b or a || b, whose right side
// runs in a replace group, and the code that skips it in an empty one: a
// jump can't leave the group.
func (g *gen) groupedLogic(x *syntax.Binary) {
	skip, end := cf.NewLabel(), join(types.BoolType)
	and := x.Op == syntax.AND
	g.cond(x.X, skip, !and)
	g.grouped(true, g.siteKey(x.P, "logic", 0), func() { g.exprAs(x.Y, types.BoolType) })
	g.code.Jump(cf.GOTO, end)
	g.code.Place(skip)
	g.grouped(true, g.siteKey(x.P, "logic", 1), func() {})
	if and {
		g.code.Iconst(0)
	} else {
		g.code.Iconst(1)
	}
	g.code.Place(end)
}

// negate maps a comparison to its opposite: < to >=, == to !=, and so on.
func negate(op syntax.Kind) syntax.Kind {
	switch op {
	case syntax.LT:
		return syntax.GE
	case syntax.GE:
		return syntax.LT
	case syntax.GT:
		return syntax.LE
	case syntax.LE:
		return syntax.GT
	case syntax.EQ:
		return syntax.NE
	}
	return syntax.EQ
}

var (
	intCmp  = [...]byte{syntax.EQ: cf.IF_ICMPEQ, syntax.NE: cf.IF_ICMPNE, syntax.LT: cf.IF_ICMPLT, syntax.GE: cf.IF_ICMPGE, syntax.GT: cf.IF_ICMPGT, syntax.LE: cf.IF_ICMPLE}
	zeroCmp = [...]byte{syntax.EQ: cf.IFEQ, syntax.NE: cf.IFNE, syntax.LT: cf.IFLT, syntax.GE: cf.IFGE, syntax.GT: cf.IFGT, syntax.LE: cf.IFLE}
)

// branchCompare compares the two values of type t on the stack and jumps
// to l if `a op b` is jumpIf.
func (g *gen) branchCompare(t types.Type, op syntax.Kind, l *cf.Label, jumpIf bool) {
	// The NaN-aware choice of dcmpg/dcmpl depends on the original operator.
	dcmp, fcmp := byte(cf.DCMPL), byte(cf.FCMPL)
	if op == syntax.LT || op == syntax.LE {
		dcmp, fcmp = cf.DCMPG, cf.FCMPG
	}
	if !jumpIf {
		op = negate(op)
	}
	switch t.K {
	case types.Int, types.Bool, types.Char, types.Byte, types.Short:
		g.code.Jump(intCmp[op], l)
	case types.Float:
		g.code.Op(fcmp)
		g.code.Jump(zeroCmp[op], l)
	case types.Long:
		g.code.Op(cf.LCMP)
		g.code.Jump(zeroCmp[op], l)
	case types.Double:
		g.code.Op(dcmp)
		g.code.Jump(zeroCmp[op], l)
	case types.String:
		g.code.Invoke(cf.INVOKEVIRTUAL, "java/lang/String", "compareTo", "(Ljava/lang/String;)I")
		g.code.Jump(zeroCmp[op], l)
	}
}

func (g *gen) compare(x *syntax.Binary, l *cf.Label, jumpIf bool) {
	if x.Call != nil {
		// x.compareTo(y), compared with 0.
		g.exprAs(x.Call, types.IntType)
		op := x.Op
		if !jumpIf {
			op = negate(op)
		}
		g.code.Jump(zeroCmp[op], l)
		return
	}
	if x.OpType.K == types.Class { // Comparable
		g.exprAs(x.X, x.OpType)
		g.exprAs(x.Y, types.AnyType.Nullable())
		g.code.InvokeInterface("java/lang/Comparable", "compareTo", "(Ljava/lang/Object;)I")
		op := x.Op
		if !jumpIf {
			op = negate(op)
		}
		g.code.Jump(zeroCmp[op], l)
		return
	}
	g.operandAs(x.X, x.OpType)
	g.operandAs(x.Y, x.OpType)
	g.branchCompare(x.OpType, x.Op, l, jumpIf)
}

// equals compares a value pushed by left (of type lt) with right, with op
// (==, !=, === or !==) and the comparison type chosen by the checker, and
// jumps to l if (left op right) == jumpIf. === compares references by
// identity, and primitives by value. pure tells that left has no effects
// that comparing with null may skip: the null literal's, or a load's.
func (g *gen) equals(left func(), pure bool, lt types.Type, right syntax.Expr, opType types.Type, op syntax.Kind, l *cf.Label, jumpIf bool) {
	eq := op == syntax.EQ || op == syntax.EQ_EQ_EQ
	wantEqual := eq == jumpIf // jump when the operands are equal
	rt := right.Type()
	if (op == syntax.EQ_EQ_EQ || op == syntax.NOT_EQ_EQ) && lt == rt && lt.IsPrimitive() {
		opType = lt // two values of T : Int
	}
	switch {
	case opType.K == types.Invalid:
		panic("unchecked equality")
	case opType.K == types.Null:
		// One side is the null literal: a null check on the other side.
		var other types.Type
		if rt.K == types.Null {
			left()
			other = lt
			if _, ok := right.(*syntax.NullLit); !ok {
				// A call whose result is Nothing?, which may have effects.
				g.expr(right)
				g.pop(rt)
			}
		} else {
			if !pure {
				// A call whose result is Nothing?, which may have
				// effects: foo(null) == foo(null) runs both.
				left()
				g.pop(lt)
			}
			g.expr(right)
			other = rt
		}
		if other.K == types.Null || !types.MayBeNull(other) && !nullableRef(other) {
			// null == null, or a value that can never be null.
			g.pop(other)
			if other.K == types.Null == wantEqual {
				g.code.Jump(cf.GOTO, l)
			}
			return
		}
		if wantEqual {
			g.code.Jump(cf.IFNULL, l)
		} else {
			g.code.Jump(cf.IFNONNULL, l)
		}
	case opType.N && mixedNumbers(lt, rt):
		// Numbers of two types, smart casts of which one may be null, as
		// numbers of the wider type: x is Double? && y is Int? && x == y.
		a, b := lt.Flex().NonNull(), rt.Flex().NonNull()
		left()
		g.coerce(lt, a.Nullable())
		g.exprAs(right, b.Nullable())
		g.areEqualAs(a, b, opType.NonNull())
		if wantEqual {
			g.code.Jump(cf.IFNE, l)
		} else {
			g.code.Jump(cf.IFEQ, l)
		}
	case opType.IsPrimitive():
		left()
		g.coerce(lt, opType)
		g.exprAs(right, opType)
		op := syntax.EQ
		if !wantEqual {
			op = syntax.NE
		}
		g.branchCompare(opType, op, l, true)
	case (op == syntax.EQ || op == syntax.NE) && specializedEquals(lt, rt):
		g.valueEquals(left, pure, lt, func(t types.Type) { g.exprAs(right, t) }, rt, wantEqual, l)
	default:
		ref := opType.Nullable()
		left()
		g.coerce(lt, ref)
		g.exprAs(right, ref)
		if op == syntax.EQ_EQ_EQ || op == syntax.NOT_EQ_EQ {
			if wantEqual {
				g.code.Jump(cf.IF_ACMPEQ, l)
			} else {
				g.code.Jump(cf.IF_ACMPNE, l)
			}
			return
		}
		if f := opType.NonNull(); f.K == types.Double || f.K == types.Float {
			// IEEE 754 equality of nullable numbers.
			g.areEqual(f)
		} else {
			g.refEquals()
		}
		if wantEqual {
			g.code.Jump(cf.IFNE, l)
		} else {
			g.code.Jump(cf.IFEQ, l)
		}
	}
}

// specializedEquals reports whether a == b, or a.equals(b), of a of type
// lt and b of type rt calls the value class's equals-impl0 or equals-impl,
// as kotlinc's specializeEqualsCall makes it: if a is of a value class
// type, and a or b is held unboxed.
func specializedEquals(lt, rt types.Type) bool {
	lt = types.HeldAs(lt)
	if !types.IsValue(lt) || rt.K == types.Null || rt.K == types.Nothing || rt.K == types.Invalid {
		return false
	}
	return types.Unboxed(lt) || types.Unboxed(rt)
}

// unsignedClass reports whether t is UInt, ULong, UByte or UShort.
func unsignedClass(t types.Type) bool {
	if t.K != types.Class {
		return false
	}
	switch t.C.Name {
	case "kotlin/UInt", "kotlin/ULong", "kotlin/UByte", "kotlin/UShort":
		return true
	}
	return false
}

// valueEquals compares, as kotlinc's specializeEqualsCall, a value of
// value class type lt that left pushes (and pushes again if pure) with
// one of type rt that right pushes as the type it is given, and jumps to
// l if they are equal == wantEqual. Two unsigned numbers compare as
// numbers; two values of one class held unboxed with the class's
// equals-impl0; others with its equals-impl, which takes the other boxed.
// A nullable side is null-checked first: a null left is equal to a null
// right, and a null right (held unboxed) to no left that isn't null.
func (g *gen) valueEquals(left func(), pure bool, lt types.Type, right func(types.Type), rt types.Type, wantEqual bool, l *cf.Label) {
	lt, rt = types.HeldAs(lt), types.HeldAs(rt)
	rightUnboxed := types.Unboxed(rt)
	leftNull, rightNull := lt.N, rightUnboxed && rt.N
	pushL, pushR := left, func() { right(rt) }
	if leftNull || rightNull {
		// Each side once, in temporaries, as kotlinc's irTemporary.
		if !pure {
			left()
			lv := g.code.AllocLocal(desc(lt))
			g.code.Local(storeOp(lt), lv)
			pushL = func() { g.code.Local(loadOp(lt), lv) }
			defer g.code.Retire(lv)
		}
		right(rt)
		rv := g.code.AllocLocal(desc(rt))
		g.code.Local(storeOp(rt), rv)
		pushR = func() { g.code.Local(loadOp(rt), rv) }
		defer g.code.Retire(rv)
	}
	done := cf.NewLabel()
	result := func(equal bool) {
		if equal == wantEqual {
			g.code.Jump(cf.GOTO, l)
		} else {
			g.code.Jump(cf.GOTO, done)
		}
	}
	if leftNull {
		nonNull := cf.NewLabel()
		pushL()
		g.code.Jump(cf.IFNONNULL, nonNull)
		if types.MayBeNull(rt) || nullableRef(rt) {
			pushR()
			if wantEqual {
				g.code.Jump(cf.IFNULL, l)
			} else {
				g.code.Jump(cf.IFNONNULL, l)
			}
			g.code.Jump(cf.GOTO, done)
		} else {
			result(false)
		}
		g.code.Place(nonNull)
	}
	if rightNull {
		nonNull := cf.NewLabel()
		pushR()
		g.code.Jump(cf.IFNONNULL, nonNull)
		result(false)
		g.code.Place(nonNull)
	}
	lnn := lt.NonNull()
	pushL()
	g.coerce(lt, lnn)
	ud := desc(lt.C.Underlying.Type)
	switch {
	case unsignedClass(lnn) && unsignedClass(rt) && rightUnboxed:
		pushR()
		g.coerce(rt, rt.NonNull())
		op := syntax.EQ
		if !wantEqual {
			op = syntax.NE
		}
		g.branchCompare(types.Repr(lnn), op, l, true)
		g.code.Place(done)
		return
	case rightUnboxed && rt.C == lt.C:
		pushR()
		g.coerce(rt, rt.NonNull())
		g.code.Invoke(cf.INVOKESTATIC, lt.C.Name, "equals-impl0", "("+ud+ud+")Z")
	default:
		pushR()
		g.coerce(rt, types.AnyType.Nullable())
		g.code.Invoke(cf.INVOKESTATIC, lt.C.Name, "equals-impl", "("+ud+"Ljava/lang/Object;)Z")
	}
	if wantEqual {
		g.code.Jump(cf.IFNE, l)
	} else {
		g.code.Jump(cf.IFEQ, l)
	}
	g.code.Place(done)
}

// valueEqualsCall reports whether x is a.equals(b) on a value of a value
// class type that kotlinc specializes as it does a == b (see
// specializedEquals), and if so generates it, leaving a Boolean of type
// x.T.
func (g *gen) valueEqualsCall(x *syntax.Call) bool {
	m, ok := x.Fun.(*syntax.Member)
	if !ok || m.Safe || x.Invoke || x.Sym == nil || x.Sym.Name != "equals" || len(x.Args) != 1 ||
		len(x.Sym.Params) != 1 || x.Sym.Ext || len(x.Sym.Contexts) != 0 || x.Sym.Owner == nil {
		return false
	}
	if _, ok := m.X.(*syntax.Super); ok {
		return false
	}
	lt, rt := m.X.Type(), x.Args[0].Type()
	if !specializedEquals(lt, rt) {
		return false
	}
	f, end := cf.NewLabel(), cf.NewLabel()
	g.valueEquals(func() { g.expr(m.X) }, false, lt, func(t types.Type) { g.exprAs(x.Args[0], t) }, rt, false, f)
	g.code.Iconst(1)
	g.code.Jump(cf.GOTO, end)
	g.code.Place(f)
	g.code.Iconst(0)
	g.code.Place(end)
	g.coerce(types.BoolType, x.T)
	return true
}

// safeEqual is the left side of a?.b == v, whose safe call leaves b's
// value, of type t, or jumps to null if a is null.
type safeEqual struct {
	m    *syntax.Member
	t    types.Type
	null *cf.Label
	used bool // set by safeCall, which generated m so
}

// safeEquals generates a?.b == v or a?.b != v, with b and v of one
// primitive type other than Float and Double, as kotlinc: if a is null,
// v isn't evaluated and the result is false for ==, true for !=. A
// constant v may come first: 0 == a?.b. It reports whether x is one.
func (g *gen) safeEquals(x *syntax.Binary, l *cf.Label, jumpIf bool) bool {
	if x.Op != syntax.EQ && x.Op != syntax.NE || g.explain != nil {
		return false
	}
	left, right := x.X, x.Y
	if safeMember(left) == nil && primitiveLit(left) {
		left, right = right, left
	}
	m, t, lt := safeMember(left), right.Type(), left.Type()
	if m == nil || !t.IsPrimitive() || t.K == types.Float || t.K == types.Double || lt.P || !lt.N || lt.NonNull() != t {
		return false
	}
	done := cf.NewLabel()
	ifNull := done
	if (x.Op == syntax.NE) == jumpIf {
		ifNull = l
	}
	c := &safeEqual{m: m, t: t, null: ifNull}
	saved := g.safeEq
	g.safeEq = c
	g.expr(left)
	g.safeEq = saved
	if !c.used {
		// Another kind of safe call: its value, null or boxed.
		ok := cf.NewLabel()
		g.code.Op(cf.DUP)
		g.code.Jump(cf.IFNONNULL, ok)
		g.code.Op(cf.POP)
		g.code.Jump(cf.GOTO, ifNull)
		g.code.Place(ok)
		g.coerce(lt, t)
	}
	g.exprAs(right, t)
	g.branchCompare(t, x.Op, l, jumpIf)
	g.code.Place(done)
	return true
}

// safeMember returns the member access or call of safe call x, or nil.
func safeMember(x syntax.Expr) *syntax.Member {
	switch x := x.(type) {
	case *syntax.Member:
		if x.Safe {
			return x
		}
	case *syntax.Call:
		if m, ok := x.Fun.(*syntax.Member); ok && m.Safe && !x.Invoke {
			return m
		}
	}
	return nil
}

// primitiveLit reports whether x is a literal of a primitive type.
func primitiveLit(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.IntLit, *syntax.CharLit, *syntax.BoolLit:
		return true
	case *syntax.Unary:
		_, ok := x.X.(*syntax.IntLit)
		return ok && x.Op == syntax.MINUS && x.Call == nil
	}
	return false
}

// inRange tests whether the value of type vt, Int or Long, pushed by load
// lies in range r, and jumps to l if (in range) == (in == jumpIf). The
// values are compared as Longs if one of them is. As with kotlinc, both
// bounds are evaluated, in order, before eval, if not nil, evaluates the
// value.
func (g *gen) inRange(eval, load0 func(), vt types.Type, r *syntax.Binary, in bool, l *cf.Label, jumpIf bool) {
	t := types.IntType
	if vt.Flex() == types.LongType || r.X.Type().Flex() == types.LongType || r.Y.Type().Flex() == types.LongType {
		t = types.LongType
	}
	if vt.IsIntersection() {
		// A T smart cast to Char, a Char & T: unboxed as a Char.
		for _, b := range vt.Param().Bounds {
			if b.IsPrimitive() {
				l := load0
				load0 = func() { l(); g.castErased(types.AnyType.Nullable(), b) }
				vt = b
				break
			}
		}
	}
	load := func() {
		load0()
		g.coerce(vt, t)
	}
	x, y := g.bound(r.X, t), g.bound(r.Y, t)
	if eval != nil {
		eval()
	}
	lo, hi := x, y
	hiOp := syntax.LE
	switch r.Op {
	case syntax.RANGE_LT, syntax.UNTIL:
		hiOp = syntax.LT
	case syntax.DOWN_TO:
		lo, hi = y, x
	}
	if in == jumpIf {
		// Jump to l when lo <= v && v hiOp hi.
		skip := cf.NewLabel()
		lo()
		load()
		g.branchCompare(t, syntax.LE, skip, false)
		load()
		hi()
		g.branchCompare(t, hiOp, l, true)
		g.code.Place(skip)
		return
	}
	// Jump to l when v is outside the range.
	lo()
	load()
	g.branchCompare(t, syntax.LE, l, false)
	load()
	hi()
	g.branchCompare(t, hiOp, l, false)
}

// bound returns a function that pushes range bound e as a t: e itself if
// it is a literal or a val, which may be evaluated later, or else a local
// e is stored in now.
func (g *gen) bound(e syntax.Expr, t types.Type) func() {
	switch e := e.(type) {
	case *syntax.IntLit, *syntax.CharLit:
		return func() { g.exprAs(e, t) }
	case *syntax.Unary:
		if _, ok := e.X.(*syntax.IntLit); ok && e.Op == syntax.MINUS && e.Call == nil {
			return func() { g.exprAs(e, t) }
		}
	case *syntax.Ident:
		if v := e.Sym; v != nil && e.Member == nil && e.Getter == nil && !v.Mutable && (v.Kind == types.Local || v.Kind == types.Param) {
			return func() { g.exprAs(e, t) }
		}
	}
	slot := g.code.AllocLocal(desc(t))
	g.exprAs(e, t)
	g.code.Local(storeOp(t), slot)
	return func() { g.code.Local(loadOp(t), slot) }
}

// mixedNumbers reports whether x and y are number types, nullable or
// not, of two kinds: Double? and Int.
func mixedNumbers(x, y types.Type) bool {
	x, y = x.Flex().NonNull(), y.Flex().NonNull()
	return x.IsNumeric() && y.IsNumeric() && x != y
}

// areEqual replaces two nullable Doubles or Floats, as f says, with
// whether they are equal as IEEE 754 says, or both null, 1 or 0, as
// Intrinsics.areEqual does.
func (g *gen) areEqual(f types.Type) {
	ref := desc(f.Nullable())
	if g.shared.opts.Stdlib {
		g.code.Invoke(cf.INVOKESTATIC, "kotlin/jvm/internal/Intrinsics", "areEqual", "("+ref+ref+")Z")
		return
	}
	g.areEqualAs(f, f, f)
}

// areEqualAs is areEqual for boxed numbers of types x and y, compared as
// numbers of type f.
func (g *gen) areEqualAs(x, y, f types.Type) {
	a, b := g.code.AllocLocal(desc(x.Nullable())), g.code.AllocLocal(desc(y.Nullable()))
	g.code.Local(cf.ASTORE, b)
	g.code.Local(cf.ASTORE, a)
	aSet, yes, no, end := cf.NewLabel(), cf.NewLabel(), cf.NewLabel(), cf.NewLabel()
	g.code.Local(cf.ALOAD, a)
	g.code.Jump(cf.IFNONNULL, aSet)
	g.code.Local(cf.ALOAD, b)
	g.code.Jump(cf.IFNULL, yes)
	g.code.Jump(cf.GOTO, no)
	g.code.Place(aSet)
	g.code.Local(cf.ALOAD, b)
	g.code.Jump(cf.IFNULL, no)
	g.code.Local(cf.ALOAD, a)
	g.unbox(x)
	g.convert(x, f)
	g.code.Local(cf.ALOAD, b)
	g.unbox(y)
	g.convert(y, f)
	g.branchCompare(f, syntax.EQ, no, false)
	g.code.Place(yes)
	g.code.Iconst(1)
	g.code.Jump(cf.GOTO, end)
	g.code.Place(no)
	g.code.Iconst(0)
	g.code.Place(end)
}

// refEquals compares the two references on the stack, as == does, and
// leaves whether they are equal: with the standard library by
// Intrinsics.areEqual, as kotlinc, which calls the first's equals if it
// isn't null, without by java.util.Objects.equals, which also takes an
// instance to equal itself.
func (g *gen) refEquals() {
	if g.shared.opts.Stdlib {
		g.code.Invoke(cf.INVOKESTATIC, intrinsics, "areEqual", "(Ljava/lang/Object;Ljava/lang/Object;)Z")
		return
	}
	g.code.Invoke(cf.INVOKESTATIC, "java/util/Objects", "equals", "(Ljava/lang/Object;Ljava/lang/Object;)Z")
}
