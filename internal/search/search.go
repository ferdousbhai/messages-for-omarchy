// Package search is the `search` command every tool has: it reads the saved
// chats and nothing else (no connection, nothing marked read), a chat at a
// time, newest chat first, and stops once the hits it has are newer than
// everything in the chats left.
package search

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// Query is what a message must be to be a hit. Words are compared without
// regard to case.
type Query struct {
	Words  []string // every one is in the text
	Exact  string   // this phrase is in the text
	Any    []string // at least one is in the text
	None   []string // none is in the text
	From   string   // its sender's name or number has this; "me" is the account itself
	Since  int64    // sent at or after (unix ms); 0 for no bound
	Before int64    // sent at or before (unix ms); 0 for no bound

	fromDigits string // precomputed by normal() when From looks like a phone number
}

func lower(words []string) []string {
	out := make([]string, 0, len(words))
	for _, w := range words {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" {
			out = append(out, w)
		}
	}
	return out
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s)
}

// normal is q ready to match with.
func (q Query) normal() Query {
	q.Words, q.Any, q.None = lower(q.Words), lower(q.Any), lower(q.None)
	q.Exact, q.From = strings.ToLower(q.Exact), strings.ToLower(strings.TrimSpace(q.From))
	q.fromDigits = ""
	if q.From != "" && q.From != "me" && strings.Trim(q.From, "+0123456789 -()") == "" {
		if n := digits(q.From); len(n) >= 5 {
			q.fromDigits = n
		}
	}
	return q
}

// Match reports whether m is a hit of q (which normal made). Only what
// someone wrote is: a text, or a file with or without a caption.
func (q Query) Match(m watch.Message) bool {
	if m.Kind != "text" && m.Kind != "media" {
		return false
	}
	if q.Since > 0 && m.At < q.Since || q.Before > 0 && m.At > q.Before {
		return false
	}
	if q.From != "" && !q.from(m) {
		return false
	}
	if len(q.Words) == 0 && q.Exact == "" && len(q.Any) == 0 && len(q.None) == 0 {
		return true
	}
	text := strings.ToLower(m.Text)
	for _, w := range q.Words {
		if !strings.Contains(text, w) {
			return false
		}
	}
	if q.Exact != "" && !strings.Contains(text, q.Exact) {
		return false
	}
	if len(q.Any) > 0 && !slices.ContainsFunc(q.Any, func(w string) bool { return strings.Contains(text, w) }) {
		return false
	}
	return !slices.ContainsFunc(q.None, func(w string) bool { return strings.Contains(text, w) })
}

// Maybe is a quick look at a message as its file holds it, JSON, before it
// is read: false says it is surely no hit of q (which normal made), because
// a word that must be in its text is nowhere in it. Only words of plain
// letters and digits are looked for, which JSON writes as they are, and a
// text the file holds in parts (Telegram's, where some of it is bold or a
// link) is never ruled out: a word may run across two parts.
func (q Query) Maybe(raw []byte) bool {
	if bytes.Contains(raw, []byte(`"text": [`)) || bytes.Contains(raw, []byte(`"text":[`)) {
		return true
	}
	for _, w := range q.Words {
		if simple(w) && !containsFold(raw, w) {
			return false
		}
	}
	if q.Exact != "" && simple(q.Exact) && !containsFold(raw, q.Exact) {
		return false
	}
	if len(q.Any) > 0 && !slices.ContainsFunc(q.Any, func(w string) bool { return !simple(w) || containsFold(raw, w) }) {
		return false
	}
	return true
}

// simple reports whether s is lower-case letters, digits and spaces of
// ASCII alone.
func simple(s string) bool {
	return strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789 ") == ""
}

// containsFold reports whether raw has word (simple) in it, in any case.
func containsFold(raw []byte, word string) bool {
	if word == "" {
		return true
	}
	first := [2]byte{word[0], word[0]}
	if first[0] >= 'a' && first[0] <= 'z' {
		first[1] -= 'a' - 'A'
	}
	for i := 0; i+len(word) <= len(raw); i++ {
		if raw[i] != first[0] && raw[i] != first[1] {
			continue
		}
		j := 1
		for ; j < len(word); j++ {
			c := raw[i+j]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != word[j] {
				break
			}
		}
		if j == len(word) {
			return true
		}
	}
	return false
}

func (q Query) from(m watch.Message) bool {
	if q.From == "me" {
		return m.FromMe
	}
	if strings.Contains(strings.ToLower(m.From), q.From) {
		return true
	}
	// A number, however it is written: the sender's, or in a chat with one
	// person the chat's own.
	if q.fromDigits == "" {
		return false
	}
	return strings.Contains(digits(m.From), q.fromDigits) ||
		!m.FromMe && !strings.Contains(m.Thread, "@g.us") && strings.Contains(digits(m.Thread), q.fromDigits)
}

// Chat is one place to look: a saved chat, or a file that holds several.
type Chat struct {
	// Last is when its newest message was sent (unix ms), so that a chat
	// older than the hits there are need not be read; 0 where that is not
	// known without reading it.
	Last int64
	// Each calls yield with its messages, in any order, until yield
	// returns false.
	Each func(yield func(watch.Message) bool) error
	// NewestFirst says Each yields them newest first: once the chat has
	// given as many hits as are wanted, the rest of it is not read.
	NewestFirst bool
}

