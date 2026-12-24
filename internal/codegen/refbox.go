package codegen

import (
	"math"
	"runtime"
	"sync"
	"weak"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// A captured var (see types.VarSym.Boxed) is shared between the code
// that declares it and the lambdas, objects, local functions and
// coroutines that capture it through a holder. As kotlinc's, the holder
// is a kotlin.jvm.internal.Ref: an IntRef for an Int (or a value class
// over one), a LongRef, ..., and an ObjectRef for references, whose
// element is an Object. Without the standard library, which has the Ref
// classes, it is a one-element array of the var's type.

// refPackage is the internal name prefix of the Ref classes.
const refPackage = "kotlin/jvm/internal/Ref$"

// objectRefDesc is the descriptor of an ObjectRef.
const objectRefDesc = "L" + refPackage + "ObjectRef;"

// refClasses are the Ref classes, by the descriptor of their element.
var refClasses = map[byte]string{
	'I': refPackage + "IntRef", 'J': refPackage + "LongRef", 'F': refPackage + "FloatRef",
	'D': refPackage + "DoubleRef", 'C': refPackage + "CharRef", 'B': refPackage + "ByteRef",
	'S': refPackage + "ShortRef", 'Z': refPackage + "BooleanRef",
}

// arrayBoxes holds the captured vars of compilations without the standard
// library, whose holders are arrays, by weak pointer: an entry goes with
// its var. declareBox adds a var where it is declared, which comes before
// any code that captures it.
var arrayBoxes sync.Map // weak.Pointer[types.VarSym] -> struct{}

// useArrayBox records that v's holder is an array.
func useArrayBox(v *types.VarSym) {
	k := weak.Make(v)
	if _, loaded := arrayBoxes.LoadOrStore(k, struct{}{}); !loaded {
		runtime.AddCleanup(v, func(k weak.Pointer[types.VarSym]) { arrayBoxes.Delete(k) }, k)
	}
}

// arrayBoxed reports whether the holder of captured var v is an array.
func arrayBoxed(v *types.VarSym) bool {
	_, ok := arrayBoxes.Load(weak.Make(v))
	return ok
}

// refClass returns the internal name of the Ref class that holds a value
// of descriptor d.
func refClass(d string) string {
	if c, ok := refClasses[d[0]]; ok && len(d) == 1 {
		return c
	}
	return refPackage + "ObjectRef"
}

// refElemDesc returns the descriptor of the element field of the Ref
// class holding a value of descriptor d.
func refElemDesc(d string) string {
	if len(d) == 1 {
		return d
	}
	return objectDesc
}

// boxDesc returns the descriptor of the holder of captured var v.
func boxDesc(v *types.VarSym) string {
	if arrayBoxed(v) {
		return "[" + desc(v.Type)
	}
	return "L" + refClass(desc(v.Type)) + ";"
}

// declareBox creates the holder of captured var s.Sym, in its slot, with
// its initial value, if any. kotlinc doesn't store a constant default
// value, which the new Ref has.
func (g *gen) declareBox(s *syntax.VarStmt) {
	v, t := s.Sym, s.Sym.Type
	if !g.shared.opts.Stdlib {
		useArrayBox(v)
	}
	g.setSlot(v, g.code.AllocLocal(storageDesc(v)))
	g.named(v)
	if arrayBoxed(v) {
		g.code.Iconst(1)
		g.newArray("[" + desc(t))
		if s.Init != nil {
			g.code.Op(cf.DUP)
			g.code.Iconst(0)
			g.exprAs(s.Init, t)
			g.elemStore("[" + desc(t))
		}
		g.code.Local(cf.ASTORE, g.slot(v))
		return
	}
	c := refClass(desc(t))
	g.code.New(c)
	g.code.Op(cf.DUP)
	g.code.Invoke(cf.INVOKESPECIAL, c, "<init>", "()V")
	g.code.Local(cf.ASTORE, g.slot(v))
	if s.Init == nil || defaultLocalInit(t, s.Init) {
		return
	}
	g.code.Local(cf.ALOAD, g.slot(v))
	g.exprAs(s.Init, t)
	g.boxPut(v)
}

// defaultLocalInit reports whether init, the initializer of a captured
// var of type t, is the default value of its Ref's element: a constant
// zero, false or '\u0000' (not -0.0), or null.
func defaultLocalInit(t types.Type, init syntax.Expr) bool {
	if _, null := init.(*syntax.NullLit); null {
		return true
	}
	if len(desc(t)) != 1 {
		return false
	}
	if lit, ok := init.(*syntax.IntLit); ok && lit.Unsigned {
		return lit.Val == 0
	}
	switch v, _ := constOf(init, 0); v := v.(type) {
	case int64:
		return v == 0
	case bool:
		return !v
	case float64:
		return math.Float64bits(v) == 0
	case float32:
		return math.Float32bits(v) == 0
	}
	return false
}

// boxIndex pushes, after the holder of captured var v, what else reading
// or writing its value takes: an array's index.
func (g *gen) boxIndex(v *types.VarSym) {
	if arrayBoxed(v) {
		g.code.Iconst(0)
	}
}

// boxRecv returns the number of stack values that address the value of
// captured var v: its holder, and an array's index.
func boxRecv(v *types.VarSym) int {
	if arrayBoxed(v) {
		return 2
	}
	return 1
}

// boxGet loads the value of captured var v; its holder, and boxIndex's
// index, are on the stack.
func (g *gen) boxGet(v *types.VarSym) {
	d := desc(v.Type)
	if arrayBoxed(v) {
		g.elemLoad("[" + d)
		return
	}
	g.code.FieldInsn(cf.GETFIELD, refClass(d), "element", refElemDesc(d))
	if len(d) > 1 && d != objectDesc {
		g.code.Checkcast(className(d))
	}
}

// boxPut stores the value on the stack into captured var v; its holder,
// and boxIndex's index, are under it.
func (g *gen) boxPut(v *types.VarSym) {
	d := desc(v.Type)
	if arrayBoxed(v) {
		g.elemStore("[" + d)
		return
	}
	g.code.FieldInsn(cf.PUTFIELD, refClass(d), "element", refElemDesc(d))
}
