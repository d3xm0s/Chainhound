// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package profile

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/osint"
)

// Signal - one identity clue with a confidence rating
type Signal struct {
	Kind       string `json:"kind"`
	Detail     string `json:"detail"`
	DetailRU   string `json:"detail_ru"`
	Confidence string `json:"confidence"` // high, medium, low
}

// Touchpoint - interaction with a known entity
type Touchpoint struct {
	Address  string `json:"address"`
	Name     string `json:"name"`
	Category string `json:"category"`
}

// Profile - every identity signal we can extract about the wallet holder
type Profile struct {
	Address         string       `json:"address"`
	Chain           string       `json:"chain"`
	Balance         float64      `json:"balance"`
	Asset           string       `json:"asset"`
	TxCount         int          `json:"tx_count"`
	FirstSeen       int64        `json:"first_seen"`
	LastSeen        int64        `json:"last_seen"`
	AgeDays         int          `json:"age_days"`
	FirstFunder     string       `json:"first_funder,omitempty"`
	FirstFunderName string       `json:"first_funder_name,omitempty"`
	EntityType      string       `json:"entity_type"` // human, bot, service, unknown
	TimezoneHint    string       `json:"timezone_hint,omitempty"`
	TimezoneHintRU  string       `json:"timezone_hint_ru,omitempty"`
	ENS             string       `json:"ens,omitempty"`
	Touchpoints     []Touchpoint `json:"touchpoints,omitempty"`
	Signals         []Signal     `json:"signals"`
}

var profileClient = &http.Client{Timeout: 20 * time.Second}

// nativeAssets - the currencies that actually fund wallets
var nativeAssets = map[string]bool{
	"ETH": true, "BNB": true, "POL": true, "BTC": true, "SOL": true,
	"TRX": true, "TON": true, "XRP": true, "LTC": true, "DOGE": true, "BCH": true,
}

// Build - aggregate every holder signal we can extract from public data
func Build(addr string) (*Profile, error) {
	chain := chains.Detect(addr)
	if chain == "" {
		return nil, fmt.Errorf("unrecognized address format: %s", addr)
	}
	adapter := chains.AdapterFor(chain)
	if adapter == nil {
		return nil, fmt.Errorf("no adapter for chain: %s", chain)
	}

	p := &Profile{Address: addr, Chain: chain}

	info, err := adapter.Info(addr)
	if err == nil {
		p.Balance = info.Balance
		p.Asset = info.Asset
		p.TxCount = info.TxCount
	}

	transfers, err := adapter.Transfers(addr, 100)
	if err != nil {
		return p, fmt.Errorf("transfers unavailable: %w", err)
	}

	// timeline
	hours := map[int]int{}
	activeHours := map[int]bool{}
	var inflows, outflows int
	for _, t := range transfers {
		if t.Timestamp == 0 {
			continue
		}
		if p.FirstSeen == 0 || t.Timestamp < p.FirstSeen {
			p.FirstSeen = t.Timestamp
		}
		if t.Timestamp > p.LastSeen {
			p.LastSeen = t.Timestamp
		}
		tm := time.Unix(t.Timestamp, 0).UTC()
		hours[tm.Hour()]++
		activeHours[tm.Hour()] = true

		cp := t.To
		if sameFold(t.To, addr) {
			inflows++
			cp = t.From
		} else {
			outflows++
		}
		// labeled counterparties - leverage points
		if l, ok := osint.Lookup(cp); ok {
			dup := false
			for _, tp := range p.Touchpoints {
				if tp.Address == cp {
					dup = true
					break
				}
			}
			if !dup {
				p.Touchpoints = append(p.Touchpoints, Touchpoint{cp, l.Name, l.Category})
			}
		}
	}

	// first funder - earliest inbound native transfer, spam tokens do not fund wallets
	nativeFirst := int64(0)
	anyFirst := int64(0)
	nativeFunder := ""
	anyFunder := ""
	for _, t := range transfers {
		if !sameFold(t.To, addr) || t.Timestamp == 0 || isZeroAddr(t.From) {
			continue
		}
		if anyFirst == 0 || t.Timestamp < anyFirst {
			anyFirst = t.Timestamp
			anyFunder = t.From
		}
		if nativeAssets[t.Asset] && (nativeFirst == 0 || t.Timestamp < nativeFirst) {
			nativeFirst = t.Timestamp
			nativeFunder = t.From
		}
	}
	p.FirstFunder = nativeFunder
	if p.FirstFunder == "" {
		p.FirstFunder = anyFunder
	}
	if p.FirstSeen > 0 {
		p.AgeDays = int(time.Since(time.Unix(p.FirstSeen, 0)).Hours() / 24)
	}
	if p.FirstFunder != "" {
		if l, ok := osint.Lookup(p.FirstFunder); ok {
			p.FirstFunderName = l.Name
		}
	}

	// entity type - bots never sleep
	if len(activeHours) >= 20 {
		p.EntityType = "bot/service"
	} else if len(activeHours) >= 1 {
		p.EntityType = "human"
	} else {
		p.EntityType = "unknown"
	}

	// timezone hint from the quiet window - where is this holder's night
	p.TimezoneHint, p.TimezoneHintRU = timezoneHint(hours)

	// ENS reverse lookup for EVM
	if chain == "evm" {
		p.ENS = ensResolve(addr)
	}

	p.Signals = buildSignals(p, inflows, outflows)
	return p, nil
}

