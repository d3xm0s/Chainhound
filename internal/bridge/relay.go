package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

const relayAPI = "https://api.relay.link/intents/status/v3"

// relay chain ids outside EIP-155, seen in live records
const (
	relaySolana      = 792703809
	relayHyperliquid = 1337
)

// relay - intent bridge whose request index needs an API key
// the open status endpoint resolves a request id only, which shares the format of an EVM hash
type relay struct{ base }

func newRelay() *relay {
	return &relay{base{
		key: "relay", name: "Relay", url: "https://relay.link",
		note: "keyless lookup resolves Relay request ids only, transaction hashes are not searchable",
		tx:   []hashKind{hashEVM},
		byID: true,
	}}
}

type relayStatus struct {
	Status        string   `json:"status"`
	InTxHashes    []string `json:"inTxHashes"`
	TxHashes      []string `json:"txHashes"`
	UpdatedAt     flexInt  `json:"updatedAt"` // unix milliseconds
	OriginChainID flexInt  `json:"originChainId"`
	DestChainID   flexInt  `json:"destinationChainId"`
}

func (r *relay) byTx(ctx context.Context, hash string, _ hashKind) ([]Transfer, error) {
	body, err := fetch(ctx, relayAPI+"?requestId="+url.QueryEscape(hash))
	if err != nil {
		if absent(err, http.StatusBadRequest) {
			return nil, nil
		}
		return nil, err
	}
	return parseRelay(body, hash)
}

// parseRelay - decode the status of one request
func parseRelay(body []byte, requestID string) ([]Transfer, error) {
	var s relayStatus
	if err := json.Unmarshal(body, &s); err != nil {
		return nil, err
	}
	status := strings.ToLower(s.Status)
	if status == "" || status == "unknown" || (len(s.InTxHashes) == 0 && len(s.TxHashes) == 0) {
		return nil, nil
	}
	var t Transfer
	t.Source.setChain(relayChain(int64(s.OriginChainID)))
	t.Dest.setChain(relayChain(int64(s.DestChainID)))
	if len(s.InTxHashes) > 0 {
		t.Source.TxHash = s.InTxHashes[0]
	}
	if len(s.TxHashes) > 0 {
		t.Dest.TxHash = s.TxHashes[0]
		t.Dest.Timestamp = unixSeconds(int64(s.UpdatedAt))
	}
	switch status {
	case "success":
		t.Status = StatusCompleted
	case "refund", "refunded":
		t.Status = StatusRefunded
	case "failure", "failed":
		t.Status = StatusFailed
	case "pending", "waiting", "delayed", "submitted":
		t.Status = StatusPending
	}
	t.Note = "resolved by request id, the keyless endpoint does not expose parties and amounts"
	if has0x(requestID) && isHex(requestID[2:]) {
		t.ExplorerURL = "https://relay.link/transaction/" + requestID
	}
	return []Transfer{t}, nil
}

func relayChain(id int64) chainRef {
	switch id {
	case relaySolana:
		return chainByName("solana")
	case relayHyperliquid:
		return chainRef{Key: "hyperliquid-core", Name: "Hyperliquid"}
	}
	return chainByEVM(id, "")
}
