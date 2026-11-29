package intel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/netx"
)

const (
	githubAPI        = "https://api.github.com"
	githubIssueLimit = 5
)

var (
	errGitHubWindow  = errors.New("only the five most recently updated GitHub issues were checked")
	errGitHubRecord  = errors.New("could not verify a public GitHub issue")
	githubRepository = regexp.MustCompile(`^https://api\.github\.com/repos/([a-zA-Z0-9][a-zA-Z0-9-]{0,38})/([a-zA-Z0-9_.-]{1,100})$`)
	githubHTTP       = &http.Client{
		Transport: netx.Transport(nil), Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
)

type githubIssueRef struct {
	ID         int64  `json:"id"`
	Number     int64  `json:"number"`
	Repository string `json:"repository_url"`
	URL        string `json:"url"`
}

func (ref githubIssueRef) endpoint() (string, bool) {
	repo := githubRepository.FindStringSubmatch(ref.Repository)
	if repo == nil || repo[2] == "." || repo[2] == ".." || ref.ID <= 0 || ref.Number <= 0 {
		return "", false
	}
	endpoint := githubAPI + "/repos/" + repo[1] + "/" + repo[2] + "/issues/" + strconv.FormatInt(ref.Number, 10)
	return endpoint, ref.URL == endpoint
}

// The address in a search hit may be stale or occur only in markdown markup.
// Verify it against the current issue's text-only representation.
func githubMentions(ctx context.Context, s subject) ([]Mention, error) {
	return githubIssues(ctx, s, githubHTTP)
}

func githubIssues(ctx context.Context, s subject, hc *http.Client) ([]Mention, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	q := url.Values{
		"q":        {strconv.Quote(s.addr) + " is:issue in:title,body"},
		"per_page": {strconv.Itoa(githubIssueLimit)}, "sort": {"updated"}, "order": {"desc"},
	}
	var hits struct {
		Total      *int             `json:"total_count"`
		Incomplete *bool            `json:"incomplete_results"`
		Items      []githubIssueRef `json:"items"`
	}
	if err := readGitHubRecord(ctx, hc, githubAPI+"/search/issues?"+q.Encode(), &hits); err != nil {
		return nil, err
	}
	if hits.Total == nil || *hits.Total < 0 || hits.Incomplete == nil || hits.Items == nil {
		return nil, errGitHubRecord
	}
	matcher := githubAddressPattern(s)
	expected := min(*hits.Total, githubIssueLimit)
	unverified := *hits.Incomplete || len(hits.Items) != expected
	var rows []Mention
	seen := make(map[int64]bool)
	for _, ref := range hits.Items[:min(len(hits.Items), githubIssueLimit)] {
		endpoint, ok := ref.endpoint()
		if !ok || seen[ref.ID] {
			unverified = true
			continue
		}
		seen[ref.ID] = true
		var issue struct {
			githubIssueRef
			Title       string           `json:"title"`
			BodyText    json.RawMessage  `json:"body_text"`
			PullRequest *json.RawMessage `json:"pull_request"`
		}
		err := readGitHubRecord(ctx, hc, endpoint, &issue)
		if err != nil {
			if ctx.Err() != nil || netx.Status(err) == http.StatusTooManyRequests || netx.Status(err) == http.StatusForbidden {
				return rows, err
			}
			unverified = true
			continue
		}
		if issue.githubIssueRef != ref || issue.PullRequest != nil || issue.Title == "" {
			unverified = true
			continue
		}
		var body string
		if json.Unmarshal(issue.BodyText, &body) != nil {
			unverified = true
			continue
		}
		// In titles GitHub returns the original input, not a rendered body.
		title := issue.Title
		if strings.ContainsAny(title, "<>") || strings.Contains(title, "](") || strings.Contains(title, "][") {
			title = ""
		}
		for _, text := range []string{title, body} {
			addr, excerpt := githubExcerpt(matcher, s, text)
			if addr == "" {
				continue
			}
			label := strings.TrimPrefix(ref.Repository, githubAPI+"/repos/") + "#" + strconv.FormatInt(ref.Number, 10)
			rows = append(rows, Mention{Kind: "mention", Label: label, Address: addr, Excerpt: excerpt, URL: endpoint})
			break
		}
	}
	if unverified {
		return rows, errGitHubRecord
	}
	if *hits.Total > githubIssueLimit {
		return rows, errGitHubWindow
	}
	return rows, nil
}

func readGitHubRecord(ctx context.Context, hc *http.Client, endpoint string, dest any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", netx.UserAgent)
	req.Header.Set("Accept", "application/vnd.github.text+json")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &netx.StatusError{Code: resp.StatusCode, Host: "api.github.com"}
	}
	const maxBytes = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > maxBytes {
		return fmt.Errorf("GitHub record exceeds %d bytes", maxBytes)
	}
	return json.Unmarshal(raw, dest)
}

func githubAddressPattern(s subject) *regexp.Regexp {
	pattern := regexp.QuoteMeta(s.addr)
	low := strings.ToLower(s.addr)
	if s.family == famEVM || (s.chain == "ton" && reTONRaw.MatchString(s.addr)) ||
		(s.chain == "bitcoin" && strings.HasPrefix(low, "bc1")) ||
		(s.chain == "litecoin" && strings.HasPrefix(low, "ltc1")) ||
		(s.chain == "bitcoin-cash" && !strings.HasPrefix(s.addr, "1") && !strings.HasPrefix(s.addr, "3")) {
		pattern = "(?i:" + pattern + ")"
	}
	return regexp.MustCompile(pattern)
}

func githubExcerpt(matcher *regexp.Regexp, s subject, text string) (string, string) {
	inWord := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || unicode.Is(unicode.Cf, r) || r == '_' ||
			(s.family == famTON && strings.ContainsRune("-+/", r))
	}
	for _, pos := range matcher.FindAllStringIndex(text, -1) {
		before, after := text[:pos[0]], text[pos[1]:]
		left, _ := utf8.DecodeLastRuneInString(before)
		right, _ := utf8.DecodeRuneInString(after)
		address := text[pos[0]:pos[1]]
		if left == '@' || inWord(left) || inWord(right) || chains.UserAddressOnNetwork(address, s.chain) == "" {
			continue
		}
		start, end := pos[0], pos[1]
		for i := 0; i < 48 && start > 0; i++ {
			_, size := utf8.DecodeLastRuneInString(text[:start])
			start -= size
		}
		for i := 0; i < 64 && end < len(text); i++ {
			_, size := utf8.DecodeRuneInString(text[end:])
			end += size
		}
		excerpt := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				return ' '
			}
			return r
		}, text[start:end])
		return address, strings.Join(strings.Fields(excerpt), " ")
	}
	return "", ""
}
