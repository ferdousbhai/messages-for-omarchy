package sigexport

import (
	"bufio"
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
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
	// mirrorManifestFile records folder names under chats/ that the mirror
	// created, stored in .sigcli/ so cleanup never touches unrelated files.
	mirrorManifestFile = "mirror-folders.json"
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

func isSafeMirrorFolderName(name string) bool {
	return name != "" &&
		name != "." &&
		name != ".." &&
		!strings.ContainsAny(name, `/\`) &&
		!strings.ContainsRune(name, 0) &&
		filepath.Base(name) == name
}

func (s *Store) loadMirrorTrackedLocked() (map[string]bool, error) {
	if s.mirrorTrackedLoaded {
		return s.mirrorTracked, nil
	}
	raw, err := os.ReadFile(s.MetaPath(mirrorManifestFile))
	if errors.Is(err, os.ErrNotExist) {
		s.mirrorTracked = map[string]bool{}
		s.mirrorTrackedLoaded = true
		return s.mirrorTracked, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		return nil, fmt.Errorf("read mirror manifest: %w", err)
	}
	tracked := make(map[string]bool, len(names))
	for _, name := range names {
		if isSafeMirrorFolderName(name) {
			tracked[name] = true
		}
	}
	s.mirrorTracked = tracked
	s.mirrorTrackedLoaded = true
	return tracked, nil
}

func (s *Store) saveMirrorTrackedLocked() error {
	if s.opts.ReadOnly || !s.mirrorTrackedLoaded {
		return nil
	}
	tmpDir := s.MetaPath("tmp")
	if err := fsutil.EnsurePrivateDir(tmpDir); err != nil {
		return err
	}
	names := make([]string, 0, len(s.mirrorTracked))
	for name := range s.mirrorTracked {
		if isSafeMirrorFolderName(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	data, err := json.Marshal(names)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := s.failAt("mirror-manifest"); err != nil {
		return err
	}
	return fsutil.WriteFile(s.MetaPath(mirrorManifestFile), tmpDir, 0o600, data)
}

// verifyMirrorRootLocked verifies that <root>/chats is a real, non-symlink
// directory and returns an os.Root confined to it. When create is false and
// the directory does not exist, it returns (nil, nil).
func (s *Store) verifyMirrorRootLocked(create bool) (*os.Root, error) {
	chatsRoot := s.ChatsPath()
	fi, err := os.Lstat(chatsRoot)
	if errors.Is(err, os.ErrNotExist) {
		if !create {
			return nil, nil
		}
		if mkErr := os.Mkdir(chatsRoot, 0o700); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
			return nil, fmt.Errorf("create chat mirror dir: %w", mkErr)
		}
		fi, err = os.Lstat(chatsRoot)
	}
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("chat mirror dir %q is a symlink", chatsRoot)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("chat mirror path %q is not a directory", chatsRoot)
	}
	root, err := os.OpenRoot(chatsRoot)
	if err != nil {
		return nil, err
	}
	openFI, err := root.Stat(".")
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	if !os.SameFile(fi, openFI) {
		_ = root.Close()
		return nil, fmt.Errorf("chat mirror dir %q changed during open", chatsRoot)
	}
	if create && openFI.Mode().Perm() != 0o700 {
		if err := root.Chmod(".", 0o700); err != nil {
			_ = root.Close()
			return nil, fmt.Errorf("chmod chat mirror dir: %w", err)
		}
	}
	return root, nil
}

var errNotMirrorDir = errors.New("not a mirror directory")

// openVerifiedMirrorDir opens folder inside root only when Lstat confirms it
// is a real, non-symlink directory matching the opened directory handle.
func openVerifiedMirrorDir(root *os.Root, folder string) (*os.Root, os.FileInfo, error) {
	fi, err := root.Lstat(folder)
	if err != nil {
		return nil, nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil, nil, fmt.Errorf("chat mirror entry %q is %w", folder, errNotMirrorDir)
	}
	dirRoot, err := root.OpenRoot(folder)
	if err != nil {
		return nil, nil, err
	}
	openFI, err := dirRoot.Stat(".")
	if err != nil {
		_ = dirRoot.Close()
		return nil, nil, err
	}
	if !os.SameFile(fi, openFI) {
		_ = dirRoot.Close()
		return nil, nil, fmt.Errorf("chat mirror folder %q changed during open: %w", folder, errNotMirrorDir)
	}
	return dirRoot, openFI, nil
}

// removeMirrorFolder removes only the mirror's regular _chat.txt file inside
// folder and then rmdirs folder if empty. Symlinks, non-directories, and any
// unrelated local files inside folder are left untouched.
func removeMirrorFolder(root *os.Root, folder string) error {
	if !isSafeMirrorFolderName(folder) {
		return nil
	}
	dirRoot, _, err := openVerifiedMirrorDir(root, folder)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, errNotMirrorDir) {
		return nil
	}
	if err != nil {
		return err
	}
	if mfi, err := dirRoot.Lstat(ChatMirrorFile); err == nil {
		if mfi.Mode().IsRegular() {
			if rmErr := dirRoot.Remove(ChatMirrorFile); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				_ = dirRoot.Close()
				return rmErr
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		_ = dirRoot.Close()
		return err
	}
	_ = dirRoot.Close()
	err = root.Remove(folder)
	if err == nil || errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.EEXIST) {
		return nil
	}
	return err
}

func (s *Store) removeMirrorFolderLocked(folder string) error {
	if s.opts.ReadOnly || !isSafeMirrorFolderName(folder) {
		return nil
	}
	tracked, err := s.loadMirrorTrackedLocked()
	if err != nil {
		return err
	}
	if !tracked[folder] {
		return nil
	}
	root, err := s.verifyMirrorRootLocked(false)
	if err != nil {
		return err
	}
	if root != nil {
		defer root.Close()
		if err := removeMirrorFolder(root, folder); err != nil {
			return err
		}
	}
	delete(tracked, folder)
	if err := s.saveMirrorTrackedLocked(); err != nil {
		s.mirrorTrackedLoaded = false
		return err
	}
	return nil
}

func createTempInRoot(dir *os.Root, prefix string, perm os.FileMode) (*os.File, string, error) {
	var buf [8]byte
	for range 16 {
		if _, err := rand.Read(buf[:]); err != nil {
			return nil, "", err
		}
		name := prefix + hex.EncodeToString(buf[:]) + ".tmp"
		f, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if err == nil {
			return f, name, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, "", err
		}
	}
	return nil, "", fmt.Errorf("create temp file %s*: too many collisions", prefix)
}

func publishMirrorFile(dirRoot *os.Root, tmpName, target string, allowReplace bool) error {
	if allowReplace {
		return dirRoot.Rename(tmpName, target)
	}
	err := dirRoot.Link(tmpName, target)
	if err == nil {
		_ = dirRoot.Remove(tmpName)
		return nil
	}
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("chat mirror file %q already exists without mirror ownership: %w", target, err)
	}
	if !errors.Is(err, syscall.EOPNOTSUPP) && !errors.Is(err, syscall.ENOSYS) && !errors.Is(err, syscall.EPERM) {
		return err
	}
	// Filesystems without hard-link support (e.g. FAT/exFAT): copy into a new
	// file opened with O_CREATE|O_EXCL so an existing file can never be clobbered.
	src, err := dirRoot.Open(tmpName)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := dirRoot.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("chat mirror file %q already exists without mirror ownership: %w", target, err)
		}
		return err
	}
	_, copyErr := io.Copy(dst, src)
	if copyErr == nil {
		copyErr = dst.Chmod(0o600)
	}
	if copyErr == nil {
		copyErr = dst.Sync()
	}
	if closeErr := dst.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		_ = dirRoot.Remove(target)
		return copyErr
	}
	_ = dirRoot.Remove(tmpName)
	return nil
}

func syncRootDir(dirRoot *os.Root) {
	if df, err := dirRoot.Open("."); err == nil {
		_ = df.Sync()
		_ = df.Close()
	}
}

func rollbackNewMirrorFile(root *os.Root, folder string, createdDir bool) {
	if root == nil || !isSafeMirrorFolderName(folder) {
		return
	}
	dirRoot, _, err := openVerifiedMirrorDir(root, folder)
	if err != nil {
		return
	}
	if mfi, lerr := dirRoot.Lstat(ChatMirrorFile); lerr == nil && mfi.Mode().IsRegular() {
		_ = dirRoot.Remove(ChatMirrorFile)
		syncRootDir(dirRoot)
	}
	_ = dirRoot.Close()
	if createdDir {
		_ = root.Remove(folder)
	}
}

func (s *Store) writeMirrorChatLocked(chatID uint64, folder string) error {
	_, err := s.writeMirrorChatWithRootLocked(nil, chatID, folder, true)
	return err
}

func (s *Store) writeMirrorChatWithRootLocked(root *os.Root, chatID uint64, folder string, persistTracked bool) (createdDir bool, retErr error) {
	if s.opts.ReadOnly || s.f == nil || s.info == nil || s.rescan {
		return false, nil
	}
	if !isSafeMirrorFolderName(folder) {
		return false, fmt.Errorf("unsafe chat mirror folder %q", folder)
	}
	c, ok := s.chats[chatID]
	if !ok {
		return false, nil
	}
	spans, err := s.ensureChatSpansLocked(chatID, c)
	if err != nil {
		return false, err
	}
	tracked, err := s.loadMirrorTrackedLocked()
	if err != nil {
		return false, err
	}
	owned := tracked[folder]
	if root == nil {
		root, err = s.verifyMirrorRootLocked(true)
		if err != nil {
			return false, err
		}
		defer root.Close()
	}

	dirRoot, openFI, err := openVerifiedMirrorDir(root, folder)
	if errors.Is(err, os.ErrNotExist) {
		mkErr := root.Mkdir(folder, 0o700)
		if mkErr == nil {
			createdDir = true
		} else if !errors.Is(mkErr, os.ErrExist) {
			return false, fmt.Errorf("create chat mirror folder: %w", mkErr)
		}
		dirRoot, openFI, err = openVerifiedMirrorDir(root, folder)
	}
	if err != nil {
		if createdDir {
			_ = root.Remove(folder)
		}
		return createdDir, err
	}
	defer func() {
		_ = dirRoot.Close()
		if retErr != nil && createdDir {
			_ = root.Remove(folder)
		}
	}()

	relTarget := filepath.Join(folder, ChatMirrorFile)
	if mfi, err := dirRoot.Lstat(ChatMirrorFile); err == nil {
		if !owned {
			return createdDir, fmt.Errorf("chat mirror file %q already exists without mirror ownership", relTarget)
		}
		if !mfi.Mode().IsRegular() {
			return createdDir, fmt.Errorf("chat mirror file %q is not a regular file", relTarget)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return createdDir, err
	}

	if (createdDir || owned) && openFI.Mode().Perm() != 0o700 {
		if err := dirRoot.Chmod(".", 0o700); err != nil {
			return createdDir, fmt.Errorf("chmod chat mirror folder: %w", err)
		}
	}

	tmp, tmpName, err := createTempInRoot(dirRoot, "."+ChatMirrorFile+".", 0o600)
	if err != nil {
		return createdDir, err
	}
	tmpRemoved := false
	defer func() {
		if !tmpRemoved {
			_ = dirRoot.Remove(tmpName)
		}
	}()

	w := bufio.NewWriterSize(tmp, 64<<10)
	var writeErr error
	for _, sp := range spans {
		it, _, err := s.itemAtLen(sp.off, sp.length)
		if err != nil {
			writeErr = err
			break
		}
		line, ok := s.renderMirrorItemLocked(it)
		if !ok {
			continue
		}
		if _, err := w.WriteString(line); err != nil {
			writeErr = err
			break
		}
		if err := w.WriteByte('\n'); err != nil {
			writeErr = err
			break
		}
	}
	if writeErr == nil {
		writeErr = w.Flush()
	}
	if writeErr == nil {
		writeErr = tmp.Chmod(0o600)
	}
	if writeErr == nil {
		writeErr = tmp.Sync()
	}
	if writeErr == nil {
		writeErr = s.failAt("mirror-write")
	}
	if closeErr := tmp.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		return createdDir, writeErr
	}

	if err := s.failAt("mirror-publish"); err != nil {
		return createdDir, err
	}
	if err := publishMirrorFile(dirRoot, tmpName, ChatMirrorFile, owned); err != nil {
		return createdDir, err
	}
	tmpRemoved = true
	syncRootDir(dirRoot)

	if !owned {
		tracked[folder] = true
		if persistTracked {
			if err := s.saveMirrorTrackedLocked(); err != nil {
				delete(tracked, folder)
				_ = dirRoot.Remove(ChatMirrorFile)
				syncRootDir(dirRoot)
				return createdDir, err
			}
		}
	}
	return createdDir, nil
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

	tracked, err := s.loadMirrorTrackedLocked()
	if err != nil {
		s.mirrorAllDirty = true
		return err
	}

	root, err := s.verifyMirrorRootLocked(len(ids) > 0)
	if err != nil {
		s.mirrorAllDirty = true
		return err
	}
	if root != nil {
		defer root.Close()
	}

	var firstErr error
	allClean := true
	trackedDirty := false
	if root != nil {
		var stale []string
		for name := range tracked {
			if !want[name] {
				stale = append(stale, name)
			}
		}
		sort.Strings(stale)
		for _, name := range stale {
			if err := removeMirrorFolder(root, name); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				allClean = false
				continue
			}
			delete(tracked, name)
			trackedDirty = true
		}
	} else if len(tracked) > 0 {
		clear(tracked)
		trackedDirty = true
	}

	type newMirror struct {
		folder     string
		createdDir bool
	}
	var newlyTracked []newMirror
	for _, id := range ids {
		folder := folders[id]
		wasTracked := tracked[folder]
		createdDir, err := s.writeMirrorChatWithRootLocked(root, id, folder, false)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			s.mirrorDirty[id] = true
		} else {
			if !wasTracked && tracked[folder] {
				newlyTracked = append(newlyTracked, newMirror{folder: folder, createdDir: createdDir})
				trackedDirty = true
			}
			delete(s.mirrorDirty, id)
		}
	}
	if trackedDirty {
		if err := s.saveMirrorTrackedLocked(); err != nil {
			for _, m := range newlyTracked {
				delete(tracked, m.folder)
				rollbackNewMirrorFile(root, m.folder, m.createdDir)
			}
			s.mirrorTrackedLoaded = false
			allClean = false
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	s.mirrorAllDirty = !allClean
	if firstErr == nil {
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
