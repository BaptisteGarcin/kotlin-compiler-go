//go:build psistats

package psi

import (
	"fmt"
	"io"
	"runtime"
	"sort"
)

// statsOn makes the engine count its work, for finding where the grammar
// spends it: go test -tags psistats -run TestEngineStats ./psi.
const statsOn = true

// The maps are ready for every test, not only TestEngineStats.
func init() { stats.reset() }

func (s *engineStats) reset() {
	*s = engineStats{rollbackSites: map[string]int{}, dropSites: map[string]int{}, rollbackDistSites: map[string]int{}}
}

// site names the grammar function that called the builder's caller.
func site(skip int) string {
	pc, _, line, ok := runtime.Caller(skip)
	if !ok {
		return "?"
	}
	return fmt.Sprintf("%s:%d", runtime.FuncForPC(pc).Name(), line)
}

func statRollback(dist int) {
	s := site(3)
	stats.rollbacks++
	stats.rolledBack += dist
	stats.rollbackSites[s]++
	stats.rollbackDistSites[s] += dist
}

func statDrop() {
	stats.drops++
	stats.dropSites[site(3)]++
}

func (s *engineStats) print(w io.Writer) {
	per := func(n int) string { return fmt.Sprintf("%d (%.2f/token)", n, float64(n)/float64(max(s.tokens, 1))) }
	fmt.Fprintf(w, "tokens %d\n", s.tokens)
	fmt.Fprintf(w, "marks %s drops %s rollbacks %s precedes %s collapses %s\n", per(s.marks), per(s.drops), per(s.rollbacks), per(s.precedes), per(s.collapses))
	fmt.Fprintf(w, "tokens rolled back %s\n", per(s.rolledBack))
	fmt.Fprintf(w, "tokenType %s at %s atSet %s tt %s\n", per(s.tokenTypes), per(s.ats), per(s.atSets), per(s.tts))
	fmt.Fprintf(w, "end markers %.2f/token (max %.2f), productions %.2f/token (max %.2f)\n",
		s.sumMarkers/float64(s.tokens), s.maxMarkers, s.sumProds/float64(s.tokens), s.maxProds)
	fmt.Fprintf(w, "try %d memo hits %d failures %d\n", s.tries, s.tryMemoHits, s.tryFailures)
	fmt.Fprintf(w, "checkpoints %s\n", per(s.checkpoints))
	top := func(name string, m map[string]int, extra map[string]int) {
		type kv struct {
			k string
			v int
		}
		var l []kv
		for k, v := range m {
			l = append(l, kv{k, v})
		}
		sort.Slice(l, func(i, j int) bool { return l[i].v > l[j].v })
		fmt.Fprintf(w, "%s:\n", name)
		for i, e := range l {
			if i == 15 {
				break
			}
			if extra != nil {
				fmt.Fprintf(w, "  %9d  tokens %8d  %s\n", e.v, extra[e.k], e.k)
			} else {
				fmt.Fprintf(w, "  %9d  %s\n", e.v, e.k)
			}
		}
	}
	top("rollbacks by site", s.rollbackSites, s.rollbackDistSites)
	top("rolled-back tokens by site", s.rollbackDistSites, nil)
	top("drops by site", s.dropSites, nil)
}
