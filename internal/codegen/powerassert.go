package codegen

import (
	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// explains are the calls around the code that the power-assert plugin
// gives a message, from the innermost (see syntax.Explain).
type explains struct {
	e     *syntax.Explain
	outer *explains
}

// of returns the call whose message shows the value of x, and which of
// its values it is.
func (s *explains) of(x any) (*syntax.Explain, int) {
	for ; s != nil; s = s.outer {
		if i, ok := s.e.At[x]; ok {
			return s.e, i
		}
	}
	return nil, 0
}

// explainedExpr generates x and keeps its value as the i-th of e.
func (g *gen) explainedExpr(x syntax.Expr, e *syntax.Explain, i int) {
	saved := g.explaining
	g.explained, g.explaining = x, x
	g.expr(x)
	g.explaining = saved
	if !g.code.Reachable() {
		return
	}
	g.keepValue(x.Type(), e, i)
}

// keepValue keeps the value of type t on the stack as the i-th of e.
func (g *gen) keepValue(t types.Type, e *syntax.Explain, i int) {
	c := g.code
	any := types.AnyType.Nullable()
	if t.K == types.Unit && !t.N {
		c.FieldInsn(cf.GETSTATIC, "kotlin/Unit", "INSTANCE", "Lkotlin/Unit;")
	} else {
		if size(t) == 2 {
			c.Op(cf.DUP2)
		} else {
			c.Op(cf.DUP)
		}
		g.coerce(t, any)
	}
	slot := c.AllocLocal(objectDesc)
	c.Local(cf.ASTORE, slot)
	g.loadStorage(e.Var)
	c.Iconst(int32(i))
	c.Local(cf.ALOAD, slot)
	c.Op(cf.AASTORE)
	g.loadStorage(e.Var)
	c.Iconst(int32(e.N + i))
	c.Sconst("")
	c.Op(cf.AASTORE)
}
