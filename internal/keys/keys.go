// Package keys keeps the investigator's personal credentials and private
// endpoints: an indexer token, a dedicated Solana RPC, own Blockbook servers.
// The file lives next to the rest of the local state in ~/.chainhound and
// never travels into the repository - every user holds only their own keys.
package keys

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/d3xm0s/chainhound/internal/store"
)

// Keys - personal credentials and private endpoints, optional everywhere
type Keys struct {
	EnvioToken string            `json:"envio_token,omitempty"`
	SolanaRPC  string            `json:"solana_rpc,omitempty"`
	Blockbook  map[string]string `json:"blockbook,omitempty"`
}

// Patch - a partial update from the interface; nil leaves the value untouched
type Patch struct {
	EnvioToken *string           `json:"envio_token"`
	SolanaRPC  *string           `json:"solana_rpc"`
	Blockbook  map[string]string `json:"blockbook"`
}

// Item - one key as the interface may show it: existence, origin, safe mask
type Item struct {
	Name   string `json:"name"`
	Set    bool   `json:"set"`
	Masked string `json:"masked,omitempty"`
	Source string `json:"source"` // env, file, none
}

// View - every key rendered safe for the interface
type View struct {
	EnvioToken Item   `json:"envio_token"`
	SolanaRPC  Item   `json:"solana_rpc"`
	Blockbook  []Item `json:"blockbook"`
}

var (
	mu     sync.Mutex
	loaded bool
	path   string
	data   Keys
)

// ensure - load keys.json once; later edits go through Save, which rewrites both
func ensure() {
	mu.Lock()
	defer mu.Unlock()
	if loaded {
		return
	}
	loaded = true
	dir, err := store.Dir("")
	if err != nil {
		return
	}
	path = filepath.Join(dir, "keys.json")
	_, _ = store.ReadJSON(path, &data)
}

// read - the stored value and a consistency guard for callers
func read(fn func(Keys)) {
	ensure()
	mu.Lock()
	defer mu.Unlock()
	fn(data)
}

// envioToken - private indexer token: the environment wins, then keys.json
func EnvioToken() string {
	if v := strings.TrimSpace(os.Getenv("ENVIO_API_TOKEN")); v != "" {
		return v
	}
	var out string
	read(func(k Keys) { out = strings.TrimSpace(k.EnvioToken) })
	return out
}

// SolanaRPC - dedicated Solana endpoint: the environment wins, then keys.json
func SolanaRPC() string {
	if v := strings.TrimSpace(os.Getenv("CHAINHOUND_SOLANA_RPC")); v != "" {
		return v
	}
	var out string
	read(func(k Keys) { out = strings.TrimSpace(k.SolanaRPC) })
	return out
}

// BlockbookURL - own Blockbook server for a network: the environment wins, then keys.json
func BlockbookURL(network string) string {
	if v := strings.TrimSpace(os.Getenv("CHAINHOUND_BLOCKBOOK_" + strings.ToUpper(network))); v != "" {
		return v
	}
	var out string
	read(func(k Keys) { out = strings.TrimSpace(k.Blockbook[network]) })
	return out
}

var (
	reToken   = regexp.MustCompile(`^[A-Za-z0-9_\-.]{8,256}$`)
	reNetwork = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
)

// Save - validate and store a keys change, then answer with the masked view
func Save(p Patch) (View, error) {
	ensure()
	mu.Lock()
	defer mu.Unlock()

	next := data
	if p.EnvioToken != nil {
		v := strings.TrimSpace(*p.EnvioToken)
		if v != "" && !reToken.MatchString(v) {
			return View{}, fmt.Errorf("envio token should be 8-256 letters, digits, dashes, dots or underscores")
		}
		next.EnvioToken = v
	}
	if p.SolanaRPC != nil {
		v := strings.TrimSpace(*p.SolanaRPC)
		if err := checkURL("solana rpc", v); err != nil {
			return View{}, err
		}
		next.SolanaRPC = v
	}
	if p.Blockbook != nil {
		book := map[string]string{}
		for k, v := range data.Blockbook {
			book[k] = v
		}
		for network, raw := range p.Blockbook {
			network = strings.ToLower(strings.TrimSpace(network))
			v := strings.TrimSpace(raw)
			if !reNetwork.MatchString(network) {
				return View{}, fmt.Errorf("blockbook network %q is not a network name", network)
			}
			if err := checkURL("blockbook "+network, v); err != nil {
				return View{}, err
			}
			// an empty value removes the network, a set one replaces it
			if v == "" {
				delete(book, network)
			} else {
				book[network] = v
			}
		}
		next.Blockbook = book
	}

	if err := store.WriteJSON(path, next); err != nil {
		return View{}, fmt.Errorf("save keys.json: %w", err)
	}
	data = next
	return viewLocked(), nil
}

// checkURL - an endpoint is either empty (clears the key) or a real http URL
func checkURL(what, raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("%s should be an http(s) URL or empty", what)
	}
	return nil
}

// View - masked description of every key for the interface
func ViewOut() View {
	ensure()
	mu.Lock()
	defer mu.Unlock()
	return viewLocked()
}

func viewLocked() View {
	return View{
		EnvioToken: item("envio_token", "ENVIO_API_TOKEN", data.EnvioToken),
		SolanaRPC:  item("solana_rpc", "CHAINHOUND_SOLANA_RPC", data.SolanaRPC),
		Blockbook:  bookItems(),
	}
}

func bookItems() []Item {
	out := []Item{}
	for network, v := range data.Blockbook {
		it := item("blockbook:"+network, "CHAINHOUND_BLOCKBOOK_"+strings.ToUpper(network), v)
		it.Name = network
		out = append(out, it)
	}
	return out
}

// item - mask one credential; the environment value wins over the file value
func item(name, envName, fileValue string) Item {
	if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
		return Item{Name: name, Set: true, Masked: mask(v), Source: "env"}
	}
	v := strings.TrimSpace(fileValue)
	source := "none"
	if v != "" {
		source = "file"
	}
	return Item{Name: name, Set: v != "", Masked: mask(v), Source: source}
}

// mask - show enough to recognize the key, never enough to reuse it
func mask(v string) string {
	if v == "" {
		return ""
	}
	if len(v) <= 12 {
		return "…" + v[len(v)-4:]
	}
	return v[:6] + "…" + v[len(v)-4:]
}
