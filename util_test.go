package main

import (
	"math"
	"strings"
	"testing"
)

func TestAddressArgNamesWhatWasTyped(t *testing.T) {
	const evm = "0x104f4A9204a28536c0Bf548eE9F14A7c16c1FE05"
	const btc = "bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h"
	for _, ok := range []struct{ input, network, want string }{
		{evm, "", strings.ToLower(evm)},
		{"  " + evm + "\n", "", strings.ToLower(evm)},
		{evm, "base", strings.ToLower(evm)},
		{btc, "", btc},
		{btc, "bitcoin", btc},
	} {
		got, err := addressArg(ok.input, ok.network)
		if err != nil || got != ok.want {
			t.Errorf("addressArg(%q, %q) = %q, %v", ok.input, ok.network, got, err)
		}
	}
	for _, bad := range []struct{ input, network, want string }{
		{"notanaddress", "", "unrecognized address format: notanaddress"},
		{"", "", "an address is required"},
		{"   ", "", "an address is required"},
		{evm[:len(evm)-1], "", "unrecognized address format: " + evm[:len(evm)-1]},
		{evm, "nosuchchain", `unknown network "nosuchchain"`},
		{evm, "bitcoin", "does not belong to network bitcoin"},
		{btc, "ethereum", "does not belong to network ethereum"},
		{strings.Repeat("z", 500), "", "..."},
	} {
		_, err := addressArg(bad.input, bad.network)
		if err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("addressArg(%q, %q): %v, want an error with %q", clipArg(bad.input), bad.network, err, bad.want)
		}
		if err != nil && len(err.Error()) > 200 {
			t.Errorf("the message repeats too much of the input: %d characters", len(err.Error()))
		}
	}
}

func TestReportFileStaysInItsDirectory(t *testing.T) {
	for name, want := range map[string]string{
		"lazarus-case":           "lazarus-case",
		"manual test":            "manual-test",
		"../../escape":           "escape",
		"/etc/cron.d/x":          "etc-cron-d-x",
		`C:\Users\x`:             "C-Users-x",
		"..":                     "case",
		"":                       "case",
		"дело 42":                "дело-42",
		"a/../../b\x00c":         "a-b-c",
		strings.Repeat("n", 300): strings.Repeat("n", 80),
	} {
		got := fileSlug(name)
		if got != want {
			t.Errorf("fileSlug(%q) = %q, want %q", name, got, want)
		}
		if strings.ContainsAny(got, `/\.`) || got == "" {
			t.Errorf("fileSlug(%q) = %q can leave the directory", name, got)
		}
	}
}

func TestTraceLimitsRejectWhatTheDashboardRejects(t *testing.T) {
	if err := traceLimits(2, 60, 0); err != nil {
		t.Errorf("the defaults must pass: %v", err)
	}
	for _, bad := range []struct {
		depth, max int
		min        float64
	}{{0, 60, 0}, {11, 60, 0}, {-1, 60, 0}, {2, 0, 0}, {2, -5, 0}, {2, 501, 0}, {2, 60, -1}, {2, 60, math.NaN()}, {2, 60, math.Inf(1)}} {
		if err := traceLimits(bad.depth, bad.max, bad.min); err == nil {
			t.Errorf("depth %d, max %d, min %v was accepted", bad.depth, bad.max, bad.min)
		}
	}
}

func TestHourCountsAreTheCounts(t *testing.T) {
	if got := hourCounts([]int{0, 3, 0, 0, 8, 12}); got != "   0   3   0   0   8  12" {
		t.Errorf("%q", got)
	}
}
