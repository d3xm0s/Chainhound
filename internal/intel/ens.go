package intel

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
)

type ensRecord struct {
	Address string
}

func readENSRecord(ctx context.Context, query string) (ensRecord, string, error) {
	var fields struct {
		Address json.RawMessage `json:"address"`
		Name    json.RawMessage `json:"name"`
	}
	var record ensRecord
	err := client.GetJSON(ctx, ensRecordBase+url.PathEscape(query), &fields, netx.WithTimeout(6*time.Second), netx.WithRetries(0))
	if err != nil {
		return record, "", err
	}
	if err := json.Unmarshal(fields.Address, &record.Address); err != nil {
		return record, "", errors.New("missing or invalid ENS address field")
	}
	var name string
	if err := json.Unmarshal(fields.Name, &name); err != nil {
		return record, "", errors.New("missing or invalid ENS name field")
	}
	return record, name, nil
}

// ResolveEthereumAddress validates a forward result against the requested name.
// Forward aliases do not have to be the account's primary (reverse) name.
func ResolveEthereumAddress(ctx context.Context, name string) (string, error) {
	record, resolvedName, err := readENSRecord(ctx, name)
	if err != nil {
		return "", err
	}
	if resolvedName == "" && record.Address == "" {
		return "", nil
	}
	if !strings.EqualFold(name, resolvedName) {
		return "", errors.New("ENS response does not identify the requested name")
	}
	if record.Address == "" {
		return "", nil
	}
	if !reEVM.MatchString(record.Address) {
		return "", errors.New("ENS returned an invalid Ethereum address")
	}
	if strings.EqualFold(record.Address, "0x0000000000000000000000000000000000000000") {
		return "", nil
	}
	return record.Address, nil
}

// ResolveEthereumName returns the primary Ethereum ENS name only when both
// records agree. A missing or mismatched name is a completed negative lookup.
func ResolveEthereumName(ctx context.Context, address string) (string, error) {
	if !reEVM.MatchString(address) {
		return "", errors.New("invalid Ethereum address")
	}
	reverse, name, err := readENSRecord(ctx, strings.ToLower(address))
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(reverse.Address, address) {
		return "", errors.New("unexpected reverse address")
	}
	if name == "" {
		return "", nil
	}
	return confirmForwardENS(ctx, name, address)
}

func confirmForwardENS(ctx context.Context, name, address string) (string, error) {
	if !strings.Contains(name, ".") || strings.ContainsAny(name, "/?#%:\\") || clean(name, 255) != name {
		return "", errors.New("invalid ENS record")
	}
	forward, resolvedName, err := readENSRecord(ctx, name)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(resolvedName, name) || !strings.EqualFold(forward.Address, address) {
		return "", nil
	}
	return name, nil
}
