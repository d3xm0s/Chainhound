package intel

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
)

const goplusURL = "https://api.gopluslabs.io/api/v1/address_security/"

// goplusChains - chain identifiers the address security endpoint accepts
var goplusChains = map[string]string{
	"ethereum": "1", "bsc": "56", "arbitrum": "42161", "polygon": "137",
	"opbnb": "204", "zksync": "324", "linea": "59144", "base": "8453",
	"scroll": "534352", "optimism": "10", "avalanche": "43114",
	"cronos": "25", "gnosis": "100", "tron": "tron",
}

// goplusRule - how one indicator of the service maps onto a flag
type goplusRule struct {
	field    string
	code     string
	severity string
	category string
}

// goplusRules - every indicator is repeated exactly as reported: a doubt stays a doubt
var goplusRules = []goplusRule{
	{"sanctioned", FlagSanctioned, SeverityHigh, CatSanctioned},
	{"stealing_attack", FlagStolenFunds, SeverityHigh, CatExploit},
	{"phishing_activities", FlagPhishing, SeverityHigh, CatScam},
	{"cybercrime", FlagCybercrime, SeverityHigh, ""},
	{"money_laundering", FlagMoneyLaundering, SeverityHigh, ""},
	{"darkweb_transactions", FlagDarkweb, SeverityHigh, ""},
	{"blackmail_activities", FlagBlackmail, SeverityHigh, ""},
	{"mixer", FlagMixer, SeverityMedium, CatMixer},
	{"blacklist_doubt", FlagBlacklistDoubt, SeverityMedium, ""},
	{"financial_crime", FlagFinancialCrime, SeverityMedium, ""},
	{"fake_kyc", FlagFakeKYC, SeverityMedium, ""},
	{"honeypot_related_address", FlagHoneypot, SeverityMedium, CatScam},
	{"malicious_mining_activities", FlagMaliciousMining, SeverityMedium, ""},
	{"fake_token", FlagFakeToken, SeverityMedium, CatScam},
	{"fake_standard_interface", FlagFakeInterface, SeverityLow, ""},
	{"gas_abuse", FlagGasAbuse, SeverityLow, ""},
	{"reinit", FlagReinit, SeverityLow, ""},
}

type goplusResponse struct {
	Code    looseInt               `json:"code"`
	Message looseString            `json:"message"`
	Result  map[string]looseString `json:"result"`
}

// queryGoPlus - risk indicators aggregated by GoPlus from security vendors
// one address per request and a tight free tier, so only deep lookups come here
func queryGoPlus(ctx context.Context, q *query) (map[string]*facts, error) {
	chainID, ok := goplusChains[q.chain]
	if !ok {
		return nil, errNotCovered
	}
	out := map[string]*facts{}
	for _, s := range q.subjects {
		var resp goplusResponse
		endpoint := goplusURL + url.PathEscape(s.addr) + "?chain_id=" + url.QueryEscape(chainID)
		err := client.GetJSON(ctx, endpoint, &resp, netx.WithTimeout(8*time.Second), netx.WithRetries(remoteRetries))
		if err != nil {
			return out, err
		}
		if int(resp.Code) != 1 {
			msg := cleanName(string(resp.Message))
			if msg == "" {
				msg = "code " + strconv.Itoa(int(resp.Code))
			}
			return out, errors.New("service answered: " + msg)
		}
		if f := goplusFacts(resp.Result); !f.empty() {
			out[s.canon] = f
		}
	}
	return out, nil
}

// goplusFacts - indicators set to 1 become flags, everything else is silence
func goplusFacts(result map[string]looseString) *facts {
	f := &facts{}
	detail := ""
	if vendors := joinClean(strings.Split(string(result["data_source"]), ","), ", ", maxDetailRunes); vendors != "" {
		detail = "reported by " + vendors
	}
	for _, rule := range goplusRules {
		if strings.TrimSpace(string(result[rule.field])) != "1" {
			continue
		}
		f.flag(rule.code, rule.severity, srcGoPlus, detail)
		f.category(rule.category)
	}
	if n, err := strconv.Atoi(strings.TrimSpace(string(result["number_of_malicious_contracts_created"]))); err == nil && n > 0 {
		d := "created " + strconv.Itoa(n) + " contracts marked malicious"
		if detail != "" {
			d += ", " + detail
		}
		f.flag(FlagMaliciousCreator, SeverityMedium, srcGoPlus, d)
	}
	return f
}
