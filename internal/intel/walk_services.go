package intel

import (
	"context"

	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/walk"
)

// notAttribution - sources that describe an address without saying whose it is.
// An ENS name is picked by the holder, so it must never decide how an address
// is treated: a thief could name a wallet after a router and stop a trace there.
var notAttribution = map[string]bool{srcENS: true, srcFreeze: true}

// serviceSources - the sources able to say that an address is a service. When
// one of them fails for an address nobody knows what it is; a sanction list
// that fails leaves the question of services untouched.
var serviceSources = []string{srcBlockscout, srcUniswapTokens, srcTronscan, srcXRPScan, srcTonAPI, srcWalletExplorer}

// unknownService - true when a source that could have named the address as a service did not answer
func unknownService(e *Entity) bool {
	for _, key := range serviceSources {
		if e.Errors[key] != "" {
			return true
		}
	}
	return false
}

// The modules that follow money do not walk into pools, routers, bridges and
// exchanges: what leaves them is not the money that entered. To recognize them
// they need names for a whole hop at once, and this package is where those
// names come from.
func init() {
	walk.UsePublicLabels(func(ctx context.Context, network string, addresses []string) walk.Answer {
		answer := walk.Answer{Labels: make(map[string]osint.Label, len(addresses))}
		found := LookupWith(ctx, network, addresses, Options{Attribution: true})
		for _, address := range addresses {
			entity := found[address]
			switch {
			case entity == nil:
				answer.Unasked = append(answer.Unasked, address)
			case entity.Name != "":
				answer.Labels[address] = osint.Label{Name: entity.Name, Category: entity.Category}
			case unknownService(entity):
				// a source failed or was not asked: the address is unknown, not unnamed
				answer.Unasked = append(answer.Unasked, address)
			}
		}
		return answer
	})
}
