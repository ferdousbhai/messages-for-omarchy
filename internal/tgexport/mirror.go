package tgexport

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const mirrorDateFormat = "2006-01-02, 15:04:05"

func isMirrorBidi(r rune) bool {
	return r == 0x200e || r == 0x200f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

func isMirrorControl(r rune) bool {
	return r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f)
}

func cleanMirrorSingleLine(s string) string {
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case isMirrorBidi(r):
			return -1
		case isMirrorControl(r):
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(cleaned), " ")
}

func cleanMirrorPath(s string) string {
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case r == '<' || r == '>' || isMirrorBidi(r):
			return -1
		case isMirrorControl(r):
			return ' '
		}
		return r
	}, s)
	return strings.TrimSpace(cleaned)
}

var mirrorLineBreaks = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// formatMirrorBody normalizes line breaks, strips control and bidi marks, and
// indents continuation lines by two spaces so embedded newlines cannot spoof
// a "[YYYY-MM-DD, HH:MM:SS] Sender:" entry header at column 0.
func formatMirrorBody(s string) string {
	s = mirrorLineBreaks.Replace(s)
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case isMirrorBidi(r):
			return -1
		case r == '\n':
			return '\n'
		case r == '\t':
			return ' '
		case isMirrorControl(r):
			return ' '
		}
		return r
	}, s)
	cleaned = strings.Trim(cleaned, " \n")
	if cleaned == "" {
		return ""
	}
	return strings.ReplaceAll(cleaned, "\n", "\n  ")
}

func peerLabel(p *Peer) string {
	if p == nil {
		return ""
	}
	if name := cleanMirrorSingleLine(p.Name); name != "" {
		return name
	}
	return cleanMirrorSingleLine(p.ID)
}

func isStoredRelPath(p string) bool {
	return p != "" && !strings.HasPrefix(p, "(")
}

func plainTextParts(parts []TextPart) string {
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text)
	}
	return b.String()
}

func actionStringField(m *Message, key string) string {
	v, ok := m.ActionField(key)
	if !ok {
		return ""
	}
	s, ok := v.Str()
	if !ok {
		return ""
	}
	return cleanMirrorSingleLine(s)
}

func actionIntField(m *Message, key string) (int64, bool) {
	v, ok := m.ActionField(key)
	if !ok {
		return 0, false
	}
	return v.Int()
}

