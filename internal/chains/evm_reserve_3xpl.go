package chains

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const threeXplOrigin = "https://sandbox-api.3xpl.com"
const threeXplPageSize = 100

var threeXplNetworks = map[string]string{"arbitrum": "arbitrum-one", "polygon": "polygon", "base": "base"}

// All chains and concurrent traces share the public sandbox's request quota.
var threeXplQuota struct {
	sync.Mutex
	next time.Time
}

func threeXplGet(ctx context.Context, path string, out any) error {
	retried := false
	for {
		threeXplQuota.Lock()
		delay := time.Until(threeXplQuota.next)
		if delay <= 0 {
			threeXplQuota.next = time.Now().Add(1250 * time.Millisecond)
			threeXplQuota.Unlock()
			err := getIndexedJSON(ctx, threeXplOrigin+path, out)
			var busy *indexHTTPError
			if !errors.As(err, &busy) || busy.status != 429 {
				return err
			}
			retryAt := time.Now().Add(max(3*time.Second, busy.retryAfter))
			threeXplQuota.Lock()
			if retryAt.After(threeXplQuota.next) {
				threeXplQuota.next = retryAt
			}
			threeXplQuota.Unlock()
			if deadline, ok := ctx.Deadline(); retried || (ok && !deadline.After(retryAt)) {
				return err
			}
			retried = true
			continue
		}
		threeXplQuota.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

type threeXplEvent struct {
	Block       *int64
	SortKey     *int64 `json:"sort_key"`
	Transaction string
}

type threeXplAddressPage struct {
	Context struct{ Code int }
	Data    struct {
		Address struct {
			Address string
			Events  map[string]*int64
		}
		Events map[string][]threeXplEvent
	}
}

type threeXplPosition struct{ block, index int64 }

// Retain candidate transactions only; the provider's accounting rows also
// include fees, rewards and the debit/credit sides of a self transfer.
func collectThreeXplPage(rows []threeXplEvent, prev *threeXplPosition, start, end int64, hashes map[string]int64) (bool, error) {
	if rows == nil || len(rows) > threeXplPageSize {
		return false, fmt.Errorf("3xpl omitted or exceeded a requested module page")
	}
	for _, row := range rows {
		if row.Block == nil || row.SortKey == nil || *row.Block < 0 || *row.SortKey < 0 {
			return false, fmt.Errorf("3xpl returned an invalid event position")
		}
		if prev.block >= 0 && (*row.Block > prev.block || (*row.Block == prev.block && *row.SortKey >= prev.index)) {
			return false, fmt.Errorf("3xpl address pagination changed order")
		}
		prev.block, prev.index = *row.Block, *row.SortKey
		if *row.Block < start {
			return true, nil
		}
		if *row.Block > end {
			continue
		}
		hash := strings.ToLower(row.Transaction)
		if !validIndexedHash(hash) {
			return false, fmt.Errorf("3xpl returned an invalid transaction hash")
		}
		if b, ok := hashes[hash]; ok && b != *row.Block {
			return false, fmt.Errorf("3xpl returned inconsistent transaction heights")
		}
		hashes[hash] = *row.Block
	}
	return len(rows) < threeXplPageSize, nil
}

// Some public replies omit all-time totals or return null. When present,
// they provide an additional check against a truncated final address page.
func validateThreeXplCount(total *int64, page, count int, oldest, start int64) error {
	if total == nil {
		return nil
	}
	if *total < 0 {
		return fmt.Errorf("3xpl returned an invalid module event count")
	}
	seen := int64(page*threeXplPageSize + count)
	crossedStart := oldest >= 0 && oldest < start
	if !crossedStart && (seen > *total || (count < threeXplPageSize && seen < *total)) {
		return fmt.Errorf("3xpl module count disagrees with address pagination")
	}
	return nil
}

func threeXplIndexHash(ctx context.Context, slug string, modules []string, height int64) (string, error) {
	var indexed struct {
		Context struct{ Code int }
		Data    struct {
			Block struct {
				Block  *int64
				Hash   string
				Events map[string]*int64
			}
		}
	}
	if err := threeXplGet(ctx, fmt.Sprintf("/%s/block/%d?data=block&from=%s", slug, height, strings.Join(modules, ",")), &indexed); err != nil {
		return "", err
	}
	b := indexed.Data.Block
	if indexed.Context.Code != 200 || b.Block == nil || *b.Block != height || !validIndexedHash(b.Hash) ||
		b.Events[modules[0]] == nil || b.Events[modules[1]] == nil || *b.Events[modules[0]] < 0 || *b.Events[modules[1]] < 0 {
		return "", fmt.Errorf("3xpl has not indexed native and ERC-20 records at block %d", height)
	}
	return b.Hash, nil
}

func threeXplPage(ctx context.Context, addr string, network evmNetwork, start, end int64) ([]portalEvent, int64, error) {
	slug := threeXplNetworks[network.Name]
	addr = CanonicalAddress(addr)
	if slug == "" || !reEVM.MatchString(addr) || start < 0 || end < start {
		return nil, start - 1, fmt.Errorf("invalid 3xpl network, address or range")
	}
	modules := []string{slug + "-main", slug + "-erc-20"}
	all := strings.Join(modules, ",")
	// Independent modules can trail the chain or start above the requested
	// history. A chain tip alone cannot establish either bound.
	heights := []int64{end}
	if start != end {
		heights = append(heights, start)
	}
	hashesAtBound := make([]string, len(heights))
	for i, height := range heights {
		hash, err := threeXplIndexHash(ctx, slug, modules, height)
		if err != nil {
			return nil, start - 1, err
		}
		hashesAtBound[i] = hash
	}
	rpc := &evmRPC{ctx: ctx, endpoint: network.RPC, blocks: make(map[uint64]evmRPCBlock), receipts: make(map[string]evmRPCReceipt)}
	if err := rpc.checkChain(network.ChainID); err != nil {
		return nil, start - 1, err
	}
	for i, height := range heights {
		header, err := rpc.block(uint64(height), false)
		if err != nil {
			return nil, start - 1, err
		}
		if !strings.EqualFold(header.Hash, hashesAtBound[i]) {
			return nil, start - 1, fmt.Errorf("3xpl and RPC disagree on block %d", height)
		}
	}
	readPage := func(module string, page int) (threeXplAddressPage, error) {
		var reply threeXplAddressPage
		url := fmt.Sprintf("/%s/address/%s?data=address,events&from=%s&limit=%d&page=-%d", slug, addr, module, threeXplPageSize, page)
		err := threeXplGet(ctx, url, &reply)
		if err == nil && (reply.Context.Code != 200 || CanonicalAddress(reply.Data.Address.Address) != addr) {
			err = fmt.Errorf("3xpl address reply has wrong address or status")
		}
		return reply, err
	}
	first, err := readPage(all, 0)
	if err != nil {
		return nil, start - 1, err
	}
	hashes := make(map[string]int64)
	for _, module := range modules {
		rows := first.Data.Events[module]
		total := first.Data.Address.Events[module]
		prev := threeXplPosition{block: -1}
		for page := 0; ; page++ {
			done, err := collectThreeXplPage(rows, &prev, start, end, hashes)
			if err != nil {
				return nil, start - 1, err
			}
			if err := validateThreeXplCount(total, page, len(rows), prev.block, start); err != nil {
				return nil, start - 1, err
			}
			if done {
				break
			}
			if page >= 31 {
				return nil, start - 1, fmt.Errorf("3xpl address pagination limit reached")
			}
			next, err := readPage(module, page+1)
			if err != nil {
				return nil, start - 1, err
			}
			rows = next.Data.Events[module]
			if updated := next.Data.Address.Events[module]; updated != nil {
				total = updated
			}
		}
	}
	var out []portalEvent
	for hash, number := range hashes {
		events, err := indexedCandidateTransaction(rpc, hash, addr, network, number, number)
		if err != nil {
			return nil, start - 1, err
		}
		out = append(out, events...)
	}
	return out, end, nil
}
