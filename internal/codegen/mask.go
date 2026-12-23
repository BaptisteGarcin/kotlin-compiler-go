package codegen

import (
	"slices"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Masks of omitted arguments.
//
// A call that leaves out arguments calls a function's name$default method,
// or a constructor for omitted arguments, with a mask whose bit i is set
// if the argument of parameter i is omitted, and an unused marker. As
// kotlinc writes them, context parameters come first in the bits, but not
// the receivers, and the mask is an int for every 32 parameters: a
// function of 70 parameters takes three.

// argMask is the mask of a call's omitted arguments, 32 bits a word. Nil
// is none.
type argMask []uint32

// objMarker and ctorMarker are the unused markers that name$default
// methods and constructors for omitted arguments take after their masks.
const (
	objMarker  = "Ljava/lang/Object;"
	ctorMarker = "Lkotlin/jvm/internal/DefaultConstructorMarker;"
)

// set sets bit i.
func (m *argMask) set(i int) {
	for len(*m) <= i/32 {
		*m = append(*m, 0)
	}
	(*m)[i/32] |= 1 << (i % 32)
}

// has reports whether bit i is set.
func (m argMask) has(i int) bool {
	return i >= 0 && i/32 < len(m) && m[i/32]&(1<<(i%32)) != 0
}

// any reports whether any bit is set.
func (m argMask) any() bool {
	for _, w := range m {
		if w != 0 {
			return true
		}
	}
	return false
}

// word returns the int of bits 32*k to 32*k+31.
func (m argMask) word(k int) int32 {
	if k < len(m) {
		return int32(m[k])
	}
	return 0
}

// bits31 returns the int of bits 31*k to 31*k+30, as a composable
// function's masks hold them.
func (m argMask) bits31(k int) int32 {
	var w int32
	for b := range 31 {
		if m.has(31*k + b) {
			w |= 1 << b
		}
	}
	return w
}

// allMask returns a mask with bits 0 to n-1 set.
func allMask(n int) argMask {
	var m argMask
	for i := range n {
		m.set(i)
	}
	return m
}

// defaultsDesc returns descriptor d of a function that takes params with
// the masks of n parameters and marker, a descriptor, added after its
// parameters: that of the method for omitted arguments, which takes some
// parameters boxed (see types.BoxedDefault).
func defaultsDesc(d string, params []*types.VarSym, n int, marker string) string {
	if slices.ContainsFunc(params, types.BoxedDefault) {
		d = types.BoxDefaults(d, params)
	}
	i := strings.IndexByte(d, ')')
	return d[:i] + strings.Repeat("I", types.MaskInts(n)) + marker + d[i:]
}

// boxHeld boxes the value of type t on the stack, a primitive or a value
// class's underlying value, and unboxHeld unboxes it again.
func (g *gen) boxHeld(t types.Type) {
	if types.Unboxed(t) {
		g.boxValue(t)
		return
	}
	g.box(t)
}

func (g *gen) unboxHeld(t types.Type) {
	if types.Unboxed(t) {
		g.unboxValue(t)
		return
	}
	g.unbox(t)
}

// boxDefault boxes the value of parameter p on the stack if the method for
// omitted arguments, to which it is passed, takes it so.
func (g *gen) boxDefault(p *types.VarSym) {
	if types.BoxedDefault(p) {
		g.boxHeld(p.Type)
	}
}

// storeArg pops the argument that callArgs pushed for parameter i of f, of
// a call whose omitted arguments mask holds, into the parameter's local,
// for code that copies f's body rather than call name$default.
func (g *gen) storeArg(f *types.FunSym, i int, mask argMask) {
	p := f.Params[i]
	if types.BoxedDefault(p) && (mask.any() || f.Composable) {
		if mask.has(len(f.Contexts) + i) {
			g.code.Op(cf.POP) // null: its default value is stored later
			return
		}
		g.unboxHeld(p.Type)
	}
	g.code.Local(storeOp(p.Type), g.slot(p))
}

// omit pushes the argument that stands for parameter p where it is
// omitted: a zero, or null for one passed as a reference.
func (g *gen) omit(p *types.VarSym) {
	if types.BoxedDefault(p) {
		g.code.Op(cf.ACONST_NULL)
		return
	}
	g.zero(paramDesc(p.Type))
}

// pushMask pushes the masks of mask of n parameters, and the marker, null.
func (g *gen) pushMask(m argMask, n int) {
	for k := range types.MaskInts(n) {
		g.code.Iconst(m.word(k))
	}
	g.code.Op(cf.ACONST_NULL)
}

// allocMasks allocates the locals of the masks of n parameters, and of the
// marker, of type marker, and returns the masks'.
func (g *gen) allocMasks(n int, marker string) []int {
	masks := make([]int, types.MaskInts(n))
	for k := range masks {
		masks[k] = g.code.AllocLocal("I")
	}
	g.code.AllocLocal(marker)
	return masks
}

// jumpIfPassed jumps to skip if bit i of the masks in locals masks is
// clear: the argument was passed.
func (g *gen) jumpIfPassed(masks []int, i int, skip *cf.Label) {
	g.code.Local(cf.ILOAD, masks[i/32])
	g.code.Iconst(int32(uint32(1) << (i % 32)))
	g.code.Op(cf.IAND)
	g.code.Jump(cf.IFEQ, skip)
}
