package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
)

const ledgerExplorer = "https://explorers.api.live.ledger.com/blockchain/v4/"

func ledgerPage(ctx context.Context, addr string, network evmNetwork, from, to int64) ([]portalEvent, int64, error) {
	slug := map[string]string{"polygon": "matic", "bsc": "bnb"}[network.Name]
	addr = CanonicalAddress(addr)
	if slug == "" || !reEVM.MatchString(addr) || from < 0 || from > to {
		return nil, from - 1, fmt.Errorf("invalid Ledger network, address or range")
	}
	base := ledgerExplorer + slug
	var anchor []struct {
		Hash   string
		Height *int64
	}
	if err := getIndexedJSON(ctx, fmt.Sprintf("%s/block/%d", base, to), &anchor); err != nil {
		return nil, from - 1, err
	}
	if len(anchor) != 1 || anchor[0].Height == nil || *anchor[0].Height != to || !validIndexedHash(anchor[0].Hash) {
		return nil, from - 1, fmt.Errorf("Ledger has no indexed block %d", to)
	}
	rpc := indexedRPC(ctx, network)
	if err := rpc.checkChain(network.ChainID); err != nil {
		return nil, from - 1, err
	}
	head, err := rpc.block(uint64(to), false)
	if err != nil {
		return nil, from - 1, err
	}
	if anchor[0].Hash != head.Hash {
		return nil, from - 1, fmt.Errorf("Ledger and RPC disagree on block %d", to)
	}
	// Request unfiltered wallet history. Resolve each candidate through its
	// receipt, including transactions indexed solely through ERC-20 events.
	const pageSize = 64
	params := url.Values{
		"from_height": {strconv.FormatInt(from, 10)}, "to_height": {strconv.FormatInt(to, 10)},
		"filtering": {"false"}, "order": {"ascending"}, "batch_size": {strconv.Itoa(pageSize)},
	}
	seenTokens, seenHashes := map[string]bool{}, map[string]bool{}
	var rows []portalEvent
	lastHeight, complete, committed := from-1, from-1, 0
	for page := 0; page < 32; page++ {
		var reply struct {
			Data []struct {
				Hash  string
				Block struct{ Height *int64 }
			}
			Token json.RawMessage
		}
		if err := getIndexedJSON(ctx, base+"/address/"+addr+"/txs?"+params.Encode(), &reply); err != nil {
			return rows[:committed], complete, err
		}
		if reply.Data == nil || len(reply.Data) > pageSize || len(reply.Token) == 0 {
			return rows[:committed], complete, fmt.Errorf("invalid Ledger address page")
		}
		for _, tx := range reply.Data {
			if !validIndexedHash(tx.Hash) || seenHashes[tx.Hash] || tx.Block.Height == nil || *tx.Block.Height < from || *tx.Block.Height > to || *tx.Block.Height < lastHeight {
				return nil, from - 1, fmt.Errorf("invalid Ledger transaction order or identity")
			}
			height := *tx.Block.Height
			// The ordered address index establishes the previous block boundary.
			// A failing receipt leaves only its own block and later blocks unread.
			if height > lastHeight {
				complete, committed, lastHeight = height-1, len(rows), height
			}
			seenHashes[tx.Hash] = true
			events, err := indexedCandidateTransaction(rpc, tx.Hash, addr, network, height, height)
			if err != nil {
				return rows[:committed], complete, err
			}
			rows = append(rows, events...)
		}
		var next string
		if err := json.Unmarshal(reply.Token, &next); err != nil {
			return rows[:committed], complete, fmt.Errorf("invalid Ledger continuation token")
		}
		if next == "" {
			if len(reply.Data) < pageSize {
				return rows, to, nil
			}
			return rows[:committed], complete, fmt.Errorf("full Ledger page without continuation token")
		}
		if len(reply.Data) == 0 || seenTokens[next] {
			return rows[:committed], complete, fmt.Errorf("Ledger pagination did not advance")
		}
		seenTokens[next] = true
		params.Set("token", next)
	}
	return rows[:committed], complete, fmt.Errorf("Ledger address pagination limit reached")
}
