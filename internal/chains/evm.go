package chains

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/d3xm0s/chainhound/internal/safe"
)

// EVM reads each configured network through its selected public providers.
type EVM struct {
	Networks []evmNetwork
}

type evmNetwork struct {
	Name              string
	Host              string
	Native            string
	ChainID           uint64
	RPC               string
	ArchiveRPC        string
	HistoryRPC        string
	Portal            bool
	LedgerIndex       bool
	RoutescanFallback bool
	RPCTokenContracts []string
}

// NewEVM configures indexed history and bounded RPC fallbacks.
func NewEVM() *EVM {
	return &EVM{Networks: []evmNetwork{
		{Name: "ethereum", Host: "https://eth.blockscout.com", Native: "ETH", ChainID: 1, RoutescanFallback: true},
		{Name: "bsc", Native: "BNB", ChainID: 56, RPC: "https://bsc.publicnode.com", HistoryRPC: "https://bsc-dataseed.bnbchain.org", ArchiveRPC: "https://bsc-mainnet.public.blastapi.io", Portal: true, LedgerIndex: true,
			RPCTokenContracts: []string{"0x55d398326f99059ff775485246999027b3197955"}},
		{Name: "polygon", Native: "POL", ChainID: 137, RPC: "https://polygon.publicnode.com", HistoryRPC: "https://polygon.drpc.org", ArchiveRPC: "https://polygon.drpc.org", Portal: true, LedgerIndex: true,
			RPCTokenContracts: []string{"0x3c499c542cef5e3811e1192ce70d8cc03d5c3359"}},
		{Name: "arbitrum", Native: "ETH", ChainID: 42161, RPC: "https://arb1.arbitrum.io/rpc", ArchiveRPC: "https://arb-pokt.nodies.app", Portal: true, LedgerIndex: true,
			RPCTokenContracts: []string{"0xaf88d065e77c8cc2239327c5edb3a432268e5831"}},
		{Name: "optimism", Host: "https://optimism.blockscout.com", Native: "ETH", ChainID: 10},
		{Name: "base", Native: "ETH", ChainID: 8453, RPC: "https://base.publicnode.com", HistoryRPC: "https://mainnet.base.org", Portal: true, LedgerIndex: true,
			RPCTokenContracts: []string{"0x833589fcd6edb6e08f4c7c32d4f71b54bda02913"}},
	}}
}

type bsTx struct {
	Hash   string `json:"hash"`
	Status string `json:"status"`
	From   struct {
		Hash string `json:"hash"`
	} `json:"from"`
	To struct {
		Hash string `json:"hash"`
	} `json:"to"`
	CreatedContract struct {
		Hash string `json:"hash"`
	} `json:"created_contract"`
	Value     string `json:"value"`
	Timestamp string `json:"timestamp"`
}

type bsTransfer struct {
	From struct {
		Hash string `json:"hash"`
	} `json:"from"`
	To struct {
		Hash string `json:"hash"`
	} `json:"to"`
	Total struct {
		Value    string `json:"value"`
		Decimals string `json:"decimals"`
	} `json:"total"`
	Token struct {
		Symbol      string `json:"symbol"`
		Decimals    string `json:"decimals"`
		AddressHash string `json:"address_hash"`
		Address     string `json:"address"`
		Type        string `json:"type"`
	} `json:"token"`
	TxHash          string `json:"tx_hash"`
	TransactionHash string `json:"transaction_hash"`
	LogIndex        *int   `json:"log_index"`
	Timestamp       string `json:"timestamp"`
}

func (e *EVM) Chain() string { return "evm" }

func (e *EVM) Info(addr string) (*AddressInfo, error) {
	networks, coverage := e.NetworkActivity(addr)
	return evmAddressInfo(addr, networks, coverage)
}

func evmAddressInfo(addr string, networks []AddressInfo, coverage Coverage) (*AddressInfo, error) {
	if coverage.Succeeded == 0 {
		return nil, fmt.Errorf("EVM balance sources unavailable")
	}
	info := &AddressInfo{Address: addr, Chain: "evm"}
	if len(networks) == 1 {
		*info = networks[0]
	} else {
		// An aggregate cannot express a single balance across different assets.
		info.BalanceUnavailable = len(networks) > 1 || coverage.Incomplete()
		for _, network := range networks {
			info.TxCount += network.TxCount
			info.TxCountUnavailable = info.TxCountUnavailable || network.TxCountUnavailable
		}
	}
	for _, scope := range coverage.Limits {
		if scope.Source == "counters" {
			info.TxCountUnavailable = true
		}
	}
	return info, nil
}

