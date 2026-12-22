package sigexport

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
)

const (
	// ChatsDir holds the strictly key-free per-chat readable text mirrors
	// under an account folder: <accountDir>/chats/<safe-chat>/_chat.txt.
	ChatsDir = "chats"
	// ChatMirrorFile is the readable text file inside each chat mirror folder.
	ChatMirrorFile = "_chat.txt"

	mirrorDateFormat   = "2006-01-02, 15:04:05"
	mirrorMaxNameBytes = 180
)

// RecipientName returns the display name of a recipient from allowlisted human
// fields only. It never accesses key material (profileKey, identityKey,
// masterKey, inviteLinkPassword, etc.).
func RecipientName(r *backuppb.Recipient) string {
	join := func(parts ...string) string { return strings.TrimSpace(strings.Join(parts, " ")) }
	switch d := r.GetDestination().(type) {
	case *backuppb.Recipient_Contact:
		c := d.Contact
		for _, n := range []string{
			join(c.GetSystemGivenName(), c.GetSystemFamilyName()),
			join(c.GetNickname().GetGiven(), c.GetNickname().GetFamily()),
			join(c.GetProfileGivenName(), c.GetProfileFamilyName()),
			c.GetUsername(),
		} {
			if n != "" {
				return n
			}
		}
		if c.E164 != nil {
			return "+" + strconv.FormatUint(c.GetE164(), 10)
		}
		if u, err := uuid.FromBytes(c.GetAci()); err == nil {
			return u.String()
		}
	case *backuppb.Recipient_Group:
		if t := d.Group.GetSnapshot().GetTitle().GetTitle(); t != "" {
			return t
		}
		return "Group"
	case *backuppb.Recipient_Self:
		return "Note to Self"
	case *backuppb.Recipient_ReleaseNotes:
		return "Signal"
	case *backuppb.Recipient_DistributionList:
		return d.DistributionList.GetDistributionList().GetName()
	case *backuppb.Recipient_CallLink:
		return d.CallLink.GetName()
	}
	return ""
}

// ChatsPath returns the root directory for the key-free per-chat mirrors.
func (s *Store) ChatsPath() string { return filepath.Join(s.opts.Root, ChatsDir) }

// ChatMirrorPath returns the deterministic path of chatID's key-free readable
// mirror (<accountDir>/chats/<safe-chat>/_chat.txt), or "" if chatID is not
// a chat in the store.
func (s *Store) ChatMirrorPath(chatID uint64) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	folders := s.chatFoldersLocked()
	folder, ok := folders[chatID]
	if !ok {
		return ""
	}
	return filepath.Join(s.opts.Root, ChatsDir, folder, ChatMirrorFile)
}

// SyncMirrorChat writes chatID's key-free per-chat mirror on disk.
func (s *Store) SyncMirrorChat(chatID uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.opts.ReadOnly || s.f == nil || s.info == nil || s.rescan {
		return nil
	}
	if s.mirrorAllDirty {
		return s.syncMirrorAllLocked()
	}
	folders := s.chatFoldersLocked()
	folder, ok := folders[chatID]
	if !ok {
		return nil
	}
	err := s.writeMirrorChatLocked(chatID, folder)
	if err == nil {
		delete(s.mirrorDirty, chatID)
	}
	return err
}