// timezoneHint - assume the 6 quietest UTC hours are the holder's night (0:00-6:00 local)
func timezoneHint(hours map[int]int) (string, string) {
	total := 0
	for _, c := range hours {
		total += c
	}
	if total < 8 {
		return "", ""
	}
	bestStart, bestSum := 0, 1<<62
	for start := 0; start < 24; start++ {
		sum := 0
		for i := 0; i < 6; i++ {
			sum += hours[(start+i)%24]
		}
		if sum < bestSum {
			bestSum, bestStart = sum, start
		}
	}
	offset := ((12 - bestStart) % 24)
	if offset > 12 {
		offset -= 24
	}
	switch {
	case offset >= 2 && offset <= 4:
		return "likely Eastern Europe / Middle East / East Africa (UTC+" + itoa(offset) + ")",
			"вероятно Восточная Европа / Ближний Восток / Восточная Африка (UTC+" + itoa(offset) + ")"
	case offset >= 5 && offset <= 8:
		return "likely South / Southeast Asia (UTC+" + itoa(offset) + ")",
			"вероятно Южная / Юго-Восточная Азия (UTC+" + itoa(offset) + ")"
	case offset >= 9 && offset <= 11:
		return "likely East Asia / Australia (UTC+" + itoa(offset) + ")",
			"вероятно Восточная Азия / Австралия (UTC+" + itoa(offset) + ")"
	case offset >= -1 && offset <= 1:
		return "likely UK / West Europe / West Africa (UTC" + signed(offset) + ")",
			"вероятно Великобритания / Западная Европа / Западная Африка (UTC" + signed(offset) + ")"
	case offset >= -5 && offset <= -2:
		return "likely US East / South America (UTC" + signed(offset) + ")",
			"вероятно Восточное побережье США / Южная Америка (UTC" + signed(offset) + ")"
	case offset >= -8 && offset <= -6:
		return "likely US West (UTC" + signed(offset) + ")",
			"вероятно Западное побережье США (UTC" + signed(offset) + ")"
	}
	return "night window around " + itoa(bestStart) + ":00 UTC",
		"ночное окно около " + itoa(bestStart) + ":00 UTC"
}

