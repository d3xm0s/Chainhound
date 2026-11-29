package chains

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
)

const (
	ethereumInternalTimeout = 35 * time.Second
	ethereumInternalSource  = "internal-transactions"
)

var ethereumTxHash = regexp.MustCompile(`^0x[0-9a-f]{64}$`)

var ethereumInternalHTTP = netx.New(netx.Options{MaxBody: 8 << 20, Timeout: 12 * time.Second, Retries: 2})

func readInternalJSON(ctx context.Context, endpoint string, out any) error {
	return ethereumInternalHTTP.GetJSON(ctx, endpoint, out, netx.WithRetryStatuses(500, 529))
}

type internalAddress struct {
	Hash string `json:"hash"`
}

type internalFrame struct {
	Hash            string          `json:"transaction_hash"`
	BlockNumber     json.Number     `json:"block_number"`
	TxIndex         json.Number     `json:"transaction_index"`
	Index           *int            `json:"index"`
	Type            string          `json:"type"`
	Success         *bool           `json:"success"`
	Error           *string         `json:"error"`
	From            internalAddress `json:"from"`
	To              internalAddress `json:"to"`
	CreatedContract internalAddress `json:"created_contract"`
	Value           string          `json:"value"`
	Timestamp       string          `json:"timestamp"`
}

type internalCursor struct {
	BlockNumber      json.Number `json:"block_number,omitempty"`
	TransactionIndex json.Number `json:"transaction_index,omitempty"`
	Index            json.Number `json:"index,omitempty"`
	ItemsCount       json.Number `json:"items_count,omitempty"`
}

func (c internalCursor) query() string {
	values := url.Values{"include_zero_value": {"false"}}
	for key, n := range map[string]json.Number{
		"block_number": c.BlockNumber, "transaction_index": c.TransactionIndex,
		"index": c.Index, "items_count": c.ItemsCount,
	} {
		if n != "" {
			values.Set(key, n.String())
		}
	}
	return values.Encode()
}

type internalPage struct {
	Items []internalFrame `json:"items"`
	Next  *internalCursor `json:"next_page_params"`
	Meta  struct {
		Status  int    `json:"status"`
		Message string `json:"message"`
	} `json:"meta"`
}

// transfer distinguishes ordinary non-monetary/reverted frames from malformed
// monetary frames, which must be reflected in the coverage of the result.
func (f internalFrame) transfer(addr string, network evmNetwork) (Transfer, bool) {
	if (f.Error != nil && *f.Error != "") || (f.Success != nil && !*f.Success) || (f.Index != nil && *f.Index == 0) || f.Value == "0" {
		return Transfer{}, false
	}
	switch strings.ToLower(f.Type) {
	case "call", "create", "create2", "selfdestruct", "suicide":
	case "delegatecall", "staticcall", "callcode", "reward":
		return Transfer{}, false
	default:
		return Transfer{}, true
	}
	from, to := CanonicalAddress(f.From.Hash), CanonicalAddress(f.To.Hash)
	if to == "" && (strings.EqualFold(f.Type, "create") || strings.EqualFold(f.Type, "create2")) {
		to = CanonicalAddress(f.CreatedContract.Hash)
	}
	hash := strings.ToLower(f.Hash)
	timestamp := parseTime(f.Timestamp)
	exact := decimalUnits(f.Value, 18)
	amount, err := strconv.ParseFloat(exact, 64)
	if f.Success == nil || f.Index == nil || *f.Index < 0 || !ethereumTxHash.MatchString(hash) ||
		!reEVM.MatchString(from) || !reEVM.MatchString(to) || (from != addr && to != addr) ||
		timestamp <= 0 || err != nil {
		return Transfer{}, true
	}
	if from == to || amount == 0 {
		return Transfer{}, false
	}
	return Transfer{
		TxID: hash, Chain: network.Name, From: from, To: to,
		Amount: amount, AmountExact: exact, Asset: network.Native,
		AssetID: "native", EventID: "trace:" + strconv.Itoa(*f.Index), Timestamp: timestamp,
	}, false
}

// Pages are ordered from the most recent event for address queries. The
// deadline bounds slow or permanently advancing sources without cutting off a
// valid, sparse history after an arbitrary number of successful reads.
type internalPager struct {
	base, endpoint string
	filter         string
	seen           map[string]bool
}

