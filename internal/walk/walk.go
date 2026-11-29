// Package walk holds the traversal policy shared by the modules that follow
// money from address to address: which addresses are worth walking into.
//
// An exchange, a pool, a router, a bridge and a mixer are shared services.
// What leaves them is not the funds that entered, so their own history says
// nothing about the subject and reading it costs minutes. A walk stops there.
// Addresses attributed to theft are the opposite case and are always followed.
package walk

import (
	"context"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/fanout"
	"github.com/d3xm0s/chainhound/internal/osint"
)

const (
	// labelTimeout outlasts the slowest attribution source: losing its answer
	// costs a minute of reading services, waiting for it costs seconds
	labelTimeout  = 12 * time.Second
	maxLabelBatch = 150
)

// Reasons an address on the path was left unexamined
const (
	Service  = "shared-service" // an attributed service where funds of many users mix
	Deadline = "read-timeout"   // its history did not arrive within the read deadline
	Budget   = "time-budget"    // the walk ran out of time before reading it
)

// Target - one address on one network
type Target struct{ Address, Network string }

// evmReaders - history reads of the EVM networks that run side by side
const evmReaders = 6

// Readers - how many history reads of these networks run side by side. The
// EVM indexers serve parallel readers well. Every other network hangs on one
// public API, which answers a parallel caller slower than a patient one, so
// those are read one address at a time.
func Readers(networks ...string) int {
	readers := evmReaders
	for _, network := range networks {
		switch network {
		case "evm", "ethereum", "bsc", "polygon", "arbitrum", "optimism", "base":
		default:
			readers = 1
		}
	}
	return readers
}

// Answer - what public sources said about a batch of addresses
type Answer struct {
	Labels map[string]osint.Label
	// Unasked lists addresses whose sources could not be reached. They are
	// unknown, which is not the same as known to nobody.
	Unasked []string
}

// Labeler - public attribution for a batch of addresses on one network
type Labeler func(ctx context.Context, network string, addresses []string) Answer

// publicLabels - batch attribution from public sources. The package that knows
// those sources registers itself, so the walking modules depend on none of them.
var publicLabels Labeler

// UsePublicLabels - register the lookup that names addresses of one network in a batch
func UsePublicLabels(lookup Labeler) { publicLabels = lookup }

// PublicLabels - the registered lookup, nil when the build carries none
func PublicLabels() Labeler { return publicLabels }

// words that decide how an attributed address is treated when its category
// alone does not. A wrong "service" ends a trail, a wrong "wallet" only costs
// time, so every doubt is settled in favour of following the address.
var (
	theftWords = []string{"exploit", "hack", "phish", "scam", "drainer", "thief", "attacker", "heist", "stolen", "fake", "launder", "ransom", "rug"}
	// roles held by one party: where a project keeps and moves its own money
	ownerWords   = []string{"deployer", "creator", "owner", "admin", "founder", "team", "developer", "treasury", "multisig", "safe"}
	walletWords  = []string{"wallet", "account"}
	serviceWords = []string{"pool", "router", "bridge", "vault", "staking", "factory", "swap", "aggregat", "exchange",
		"relay", "gateway", "deposit", "token", "stablecoin", "manager", "mev bot", "multisend",
		"disperse", "airdrop", "faucet", "wrapped", "lending", "market", "oracle", "registry", "controller",
		"distributor", "proxy"}
)

// SharedService - true for an attributed address where the money of many users mixes
func SharedService(label osint.Label) bool {
	switch label.Category {
	case "sanctioned", "exploit", "scam":
		return false
	case "exchange", "mixer", "bridge", "defi", "service":
		return true
	}
	name := strings.ToLower(label.Name)
	if name == "" {
		return false
	}
	if mentions(name, theftWords) || mentions(name, ownerWords) {
		return false
	}
	// explorers tag public entities as "Entity: Role"
	if strings.Contains(label.Name, ": ") {
		return true
	}
	return !mentions(name, walletWords) && mentions(name, serviceWords)
}

func mentions(name string, words []string) bool {
	for _, word := range words {
		if strings.Contains(name, word) {
			return true
		}
	}
	return false
}

// curated - what the built-in catalog says: a service by name, or a known
// address that is not a service (a person, a wallet, an attacker)
func curated(t Target) (name string, service, known bool) {
	if fact, ok := osint.GraphAttributionOnChain(t.Address, t.Network); ok {
		switch fact.Kind {
		case "exchange", "contract", "service", "bot":
			return fact.Name, true, true
		}
		return "", false, true
	}
	if label, ok := osint.LookupOnChain(t.Address, t.Network); ok {
		return label.Name, SharedService(label), true
	}
	return "", false, false
}

// Services - the targets that are attributed shared services, each with the
// name the decision rests on. The built-in catalog answers first; addresses it
// does not know are named in one batch per network through labels, which may
// be nil. blind lists the targets nobody could be asked about, in the order
// given: the walk treats them as ordinary addresses and should say so.
func Services(ctx context.Context, labels Labeler, targets []Target) (shared map[Target]string, blind []Target) {
	shared = make(map[Target]string)
	byNetwork := make(map[string][]string)
	seen := make(map[Target]bool, len(targets))
	unknown := make(map[Target]bool)
	var networks []string
	for _, t := range targets {
		if seen[t] {
			continue
		}
		seen[t] = true
		name, service, known := curated(t)
		if service {
			shared[t] = name
		}
		if known || labels == nil {
			continue
		}
		if len(byNetwork[t.Network]) == 0 {
			networks = append(networks, t.Network)
		}
		if len(byNetwork[t.Network]) < maxLabelBatch {
			byNetwork[t.Network] = append(byNetwork[t.Network], t.Address)
		} else {
			unknown[t] = true
		}
	}
	jobs := make([]func(context.Context) Answer, len(networks))
	for i, network := range networks {
		network := network
		jobs[i] = func(ctx context.Context) Answer { return labels(ctx, network, byNetwork[network]) }
	}
	for i, o := range fanout.Run(ctx, len(jobs), labelTimeout, jobs) {
		network, asked := networks[i], byNetwork[networks[i]]
		if o.State != fanout.Done {
			for _, address := range asked {
				unknown[Target{Address: address, Network: network}] = true
			}
			continue
		}
		// only what was asked counts: a source cannot volunteer a name for another address
		for _, address := range asked {
			if label, ok := o.Value.Labels[address]; ok && SharedService(label) {
				shared[Target{Address: address, Network: network}] = label.Name
			}
		}
		for _, address := range o.Value.Unasked {
			if t := (Target{Address: address, Network: network}); seen[t] && shared[t] == "" {
				unknown[t] = true
			}
		}
	}
	for _, t := range targets {
		if unknown[t] {
			unknown[t] = false
			blind = append(blind, t)
		}
	}
	return shared, blind
}
