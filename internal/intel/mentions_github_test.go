package intel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestGitHubVerifiesCurrentVisibleTextInTheSameIssue(t *testing.T) {
	const repo = githubAPI + "/repos/example/project"
	fixture := &fakeNet{routes: map[string]handler{}, hits: map[string]int{}}
	refs := make([]githubIssueRef, githubIssueLimit)
	for i := range refs {
		n := int64(i + 1)
		refs[i] = githubIssueRef{ID: 100 + n, Number: n, Repository: repo, URL: repo + "/issues/" + strconv.FormatInt(n, 10)}
	}
	const searchPath = "api.github.com/search/issues"
	fixture.set(searchPath, func(r *http.Request, _ []byte) (int, []byte) {
		query := r.URL.Query()
		if query.Get("q") != strconv.Quote(addrVitalik)+" is:issue in:title,body" ||
			query.Get("sort") != "updated" || query.Get("order") != "desc" || query.Get("per_page") != "5" {
			t.Errorf("unexpected GitHub query %s", r.URL.RawQuery)
		}
		b, _ := json.Marshal(map[string]any{"total_count": 7, "incomplete_results": false, "items": refs})
		return 200, b
	})
	for i, ref := range refs {
		entry := struct {
			githubIssueRef
			Title string `json:"title"`
			Text  string `json:"body_text"`
			Raw   string `json:"body"`
			User  string `json:"user"`
		}{ref, "Published note", "", "<!-- " + addrVitalik + " -->", addrVitalik}
		switch i {
		case 0:
			entry.Text = "Saved receipt for " + strings.ToLower(addrVitalik) + "."
		case 1:
			entry.Title = "[case](https://example.test/" + addrVitalik + ")"
		case 2:
			entry.Text = "Hash prefix " + addrVitalik + "0123"
		case 3:
			entry.Title = "Confirmation for " + addrVitalik
		case 4:
			entry.Text = "Issue edited since search"
		}
		b, _ := json.Marshal(entry)
		fixture.set(strings.TrimPrefix(ref.URL, "https://"), func(r *http.Request, _ []byte) (int, []byte) {
			if r.Header.Get("Accept") != "application/vnd.github.text+json" {
				t.Error("expected rendered plain text")
			}
			return 200, b
		})
	}
	read := func() ([]Mention, error) {
		return githubIssues(context.Background(), classify("ethereum", addrVitalik), &http.Client{Transport: fixture})
	}
	rows, err := read()
	if !errors.Is(err, errGitHubWindow) || len(rows) != 2 || rows[0].URL != refs[0].URL || rows[1].URL != refs[3].URL {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	for _, row := range rows {
		if row.Kind != "mention" || !strings.Contains(row.Excerpt, row.Address) {
			t.Fatal(row)
		}
	}
	fixture.set(strings.TrimPrefix(refs[4].URL, "https://"), static([]byte(`{"id":888,"number":5,"title":"`+addrVitalik+`"}`)))
	rows, err = read()
	if !errors.Is(err, errGitHubRecord) || len(rows) != 2 {
		t.Fatalf("partial records lost: %+v %v", rows, err)
	}
}

func TestGitHubRejectsAmbiguousTokensAndURLs(t *testing.T) {
	// This 32-byte Solana key happens to begin with a Bitcoin witness prefix.
	key := "bc1" + strings.Repeat("A", 40)
	sol := subject{addr: key, family: famSolana, chain: "solana"}
	if hit, _ := githubExcerpt(githubAddressPattern(sol), sol, strings.ToLower(key)); hit != "" {
		t.Fatal("a different Solana key matched the document")
	}
	if hit, _ := githubExcerpt(githubAddressPattern(sol), sol, key); hit != key {
		t.Fatal("exact Solana key omitted from the document")
	}
	raw := classify("solana", addrSolana)
	matcher := githubAddressPattern(raw)
	for _, invalid := range []string{strings.ToLower(raw.addr), "α" + raw.addr, "@" + raw.addr, raw.addr + "_suffix", raw.addr + "1"} {
		if addr, _ := githubExcerpt(matcher, raw, invalid); addr != "" {
			t.Errorf("matched %q", invalid)
		}
	}
	if addr, _ := githubExcerpt(matcher, raw, "(wallet: "+raw.addr+")"); addr != raw.addr {
		t.Fatal("visible base58 address missed")
	}
	for _, repo := range []string{githubAPI + "/repos/org/..", githubAPI + "/repos/org/%2F", githubAPI + ".example/repos/org/repo", "https://github.com/x/y"} {
		ref := githubIssueRef{ID: 7, Number: 3, Repository: repo, URL: repo + "/issues/3"}
		if _, ok := ref.endpoint(); ok {
			t.Errorf("accepted %q", repo)
		}
	}
	const repo = githubAPI + "/repos/org/repo"
	ref := githubIssueRef{ID: 7, Number: 3, Repository: repo, URL: repo + "/issues/4"}
	if _, ok := ref.endpoint(); ok {
		t.Fatal("issue number mismatch")
	}
}
