package main

import "testing"

func TestHubAmountPreservesSmallTransfers(t *testing.T) {
	for value, want := range map[float64]string{
		0:               "0",
		1e-18:           "0.000000000000000001",
		0.0978480683757: "0.0978480683757",
		12.5:            "12.5",
	} {
		if got := hubAmount(value); got != want {
			t.Errorf("hubAmount(%g) = %q, want %q", value, got, want)
		}
	}
}
