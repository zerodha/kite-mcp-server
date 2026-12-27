package mcp

import "testing"

func TestSearchCountBucket(t *testing.T) {
	for n, want := range map[int]string{
		-1: "0", 0: "0", 1: "1", 2: "2-10", 10: "2-10",
		11: "11-50", 50: "11-50", 51: "51+", 100_000: "51+",
	} {
		if got := searchCountBucket(n); got != want {
			t.Errorf("searchCountBucket(%d) = %q, want %q", n, got, want)
		}
	}
}
