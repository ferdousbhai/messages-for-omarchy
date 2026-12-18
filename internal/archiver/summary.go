package archiver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
)

const (
	summariesFile    = "summaries.json"
	summariesVersion = 1
)

// ChatSummary is the stat-validated summary of one WhatsApp chat, used by
// `wacli chats` without reading every _chat.txt file.
type ChatSummary struct {
	Chat       archive.FileStamp `json:"chat"`
	Index      archive.FileStamp `json:"index"`
	Messages   int               `json:"messages"`
	LastTS     int64             `json:"last_ts,omitempty"`
	HasLast    bool              `json:"has_last,omitempty"`
	LastFrom   string            `json:"last_from,omitempty"`
	LastFromMe bool              `json:"last_from_me,omitempty"`
	LastKind   string            `json:"last_kind,omitempty"`
	LastText   string            `json:"last_text,omitempty"`
}

// LastTime is when the newest row of the chat was sent, or zero if empty.
func (s ChatSummary) LastTime() time.Time {
	if s.Messages <= 0 {
		return time.Time{}
	}
	return time.Unix(s.LastTS, 0)
}

// LastMessage returns the cached newest non-empty message fields for Listed.Newest.
func (s ChatSummary) LastMessage() (Message, bool) {
	if !s.HasLast {
		return Message{}, false
	}
	return Message{
		From:   s.LastFrom,
		FromMe: s.LastFromMe,
		Kind:   s.LastKind,
		Text:   s.LastText,
	}, true
}

type summaryFile struct {
	Version    int                    `json:"version"`
	DateFormat string                 `json:"date_format"`
	Chats      map[string]ChatSummary `json:"chats"`
}

// Summaries holds disposable per-chat summaries cached under .wacli/summaries.json.
type Summaries struct {
	ar      *archive.Archive
	path    string
	entries map[string]ChatSummary
	dirty   bool
}

