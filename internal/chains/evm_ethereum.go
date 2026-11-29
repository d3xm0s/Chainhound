package chains

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
	"github.com/d3xm0s/chainhound/internal/routescan"
)

const (
	ethereumBlockscoutTimeout = 8 * time.Second
	ethereumRoutescanTimeout  = 8 * time.Second
	ethereumRoutescanBudget   = 24 * time.Second
	ethereumRoutescanDataAPI  = "https://api.routescan.io/v2/network/mainnet/evm/1"
)

func readEthereumHistoryJSON(ctx context.Context, endpoint string, out any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("invalid Ethereum history endpoint")
	}
	request.Header.Set("User-Agent", "Chainhound/1.0")
	response, err := httpClient.Do(request)
	if err != nil {
		return netx.RequestError(endpoint, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d from %s", response.StatusCode, netx.EndpointHost(endpoint))
	}
	return json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(out)
}

func readEthereumRoutescanFallback(ctx context.Context, addr string, limit int, native, tokens bool) ([]Transfer, Coverage) {
	ctx, cancel := context.WithTimeout(ctx, ethereumRoutescanBudget)
	defer cancel()
	var coverage Coverage
	var result []Transfer
	if native {
		rows, err := routescanNativeTransfers(ctx, addr, limit)
		coverage.record(addr, "ethereum", "Routescan", "Routescan transactions", err)
		result = append(result, rows...)
	}
	if tokens {
		rows, err := routescanERC20Transfers(ctx, addr, limit)
		coverage.record(addr, "ethereum", "Routescan", "Routescan ERC-20 transfers", err)
		result = append(result, rows...)
	}
	return result, coverage
}

// Routescan's page size counts transactions/logs, including calls that transfer
// no value. The requested limit counts distinct positive transfers.
func routescanNativeTransfers(ctx context.Context, addr string, limit int) ([]Transfer, error) {
	addr = CanonicalAddress(addr)
	size := min(max(50, limit), 100)
	var out []Transfer
	seen := make(map[string]bool)
	invalid := 0
	for page := 1; ; page++ {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		pageCtx, cancel := context.WithTimeout(ctx, ethereumRoutescanTimeout)
		rows, err := routescan.AccountPage(pageCtx, httpClient, routescan.EthereumAPI, addr, "txlist", page, size)
		cancel()
		if err != nil {
			return out, err
		}
		before := len(seen)
		for _, tx := range rows {
			hash := strings.ToLower(tx.Hash)
			if hash == "" {
				invalid++
				continue
			}
			if seen[hash] {
				continue
			}
			seen[hash] = true
			if tx.IsError == "1" || tx.ReceiptStatus == "0" || tx.Value == "0" {
				continue
			}
			from, to := CanonicalAddress(tx.From), CanonicalAddress(tx.To)
			if to == "" {
				to = CanonicalAddress(tx.ContractAddress)
			}
			exact := decimalUnits(tx.Value, 18)
			amount, amountErr := strconv.ParseFloat(exact, 64)
			timestamp, timeErr := strconv.ParseInt(tx.Timestamp, 10, 64)
			if amountErr != nil || amount <= 0 || math.IsInf(amount, 0) || timeErr != nil || timestamp <= 0 ||
				!reEVM.MatchString(from) || !reEVM.MatchString(to) || (from != addr && to != addr) ||
				(tx.IsError != "0" && tx.ReceiptStatus != "1") {
				invalid++
				continue
			}
			out = append(out, Transfer{
				TxID: hash, Chain: "ethereum", From: from, To: to, Amount: amount, AmountExact: exact,
				Asset: "ETH", AssetID: "native", EventID: "native", Timestamp: timestamp,
			})
			if limit > 0 && len(out) == limit {
				break
			}
		}
		if len(rows) < size || (limit > 0 && len(out) == limit) {
			break
		}
		if len(seen) == before {
			return out, errors.New("Routescan transaction pagination made no progress")
		}
	}
	if invalid > 0 {
		return out, fmt.Errorf("%d Routescan transaction rows could not be verified", invalid)
	}
	return out, nil
}

