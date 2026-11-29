package demix

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/evmx"
	"github.com/d3xm0s/chainhound/internal/routescan"
)

var rpc = evmx.NewClient(nil)

func getPageContext(ctx context.Context, rawURL string, dest any) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	if strings.HasPrefix(rawURL, routescan.EthereumAPI+"?") {
		page, err := strconv.Atoi(q.Get("page"))
		if err != nil {
			return "", err
		}
		end, _ := strconv.ParseInt(q.Get("endblock"), 10, 64)
		next, indexErr := getRoutescanPage(ctx, q.Get("address"), q.Get("action"), q.Get("filter"), end, page, q.Get("previous"), dest)
		if indexErr == nil || ctx.Err() != nil {
			return next, indexErr
		}
		if end <= 0 || page != 1 || q.Get("action") != "txlist" {
			return "", indexErr
		}
		// Starting at the block above the inclusive boundary also covers the first
		// transaction in that block. Same-block rows are de-duplicated by the reader.
		params := url.Values{"filter": {q.Get("filter")}, "block_number": {strconv.FormatInt(end+1, 10)}, "index": {"0"}}
		reserve := host + "/api/v2/addresses/" + q.Get("address") + "/transactions?" + params.Encode()
		next, err = getBlockscoutPage(ctx, reserve, dest)
		if err != nil {
			return "", errors.Join(indexErr, err)
		}
		return next, nil
	}
	next, primaryErr := getBlockscoutPage(ctx, rawURL, dest)
	if primaryErr == nil || ctx.Err() != nil {
		return next, primaryErr
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if u.Host != "eth.blockscout.com" || len(parts) != 5 {
		return "", primaryErr
	}
	if parts[2] == "transactions" && parts[4] == "logs" {
		logs, ok := dest.(*bsLogPage)
		if !ok {
			return "", primaryErr
		}
		err = receiptLogs(ctx, parts[3], logs)
		if err != nil {
			return "", errors.Join(primaryErr, err)
		}
		return "", nil
	}
	if parts[2] != "addresses" || q.Get("filter") == "" {
		return "", primaryErr
	}
	action := "txlist"
	switch parts[4] {
	case "internal-transactions":
		action = "txlistinternal"
	case "transactions":
	default:
		return "", primaryErr
	}
	// An inclusive block cursor replays the boundary block when switching indexes.
	// Matching events are de-duplicated before adding them to the report.
	var end int64
	if len(q) > 1 {
		end, err = strconv.ParseInt(q.Get("block_number"), 10, 64)
		if err != nil || end <= 0 {
			return "", primaryErr
		}
	}
	next, err = getRoutescanPage(ctx, parts[3], action, q.Get("filter"), end, 1, "", dest)
	if err != nil {
		return "", errors.Join(primaryErr, err)
	}
	return next, nil
}

func accountCursor(address, action, direction string, end int64, page int) string {
	q := url.Values{"filter": {direction}, "address": {address}, "action": {action}, "page": {strconv.Itoa(page)}}
	if end > 0 {
		q.Set("endblock", strconv.FormatInt(end, 10))
	}
	return routescan.EthereumAPI + "?" + q.Encode()
}

func getRoutescanPage(ctx context.Context, address, action, direction string, end int64, page int, previous string, dest any) (string, error) {
	const size = 500
	rows, err := routescan.AccountPageRange(ctx, client, routescan.EthereumAPI, address, action, page, size, end)
	if err != nil && ctx.Err() == nil {
		rows, err = routescan.AccountPageRange(ctx, client, routescan.EthereumAPI, address, action, page, size, end)
	}
	if err != nil {
		return "", err
	}
	switch out := dest.(type) {
	case *bsTxPage:
		*out = bsTxPage{}
	case *bsInternalPage:
		*out = bsInternalPage{}
	}
	var oldest int64
	for i, row := range rows {
		height, err := strconv.ParseInt(row.BlockNumber, 10, 64)
		if err != nil || height <= 0 || (end > 0 && height > end) || (i > 0 && height > oldest) {
			return "", fmt.Errorf("invalid or unordered block in %s history", action)
		}
		oldest = height
		if !strings.EqualFold(row.From, address) && !strings.EqualFold(row.To, address) && !strings.EqualFold(row.ContractAddress, address) {
			return "", fmt.Errorf("account index returned an unrelated address")
		}
		var stamp string
		if unix, err := strconv.ParseInt(row.Timestamp, 10, 64); err == nil && unix > 0 {
			stamp = time.Unix(unix, 0).UTC().Format(time.RFC3339)
		}
		switch out := dest.(type) {
		case *bsTxPage:
			if row.IsError == "0" && row.ReceiptStatus == "1" {
				out.Items = append(out.Items, bsTx{Hash: row.Hash, From: bsAddr{row.From}, To: bsAddr{row.To}, Value: row.Value, Ts: stamp, Status: "ok", RawInput: row.Input})
			}
		case *bsInternalPage:
			if row.IsError == "0" {
				out.Items = append(out.Items, bsInternalTx{Block: height, TxID: row.Hash, From: bsAddr{row.From}, To: bsAddr{row.To}, Value: row.Value, Ts: stamp, Success: true})
			}
		}
	}
	if len(rows) < size {
		return "", nil
	}
	if oldest == end {
		// Some indexes silently ignore a dense block's page number. Avoid an
		// infinite sequence with different page URLs containing the same records.
		packed, _ := json.Marshal(rows)
		fingerprint := fmt.Sprintf("%x", sha256.Sum256(packed))
		if fingerprint == previous {
			return "", fmt.Errorf("account index repeated block %d page %d", end, page)
		}
		return accountCursor(address, action, direction, end, page+1) + "&previous=" + fingerprint, nil
	}
	return accountCursor(address, action, direction, oldest, 1), nil
}

func receiptLogs(ctx context.Context, hash string, out *bsLogPage) error {
	if !evmx.IsHash(hash) {
		return fmt.Errorf("invalid Ethereum transaction hash")
	}
	ch, _ := chainreg.ByKey("ethereum")
	r, err := rpc.Batch(ctx, ch, []evmx.Call{{Method: "eth_getTransactionReceipt", Params: []any{hash}}})
	if err != nil {
		return err
	}
	if len(r) != 1 || r[0].Err != nil || r[0].Null() {
		return fmt.Errorf("Ethereum receipt unavailable")
	}
	var receipt struct {
		Hash   string `json:"transactionHash"`
		Status string
		Logs   []struct {
			Address string
			Topics  []string
			Data    string
		}
	}
	if err := json.Unmarshal(r[0].Result, &receipt); err != nil {
		return err
	}
	if !strings.EqualFold(receipt.Hash, hash) || receipt.Status != "0x1" || receipt.Logs == nil {
		return fmt.Errorf("missing or unconfirmed Ethereum receipt")
	}
	*out = bsLogPage{}
	for _, lg := range receipt.Logs {
		out.Items = append(out.Items, receiptLog{bsAddr{lg.Address}, lg.Topics, lg.Data})
	}
	return nil
}