// LoadSummaries reads .wacli/summaries.json for ar; missing, corrupt, or
// mismatched-version files start empty and rebuild transparently.
func LoadSummaries(ar *archive.Archive) *Summaries {
	path := filepath.Join(ar.Root(), ".wacli", summariesFile)
	s := &Summaries{ar: ar, path: path, entries: map[string]ChatSummary{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	var saved summaryFile
	if err := json.Unmarshal(data, &saved); err != nil {
		return s
	}
	if saved.Version != summariesVersion || saved.DateFormat != ar.DateFormat() || saved.Chats == nil {
		return s
	}
	s.entries = saved.Chats
	return s
}

// Get returns the validated summary for info, reading from in-memory loaded
// chats, from the stat-validated cache, from a tail ReadAt of _chat.txt, or
// falling back to a full chat load on mismatch.
func (s *Summaries) Get(info archive.ChatInfo) (ChatSummary, string, error) {
	if c, clean, ok := s.ar.ChatIfLoaded(info.JID); ok {
		dir := c.Dir()
		sum := summaryFromChat(c)
		if clean {
			if st, found, err := s.ar.StatChat(info.JID); err == nil && found && st.Usable {
				sum.Chat, sum.Index = st.Chat, st.Index
				if prev, had := s.entries[info.JID]; !had || prev != sum {
					s.entries[info.JID] = sum
					s.dirty = true
				}
			}
		}
		return sum, dir, nil
	}

	st, found, err := s.ar.StatChat(info.JID)
	if err != nil {
		return ChatSummary{}, "", err
	}
	if !found {
		return ChatSummary{}, "", os.ErrNotExist
	}
	if st.Usable {
		if cached, ok := s.entries[info.JID]; ok && cached.Chat == st.Chat && cached.Index == st.Index {
			return cached, st.Dir, nil
		}
		account := filepath.Base(s.ar.Root())
		lines, total, lastTS, used, err := s.ar.TailPage(info.JID, 0, 1, func(r archive.Row, e archive.Entry) bool {
			return buildMessage(st.Dir, account, info.JID, info.Name, r, e).Kind != ""
		})
		if err != nil {
			return ChatSummary{}, "", err
		}
		if used {
			sum := ChatSummary{
				Chat:     st.Chat,
				Index:    st.Index,
				Messages: total,
				LastTS:   lastTS,
			}
			if len(lines) > 0 {
				m := buildMessage(st.Dir, account, info.JID, info.Name, lines[0].Row, lines[0].Entry)
				sum.HasLast = true
				sum.LastFrom = strings.Clone(m.From)
				sum.LastFromMe = m.FromMe
				sum.LastKind = m.Kind
				sum.LastText = strings.Clone(m.Text)
			}
			s.entries[info.JID] = sum
			s.dirty = true
			return sum, st.Dir, nil
		}
	}

	c, err := s.ar.Chat(info.JID)
	if err != nil {
		return ChatSummary{}, "", err
	}
	dir := c.Dir()
	sum := summaryFromChat(c)
	c.Unload()
	if st.Usable {
		sum.Chat, sum.Index = st.Chat, st.Index
		s.entries[info.JID] = sum
		s.dirty = true
	}
	return sum, dir, nil
}

func summaryFromChat(c *archive.Chat) ChatSummary {
	sum := ChatSummary{Messages: c.Len()}
	if sum.Messages > 0 {
		if last, ok := c.At(sum.Messages - 1); ok {
			sum.LastTS = last.TS
		}
	}
	if m, ok := LastMessage(c); ok {
		sum.HasLast = true
		sum.LastFrom = strings.Clone(m.From)
		sum.LastFromMe = m.FromMe
		sum.LastKind = m.Kind
		sum.LastText = strings.Clone(m.Text)
	}
	return sum
}

// Save writes updated summaries back to .wacli/summaries.json (best-effort;
// never creates missing directories or fails read commands).
func (s *Summaries) Save() {
	known := map[string]bool{}
	for _, info := range s.ar.Chats() {
		known[info.JID] = true
	}
	for jid := range s.entries {
		if !known[jid] {
			delete(s.entries, jid)
			s.dirty = true
		}
	}
	if !s.dirty {
		return
	}
	metaDir := filepath.Dir(s.path)
	if fi, err := os.Stat(metaDir); err != nil || !fi.IsDir() {
		return
	}
	data, err := json.Marshal(summaryFile{
		Version:    summariesVersion,
		DateFormat: s.ar.DateFormat(),
		Chats:      s.entries,
	})
	if err != nil {
		return
	}
	tmpDir := ""
	if fi, err := os.Stat(s.ar.TmpDir()); err == nil && fi.IsDir() {
		tmpDir = s.ar.TmpDir()
	}
	if fsutil.WriteCacheFile(s.path, tmpDir, 0o600, append(data, '\n')) == nil {
		s.dirty = false
	}
}

// ChatMessagesPageFast returns the same page as ChatMessagesPage, preferring
// in-memory loaded chats or byte-offset ReadAt tail-reading before falling
// back to loading the entire _chat.txt file.
func ChatMessagesPageFast(ar *archive.Archive, jid string, before int64, limit int) ([]Message, error) {
	if c, _, ok := ar.ChatIfLoaded(jid); ok {
		return ChatMessagesPage(c, before, limit), nil
	}
	if before > 0 || limit > 0 {
		if info, ok := ar.Info(jid); ok {
			dir := filepath.Join(ar.Root(), info.Folder)
			account := filepath.Base(ar.Root())
			lines, _, _, used, err := ar.TailPage(jid, before, limit, func(r archive.Row, e archive.Entry) bool {
				return buildMessage(dir, account, jid, info.Name, r, e).Kind != ""
			})
			if err != nil {
				return nil, err
			}
			if used {
				out := make([]Message, len(lines))
				for i, l := range lines {
					out[i] = buildMessage(dir, account, jid, info.Name, l.Row, l.Entry)
				}
				return out, nil
			}
		}
	}
	c, err := ar.Chat(jid)
	if err != nil {
		return nil, err
	}
	defer c.Unload()
	return ChatMessagesPage(c, before, limit), nil
}
