// Package connection searches indexed Ethereum transfer histories at a fixed block.
package connection

import "context"

// Event identifies one value transfer. Unknown transaction or log indices are -1.
type Event struct {
	From        string `json:"from"`
	To          string `json:"to"`
	Asset       string `json:"asset"`
	AssetID     string `json:"asset_id"`
	TokenID     string `json:"token_id,omitempty"`
	Kind        string `json:"kind"`
	AmountExact string `json:"amount_exact"`
	TxID        string `json:"tx_id"`
	EventID     string `json:"event_id"`
	Block       int64  `json:"block"`
	Timestamp   int64  `json:"timestamp"`
	TxIndex     int64  `json:"tx_index"`
	LogIndex    int64  `json:"log_index"`
}

type History struct {
	Events []Event
	Gaps   []string
}

type Reader interface {
	History(ctx context.Context, address string, from, to int64) History
}

type Options struct {
	MaxIntermediaries  int
	ExcludeServices    bool
	FromBlock, ToBlock int64
}

type Result struct {
	Status    string            `json:"status"`
	Complete  bool              `json:"complete"`
	FromBlock int64             `json:"from_block"`
	ToBlock   int64             `json:"to_block"`
	Paths     [][]Event         `json:"paths"`
	Gaps      []string          `json:"gaps"`
	Excluded  map[string]string `json:"excluded"`
	Checked   int               `json:"checked"`
}
