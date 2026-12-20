package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// A call with named arguments that its only candidate doesn't take is
// reported as K2 reports it: its arguments are mapped to the parameters
// one by one, as FirCallArgumentsProcessor maps them, each argument that
// has no place is reported where it is, the parameters left without a
// value at the call, and the arguments that have one are checked
// against it.

// argMapping is how the arguments of a call map to its callee's
// parameters (see mapFIR).
type argMapping struct {
	param []int    // for each argument, its parameter's index, or -1
	errs  []argErr // the arguments that have no place, in order
	// missing are the parameters that get no value and need one.
	missing []*types.VarSym
	// ctxNamed are the names of the context parameters that named
	// arguments are passed for, which ExplicitContextArguments allows.
	ctxNamed []string
}

// argErr is an argument of a call that has no place among its callee's
// parameters, and kotlinc's name for why.
type argErr struct {
	i    int
	diag string
}

// mapFIR maps the arguments of call x to f's parameters, as K2 does:
//
//   - A positional argument takes the next parameter, a vararg all of
//     those that follow, unless one follows a named argument out of its
//     own position (MIXING_NAMED_AND_POSITIONAL_ARGUMENTS) or there's
//     none left (TOO_MANY_ARGUMENTS).
//   - A named argument takes the parameter of its name, unless there is
//     none (NAMED_PARAMETER_NOT_FOUND) or it has one already
//     (ARGUMENT_PASSED_TWICE). In its own position, positional arguments
//     can follow it.
//   - A trailing lambda takes the last parameter, unless that has an
//     argument (TOO_MANY_ARGUMENTS) or is a vararg
//     (VARARG_OUTSIDE_PARENTHESES).
//   - An empty argument, f(, b), which a syntax error left, takes a
//     positional argument's place if there is one, and is dropped
//     otherwise.
//
// The parameters without a value, a default or a vararg are missing,
// unless the last argument is empty: the call was cut short, f(a, .
func mapFIR(f *types.FunSym, x *syntax.Call) argMapping {
	ps := f.Params
	npos := positional(f) // a view's context parameters take named ones only
	m := argMapping{param: make([]int, len(x.Args))}
	used := make([]bool, len(ps))
	pi, named := 0, false
	take := func(i, j int) {
		m.param[i] = j
		used[j] = true
	}
	for i, a := range x.Args {
		m.param[i] = -1
		name := x.Name(i)
		switch {
		case x.Trailing() && i == len(x.Args)-1:
			switch last := npos - 1; {
			case last < 0 || used[last]:
				m.errs = append(m.errs, argErr{i, "TOO_MANY_ARGUMENTS"})
			case ps[last].Vararg:
				m.errs = append(m.errs, argErr{i, "VARARG_OUTSIDE_PARENTHESES"})
			default:
				take(i, last)
			}
		case name == "" && syntax.IsInvalid(a):
			if !named && pi < npos {
				take(i, pi)
				if !ps[pi].Vararg {
					pi++
				}
			}
		case name == "":
			switch {
			case named:
				m.errs = append(m.errs, argErr{i, "MIXING_NAMED_AND_POSITIONAL_ARGUMENTS"})
			case pi >= npos:
				m.errs = append(m.errs, argErr{i, "TOO_MANY_ARGUMENTS"})
			default:
				take(i, pi)
				if !ps[pi].Vararg {
					pi++
				}
			}
		default:
			j := paramIndex(ps, name)
			switch {
			case j < 0 && contextIndex(f.Contexts, name) >= 0:
				// An explicit context argument, which needs
				// ExplicitContextArguments (Kotlin 2.6): as kotlinc,
				// the argument is reported and passes nothing.
				m.errs = append(m.errs, argErr{i, "UNSUPPORTED_FEATURE"})
				m.ctxNamed = append(m.ctxNamed, name)
				named = true
			case j < 0:
				m.errs = append(m.errs, argErr{i, "NAMED_PARAMETER_NOT_FOUND"})
				named = true
			case used[j]:
				m.errs = append(m.errs, argErr{i, "ARGUMENT_PASSED_TWICE"})
				named = true
			case j == pi && j < npos && !named:
				take(i, j)
				pi++ // in its own position, a vararg's spread array among them
			default:
				take(i, j)
				named = true
			}
		}
	}
	if len(x.Args) > 0 && syntax.IsInvalid(x.Args[len(x.Args)-1]) {
		return m
	}
	for j, p := range ps {
		if !used[j] && !p.Vararg && !p.Default {
			m.missing = append(m.missing, p)
		}
	}
	return m
}

