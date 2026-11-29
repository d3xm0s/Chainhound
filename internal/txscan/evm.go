package txscan

import (
	"context"
	"errors"
	"sync"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/evmx"
	"github.com/d3xm0s/chainhound/internal/safe"
)

// inspectEVM - locate the hash on the given EVM networks and decode every hit.
// A hash is almost always unique to one network, replayed transactions are the
// exception, so every hit is reported.
func inspectEVM(ctx context.Context, chains []chainreg.Chain, hash string, found func(*Tx), failed func(string, error)) {
	if len(chains) == 1 {
		cctx, cancel := context.WithTimeout(ctx, chainTimeout)
		defer cancel()
		tx, err := evmx.DecodeTx(cctx, chains[0], hash)
		switch {
		case errors.Is(err, evmx.ErrNotFound):
		case err != nil:
			failed(chains[0].Key, err)
		default:
			found(fromEVM(tx))
		}
		return
	}

	locs, uncertain := evmx.FindTx(ctx, hash)
	for key, msg := range uncertain {
		failed(key, errors.New(msg))
	}
	var wg sync.WaitGroup
	for _, loc := range locs {
		wg.Add(1)
		go func(loc evmx.Location) {
			defer wg.Done()
			defer safe.Recover(func(f error) { failed(loc.Chain.Key, f) })
			cctx, cancel := context.WithTimeout(ctx, chainTimeout)
			defer cancel()
			tx, err := loc.Decode(cctx)
			if err != nil {
				failed(loc.Chain.Key, err)
				return
			}
			found(fromEVM(tx))
		}(loc)
	}
	wg.Wait()
}

// fromEVM - an EVM transaction in the shape shared by every network
func fromEVM(t *evmx.Tx) *Tx {
	out := &Tx{
		Hash: t.Hash, Chain: t.Chain, ChainName: t.ChainName, Status: t.Status,
		Block: t.Block, Timestamp: t.Timestamp, From: t.From, To: t.To,
		Method: t.Method, Selector: t.Selector, Fee: t.Fee, FeeAsset: t.FeeAsset,
		Movements: make([]Movement, 0, len(t.Transfers)),
		Notes:     append([]string(nil), t.Notes...),
	}
	for _, m := range t.Transfers {
		out.Movements = append(out.Movements, Movement{
			Kind: m.Kind, From: m.From, To: m.To, Asset: m.Asset, AssetAddr: m.AssetAddr,
			Amount: m.Amount, AmountRaw: m.AmountRaw, TokenID: m.TokenID,
		})
	}
	if t.Created != "" {
		out.Notes = append(out.Notes, "deployed contract "+t.Created)
	}
	return out
}
