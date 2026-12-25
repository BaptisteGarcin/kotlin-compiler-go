package main

import (
	"os"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
)

// A compile's memory mostly grows until its end, so that Go's garbage
// collector, which by default runs each time the heap has doubled, from
// 4 MB, mostly marks what stays. tuneGC lets the heap grow to maxGrowth
// percent over what is live instead, but by no more than budget bytes,
// and never less than the default: a large compile takes at most budget
// more memory than it did. $GOGC, if set, decides instead.
func tuneGC(budget uint64) {
	if os.Getenv("GOGC") != "" {
		return
	}
	percent := maxGrowth
	debug.SetGCPercent(percent)
	live := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	// The finalizer of an object that nothing refers to runs after each
	// collection.
	type sentinel struct{ p *int }
	var after func(*sentinel)
	after = func(s *sentinel) {
		metrics.Read(live)
		if live[0].Value.Kind() == metrics.KindUint64 {
			if n := growth(live[0].Value.Uint64(), budget); n != percent {
				percent = n
				debug.SetGCPercent(n)
			}
		}
		runtime.SetFinalizer(s, after)
	}
	runtime.SetFinalizer(&sentinel{new(int)}, after)
}

const (
	minGrowth = 100
	maxGrowth = 400
)

// growth returns the percentage by which the heap may grow over live
// bytes, for tuneGC.
func growth(live, budget uint64) int {
	if live == 0 {
		return maxGrowth
	}
	return int(min(max(budget*100/live, minGrowth), maxGrowth))
}
