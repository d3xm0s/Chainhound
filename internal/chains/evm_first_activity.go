package chains

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/quantity"
	"github.com/d3xm0s/chainhound/internal/safe"
)

// FirstActivityEvent is either an actual movement or the top-level transaction
// envelope. The latter can have zero value, fail, or deploy a contract.
type FirstActivityEvent struct {
	Transfer
	blockHash        string
	Block            int64  `json:"block"`
	TxIndex          int64  `json:"tx_index"`
	Verification     string `json:"verification,omitempty"`
	Kind             string `json:"kind"`
	Status           string `json:"status"`
	ContractCreation bool   `json:"contract_creation,omitempty"`
	CreatedContract  string `json:"created_contract,omitempty"`
}

type FirstActivitySearch struct {
	State           string                `json:"state"`
	FromBlock       int64                 `json:"from_block"`
	ToBlock         int64                 `json:"to_block"`
	Reason          string                `json:"reason,omitempty"`
	Event           *FirstActivityEvent   `json:"event,omitempty"`
	SameTransaction []*FirstActivityEvent `json:"same_transaction,omitempty"`
}

type EVMFirstActivity struct {
	Chain     string                         `json:"chain"`
	Address   string                         `json:"address"`
	Head      int64                          `json:"head"`
	Source    string                         `json:"source"`
	SourceURL string                         `json:"source_url"`
	Incoming  FirstActivitySearch            `json:"incoming"`
	Outgoing  FirstActivitySearch            `json:"outgoing"`
	Feeds     map[string]FirstActivitySearch `json:"feeds"`
}

