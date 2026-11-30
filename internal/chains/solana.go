package chains

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/keys"
	"github.com/d3xm0s/chainhound/internal/netx"
)

// Solana - adapter over a mainnet JSON-RPC endpoint.
type Solana struct {
	endpoint string
}

const solRPCEndpoint = "https://api.mainnet.solana.com"

var solPublicRPC struct {
	sync.Mutex
	nextRequest time.Time
	retryAfter  time.Time
}

type solRPCReq struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  []any  `json:"params"`
}

type solRPCResp struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type solHTTPError struct {
	status int
}

func (e *solHTTPError) Error() string { return fmt.Sprintf("solana RPC HTTP %d", e.status) }

func (s *Solana) rpcEndpoint() string {
	if s.endpoint != "" {
		return s.endpoint
	}
	if configured := keys.SolanaRPC(); configured != "" {
		return configured
	}
	return solRPCEndpoint
}

func (s *Solana) call(method string, params []any, out any) error {
	endpoint := s.rpcEndpoint()
	public := endpoint == solRPCEndpoint
	if public {
		solPublicRPC.Lock()
		defer solPublicRPC.Unlock()
		if time.Now().Before(solPublicRPC.retryAfter) {
			return &solHTTPError{http.StatusTooManyRequests}
		}
		if wait := time.Until(solPublicRPC.nextRequest); wait > 0 {
			time.Sleep(wait)
		}
		// The shared endpoint documents a 40-call ceiling per method per 10 seconds.
		solPublicRPC.nextRequest = time.Now().Add(300 * time.Millisecond)
	}
	payload, err := json.Marshal(solRPCReq{JSONRPC: "2.0", ID: 1, Method: method, Params: params})
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return errors.New("invalid Solana RPC URL")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Chainhound/1.0")
	res, err := httpClient.Do(req)
	if err != nil {
		// The configured RPC URL may include credentials.
		return errors.New("Solana RPC request failed")
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		if public && res.StatusCode == http.StatusTooManyRequests {
			solPublicRPC.retryAfter = time.Now().Add(10 * time.Second)
			if seconds, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && seconds > 0 {
				solPublicRPC.retryAfter = time.Now().Add(time.Duration(seconds) * time.Second)
			} else if date, err := http.ParseTime(res.Header.Get("Retry-After")); err == nil && date.After(time.Now()) {
				solPublicRPC.retryAfter = date
			}
		}
		return &solHTTPError{res.StatusCode}
	}
	var resp solRPCResp
	if err := json.NewDecoder(io.LimitReader(res.Body, maxResponse)).Decode(&resp); err != nil {
		return fmt.Errorf("decode Solana RPC response: %w", err)
	}
	if resp.ID != 1 {
		return errors.New("Solana RPC response ID does not match request")
	}
	if resp.Error != nil {
		return fmt.Errorf("solana: %s", netx.RPCDiagnostic(resp.Error.Code, resp.Error.Message))
	}
	if len(resp.Result) == 0 || string(resp.Result) == "null" {
		return errors.New("Solana RPC returned a null result")
	}
	return json.Unmarshal(resp.Result, out)
}

type solSignature struct {
	Signature string `json:"signature"`
	BlockTime int64  `json:"blockTime"`
	Err       any    `json:"err"`
}

func (s *Solana) Chain() string { return "solana" }

func (s *Solana) signatures(addr string, limit int) ([]solSignature, error) {
	var signatures []solSignature
	err := s.call("getSignaturesForAddress", []any{addr, map[string]any{
		"limit": min(max(limit, 1), 1000), "commitment": "finalized",
	}}, &signatures)
	return signatures, err
}

func (s *Solana) Info(addr string) (*AddressInfo, error) {
	var balance struct {
		Value *uint64 `json:"value"`
	}
	if err := s.call("getBalance", []any{addr, map[string]string{"commitment": "finalized"}}, &balance); err != nil {
		return nil, err
	}
	if balance.Value == nil {
		return nil, errors.New("missing Solana balance")
	}
	signatures, err := s.signatures(addr, 1000)
	return &AddressInfo{
		Address: addr, Chain: s.Chain(), Balance: float64(*balance.Value) / 1e9,
		Asset: "SOL", TxCount: len(signatures), TxCountUnavailable: err != nil || len(signatures) >= 1000,
	}, nil
}

func (s *Solana) Transfers(addr string, limit int) ([]Transfer, error) {
	transfers, coverage := s.readTransfers(addr, limit)
	if coverage.Failed > 0 {
		return transfers, fmt.Errorf("solana transfer reads: %d/%d succeeded: %s",
			coverage.Succeeded, coverage.Attempted, coverage.Failures[0].Error)
	}
	return transfers, nil
}

func (s *Solana) readTransfers(addr string, limit int) ([]Transfer, Coverage) {
	var coverage Coverage
	provider := providerHost(s.rpcEndpoint())
	signatures, err := s.signatures(addr, limit)
	coverage.record(addr, s.Chain(), provider, "getSignaturesForAddress", err)
	if err != nil {
		return nil, coverage
	}

	var transfers []Transfer
	var stopped error
	seen := make(map[string]bool, len(signatures))
	for _, sig := range signatures {
		if sig.Err != nil || seen[sig.Signature] {
			continue
		}
		seen[sig.Signature] = true
		if stopped != nil {
			coverage.record(addr, s.Chain(), provider, "getTransaction", fmt.Errorf("signature %s not fetched: %w", sig.Signature, stopped))
			continue
		}
		tx, err := s.transaction(sig.Signature)
		if err != nil {
			coverage.record(addr, s.Chain(), provider, "getTransaction", fmt.Errorf("signature %s: %w", sig.Signature, err))
			var status *solHTTPError
			if errors.As(err, &status) && (status.status == http.StatusForbidden ||
				status.status == http.StatusUnauthorized || status.status == http.StatusTooManyRequests) {
				stopped = err
			}
			continue
		}
		coverage.record(addr, s.Chain(), provider, "getTransaction", nil)
		if tx.BlockTime == 0 {
			tx.BlockTime = sig.BlockTime
		}
		transfers = append(transfers, solTransfersFromTx(addr, sig.Signature, tx)...)
	}
	return transfers, coverage
}

func (s *Solana) transaction(signature string) (*solTransaction, error) {
	if signature == "" {
		return nil, errors.New("empty transaction signature")
	}
	var tx solTransaction
	if err := s.call("getTransaction", []any{signature, map[string]any{
		"encoding": "jsonParsed", "maxSupportedTransactionVersion": 1, "commitment": "finalized",
	}}, &tx); err != nil {
		return nil, err
	}
	if len(tx.Transaction.Signatures) == 0 || tx.Transaction.Signatures[0] != signature {
		return nil, errors.New("returned transaction signature does not match request")
	}
	if tx.Meta == nil {
		return nil, errors.New("transaction metadata unavailable")
	}
	return &tx, nil
}