type routescanTokenEvent struct {
	ChainID       string `json:"chainId"`
	TxHash        string `json:"txHash"`
	LogIndex      *int   `json:"logIndex"`
	From          string `json:"from"`
	To            string `json:"to"`
	Amount        string `json:"amount"`
	Timestamp     string `json:"timestamp"`
	TokenAddress  string `json:"tokenAddress"`
	TokenSymbol   string `json:"tokenSymbol"`
	TokenDecimals *int   `json:"tokenDecimals"`
}

func (tx routescanTokenEvent) transfer(addr string) (Transfer, bool) {
	if tx.Amount == "0" {
		return Transfer{}, false
	}
	from, to, contract := CanonicalAddress(tx.From), CanonicalAddress(tx.To), CanonicalAddress(tx.TokenAddress)
	timestamp := parseTime(tx.Timestamp)
	if tx.ChainID != "1" || tx.TokenDecimals == nil || tx.LogIndex == nil || *tx.LogIndex < 0 || tx.TxHash == "" ||
		timestamp <= 0 || !reEVM.MatchString(from) || !reEVM.MatchString(to) || !reEVM.MatchString(contract) || (from != addr && to != addr) {
		return Transfer{}, true
	}
	exact := decimalUnits(tx.Amount, *tx.TokenDecimals)
	amount, err := strconv.ParseFloat(exact, 64)
	if err != nil || amount <= 0 || math.IsInf(amount, 0) {
		return Transfer{}, true
	}
	symbol := tx.TokenSymbol
	if symbol == "" {
		symbol = "TOKEN"
	}
	return Transfer{
		TxID: strings.ToLower(tx.TxHash), Chain: "ethereum", From: from, To: to, Amount: amount, AmountExact: exact,
		Asset: symbol, AssetID: contract, EventID: "log:" + strconv.Itoa(*tx.LogIndex), Timestamp: timestamp,
	}, false
}

func routescanERC20Transfers(ctx context.Context, addr string, limit int) ([]Transfer, error) {
	addr = CanonicalAddress(addr)
	base := ethereumRoutescanDataAPI + "/address/" + addr + "/erc20-transfers?"
	query := url.Values{"excludeZeroValue": {"true"}, "limit": {strconv.Itoa(min(max(50, limit), 100))}}
	seen := make(map[string]bool)
	cursors := make(map[string]bool)
	var out []Transfer
	invalid := 0
	for {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		var page struct {
			Items []routescanTokenEvent `json:"items"`
			Link  struct {
				Next  string `json:"next"`
				Token string `json:"nextToken"`
			} `json:"link"`
		}
		pageCtx, cancel := context.WithTimeout(ctx, ethereumRoutescanTimeout)
		err := readEthereumHistoryJSON(pageCtx, base+query.Encode(), &page)
		cancel()
		if err != nil {
			return out, err
		}
		if page.Items == nil {
			return out, errors.New("missing Routescan ERC-20 transfer items")
		}
		for _, item := range page.Items {
			move, bad := item.transfer(addr)
			if bad {
				invalid++
				continue
			}
			key := move.TxID + "/" + move.EventID
			if move.TxID != "" && !seen[key] {
				seen[key] = true
				out = append(out, move)
			}
			if limit > 0 && len(out) == limit {
				break
			}
		}
		if limit > 0 && len(out) == limit {
			break
		}
		if page.Link.Token == "" {
			if page.Link.Next != "" {
				return out, errors.New("Routescan ERC-20 continuation is missing its token")
			}
			break
		}
		if cursors[page.Link.Token] {
			return out, errors.New("Routescan ERC-20 pagination cursor repeated")
		}
		cursors[page.Link.Token] = true
		query.Set("next", page.Link.Token)
	}
	if invalid > 0 {
		return out, fmt.Errorf("%d Routescan ERC-20 rows could not be verified", invalid)
	}
	return out, nil
}
