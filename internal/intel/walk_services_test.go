package intel

import (
	"context"
	"testing"

	"github.com/d3xm0s/chainhound/internal/walk"
)

func TestWalkLabelsComeOnlyFromAttribution(t *testing.T) {
	fn := newWorld(t)
	// the holder of this wallet named it after a service
	fn.set(rtENS, static([]byte(`{"names":{"`+addrNobody+`":"uniswap-router.eth"}}`)))
	fn.set("api.ensideas.com/ens/resolve/uniswap-router.eth", static([]byte(`{"name":"uniswap-router.eth","address":"`+addrNobody+`"}`)))

	answer := walk.PublicLabels()(context.Background(), "ethereum", []string{addrNobody, addrBinance, addrRonin})
	labels := answer.Labels
	if len(answer.Unasked) != 0 {
		t.Errorf("every source answered, yet %v is reported as unknown", answer.Unasked)
	}
	if label, named := labels[addrNobody]; named {
		t.Errorf("a name chosen by the holder reached the walk: %+v", label)
	}
	if label := labels[addrBinance]; label.Category != CatExchange || !walk.SharedService(label) {
		t.Errorf("an attributed exchange must be recognized: %+v", label)
	}
	if label := labels[addrRonin]; label.Name == "" || walk.SharedService(label) {
		t.Errorf("an address attributed to theft is named and still followed: %+v", label)
	}
	if fn.count(rtENS) != 0 || fn.count(rtEthRPC) != 0 {
		t.Errorf("the walk asked sources that cannot attribute an address: %d name lookups, %d state calls", fn.count(rtENS), fn.count(rtEthRPC))
	}

	// the full lookup still shows the holder-chosen name to a person
	if entity := LookupMany(context.Background(), "ethereum", []string{addrNobody})[addrNobody]; entity.ENS != "uniswap-router.eth" {
		t.Errorf("ordinary lookups must keep the ENS name: %+v", entity)
	}
}

func TestWalkLabelsTellUnknownFromUnnamed(t *testing.T) {
	fn := newWorld(t)
	fn.set(rtMetadata, failing(503))
	answer := walk.PublicLabels()(context.Background(), "ethereum", []string{addrNobody, addrBinance})
	// the built-in label still names the exchange, the wallet nobody could be asked about is unknown
	if answer.Labels[addrBinance].Category != CatExchange || len(answer.Unasked) != 1 || answer.Unasked[0] != addrNobody {
		t.Errorf("labels %+v, unknown %v", answer.Labels, answer.Unasked)
	}
}

func TestOnlySourcesThatNameServicesMakeAnAddressUnknown(t *testing.T) {
	for _, tc := range []struct {
		failed string
		want   bool
	}{
		{srcBlockscout, true},
		{srcWalletExplorer, true}, // also set when a batch left the address unasked
		{srcOFAC, false},
		{srcScamSniffer, false},
		{"", false},
	} {
		entity := &Entity{Errors: map[string]string{}}
		if tc.failed != "" {
			entity.Errors[tc.failed] = "timed out"
		}
		if got := unknownService(entity); got != tc.want {
			t.Errorf("failure of %q: unknown = %v, want %v", tc.failed, got, tc.want)
		}
	}
}
