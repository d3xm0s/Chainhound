package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The address metric counts distinct confirmed external transactions, in either
// direction, including zero-value calls. ERC-20 logs and internal calls are separate.
func indexedEVMAccount(ctx context.Context, network evmNetwork, addr string) (AddressInfo, Coverage) {
	info := AddressInfo{Address: addr, Chain: network.Name, Asset: network.Native}
	var coverage Coverage
	balance, err := rpcNativeBalance(ctx, network, addr)
	coverage.record(addr, network.Name, providerHost(network.RPC), "rpc-balance", err)
	if err != nil {
		var backup Coverage
		balance, err = ledgerNativeBalance(ctx, network, addr)
		backup.record(addr, network.Name, ledgerHistoryProvider, "Ledger balance", err)
		coverage.mergeFallback(backup, providerHost(network.RPC))
		if err == nil {
			coverage.recoverFailures(addr, network.Name, "rpc-balance")
		}
	}
	info.Balance, info.BalanceUnavailable = balance, err != nil

	count, err := ledgerTransactionCount(ctx, network, addr)
	coverage.record(addr, network.Name, ledgerHistoryProvider, "Ledger transaction count", err)
	if err != nil {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		var account struct {
			Address          string
			Txs, NonTokenTxs *int
		}
		err = getIndexedJSON(ctx, blockbookInstances[network.Name]+"/api/v2/address/"+addr+"?details=basic", &account)
		if err == nil {
			switch {
			case CanonicalAddress(account.Address) != addr || account.Txs == nil || *account.Txs < 0:
				err = fmt.Errorf("invalid Blockbook address summary")
			case account.NonTokenTxs == nil && *account.Txs == 0:
				count = 0
			case account.NonTokenTxs == nil || *account.NonTokenTxs < 0 || *account.NonTokenTxs > *account.Txs:
				err = fmt.Errorf("missing or invalid Blockbook external transaction count")
			default:
				count = *account.NonTokenTxs
			}
		}
		var backup Coverage
		backup.record(addr, network.Name, "Blockbook", "Blockbook transaction count", err)
		coverage.mergeFallback(backup, ledgerHistoryProvider)
		if err == nil {
			coverage.recoverFailures(addr, network.Name, "Ledger transaction count")
		}
	}
	info.TxCount, info.TxCountUnavailable = count, err != nil
	return info, coverage
}

func ledgerNativeBalance(ctx context.Context, network evmNetwork, addr string) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	res, err := ledgerScanQuery(ctx, network, url.Values{"module": {"account"}, "action": {"balance"}, "address": {addr}, "tag": {"latest"}})
	if err != nil {
		return 0, err
	}
	var raw string
	if res.Status != "1" || res.Message != "OK" || json.Unmarshal(res.Result, &raw) != nil {
		return 0, fmt.Errorf("invalid Ledger native balance")
	}
	return nativeBalanceWei(raw)
}

func ledgerTransactionCount(ctx context.Context, network evmNetwork, addr string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	const size = 100
	params := url.Values{"module": {"account"}, "action": {"txlist"}, "address": {addr}, "startblock": {"0"}, "endblock": {"999999999"}, "sort": {"asc"}, "offset": {strconv.Itoa(size)}}
	seen := make(map[string]bool)
	// Use the constant-size Blockbook counter for busier addresses.
	for page := 1; page <= 3; page++ {
		params.Set("page", strconv.Itoa(page))
		res, err := ledgerScanQuery(ctx, network, params)
		if err != nil {
			return 0, err
		}
		var rows []struct {
			Hash, From, To, ContractAddress, BlockNumber string
		}
		if err := json.Unmarshal(res.Result, &rows); err != nil || rows == nil || len(rows) > size {
			return 0, fmt.Errorf("invalid Ledger transaction count page")
		}
		if res.Status == "0" && strings.EqualFold(res.Message, "No transactions found") && len(rows) == 0 {
			return len(seen), nil
		}
		if res.Status != "1" || res.Message != "OK" {
			return 0, fmt.Errorf("Ledger transaction count unavailable")
		}
		for _, row := range rows {
			hash := strings.ToLower(row.Hash)
			_, blockErr := strconv.ParseUint(row.BlockNumber, 10, 64)
			if !validIndexedHash(hash) || seen[hash] || blockErr != nil || !reEVM.MatchString(row.From) ||
				(row.To != "" && !reEVM.MatchString(row.To)) ||
				(!strings.EqualFold(row.From, addr) && !strings.EqualFold(row.To, addr) && !(row.To == "" && strings.EqualFold(row.ContractAddress, addr))) {
				return 0, fmt.Errorf("invalid or repeated Ledger address transaction")
			}
			seen[hash] = true
		}
		if len(rows) < size {
			return len(seen), nil
		}
	}
	return 0, fmt.Errorf("Ledger transaction count exceeded %d records", size*3)
}