// Run is the newest limit hits of q in chats (all of them for limit 0),
// newest first, and whether there are, or may be, more.
func Run(chats []Chat, q Query, limit int) (hits []watch.Message, more bool, err error) {
	q = q.normal()
	// Newest chat first; the ones whose newest is unknown before them all.
	slices.SortStableFunc(chats, func(a, b Chat) int {
		switch {
		case a.Last == b.Last:
			return 0
		case a.Last == 0 || b.Last != 0 && a.Last > b.Last:
			return -1
		}
		return 1
	})
	newestFirst := func(a, b watch.Message) int { return cmp.Compare(b.At, a.At) }
	cut := func() {
		slices.SortStableFunc(hits, newestFirst)
		if limit > 0 && len(hits) > limit {
			hits, more = hits[:limit], true
		}
	}
	for _, c := range chats {
		var floor int64
		if limit > 0 && len(hits) >= limit {
			cut()
			floor = hits[limit-1].At
		}
		if c.Last != 0 {
			if q.Since > 0 && c.Last < q.Since {
				break // and so is every chat after it
			}
			if floor > 0 && c.Last < floor {
				more = true // maybe: the rest was not read
				break
			}
		}
		own := 0 // hits of this chat
		err := c.Each(func(m watch.Message) bool {
			if c.NewestFirst {
				if q.Since > 0 && m.At < q.Since {
					return false // and so is the rest of it
				}
				if floor > 0 && m.At < floor {
					more = true // maybe: the rest was not read
					return false
				}
			}
			if q.Match(m) {
				hits = append(hits, m)
				if own++; limit > 0 && own >= limit && c.NewestFirst {
					more = true // maybe: the rest was not read
					return false
				}
				if limit > 0 && len(hits) >= 4*limit+64 {
					cut()
					floor = hits[limit-1].At
				}
			}
			return true
		})
		if err != nil {
			return nil, false, err
		}
	}
	cut()
	return hits, more, nil
}

// ParseTime is a time a flag gave, as unix ms: a day (2026-11-30, in the
// computer's time zone: its start), an RFC 3339 time, or unix ms as
// `messages --before` takes them.
func ParseTime(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		return n, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t.UnixMilli(), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UnixMilli(), nil
	}
	return 0, out.WithHint(
		out.Usage(fmt.Errorf("%q is not a time: use YYYY-MM-DD, RFC 3339 (2026-11-30T14:00:00Z) or unix milliseconds", s)),
		"Try: --since 2026-11-30 (or unix ms like 1700000000000)",
	)
}

// Command is a tool's `search` command.
type Command struct {
	Tool   string // "wacli"
	Source string // "whatsapp": what `watch` and `messages` name the messenger
	// Chats is where to look: the one saved chat that chat names, or for ""
	// every chat of the accounts --account names. maybe is Query.Maybe, for
	// a tool that can leave a message unread by it. Its second answer is
	// called when the search is over.
	Chats func(chat string, maybe func(raw []byte) bool) ([]Chat, func(), error)
	JSON  *bool     // the result is for a program
	Mode  *out.Mode // how it is written then
	Out   io.Writer
}

