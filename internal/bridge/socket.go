package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

const socketAPI = "https://microservices.socket.tech/loki/tx"

// socketSolana - SocketScan chain id of Solana, seen in live records
const socketSolana = 89999

// socket - SocketScan index: Bungee routes plus the bridges it tracks on its own
// a hash matches on either side of the transfer
type socket struct{ base }

func newSocket() *socket {
	return &socket{base{
		key: "socket", name: "SocketScan", url: "https://www.socketscan.io",
		note: "covers Bungee routes and the bridges SocketScan tracks, not every bridge",
		tx:   []hashKind{hashEVM, hashSolana},
	}}
}

type socketRecord struct {
	SrcTxHash     string     `json:"srcTransactionHash"`
	DestTxHash    string     `json:"destTransactionHash"`
	BridgeName    string     `json:"bridgeName"`
	FromChainID   flexInt    `json:"fromChainId"`
	ToChainID     flexInt    `json:"toChainId"`
	Sender        string     `json:"sender"`
	Recipient     string     `json:"recipient"`
	SrcAmount     flexString `json:"srcAmount"`
	SrcDecimals   *int       `json:"srcTokenDecimals"`
	SrcSymbol     string     `json:"srcTokenSymbol"`
	SrcToken      string     `json:"srcTokenAddress"`
	SrcBlock      flexInt    `json:"srcBlockNumber"`
	SrcTimestamp  flexInt    `json:"srcBlockTimeStamp"`
	DestAmount    flexString `json:"destAmount"`
	DestDecimals  *int       `json:"destTokenDecimals"`
	DestSymbol    string     `json:"destTokenSymbol"`
	DestToken     string     `json:"destTokenAddress"`
	DestTimestamp flexInt    `json:"destBlockTimeStamp"`
	DestTxStatus  string     `json:"destTxStatus"`
	IsRefunded    bool       `json:"isRefunded"`
}

type socketResponse struct {
	Success bool           `json:"success"`
	Result  []socketRecord `json:"result"`
}

func (s *socket) byTx(ctx context.Context, hash string, _ hashKind) ([]Transfer, error) {
	body, err := fetch(ctx, socketAPI+"?txHash="+url.QueryEscape(hash))
	if err != nil {
		if absent(err, http.StatusBadRequest) {
			return nil, nil
		}
		return nil, err
	}
	return parseSocket(body, hash)
}

// parseSocket - decode index records and keep the ones that really belong to the hash
// the index also answers with placeholder rows for hashes it never observed on-chain
func parseSocket(body []byte, hash string) ([]Transfer, error) {
	var r socketResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	out := make([]Transfer, 0, len(r.Result))
	for i := range r.Result {
		rec := &r.Result[i]
		if !sameHash(rec.SrcTxHash, hash) && !sameHash(rec.DestTxHash, hash) {
			continue
		}
		if rec.BridgeName == "" || (rec.SrcBlock <= 0 && rec.SrcTimestamp <= 0) {
			continue
		}
		out = append(out, socketTransfer(rec))
	}
	return out, nil
}

func socketTransfer(r *socketRecord) Transfer {
	var t Transfer
	t.Source.setChain(socketChain(int64(r.FromChainID)))
	t.Source.TxHash = r.SrcTxHash
	t.Source.Address = r.Sender
	t.Source.Token = r.SrcSymbol
	t.Source.TokenAddr = r.SrcToken
	t.Source.AmountRaw = string(r.SrcAmount)
	if r.SrcDecimals != nil {
		t.Source.Amount = scale(t.Source.AmountRaw, *r.SrcDecimals)
	}
	t.Source.Timestamp = unixSeconds(int64(r.SrcTimestamp))

	t.Dest.setChain(socketChain(int64(r.ToChainID)))
	t.Dest.TxHash = r.DestTxHash
	t.Dest.Address = r.Recipient
	t.Dest.Token = r.DestSymbol
	t.Dest.TokenAddr = r.DestToken
	t.Dest.AmountRaw = string(r.DestAmount)
	if r.DestDecimals != nil {
		t.Dest.Amount = scale(t.Dest.AmountRaw, *r.DestDecimals)
	}
	t.Dest.Timestamp = unixSeconds(int64(r.DestTimestamp))

	switch {
	case r.IsRefunded:
		t.Status = StatusRefunded
	case strings.EqualFold(r.DestTxStatus, "COMPLETED"):
		t.Status = StatusCompleted
	default:
		t.Status = StatusPending
	}
	t.Protocol = r.BridgeName
	if r.SrcTxHash != "" {
		t.ExplorerURL = "https://www.socketscan.io/tx/" + url.PathEscape(r.SrcTxHash)
	}
	return t
}

func socketChain(id int64) chainRef {
	if id == socketSolana {
		return chainByName("solana")
	}
	return chainByEVM(id, "")
}
