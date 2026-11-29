package chains

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type savedHistoryChunk struct {
	High   int64  `json:"high"`
	Low    int64  `json:"low"`
	Count  int    `json:"count"`
	SHA256 string `json:"sha256"`
}

type savedHistoryFeed struct {
	Total int                 `json:"total"`
	Pages []savedHistoryChunk `json:"pages"`
}

type savedHistoryManifest struct {
	Version   int                         `json:"version"`
	Complete  bool                        `json:"complete"`
	Network   string                      `json:"network"`
	Address   string                      `json:"address"`
	Head      uint64                      `json:"head"`
	BlockHash string                      `json:"block_hash"`
	Feeds     map[string]savedHistoryFeed `json:"feeds"`
}

type savedHistoryRow struct {
	Block int64 `json:"block_number"`
	Transfer
}

type savedHistory struct {
	path, network, address, feed string
	index                        savedHistoryFeed
}

const savedHistoryProvider = "Verified local archive"

// The loader opens only regular files in the selected profile. Limits apply
// to both the on-disk file and the uncompressed JSON.
func readSavedFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("invalid verified history file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("verified history file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		return nil, fmt.Errorf("verified history file exceeds size limit")
	}
	return data, err
}

func (f savedHistoryFeed) valid(head uint64) bool {
	if f.Pages == nil || len(f.Pages) > 100000 || f.Total < 0 || f.Total > 1000000000 {
		return false
	}
	var count int64
	var last int64
	for i, p := range f.Pages {
		if p.High < p.Low || p.Low < 0 || uint64(p.High) > head || (i > 0 && p.High >= last) ||
			p.Count < 1 || p.Count > 50000 || len(p.SHA256) != 64 {
			return false
		}
		if _, err := hex.DecodeString(p.SHA256); err != nil {
			return false
		}
		count += int64(p.Count)
		last = p.Low
	}
	return count == int64(f.Total)
}

func savedHistoryDirectory(dir string, parts ...string) (string, error) {
	path := dir
	for _, part := range parts {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil || !info.IsDir() {
			return "", fmt.Errorf("invalid verified history directory")
		}
	}
	return path, nil
}

// LatestSavedHistory reports one pinned snapshot per network for this address.
func LatestSavedHistory(dir, address, network string) (map[string]uint64, error) {
	found := make(map[string]uint64)
	if !reEVM.MatchString(address) {
		return nil, fmt.Errorf("invalid archive address")
	}
	if dir == "" {
		return found, nil
	}
	address = strings.ToLower(address)
	for _, n := range NewEVM().Networks {
		if network != "" && network != n.Name {
			continue
		}
		path, err := savedHistoryDirectory(dir, "verified-history", n.Name, address)
		if err != nil {
			return nil, err
		}
		if path == "" {
			continue
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return nil, err
		}
		var heads []uint64
		for _, entry := range entries {
			head, err := strconv.ParseUint(entry.Name(), 10, 63)
			if entry.IsDir() && err == nil && head > 0 && strconv.FormatUint(head, 10) == entry.Name() {
				heads = append(heads, head)
			}
		}
		slices.Sort(heads)
		for i := len(heads) - 1; i >= 0; i-- {
			history, err := openSavedHistory(dir, n.Name, address, "erc20", heads[i])
			if err != nil {
				return nil, err
			}
			if history != nil {
				found[n.Name] = heads[i]
				break
			}
		}
	}
	return found, nil
}

func openSavedHistory(dir, network, address, feed string, head uint64) (*savedHistory, error) {
	if dir == "" || head == 0 {
		return nil, nil
	}
	if head > math.MaxInt64 || !reEVM.MatchString(address) || (feed != "native" && feed != "erc20") {
		return nil, fmt.Errorf("invalid verified history request")
	}
	known := false
	for _, n := range NewEVM().Networks {
		if n.Name == network {
			known = true
			break
		}
	}
	if !known {
		return nil, fmt.Errorf("unsupported verified history network")
	}
	address = strings.ToLower(address)
	path, err := savedHistoryDirectory(dir, "verified-history", network, address, strconv.FormatUint(head, 10))
	if err != nil || path == "" {
		return nil, err
	}
	data, err := readSavedFile(filepath.Join(path, "manifest.json"), 8<<20)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read verified history manifest")
	}
	var m savedHistoryManifest
	if json.Unmarshal(data, &m) != nil || m.Version != 1 || !m.Complete || m.Address != address || m.Network != network ||
		m.Head != head || !validIndexedHash(m.BlockHash) || len(m.Feeds) != 2 || !m.Feeds["native"].valid(head) || !m.Feeds["erc20"].valid(head) {
		return nil, fmt.Errorf("invalid verified history manifest")
	}
	return &savedHistory{path, network, address, feed, m.Feeds[feed]}, nil
}

