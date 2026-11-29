package watch

import (
	"reflect"
	"testing"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
)

func TestRunRejectsNonpositiveIntervalBeforeNetworkAccess(t *testing.T) {
	for _, interval := range []time.Duration{0, -time.Second} {
		if err := Run("invalid-address", Options{Interval: interval}); err == nil || err.Error() != "watch interval must be positive" {
			t.Errorf("Run with interval %s returned %v, want a positive interval error", interval, err)
		}
	}
}

func TestTransferTrackerDistinguishesNetworksAndMovements(t *testing.T) {
	const sender = "0x00000000000000000000000000000000000000aB"
	const recipient = "0x00000000000000000000000000000000000000cd"
	first := chains.Transfer{Chain: "ethereum", TxID: "tx1", From: sender, To: recipient, Asset: "TOKEN", AssetID: "contract-a", Amount: 2}
	newAmount := first
	newAmount.Amount = 3
	newNetwork := first
	newNetwork.Chain = "base"
	newAsset := first
	newAsset.AssetID = "contract-b"
	newRecipient := first
	newRecipient.To = "0x00000000000000000000000000000000000000ef"
	reformatted := first
	reformatted.From = "0x00000000000000000000000000000000000000ab"
	reformatted.To = "0x00000000000000000000000000000000000000CD"
	reformatted.Timestamp = 123

	seen := make(transferTracker)
	seen.observe([]chains.Transfer{first})
	batch := []chains.Transfer{reformatted, newAmount, newNetwork, newAsset, newRecipient, first}
	want := []chains.Transfer{newAmount, newNetwork, newAsset, newRecipient, first}
	if got := seen.observe(batch); !reflect.DeepEqual(got, want) {
		t.Fatalf("first poll returned %v, want %v", got, want)
	}
	if got := seen.observe(batch); len(got) != 0 {
		t.Fatalf("repeated poll returned %v, want no new transfers", got)
	}
}

func TestTransferTrackerUsesStableEventIDs(t *testing.T) {
	first := chains.Transfer{Chain: "ethereum", TxID: "tx1", EventID: "log:1", Asset: "USDC", Amount: 2}
	second := first
	second.EventID = "log:2"
	duplicate := first
	duplicate.Timestamp = 123
	seen := make(transferTracker)
	got := seen.observe([]chains.Transfer{first, duplicate, second, second})
	if want := []chains.Transfer{first, second}; !reflect.DeepEqual(got, want) {
		t.Fatalf("poll returned %v, want %v", got, want)
	}
}

func TestTransferTrackerPreservesCaseOutsideEVM(t *testing.T) {
	first := chains.Transfer{Chain: "solana", TxID: "tx1", From: "7aBcDe", To: "4tgfdv", Asset: "SOL", Amount: 1}
	second := first
	second.From = "7aBCDe"
	seen := make(transferTracker)
	seen.observe([]chains.Transfer{first})
	if got, want := seen.observe([]chains.Transfer{second}), []chains.Transfer{second}; !reflect.DeepEqual(got, want) {
		t.Fatalf("poll returned %v, want %v", got, want)
	}
}