// chatFoldersLocked assigns every chat a deterministic, traversal-safe folder
// name under chats/. Lowest chat ID keeps the base name; collisions append
// " (<chatId>)" (with a numeric fallback if another chat already holds that
// literal name).
func (s *Store) chatFoldersLocked() map[uint64]string {
	ids := make([]uint64, 0, len(s.chats))
	for id := range s.chats {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	used := make(map[string]bool, len(ids))
	folders := make(map[uint64]string, len(ids))
	for _, id := range ids {
		c := s.chats[id]
		var raw string
		if r, ok := s.recipients[c.frame.RecipientId]; ok {
			raw = RecipientName(r.frame)
		}
		base := sanitizeMirrorFolder(raw)
		if base == "" {
			base = "chat-" + strconv.FormatUint(id, 10)
		}
		cand := base
		if used[strings.ToLower(cand)] {
			cand = fmt.Sprintf("%s (%d)", base, id)
			for n := 2; used[strings.ToLower(cand)]; n++ {
				cand = fmt.Sprintf("%s (%d)-%d", base, id, n)
			}
		}
		used[strings.ToLower(cand)] = true
		folders[id] = cand
	}
	return folders
}

func isBidiMark(r rune) bool {
	return r == 0x200e || r == 0x200f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

func isControlRune(r rune) bool {
	return r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f)
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	s = s[:maxBytes]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return strings.TrimSpace(s)
}

// sanitizeMirrorFolder turns an arbitrary chat title into a single safe
// directory name that cannot traverse paths or become a dotfile.
func sanitizeMirrorFolder(name string) string {
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\' || r == 0:
			return '_'
		case isBidiMark(r):
			return -1
		case isControlRune(r):
			return ' '
		}
		return r
	}, name)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	for strings.Contains(cleaned, "..") {
		cleaned = strings.ReplaceAll(cleaned, "..", "_")
	}
	for {
		next := strings.TrimSpace(strings.TrimLeft(cleaned, "."))
		if next == cleaned {
			break
		}
		cleaned = next
	}
	cleaned = truncateUTF8Bytes(cleaned, mirrorMaxNameBytes)
	cleaned = strings.TrimSpace(strings.TrimLeft(cleaned, "."))
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.ContainsAny(cleaned, `/\`) {
		return ""
	}
	return cleaned
}

func cleanMirrorSingleLine(s string) string {
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case isBidiMark(r):
			return -1
		case isControlRune(r):
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(cleaned), " ")
}

func sanitizeAttachmentLabel(name string) string {
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\' || r == 0:
			return '_'
		case r == '<' || r == '>' || isBidiMark(r):
			return -1
		case isControlRune(r):
			return ' '
		}
		return r
	}, name)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	cleaned = strings.TrimLeft(cleaned, ".")
	return truncateUTF8Bytes(cleaned, 120)
}

var mirrorLineBreaks = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func normalizeMirrorBody(s string) string {
	return mirrorLineBreaks.Replace(s)
}

func origSentOf(it *backuppb.ChatItem) uint64 {
	if len(it.Revisions) > 0 {
		return it.Revisions[0].DateSent
	}
	return it.DateSent
}

func (s *Store) senderNameLocked(authorID uint64) string {
	if authorID == s.selfID {
		return "You"
	}
	if r, ok := s.recipients[authorID]; ok {
		if name := cleanMirrorSingleLine(RecipientName(r.frame)); name != "" {
			return name
		}
	}
	return "Unknown"
}

func (s *Store) safeMediaRelLocked(hash []byte) (string, bool) {
	if len(hash) != 32 {
		return "", false
	}
	p, ok := s.MediaFile(hash)
	if !ok {
		return "", false
	}
	rel, err := filepath.Rel(s.opts.Root, p)
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	if !strings.HasPrefix(rel, FilesDir+"/") || strings.Contains(rel, "..") {
		return "", false
	}
	return rel, true
}

func (s *Store) renderMirrorPointerLocked(fp *backuppb.FilePointer, kind string) string {
	if fp != nil {
		if rel, ok := s.safeMediaRelLocked(fp.GetLocatorInfo().GetPlaintextHash()); ok {
			return "<attached: " + rel + ">"
		}
		if fn := sanitizeAttachmentLabel(fp.GetFileName()); fn != "" {
			return "<" + kind + " omitted: " + fn + ">"
		}
	}
	return "<" + kind + " omitted>"
}

func (s *Store) renderMirrorReactionsLocked(list []*backuppb.Reaction) string {
	if len(list) == 0 {
		return ""
	}
	sorted := slices.SortedStableFunc(slices.Values(list), func(x, y *backuppb.Reaction) int {
		return cmp.Compare(x.SortOrder, y.SortOrder)
	})
	type group struct {
		emoji string
		count int
		names []string
	}
	var groups []group
	at := map[string]int{}
	for _, r := range sorted {
		emoji := cleanMirrorSingleLine(r.Emoji)
		if emoji == "" {
			continue
		}
		i, ok := at[emoji]
		if !ok {
			i = len(groups)
			at[emoji] = i
			groups = append(groups, group{emoji: emoji})
		}
		g := &groups[i]
		g.count++
		if name := s.senderNameLocked(r.AuthorId); name != "" && name != "Unknown" {
			g.names = append(g.names, name)
		}
	}
	if len(groups) == 0 {
		return ""
	}
	parts := make([]string, 0, len(groups))
	for _, g := range groups {
		switch {
		case len(g.names) > 0 && len(g.names) == g.count:
			parts = append(parts, g.emoji+" ("+strings.Join(g.names, ", ")+")")
		case len(g.names) > 0:
			parts = append(parts, fmt.Sprintf("%s×%d (%s)", g.emoji, g.count, strings.Join(g.names, ", ")))
		case g.count > 1:
			parts = append(parts, fmt.Sprintf("%s×%d", g.emoji, g.count))
		default:
			parts = append(parts, g.emoji)
		}
	}
	return "[reactions: " + strings.Join(parts, ", ") + "]"
}

func renderMirrorContact(c *backuppb.ContactAttachment) string {
	if c == nil {
		return "<contact>"
	}
	var parts []string
	if n := c.GetName(); n != nil {
		for _, s := range []string{n.GivenName, n.MiddleName, n.FamilyName} {
			if s = cleanMirrorSingleLine(s); s != "" {
				parts = append(parts, s)
			}
		}
		if len(parts) == 0 {
			if s := cleanMirrorSingleLine(n.Nickname); s != "" {
				parts = append(parts, s)
			}
		}
	}
	if len(parts) == 0 {
		if org := cleanMirrorSingleLine(c.GetOrganization()); org != "" {
			parts = append(parts, org)
		}
	}
	if len(parts) == 0 {
		return "<contact>"
	}
	return "<contact: " + strings.Join(parts, " ") + ">"
}

func renderMirrorUpdate(u *backuppb.ChatUpdateMessage) (string, bool) {
	if u == nil {
		return "", false
	}
	switch x := u.GetUpdate().(type) {
	case *backuppb.ChatUpdateMessage_ExpirationTimerChange:
		if x.ExpirationTimerChange.GetExpiresInMs() == 0 {
			return "Disappearing messages turned off.", true
		}
		return "Disappearing messages timer changed.", true
	case *backuppb.ChatUpdateMessage_GroupChange:
		if ups := x.GroupChange.GetUpdates(); len(ups) == 1 {
			if nu := ups[0].GetGroupNameUpdate(); nu != nil {
				if title := cleanMirrorSingleLine(nu.GetNewGroupName()); title != "" {
					return fmt.Sprintf("Group name changed to %q.", title), true
				}
			}
		}
		return "Group updated.", true
	case *backuppb.ChatUpdateMessage_SimpleUpdate:
		switch x.SimpleUpdate.GetType() {
		case backuppb.SimpleChatUpdate_END_SESSION:
			return "Session reset.", true
		case backuppb.SimpleChatUpdate_UNSUPPORTED_PROTOCOL_MESSAGE:
			return "Unsupported message.", true
		default:
			return "Chat updated.", true
		}
	default:
		return "", false
	}
}

// renderMirrorItemLocked formats one ChatItem into a clean, strictly key-free
// readable line. Disappearing and view-once messages are never written.
func (s *Store) renderMirrorItemLocked(it *backuppb.ChatItem) (string, bool) {
	if it == nil || it.GetExpiresInMs() > 0 || it.GetViewOnceMessage() != nil {
		return "", false
	}
	var body string
	switch c := it.Item.(type) {
	case *backuppb.ChatItem_RemoteDeletedMessage, *backuppb.ChatItem_AdminDeletedMessage:
		body = "This message was deleted."
	case *backuppb.ChatItem_StandardMessage:
		std := c.StandardMessage
		var parts []string
		if txt := normalizeMirrorBody(std.GetText().GetBody()); txt != "" {
			parts = append(parts, txt)
		}
		for _, at := range std.GetAttachments() {
			parts = append(parts, s.renderMirrorPointerLocked(at.GetPointer(), "attachment"))
		}
		if lt := std.GetLongText(); lt != nil {
			if rel, ok := s.safeMediaRelLocked(lt.GetLocatorInfo().GetPlaintextHash()); ok {
				parts = append(parts, "<attached: "+rel+">")
			}
		}
		if len(it.Revisions) > 0 {
			parts = append(parts, "<This message was edited>")
		}
		if rx := s.renderMirrorReactionsLocked(std.GetReactions()); rx != "" {
			parts = append(parts, rx)
		}
		if len(parts) == 0 {
			return "", false
		}
		body = strings.Join(parts, " ")
	case *backuppb.ChatItem_StickerMessage:
		var parts []string
		if emoji := cleanMirrorSingleLine(c.StickerMessage.GetSticker().GetEmoji()); emoji != "" {
			parts = append(parts, emoji)
		}
		parts = append(parts, s.renderMirrorPointerLocked(c.StickerMessage.GetSticker().GetData(), "sticker"))
		if rx := s.renderMirrorReactionsLocked(c.StickerMessage.GetReactions()); rx != "" {
			parts = append(parts, rx)
		}
		body = strings.Join(parts, " ")
	case *backuppb.ChatItem_ContactMessage:
		parts := []string{renderMirrorContact(c.ContactMessage.GetContact())}
		if rx := s.renderMirrorReactionsLocked(c.ContactMessage.GetReactions()); rx != "" {
			parts = append(parts, rx)
		}
		body = strings.Join(parts, " ")
	case *backuppb.ChatItem_Poll:
		p := c.Poll
		label := "Poll"
		if q := normalizeMirrorBody(p.GetQuestion()); q != "" {
			label = "Poll: " + q
		}
		if p.GetHasEnded() {
			label += " (ended)"
		}
		parts := []string{label}
		if rx := s.renderMirrorReactionsLocked(p.GetReactions()); rx != "" {
			parts = append(parts, rx)
		}
		body = strings.Join(parts, " ")
	case *backuppb.ChatItem_PaymentNotification:
		body = "Payment"
		if note := normalizeMirrorBody(c.PaymentNotification.GetNote()); note != "" {
			body = "Payment: " + note
		}
	case *backuppb.ChatItem_UpdateMessage:
		u, ok := renderMirrorUpdate(c.UpdateMessage)
		if !ok {
			return "", false
		}
		body = u
	case *backuppb.ChatItem_DirectStoryReplyMessage:
		var parts []string
		if txt := normalizeMirrorBody(c.DirectStoryReplyMessage.GetTextReply().GetText().GetBody()); txt != "" {
			parts = append(parts, txt)
		}
		if rx := s.renderMirrorReactionsLocked(c.DirectStoryReplyMessage.GetReactions()); rx != "" {
			parts = append(parts, rx)
		}
		if len(parts) == 0 {
			return "", false
		}
		body = strings.Join(parts, " ")
	default:
		return "", false
	}

	ts := time.UnixMilli(int64(origSentOf(it))).In(time.Local).Format(mirrorDateFormat)
	sender := s.senderNameLocked(it.AuthorId)
	return fmt.Sprintf("[%s] %s: %s", ts, sender, body), true
}

func (s *Store) writeMirrorChatLocked(chatID uint64, folder string) error {
	if s.opts.ReadOnly || s.f == nil || s.info == nil || s.rescan {
		return nil
	}
	c, ok := s.chats[chatID]
	if !ok {
		return nil
	}
	spans, err := s.ensureChatSpansLocked(chatID, c)
	if err != nil {
		return err
	}
	tmpDir := s.MetaPath("tmp")
	chatsRoot := s.ChatsPath()
	chatDir := filepath.Join(chatsRoot, folder)
	for _, d := range []string{tmpDir, chatsRoot, chatDir} {
		if err := fsutil.EnsurePrivateDir(d); err != nil {
			return err
		}
	}
	target := filepath.Join(chatDir, ChatMirrorFile)
	return fsutil.WriteAtomic(target, tmpDir, 0o600, func(w *bufio.Writer) error {
		for _, sp := range spans {
			it, _, err := s.itemAtLen(sp.off, sp.length)
			if err != nil {
				return err
			}
			line, ok := s.renderMirrorItemLocked(it)
			if !ok {
				continue
			}
			if _, err := w.WriteString(line); err != nil {
				return err
			}
			if err := w.WriteByte('\n'); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) syncMirrorAllLocked() error {
	if s.opts.ReadOnly || s.f == nil || s.info == nil || s.rescan {
		return nil
	}
	folders := s.chatFoldersLocked()
	want := make(map[string]bool, len(folders))
	ids := make([]uint64, 0, len(folders))
	for id, folder := range folders {
		want[folder] = true
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	chatsRoot := s.ChatsPath()
	if entries, err := os.ReadDir(chatsRoot); err == nil {
		for _, e := range entries {
			if !want[e.Name()] {
				if rmErr := os.RemoveAll(filepath.Join(chatsRoot, e.Name())); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
					return rmErr
				}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	var firstErr error
	for _, id := range ids {
		if err := s.writeMirrorChatLocked(id, folders[id]); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			s.mirrorDirty[id] = true
		} else {
			delete(s.mirrorDirty, id)
		}
	}
	if firstErr == nil {
		s.mirrorAllDirty = false
		clear(s.mirrorDirty)
	}
	return firstErr
}

func (s *Store) syncMirrorChatLocked(chatID uint64) {
	if s.opts.ReadOnly || s.f == nil || s.info == nil || s.rescan {
		return
	}
	if s.bulk {
		s.mirrorDirty[chatID] = true
		return
	}
	if s.mirrorAllDirty {
		if err := s.syncMirrorAllLocked(); err != nil {
			s.opts.Logf("updating chat mirrors: %v", err)
		}
		return
	}
	folders := s.chatFoldersLocked()
	folder, ok := folders[chatID]
	if !ok {
		return
	}
	if err := s.writeMirrorChatLocked(chatID, folder); err != nil {
		s.mirrorDirty[chatID] = true
		s.opts.Logf("updating chat mirror: %v", err)
		return
	}
	delete(s.mirrorDirty, chatID)
}

func (s *Store) flushMirrorLocked() {
	if s.opts.ReadOnly || s.f == nil || s.info == nil || s.rescan {
		return
	}
	if s.mirrorAllDirty {
		if err := s.syncMirrorAllLocked(); err != nil {
			s.opts.Logf("updating chat mirrors: %v", err)
		}
		return
	}
	if len(s.mirrorDirty) == 0 {
		return
	}
	folders := s.chatFoldersLocked()
	for id := range s.mirrorDirty {
		folder, ok := folders[id]
		if !ok {
			delete(s.mirrorDirty, id)
			continue
		}
		if err := s.writeMirrorChatLocked(id, folder); err != nil {
			s.opts.Logf("updating chat mirror: %v", err)
			continue
		}
		delete(s.mirrorDirty, id)
	}
}
