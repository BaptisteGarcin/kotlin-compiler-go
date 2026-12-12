package psi

// engineStats counts the engine's work since the last reset.
type engineStats struct {
	tokens, marks, drops, rollbacks, precedes, collapses int
	// rolledBack counts the tokens rollbacks moved back over, which the
	// parse then reads again.
	rolledBack                      int
	tokenTypes, ats, atSets, tts    int
	tries, tryMemoHits, tryFailures int
	checkpoints                     int
	// maxMarkers and maxProds are the largest ratios of the markers and
	// productions at the end of a parse to its tokens.
	maxMarkers, maxProds, sumMarkers, sumProds  float64
	rollbackSites, dropSites, rollbackDistSites map[string]int
}

// stats is only updated when statsOn is set.
var stats engineStats
