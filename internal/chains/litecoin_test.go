package chains

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestLitecoinFallsBackToEsploraForBalanceAndHistory(t *testing.T) {
	const address = "MRJPe8GoV4xQC144CiFGxYSrcptbk6ePFv"
	const sender = "LgNzSZu4SUBaXaZvx3k8as6WFzwAr7aLeA"
	const txid = "b31757a8d4e6c73712365806b640858e493bf0a68c8206812ac6a8d7a56ed69e"
	original := httpClient
	t.Cleanup(func() { httpClient = original })
	t.Cleanup(func() {
		blockCypherLimits.Lock()
		delete(blockCypherLimits.byNetwork, blockCypherOrigin+"/ltc/main")
		blockCypherLimits.Unlock()
	})
	primaryReads := 0
	httpClient = &http.Client{Transport: evmTestTransport(func(request *http.Request) (*http.Response, error) {
		status := http.StatusOK
		header := make(http.Header)
		var body string
		switch {
		case request.URL.Host == "api.blockcypher.com":
			primaryReads++
			status = http.StatusTooManyRequests
			header.Set("Retry-After", "3446")
		case request.URL.String() == litecoinEsplora.baseURL+"/address/"+address:
			body = fmt.Sprintf(`{"address":%q,"chain_stats":{"funded_txo_sum":58000000,"spent_txo_sum":0,"tx_count":1},"mempool_stats":{"funded_txo_sum":0,"spent_txo_sum":0,"tx_count":0}}`, address)
		case request.URL.String() == litecoinEsplora.baseURL+"/address/"+address+"/txs":
			body = fmt.Sprintf(`[{"txid":%q,"vin":[{"prevout":{"scriptpubkey_address":%q}}],
				"vout":[{"scriptpubkey_address":%q,"value":58000000},{"scriptpubkey_address":%q,"value":94454744}],
				"status":{"confirmed":true,"block_time":1795712038}}]`, txid, sender, address, sender)
		default:
			t.Fatalf("unexpected transport request %s", request.URL)
		}
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	adapter := AdapterFor("litecoin")
	info, err := adapter.Info(address)
	if err != nil || info == nil || info.Balance != 0.58 || info.Chain != "litecoin" || info.Asset != "LTC" || info.TxCount != 1 {
		t.Fatalf("unexpected fallback account data %+v, %v", info, err)
	}
	rows, coverage := ReadTransfers(AdapterFor("litecoin"), address, 5)
	if coverage.Attempted != 2 || coverage.Succeeded != 1 || coverage.Failed != 1 || len(coverage.Failures) != 1 ||
		coverage.Failures[0].Source != "BlockCypher address history" || !strings.Contains(coverage.Failures[0].Error, "429 rate limit active") || primaryReads != 1 {
		t.Fatalf("unexpected fallback coverage %+v", coverage)
	}
	if len(rows) != 1 || rows[0].TxID != txid || rows[0].Chain != "litecoin" || rows[0].Asset != "LTC" ||
		rows[0].AssetID != "native" || rows[0].From != sender || rows[0].To != address || rows[0].EventID != "vout:0" ||
		rows[0].Amount != 0.58 || rows[0].AmountExact != "0.58" || rows[0].Timestamp != 1795712038 {
		t.Fatalf("unexpected fallback transaction %+v", rows)
	}
}

func TestBlockCypherRespectsRetryAfter(t *testing.T) {
	now := time.Date(2026, time.November, 26, 17, 35, 0, 0, time.UTC)
	for _, row := range []struct {
		header string
		delay  time.Duration
	}{
		{"3446", 3446 * time.Second},
		{now.Add(time.Hour).Format(http.TimeFormat), time.Hour},
		{"", 30 * time.Second},
	} {
		if retryAt := blockCypherRetryAt(row.header, now); !retryAt.Equal(now.Add(row.delay)) {
			t.Errorf("Retry-After %q produced %s, want delay %s", row.header, retryAt, row.delay)
		}
	}
}
