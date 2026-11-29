package bridge

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	proofInbound   = "0xdfdb195f8a39dbc8e3567acd632ed9817d1f5908a07b3b86ecf0afb48ec9c022"
	proofOutbound  = "25fa799c9f67aea162cd114bbcda51e35c609129eb84ed7ca3f64c8ceea75fea"
	proofRecipient = "bc1q55skgwhux8zmr4ew4c4tt2347xp22lat3z6w0p"
	proofVault     = "bc1qt7822fm00sgkwdzq7f7jpl9grkvzqa7demxgvr"
	proofParent    = "773478937a9eeb0c444ca91bbc8784953f23facfaa8ec5d93c9493a7537d204b"
)

func sampleBTCPayment() btcPayment {
	opReturn := hex.EncodeToString(append([]byte{0x6a, 68}, []byte("OUT:"+bareHex(proofInbound))...))
	tx := btcPayment{TxID: proofOutbound,
		Vin:  []btcInput{{TxID: proofParent, Vout: 0, Prevout: btcOutput{Address: proofVault, Value: 22015928}}},
		Vout: []btcOutput{{Address: proofRecipient, Value: 7802184}, {Address: proofVault, Value: 11001451392}, {Script: opReturn}},
	}
	tx.Status.Confirmed, tx.Status.BlockTime, tx.Status.BlockHeight = true, 1660919529, 750137
	return tx
}

func TestTHORBitcoinPaysIntendedOutput(t *testing.T) {
	if got := sampleBTCPayment(); got.payout(proofInbound, proofRecipient) != 7802184 {
		t.Fatal("recipient amount must exclude vault change")
	}
	for _, tc := range []struct {
		name   string
		update func(*btcPayment)
	}{
		{"unconfirmed", func(tx *btcPayment) { tx.Status.Confirmed = false }},
		{"wrong output", func(tx *btcPayment) { tx.Vout[0].Address = proofVault }},
		{"recipient is a sender", func(tx *btcPayment) { tx.Vin[0].Prevout.Address = proofRecipient }},
		{"wrong reference", func(tx *btcPayment) { tx.Vout[2].Script = strings.Replace(tx.Vout[2].Script, "44", "45", 1) }},
		{"refund", func(tx *btcPayment) {
			memo := []byte("REFUND:" + bareHex(proofInbound))
			tx.Vout[2].Script = hex.EncodeToString(append([]byte{0x6a, byte(len(memo))}, memo...))
		}},
		{"duplicate reference", func(tx *btcPayment) { tx.Vout = append(tx.Vout, tx.Vout[2]) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := sampleBTCPayment()
			tc.update(&tx)
			if tx.payout(proofInbound, proofRecipient) != 0 {
				t.Fatal("accepted incompatible payout")
			}
		})
	}
}

func TestTHORBitcoinVerifiesUnindexedVaultSpend(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		priorDeposit, duplicate bool
		want                    bool
	}{
		{"confirmed spend", true, false, true}, {"unrelated sender", false, false, false}, {"ambiguous deposit output", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := sampleBTCPayment()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/address/" + proofRecipient + "/txs/chain":
					json.NewEncoder(w).Encode([]btcPayment{tx})
				case "/actions":
					if r.URL.Query().Get("txid") != bareHex(proofParent) {
						t.Error("unexpected vault deposit query")
					}
					if !tc.priorDeposit {
						fmt.Fprint(w, `{"actions":[]}`)
						return
					}
					fmt.Fprintf(w, `{"actions":[{"status":"success","in":[{"address":"customer","coins":[{"asset":"BTC.BTC","amount":"22015928"}],"txID":"%s"}]}]}`, proofParent)
				case "/tx/" + proofParent:
					parent := btcPayment{TxID: proofParent, Vout: []btcOutput{tx.Vin[0].Prevout}}
					parent.Status.Confirmed = true
					if tc.duplicate {
						parent.Vout = append(parent.Vout, btcOutput{Address: "other", Value: parent.Vout[0].Value})
					}
					json.NewEncoder(w).Encode(parent)
				default:
					t.Error("unexpected request", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			m := newMidgard("thorchain", "THORChain", "", server.URL, "")
			m.bitcoinAPIs = []string{server.URL}
			leg, ok := m.bitcoinPayout(context.Background(), proofInbound, proofRecipient, Leg{})
			if ok != tc.want {
				t.Fatalf("verified = %t; want %t", ok, tc.want)
			}
			if ok && (leg.AmountRaw != "7802184" || leg.TxHash != proofOutbound || leg.Address != proofRecipient || leg.Chain != "bitcoin") {
				t.Fatalf("wrong leg: %+v", leg)
			}
		})
	}
}