// Blockscout's tabs counter is exact below 51 and capped at 51. Its uncapped
// /counters display cache can return zero before it has indexed an active account.
func blockscoutAccount(ctx context.Context, network evmNetwork, addr string) (AddressInfo, Coverage) {
	info := AddressInfo{Address: addr, Chain: network.Name, Asset: network.Native}
	var coverage Coverage
	base := network.Host + "/api/v2/addresses/" + addr
	var account struct {
		Hash        string
		CoinBalance *string `json:"coin_balance"`
	}
	balanceErr := getJSONContext(ctx, base, &account)
	if balanceErr == nil {
		if CanonicalAddress(account.Hash) != addr || account.CoinBalance == nil {
			balanceErr = fmt.Errorf("missing Blockscout account balance")
		} else {
			info.Balance, balanceErr = nativeBalanceWei(*account.CoinBalance)
		}
	}
	coverage.record(addr, network.Name, "Blockscout", "balance", balanceErr)
	if balanceErr != nil {
		var reserve Coverage
		info.Balance, balanceErr = ledgerNativeBalance(ctx, network, addr)
		reserve.record(addr, network.Name, ledgerHistoryProvider, "Ledger balance", balanceErr)
		coverage.mergeFallback(reserve, "Blockscout")
		if balanceErr == nil {
			coverage.recoverFailures(addr, network.Name, "balance")
		} else {
			coverage.Limits = append(coverage.Limits, ReadLimit{Address: addr, Chain: network.Name, Source: "balance", Detail: "Native balance is unavailable"})
		}
	}

	info.BalanceUnavailable = balanceErr != nil

	var tabs struct {
		Transactions *int `json:"transactions_count"`
	}
	countErr := getJSONContext(ctx, base+"/tabs-counters", &tabs)
	if countErr == nil && (tabs.Transactions == nil || *tabs.Transactions < 0 || *tabs.Transactions > 51) {
		countErr = fmt.Errorf("invalid Blockscout transaction tab count")
	}
	coverage.record(addr, network.Name, "Blockscout", "counters", countErr)
	if countErr == nil && *tabs.Transactions < 51 {
		info.TxCount = *tabs.Transactions
		return info, coverage
	}
	lowerBound := 0
	if countErr == nil {
		lowerBound = *tabs.Transactions
	}
	var reserve Coverage
	if network.Name == "ethereum" {
		ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		var data struct {
			Address string
			Count   *int `json:"countTxs"`
		}
		countErr = getIndexedJSON(ctx, "https://api.ethplorer.io/getAddressInfo/"+addr+"?apiKey=freekey&showTxsCount=1", &data)
		if countErr == nil && (CanonicalAddress(data.Address) != addr || data.Count == nil || *data.Count < lowerBound) {
			countErr = fmt.Errorf("missing Ethplorer external transaction count")
		}
		reserve.record(addr, network.Name, "Ethplorer", "Ethplorer transaction count", countErr)
		if countErr == nil {
			info.TxCount = *data.Count
		}
	}
	if network.Name != "ethereum" || countErr != nil {
		info.TxCount, countErr = ledgerTransactionCount(ctx, network, addr)
		if countErr == nil && info.TxCount < lowerBound {
			info.TxCount = 0
			countErr = fmt.Errorf("Ledger count is below the Blockscout tab count")
		}
		reserve.record(addr, network.Name, ledgerHistoryProvider, "Ledger transaction count", countErr)
	}
	coverage.mergeFallback(reserve, "Blockscout")
	if countErr == nil {
		coverage.recoverFailures(addr, network.Name, "counters", "Ethplorer transaction count")
	}
	info.TxCountUnavailable = countErr != nil
	return info, coverage
}

func nativeBalanceWei(raw string) (float64, error) {
	if raw == "" || len(raw) > 78 || strings.Trim(raw, "0123456789") != "" {
		return 0, fmt.Errorf("invalid native balance in wei")
	}
	return strconv.ParseFloat(decimalUnits(raw, 18), 64)
}