func actionNamesField(m *Message, key string) []string {
	v, ok := m.ActionField(key)
	if !ok || v.kind != KindArray {
		return nil
	}
	var out []string
	for _, it := range v.items {
		if s, ok := it.Str(); ok {
			if s = cleanMirrorSingleLine(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func formatMirrorService(m *Message) string {
	actor := peerLabel(m.Actor)
	if info := actionStringField(m, "information_text"); info != "" {
		if actor != "" {
			return actor + ": " + info
		}
		return info
	}
	var action string
	switch m.Action {
	case "pin_message":
		if id, ok := actionIntField(m, "message_id"); ok && id > 0 {
			action = fmt.Sprintf("pinned message #%d", id)
		} else {
			action = "pinned a message"
		}
	case "create_group":
		if title := actionStringField(m, "title"); title != "" {
			action = fmt.Sprintf("created group %q", title)
		} else {
			action = "created group"
		}
	case "create_channel":
		if title := actionStringField(m, "title"); title != "" {
			action = fmt.Sprintf("created channel %q", title)
		} else {
			action = "created channel"
		}
	case "edit_group_title":
		if title := actionStringField(m, "title"); title != "" {
			action = fmt.Sprintf("changed title to %q", title)
		} else {
			action = "changed title"
		}
	case "topic_created":
		if title := actionStringField(m, "title"); title != "" {
			action = fmt.Sprintf("created topic %q", title)
		} else {
			action = "created topic"
		}
	case "topic_edit":
		if title := actionStringField(m, "new_title"); title != "" {
			action = fmt.Sprintf("renamed topic to %q", title)
		} else {
			action = "edited topic"
		}
	case "invite_members":
		if members := actionNamesField(m, "members"); len(members) > 0 {
			action = "invited " + strings.Join(members, ", ")
		} else {
			action = "invited members"
		}
	case "remove_members":
		if members := actionNamesField(m, "members"); len(members) > 0 {
			action = "removed " + strings.Join(members, ", ")
		} else {
			action = "removed members"
		}
	case "phone_call", "conference_call", "group_call":
		label := strings.ReplaceAll(m.Action, "_", " ")
		if dur, ok := actionIntField(m, "duration_seconds"); ok && dur > 0 {
			action = fmt.Sprintf("%s (%ds)", label, dur)
		} else if dur, ok := actionIntField(m, "duration"); ok && dur > 0 {
			action = fmt.Sprintf("%s (%ds)", label, dur)
		} else if reason := actionStringField(m, "discard_reason"); reason != "" {
			action = fmt.Sprintf("%s (%s)", label, strings.ReplaceAll(reason, "_", " "))
		} else {
			action = label
		}
	case "set_messages_ttl":
		if period, ok := actionIntField(m, "period"); ok {
			if period <= 0 {
				action = "turned off auto-delete timer"
			} else {
				action = fmt.Sprintf("set auto-delete timer (%ds)", period)
			}
		} else {
			action = "changed auto-delete timer"
		}
	default:
		action = strings.ReplaceAll(cleanMirrorSingleLine(m.Action), "_", " ")
		if title := actionStringField(m, "title"); title != "" {
			action = strings.TrimSpace(action + " " + strconv.Quote(title))
		} else if id, ok := actionIntField(m, "message_id"); ok && id > 0 {
			action = strings.TrimSpace(fmt.Sprintf("%s #%d", action, id))
		}
	}
	if txt := cleanMirrorSingleLine(m.PlainText()); txt != "" {
		if action != "" {
			action += ": " + txt
		} else {
			action = txt
		}
	}
	if action == "" {
		action = "service message"
	}
	if actor != "" {
		return actor + " " + action
	}
	return action
}

func formatMirrorReactions(list []Reaction) string {
	if len(list) == 0 {
		return ""
	}
	var parts []string
	for _, r := range list {
		var emoji string
		switch r.Type {
		case "emoji":
			emoji = cleanMirrorSingleLine(r.Emoji)
		case "paid":
			emoji = "⭐"
		default:
			continue
		}
		if emoji == "" {
			continue
		}
		if r.Count > 1 {
			parts = append(parts, fmt.Sprintf("%s×%d", emoji, r.Count))
		} else {
			parts = append(parts, emoji)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "[reactions: " + strings.Join(parts, ", ") + "]"
}

func formatMirrorMessage(m *Message, chatName string, loc *time.Location) (string, bool) {
	if m == nil {
		return "", false
	}
	kind := m.kind()
	if kind == TypeUnsupported {
		return "", false
	}
	if loc == nil {
		loc = time.Local
	}
	ts := m.Date.In(loc).Format(mirrorDateFormat)
	if kind == TypeService {
		return fmt.Sprintf("[%s] * %s", ts, formatMirrorService(m)), true
	}

	sender := peerLabel(m.From)
	if sender == "" {
		sender = cleanMirrorSingleLine(m.Author)
	}
	if sender == "" {
		sender = cleanMirrorSingleLine(chatName)
	}
	if sender == "" {
		sender = "Unknown"
	}

	var parts []string
	if m.ReplyToMessageID > 0 {
		if peer := cleanMirrorSingleLine(m.ReplyToPeerID); peer != "" {
			parts = append(parts, fmt.Sprintf("[reply to %s#%d]", peer, m.ReplyToMessageID))
		} else {
			parts = append(parts, fmt.Sprintf("[reply to #%d]", m.ReplyToMessageID))
		}
	}
	if fwd := peerLabel(m.ForwardedFrom); fwd != "" {
		parts = append(parts, "[forwarded from "+fwd+"]")
	}

	body := formatMirrorBody(m.PlainText())
	if body == "" && m.File != nil && m.File.StickerEmoji != "" {
		body = cleanMirrorSingleLine(m.File.StickerEmoji)
	}
	if body != "" {
		parts = append(parts, body)
	}

	if p := m.Photo; p != nil {
		if isStoredRelPath(p.Path) {
			parts = append(parts, "<attached: "+cleanMirrorPath(p.Path)+">")
		} else {
			parts = append(parts, "<photo omitted>")
		}
	}
	if f := m.File; f != nil {
		if isStoredRelPath(f.Path) {
			parts = append(parts, "<attached: "+cleanMirrorPath(f.Path)+">")
		} else {
			label := cleanMirrorSingleLine(strings.ReplaceAll(f.MediaType, "_", " "))
			if label == "" {
				label = "file"
			}
			if fn := cleanMirrorPath(f.Name); fn != "" {
				parts = append(parts, "<"+label+" omitted: "+fn+">")
			} else {
				parts = append(parts, "<"+label+" omitted>")
			}
		}
	}
	if c := m.Contact; c != nil {
		var cparts []string
		for _, s := range []string{c.FirstName, c.LastName, c.PhoneNumber} {
			if s = cleanMirrorSingleLine(s); s != "" {
				cparts = append(cparts, s)
			}
		}
		if len(cparts) > 0 {
			parts = append(parts, "<contact: "+strings.Join(cparts, " ")+">")
		} else {
			parts = append(parts, "<contact>")
		}
		if isStoredRelPath(c.VCard) {
			parts = append(parts, "<attached: "+cleanMirrorPath(c.VCard)+">")
		}
	}
	if place := cleanMirrorSingleLine(m.PlaceName); place != "" || m.Location != nil {
		var lparts []string
		if place != "" {
			lparts = append(lparts, place)
		}
		if addr := cleanMirrorSingleLine(m.Address); addr != "" {
			lparts = append(lparts, addr)
		}
		if m.Location != nil && !m.Location.NoPoint {
			lparts = append(lparts, fmt.Sprintf("%.6f, %.6f", m.Location.Latitude, m.Location.Longitude))
		}
		if len(lparts) > 0 {
			parts = append(parts, "<location: "+strings.Join(lparts, ", ")+">")
		} else {
			parts = append(parts, "<location>")
		}
	}
	if p := m.Poll; p != nil {
		if q := cleanMirrorSingleLine(plainTextParts(p.Question)); q != "" {
			parts = append(parts, "<poll: "+q+">")
		} else {
			parts = append(parts, "<poll>")
		}
	}
	if g := cleanMirrorSingleLine(m.GameTitle); g != "" {
		parts = append(parts, "<game: "+g+">")
	}
	if in := m.Invoice; in != nil {
		if title := cleanMirrorSingleLine(in.Title); title != "" {
			parts = append(parts, "<invoice: "+title+">")
		} else {
			parts = append(parts, "<invoice>")
		}
	}
	if rx := formatMirrorReactions(m.Reactions); rx != "" {
		parts = append(parts, rx)
	}
	if !m.Edited.IsZero() {
		parts = append(parts, "(edited)")
	}

	if len(parts) == 0 {
		return fmt.Sprintf("[%s] %s:", ts, sender), true
	}
	return fmt.Sprintf("[%s] %s: %s", ts, sender, strings.Join(parts, " ")), true
}

func (c *Chat) writeMirror() error {
	if c.s.opts.ReadOnly || c.gone {
		return nil
	}
	var f *os.File
	if len(c.idx) > 0 {
		var err error
		if f, err = os.Open(c.path()); err != nil {
			return err
		}
		defer f.Close()
	}
	return c.s.writeFile(c.mirrorPath(), func(w *bufio.Writer) error {
		if len(c.idx) == 0 {
			return nil
		}
		loc := c.s.opts.Location
		chatName := c.hdr.Name
		for raw, err := range walk(f, c.idx) {
			if err != nil {
				return err
			}
			m, derr := DecodeMessage(raw, loc)
			if derr != nil {
				continue
			}
			if line, ok := formatMirrorMessage(m, chatName, loc); ok {
				if _, err := w.WriteString(line); err != nil {
					return err
				}
				if err := w.WriteByte('\n'); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (c *Chat) appendMirror(put []encoded) error {
	if c.s.opts.ReadOnly || c.gone {
		return nil
	}
	fi, err := os.Lstat(c.mirrorPath())
	if err != nil || !fi.Mode().IsRegular() {
		return c.writeMirror()
	}
	var buf bytes.Buffer
	for _, e := range put {
		if e.hasMir {
			buf.WriteString(e.mirror)
			buf.WriteByte('\n')
		}
	}
	if buf.Len() == 0 {
		return nil
	}
	f, err := os.OpenFile(c.mirrorPath(), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return c.writeMirror()
	}
	_, werr := f.Write(buf.Bytes())
	cerr := f.Close()
	if werr != nil || cerr != nil {
		return c.writeMirror()
	}
	return nil
}