func TestTHORBitcoinDepositReceipt(t *testing.T) {
	memo := "=:BTC.BTC:" + proofRecipient + ":7778111:t:30"
	source := Leg{TxHash: proofInbound, Address: "0x2d954783eaa4c2f2853f9d6f67aadc5291abf5c3", AmountRaw: "100000000"}
	data := fmt.Sprintf("0x%064x%064x%064x%x", 1000000000000000001, 64, len(memo), []byte(memo)) + strings.Repeat("00", (32-len(memo)%32)%32)
	raw := fmt.Sprintf(`{"status":"0x1","from":"%s","to":"%s","transactionHash":"%s","logs":[{"address":"%s","topics":["%s","%s","%s"],"data":"%s"}]}`,
		source.Address, thorETHRouter, source.TxHash, thorETHRouter, thorDepositTopic, proofInbound, "0x"+strings.Repeat("0", 64), data)
	if !matchesDeposit([]byte(raw), source, memo) {
		t.Fatal("missed observed ETH deposit")
	}
	for _, bad := range []string{
		strings.ReplaceAll(raw, thorETHRouter, source.Address),
		strings.Replace(raw, "0x"+strings.Repeat("0", 64), "0x"+strings.Repeat("1", 64), 1),
		strings.Replace(raw, "0x1\"", "0x0\"", 1),
		strings.ReplaceAll(raw, hex.EncodeToString([]byte(proofRecipient)), strings.Repeat("61", len(proofRecipient))),
	} {
		if matchesDeposit([]byte(bad), source, memo) {
			t.Fatal("accepted incorrect receipt")
		}
	}
	source.AmountRaw = "999"
	if matchesDeposit([]byte(raw), source, memo) {
		t.Fatal("indexed amount disagrees with on-chain amount")
	}
}

func TestTHORBitcoinSwapScope(t *testing.T) {
	var response mgResponse
	if err := json.Unmarshal([]byte(`{"actions":[{"type":"swap","status":"pending","in":[{}],"metadata":{"swap":{"memo":"=:BTC.BTC:`+proofRecipient+`:7778111"}}}]}`), &response); err != nil {
		t.Fatal(err)
	}
	action := response.Actions[0]
	tr := Transfer{Source: Leg{TxHash: proofInbound, Chain: "ethereum", Token: "ETH"}}
	if got := bitcoinSwapRecipient(&action, &tr); got != proofRecipient {
		t.Fatalf("expected BTC recipient, got %q", got)
	}
	action.Type = "refund"
	if bitcoinSwapRecipient(&action, &tr) != "" {
		t.Fatal("accepted a refund")
	}
	action.Type = "swap"
	tr.Dest = Leg{Chain: "bitcoin", Address: proofVault, TxHash: proofOutbound}
	if bitcoinSwapRecipient(&action, &tr) != "" {
		t.Fatal("ignored conflicting indexed recipient")
	}
	tr.Dest = Leg{}
	action.Metadata.Swap.Memo = "=:BTC/BTC:" + proofRecipient
	if bitcoinSwapRecipient(&action, &tr) != "" {
		t.Fatal("treated a THORChain synthetic asset as native Bitcoin")
	}
}
