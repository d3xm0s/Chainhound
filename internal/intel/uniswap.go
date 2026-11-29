package intel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
)

const uniswapTokenListURL = "https://cdn.jsdelivr.net/npm/@uniswap/default-token-list@latest/build/uniswap-default.tokenlist.json"

var uniswapTokens struct {
	sync.RWMutex
	byChain map[string]map[string]string
}

var uniswapTokenData = &dataset{
	name:    srcUniswapTokens,
	ttl:     24 * time.Hour,
	fetch:   rawList(uniswapTokenListURL),
	install: installUniswapTokens,
	size: func() int {
		uniswapTokens.RLock()
		defer uniswapTokens.RUnlock()
		count := 0
		for _, tokens := range uniswapTokens.byChain {
			count += len(tokens)
		}
		return count
	},
}

func installUniswapTokens(payload []byte) error {
	var list struct {
		Name   string `json:"name"`
		Tokens []struct {
			ChainID int64  `json:"chainId"`
			Address string `json:"address"`
			Name    string `json:"name"`
			Symbol  string `json:"symbol"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(payload, &list); err != nil {
		return err
	}
	if list.Name != "Uniswap Labs Default" {
		return errors.New("unexpected Uniswap token list name")
	}
	byChain := make(map[string]map[string]string)
	for _, token := range list.Tokens {
		if token.ChainID <= 0 {
			return errors.New("token is missing its chain ID")
		}
		chain, ok := chainreg.ByEVMID(token.ChainID)
		if !ok {
			continue
		}
		address := strings.ToLower(token.Address)
		name, symbol := cleanName(token.Name), cleanName(token.Symbol)
		if !reEVM.MatchString(address) || name == "" || symbol == "" {
			return fmt.Errorf("invalid token entry on chain %d", token.ChainID)
		}
		switch address {
		case "0x0000000000000000000000000000000000000000", "0xeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee":
			continue
		}
		if byChain[chain.Key] == nil {
			byChain[chain.Key] = make(map[string]string)
		}
		if _, duplicate := byChain[chain.Key][address]; duplicate {
			return fmt.Errorf("duplicate token address on chain %d", token.ChainID)
		}
		byChain[chain.Key][address] = name + " (" + symbol + ")"
	}
	if len(byChain) == 0 {
		return errors.New("Uniswap list contains no supported token contracts")
	}
	uniswapTokens.Lock()
	uniswapTokens.byChain = byChain
	uniswapTokens.Unlock()
	return nil
}

func queryUniswapTokens(ctx context.Context, q *query) (map[string]*facts, error) {
	if err := uniswapTokenData.ensure(ctx); err != nil {
		return nil, err
	}
	uniswapTokens.RLock()
	defer uniswapTokens.RUnlock()
	tokens := uniswapTokens.byChain[q.chain]
	if len(tokens) == 0 {
		return nil, errNotCovered
	}
	out := make(map[string]*facts)
	for _, s := range q.subjects {
		if token, found := tokens[s.canon]; found {
			f := &facts{}
			f.tag(TagNote, "Token contract: "+token, srcUniswapTokens, "Listed by Uniswap Labs on "+chainreg.Name(q.chain))
			out[s.canon] = f
		}
	}
	return out, nil
}
