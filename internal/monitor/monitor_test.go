package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
)

const (
	subject = "0x098B716B8Aaf21512996dC57EB0615e2383E2f96"
	peerA   = "0x1111111111111111111111111111111111111111"
	peerB   = "0x2222222222222222222222222222222222222222"
)

// feed - scripted transfer source
type feed struct {
	mu   sync.Mutex
	list []chains.Transfer
	err  error
}

func (f *feed) fetch(_ context.Context, _, _ string, _ int) ([]chains.Transfer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]chains.Transfer(nil), f.list...), f.err
}

func (f *feed) push(t ...chains.Transfer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list = append(f.list, t...)
}

func out(tx string, amount float64, ts int64) chains.Transfer {
	return chains.Transfer{TxID: tx, Chain: "ethereum", From: strings.ToLower(subject), To: peerA, Amount: amount, Asset: "ETH", Timestamp: ts}
}

func in(tx string, amount float64, ts int64) chains.Transfer {
	return chains.Transfer{TxID: tx, Chain: "ethereum", From: peerB, To: strings.ToLower(subject), Amount: amount, Asset: "USDT", Timestamp: ts}
}

func open(t *testing.T, dir string, f *feed) *Service {
	t.Helper()
	s, err := Open(Options{
		Dir:   dir,
		Now:   func() time.Time { return time.Unix(1, 0) },
		Fetch: f.fetch,
		Label: func(_, addr string) (string, string) {
			if addr == peerA {
				return "Binance 14", "exchange"
			}
			return "", ""
		},
		Deliver: func(context.Context, Channels, Alert) []DeliveryError { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOverlappingPollAndRecreatedWatch(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	service, err := Open(Options{Fetch: func(ctx context.Context, chain, addr string, limit int) ([]chains.Transfer, error) {
		close(started)
		<-release
		return nil, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	watch, err := service.Add(subject, "", DirAny, 0, 120)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := service.PollNow(context.Background(), watch.ID); done <- err }()
	<-started
	_, busy := service.PollNow(context.Background(), watch.ID)
	if !errors.Is(busy, ErrPolling) {
		t.Errorf("overlapping check error: %v", busy)
	}
	if err := service.Remove(watch.ID); err != nil {
		t.Fatal(err)
	}
	_, err = service.Add(subject, "", DirAny, 0, 120)
	if err != nil {
		t.Fatal(err)
	}
	close(release)
	if err = <-done; !errors.Is(err, ErrNotFound) {
		t.Errorf("removed watch error: %v", err)
	}
	if service.List()[0].Primed {
		t.Error("old result primed the replacement watch")
	}
}

func TestFirstPollOnlyTakesBaseline(t *testing.T) {
	f := &feed{}
	f.push(out("0xa", 5, 100), in("0xb", 7, 110))
	s := open(t, "", f)
	w, err := s.Add(subject, "suspect", "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Poll(context.Background(), w.ID); len(got) != 0 {
		t.Fatalf("history raised %d alerts, want none", len(got))
	}
	f.push(out("0xc", 12.5, 200))
	got := s.Poll(context.Background(), w.ID)
	if len(got) != 1 {
		t.Fatalf("got %d alerts, want 1", len(got))
	}
	a := got[0]
	if a.Direction != DirOut || a.Counterparty != peerA || a.CounterpartyLabel != "Binance 14" ||
		a.CounterpartyCategory != "exchange" || a.Amount != 12.5 || a.Asset != "ETH" || a.Label != "suspect" {
		t.Errorf("unexpected alert: %+v", a)
	}
	if a.TxURL != "https://etherscan.io/tx/0xc" {
		t.Errorf("tx url %q", a.TxURL)
	}
	if again := s.Poll(context.Background(), w.ID); len(again) != 0 {
		t.Errorf("same transfer alerted twice")
	}
}

func TestInternalPaymentsWithEqualAmountsRemainDistinct(t *testing.T) {
	f := &feed{}
	s := open(t, "", f)
	w, _ := s.Add(subject, "", DirOut, 0, 120)
	s.Poll(context.Background(), w.ID)
	direct := out("0x1", 1, 20)
	direct.EventID = "native"
	first, second := direct, direct
	first.EventID, second.EventID = "trace:1", "trace:2"
	f.push(direct, first, second, first)
	if got := s.Poll(context.Background(), w.ID); len(got) != 3 {
		t.Fatalf("wanted 3 distinct payments, got %d", len(got))
	}
	if got := s.Poll(context.Background(), w.ID); len(got) != 0 {
		t.Fatal("repeat poll reported the same internal payments")
	}
}

func TestFilters(t *testing.T) {
	f := &feed{}
	s := open(t, "", f)
	w, _ := s.Add(subject, "", DirOut, 10, 0)
	s.Poll(context.Background(), w.ID) // baseline

	f.push(
		in("0x1", 500, 10), // wrong direction
		out("0x2", 3, 20),  // below the threshold
		out("0x3", 0, 30),  // zero value
		out("0x4", 42, 40), // passes
		out("0x5", 10, 50), // passes, boundary
		chains.Transfer{TxID: "0x6", Chain: "ethereum", From: peerA, To: peerB, Amount: 99, Asset: "ETH", Timestamp: 60}, // unrelated
	)
	got := s.Poll(context.Background(), w.ID)
	if len(got) != 2 || got[0].TxID != "0x4" || got[1].TxID != "0x5" {
		t.Fatalf("filters let through %+v", got)
	}
}

func TestTokenLogsDedupeAfterUpgrade(t *testing.T) {
	f := &feed{}
	s := open(t, "", f)
	w, err := s.Add(subject, "", DirIn, 0, 120)
	if err != nil {
		t.Fatal(err)
	}
	old := in("0x01", 7, 100)
	f.push(old)
	s.Poll(context.Background(), w.ID)
	old.EventID = "log:1"
	first := in("0x02", 7, 120)
	first.EventID = "log:2"
	second := first
	second.EventID = "log:3"
	f.list = []chains.Transfer{old, first, second, second}
	alerts := s.Poll(context.Background(), w.ID)
	if len(alerts) != 2 || alerts[0].EventID != first.EventID || alerts[1].EventID != second.EventID {
		t.Fatalf("distinct new logs after migration: %+v", alerts)
	}
	if got := s.Poll(context.Background(), w.ID); len(got) != 0 {
		t.Fatalf("replayed existing logs: %+v", got)
	}
}

func TestWatchMatchesAlternateAddressSpellings(t *testing.T) {
	for _, tc := range []struct{ chain, address, alternate string }{
		{"ton", "UQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAJKZ", "EQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAM9c"},
		{"bitcoin-cash", "qq0tsf7h36shzcvuty3y362wa7xh4w0pvuvzsfd4ht", "bitcoincash:qq0tsf7h36shzcvuty3y362wa7xh4w0pvuvzsfd4ht"},
	} {
		t.Run(tc.chain, func(t *testing.T) {
			f := &feed{}
			s := open(t, "", f)
			w, err := s.Add(tc.address, "original", DirIn, 0, 60)
			if err != nil {
				t.Fatal(err)
			}
			s.Poll(context.Background(), w.ID)
			f.push(chains.Transfer{TxID: "payment", Chain: tc.chain, From: "peer", To: chains.CanonicalAddress(tc.alternate), Amount: 1})
			if got := s.Poll(context.Background(), w.ID); len(got) != 1 {
				t.Fatalf("missed incoming payment to alternate spelling: %+v", got)
			}
			// A saved ID from an older release must continue to identify this watch.
			saved := s.watches[w.ID]
			delete(s.watches, w.ID)
			saved.ID = "older-id"
			s.watches[saved.ID] = saved
			w, err = s.Add(tc.alternate, "updated", DirIn, 0, 60)
			if err != nil || w.ID != "older-id" || len(s.List()) != 1 {
				t.Fatalf("added a duplicate watch: %+v (%v)", w, err)
			}
		})
	}
}

func TestFailedConfigurationWritesLeaveLastCommittedState(t *testing.T) {
	s := open(t, t.TempDir(), &feed{})
	w, err := s.Add(subject, "original", DirIn, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	// A regular file cannot be the parent directory of another state file.
	s.dir = filepath.Join(s.dir, "watchlist.json")
	replacement := "replacement"
	if _, err := s.Add(subject, replacement, "", 0, 0); err == nil {
		t.Fatal("expected replacement write error")
	}
	if _, err := s.Update(w.ID, Patch{Label: &replacement}); err == nil {
		t.Fatal("expected update write error")
	}
	if _, err := s.Add(peerB, replacement, "", 0, 0); err == nil {
		t.Fatal("expected insert write error")
	}
	if err := s.Remove(w.ID); err == nil {
		t.Fatal("expected remove write error")
	}
	if got := s.List(); len(got) != 1 || got[0].ID != w.ID || got[0].Label != w.Label {
		t.Fatalf("watchlist changed after failed writes: %+v", got)
	}
	webhook := "https://example.org/hook"
	if _, err := s.SetNotify(ChannelsPatch{Webhook: &webhook}); err == nil || s.Notify().Webhook {
		t.Fatal("unpersisted notification channel became active")
	}
}

func TestStateSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	f := &feed{}
	f.push(out("0xa", 1, 10))
	s := open(t, dir, f)
	w, _ := s.Add(subject, "persisted", "", 0, 120)
	s.Poll(context.Background(), w.ID)
	f.push(out("0xb", 2, 20))
	if n := len(s.Poll(context.Background(), w.ID)); n != 1 {
		t.Fatalf("got %d alerts before restart", n)
	}

	// movement that happens while the service is down must alert after the restart
	f.push(out("0xc", 3, 30))
	s2 := open(t, dir, f)
	list := s2.List()
	if len(list) != 1 || list[0].Label != "persisted" || list[0].Interval != 120 || !list[0].Primed {
		t.Fatalf("watchlist after restart: %+v", list)
	}
	if list[0].Seen != nil {
		t.Errorf("internal dedupe state leaked into the public view")
	}
	got := s2.Poll(context.Background(), w.ID)
	if len(got) != 1 || got[0].TxID != "0xc" {
		t.Fatalf("after restart got %+v, want only 0xc", got)
	}
	all := s2.Alerts("", 0)
	if len(all) != 2 || all[0].TxID != "0xc" || all[1].TxID != "0xb" {
		t.Fatalf("alert history after restart: %+v", all)
	}
	if newer := s2.Alerts(all[1].ID, 0); len(newer) != 1 || newer[0].TxID != "0xc" {
		t.Errorf("incremental read returned %+v", newer)
	}
}

func TestRecoveredHistoryUsesFirstSuccessfulBaselineAcrossRestarts(t *testing.T) {
	dir := t.TempDir()
	f := &feed{err: io.ErrUnexpectedEOF}
	s := open(t, dir, f)
	now := int64(30)
	clock := func() time.Time { return time.Unix(now, 0) }
	s.now = clock
	w, err := s.Add(subject, "", DirAny, 0, 60)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s.Poll(ctx, w.ID)
	if w := s.List()[0]; w.Primed || w.BaselineAt != 0 {
		t.Fatalf("failed read established a baseline: %+v", w)
	}
	now, f.err = 100, nil
	s.Poll(ctx, w.ID)
	now = 200
	s.Poll(ctx, w.ID)
	s = open(t, dir, f)
	s.now = clock
	if w := s.List()[0]; w.BaselineAt != 100 || w.LastCheck != 200 {
		t.Fatalf("baseline or last check lost on restart: %+v", w)
	}
	f.push(out("old", 1, 80), in("delayed", 2, 140), in("undated", 1, 0), out("same-second", 1, 100))
	got := s.Poll(ctx, w.ID)
	if len(got) != 2 || got[0].TxID != "same-second" || got[1].TxID != "delayed" {
		t.Fatalf("unexpected alerts from recovered history: %+v", got)
	}
	f.push(in("undated", 1, 150))
	if got := s.Poll(ctx, w.ID); len(got) != 1 || got[0].TxID != "undated" {
		t.Fatalf("timestamp resolution lost or duplicated an alert: %+v", got)
	}
}

func TestLegacyPrimedWatchUsesCreationTime(t *testing.T) {
	dir := t.TempDir()
	f := &feed{}
	s := open(t, dir, f)
	s.now = func() time.Time { return time.Unix(100, 0) }
	w, err := s.Add(subject, "", DirAny, 0, 60)
	if err != nil {
		t.Fatal(err)
	}
	// Older watch files had only the creation time and most recent check.
	legacy := s.watches[w.ID]
	legacy.Primed, legacy.LastCheck = true, 200
	if err := s.saveLocked(); err != nil {
		t.Fatal(err)
	}
	s = open(t, dir, f)
	s.now = func() time.Time { return time.Unix(210, 0) }
	f.push(out("before-creation", 1, 90), in("after-creation", 2, 150))
	got := s.Poll(context.Background(), w.ID)
	if len(got) != 1 || got[0].TxID != "after-creation" {
		t.Fatalf("legacy watch emitted unexpected alerts: %+v", got)
	}
	if saved := open(t, dir, f).List()[0]; saved.BaselineAt != 100 {
		t.Fatalf("migrated baseline: %d", saved.BaselineAt)
	}
}

func TestFetchFailureIsReported(t *testing.T) {
	f := &feed{err: io.ErrUnexpectedEOF}
	s := open(t, "", f)
	w, _ := s.Add(subject, "", "", 0, 0)
	s.Poll(context.Background(), w.ID)
	got := s.List()[0]
	if got.LastError == "" || got.Primed {
		t.Fatalf("failed poll must record the error and stay unprimed: %+v", got)
	}
	if st := s.Stats(); st.Failing != 1 {
		t.Errorf("stats %+v", st)
	}
}

func TestAddValidation(t *testing.T) {
	s := open(t, "", &feed{})
	if _, err := s.Add("not-an-address", "", "", 0, 0); err == nil {
		t.Error("garbage address accepted")
	}
	if _, err := s.Add(subject, "", "sideways", 0, 0); err == nil {
		t.Error("bad direction accepted")
	}
	// a wrong number is reported: replaced quietly it would leave a watch that
	// alerts on something else than was asked for
	for _, bad := range []struct {
		amount   float64
		interval int
	}{{-5, 60}, {math.NaN(), 60}, {math.Inf(1), 60}, {1, -60}} {
		if _, err := s.Add(subject, "", "", bad.amount, bad.interval); err == nil {
			t.Errorf("amount %v with interval %d accepted", bad.amount, bad.interval)
		}
	}
	if len(s.List()) != 0 {
		t.Fatalf("a rejected watch was stored: %+v", s.List())
	}
	w, err := s.Add(subject, "  multi\nline\tlabel  ", "IN", 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if w.Label != "multi line label" || w.Direction != DirIn || w.MinAmount != 0 || w.Interval != int(minInterval/time.Second) {
		t.Errorf("normalization failed: %+v", w)
	}
	again, _ := s.Add(strings.ToLower(subject), "renamed", "", 0, 0)
	if again.ID != w.ID || len(s.List()) != 1 {
		t.Errorf("same address in another case created a second watch")
	}
	// a patch with a wrong number changes nothing, not even its valid fields
	negative, label := -1.0, "must not stick"
	if _, err := s.Update(w.ID, Patch{MinAmount: &negative, Label: &label}); err == nil {
		t.Error("negative minimum amount accepted in a patch")
	}
	if got := s.List()[0]; got.Label != "renamed" || got.MinAmount != 0 {
		t.Errorf("a rejected patch left its mark: %+v", got)
	}
	paused := true
	if _, err := s.Update(w.ID, Patch{Paused: &paused}); err != nil {
		t.Fatal(err)
	}
	if len(s.due()) != 0 {
		t.Error("paused watch is due")
	}
	if err := s.Remove(w.ID); err != nil || len(s.List()) != 0 {
		t.Errorf("remove failed: %v", err)
	}
	if err := s.Remove(w.ID); err != ErrNotFound {
		t.Errorf("second remove returned %v", err)
	}
}

func TestSubscribeReceivesLiveAlerts(t *testing.T) {
	f := &feed{}
	s := open(t, "", f)
	w, _ := s.Add(subject, "", "", 0, 0)
	s.Poll(context.Background(), w.ID)
	ch, stop := s.Subscribe()
	defer stop()
	f.push(out("0xlive", 9, 99))
	s.Poll(context.Background(), w.ID)
	select {
	case a := <-ch:
		if a.TxID != "0xlive" {
			t.Errorf("stream delivered %+v", a)
		}
	case <-time.After(time.Second):
		t.Fatal("no alert on the live stream")
	}
}

func TestChannelValidationAndMasking(t *testing.T) {
	s := open(t, t.TempDir(), &feed{})
	str := func(v string) *string { return &v }

	bad := []ChannelsPatch{
		{TelegramToken: str("hello")},
		{TelegramChat: str("my chat")},
		{DiscordWebhook: str("https://evil.example/api/webhooks/123456789012345678/" + strings.Repeat("a", 60))},
		{DiscordWebhook: str("http://discord.com/api/webhooks/123456789012345678/" + strings.Repeat("a", 60))},
		{Webhook: str("ftp://host/x")},
	}
	for i, p := range bad {
		if _, err := s.SetNotify(p); err == nil {
			t.Errorf("bad patch %d accepted", i)
		}
	}

	token := "123456789:" + strings.Repeat("A", 35)
	hook := "https://discord.com/api/webhooks/123456789012345678/" + strings.Repeat("b", 68)
	v, err := s.SetNotify(ChannelsPatch{TelegramToken: str(token), TelegramChat: str("-1001234567890"), DiscordWebhook: str(hook)})
	if err != nil {
		t.Fatal(err)
	}
	if !v.Telegram || !v.Discord || v.Webhook {
		t.Errorf("flags wrong: %+v", v)
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), token) || strings.Contains(string(raw), strings.Repeat("b", 20)) {
		t.Errorf("secret leaked into the view: %s", raw)
	}
	// nil keeps, empty clears
	v, _ = s.SetNotify(ChannelsPatch{DiscordWebhook: str("")})
	if v.Discord || !v.Telegram {
		t.Errorf("clear semantics broken: %+v", v)
	}
}

func TestDeliveryPayloads(t *testing.T) {
	var mu sync.Mutex
	got := map[string]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		got[r.URL.Path] = body
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()
	old := telegramAPI
	telegramAPI = srv.URL
	defer func() { telegramAPI = old }()

	token := "123456789:" + strings.Repeat("A", 35)
	a := Alert{
		Direction: DirOut, Amount: 12.5, Asset: "ETH", ChainName: "Ethereum",
		Address: subject, Label: "<b>@everyone</b>", Counterparty: peerA,
		CounterpartyLabel: "Binance 14", CounterpartyCategory: "exchange",
		TxURL: "https://etherscan.io/tx/0xabc",
	}
	errs := Deliver(context.Background(), Channels{TelegramToken: token, TelegramChat: "42", Webhook: srv.URL + "/hook"}, a)
	if len(errs) != 0 {
		t.Fatalf("delivery failed: %+v", errs)
	}
	mu.Lock()
	defer mu.Unlock()
	tg := got["/bot"+token+"/sendMessage"]
	if tg == nil {
		t.Fatalf("telegram endpoint not called, paths: %v", got)
	}
	text, _ := tg["text"].(string)
	if !strings.Contains(text, "OUT 12.5 ETH - Ethereum") || !strings.Contains(text, "Binance 14 [exchange]") {
		t.Errorf("telegram text: %q", text)
	}
	if strings.Contains(text, "<b>@everyone</b>") {
		t.Errorf("label markup reached telegram unescaped: %q", text)
	}
	if hook := got["/hook"]; hook == nil || hook["source"] != "chainhound" {
		t.Errorf("webhook payload: %v", hook)
	}
	if d := discordText(a); strings.Contains(d, "@everyone") || !strings.Contains(d, "<https://etherscan.io/tx/0xabc>") {
		t.Errorf("discord text: %q", d)
	}
}

func TestDeliveryStatusBelongsToItsProfileAndDestination(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	service, err := Open(Options{Deliver: func(context.Context, Channels, Alert) []DeliveryError {
		close(started)
		<-release
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	hook := "https://one.example/test"
	if _, err := service.SetNotify(ChannelsPatch{Webhook: &hook}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = service.TestNotify(context.Background())
	}()
	<-started
	hook = "https://two.example/test"
	_, err = service.SetNotify(ChannelsPatch{Webhook: &hook})
	close(release)
	<-done
	if err != nil || len(service.Notify().LastOK) != 0 {
		t.Fatalf("a replaced destination inherited the earlier result: %v", err)
	}

	other := open(t, t.TempDir(), &feed{})
	if _, err := other.SetNotify(ChannelsPatch{Webhook: &hook}); err != nil {
		t.Fatal(err)
	}
	if _, err := other.TestNotify(context.Background()); err != nil {
		t.Fatal(err)
	}
	if other.Notify().LastOK[ChanWebhook] == 0 || len(service.Notify().LastOK) != 0 {
		t.Fatal("notification delivery state must belong to each profile")
	}
}

func TestWebhookFailureDoesNotRepeatTheAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, "internal-secret-banner")
	}))
	defer srv.Close()

	service, err := Open(Options{})
	if err != nil {
		t.Fatal(err)
	}
	hook := srv.URL + "/hook"
	if _, err := service.SetNotify(ChannelsPatch{Webhook: &hook}); err != nil {
		t.Fatal(err)
	}
	errs := service.deliverAndRecord(context.Background(), Channels{Webhook: hook}, Alert{Asset: "ETH"})
	if len(errs) != 1 || errs[0].Channel != ChanWebhook {
		t.Fatalf("expected one webhook failure, got %+v", errs)
	}
	if msg := errs[0].Err.Error(); strings.Contains(msg, "internal-secret-banner") || !strings.Contains(msg, "http 403") {
		t.Errorf("failure text: %q", msg)
	}
	recorded := service.Notify().LastError[ChanWebhook]
	if strings.Contains(recorded, "internal-secret-banner") || !strings.Contains(recorded, "http 403") {
		t.Errorf("recorded failure repeats the answer: %q", recorded)
	}

	// removing the channel removes its recorded outcome
	empty := ""
	if _, err := service.SetNotify(ChannelsPatch{Webhook: &empty}); err != nil {
		t.Fatal(err)
	}
	_, still := service.Notify().LastError[ChanWebhook]
	if still {
		t.Error("a removed channel keeps its last failure")
	}
}

// a poll that could not read every source still alerts on what it did see,
// and the watch says where it was blind instead of looking healthy
func TestPartialReadAlertsAndReportsTheGap(t *testing.T) {
	ctx := context.Background()
	f := &feed{}
	f.push(out("0xa", 1, 10))
	s := open(t, t.TempDir(), f)
	w, err := s.Add(subject, "", "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	s.Poll(ctx, w.ID) // complete baseline

	f.push(out("0xb", 2, 20))
	f.mu.Lock()
	f.err = &Partial{Transfers: append([]chains.Transfer(nil), f.list...), Detail: "1 of 3 history reads failed (bsc transfers)"}
	f.mu.Unlock()
	raised := s.Poll(ctx, w.ID)
	if len(raised) != 1 || raised[0].TxID != "0xb" {
		t.Fatalf("transfers that did arrive must alert, got %+v", raised)
	}
	got := s.List()[0]
	if got.LastError != "" || !strings.Contains(got.LastGap, "bsc transfers") {
		t.Fatalf("a partial read is a gap, not a failure: error %q gap %q", got.LastError, got.LastGap)
	}
	if st := s.Stats(); st.Partial != 1 || st.Failing != 0 {
		t.Errorf("stats %+v", st)
	}

	f.mu.Lock()
	f.err = nil
	f.mu.Unlock()
	s.Poll(ctx, w.ID)
	if gap := s.List()[0].LastGap; gap != "" {
		t.Errorf("a complete read must clear the gap, still %q", gap)
	}
}

func TestUnreadCountsOnlyUnrecoveredFailures(t *testing.T) {
	names, n := unread(chains.Coverage{Attempted: 5, Succeeded: 3, Failed: 3, Failures: []chains.ReadFailure{
		{Chain: "ethereum", Source: "token-transfers"},
		{Chain: "ethereum", Source: "token-transfers"},
		{Chain: "bsc", Source: "transfers", Recovered: true},
	}})
	if n != 2 || len(names) != 1 || names[0] != "ethereum token-transfers" {
		t.Errorf("unrecovered failures: %d %v", n, names)
	}
	if names, n = unread(chains.Coverage{Attempted: 2, Succeeded: 1, Failed: 1}); n != 1 || len(names) != 1 {
		t.Errorf("a failure without details still counts: %d %v", n, names)
	}
	// how deep old history goes does not blind a watcher that looks forward
	if _, n = unread(chains.Coverage{Attempted: 1, Succeeded: 1, Limits: []chains.ReadLimit{{Detail: "history depth"}}}); n != 0 {
		t.Errorf("a depth limit was counted as a gap: %d", n)
	}
}

func TestReaderThatBreaksDownIsOneFailedCheck(t *testing.T) {
	broken := true
	service, err := Open(Options{Fetch: func(context.Context, string, string, int) ([]chains.Transfer, error) {
		if broken {
			var page []chains.Transfer
			return page[:1], nil // a parser trusting the shape of a foreign document
		}
		return nil, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	watch, err := service.Add(subject, "", "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.PollNow(context.Background(), watch.ID); err != nil {
		t.Fatalf("a fault in the reader is a failed check, not a failed call: %v", err)
	}
	got := service.List()[0]
	if !strings.Contains(got.LastError, "internal fault") || got.LastCheck == 0 {
		t.Errorf("the watch must say that its check failed: %+v", got)
	}
	// the watch is not left marked as busy: the next check runs
	broken = false
	if _, err := service.PollNow(context.Background(), watch.ID); err != nil {
		t.Fatalf("the watch stayed locked after a fault: %v", err)
	}
	if got := service.List()[0]; got.LastError != "" {
		t.Errorf("a healthy check must clear the error: %+v", got)
	}
}

func TestNotificationRequiresConfiguredEndpointResponse(t *testing.T) {
	var followups int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/notification" {
			http.Redirect(w, r, "/other", http.StatusSeeOther)
			return
		}
		followups++
	}))
	defer server.Close()
	err := sendWebhook(context.Background(), server.URL+"/notification", Alert{})
	if err == nil || !strings.Contains(err.Error(), "303") || followups != 0 {
		t.Fatalf("unexpected notification result: %v, followups %d", err, followups)
	}
}

func TestTelegramFailureKeepsCredentialsPrivate(t *testing.T) {
	const token = "synthetic-placeholder"
	for _, status := range []int{http.StatusOK, http.StatusBadRequest} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			io.WriteString(w, `{"ok":false,"description":"synthetic-placeholder"}`)
		}))
		old := telegramAPI
		telegramAPI = server.URL
		err := sendTelegram(context.Background(), token, "1000", Alert{})
		telegramAPI = old
		server.Close()
		if err == nil || strings.Contains(err.Error(), token) {
			t.Fatalf("unexpected diagnostic for status %d", status)
		}
	}
}
