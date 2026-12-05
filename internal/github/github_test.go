package github

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fake answers `gh api` from made-up data and records what was asked.
type fake struct {
	mu    sync.Mutex
	asked []string
	list  string
	pages map[string]string
}

func (f *fake) run(_ context.Context, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, strings.Join(args, " "))
	switch {
	case len(args) > 3 && args[3] == "notifications":
		return []byte(f.list), nil
	case len(args) == 2:
		if page, ok := f.pages[args[1]]; ok {
			return []byte(page), nil
		}
		return nil, fmt.Errorf("gh: HTTP 404")
	}
	return nil, nil
}

const listed = `[
 {"id":"101","unread":true,"reason":"mention","updated_at":"2026-03-01T10:00:00Z",
  "subject":{"title":"Tide table is off by an hour","url":"https://api.github.com/repos/harbour/tides/issues/7",
   "latest_comment_url":"https://api.github.com/repos/harbour/tides/issues/comments/900","type":"Issue"},
  "repository":{"full_name":"harbour/tides","html_url":"https://github.com/harbour/tides"}},
 {"id":"102","unread":false,"reason":"review_requested","updated_at":"2026-02-28T09:00:00Z",
  "subject":{"title":"Add the spring tides","url":"https://api.github.com/repos/harbour/tides/pulls/9",
   "latest_comment_url":"https://api.github.com/repos/harbour/tides/pulls/9","type":"PullRequest"},
  "repository":{"full_name":"harbour/tides","html_url":"https://github.com/harbour/tides"}},
 {"id":"103","unread":true,"reason":"author","updated_at":"2026-02-27T09:00:00Z",
  "subject":{"title":"Which harbour next?","url":null,"latest_comment_url":null,"type":"Discussion"},
  "repository":{"full_name":"harbour/tides","html_url":"https://github.com/harbour/tides"}}
]`

func TestThreadsCarryTheirNewestComment(t *testing.T) {
	f := &fake{list: listed, pages: map[string]string{
		"https://api.github.com/repos/harbour/tides/issues/comments/900": `{"body":"@sam it is, since the clocks changed\r\nsee the log","html_url":"https://github.com/harbour/tides/issues/7#issuecomment-900","user":{"login":"maya"}}`,
		"https://api.github.com/repos/harbour/tides/pulls/9":             `{"body":"Springs for March","html_url":"https://github.com/harbour/tides/pull/9","user":{"login":"Sam"}}`,
	}}
	c := &Client{Run: f.run, Cache: filepath.Join(t.TempDir(), "ghcli", "comments.json")}
	got, err := c.Threads(context.Background(), "sam")
	if err != nil || len(got) != 3 {
		t.Fatalf("threads: %v, %+v", err, got)
	}
	issue, pull, talk := got[0], got[1], got[2]
	if issue.ID != "101" || issue.Kind != "issue" || issue.Number != "7" || issue.Repo != "harbour/tides" || !issue.Unread || issue.Reason != "mention" ||
		issue.From != "maya" || issue.FromMe || issue.Text != "@sam it is, since the clocks changed\nsee the log" ||
		issue.URL != "https://github.com/harbour/tides/issues/7#issuecomment-900" {
		t.Fatalf("the issue: %+v", issue)
	}
	// A pull request nobody answered: its own text, by its author, who is the account.
	if pull.Kind != "pull_request" || pull.Number != "9" || pull.Unread || !pull.FromMe || pull.Text != "Springs for March" || pull.URL != "https://github.com/harbour/tides/pull/9" {
		t.Fatalf("the pull request: %+v", pull)
	}
	// A discussion has no address in the API: no words, and its repository's discussions to open.
	if talk.Kind != "discussion" || talk.Text != "" || talk.From != "" || talk.URL != "https://github.com/harbour/tides/discussions" {
		t.Fatalf("the discussion: %+v", talk)
	}
	if !strings.Contains(f.asked[0], "participating=true") || !strings.Contains(f.asked[0], "--method GET") {
		t.Fatalf("asked for %q", f.asked[0])
	}
	// Listed again unchanged, the comments are not asked for twice.
	before := len(f.asked)
	again, err := c.Threads(context.Background(), "sam")
	if err != nil || len(f.asked) != before+1 || again[0].Text != issue.Text || again[0].URL != issue.URL {
		t.Fatalf("second listing asked %v, gave %+v (%v)", f.asked[before:], again[0], err)
	}
}

func TestOnlyANotificationsIDIsSent(t *testing.T) {
	f := &fake{}
	c := &Client{Run: f.run}
	for _, bad := range []string{"", "12/../../user", "abc", "1 2", strings.Repeat("9", 40)} {
		if c.MarkRead(context.Background(), bad) == nil || c.Done(context.Background(), bad) == nil {
			t.Fatalf("%q was taken for an ID", bad)
		}
	}
	if len(f.asked) != 0 {
		t.Fatalf("asked %v", f.asked)
	}
	if err := c.MarkRead(context.Background(), "101"); err != nil {
		t.Fatal(err)
	}
	if err := c.Done(context.Background(), "101"); err != nil {
		t.Fatal(err)
	}
	want := []string{"api --method PATCH notifications/threads/101", "api --method DELETE notifications/threads/101"}
	if strings.Join(f.asked, "|") != strings.Join(want, "|") {
		t.Fatalf("asked %v", f.asked)
	}
}

func TestPagesOfSubjects(t *testing.T) {
	const repo = "https://github.com/harbour/tides"
	for _, c := range []struct{ api, subject, want string }{
		{"https://api.github.com/repos/harbour/tides/commits/abc123", "Commit", repo + "/commit/abc123"},
		{"https://api.github.com/repos/harbour/tides/releases/55", "Release", repo + "/releases"},
		{"", "CheckSuite", repo + "/actions"},
		{"", "RepositoryInvitation", repo},
	} {
		if got := pageURL(c.api, c.subject, repo); got != c.want {
			t.Errorf("%s %q: %q, want %q", c.subject, c.api, got, c.want)
		}
	}
	if got := pageURL("", "Issue", "https://elsewhere.example/x"); got != "" {
		t.Errorf("a page that is not GitHub's: %q", got)
	}
	if kind("RepositoryVulnerabilityAlert") != "repository_vulnerability_alert" || kind("") != "notification" {
		t.Error("kinds")
	}
}
