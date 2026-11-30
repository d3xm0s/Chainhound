package chains

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/d3xm0s/chainhound/internal/keys"
)

// HyperSync uses an exclusive upper bound and returns a cursor even for a
// range with no matches. The caller supplies the already finalized SQD range.
func reservePage(ctx context.Context, addr string, network evmNetwork, start, end int64) ([]portalEvent, int64, error) {
	addr = CanonicalAddress(addr)
	if !reEVM.MatchString(addr) || start < 0 || end < start || end == math.MaxInt64 {
		return nil, start - 1, fmt.Errorf("invalid HyperSync query range or address")
	}
	token := keys.EnvioToken()
	if token == "" {
		return nil, start - 1, fmt.Errorf("HyperSync requires an Envio token - set ENVIO_API_TOKEN or add one in the dashboard keys page")
	}
	pad := "0x" + strings.Repeat("0", 24) + addr[2:]
	query := map[string]any{
		"from_block": start, "to_block": end + 1,
		"transactions": []map[string][]string{{"from": {addr}}, {"to": {addr}}},
		"logs": []map[string][][]string{
			{"topics": {{portalTransferTopic}, {pad}}},
			{"topics": {{portalTransferTopic}, {}, {pad}}},
		},
		"field_selection": map[string][]string{
			"block":       {"number", "timestamp"},
			"transaction": {"block_number", "transaction_index", "hash", "from", "to", "value", "status"},
			"log":         {"block_number", "transaction_index", "log_index", "transaction_hash", "address", "data", "topic0", "topic1", "topic2", "topic3"},
		},
	}
	payload, err := json.Marshal(query)
	if err != nil {
		return nil, start - 1, err
	}
	endpoint := fmt.Sprintf("https://%d.hypersync.xyz/query", network.ChainID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, start - 1, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Chainhound/1.0")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, start - 1, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, start - 1, fmt.Errorf("HyperSync returned HTTP %d", resp.StatusCode)
	}
	// Only commit progress after receiving and decoding the whole bounded page.
	var page hyperSyncPage
	const maxPageSize = 32 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxPageSize+1))
	if err != nil {
		return nil, start - 1, err
	}
	if len(raw) > maxPageSize {
		return nil, start - 1, fmt.Errorf("HyperSync page too large")
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, start - 1, err
	}
	if page.Data == nil || page.Next == nil || *page.Next <= start || *page.Next > end+1 ||
		page.Height == nil || *page.Height < *page.Next-1 {
		return nil, start - 1, fmt.Errorf("HyperSync did not confirm progress from block %d", start)
	}
	events, err := page.events(addr, network, start, *page.Next)
	if err != nil {
		return nil, start - 1, err
	}
	return events, *page.Next - 1, nil
}

type hyperSyncPage struct {
	Next   *int64 `json:"next_block"`
	Height *int64 `json:"archive_height"`
	Data   []struct {
		Blocks []struct {
			Number    *int64
			Timestamp string
		}
		Transactions []struct {
			Block                 *int64 `json:"block_number"`
			Index                 *int   `json:"transaction_index"`
			Hash, From, To, Value string
			Status                *int
		}
		Logs []struct {
			Block                                         *int64 `json:"block_number"`
			Index                                         *int   `json:"transaction_index"`
			LogIndex                                      *int   `json:"log_index"`
			Hash                                          string `json:"transaction_hash"`
			Address, Data, Topic0, Topic1, Topic2, Topic3 string
		}
	}
}

func (page *hyperSyncPage) events(addr string, network evmNetwork, start, next int64) ([]portalEvent, error) {
	blocks := make(map[int64]*portalBlock)
	for _, chunk := range page.Data {
		for _, header := range chunk.Blocks {
			timestamp, err := strconv.ParseInt(header.Timestamp, 0, 64)
			if header.Number == nil || *header.Number < start || *header.Number >= next || err != nil || timestamp <= 0 {
				return nil, fmt.Errorf("invalid block header in HyperSync page")
			}
			block := &portalBlock{}
			block.Header.Number, block.Header.Timestamp = *header.Number, timestamp
			if old := blocks[*header.Number]; old != nil && old.Header.Timestamp != timestamp {
				return nil, fmt.Errorf("conflicting HyperSync block headers")
			}
			blocks[*header.Number] = block
		}
	}
	for _, chunk := range page.Data {
		for _, tx := range chunk.Transactions {
			if tx.Block == nil || blocks[*tx.Block] == nil || tx.Index == nil || *tx.Index < 0 ||
				tx.Status == nil || (*tx.Status != 0 && *tx.Status != 1) || tx.Hash == "" || tx.Value == "" ||
				!reEVM.MatchString(tx.From) || (tx.To != "" && !reEVM.MatchString(tx.To)) {
				return nil, fmt.Errorf("incomplete HyperSync transaction")
			}
			block := blocks[*tx.Block]
			block.Transactions = append(block.Transactions, portalTransaction{Hash: tx.Hash, From: tx.From, To: tx.To, Value: tx.Value, Status: tx.Status, TransactionIndex: *tx.Index})
		}
		for _, log := range chunk.Logs {
			if log.Block == nil || blocks[*log.Block] == nil || log.Index == nil || *log.Index < 0 ||
				log.LogIndex == nil || *log.LogIndex < 0 || log.Hash == "" || !reEVM.MatchString(log.Address) || log.Data == "" ||
				log.Topic0 == "" || log.Topic1 == "" || log.Topic2 == "" {
				return nil, fmt.Errorf("incomplete HyperSync transfer log")
			}
			topics := []string{log.Topic0, log.Topic1, log.Topic2}
			if log.Topic3 != "" {
				topics = append(topics, log.Topic3)
			}
			block := blocks[*log.Block]
			block.Logs = append(block.Logs, portalLog{TransactionHash: log.Hash, Address: log.Address, Data: log.Data, Topics: topics, LogIndex: *log.LogIndex, TransactionIndex: *log.Index})
		}
	}
	var out []portalEvent
	for _, block := range blocks {
		out = append(out, block.events(addr, network)...)
	}
	return out, nil
}
