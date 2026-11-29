// Package routescan reads indexed Ethereum account transactions.
package routescan

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/d3xm0s/chainhound/internal/netx"
)

const EthereumAPI = "https://api.routescan.io/v2/network/mainnet/evm/1/etherscan/api"

type AccountTx struct {
	BlockNumber     string `json:"blockNumber"`
	Hash            string `json:"hash"`
	From            string `json:"from"`
	To              string `json:"to"`
	ContractAddress string `json:"contractAddress"`
	Value           string `json:"value"`
	Timestamp       string `json:"timeStamp"`
	Input           string `json:"input"`
	IsError         string `json:"isError"`
	ReceiptStatus   string `json:"txreceipt_status"`
}

func AccountPage(ctx context.Context, client *http.Client, endpoint, address, action string, page, size int) ([]AccountTx, error) {
	return AccountPageRange(ctx, client, endpoint, address, action, page, size, 0)
}

// AccountPageRange reads at or before endBlock (zero keeps the provider default).
func AccountPageRange(ctx context.Context, client *http.Client, endpoint, address, action string, page, size int, endBlock int64) ([]AccountTx, error) {
	query := url.Values{"module": {"account"}, "action": {action}, "address": {address}, "sort": {"desc"},
		"page": {strconv.Itoa(page)}, "offset": {strconv.Itoa(size)}}
	if endBlock > 0 {
		query.Set("endblock", strconv.FormatInt(endBlock, 10))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+query.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("invalid Routescan endpoint")
	}
	req.Header.Set("User-Agent", "Chainhound/1.1")
	resp, err := client.Do(req)
	if err != nil {
		return nil, netx.RequestError(endpoint, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Routescan returned HTTP %d", resp.StatusCode)
	}
	var result struct {
		Status  string          `json:"status"`
		Message string          `json:"message"`
		Rows    json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&result); err != nil {
		return nil, err
	}
	var rows []AccountTx
	if err := json.Unmarshal(result.Rows, &rows); err != nil || rows == nil {
		return nil, fmt.Errorf("Routescan returned no transaction array")
	}
	if result.Status != "1" && !(result.Status == "0" && len(rows) == 0 && strings.EqualFold(result.Message, "No transactions found")) {
		return nil, fmt.Errorf("Routescan rejected the account lookup")
	}
	return rows, nil
}
