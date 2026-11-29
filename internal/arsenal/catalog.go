package arsenal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
)

// Load reads the private file when the catalog command is invoked.
func Load(path string) (*Catalog, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("catalog must be a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	var c Catalog
	if err := decoder.Decode(&c); err != nil {
		// JSON decoder errors can contain private field names or values.
		return nil, errors.New("invalid catalog JSON or unrecognized field")
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, errors.New("unexpected data after the catalog")
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Catalog) validate() error {
	if c.Version != 1 {
		return errors.New("unsupported catalog version (expected 1)")
	}
	if c.Categories == nil || c.Tools == nil {
		return errors.New("catalog requires categories and tools arrays")
	}
	categories := make(map[string]bool, len(c.Categories))
	for i, category := range c.Categories {
		if !validKey(category.Key) || categories[category.Key] || strings.TrimSpace(category.Name.EN) == "" {
			return fmt.Errorf("category %d has a duplicate or invalid key or lacks an English name", i+1)
		}
		categories[category.Key] = true
	}
	seen := make(map[string]bool, len(c.Tools))
	for i, tool := range c.Tools {
		if !validKey(tool.ID) || seen[tool.ID] || strings.TrimSpace(tool.Name) == "" {
			return fmt.Errorf("tool %d has a duplicate or invalid ID or lacks a name", i+1)
		}
		seen[tool.ID] = true
		if !categories[tool.Category] {
			return fmt.Errorf("tool %d refers to an unknown category", i+1)
		}
		if tool.URL != "" && !httpsAddress(tool.URL) {
			return fmt.Errorf("tool %d requires an absolute HTTPS landing URL", i+1)
		}
		for j, tmpl := range tool.Templates {
			if !tmpl.valid() {
				return fmt.Errorf("tool %d has an invalid link template at position %d", i+1, j+1)
			}
		}
	}
	return nil
}

func validKey(s string) bool {
	return s != "" && strings.TrimSpace(s) == s
}

func httpsAddress(s string) bool {
	if strings.ContainsAny(s, " \r\n\t\\") {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && !strings.ContainsAny(u.Host, "{}")
}

func (tp Template) valid() bool {
	if tp.Explorer {
		return (tp.Kind == KindAddress || tp.Kind == KindTx) && tp.Pattern == "" && tp.Selector == ""
	}
	if !httpsAddress(tp.Pattern) {
		return false
	}
	if tp.Selector != "" && (tp.Kind != KindQuery || (tp.Selector != "ip" && tp.Selector != "numeric_id")) {
		return false
	}
	var placeholders []string
	switch tp.Kind {
	case KindAddress:
		placeholders = []string{"{address}", "{q}", "{slug}"}
	case KindTx:
		placeholders = []string{"{tx}", "{q}", "{slug}"}
	case KindURL:
		placeholders = []string{"{url}", "{q}"}
	case KindQuery:
		placeholders = []string{"{q}"}
	default:
		return false
	}
	if tp.Slugs != nil && tp.Kind != KindAddress && tp.Kind != KindTx {
		return false
	}
	text := tp.Pattern
	for _, slot := range placeholders {
		text = strings.ReplaceAll(text, slot, "")
	}
	return !strings.ContainsAny(text, "{}")
}
