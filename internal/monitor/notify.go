package monitor

import (
	"context"
	"errors"
	"fmt"
	"html"
	"maps"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
	"github.com/d3xm0s/chainhound/internal/store"
)

// Channel keys
const (
	ChanTelegram = "telegram"
	ChanDiscord  = "discord"
	ChanWebhook  = "webhook"
)

// telegramAPI - base URL of the Bot API, tests point it at a local server
var telegramAPI = "https://api.telegram.org"

// Channels - where alerts are pushed; secrets stay in the data directory
type Channels struct {
	TelegramToken  string `json:"telegram_token,omitempty"`
	TelegramChat   string `json:"telegram_chat,omitempty"`
	DiscordWebhook string `json:"discord_webhook,omitempty"`
	Webhook        string `json:"webhook,omitempty"`
}

// Enabled - true when at least one channel is configured
func (c Channels) Enabled() bool {
	return c.telegram() || c.DiscordWebhook != "" || c.Webhook != ""
}

func (c Channels) telegram() bool { return c.TelegramToken != "" && c.TelegramChat != "" }

// ChannelsView - configuration as shown to the interface, secrets masked
type ChannelsView struct {
	Telegram       bool              `json:"telegram"`
	TelegramToken  string            `json:"telegram_token"`
	TelegramChat   string            `json:"telegram_chat"`
	Discord        bool              `json:"discord"`
	DiscordWebhook string            `json:"discord_webhook"`
	Webhook        bool              `json:"webhook"`
	WebhookURL     string            `json:"webhook_url"`
	LastError      map[string]string `json:"last_error,omitempty"` // channel -> last delivery failure
	LastOK         map[string]int64  `json:"last_ok,omitempty"`    // channel -> unix time of the last delivery
}

// ChannelsPatch - partial update: nil keeps a value, an empty string clears it
type ChannelsPatch struct {
	TelegramToken  *string `json:"telegram_token"`
	TelegramChat   *string `json:"telegram_chat"`
	DiscordWebhook *string `json:"discord_webhook"`
	Webhook        *string `json:"webhook"`
}

// DeliveryError - a failed push to one channel
type DeliveryError struct {
	Channel string
	Err     error
}

var (
	reTelegramToken = regexp.MustCompile(`^[0-9]{6,12}:[A-Za-z0-9_-]{30,64}$`)
	reTelegramChat  = regexp.MustCompile(`^(-?[0-9]{4,16}|@[A-Za-z][A-Za-z0-9_]{3,31})$`)
	reDiscordPath   = regexp.MustCompile(`^/api/(v[0-9]+/)?webhooks/[0-9]{15,22}/[A-Za-z0-9_-]{40,100}$`)
)

// Notify - masked view of the current channel configuration
func (s *Service) Notify() ChannelsView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notifyViewLocked()
}

func (s *Service) notifyViewLocked() ChannelsView {
	c := s.notify
	return ChannelsView{
		Telegram:       c.telegram(),
		TelegramToken:  mask(c.TelegramToken),
		TelegramChat:   c.TelegramChat,
		Discord:        c.DiscordWebhook != "",
		DiscordWebhook: maskURL(c.DiscordWebhook),
		Webhook:        c.Webhook != "",
		WebhookURL:     maskURL(c.Webhook),
		LastError:      maps.Clone(s.lastDeliveryError),
		LastOK:         maps.Clone(s.lastDeliveryOK),
	}
}

// SetNotify - validate and store a channel configuration change
func (s *Service) SetNotify(p ChannelsPatch) (ChannelsView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.notify

	if p.TelegramToken != nil {
		v := strings.TrimSpace(*p.TelegramToken)
		if v != "" && !reTelegramToken.MatchString(v) {
			return ChannelsView{}, fmt.Errorf("telegram token does not look like a bot token")
		}
		next.TelegramToken = v
	}
	if p.TelegramChat != nil {
		v := strings.TrimSpace(*p.TelegramChat)
		if v != "" && !reTelegramChat.MatchString(v) {
			return ChannelsView{}, fmt.Errorf("telegram chat must be a numeric id or an @channel name")
		}
		next.TelegramChat = v
	}
	if p.DiscordWebhook != nil {
		v := strings.TrimSpace(*p.DiscordWebhook)
		if v != "" {
			if err := checkDiscordWebhook(v); err != nil {
				return ChannelsView{}, err
			}
		}
		next.DiscordWebhook = v
	}
	if p.Webhook != nil {
		v := strings.TrimSpace(*p.Webhook)
		if v != "" {
			if err := checkWebhook(v); err != nil {
				return ChannelsView{}, err
			}
		}
		next.Webhook = v
	}

	if s.dir != "" {
		if err := store.WriteJSON(s.path("notify.json"), next); err != nil {
			return ChannelsView{}, err
		}
	}
	for _, ch := range s.notify.active() {
		if !s.notify.sameTarget(next, ch) {
			delete(s.lastDeliveryError, ch)
			delete(s.lastDeliveryOK, ch)
		}
	}
	s.notify = next
	return s.notifyViewLocked(), nil
}