func newInternalPager(base string) *internalPager {
	return &internalPager{base: base, endpoint: base + "?" + (internalCursor{}).query(), seen: make(map[string]bool)}
}

func (p *internalPager) seek(c internalCursor) {
	p.endpoint = p.base + "?" + c.query()
	if p.filter != "" {
		p.endpoint += "&filter=" + url.QueryEscape(p.filter)
	}
}

func (p *internalPager) read(ctx context.Context) (internalPage, error) {
	var page internalPage
	if err := ctx.Err(); err != nil {
		return page, err
	}
	cursor, err := url.Parse(p.endpoint)
	if err != nil {
		return page, err
	}
	position := cursor.Query()
	position.Del("items_count") // a changing counter alone cannot advance the cursor
	key := position.Encode()
	if p.seen[key] {
		return page, fmt.Errorf("Blockscout repeated its pagination cursor")
	}
	p.seen[key] = true
	if err := readInternalJSON(ctx, p.endpoint, &page); err != nil {
		return page, err
	}
	if page.Items == nil {
		return page, fmt.Errorf("missing internal transaction items")
	}
	if page.indexing() && len(page.Items) == 0 {
		return page, fmt.Errorf("Blockscout is still indexing internal transactions for this address")
	}
	p.endpoint = ""
	if page.Next != nil {
		p.seek(*page.Next)
	}
	return page, nil
}

func (p internalPage) indexing() bool { return p.Meta.Status == 2 || p.Meta.Message != "" }

// When the address index supplies an incomplete monetary row, verify the
// transaction status, timestamp and its full set of traces. Blockscout marks
// descendants of failed calls with a "Parent reverted" error. Preserve the
// trace index from the provider so the address and transaction views dedupe.
type internalTxCheck struct {
	reverted    bool
	blockNumber int64
	position    json.Number
	frames      []internalFrame
}

func readInternalTxCheck(ctx context.Context, hash, addr string, network evmNetwork, coverage *Coverage) *internalTxCheck {
	base := network.Host + "/api/v2/transactions/" + hash
	var tx struct {
		Hash      string      `json:"hash"`
		Block     json.Number `json:"block_number"`
		Position  json.Number `json:"position"`
		Status    string      `json:"status"`
		Timestamp string      `json:"timestamp"`
	}
	err := readInternalJSON(ctx, base, &tx)
	if err == nil && (!strings.EqualFold(tx.Hash, hash) || (tx.Status != "ok" && tx.Status != "error")) {
		err = fmt.Errorf("invalid transaction identity or execution status")
	}
	if err == nil && tx.Status == "ok" && parseTime(tx.Timestamp) <= 0 {
		err = fmt.Errorf("missing transaction block timestamp")
	}
	coverage.record(addr, network.Name, "Blockscout", ethereumInternalSource, err)
	if err != nil {
		return nil
	}
	height, _ := tx.Block.Int64()
	if tx.Status == "error" {
		return &internalTxCheck{reverted: true, blockNumber: height, position: tx.Position}
	}
	pager := newInternalPager(base + "/internal-transactions")
	var frames []internalFrame
	for pager.endpoint != "" {
		page, err := pager.read(ctx)
		coverage.record(addr, network.Name, "Blockscout", ethereumInternalSource, err)
		if err != nil || page.indexing() {
			return nil
		}
		for _, f := range page.Items {
			if f.Hash != "" && !strings.EqualFold(f.Hash, hash) {
				return nil
			}
			f.Hash, f.Timestamp = hash, tx.Timestamp
			frames = append(frames, f)
		}
	}
	// Match the address endpoint's newest-first ordering within a transaction.
	sort.SliceStable(frames, func(i, j int) bool {
		if frames[i].Index == nil {
			return false
		}
		return frames[j].Index == nil || *frames[i].Index > *frames[j].Index
	})
	return &internalTxCheck{frames: frames, blockNumber: height, position: tx.Position}
}

func (check *internalTxCheck) resolve(want internalFrame, addr string, network evmNetwork) ([]Transfer, bool) {
	if check == nil {
		return nil, false
	}
	if check.reverted {
		return nil, true
	}
	var moves []Transfer
	matched := false
	for _, f := range check.frames {
		if !sameInternalFrame(want, f) {
			continue
		}
		move, invalid := f.transfer(addr, network)
		if invalid {
			return nil, false
		}
		matched = true
		if move.TxID != "" {
			moves = append(moves, move)
		}
	}
	return moves, matched
}

