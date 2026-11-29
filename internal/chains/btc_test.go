package chains

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestBTCUsesConfirmedCursorAndPreservesUTXOUncertainty(t *testing.T) {
	const addr = "1BitcoinEaterAddressDontSendf59kuE"
	const sender = "single-sender"
	row := func(id string, confirmed bool, inputs []string, outputs ...string) map[string]any {
		vin := make([]map[string]any, 0, len(inputs))
		for _, address := range inputs {
			vin = append(vin, map[string]any{"prevout": map[string]any{"scriptpubkey_address": address}})
		}
		vout := make([]map[string]any, 0, len(outputs))
		for _, address := range outputs {
			vout = append(vout, map[string]any{"scriptpubkey_address": address, "value": 546})
		}
		return map[string]any{
			"txid": id, "vin": vin, "vout": vout,
			"status": map[string]any{"confirmed": confirmed, "block_time": 1234},
		}
	}

	first := []map[string]any{row("mempool", false, []string{"a", "b"}, "unrelated", addr)}
	for i := 1; i <= 24; i++ {
		first = append(first, row(fmt.Sprintf("confirmed-%d", i), true, []string{sender, sender}, addr))
	}
	last := row("confirmed-25", true, []string{addr, "other-input"}, "receiver")
	first = append(first, last)
	second := []map[string]any{last, row("confirmed-26", true, []string{sender}, addr)}
	orig := httpClient
	t.Cleanup(func() { httpClient = orig })
	paths := []string{}
	httpClient = &http.Client{Transport: utxoTestTransport(func(request *http.Request) (*http.Response, error) {
		paths = append(paths, request.URL.Path)
		page := first
		if strings.HasSuffix(request.URL.Path, "/chain/confirmed-25") {
			page = second
		}
		body, err := json.Marshal(page)
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}

	adapter := &BTC{}
	transfers, coverage := ReadTransfers(adapter, addr, 27)
	if coverage.Succeeded != 2 || coverage.Failed != 0 || len(coverage.Limits) != 1 ||
		!strings.Contains(coverage.Limits[0].Detail, "2 transaction(s)") {
		t.Fatalf("expected two page reads and two ambiguous transactions, got %+v", coverage)
	}
	if len(paths) != 2 || !strings.HasSuffix(paths[0], "/txs") || !strings.HasSuffix(paths[1], "/txs/chain/confirmed-25") {
		t.Fatalf("unexpected provider paths %v", paths)
	}
	if len(transfers) != 26 || transfers[0].From != "" || transfers[0].To != addr || transfers[0].Amount != 0.00000546 ||
		transfers[0].EventID != "vout:1" || transfers[0].AssetID != "native" {
		t.Fatalf("ambiguous input with observed vout projected incorrectly: %+v", transfers)
	}
	tail := transfers[len(transfers)-1]
	if tail.TxID != "confirmed-26" || tail.From != sender || tail.EventID != "vout:0" {
		t.Fatalf("expected known sender from the second page, got %+v", tail)
	}
	ids, coverage := adapter.TransactionIDs(addr, 27)
	if len(ids) != 27 || ids[25] != "confirmed-25" || ids[26] != "confirmed-26" || coverage.Succeeded != 2 {
		t.Fatalf("cluster history must retain the multi-input outgoing transaction: %v, %+v", ids, coverage)
	}
}
