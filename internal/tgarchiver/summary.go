package tgarchiver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

const (
	summariesFile    = "summaries.json"
	summariesVersion = 1
)

// ChatSummary is the stat-validated summary of one Telegram chat cached under
// .tgcli/summaries.json so `tgcli chats` and `tgcli search` avoid opening every
// chat's index and result.json.
type ChatSummary struct {
	File       tgexport.FileStamp `json:"file"`
	SelfID     int64              `json:"self_id"`
	Messages   int                `json:"messages"`
	HasLast    bool               `json:"has_last,omitempty"`
	LastAt     int64              `json:"last_at,omitempty"` // unix ms
	LastFrom   string             `json:"last_from,omitempty"`
	LastFromMe bool               `json:"last_from_me,omitempty"`
	LastKind   string             `json:"last_kind,omitempty"`
	LastText   string             `json:"last_text,omitempty"`
}

// LastTime is when the newest message was sent, or zero if empty.
func (s ChatSummary) LastTime() time.Time {
	if !s.HasLast {
		return time.Time{}
	}
	return time.UnixMilli(s.LastAt)
}

// LastMessage returns the cached newest message fields for watch.Listed.Newest.
func (s ChatSummary) LastMessage() (watch.Message, bool) {
	if !s.HasLast {
		return watch.Message{}, false
	}
	return watch.Message{
		At:     s.LastAt,
		From:   s.LastFrom,
		FromMe: s.LastFromMe,
		Kind:   s.LastKind,
		Text:   s.LastText,
	}, true
}

type summaryFile struct {
	Version int                             `json:"version"`
	Chats   map[tgexport.PeerID]ChatSummary `json:"chats"`
}

// Summaries holds disposable per-chat summaries cached under .tgcli/summaries.json.
type Summaries struct {
	store   *tgexport.Store
	self    int64
	path    string
	entries map[tgexport.PeerID]ChatSummary
	dirty   bool
}

// LoadSummaries reads .tgcli/summaries.json for store; missing, corrupt, or
// version-mismatched files start empty and rebuild transparently.
func LoadSummaries(store *tgexport.Store, self int64) *Summaries {
	path := filepath.Join(store.Root(), metaDir, summariesFile)
	s := &Summaries{store: store, self: self, path: path, entries: map[tgexport.PeerID]ChatSummary{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	var saved summaryFile
	if err := json.Unmarshal(data, &saved); err != nil {
		return s
	}
	if saved.Version != summariesVersion || saved.Chats == nil {
		return s
	}
	s.entries = saved.Chats
	return s
}

// Get returns the stat-validated summary for info, opening the chat only on
// cache miss or external file change.
func (s *Summaries) Get(info tgexport.ChatInfo) (ChatSummary, string, error) {
	dir, stamp, found, err := s.store.StatChat(info.Peer)
	if err != nil {
		return ChatSummary{}, "", err
	}
	if !found {
		return ChatSummary{}, "", os.ErrNotExist
	}
	if cached, ok := s.entries[info.Peer]; ok && cached.File == stamp && cached.SelfID == s.self {
		return cached, dir, nil
	}
	c, err := s.store.Chat(info.Peer)
	if err != nil {
		return ChatSummary{}, "", err
	}
	sum := ChatSummary{
		File:     c.Stamp(),
		SelfID:   s.self,
		Messages: c.Len(),
	}
	if last, ok := LastMessage(s.store, s.self, c); ok {
		sum.HasLast = true
		sum.LastAt = last.At
		sum.LastFrom = strings.Clone(last.From)
		sum.LastFromMe = last.FromMe
		sum.LastKind = last.Kind
		sum.LastText = strings.Clone(last.Text)
	}
	s.entries[info.Peer] = sum
	s.dirty = true
	return sum, c.Dir(), nil
}

// Save writes updated summaries back to .tgcli/summaries.json (best-effort;
// never creates missing directories or fails read commands).
func (s *Summaries) Save() {
	known := map[tgexport.PeerID]bool{}
	for _, info := range s.store.Chats() {
		known[info.Peer] = true
	}
	for peer := range s.entries {
		if !known[peer] {
			delete(s.entries, peer)
			s.dirty = true
		}
	}
	if !s.dirty {
		return
	}
	dir := filepath.Dir(s.path)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return
	}
	data, err := json.Marshal(summaryFile{Version: summariesVersion, Chats: s.entries})
	if err != nil {
		return
	}
	tmpDir := filepath.Join(dir, "tmp")
	if fi, err := os.Stat(tmpDir); err != nil || !fi.IsDir() {
		tmpDir = ""
	}
	if fsutil.WriteCacheFile(s.path, tmpDir, 0o600, append(data, '\n')) == nil {
		s.dirty = false
	}
}