func (c Channels) sameTarget(other Channels, channel string) bool {
	switch channel {
	case ChanTelegram:
		return c.TelegramToken == other.TelegramToken && c.TelegramChat == other.TelegramChat
	case ChanDiscord:
		return c.DiscordWebhook == other.DiscordWebhook
	case ChanWebhook:
		return c.Webhook == other.Webhook
	}
	return false
}

// TestNotify - push a sample alert through every configured channel
func (s *Service) TestNotify(ctx context.Context) (map[string]string, error) {
	s.mu.Lock()
	cfg := s.notify
	s.mu.Unlock()
	if !cfg.Enabled() {
		return nil, fmt.Errorf("no notification channel is configured")
	}
	sample := Alert{
		ID: "test", Time: s.now().Unix(), Label: "delivery test",
		Address: "0x0000000000000000000000000000000000000000", Chain: "ethereum", ChainName: "Ethereum",
		Direction: DirOut, Counterparty: "0x0000000000000000000000000000000000000000",
		Amount: 1, Asset: "ETH", TxID: "test",
	}
	out := map[string]string{}
	failed := map[string]bool{}
	for _, de := range s.deliverAndRecord(ctx, cfg, sample) {
		out[de.Channel] = de.Err.Error()
		failed[de.Channel] = true
	}
	for _, ch := range cfg.active() {
		if !failed[ch] {
			out[ch] = "ok"
		}
	}
	return out, nil
}

func (c Channels) active() []string {
	var out []string
	if c.telegram() {
		out = append(out, ChanTelegram)
	}
	if c.DiscordWebhook != "" {
		out = append(out, ChanDiscord)
	}
	if c.Webhook != "" {
		out = append(out, ChanWebhook)
	}
	return out
}

// deliverAndRecord keeps health information local to this service and destination.
func (s *Service) deliverAndRecord(ctx context.Context, cfg Channels, a Alert) []DeliveryError {
	errs := s.deliver(ctx, cfg, a)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ch := range cfg.active() {
		if !cfg.sameTarget(s.notify, ch) {
			continue // configuration changed while delivery was in flight
		}
		failed := false
		for _, de := range errs {
			if de.Channel == ch {
				s.lastDeliveryError[ch] = shortErr(de.Err)
				failed = true
				break
			}
		}
		if !failed {
			delete(s.lastDeliveryError, ch)
			s.lastDeliveryOK[ch] = s.now().Unix()
		}
	}
	return errs
}

// Deliver pushes one alert to the supplied destinations.
func Deliver(ctx context.Context, cfg Channels, a Alert) []DeliveryError {
	var errs []DeliveryError
	record := func(ch string, err error) {
		if err != nil {
			errs = append(errs, DeliveryError{Channel: ch, Err: err})
		}
	}
	if cfg.telegram() {
		record(ChanTelegram, sendTelegram(ctx, cfg.TelegramToken, cfg.TelegramChat, a))
	}
	if cfg.DiscordWebhook != "" {
		record(ChanDiscord, sendDiscord(ctx, cfg.DiscordWebhook, a))
	}
	if cfg.Webhook != "" {
		record(ChanWebhook, sendWebhook(ctx, cfg.Webhook, a))
	}
	return errs
}

var sendOpts = []netx.Option{netx.WithTimeout(10 * time.Second), netx.WithRetries(1), netx.WithoutRedirects()}

func sendTelegram(ctx context.Context, token, chat string, a Alert) error {
	payload := map[string]any{
		"chat_id":                  chat,
		"text":                     telegramText(a),
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
	}
	var resp struct {
		OK bool `json:"ok"`
	}
	err := netx.PostJSON(ctx, telegramAPI+"/bot"+token+"/sendMessage", payload, &resp, sendOpts...)
	if err != nil {
		return deliveryError(err)
	}
	if !resp.OK {
		return errors.New("Telegram rejected the message")
	}
	return nil
}

