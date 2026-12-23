package check

import (
	"maps"
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// startTrial starts the check of a copy of a part of the tree (see
// cloneTree), made only for the types it gives, and returns what ends it:
// the errors and warnings the check reports, the objects and local
// classes it declares, which aren't the program's, and the jumps, returns
// and smart casts it notes of the code around are undone.
func (c *Checker) startTrial() (undo func()) {
	st := c.state
	n, nw, warned := len(c.errs), len(c.warns), maps.Clone(c.warned)
	a, checked, classes, anons := c.ambiguities, c.checked, c.classes, c.file.Anon
	anon, named, objs := maps.Clone(c.anonCount), maps.Clone(c.file.Named), maps.Clone(c.samObjs)
	c.checked = maps.Clone(checked)
	var loops []loopCtx
	for _, l := range c.loops {
		loops = append(loops, *l)
	}
	var lrets []lambdaResult
	for _, r := range c.lrets {
		lrets = append(lrets, *r)
	}
	var exprRets []exprRet
	if c.exprRets != nil {
		exprRets = *c.exprRets
	}
	var localCalls []localCall
	if c.localCalls != nil {
		localCalls = *c.localCalls
	}
	var narrows [][]narrow
	for s := c.scope; s != nil; s = s.parent {
		narrows = append(narrows, slices.Clip(s.narrows))
	}
	return func() {
		c.state = st
		c.errs, c.warns, c.warned = c.errs[:n], c.warns[:nw], warned
		c.ambiguities, c.checked, c.classes, c.file.Anon = a, checked, classes, anons[:len(anons):len(anons)]
		c.anonCount, c.file.Named, c.samObjs = anon, named, objs
		for i, l := range c.loops {
			*l = loops[i]
		}
		for i, r := range c.lrets {
			*r = lrets[i]
		}
		if c.exprRets != nil {
			*c.exprRets = exprRets
		}
		if c.localCalls != nil {
			*c.localCalls = localCalls
		}
		s := c.scope
		for _, ns := range narrows {
			s.narrows, s = ns, s.parent
		}
	}
}

// trialTypeOf is trialType for an expression that may not be checked
// twice, as one with a lambda: it checks a copy of it. In a builder's
// lambda, whose variables the check would constrain, ok is false.
func (c *Checker) trialTypeOf(x syntax.Expr) (types.Type, bool) {
	if len(c.pclaRuns) > 0 {
		return types.InvalidType, false
	}
	undo := c.startTrial()
	defer undo()
	return c.trialType(cloneTreeAt(x))
}
