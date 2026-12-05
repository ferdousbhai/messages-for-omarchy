// Package github reads the owner's GitHub notifications through the `gh`
// command, with its sign-in: the threads they take part in (a mention, a
// review asked of them, an issue or pull request of theirs, one they are
// assigned or wrote in), each with its newest comment.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ErrNoGH is `gh` not being installed.
var ErrNoGH = errors.New("the GitHub command `gh` is not installed (package github-cli)")

// ErrSignedOut is `gh` having no sign-in.
var ErrSignedOut = errors.New("`gh` is not signed in to GitHub; run `gh auth login`")

// Client asks GitHub through `gh api`.
type Client struct {
	// Run runs gh with args and gives what it printed. A variable for
	// tests, which never run the real one.
	Run func(ctx context.Context, args ...string) ([]byte, error)
	// Cache is the file the threads' newest comments are kept in between
	// commands ("" keeps none).
	Cache string
}

// New is a client on the installed `gh`, with its cache in the user's
// cache directory.
func New() *Client {
	c := &Client{Run: run}
	if dir, err := os.UserCacheDir(); err == nil {
		c.Cache = filepath.Join(dir, "ghcli", "comments.json")
	}
	return c
}

func run(ctx context.Context, args ...string) ([]byte, error) {
	path, err := exec.LookPath("gh")
	if err != nil {
		return nil, ErrNoGH
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "NO_COLOR=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		said := strings.TrimSpace(stderr.String())
		if strings.Contains(said, "gh auth login") || strings.Contains(said, "HTTP 401") {
			return nil, ErrSignedOut
		}
		if said == "" {
			said = err.Error()
		}
		return nil, fmt.Errorf("gh: %s", lastLine(said))
	}
	return out, nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// Thread is one notification thread: an issue, a pull request, a
// discussion, a release, with what was last said in it.
type Thread struct {
	ID      string // the thread's, as the commands take it
	Title   string // the issue's or pull request's
	Repo    string // owner/name
	Kind    string // issue, pull_request, discussion, release, commit, …
	Number  string // the issue's or pull request's, "" for the rest
	Reason  string // mention, review_requested, author, assign, comment, …
	Unread  bool
	Updated time.Time
	URL     string // the page to open in a browser
	// The newest comment (or the issue's own text where nothing was
	// answered): who wrote it and what it says. Empty where GitHub gave
	// none.
	From   string
	FromMe bool
	Text   string
}

type apiThread struct {
	ID        string    `json:"id"`
	Unread    bool      `json:"unread"`
	Reason    string    `json:"reason"`
	UpdatedAt time.Time `json:"updated_at"`
	Subject   struct {
		Title            string `json:"title"`
		URL              string `json:"url"`
		LatestCommentURL string `json:"latest_comment_url"`
		Type             string `json:"type"`
	} `json:"subject"`
	Repository struct {
		FullName string `json:"full_name"`
		HTMLURL  string `json:"html_url"`
	} `json:"repository"`
}

type apiComment struct {
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
	User    struct {
		Login string `json:"login"`
	} `json:"user"`
	Author struct {
		Login string `json:"login"`
	} `json:"author"`
}

type cached struct {
	Updated time.Time `json:"updated"`
	From    string    `json:"from"`
	Text    string    `json:"text"`
	URL     string    `json:"url"`
}

// Login is the account `gh` is signed in as.
func (c *Client) Login(ctx context.Context) (string, error) {
	out, err := c.Run(ctx, "api", "user", "--jq", ".login")
	if err != nil {
		return "", err
	}
	login := strings.TrimSpace(string(out))
	if login == "" {
		return "", ErrSignedOut
	}
	return login, nil
}

// maxThreads is how many threads a listing holds: the ones written in last.
const maxThreads = 50

// maxText is how much of a comment is kept.
const maxText = 8000

// Threads is the notifications the account takes part in that are not
// marked done, read or not, the one written in last first, each with its
// newest comment. login is the account's, for telling its own comments.
func (c *Client) Threads(ctx context.Context, login string) ([]Thread, error) {
	out, err := c.Run(ctx, "api", "--method", "GET", "notifications",
		"-f", "participating=true", "-f", "all=true", "-f", fmt.Sprintf("per_page=%d", maxThreads))
	if err != nil {
		return nil, err
	}
	var listed []apiThread
	if err := json.Unmarshal(out, &listed); err != nil {
		return nil, fmt.Errorf("gh: an answer that could not be read: %w", err)
	}
	known := c.load()
	threads := make([]Thread, len(listed))
	var wg sync.WaitGroup
	var mu sync.Mutex
	limit := make(chan struct{}, 8)
	for i, t := range listed {
		threads[i] = Thread{
			ID: t.ID, Title: t.Subject.Title, Repo: t.Repository.FullName, Kind: kind(t.Subject.Type),
			Number: number(t.Subject.URL), Reason: t.Reason, Unread: t.Unread, Updated: t.UpdatedAt,
			URL: pageURL(t.Subject.URL, t.Subject.Type, t.Repository.HTMLURL),
		}
		from := t.Subject.LatestCommentURL
		if from == "" {
			from = t.Subject.URL
		}
		mu.Lock()
		k, ok := known[t.ID]
		mu.Unlock()
		if !ok || !k.Updated.Equal(t.UpdatedAt) {
			if from == "" {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				limit <- struct{}{}
				defer func() { <-limit }()
				// One that cannot be read (deleted, or a kind with no text) leaves the thread without.
				k = c.comment(ctx, from)
				k.Updated = t.UpdatedAt
				mu.Lock()
				known[t.ID] = k
				mu.Unlock()
				threads[i].fill(k, login)
			}()
			continue
		}
		threads[i].fill(k, login)
	}
	wg.Wait()
	// Only the threads still listed are kept.
	keep := make(map[string]cached, len(listed))
	for _, t := range listed {
		if k, ok := known[t.ID]; ok {
			keep[t.ID] = k
		}
	}
	c.save(keep)
	return threads, nil
}

func (t *Thread) fill(k cached, login string) {
	t.From, t.Text = k.From, k.Text
	t.FromMe = login != "" && strings.EqualFold(k.From, login)
	if k.URL != "" {
		t.URL = k.URL
	}
}

func (c *Client) comment(ctx context.Context, apiURL string) cached {
	out, err := c.Run(ctx, "api", apiURL)
	if err != nil {
		return cached{}
	}
	var m apiComment
	if json.Unmarshal(out, &m) != nil {
		return cached{}
	}
	from := m.User.Login
	if from == "" {
		from = m.Author.Login
	}
	text := strings.TrimSpace(strings.ReplaceAll(m.Body, "\r\n", "\n"))
	if len(text) > maxText {
		text = strings.ToValidUTF8(text[:maxText], "") + "…"
	}
	return cached{From: from, Text: text, URL: m.HTMLURL}
}

// MarkRead tells GitHub the thread was read, as opening it there does.
func (c *Client) MarkRead(ctx context.Context, id string) error {
	if !validID(id) {
		return fmt.Errorf("%q is not a notification's ID", id)
	}
	_, err := c.Run(ctx, "api", "--method", "PATCH", "notifications/threads/"+id)
	return err
}

// Done marks the thread done, which takes it out of the inbox on GitHub.
func (c *Client) Done(ctx context.Context, id string) error {
	if !validID(id) {
		return fmt.Errorf("%q is not a notification's ID", id)
	}
	_, err := c.Run(ctx, "api", "--method", "DELETE", "notifications/threads/"+id)
	return err
}

// validID keeps an ID from being anything but one: it becomes part of a path.
func validID(id string) bool {
	if id == "" || len(id) > 32 {
		return false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func kind(subject string) string {
	switch subject {
	case "PullRequest":
		return "pull_request"
	case "":
		return "notification"
	}
	var b strings.Builder
	for i, r := range subject {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// number is the issue's or pull request's number, from its address in the API.
func number(apiURL string) string {
	parts := strings.Split(apiURL, "/")
	if len(parts) < 2 {
		return ""
	}
	if p := parts[len(parts)-2]; p != "issues" && p != "pulls" {
		return ""
	}
	if n := parts[len(parts)-1]; validID(n) {
		return n
	}
	return ""
}

// pageURL is the page of a thread's subject, from its address in the API;
// the repository's page for a kind that has none there.
func pageURL(apiURL, subject, repo string) string {
	const api, web = "https://api.github.com/repos/", "https://github.com/"
	if rest, ok := strings.CutPrefix(apiURL, api); ok {
		parts := strings.Split(rest, "/")
		if len(parts) == 4 {
			switch parts[2] {
			case "issues":
				return web + rest
			case "pulls":
				return web + parts[0] + "/" + parts[1] + "/pull/" + parts[3]
			case "commits":
				return web + parts[0] + "/" + parts[1] + "/commit/" + parts[3]
			}
		}
	}
	if !strings.HasPrefix(repo, web) {
		return ""
	}
	switch subject {
	case "Discussion":
		return repo + "/discussions"
	case "Release":
		return repo + "/releases"
	case "CheckSuite":
		return repo + "/actions"
	}
	return repo
}

func (c *Client) load() map[string]cached {
	known := map[string]cached{}
	if c.Cache == "" {
		return known
	}
	if data, err := os.ReadFile(c.Cache); err == nil {
		if json.Unmarshal(data, &known) != nil {
			known = map[string]cached{}
		}
	}
	return known
}

func (c *Client) save(known map[string]cached) {
	if c.Cache == "" {
		return
	}
	data, err := json.Marshal(known)
	if err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(c.Cache), 0o700) != nil {
		return
	}
	// A file of its own, renamed into place: `chats` and `watch` both write it.
	tmp, err := os.CreateTemp(filepath.Dir(c.Cache), ".comments-*")
	if err != nil {
		return
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err != nil || cerr != nil || os.Rename(tmp.Name(), c.Cache) != nil {
		_ = os.Remove(tmp.Name())
	}
}
