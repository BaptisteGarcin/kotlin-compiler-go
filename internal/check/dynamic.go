package check

import (
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// dynamicRecvCall checks call x of simple name id whose nearest implicit
// receiver is of Kotlin/JS's dynamic type, the receiver of fun
// dynamic.f(), and reports true if it did. As K2's dynamic scope, that
// receiver has a member of every name, which takes any arguments, so the
// call is its, before the members of the receivers outside and the
// top-level functions, unless a local variable or function has the name:
// its arguments are checked, and only a named argument passed twice
// makes it inapplicable (ARGUMENT_PASSED_TWICE), among the other
// candidates of the name (NONE_APPLICABLE) if there are some.
func (c *Checker) dynamicRecvCall(x *syntax.Call, id *syntax.Ident) bool {
	if len(c.recvs) == 0 || !isDynamic(c.recvs[len(c.recvs)-1].sym.Type) {
		return false
	}
	if _, _, isVar := c.scope.lookup(id.Name); isVar {
		return false
	}
	if fs, _ := c.scope.findFunsFor(id.Name, func([]*types.FunSym) bool { return true }); len(fs) > 0 {
		return false
	}
	twice := -1
	seen := map[string]bool{}
	for i := range x.Args {
		if name := x.Name(i); name != "" {
			if seen[name] && twice < 0 {
				twice = i
			}
			seen[name] = true
		}
	}
	if twice >= 0 {
		others := c.topFuns(id.Name)
		if c.cls != nil {
			others = append(others, c.javaMethods(c.cls, id.Name)...)
			if h := hiddenMethod(c.cls, id.Name, false); h != nil {
				others = append(others, h) // one the class can't see
			}
		}
		if len(others) > 0 {
			c.errorf(id.P, "NONE_APPLICABLE", "none of the following candidates is applicable: the dynamic call %s and its other candidates", id.Name)
		} else {
			c.errorf(id.P, "INAPPLICABLE_CANDIDATE", "inapplicable candidate: the dynamic call %s", id.Name)
		}
		c.errorf(x.Args[twice].Pos(), "ARGUMENT_PASSED_TWICE", "an argument is already passed for this parameter: %s", x.Name(twice))
	}
	c.args(x, nil)
	x.SetType(dynamicType)
	return true
}