func buildSignals(p *Profile, inflows, outflows int) []Signal {
	var s []Signal

	if p.FirstFunder != "" {
		conf := "medium"
		en := "wallet was first funded by " + p.FirstFunder
		ru := "кошелёк впервые пополнен с " + p.FirstFunder
		if p.FirstFunderName != "" {
			en += " (" + p.FirstFunderName + ")"
			ru += " (" + p.FirstFunderName + ")"
			conf = "high"
		}
		en += " - funding source often belongs to the same holder or his exchange account"
		ru += " - источник финансирования часто принадлежит самому держателю или его аккаунту на бирже"
		s = append(s, Signal{"first-funder", en, ru, conf})
	}

	for _, tp := range p.Touchpoints {
		if tp.Category == "exchange" {
			s = append(s, Signal{
				"kyc-leverage",
				"interacts with " + tp.Name + " - the exchange holds KYC on the account, legal request can identify the holder",
				"взаимодействует с " + tp.Name + " - у биржи есть KYC по аккаунту, юридический запрос может идентифицировать держателя",
				"high",
			})
		}
		if tp.Category == "mixer" || tp.Category == "sanctioned" || tp.Category == "exploit" {
			s = append(s, Signal{
				"illicit-touchpoint",
				"interacts with " + tp.Name + " [" + tp.Category + "] - holder knowingly touches illicit infrastructure",
				"взаимодействует с " + tp.Name + " [" + tp.Category + "] - держатель осознанно касается криминальной инфраструктуры",
				"high",
			})
		}
	}

	if p.ENS != "" {
		s = append(s, Signal{
			"ens-identity",
			"reverse ENS record: " + p.ENS + " - self-chosen name, search it across social networks",
			"обратная ENS-запись: " + p.ENS + " - имя выбрано самим владельцем, ищи его по соцсетям",
			"high",
		})
	}

	if p.EntityType == "bot/service" {
		s = append(s, Signal{
			"automation",
			"active in 20+ distinct hours of day - automated bot or round-the-clock operation, not a single human",
			"активность в 20+ различных часах суток - автоматический бот или круглосуточная операция, не один человек",
			"medium",
		})
	} else if p.EntityType == "human" && p.TimezoneHint != "" {
		s = append(s, Signal{
			"timezone",
			"activity pattern suggests human operator - " + p.TimezoneHint,
			"паттерн активности указывает на человека-оператора - " + p.TimezoneHintRU,
			"low",
		})
	}

	// burner check is reliable only when the fetched window covers the full history
	if p.AgeDays > 0 && p.AgeDays < 14 && p.TxCount <= 110 {
		s = append(s, Signal{
			"burner-wallet",
			fmt.Sprintf("wallet is only %d days old - fresh burner created right before the operation", p.AgeDays),
			fmt.Sprintf("кошельку всего %d дней - свежий одноразовый адрес, созданный прямо перед операцией", p.AgeDays),
			"medium",
		})
	}

	if inflows > 0 && outflows == 0 {
		s = append(s, Signal{
			"collector",
			"only receives, never spends - collection address, holder operates from a different wallet",
			"только принимает, никогда не тратит - адрес-сборщик, держатель действует с другого кошелька",
			"medium",
		})
	}

	sort.SliceStable(s, func(i, j int) bool {
		return rank(s[i].Confidence) < rank(s[j].Confidence)
	})
	return s
}

func rank(conf string) int {
	switch conf {
	case "high":
		return 0
	case "medium":
		return 1
	}
	return 2
}

// ensResolve - reverse lookup through the public ENS resolver
func ensResolve(addr string) string {
	resp, err := profileClient.Get("https://api.ensideas.com/ens/resolve/" + addr)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var r struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return ""
	}
	return r.Name
}

func sameFold(a, b string) bool {
	if a == b {
		return true
	}
	if len(a) == len(b) && (hasHexPrefix(a) || hasHexPrefix(b)) {
		for i := range a {
			ca, cb := a[i], b[i]
			if ca >= 'A' && ca <= 'Z' {
				ca += 32
			}
			if cb >= 'A' && cb <= 'Z' {
				cb += 32
			}
			if ca != cb {
				return false
			}
		}
		return true
	}
	return false
}

func hasHexPrefix(s string) bool {
	return len(s) > 2 && s[0] == '0' && s[1] == 'x'
}

func isZeroAddr(s string) bool {
	for _, c := range s {
		if c != '0' && c != 'x' && c != 'X' {
			return false
		}
	}
	return len(s) > 0
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	if neg {
		return "-" + string(digits)
	}
	return string(digits)
}

func signed(n int) string {
	if n >= 0 {
		return "+" + itoa(n)
	}
	return itoa(n)
}