func (s *savedHistory) validTransfer(t Transfer) bool {
	if t.Chain != s.network || !validIndexedHash(t.TxID) || !reEVM.MatchString(t.From) || !reEVM.MatchString(t.To) ||
		(!strings.EqualFold(s.address, t.From) && !strings.EqualFold(s.address, t.To)) || t.Timestamp <= 0 || len(t.AmountExact) > 400 || t.Amount <= 0 {
		return false
	}
	amount, err := strconv.ParseFloat(t.AmountExact, 64)
	if err != nil || math.IsInf(amount, 0) || amount != t.Amount {
		return false
	}
	if s.feed == "native" {
		return t.AssetID == "native" && t.EventID == "native"
	}
	if !reEVM.MatchString(t.AssetID) || !strings.HasPrefix(t.EventID, "log:") {
		return false
	}
	i, err := strconv.ParseUint(t.EventID[4:], 10, 32)
	return err == nil && t.EventID[4:] == strconv.FormatUint(i, 10)
}

func (s *savedHistory) readChunk(i int) ([]savedHistoryRow, error) {
	p := s.index.Pages[i]
	filename := fmt.Sprintf("%s-%06d.json.gz", s.feed, i)
	compressed, err := readSavedFile(filepath.Join(s.path, filename), 16<<20)
	if err != nil || !strings.EqualFold(fmt.Sprintf("%x", sha256.Sum256(compressed)), p.SHA256) {
		return nil, fmt.Errorf("verified history page %d is missing or has a different checksum", i+1)
	}
	gz, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, fmt.Errorf("invalid compressed history page")
	}
	defer gz.Close()
	const maxDecoded = 64 << 20
	raw, err := io.ReadAll(io.LimitReader(gz, maxDecoded+1))
	if err != nil || len(raw) > maxDecoded {
		return nil, fmt.Errorf("invalid compressed history page")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := decoder.Token(); err != nil || tok != json.Delim('[') {
		return nil, fmt.Errorf("invalid verified history rows")
	}
	rows := make([]savedHistoryRow, 0, p.Count)
	seen := make(map[string]bool, p.Count)
	last := p.High
	for decoder.More() {
		var row savedHistoryRow
		if len(rows) >= p.Count || decoder.Decode(&row) != nil || row.Block < p.Low || row.Block > last || !s.validTransfer(row.Transfer) {
			return nil, fmt.Errorf("invalid transfer in verified history page %d", i+1)
		}
		row.From = strings.ToLower(row.From)
		row.To = strings.ToLower(row.To)
		row.AssetID = strings.ToLower(row.AssetID)
		row.TxID = strings.ToLower(row.TxID)
		key := row.TxID + "|" + row.EventID
		if seen[key] {
			return nil, fmt.Errorf("duplicate event in verified history page %d", i+1)
		}
		seen[key] = true
		rows = append(rows, row)
		last = row.Block
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim(']') || len(rows) != p.Count || decoder.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("invalid verified history page length")
	}
	return rows, nil
}

// ReadSavedHistoryPage serves only a fixed snapshot and full-block positions.
// Legacy intra-block continuations remain owned by their original reader.
func ReadSavedHistoryPage(dir, network, address, feed string, head uint64, cursor string) (EVMHistoryPage, bool, error) {
	out := EVMHistoryPage{Head: head, Provider: savedHistoryProvider}
	if dir == "" || head == 0 {
		return out, false, nil
	}
	scope := historyScope(network, strings.ToLower(address), feed, head)
	action := "txlist"
	if feed == "erc20" {
		action = "tokentx"
	}
	pos, err := historyPosition(cursor, scope, int64(head), historyPageSize(action))
	if err != nil {
		return out, true, err
	}
	if pos.blockHash != "" || pos.page != 0 || pos.skip != 0 {
		return out, false, nil
	}
	s, err := openSavedHistory(dir, network, address, feed, head)
	if err != nil || s == nil {
		return out, false, err
	}
	for i, p := range s.index.Pages {
		if p.Low > pos.high {
			continue
		}
		rows, err := s.readChunk(i)
		if err != nil {
			return out, true, err
		}
		for _, row := range rows {
			if row.Block <= pos.high {
				out.Transfers = append(out.Transfers, row.Transfer)
			}
		}
		out.RowsRead = len(out.Transfers)
		out.OldestBlock = uint64(p.Low)
		if i+1 < len(s.index.Pages) {
			out.Next = (ledgerHistoryPosition{high: p.Low - 1}).encode(scope)
			return out, true, nil
		}
		break
	}
	out.Done = true
	return out, true, nil
}

// ReadSavedHistoryWindow reads an offset in newest-first order. A zero limit
// fetches only the manifest total, including for a genuinely empty feed.
func ReadSavedHistoryWindow(dir, network, address, feed string, head uint64, offset, limit int) ([]Transfer, int, bool, error) {
	if offset < 0 || limit < 0 || limit > 100 {
		return nil, 0, false, fmt.Errorf("invalid verified history window")
	}
	s, err := openSavedHistory(dir, network, address, feed, head)
	if err != nil || s == nil {
		return nil, 0, false, err
	}
	out := make([]Transfer, 0, limit)
	if limit == 0 || offset >= s.index.Total {
		return out, s.index.Total, true, nil
	}
	for i, p := range s.index.Pages {
		if offset >= p.Count {
			offset -= p.Count
			continue
		}
		rows, err := s.readChunk(i)
		if err != nil {
			return nil, s.index.Total, true, err
		}
		for _, r := range rows[offset:min(len(rows), offset+limit-len(out))] {
			out = append(out, r.Transfer)
		}
		if len(out) == limit {
			break
		}
		offset = 0
	}
	return out, s.index.Total, true, nil
}