// mappedArgErrors reports call x, of the function name, with named
// arguments, which no candidate of cands takes, as K2 does if there is
// one candidate (see mapFIR), and checks its arguments; it reports
// whether it did. A call that maps without an error is left to the
// caller.
func (c *Checker) mappedArgErrors(x *syntax.Call, name string, cands []callee) bool {
	var f *types.FunSym
	for _, cl := range cands {
		if cl.f.Hidden {
			continue
		}
		if f != nil {
			return false
		}
		f = cl.f
	}
	switch {
	case f == nil, f.Name == "invoke" && f.Owner != nil && f.Owner.Func:
		return false // a function type's invoke: see funTypeNamedArgs
	case javaNamed(f):
		return false // NAMED_ARGUMENTS_NOT_ALLOWED
	case slices.ContainsFunc(x.Args, isSpread):
		return false
	}
	for i := range x.Args {
		if n := x.Name(i); n != "" && paramIndex(f.Params, n) < 0 && c.ambiguousParamName(x, cands, n) {
			return false // NAME_FOR_AMBIGUOUS_PARAMETER
		}
	}
	f = c.ctxView(f, x)
	m := mapFIR(f, x)
	if len(m.errs) == 0 && len(m.missing) == 0 {
		return false
	}
	c.argMapErrors(x, name, m)
	for _, p := range m.missing {
		c.errorf(calleePos(x), "NO_VALUE_FOR_PARAMETER", "no value passed for parameter '%s'", p.Name)
	}
	if c.u.features.On(langfeat.ExplicitContextArguments) {
		// The contexts not passed by name are looked for in scope.
		for _, cp := range f.Contexts {
			want := cp.Type
			if want.HasParams() {
				continue
			}
			if _, _, ok, _ := c.contextValue(x.P, func(t types.Type) bool { return c.subtype(t, want) }); !ok {
				c.errorf(x.Fun.Pos(), "NO_CONTEXT_ARGUMENT", "no context argument for '%s: %s' found", contextName(cp), cp.Type)
			}
		}
	} else if len(m.ctxNamed) == len(m.errs) && len(m.missing) == 0 {
		// Only explicit context arguments: the call is resolved without
		// them, so its contexts are looked for in scope.
		for _, cp := range f.Contexts {
			if !slices.Contains(m.ctxNamed, cp.Name) {
				continue
			}
			want := cp.Type
			if _, _, ok, _ := c.contextValue(x.P, func(t types.Type) bool { return c.subtype(t, want) }); !ok {
				c.errorf(x.Fun.Pos(), "NO_CONTEXT_ARGUMENT", "no context argument for '%s: %s' found", contextName(cp), cp.Type)
			}
		}
	}
	for i := range x.Args {
		want := noWant
		if j := m.param[i]; j >= 0 {
			want = f.Params[j].Type
			if f.Params[j].Vararg && x.Name(i) == "" {
				want = types.VarargElem(want)
			}
			if want.HasParams() || want.K == types.Invalid {
				want = noWant
			}
		}
		n := len(c.errs)
		c.mappedArg(x, i, want)
		if len(c.errs) > n && m.param[i] >= 0 && f.Params[m.param[i]].Vararg && x.Name(i) != "" {
			c.errorf(syntax.StartPos(x.Args[i]), "ASSIGNING_SINGLE_ELEMENT_TO_VARARG_IN_NAMED_FORM_FUNCTION_ERROR", "assigning single elements to varargs in named form is prohibited")
		}
	}
	return true
}

// argMapErrors reports the errors of mapping m of call x's arguments to
// the parameters of the function name (see mapFIR), at the arguments.
func (c *Checker) argMapErrors(x *syntax.Call, name string, m argMapping) {
	for _, e := range m.errs {
		p := x.Args[e.i].Pos()
		switch n := x.Name(e.i); e.diag {
		case "MIXING_NAMED_AND_POSITIONAL_ARGUMENTS":
			c.errorf(p, e.diag, "mixing named and positioned arguments is not allowed")
		case "TOO_MANY_ARGUMENTS":
			c.errorf(p, e.diag, "too many arguments for '%s'", name)
		case "VARARG_OUTSIDE_PARENTHESES":
			c.errorf(p, e.diag, "passing value as a vararg is only allowed inside a parenthesized argument list")
		case "NAMED_PARAMETER_NOT_FOUND":
			c.errorf(p, e.diag, "cannot find a parameter with this name: %s", n)
		case "UNSUPPORTED_FEATURE":
			c.errorf(p, e.diag, "The feature \"explicit context arguments\" is only available since language version 2.6")
		case "ARGUMENT_PASSED_TWICE":
			c.errorf(p, e.diag, "an argument is already passed for this parameter: %s", n)
		}
	}
}

// mappedArg checks argument i of call x against want, the type of the
// parameter it is passed to, or noWant: ARGUMENT_TYPE_MISMATCH if it
// isn't one. A lambda passed for a type no function value is is reported
// as such.
func (c *Checker) mappedArg(x *syntax.Call, i int, want types.Type) {
	if _, lambda := x.Args[i].(*syntax.Lambda); lambda && want != noWant {
		w := want.Flex().NonNull()
		if fn := w.K == types.Any || w.K == types.Invalid || w.IsParam() || w.K == types.Class && (w.IsFunc() || w.C.Interface || w.C.Func); !fn {
			// {} for an Int, which no function value is.
			c.argValue(&x.Args[i], noWant, nil)
			c.errorf(x.Args[i].Pos(), "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: a lambda is passed, but %s was expected", want)
			return
		}
	}
	arg := want
	if _, lambda := x.Args[i].(*syntax.Lambda); lambda && !want.Flex().NonNull().IsFunc() {
		arg = noWant
	}
	t := c.argValue(&x.Args[i], arg, nil)
	if want != noWant && t.K != types.Invalid && !c.subtype(t, want) {
		c.errorf(x.Args[i].Pos(), "ARGUMENT_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", t, want)
	}
}