func sendDiscord(ctx context.Context, hook string, a Alert) error {
	payload := map[string]any{
		"username":         "Chainhound",
		"content":          discordText(a),
		"allowed_mentions": map[string]any{"parse": []string{}},
	}
	return deliveryError(netx.PostJSON(ctx, hook, payload, nil, sendOpts...))
}

// sendWebhook - the destination is chosen freely, so its answer is never
// repeated back: a failure reports the status alone, not what the host said
func sendWebhook(ctx context.Context, hook string, a Alert) error {
	err := netx.PostJSON(ctx, hook, map[string]any{"source": "chainhound", "alert": a}, nil, sendOpts...)
	return deliveryError(err)
}

// A failing delivery can echo URL credentials in a response, redirect or
// transport error. Return only locally generated diagnostics to the dashboard.
func deliveryError(err error) error {
	if err == nil {
		return nil
	}
	if code := netx.Status(err); code != 0 {
		return fmt.Errorf("http %d from notification endpoint", code)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	return errors.New("notification endpoint request failed")
}

// lines - the alert as plain facts, shared by every text channel
func lines(a Alert) (head, watch, cp, tx string) {
	verb, prep := "OUT", "to"
	if a.Direction == DirIn {
		verb, prep = "IN", "from"
	}
	head = fmt.Sprintf("%s %s %s - %s", verb, formatAmount(a.Amount), a.Asset, a.ChainName)
	watch = shortAddr(a.Address)
	if a.Label != "" {
		watch = a.Label + " (" + shortAddr(a.Address) + ")"
	}
	cp = prep + ": " + a.Counterparty
	if a.CounterpartyLabel != "" {
		cp += " - " + a.CounterpartyLabel
		if a.CounterpartyCategory != "" {
			cp += " [" + a.CounterpartyCategory + "]"
		}
	}
	tx = a.TxURL
	if tx == "" {
		tx = a.TxID
	}
	return head, watch, cp, tx
}

func telegramText(a Alert) string {
	head, watch, cp, tx := lines(a)
	e := html.EscapeString
	var b strings.Builder
	b.WriteString("<b>Chainhound: " + e(head) + "</b>\n")
	b.WriteString("watch: " + e(watch) + "\n")
	b.WriteString(e(cp) + "\n")
	b.WriteString("tx: " + e(tx))
	return b.String()
}

func discordText(a Alert) string {
	head, watch, cp, tx := lines(a)
	if strings.HasPrefix(tx, "http") {
		tx = "<" + tx + ">" // angle brackets keep Discord from unfurling the link
	}
	text := "**Chainhound: " + noMarkdown(head) + "**\nwatch: " + noMarkdown(watch) + "\n" + noMarkdown(cp) + "\ntx: " + tx
	if r := []rune(text); len(r) > 1900 {
		text = string(r[:1900])
	}
	return text
}

// noMarkdown - neutralize Discord formatting and mention syntax in data fields
func noMarkdown(s string) string {
	return strings.NewReplacer("*", "", "_", "", "`", "", "~", "", "@", "@\u200b", "|", "").Replace(s)
}

func formatAmount(v float64) string {
	switch {
	case v >= 1000:
		return fmt.Sprintf("%.0f", v)
	case v >= 1:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.4f", v), "0"), ".")
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.8f", v), "0"), ".")
}

func shortAddr(a string) string {
	if len(a) <= 18 {
		return a
	}
	return a[:10] + "..." + a[len(a)-6:]
}

func checkDiscordWebhook(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") || u.Fragment != "" {
		return fmt.Errorf("discord webhook must be an https URL")
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "discord.com", "discordapp.com", "ptb.discord.com", "canary.discord.com":
	default:
		return fmt.Errorf("discord webhook must point to discord.com")
	}
	if !reDiscordPath.MatchString(u.Path) {
		return fmt.Errorf("discord webhook path is not a webhook endpoint")
	}
	return nil
}

func checkWebhook(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("webhook must be an http or https URL")
	}
	if len(raw) > 1000 {
		return fmt.Errorf("webhook URL is too long")
	}
	return nil
}

// mask - keep the edges of a secret so the investigator recognizes it
func mask(secret string) string {
	if secret == "" {
		return ""
	}
	if len(secret) <= 10 {
		return "***"
	}
	return secret[:4] + "..." + secret[len(secret)-3:]
}

// maskURL - a webhook URL is a credential: show the host and a hint of the tail
func maskURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "***"
	}
	tail := raw
	if len(tail) > 4 {
		tail = tail[len(tail)-4:]
	}
	return u.Scheme + "://" + u.Host + "/..." + tail
}
