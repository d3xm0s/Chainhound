package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/d3xm0s/chainhound/internal/netx"
	"github.com/d3xm0s/chainhound/internal/safe"
)

const (
	deBridgeStats  = "https://stats-api.dln.trade/api"
	deBridgeChains = "https://dln.debridge.finance/v1.0/supported-chains-info"

	deBridgeTxOrders     = 3  // orders resolved for one transaction
	deBridgeWalletDetail = 20 // wallet orders enriched with both parties
	deBridgeParallel     = 5  // concurrent detail requests
)

// deBridge - DLN intent bridge, the indexer searches by either transaction hash and by wallet
type deBridge struct{ base }

func newDeBridge() *deBridge {
	return &deBridge{base{
		key: "debridge", name: "deBridge", url: "https://app.debridge.finance",
		tx:     []hashKind{hashEVM, hashHex64, hashSolana},
		wallet: []addrKind{addrEVM, addrSolana, addrTron},
	}}
}

// dbValue - the indexer wraps scalars as {stringValue, bigIntegerValue, ...} in listings
// and sends them bare in order details, both spellings decode to the textual value
type dbValue string

func (v *dbValue) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '{' {
		var w struct {
			StringValue flexString `json:"stringValue"`
		}
		if err := json.Unmarshal(b, &w); err != nil {
			return err
		}
		*v = dbValue(w.StringValue)
		return nil
	}
	var s flexString
	if err := s.UnmarshalJSON(b); err != nil {
		return err
	}
	*v = dbValue(s)
	return nil
}

type dbOffer struct {
	ChainID      dbValue `json:"chainId"`
	TokenAddress dbValue `json:"tokenAddress"`
	Amount       dbValue `json:"amount"`
	FinalAmount  dbValue `json:"finalAmount"`
	Decimals     *int    `json:"decimals"`
	Symbol       string  `json:"symbol"`
}

type dbEvent struct {
	TransactionHash dbValue `json:"transactionHash"`
	BlockTimeStamp  flexInt `json:"blockTimeStamp"`
}

// dbOrder - union of the listing and the detail shape of an order
type dbOrder struct {
	OrderID            dbValue  `json:"orderId"`
	CreationTimestamp  flexInt  `json:"creationTimestamp"`
	MakerSrc           dbValue  `json:"makerSrc"`
	ReceiverDst        dbValue  `json:"receiverDst"`
	Give               dbOffer  `json:"giveOfferWithMetadata"`
	Take               dbOffer  `json:"takeOfferWithMetadata"`
	State              string   `json:"state"`
	CreateEventTxHash  dbValue  `json:"createEventTransactionHash"`
	CreatedSrcEvent    *dbEvent `json:"createdSrcEventMetadata"`
	FulfilledDstEvent  *dbEvent `json:"fulfilledDstEventMetadata"`
	ActualFulfillValue dbValue  `json:"actualFulfillAmount"`
}

type dbList struct {
	Orders []dbOrder `json:"orders"`
}

func (d *deBridge) search(ctx context.Context, filter string, take int) ([]dbOrder, error) {
	payload, err := json.Marshal(map[string]any{"skip": 0, "take": take, "filter": filter})
	if err != nil {
		return nil, err
	}
	body, err := fetchPost(ctx, deBridgeStats+"/Orders/filteredList", payload)
	if err != nil {
		if absent(err) {
			return nil, nil
		}
		return nil, err
	}
	var r dbList
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	return r.Orders, nil
}

// detail - full order with both parties and the fulfillment transaction
func (d *deBridge) detail(ctx context.Context, orderID string) (*dbOrder, error) {
	if !has0x(orderID) || !isHex(orderID[2:]) {
		return nil, nil
	}
	body, err := fetch(ctx, deBridgeStats+"/Orders/"+url.PathEscape(orderID))
	if err != nil {
		if absent(err, 422) {
			return nil, nil
		}
		return nil, err
	}
	var o dbOrder
	if err := json.Unmarshal(body, &o); err != nil {
		return nil, err
	}
	return &o, nil
}

func (d *deBridge) byTx(ctx context.Context, hash string, _ hashKind) ([]Transfer, error) {
	orders, err := d.search(ctx, hash, deBridgeTxOrders)
	if err != nil || len(orders) == 0 {
		return nil, err
	}
	return d.enrich(ctx, orders, len(orders)), nil
}

func (d *deBridge) byWallet(ctx context.Context, addr string, limit int) ([]Transfer, error) {
	orders, err := d.search(ctx, addr, clampLimit(limit, 1, 50))
	if err != nil || len(orders) == 0 {
		return nil, err
	}
	return d.enrich(ctx, orders, deBridgeWalletDetail), nil
}