// NetworkActivity returns active per-network balances and upstream coverage.
func (e *EVM) NetworkActivity(addr string) ([]AddressInfo, Coverage) {
	networks, coverage, _ := e.NetworkActivityProgress(context.Background(), addr, nil)
	return networks, coverage
}

func (e *EVM) NetworkActivityProgress(ctx context.Context, addr string, finish ReadFinished) ([]AddressInfo, Coverage, error) {
	if err := ctx.Err(); err != nil {
		return nil, Coverage{}, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	addr = CanonicalAddress(addr)
	type result struct {
		info     AddressInfo
		coverage Coverage
	}
	results := make([]result, len(e.Networks))
	done := make(chan finishedRead, len(results))
	for index, network := range e.Networks {
		go func(index int, network evmNetwork) {
			defer func() { done <- finishedRead{"balance", network.Name} }()
			defer safe.Recover(func(f error) { results[index].coverage.record(addr, network.Name, "", "account", f) })
			res := &results[index]
			if network.Portal {
				res.info, res.coverage = indexedEVMAccount(ctx, network, addr)
			} else {
				res.info, res.coverage = blockscoutAccount(ctx, network, addr)
			}
		}(index, network)
	}
	if err := collectReads(ctx, cancel, done, len(results), finish); err != nil {
		return nil, Coverage{}, err
	}

	var out []AddressInfo
	var coverage Coverage
	for _, res := range results {
		coverage.Merge(res.coverage)
		if res.info.TxCountUnavailable {
			coverage.Limits = append(coverage.Limits, ReadLimit{Address: addr, Chain: res.info.Chain, Source: "counters", Detail: "Address transaction count is unavailable"})
		}
		if res.info.Balance > 0 || res.info.TxCount > 0 || (len(e.Networks) == 1 && res.coverage.Succeeded > 0) {
			out = append(out, res.info)
		}
	}
	return out, coverage, nil
}

func (e *EVM) Transfers(addr string, limit int) ([]Transfer, error) {
	transfers, coverage := e.readTransfers(addr, limit)
	if coverage.Succeeded == 0 {
		return nil, fmt.Errorf("EVM transfer sources unavailable (%d failed)", coverage.Failed)
	}
	return transfers, nil
}

func (e *EVM) readTransfers(addr string, limit int) ([]Transfer, Coverage) {
	rows, coverage, _ := e.transfersProgress(context.Background(), addr, limit, nil)
	return rows, coverage
}

func (e *EVM) transfersProgress(ctx context.Context, addr string, limit int, finish ReadFinished) ([]Transfer, Coverage, error) {
	if err := ctx.Err(); err != nil {
		return nil, Coverage{}, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	addr = CanonicalAddress(addr)
	type result struct {
		transfers []Transfer
		coverage  Coverage
	}
	results := make([]result, len(e.Networks))
	internals := make([]result, len(e.Networks))
	count := TransferReadCount(e)
	done := make(chan finishedRead, count)
	for index, network := range e.Networks {
		if network.Name == "ethereum" {
			go func(index int, network evmNetwork) {
				defer func() { done <- finishedRead{"internal", network.Name} }()
				defer safe.Recover(func(f error) { internals[index].coverage.record(addr, network.Name, "", "internal transfers", f) })
				internals[index].transfers, internals[index].coverage = readEthereumInternalTransfers(ctx, addr, network, limit)
			}(index, network)
		}

		go func(index int, network evmNetwork) {
			defer func() { done <- finishedRead{"transfers", network.Name} }()
			defer safe.Recover(func(f error) { results[index].coverage.record(addr, network.Name, "", "transfers", f) })
			res := &results[index]
			if network.Portal {
				res.transfers, res.coverage = portalTransfersWithFallback(ctx, addr, network, limit)
				return
			}
			res.transfers, res.coverage = blockscoutHistory(ctx, addr, network, limit)
		}(index, network)
	}
	if err := collectReads(ctx, cancel, done, count, finish); err != nil {
		return nil, Coverage{}, err
	}

	var out []Transfer
	var coverage Coverage
	for _, res := range append(results, internals...) {
		coverage.Merge(res.coverage)
		for _, t := range res.transfers {
			if t.From == addr || t.To == addr {
				out = append(out, t)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Timestamp > out[j].Timestamp })
	if limit > 0 && len(out) >= limit {
		chain := "evm"
		if len(e.Networks) == 1 {
			chain = e.Networks[0].Name
		}
		coverage.Samples = append(coverage.Samples, ReadLimit{Address: addr, Chain: chain, Source: "transfer history",
			Detail: fmt.Sprintf("Requested the latest %d transfers", limit)})
		out = out[:limit]
	}
	return out, coverage, nil
}

func parseTime(s string) int64 {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return 0
	}
	return t.Unix()
}
