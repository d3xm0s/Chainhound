package main

import (
	"errors"
	"slices"
	"testing"
)

func TestClusterMembersRequiresSubjectAsInput(t *testing.T) {
	ids := []string{"incoming", "co-spend", "co-spend", "solo", "unavailable", ""}
	inputsByTx := map[string][]string{
		"incoming": {"payer-a", "payer-b"},
		"co-spend": {"co-input-b", "subject", "co-input-a", "co-input-a", ""},
		"solo":     {"subject"},
	}
	lookups := map[string]int{}
	fetch := func(txID string) ([]string, error) {
		lookups[txID]++
		inputs, ok := inputsByTx[txID]
		if !ok {
			return nil, errors.New("provider unavailable")
		}
		return inputs, nil
	}

	members, analyzed, failed := clusterMembers("subject", ids, fetch)
	if want := []string{"subject", "co-input-a", "co-input-b"}; !slices.Equal(members, want) {
		t.Fatalf("cluster members = %v, want %v", members, want)
	}
	if analyzed != 3 || failed != 1 || lookups["co-spend"] != 1 || lookups[""] != 0 {
		t.Fatalf("analyzed = %d, failed = %d, lookups = %v", analyzed, failed, lookups)
	}
}