// enrich - listings lack parties and the destination transaction, details fill them in
// orders past the detail budget are still reported from the listing data alone
func (d *deBridge) enrich(ctx context.Context, orders []dbOrder, budget int) []Transfer {
	chains := d.chains(ctx)
	out := make([]Transfer, len(orders))
	sem := make(chan struct{}, deBridgeParallel)
	var wg sync.WaitGroup
	for i := range orders {
		out[i] = deBridgeTransfer(&orders[i], chains)
		if i >= budget {
			out[i].Note = "parties and destination transaction not loaded for older orders"
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			defer safe.Recover(func(error) {
				out[i].Note = "order details unavailable, parties and destination transaction are missing"
			})
			sem <- struct{}{}
			defer func() { <-sem }()
			full, err := d.detail(ctx, string(orders[i].OrderID))
			if err != nil || full == nil {
				out[i].Note = "order details unavailable, parties and destination transaction are missing"
				return
			}
			out[i] = deBridgeTransfer(full, chains)
		}(i)
	}
	wg.Wait()
	return out
}

func deBridgeTransfer(o *dbOrder, chains map[int64]dbChain) Transfer {
	var t Transfer
	t.Source.setChain(deBridgeChain(parseInt(string(o.Give.ChainID)), chains))
	t.Dest.setChain(deBridgeChain(parseInt(string(o.Take.ChainID)), chains))

	t.Source.TxHash = string(o.CreateEventTxHash)
	t.Source.Timestamp = unixSeconds(int64(o.CreationTimestamp))
	if e := o.CreatedSrcEvent; e != nil {
		t.Source.TxHash = firstNonEmpty(string(e.TransactionHash), t.Source.TxHash)
		if ts := unixSeconds(int64(e.BlockTimeStamp)); ts > 0 {
			t.Source.Timestamp = ts
		}
	}
	t.Source.Address = string(o.MakerSrc)
	fillOffer(&t.Source, &o.Give, string(o.Give.Amount))

	if e := o.FulfilledDstEvent; e != nil {
		t.Dest.TxHash = string(e.TransactionHash)
		t.Dest.Timestamp = unixSeconds(int64(e.BlockTimeStamp))
	}
	t.Dest.Address = string(o.ReceiverDst)
	fillOffer(&t.Dest, &o.Take, firstNonEmpty(string(o.ActualFulfillValue), string(o.Take.FinalAmount), string(o.Take.Amount)))

	switch o.State {
	case "Fulfilled", "SentUnlock", "ClaimedUnlock":
		t.Status = StatusCompleted
	case "Created":
		t.Status = StatusPending
	case "OrderCancelled", "SentOrderCancel", "ClaimedOrderCancel":
		t.Status = StatusRefunded
	}
	if id := string(o.OrderID); has0x(id) && isHex(id[2:]) {
		t.ExplorerURL = "https://app.debridge.finance/order?orderId=" + id
	}
	return t
}

func fillOffer(l *Leg, o *dbOffer, raw string) {
	l.Token = o.Symbol
	l.TokenAddr = string(o.TokenAddress)
	l.AmountRaw = raw
	if o.Decimals != nil {
		l.Amount = scale(raw, *o.Decimals)
	}
}

// dbChain - deBridge chain id mapped to the id the network really uses
type dbChain struct {
	Original int64
	Name     string
}

// deBridge ids outside EIP-155, seen in live orders
const (
	deBridgeSolana = 7565164
	deBridgeTron   = 100000026
)

func deBridgeChain(id int64, chains map[int64]dbChain) chainRef {
	switch id {
	case deBridgeSolana:
		return chainByName("solana")
	case deBridgeTron:
		return chainByName("tron")
	}
	if c, ok := chains[id]; ok {
		return chainByEVM(c.Original, c.Name)
	}
	if id > 0 && id < 100000000 {
		return chainByEVM(id, "")
	}
	// internal ids above this range are not EIP-155 chain ids
	label := strconv.FormatInt(id, 10)
	return chainRef{Key: "debridge:" + label, Name: "deBridge chain " + label}
}

var deBridgeTable memo[map[int64]dbChain]

// chains - supported chain table: internal ids, real chain ids and names
func (d *deBridge) chains(ctx context.Context) map[int64]dbChain {
	return deBridgeTable.get(staticTTL, func() (map[int64]dbChain, bool) {
		body, err := fetch(ctx, deBridgeChains, netx.WithCache(staticTTL))
		if err != nil {
			return nil, false
		}
		m := parseDeBridgeChains(body)
		return m, len(m) > 0
	})
}

// parseDeBridgeChains - decode the supported chain table
func parseDeBridgeChains(body []byte) map[int64]dbChain {
	var r struct {
		Chains []struct {
			ChainID         flexInt `json:"chainId"`
			OriginalChainID flexInt `json:"originalChainId"`
			ChainName       string  `json:"chainName"`
		} `json:"chains"`
	}
	out := map[int64]dbChain{}
	if json.Unmarshal(body, &r) != nil {
		return out
	}
	for _, c := range r.Chains {
		out[int64(c.ChainID)] = dbChain{Original: int64(c.OriginalChainID), Name: cleanLabel(strings.TrimSpace(c.ChainName))}
	}
	return out
}