func sameInternalFrame(want, got internalFrame) bool {
	if got.Index == nil || *got.Index < 0 {
		return false
	}
	if want.Index != nil && *want.Index >= 0 {
		return *want.Index == *got.Index
	}
	// A row without an index must still identify the movement. The
	// transaction's absence of an address row is not evidence of a revert.
	from, to := want.From.Hash, want.To.Hash
	if to == "" {
		to = want.CreatedContract.Hash
	}
	gotTo := got.To.Hash
	if gotTo == "" {
		gotTo = got.CreatedContract.Hash
	}
	value := decimalUnits(want.Value, 18)
	return reEVM.MatchString(from) && reEVM.MatchString(to) && value != "" &&
		strings.EqualFold(want.Type, got.Type) && strings.EqualFold(from, got.From.Hash) &&
		strings.EqualFold(to, gotTo) && value == decimalUnits(got.Value, 18)
}

func readEthereumInternalTransfers(ctx context.Context, addr string, network evmNetwork, limit int) ([]Transfer, Coverage) {
	ctx, cancel := context.WithTimeout(ctx, ethereumInternalTimeout)
	defer cancel()
	return readEthereumInternalHistory(ctx, addr, network, limit)
}

type internalAddressHistory struct {
	addr     string
	network  evmNetwork
	seen     map[string]bool
	checked  map[string]*internalTxCheck
	moves    []Transfer
	coverage Coverage
}

func newInternalAddressHistory(addr string, network evmNetwork) *internalAddressHistory {
	return &internalAddressHistory{addr: CanonicalAddress(addr), network: network, seen: make(map[string]bool), checked: make(map[string]*internalTxCheck)}
}

func (h *internalAddressHistory) scope(detail string) ReadLimit {
	return ReadLimit{Address: h.addr, Chain: h.network.Name, Source: ethereumInternalSource, Detail: detail}
}

func (h *internalAddressHistory) add(move Transfer) {
	key := move.TxID + "/" + move.EventID
	if move.TxID != "" && !h.seen[key] {
		h.seen[key] = true
		h.moves = append(h.moves, move)
	}
}

func (h *internalAddressHistory) read(ctx context.Context, pager *internalPager, limit int) (internalPage, error) {
	page, err := pager.read(ctx)
	h.coverage.record(h.addr, h.network.Name, "Blockscout", ethereumInternalSource, err)
	if err != nil {
		pager.endpoint = ""
		return page, err
	}
	var trouble []error
	if page.indexing() {
		trouble = append(trouble, errors.New("Blockscout is still indexing internal transactions for this address"))
	}
	unverified := 0
	for i, frame := range page.Items {
		if ctx.Err() != nil {
			trouble = append(trouble, ctx.Err())
			break
		}
		move, invalid := frame.transfer(h.addr, h.network)
		if invalid {
			hash := strings.ToLower(frame.Hash)
			check, checked := h.checked[hash]
			if !checked && ethereumTxHash.MatchString(hash) {
				check = readInternalTxCheck(ctx, hash, h.addr, h.network, &h.coverage)
				h.checked[hash] = check
			}
			recovered, ok := check.resolve(frame, h.addr, h.network)
			for _, t := range recovered {
				h.add(t)
			}
			if !ok {
				unverified++
			}
		} else {
			h.add(move)
		}
		if limit > 0 && len(h.moves) >= limit {
			if len(h.moves) > limit || i+1 < len(page.Items) || page.Next != nil {
				h.coverage.Samples = append(h.coverage.Samples, h.scope(fmt.Sprintf("Requested the latest %d internal ETH transfers", limit)))
			}
			h.moves = h.moves[:limit]
			break
		}
	}
	if unverified > 0 {
		trouble = append(trouble, fmt.Errorf("%d internal transaction rows could not be verified", unverified))
	}
	for _, err := range trouble {
		h.coverage.Limits = append(h.coverage.Limits, h.scope(err.Error()))
	}
	return page, errors.Join(trouble...)
}

func readEthereumInternalHistory(ctx context.Context, addr string, network evmNetwork, limit int) ([]Transfer, Coverage) {
	h := newInternalAddressHistory(addr, network)
	pager := newInternalPager(network.Host + "/api/v2/addresses/" + h.addr + "/internal-transactions")
	for pager.endpoint != "" {
		h.read(ctx, pager, limit)
		if limit > 0 && len(h.moves) == limit {
			break
		}
	}
	return h.moves, h.coverage
}