// ReadEVMFirstActivity checks account indexes from genesis at a fixed finalized
// height. Contract calls, fees, NFT events and ERC-4337 user operations are
// not themselves incoming funding. No query uses an account's current balance.
func ReadEVMFirstActivity(ctx context.Context, chain, address string) (EVMFirstActivity, error) {
	addr := CanonicalAddress(address)
	result := EVMFirstActivity{Chain: chain, Address: addr, Source: "Ledger / Etherscan + RPC", SourceURL: chainreg.AddressURL(chain, addr)}
	var n evmNetwork
	for _, candidate := range NewEVM().Networks {
		if candidate.Name == chain {
			n = candidate
			break
		}
	}
	if n.ChainID == 0 || !reEVM.MatchString(addr) {
		return result, errors.New("invalid EVM network or address")
	}
	reg, _ := chainreg.ByKey(chain)
	if n.RPC == "" && len(reg.RPC) > 0 {
		n.RPC = reg.RPC[0]
		if len(reg.RPC) > 1 {
			n.HistoryRPC = reg.RPC[1]
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 42*time.Second)
	defer cancel()
	var err error
	var indexedHead int64
	for _, endpoint := range historyRPCEndpoints(n.HistoryRPC, n.RPC, reg.RPC) {
		probe, stop := context.WithTimeout(ctx, 6*time.Second)
		n.RPC, n.HistoryRPC = endpoint, endpoint
		var head int64
		head, err = finalizedRPCNumber(probe, n)
		if err == nil {
			result.Head = head
			indexedHead, err = ledgerHistoryAnchor(probe, n, head)
		}
		stop()
		if err == nil || ctx.Err() != nil {
			break
		}
	}
	if err != nil {
		missing := FirstActivitySearch{State: "unavailable", Reason: err.Error()}
		result.Incoming, result.Outgoing = missing, missing
		result.Feeds = map[string]FirstActivitySearch{"native": missing, "erc20": missing, "internal": missing}
		return result, nil
	}
	// Each feed owns its RPC cache. Native incoming and outgoing share the
	// same account pages, but either result can survive a failure in the other.
	var native, token, internal FirstActivitySearch
	var wg sync.WaitGroup
	for _, feed := range []string{"native", "erc20", "internal"} {
		wg.Add(1)
		go func(feed string) {
			defer wg.Done()
			set := func(in, out FirstActivitySearch) {
				switch feed {
				case "native":
					native, result.Outgoing = in, out
				case "erc20":
					token = in
				case "internal":
					internal = in
				}
			}
			defer safe.Recover(func(f error) {
				missing := FirstActivitySearch{State: "unavailable", Reason: f.Error()}
				set(missing, missing)
			})
			set(firstActivityFeed(ctx, n, addr, feed, indexedHead))
		}(feed)
	}
	wg.Wait()
	result.Feeds = map[string]FirstActivitySearch{"native": native, "erc20": token, "internal": internal}
	result.Incoming = earliestFunding(indexedHead, native, internal, token)
	if internal.Event != nil {
		switch {
		case strings.Contains(internal.Event.Verification, "3xpl"):
			result.Source += " + 3xpl"
		case strings.Contains(internal.Event.Verification, "tatum.io"):
			result.Source += " + Tatum"
		}
	}
	return result, nil
}

func historyRPCEndpoints(preferred, alternate string, candidates []string) []string {
	var out []string
	for _, endpoint := range append([]string{preferred, alternate}, candidates...) {
		if endpoint != "" && !slices.Contains(out, endpoint) {
			out = append(out, endpoint)
		}
	}
	return out
}

// Earlier positions must be exhausted before reporting an earliest event. The
// bounded prefix remains useful even when an exceptionally busy address hits the page cap.
const firstActivityPageSize = 32
const firstActivityMaxPages = 8

func firstActivityFeed(ctx context.Context, n evmNetwork, addr, feed string, head int64) (FirstActivitySearch, FirstActivitySearch) {
	action := map[string]string{"native": "txlist", "erc20": "tokentx", "internal": "txlistinternal"}[feed]
	rpc := indexedRPC(ctx, n)
	var incoming, outgoing FirstActivitySearch
	lastBlock, lastIndex := int64(-1), int64(-1)
	var previousPage []ledgerHistoryRow
	gap := func(s *FirstActivitySearch, e error) {
		if s.State != "" {
			return
		}
		s.State = "partial"
		s.ToBlock = max(0, lastBlock-1)
		if lastBlock < 0 {
			s.State = "unavailable"
		}
		s.Reason = e.Error()
	}
	finish := func(s *FirstActivitySearch, e *FirstActivityEvent) {
		s.State, s.Event, s.ToBlock = "found", e, e.Block
	}
	for page := 1; page <= firstActivityMaxPages; page++ {
		rows, err := firstActivityPage(ctx, n, addr, action, page, head)
		if err == nil && len(rows) > 0 && slices.Equal(rows, previousPage) {
			err = errors.New("account index repeated a page")
		}
		if err != nil {
			gap(&incoming, err)
			gap(&outgoing, err)
			return incoming, outgoing
		}
		previousPage = rows
		// Validate the returned order even when the candidate occurs on its first row.
		b, i := lastBlock, lastIndex
		for _, row := range rows {
			next, be := strconv.ParseInt(row.BlockNumber, 10, 64)
			pos, ie := strconv.ParseInt(row.TransactionIndex, 10, 64)
			if be != nil || ie != nil || next < 0 || next > head || pos < 0 || next < b || next == b && pos < i {
				err = errors.New("invalid or unordered address index page")
				gap(&incoming, err)
				gap(&outgoing, err)
				return incoming, outgoing
			}
			b, i = next, pos
		}
		for _, row := range rows {
			block, _ := strconv.ParseInt(row.BlockNumber, 10, 64)
			index, _ := strconv.ParseInt(row.TransactionIndex, 10, 64)
			ts, te := strconv.ParseInt(row.TimeStamp, 10, 64)
			from, to := CanonicalAddress(row.From), CanonicalAddress(row.To)
			target := to
			if target == "" {
				target = CanonicalAddress(row.ContractAddress)
			}
			value, ve := quantity.Uint256(row.Value, 10)
			if te != nil || ts <= 0 ||
				!validIndexedHash(row.Hash) || !(validIndexedHash(row.BlockHash) || feed == "internal" && row.BlockHash == "") ||
				!reEVM.MatchString(from) || (to != "" && !reEVM.MatchString(to)) || (from != addr && target != addr) || !ve || value.Sign() < 0 || value.BitLen() > 256 {
				err = errors.New("invalid or unordered address index row")
				gap(&incoming, err)
				gap(&outgoing, err)
				return incoming, outgoing
			}
			lastBlock, lastIndex = block, index
			if outgoing.State == "" && feed == "native" && from == addr {
				e, err := verifyFirstCandidate(rpc, n, addr, "outgoing", row, block, index, ts)
				if err != nil {
					gap(&outgoing, err)
				} else if e != nil {
					finish(&outgoing, e)
				}
			}
			if incoming.State == "" && target == addr && from != addr && value.Sign() > 0 {
				e, err := verifyFirstCandidate(rpc, n, addr, feed, row, block, index, ts)
				if err != nil {
					gap(&incoming, err)
				} else if e != nil {
					finish(&incoming, e)
				}
			}
			if incoming.State != "" && (feed != "native" || outgoing.State != "") {
				return incoming, outgoing
			}
		}
		if len(rows) < firstActivityPageSize {
			for _, s := range []*FirstActivitySearch{&incoming, &outgoing} {
				if s.State == "" {
					s.State = "empty"
					s.ToBlock = head
				}
			}
			return incoming, outgoing
		}
	}
	err := fmt.Errorf("address index prefix limited to %d rows", firstActivityPageSize*firstActivityMaxPages)
	gap(&incoming, err)
	gap(&outgoing, err)
	return incoming, outgoing
}

func verifyFirstCandidate(rpc *evmRPC, n evmNetwork, addr, feed string, row ledgerHistoryRow, block, index, timestamp int64) (*FirstActivityEvent, error) {
	read := func(provider *evmRPC) (*FirstActivityEvent, error) {
		if feed == "outgoing" {
			return firstEnvelope(provider, n, row, block, index, timestamp)
		}
		return firstIncoming(provider, n, addr, feed, row, block, index, timestamp)
	}
	event, err := read(rpc)
	if err == nil {
		return event, nil
	}
	if errors.Is(err, errFirstTrace) {
		return nil, fmt.Errorf("could not verify %s candidate %s at block %d (tx %d): %w", feed, row.Hash, block, index, err)
	}
	reg, _ := chainreg.ByKey(n.Name)
	for _, endpoint := range reg.RPC {
		if endpoint == rpc.endpoint || rpc.ctx.Err() != nil {
			continue
		}
		probe, cancel := context.WithTimeout(rpc.ctx, 6*time.Second)
		backup := n
		backup.HistoryRPC = endpoint
		alternate := indexedRPC(probe, backup)
		if altErr := alternate.checkChain(n.ChainID); altErr == nil {
			event, altErr = read(alternate)
			if altErr == nil {
				cancel()
				return event, nil
			}
		}
		cancel()
		break
	}
	return nil, fmt.Errorf("could not verify %s candidate %s at block %d (tx %d): %w", feed, row.Hash, block, index, err)
}

func firstActivityPage(ctx context.Context, n evmNetwork, addr, action string, page int, head int64) ([]ledgerHistoryRow, error) {
	q := url.Values{"module": {"account"}, "action": {action}, "address": {addr}, "sort": {"asc"}, "startblock": {"0"}, "endblock": {strconv.FormatInt(head, 10)}, "page": {strconv.Itoa(page)}, "offset": {strconv.Itoa(firstActivityPageSize)}}
	reply, err := ledgerScanQuery(ctx, n, q)
	if err != nil {
		return nil, err
	}
	var rows []ledgerHistoryRow
	if err := json.Unmarshal(reply.Result, &rows); err != nil || rows == nil || len(rows) > firstActivityPageSize {
		return nil, fmt.Errorf("invalid %s index response", action)
	}
	if !(reply.Status == "1" && reply.Message == "OK") && !(reply.Status == "0" && strings.EqualFold(reply.Message, "No transactions found") && len(rows) == 0) {
		return nil, fmt.Errorf("%s index rejected the request", action)
	}
	return rows, nil
}

func earliestFunding(head int64, feeds ...FirstActivitySearch) FirstActivitySearch {
	result := FirstActivitySearch{State: "empty", ToBlock: head}
	for _, s := range feeds {
		if s.Event == nil {
			continue
		}
		e, best := s.Event, result.Event
		if best == nil || e.Block < best.Block || (e.Block == best.Block && e.TxIndex < best.TxIndex) {
			result.Event = e
		}
	}
	if result.Event != nil {
		result.State = "found"
		result.ToBlock = result.Event.Block
		for _, s := range feeds {
			if s.Event != nil && s.Event != result.Event && s.Event.TxID == result.Event.TxID && result.Event.Kind != "native" {
				result.SameTransaction = append(result.SameTransaction, s.Event)
			}
		}
	}
	var gaps []string
	anyRead := false
	for _, s := range feeds {
		if s.State != "unavailable" {
			anyRead = true
		}
		if s.State == "unavailable" || (s.State == "partial" && (result.Event == nil || s.ToBlock < result.Event.Block)) {
			result.ToBlock = min(result.ToBlock, s.ToBlock)
			gaps = append(gaps, s.Reason)
		}
	}
	if len(gaps) > 0 {
		result.State = "partial"
		if !anyRead {
			result.State = "unavailable"
		}
		result.Reason = strings.Join(gaps, "; ")
	}
	return result
}

type firstRPCTx struct {
	Hash, BlockHash, BlockNumber, TransactionIndex, From, To, Type, Value, R, S string
	SourceHash                                                                  string
}

func readFirstTransaction(rpc *evmRPC, n evmNetwork, row ledgerHistoryRow, block, index, ts int64) (*FirstActivityEvent, firstRPCTx, error) {
	var tx firstRPCTx
	if err := rpc.call("eth_getTransactionByHash", []any{row.Hash}, &tx); err != nil {
		return nil, tx, err
	}
	height, he := strconv.ParseInt(tx.BlockNumber, 0, 64)
	pos, pe := strconv.ParseInt(tx.TransactionIndex, 0, 64)
	value, ok := parseFirstQuantity(tx.Value)
	if !strings.EqualFold(tx.Hash, row.Hash) || !validIndexedHash(tx.BlockHash) || (row.BlockHash != "" && !strings.EqualFold(tx.BlockHash, row.BlockHash)) ||
		he != nil || pe != nil || height != block || pos != index || !ok || !reEVM.MatchString(tx.From) || tx.To != "" && !reEVM.MatchString(tx.To) {
		return nil, tx, errors.New("index and transaction envelope disagree")
	}
	header, err := rpc.block(uint64(block), false)
	if err != nil {
		return nil, tx, err
	}
	stamp, err := strconv.ParseInt(header.Timestamp, 0, 64)
	if err != nil || ts != stamp || !strings.EqualFold(header.Hash, tx.BlockHash) {
		return nil, tx, errors.New("index and canonical block disagree")
	}
	var receipt struct{ TransactionHash, BlockHash, Status, Root, ContractAddress string }
	if err := rpc.call("eth_getTransactionReceipt", []any{tx.Hash}, &receipt); err != nil {
		return nil, tx, err
	}
	if !strings.EqualFold(receipt.TransactionHash, tx.Hash) || !strings.EqualFold(receipt.BlockHash, tx.BlockHash) {
		return nil, tx, errors.New("receipt and transaction disagree")
	}
	status := ""
	switch receipt.Status {
	case "0x1":
		status = "success"
	case "0x0":
		status = "failed"
	case "":
		if validIndexedHash(receipt.Root) {
			status = "unknown"
		}
	}
	if status == "" {
		return nil, tx, errors.New("missing transaction execution status")
	}
	exact := decimalUnits(value.String(), 18)
	amount, _ := strconv.ParseFloat(exact, 64)
	e := &FirstActivityEvent{blockHash: tx.BlockHash, Transfer: Transfer{TxID: strings.ToLower(tx.Hash), Chain: n.Name, From: CanonicalAddress(tx.From), To: CanonicalAddress(tx.To), Timestamp: stamp,
		AmountExact: exact, Amount: amount, Asset: n.Native, AssetID: "native"}, Block: block, TxIndex: index, Kind: "transaction", Status: status, ContractCreation: tx.To == ""}
	if e.ContractCreation && status == "success" && reEVM.MatchString(receipt.ContractAddress) {
		e.CreatedContract = CanonicalAddress(receipt.ContractAddress)
	}
	return e, tx, nil
}

func parseFirstQuantity(v string) (*big.Int, bool) {
	if !strings.HasPrefix(v, "0x") || len(v) < 3 || len(v) > 66 {
		return nil, false
	}
	n, ok := quantity.Uint256(v[2:], 16)
	return n, ok && n.Sign() >= 0
}

func firstEnvelope(rpc *evmRPC, n evmNetwork, row ledgerHistoryRow, block, index, ts int64) (*FirstActivityEvent, error) {
	e, tx, err := readFirstTransaction(rpc, n, row, block, index, ts)
	if err != nil {
		return nil, err
	}
	if e.From != CanonicalAddress(row.From) || e.To != CanonicalAddress(row.To) || e.AmountExact != decimalUnits(row.Value, 18) {
		return nil, errors.New("account row and transaction sender, target or value disagree")
	}
	typ := uint64(0)
	if tx.Type != "" {
		typ, err = strconv.ParseUint(tx.Type, 0, 64)
		if err != nil {
			return nil, errors.New("invalid transaction type")
		}
	}
	if tx.SourceHash != "" || ((n.ChainID == 10 || n.ChainID == 8453) && typ == 0x7e) || (n.ChainID == 42161 && (typ == 100 || typ == 101 || typ == 102 || typ == 104 || typ == 105 || typ == 106)) {
		return nil, nil
	}
	if typ > 4 {
		return nil, fmt.Errorf("unclassified transaction type %#x", typ)
	}
	r, rok := parseFirstQuantity(tx.R)
	s, sok := parseFirstQuantity(tx.S)
	if !rok || !sok || r.Sign() == 0 || s.Sign() == 0 {
		return nil, errors.New("missing transaction signature")
	}
	if e.Status == "success" && e.Amount > 0 && e.From != e.To {
		e.EventID = "native"
	}
	return e, nil
}

func firstIncoming(rpc *evmRPC, n evmNetwork, addr, feed string, row ledgerHistoryRow, block, index, ts int64) (*FirstActivityEvent, error) {
	if feed == "erc20" {
		b, err := rpc.block(uint64(block), false)
		if err != nil {
			return nil, err
		}
		stamp, se := strconv.ParseInt(b.Timestamp, 0, 64)
		if se != nil || ts != stamp || !strings.EqualFold(b.Hash, row.BlockHash) {
			return nil, errors.New("token row and block disagree")
		}
		move, found, err := row.transfer(addr, n, "tokentx", block, rpc, map[string]bool{})
		if err != nil || !found {
			return nil, err
		}
		// An account index can return several token movements in arbitrary order
		// within a transaction. Inspect earlier receipt logs before choosing one.
		rc, err := rpc.receipt(row.Hash, b.Hash)
		if err != nil {
			return nil, err
		}
		for _, log := range rc.Logs {
			if log.Removed || len(log.Topics) != 3 || log.Topics[0] != evmTransferTopic || len(log.Data) != 66 || len(log.Topics[1]) != 66 || !strings.EqualFold(log.Topics[2], "0x"+strings.Repeat("0", 24)+addr[2:]) {
				continue
			}
			lid, err := strconv.ParseInt(log.LogIndex, 0, 64)
			from := CanonicalAddress("0x" + log.Topics[1][26:])
			val, positive := portalQuantity(log.Data)
			if err != nil || lid < 0 {
				return nil, errors.New("invalid ERC-20 receipt log position")
			}
			if lid >= move.logIndex || !positive || val.Sign() == 0 || from == addr || !reEVM.MatchString(from) || !strings.EqualFold(log.Topics[1], "0x"+strings.Repeat("0", 24)+from[2:]) {
				continue
			}
			earlier, err := rpc.tokenTransfer(addr, n, uint64(block), uint64(lid), from, addr, log, &Coverage{})
			if err != nil {
				return nil, err
			}
			move.t, move.logIndex = earlier, lid
		}
		return &FirstActivityEvent{Transfer: move.t, Block: block, TxIndex: index, Kind: feed, Status: "success"}, nil
	}
	e, _, err := readFirstTransaction(rpc, n, row, block, index, ts)
	if err != nil {
		return nil, err
	}
	if e.Status == "failed" {
		return nil, nil
	}
	if e.Status != "success" {
		return nil, errors.New("could not confirm successful value movement")
	}
	if feed == "native" {
		if e.ContractCreation {
			e.To = e.CreatedContract
		}
		if e.From != CanonicalAddress(row.From) || e.To != addr || e.AmountExact != decimalUnits(row.Value, 18) {
			return nil, errors.New("incoming transaction endpoints or value disagree")
		}
		e.EventID, e.Kind = "native", "native"
		return e, nil
	}
	return firstInternal(rpc.ctx, n, addr, row, e)
}
