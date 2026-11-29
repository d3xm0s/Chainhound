package main

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/safe"
)

// Keep the format's layout while quoting controls supplied by addresses, services and tokens.
func printCLI(format string, args ...any) {
	for i, arg := range args {
		switch value := arg.(type) {
		case string:
			args[i] = safe.TerminalText(value)
		case error:
			args[i] = safe.TerminalText(value.Error())
		}
	}
	fmt.Printf(format, args...)
}

// reorderArgs - let flags come before or after the positional address
// every flag in chainhound takes a value, so pairing is straightforward
func reorderArgs(args []string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				flags = append(flags, args[i+1])
				i++
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

// addressArg - the address a command was given, checked against an optional
// network. The error names what was typed and what is wrong with it: the
// canonical form of a rejected address is empty and explains nothing.
func addressArg(input, network string) (string, error) {
	typed := strings.TrimSpace(input)
	if addr := chains.UserAddressOnNetwork(typed, network); addr != "" {
		return addr, nil
	}
	switch {
	case typed == "":
		return "", errors.New("an address is required")
	case chains.UserAddress(typed) == "":
		return "", fmt.Errorf("unrecognized address format: %s", clipArg(typed))
	}
	if _, known := chainreg.ByKey(network); !known && !strings.EqualFold(strings.TrimSpace(network), chainreg.FamilyEVM) {
		return "", fmt.Errorf("unknown network %q", clipArg(network))
	}
	return "", fmt.Errorf("address %s does not belong to network %s", clipArg(typed), network)
}

// clipArg - a command line value short enough to repeat in an error message
func clipArg(value string) string {
	if r := []rune(value); len(r) > 80 {
		return string(r[:77]) + "..."
	}
	return value
}

// fileSlug - a case name as a file name: whatever is typed after -name stays
// inside the directory the report is written to
func fileSlug(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r > 127 && unicode.IsLetter(r):
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	slug := strings.Trim(b.String(), "-")
	if r := []rune(slug); len(r) > 80 {
		slug = strings.Trim(string(r[:80]), "-")
	}
	if slug == "" {
		return "case"
	}
	return slug
}

// traceLimits - the same bounds the dashboard applies: a value outside them is
// a mistake to report, not something to replace quietly
func traceLimits(depth, maxNodes int, minAmount float64) error {
	switch {
	case depth < 1 || depth > 10:
		return errors.New("depth must be from 1 to 10")
	case maxNodes < 1 || maxNodes > 500:
		return errors.New("max must be from 1 to 500")
	case minAmount < 0 || math.IsNaN(minAmount) || math.IsInf(minAmount, 0):
		return errors.New("min must be a finite nonnegative amount")
	}
	return nil
}