// ReadEthereumInternalPage reads one Ethereum mainnet address page. An empty
// cursor starts at the latest transfer, and an empty continuation ends a
// successful traversal. On an incomplete page, retry using the input cursor.
func ReadEthereumInternalPage(ctx context.Context, address, cursor string) ([]Transfer, string, error) {
	page, err := ReadEthereumInternalHistoryPage(ctx, address, cursor)
	return page.Transfers, page.Next, err
}

// ReadEthereumInternalHistoryPage also reports the block and raw trace count
// covered by this page, including valid traces without a monetary transfer.
func ReadEthereumInternalHistoryPage(ctx context.Context, address, cursor string) (EVMHistoryPage, error) {
	result := EVMHistoryPage{Provider: "Blockscout"}
	addr := CanonicalAddress(address)
	if !reEVM.MatchString(addr) {
		return result, errors.New("invalid Ethereum address")
	}
	input, err := decodeInternalCursor(addr, cursor)
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, ethereumInternalTimeout)
	defer cancel()
	network := evmNetwork{Name: "ethereum", Host: "https://eth.blockscout.com", ChainID: 1, Native: "ETH"}
	h := newInternalAddressHistory(addr, network)
	pager := newInternalPager(network.Host + "/api/v2/addresses/" + addr + "/internal-transactions")
	pager.endpoint = pager.base + "?" + input.query()
	primary, stop := context.WithTimeout(ctx, 16*time.Second)
	page, err := h.read(primary, pager, 0)
	stop()
	result.Transfers = h.moves
	if err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		reserve, reserveErr := internalReservePage(ctx, addr, network, input, page, h.moves)
		if reserveErr != nil {
			return result, errors.Join(err, reserveErr)
		}
		return reserve, nil
	}
	result.RowsRead = len(page.Items)
	if page.Next == nil {
		for _, frame := range page.Items {
			height, err := strconv.ParseUint(string(frame.BlockNumber), 10, 64)
			if err == nil && height > 0 && (result.OldestBlock == 0 || height < result.OldestBlock) {
				result.OldestBlock = height
			}
		}
		result.Done = true
		return result, nil
	}
	next := *page.Next
	if !next.valid() || (cursor != "" && !next.before(input)) {
		return result, errors.New("invalid Blockscout internal history continuation")
	}
	result.Next = next.encode(addr)
	result.OldestBlock, _ = strconv.ParseUint(string(next.BlockNumber), 10, 64)
	return result, nil
}

func (c internalCursor) encode(addr string) string {
	token := strings.Join([]string{"1", addr, c.BlockNumber.String(), c.TransactionIndex.String(), c.Index.String(), c.ItemsCount.String()}, "|")
	return base64.RawURLEncoding.EncodeToString([]byte(token))
}

func decodeInternalCursor(addr, token string) (internalCursor, error) {
	if token == "" {
		return internalCursor{}, nil
	}
	var c internalCursor
	if len(token) <= 256 {
		buf, err := base64.RawURLEncoding.DecodeString(token)
		fields := strings.Split(string(buf), "|")
		if err == nil && len(fields) == 6 && fields[0] == "1" && fields[1] == addr {
			c = internalCursor{BlockNumber: json.Number(fields[2]), TransactionIndex: json.Number(fields[3]), Index: json.Number(fields[4]), ItemsCount: json.Number(fields[5])}
			if c.valid() {
				return c, nil
			}
		}
	}
	return internalCursor{}, errors.New("invalid Ethereum internal history cursor")
}

func (c internalCursor) valid() bool {
	for i, value := range []json.Number{c.BlockNumber, c.TransactionIndex, c.Index, c.ItemsCount} {
		if i == 3 && value == "" {
			continue
		}
		n, err := value.Int64()
		if err != nil || n < 0 || strconv.FormatInt(n, 10) != value.String() {
			return false
		}
	}
	return true
}

func (c internalCursor) before(other internalCursor) bool {
	current := []json.Number{c.BlockNumber, c.TransactionIndex, c.Index}
	previous := []json.Number{other.BlockNumber, other.TransactionIndex, other.Index}
	for i, field := range current {
		a, _ := field.Int64()
		b, _ := previous[i].Int64()
		if a != b {
			return a < b
		}
	}
	return false
}
