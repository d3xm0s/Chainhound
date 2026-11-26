// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package main

import "strings"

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
