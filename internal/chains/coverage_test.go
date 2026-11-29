package chains

import (
	"errors"
	"testing"
	"time"
)

func TestSourceCoverageRetainsFallbackAndLastSuccessfulRead(t *testing.T) {
	var history, backup, combined Coverage
	history.record("wallet", "litecoin", "BlockCypher", "address history", errors.New("HTTP 429"))
	backup.record("wallet", "litecoin", "Litecoin Space", "address history", nil)
	history.mergeFallback(backup, "BlockCypher")
	combined.Merge(history)
	combined.Merge(history)
	if combined.Attempted != 4 || len(combined.Sources) != 2 {
		t.Fatalf("unexpected aggregate: %+v", combined)
	}
	main, alternate := combined.Sources[0], combined.Sources[1]
	if main.Failed != 2 || main.Succeeded != 0 || main.Issue != "rate_limited" || main.LastSuccessAt != nil || main.LastFailureAt == nil {
		t.Fatalf("rate-limited provider reported usable data: %+v", main)
	}
	if alternate.FallbackFor != "BlockCypher" || alternate.Provider != "Litecoin Space" ||
		alternate.Succeeded != 2 || alternate.LastSuccessAt == nil || alternate.CheckedAt.Location() != time.UTC {
		t.Fatalf("fallback attribution or timestamps missing: %+v", alternate)
	}
	if backup.Sources[0].FallbackFor != "" {
		t.Fatal("merging changed the original coverage")
	}
	var failedBackup Coverage
	failedBackup.record("wallet", "litecoin", "Litecoin Space", "address history", errors.New("HTTP 503"))
	combined.mergeFallback(failedBackup, "BlockCypher")
	alternate = combined.Sources[1]
	if alternate.LastSuccessAt == nil || alternate.Failed != 1 || alternate.Issue != "server_error" ||
		alternate.LastFailureAt.Before(*alternate.LastSuccessAt) {
		t.Fatalf("latest failure overwrote earlier successful read: %+v", alternate)
	}
}

func TestRecoveredFailuresApplyOnlyToTheRequestedAddressAndData(t *testing.T) {
	var covered Coverage
	covered.record("a", "base", "primary", "native", errors.New("HTTP 529"))
	covered.record("a", "base", "reserve", "native", nil)
	covered.Samples = []ReadLimit{{Address: "a", Chain: "base", Source: "transfer history", Detail: "Requested the latest 25 transfers"}}
	covered.recoverFailures("a", "base", "native")
	if covered.Incomplete() || covered.Failed != 1 || !covered.Failures[0].Recovered {
		t.Fatal(covered)
	}
	var combined Coverage
	combined.Merge(covered)
	if combined.Incomplete() || len(combined.Samples) != 1 {
		t.Fatal(combined)
	}
	combined.record("b", "base", "primary", "native", errors.New("HTTP 529"))
	combined.record("a", "base", "primary", "token", errors.New("timeout"))
	combined.recoverFailures("a", "base", "native")
	if !combined.Incomplete() || combined.Failures[1].Recovered || combined.Failures[2].Recovered {
		t.Fatal(combined)
	}
	combined.recoverFailures("b", "base", "native")
	combined.recoverFailures("a", "base", "token")
	combined.Limits = []ReadLimit{{Unread: &BlockRange{From: 1, To: 5}}}
	if !combined.Incomplete() || !(Coverage{Failed: 1}).Incomplete() {
		t.Fatal("unread range or unattributed failure was considered complete")
	}
}
