package check

import (
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// actualAlias checks the right side of actual typealias d, as K2's
// FirActualTypeAliasChecker does, whether or not an expect class matches
// it: it names a class, not another typealias
// (ACTUAL_TYPE_ALIAS_NOT_TO_CLASS), whose type parameters have no
// declaration-site variance, with the typealias's own type parameters,
// in order, as its type arguments, without projections, and is neither
// Nothing nor nullable; nor an annotation of the kotlin,
// kotlin.annotation or kotlin.internal packages, which common code sees
// anyway (ACTUAL_TYPEALIAS_TO_SPECIAL_ANNOTATION), nor kotlin.NonError.
//
// As K2's, which checks the abbreviation a typealias written on the
// right side keeps, the checks of another typealias are of its type as
// written: its arguments and its ?.
func (c *Checker) actualAlias(d *syntax.TypeAliasDecl) {
	a, ref := d.Sym, d.Type
	if a == nil || ref == nil || ref.Ret != nil || ref.Known != nil {
		return
	}
	at := modPos(d.Written, "actual", d.P)
	if ref.Outer == nil {
		if other := c.lookupAlias(ref.Name); other != nil && other != a {
			c.errorf(at, "ACTUAL_TYPE_ALIAS_NOT_TO_CLASS", "right-hand side of 'actual' type alias must be a class, not another type alias")
			c.actualAliasArgs(at, a, ref.Args, nil)
			if ref.Nullable {
				c.errorf(at, "ACTUAL_TYPE_ALIAS_TO_NULLABLE_TYPE", "right-hand side of 'actual' type alias cannot be a nullable type")
			}
			return
		}
	}
	t := a.Type
	switch t.K {
	case types.Nothing:
		c.errorf(at, "ACTUAL_TYPE_ALIAS_TO_NOTHING", "right-hand side of 'actual' type alias cannot be of type 'kotlin.Nothing'")
		return
	case types.Null:
		// Nothing?, which K2's isNothing isn't.
		c.errorf(at, "ACTUAL_TYPE_ALIAS_TO_NULLABLE_TYPE", "right-hand side of 'actual' type alias cannot be a nullable type")
		return
	case types.Invalid, types.TypeParam, types.TypeVar:
		return
	}
	if t.K == types.Class && t.C != nil {
		for _, p := range t.C.TypeParams {
			if p.Var != types.Inv {
				c.errorf(at, "ACTUAL_TYPE_ALIAS_TO_CLASS_WITH_DECLARATION_SITE_VARIANCE", "aliased class cannot have type parameters with declaration-site variance")
				break
			}
		}
		var args []types.Arg
		if t.A != nil {
			args = t.A.List
		}
		c.actualAliasArgs(at, a, nil, args)
	}
	if t.N {
		c.errorf(at, "ACTUAL_TYPE_ALIAS_TO_NULLABLE_TYPE", "right-hand side of 'actual' type alias cannot be a nullable type")
	}
	if t.K != types.Class || t.C == nil {
		return
	}
	if isAnnotationClass(t.C) {
		name := t.C.Name
		if k := t.C.KotlinName; k != "" {
			name = k
		}
		pkg := ""
		if i := strings.LastIndexByte(name, '/'); i >= 0 {
			pkg = name[:i]
		}
		switch pkg {
		case "kotlin", "kotlin/annotation", "kotlin/internal":
			c.errorf(ref.P, "ACTUAL_TYPEALIAS_TO_SPECIAL_ANNOTATION", "'actual typealias' to annotation which affects code compilation can lead to incorrect behavior. Instead, use '%s' annotation directly", name)
		}
	}
	if t.C == c.u.nonError {
		c.errorf(at, "ACTUAL_TYPEALIAS_TO_NON_ERROR", "'actual typealias' cannot expand to 'NonError'")
	}
}

// actualAliasArgs checks the type arguments of actual typealias a's
// right side, written (another typealias's) or resolved (a class's): no
// projections (ACTUAL_TYPE_ALIAS_WITH_USE_SITE_VARIANCE), and a's type
// parameters in order (ACTUAL_TYPE_ALIAS_WITH_COMPLEX_SUBSTITUTION), of
// which an argument that isn't one may only be a type without
// arguments, as K2 checks them.
func (c *Checker) actualAliasArgs(at syntax.Pos, a *types.AliasSym, written []*syntax.TypeArg, args []types.Arg) {
	n := len(args)
	if written != nil {
		n = len(written)
	}
	projected, complex := false, len(a.TypeParams) != n
	for i := 0; i < n; i++ {
		if written != nil {
			w := written[i]
			if w.Variance != types.Inv {
				projected = true
				continue
			}
			if complex || w.Type == nil {
				continue
			}
			if p := c.aliasParam(a, w.Type); p != nil {
				complex = p != a.TypeParams[i]
			} else if len(w.Type.Args) > 0 || w.Type.Ret != nil {
				complex = true
			}
			continue
		}
		arg := args[i]
		if arg.V != types.Inv {
			projected = true
			continue
		}
		switch {
		case complex:
		case arg.T.IsParam():
			complex = arg.T.Param() != a.TypeParams[i]
		case arg.T.K == types.Class && arg.T.A != nil && len(arg.T.A.List) > 0:
			complex = true
		}
	}
	if projected {
		c.errorf(at, "ACTUAL_TYPE_ALIAS_WITH_USE_SITE_VARIANCE", "right-hand side of 'actual' type alias cannot contain use-site variance or star projections")
	}
	if complex {
		c.errorf(at, "ACTUAL_TYPE_ALIAS_WITH_COMPLEX_SUBSTITUTION", "type arguments on the right-hand side of 'actual' type alias must be its type parameters in the same order, e.g. 'actual typealias Foo<A, B> = Bar<A, B>'")
	}
}

// aliasParam returns the type parameter of typealias a that ref names,
// or nil.
func (c *Checker) aliasParam(a *types.AliasSym, ref *syntax.TypeRef) *types.TypeParamSym {
	if ref.Outer != nil || len(ref.Args) > 0 || ref.Ret != nil || ref.Nullable {
		return nil
	}
	for _, p := range a.TypeParams {
		if p.Name == ref.Name {
			return p
		}
	}
	return nil
}