// Cmd is the command. The tool adds its own --account to it.
func (c Command) Cmd() *subcmd.Command {
	var q Query
	var anyOf, noneOf, since, before, chat string
	var limit int
	var all bool
	cmd := &subcmd.Command{
		Use:   "search [words]",
		Short: "Search the saved messages of every chat, newest first",
		Long: `Searches the messages saved in the folders: every chat of every account, or
one chat (--chat), one account (--account). Every word given must be in a
message's text, in any order and any case; --exact, --any and --none refine
that, and --from, --since and --before narrow it without any words at all.
The newest hits come first, 25 unless --limit or --all says otherwise.

It reads the folders and nothing else: no connection, it works whether or
not the sync is running, and nothing is marked read. Each hit is the object
` + "`" + c.Tool + ` watch` + "`" + ` prints for a message (with --json, or when piped): its thread,
account and at are what ` + "`" + c.Tool + ` messages --chat <thread> --account <account>
--before <at>` + "`" + ` takes to show what was said around it.

--since and --before take a day (2026-11-30, from its start, so --before a
day leaves that day out), an RFC 3339 time, or unix milliseconds as
` + "`messages --before`" + ` does; a message sent at that very time is in.`,
		RunE: func(_ *subcmd.Command, args []string) error {
			for _, a := range args {
				q.Words = append(q.Words, strings.Fields(a)...)
			}
			q.Any, q.None = strings.Fields(anyOf), strings.Fields(noneOf)
			if len(q.Words) == 0 && strings.TrimSpace(q.Exact) == "" && len(q.Any) == 0 && len(q.None) == 0 &&
				strings.TrimSpace(q.From) == "" && strings.TrimSpace(chat) == "" &&
				strings.TrimSpace(since) == "" && strings.TrimSpace(before) == "" {
				return out.WithHint(
					out.Usage(errors.New("search needs words or at least one filter (--exact, --any, --none, --from, --chat, --since, --before)")),
					fmt.Sprintf("Try: %s search <words> (or %s search --from <name>)", c.Tool, c.Tool),
				)
			}
			var err error
			if since != "" {
				if q.Since, err = ParseTime(since); err != nil {
					return err
				}
			}
			if before != "" {
				if q.Before, err = ParseTime(before); err != nil {
					return err
				}
				if _, day := time.ParseInLocation("2006-01-02", strings.TrimSpace(before), time.Local); day == nil {
					q.Before-- // before a day: not the day itself
				}
			}
			if !all && limit < 1 {
				return out.WithHint(
					out.Usage(errors.New("--limit is a number of messages, 1 or more (--all for every hit)")),
					fmt.Sprintf("Try: %s search <words> --limit 25 (or --all)", c.Tool),
				)
			}
			if all {
				limit = 0
			}
			chats, done, err := c.Chats(chat, q.normal().Maybe)
			if err != nil {
				return err
			}
			hits, more, err := Run(chats, q, limit)
			done()
			if err != nil {
				return err
			}
			sources.Hits(c.Tool, hits)
			if *c.JSON {
				return c.Mode.Write(c.Out, c.result(hits, more, limit))
			}
			return c.print(hits, more)
		},
	}
	cmd.Flags().StringVar(&q.Exact, "exact", "", "an exact phrase that must be in the text")
	cmd.Flags().StringVar(&anyOf, "any", "", "words of which at least one must be in the text")
	cmd.Flags().StringVar(&noneOf, "none", "", "words that must not be in the text")
	cmd.Flags().StringVar(&q.From, "from", "", "only messages from this sender: a name or part of one, a number, or me")
	cmd.Flags().StringVar(&chat, "chat", "", "only this chat, named as "+c.Tool+" messages --chat takes it")
	cmd.Flags().StringVar(&since, "since", "", "only messages sent at or after this time (YYYY-MM-DD, RFC 3339 or unix ms)")
	cmd.Flags().StringVar(&before, "before", "", "only messages sent before this day, or at or before this time (RFC 3339 or unix ms)")
	cmd.Flags().IntVar(&limit, "limit", 25, "how many hits at most")
	cmd.Flags().BoolVar(&all, "all", false, "every hit, whatever --limit says")
	return cmd
}

func (c Command) result(hits []watch.Message, more bool, limit int) out.Result {
	lines := make([]watch.Line, len(hits))
	for i, m := range hits {
		lines[i] = watch.Line{Source: c.Source, Message: m}
	}
	r := out.Result{Data: lines, Summary: out.Plural(len(hits), "message"), Meta: map[string]any{"more": more, "limit": limit}}
	if len(hits) == 0 {
		return r
	}
	last := hits[len(hits)-1]
	r.Breadcrumbs = []out.Crumb{{
		Action:      "around",
		Command:     fmt.Sprintf("%s messages --chat <thread> --account <account> --before <at>", c.Tool),
		Description: "What was said up to a hit, in its chat",
	}}
	if more {
		r.Summary += ", and there may be more"
		r.Breadcrumbs = append(r.Breadcrumbs, out.Crumb{
			Action:      "more",
			Command:     fmt.Sprintf("%s search <the same words and flags> --before %d", c.Tool, last.At),
			Description: "The hits before these (one sent at that very time comes again); --all gives every hit at once",
		})
	}
	return r
}

// print writes the hits for a person: who and where and when, how to find
// it again, and what it says.
func (c Command) print(hits []watch.Message, more bool) error {
	w := c.Out
	if len(hits) == 0 {
		_, err := fmt.Fprintln(w, "No matches (0).")
		return err
	}
	for _, m := range hits {
		who := out.SanitizeHuman(m.Chat)
		if m.From != "" && m.From != m.Chat {
			who += " · " + out.SanitizeHuman(m.From)
		}
		where := fmt.Sprintf("%s  %s  %s  at %d", time.UnixMilli(m.At).Format("2006-01-02 15:04"), out.SanitizeHuman(m.Account), out.SanitizeHuman(m.Thread), m.At)
		text := out.SanitizeHuman(m.Text)
		if r := []rune(text); len(r) > 400 {
			text = string(r[:400]) + "…"
		}
		media := out.SanitizeHuman(m.Media)
		switch {
		case media != "" && text != "":
			text = media + "  " + text
		case media != "":
			text = media
		case text == "":
			text = "(media not saved)"
		}
		if _, err := fmt.Fprintf(w, "%s  %s\n  %s\n", out.Bold(w, who), out.Dim(w, where), text); err != nil {
			return err
		}
	}
	tail := out.Plural(len(hits), "message") + ". Around one: " + c.Tool + " messages --chat <id> --account <account> --before <at>"
	if more {
		tail = fmt.Sprintf("%s, and there may be more: --all, or --before %d. Around one: %s messages --chat <id> --account <account> --before <at>",
			out.Plural(len(hits), "message"), hits[len(hits)-1].At, c.Tool)
	}
	_, err := fmt.Fprintln(w, out.Dim(w, tail))
	return err
}
