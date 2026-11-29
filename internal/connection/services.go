package connection

import "github.com/d3xm0s/chainhound/internal/osint"

func serviceLabel(address string) string {
	if s, ok := osint.EthereumIntermediary(address); ok {
		return s.Name
	}
	if l, ok := osint.LookupOnChain(address, "ethereum"); ok {
		switch l.Category {
		case "service", "exchange", "mixer", "bridge", "dex":
			return l.Name
		}
	}
	return ""
}

// ServiceSource returns the public evidence link for an excluded intermediary.
func ServiceSource(address string) string {
	if s, ok := osint.EthereumIntermediary(address); ok {
		return s.SourceURL
	}
	if serviceLabel(address) != "" {
		return "https://etherscan.io/address/" + address
	}
	return ""
}
