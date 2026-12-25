package check

import (
	"fmt"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

func (c *Checker) assignable(from, to types.Type, p syntax.Pos, name string) {
	if c.pclaSub != nil {
		// A fixup run again with what a builder's variables were inferred
		// as (see pclaCommit) has the types it was made with.
		from, to = c.pclaSub.Apply(from), c.pclaSub.Apply(to)
	}
	if !c.subtype(from, to) {
		if from.K == types.Null && strings.HasSuffix(name, "_TYPE_MISMATCH") {
			// kotlinc names null where a non-null value is expected so,
			// whatever expects it.
			name = "NULL_FOR_NONNULL_TYPE"
		}
		f, t := c.distinctTypes(from, to)
		c.errorf(p, name, "type mismatch: inferred type is %s but %s was expected", f, t)
	}
}

// distinctTypes returns types a and b to print, or where their texts
// would be the same, their texts with their classes' qualified names, as
// kotlinc renders java.util.List<Int> and kotlin.collections.List<Int>.
// The types themselves are kept otherwise: a builder's lambda renders
// its errors' types again with what its variables are inferred as (see
// pclaLate).
func (c *Checker) distinctTypes(a, b types.Type) (any, any) {
	as, bs := a.String(), b.String()
	if as != bs {
		return a, b
	}
	return c.qualifiedTypeText(a, as), c.qualifiedTypeText(b, bs)
}

// qualifiedTypeText returns text s of type t with its class's qualified
// name for its simple one: the Kotlin one of a class Kotlin code sees as
// a built-in type, other than the Java class itself (see keptJavaClass).
func (c *Checker) qualifiedTypeText(t types.Type, s string) string {
	if t.K != types.Class || t.C == nil || t.C.Anonymous || t.C.Local {
		return s
	}
	name := t.C.KotlinName
	if name == "" {
		name = t.C.Name
		if k, ok := kotlinOfJavaLang[name]; ok && !t.C.JavaItself {
			name = k
		}
	}
	short := t.C.DisplayName()
	if !strings.HasPrefix(s, short) {
		return s
	}
	return internalToDotted.Replace(name) + s[len(short):]
}

// assignableExpr checks, as assignable, that expression x of type from
// can be assigned to a to. As kotlinc does, only a null literal is
// NULL_FOR_NONNULL_TYPE: another value of type Nothing?, as a variable
// smart cast by x == null, is a mismatch of what expects it.
func (c *Checker) assignableExpr(from, to types.Type, x syntax.Expr, p syntax.Pos, name string) {
	if c.unstableFits(x, from, to) || c.javaClassFits(x, from, to) {
		return
	}
	n := len(c.errs)
	c.assignable(from, to, p, name)
	if len(c.errs) == n+1 {
		c.emptyLambdaResult(c.errs[n], x, to)
	}
	if isNullLit(x) {
		return
	}
	for _, e := range c.errs[n:] {
		if e.Name == "NULL_FOR_NONNULL_TYPE" {
			e.Name = name
		}
	}
}

// emptyLambdaResult renames mismatch e of value x, expected of type to, a
// call whose result is its lambda's, as run { }, with a lambda without
// statements: as K2, which gives the lambda the expected type first, its
// Unit is a mismatch of the lambda's whole function type,
// ARGUMENT_TYPE_MISMATCH (see resultMismatch).
func (c *Checker) emptyLambdaResult(e *syntax.Error, x syntax.Expr, to types.Type) {
	call, ok := x.(*syntax.Call)
	if !ok || call.Sym == nil || len(call.Args) == 0 || !call.Sym.Ret.IsParam() || call.Sym.Ret.N {
		return
	}
	l, ok := call.Args[len(call.Args)-1].(*syntax.Lambda)
	if !ok || l.Anon || l.Body == nil || len(l.Body.Stmts) != 0 {
		return
	}
	lt := l.Type()
	if !lt.IsFunc() || lt.A.Get(lt.A.Len()-1).T.K != types.Unit {
		return
	}
	if !slices.ContainsFunc(call.Sym.Params, func(p *types.VarSym) bool {
		return p.Type.IsFunc() && p.Type.A.Get(p.Type.A.Len()-1).T == call.Sym.Ret
	}) {
		return
	}
	args := slices.Clone(lt.A.List)
	args[len(args)-1] = types.Arg{T: to}
	want := types.GenericType(lt.C, args)
	want.E = lt.E
	e.Name, e.Pos = "ARGUMENT_TYPE_MISMATCH", l.P
	e.Msg = fmt.Sprintf("argument type mismatch: actual type is '%s', but '%s' was expected", lt, want)
}
