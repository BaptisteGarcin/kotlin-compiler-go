package main

import "testing"

func TestGrowth(t *testing.T) {
	const mb = 1 << 20
	for _, tc := range []struct {
		live uint64
		want int
	}{{0, 400}, {10 * mb, 400}, {128 * mb, 400}, {256 * mb, 200}, {512 * mb, 100}, {4096 * mb, 100}} {
		if got := growth(tc.live, 512*mb); got != tc.want {
			t.Errorf("%d MB live: got %d, want %d", tc.live/mb, got, tc.want)
		}
	}
}
