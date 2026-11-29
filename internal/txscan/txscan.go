package txscan

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/safe"
)

// chainTimeout - budget of one network: a slow source must not hold the others
const chainTimeout = 20 * time.Second

var (
	reHex64  = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	reSolSig = regexp.MustCompile(`^[1-9A-HJ-NP-Za-km-z]{80,90}$`)
	reTonB64 = regexp.MustCompile(`^[A-Za-z0-9+/_-]{43}=?$`)
)

// decoder - load one transaction on one network; a clean miss is (nil, nil)
type decoder func(ctx context.Context, hash string) (*Tx, error)

// decoders - networks outside the EVM family, keyed by chainreg slug
var decoders = map[string]decoder{
	"bitcoin":      decodeBitcoin,
	"litecoin":     decodeLitecoin,
	"dogecoin":     decodeDogecoin,
	"bitcoin-cash": decodeBitcoinCash,
	"solana":       decodeSolana,
	"tron":         decodeTron,
	"xrp":          decodeXRP,
	"ton":          decodeTON,
}

// hexFamily - networks that identify a transaction by 32 bytes written as bare hex
var hexFamily = []string{"bitcoin", "litecoin", "dogecoin", "bitcoin-cash", "tron", "xrp", "ton"}

// plan - what a hash can be, decided by its shape alone
type plan struct {
	evmHash string           // 0x-prefixed hash for EVM networks, empty when the shape rules them out
	evm     []chainreg.Chain // EVM networks to ask
	other   []string         // keys of non-EVM networks to ask
}

// keys - every network of the plan in registry order
func (p plan) keys() []string {
	out := make([]string, 0, len(p.evm)+len(p.other))
	for _, c := range p.evm {
		out = append(out, c.Key)
	}
	out = append(out, p.other...)
	sortByRegistry(out)
	return out
}

// makePlan - candidate networks for a hash, optionally narrowed to one of them
func makePlan(hash, chainHint string) (plan, error) {
	var p plan
	switch {
	case len(hash) == 66 && (strings.HasPrefix(hash, "0x") || strings.HasPrefix(hash, "0X")) && reHex64.MatchString(hash[2:]):
		p.evmHash = "0x" + strings.ToLower(hash[2:])
		p.evm = chainreg.EVM()
	case reHex64.MatchString(hash):
		p.evmHash = "0x" + strings.ToLower(hash)
		p.evm = chainreg.EVM()
		p.other = append(p.other, hexFamily...)
	case reSolSig.MatchString(hash):
		p.other = []string{"solana"}
	case reTonB64.MatchString(hash):
		p.other = []string{"ton"}
	default:
		return p, errors.New("unrecognized transaction hash format")
	}

	hint := strings.ToLower(strings.TrimSpace(chainHint))
	if hint == "" {
		return p, nil
	}
	ch, ok := chainreg.ByKey(hint)
	if !ok {
		return p, fmt.Errorf("unknown network %q", chainHint)
	}
	var narrowed plan
	for _, c := range p.evm {
		if c.Key == ch.Key {
			narrowed.evmHash = p.evmHash
			narrowed.evm = []chainreg.Chain{c}
		}
	}
	for _, k := range p.other {
		if k == ch.Key {
			narrowed.other = []string{k}
		}
	}
	if len(narrowed.evm)+len(narrowed.other) == 0 {
		return p, fmt.Errorf("the hash format does not belong to %s", ch.Name)
	}
	return narrowed, nil
}

// ValidHashForChain reports whether one candidate hash can be decoded on the given network.
func ValidHashForChain(hash, chain string) bool {
	_, err := makePlan(hash, chain)
	return err == nil && chain != ""
}

// Inspect - find a transaction by hash on every network its format allows and
// decode it. chainHint narrows the search to one network. Result.Tried lists
// what was asked; Result.Errors holds networks whose answer is uncertain, a
// clean "not found" is not an error.
func Inspect(ctx context.Context, hash, chainHint string) (*Result, error) {
	hash = strings.TrimSpace(hash)
	p, err := makePlan(hash, chainHint)
	if err != nil {
		return nil, err
	}
	res := &Result{Query: hash, Txs: []Tx{}, Tried: p.keys()}

	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	found := func(tx *Tx) {
		if tx == nil {
			return
		}
		finish(tx)
		mu.Lock()
		res.Txs = append(res.Txs, *tx)
		mu.Unlock()
	}
	failed := func(key string, err error) {
		mu.Lock()
		if res.Errors == nil {
			res.Errors = map[string]string{}
		}
		res.Errors[key] = brief(err)
		mu.Unlock()
	}

	if len(p.evm) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer safe.Recover(func(f error) { failed("evm", f) })
			inspectEVM(ctx, p.evm, p.evmHash, found, failed)
		}()
	}
	for _, key := range p.other {
		wg.Add(1)
		go func(key string) {
			defer wg.Done()
			defer safe.Recover(func(f error) { failed(key, f) })
			cctx, cancel := context.WithTimeout(ctx, chainTimeout)
			defer cancel()
			tx, err := decoders[key](cctx, hash)
			if err != nil {
				failed(key, err)
				return
			}
			// TON also supports a message hash, checked against the actual incoming message.
			if tx != nil && (tx.Chain != key || (key != "ton" && key != "solana" && !strings.EqualFold(tx.Hash, hash))) {
				failed(key, errors.New("provider returned a different transaction"))
				return
			}
			found(tx)
		}(key)
	}
	wg.Wait()

	dropForeign(res)
	order := registryOrder()
	sort.SliceStable(res.Txs, func(i, j int) bool { return order[res.Txs[i].Chain] < order[res.Txs[j].Chain] })
	return res, nil
}

// dropForeign - once the hash resolved, an unanswered network of another
// family is noise: a Bitcoin transaction id cannot also be an EVM transaction
func dropForeign(res *Result) {
	if len(res.Txs) == 0 || len(res.Errors) == 0 {
		return
	}
	families := map[string]bool{}
	for _, tx := range res.Txs {
		if ch, ok := chainreg.ByKey(tx.Chain); ok {
			families[ch.Family] = true
		}
	}
	for key := range res.Errors {
		if ch, ok := chainreg.ByKey(key); ok && !families[ch.Family] {
			delete(res.Errors, key)
		}
	}
	if len(res.Errors) == 0 {
		res.Errors = nil
	}
}

// finish - fields every decoder fills the same way
func finish(tx *Tx) {
	if ch, ok := chainreg.ByKey(tx.Chain); ok {
		tx.Chain = ch.Key
		tx.ChainName = ch.Name
		if tx.FeeAsset == "" {
			tx.FeeAsset = ch.Native
		}
	}
	if tx.ExplorerURL == "" {
		tx.ExplorerURL = chainreg.TxURL(tx.Chain, tx.Hash)
	}
	if tx.Movements == nil {
		tx.Movements = []Movement{}
	}
}

func registryOrder() map[string]int {
	all := chainreg.All()
	order := make(map[string]int, len(all))
	for i, c := range all {
		order[c.Key] = i
	}
	return order
}

func sortByRegistry(keys []string) {
	order := registryOrder()
	sort.SliceStable(keys, func(i, j int) bool { return order[keys[i]] < order[keys[j]] })
}

// brief - one line of an error, short enough for an interface
func brief(err error) string {
	s := strings.Join(strings.Fields(err.Error()), " ")
	if r := []rune(s); len(r) > 240 {
		s = string(r[:240]) + "..."
	}
	return s
}
