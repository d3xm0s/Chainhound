package casefile

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/chains"
)

// Movement preserves the individual transfer observed in a transaction. When a
// provider supplies no event identifier, Occurrence distinguishes equal rows.
type Movement struct {
	chains.Transfer
	ID         string `json:"id"`
	Occurrence int    `json:"occurrence,omitempty"`
}

var (
	decimalAmount   = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
	movementRequest = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

func (m *Movement) prepare() error {
	chain, ok := chainreg.ByKey(m.Chain)
	if !ok || !reSubjectTx.MatchString(m.TxID) {
		return fmt.Errorf("invalid transfer network or transaction hash")
	}
	m.Chain = chain.Key
	if chain.Family == chainreg.FamilyEVM {
		hash, err := hex.DecodeString(strings.TrimPrefix(strings.ToLower(m.TxID), "0x"))
		if err != nil || len(hash) != 32 || len(m.TxID) != 66 {
			return fmt.Errorf("invalid EVM transaction hash")
		}
		m.TxID = "0x" + hex.EncodeToString(hash)
	}
	m.From, m.To = strings.TrimSpace(m.From), strings.TrimSpace(m.To)
	if m.From == "" && m.To == "" {
		return fmt.Errorf("a transfer needs at least one known endpoint")
	}
	for _, addr := range []string{m.From, m.To} {
		if addr != "" {
			if _, err := subjectAddressNetwork(addr, chain.Key); err != nil {
				return fmt.Errorf("invalid transfer address: %w", err)
			}
		}
	}
	m.From, m.To = chains.UserAddressOnNetwork(m.From, chain.Key), chains.UserAddressOnNetwork(m.To, chain.Key)
	if m.Asset == "" || len(m.Asset) > 256 || len(m.AssetID) > 512 || len(m.EventID) > 512 ||
		strings.IndexFunc(m.Asset+m.AssetID+m.EventID, unicode.IsControl) >= 0 {
		return fmt.Errorf("invalid transfer asset or event identifier")
	}
	if m.Timestamp < 0 || m.Timestamp > 253402300799 || m.Amount < 0 || math.IsNaN(m.Amount) || math.IsInf(m.Amount, 0) {
		return fmt.Errorf("invalid transfer time or amount")
	}
	if m.AmountExact != "" && (len(m.AmountExact) > 512 || !decimalAmount.MatchString(m.AmountExact)) {
		return fmt.Errorf("invalid exact transfer amount")
	}
	key := []string{m.Chain, m.TxID, m.EventID}
	if m.EventID == "" {
		if m.Occurrence < 0 {
			return fmt.Errorf("invalid transfer occurrence")
		}
		if m.Occurrence == 0 {
			m.Occurrence = 1
		}
		asset := m.AssetID
		if asset == "" {
			asset = m.Asset
		}
		amount := m.amountText()
		if strings.Contains(amount, ".") {
			amount = strings.TrimRight(strings.TrimRight(amount, "0"), ".")
		}
		key = append(key, m.From, m.To, asset, amount, strconv.Itoa(m.Occurrence))
	} else {
		m.Occurrence = 0
	}
	sum := sha256.Sum256([]byte(strings.Join(key, "\x00")))
	m.ID = hex.EncodeToString(sum[:16])
	return nil
}

// TON indexers return base64 message hashes while the explorer uses hex.
func (m Movement) explorerURL() string {
	hash := m.TxID
	if m.Chain == "ton" && len(hash) != 64 {
		value := strings.NewReplacer("-", "+", "_", "/").Replace(strings.TrimRight(hash, "="))
		raw, err := base64.RawStdEncoding.DecodeString(value)
		if err != nil || len(raw) != 32 {
			return ""
		}
		hash = hex.EncodeToString(raw)
	}
	return chainreg.TxURL(m.Chain, hash)
}

func (m Movement) amountText() string {
	if m.AmountExact != "" {
		return m.AmountExact
	}
	return strconv.FormatFloat(m.Amount, 'f', -1, 64)
}

// movementText is a literal block in both Markdown and JSON Canvas exports.
func (m Movement) movementText() string {
	when := "-"
	if m.Timestamp > 0 {
		when = time.Unix(m.Timestamp, 0).UTC().Format("2006-01-02 15:04:05 UTC")
	}
	from, to := m.From, m.To
	if from == "" {
		from = "unknown"
	}
	if to == "" {
		to = "unknown"
	}
	lines := []string{
		"Network: " + chainreg.Name(m.Chain),
		"Time: " + when,
		"Amount: " + m.amountText() + " " + m.Asset,
		"From: " + from, "To: " + to, "Transaction: " + m.TxID,
	}
	if m.AssetID != "" {
		lines = append(lines, "Asset ID: "+m.AssetID)
	}
	if m.EventID != "" {
		lines = append(lines, "Event ID: "+m.EventID)
	}
	if m.Occurrence > 1 {
		lines = append(lines, "Sample occurrence: "+strconv.Itoa(m.Occurrence))
	}
	return "    " + strings.Join(lines, "\n    ")
}

// AddMovement is idempotent for a given event on the same network.
func (s *Store) AddMovement(id string, m Movement) (*Case, string, error) {
	if err := m.prepare(); err != nil {
		return nil, "", err
	}
	c, err := s.edit(id, func(c *Case) error { return c.addMovement(m) })
	return c, m.ID, err
}

func (c *Case) addMovement(m Movement) error {
	for _, saved := range c.Movements {
		if saved.ID == m.ID {
			return nil
		}
	}
	if len(c.Movements) >= maxItems {
		return fmt.Errorf("the case holds the maximum number of transfers")
	}
	c.Movements = append(c.Movements, m)
	return nil
}

// CreateWithMovement writes the new case and its first movement atomically.
// A client-generated request key makes retrying a lost response safe.
func (s *Store) CreateWithMovement(title, key string, m Movement) (*Case, string, error) {
	if !movementRequest.MatchString(key) {
		return nil, "", fmt.Errorf("invalid create request key")
	}
	if err := m.prepare(); err != nil {
		return nil, "", err
	}
	c, err := s.create(Case{Title: title, Movements: []Movement{m}}, key)
	return c, m.ID, err
}

func (s *Store) RemoveMovement(id, movementID string) (*Case, error) {
	return s.edit(id, func(c *Case) error {
		for i, m := range c.Movements {
			if m.ID == movementID {
				c.Movements = append(c.Movements[:i], c.Movements[i+1:]...)
				return nil
			}
		}
		return ErrNoItem
	})
}
