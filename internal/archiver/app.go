package archiver

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
	"github.com/ferdousbhai/messages-for-omarchy/internal/waapp"
	"go.mau.fi/whatsmeow/types"
)

// AppResult counts what an import from WhatsApp's own app changed.
type AppResult struct {
	Chats  int `json:"chats"` // with something new
	Saved  int `json:"already_saved"`
	Added  int `json:"added"`
	Files  int `json:"files"`
	Unread int `json:"unreadable"` // of a kind that can't be saved
	// LeftOut counts the messages that may be set to disappear, in the
	// chats LeftOutChats names.
	LeftOut      int      `json:"left_out"`
	LeftOutChats []string `json:"left_out_chats"`
}

// ImportApp saves the messages WhatsApp's own app has and the chat folders
// don't, by their IDs. It needs no connection. The app's database doesn't say
// which messages are set to disappear. One older than the longest timer isn't:
// the app would have removed it. A later one is left out where the chat has a
// timer, or may have one (untimedSince).
func (a *Archiver) ImportApp(ctx context.Context, s *waapp.Store) (res AppResult, err error) {
	res.LeftOutChats = []string{}
	settled := a.now().Add(-wa.LongestTimer)
	if asOf := s.AsOf.Add(-wa.LongestTimer); asOf.Before(settled) {
		settled = asOf // the app removes what is due only while it runs
	}
	for lid, pn := range s.Numbers {
		a.wa.StoreLIDMapping(ctx, lid, pn)
	}
	for jid, name := range s.Names {
		a.names.notePush(jid, name)
	}
	b := &batch{held: map[string]*archive.Chat{}, added: map[string]int{}}
	// Each chat is written as soon as the next begins.
	release := func() error {
		var err error
		for jid, c := range b.held {
			if rerr := c.Release(); err == nil {
				err = rerr
			}
			delete(b.held, jid)
		}
		return err
	}
	defer func() {
		if rerr := release(); err == nil {
			err = rerr
		}
		res.Chats = len(b.added)
	}()
	current, stays, leftOut := "", settled, false
	var folder *archive.Chat                 // the current chat's before the import, if any
	exported := map[string]map[string]bool{} // chat → rows an export's line can't be
	res.Unread, err = s.Messages(ctx, func(m waapp.Message) error {
		jid, perr := types.ParseJID(m.Chat)
		if perr != nil || jid.IsEmpty() || skipChat(jid) || jid.Server == "status" {
			return nil
		}
		if m.Chat != current {
			current, stays, leftOut = m.Chat, settled, false
			if err := release(); err != nil {
				return err
			}
			var ok bool
			var err error
			if folder, err = a.knownChat(ctx, jid); err != nil {
				return err
			}
			if stays, ok = a.untimedSince(a.chatKey(ctx, jid).String(), folder, settled); !ok {
				stays = farOff
			}
		}
		pm := parsed(m, jid)
		if a.expiry.wasRemoved(a.chatKey(ctx, jid).String(), pm.ID) {
			return nil
		}
		if m.Time.After(settled) && m.Time.Before(stays) {
			if folder != nil && folder.Has(pm.ID) {
				res.Saved++
				return nil
			}
			res.LeftOut++
			if !leftOut {
				leftOut = true
				res.LeftOutChats = append(res.LeftOutChats, cmp.Or(m.ChatName, m.Chat))
			}
			return nil
		}
		sender := a.senderName(ctx, pm)
		e := a.entryFor(ctx, pm, sender)
		e.Time = pm.Timestamp.In(a.ar.Location())
		switch {
		case downloads(pm):
			e.Omitted = archive.OmittedText(pm.Media.Type)
		case m.Kind == "contact":
			e.Text, e.Omitted = "", contactOmitted
		case blank(e):
			return nil
		}
		c, _, err := a.chat(ctx, jid, m.ChatName)
		if err != nil {
			return err
		}
		b.use(c)
		id := pm.ID
		if !c.Has(id) {
			// A phone's export has the message without its ID.
			used := exported[c.JID()]
			if used == nil {
				used = map[string]bool{}
				for _, row := range c.Rows() {
					if !strings.HasPrefix(row.ID, archive.ImportedID) {
						used[row.ID] = true
					}
				}
				exported[c.JID()] = used
			}
			if same, ok := c.Match(e, used); ok {
				used[same], id = true, same
			}
		}
		if c.Has(id) {
			res.Saved++
		} else {
			fallback := a.isFallbackSender(pm, sender)
			if fallback {
				a.needsNames(c.JID())
			}
			row := archive.Row{ID: id, TS: pm.Timestamp.Unix(), FromMe: pm.FromMe, Sender: pm.SenderJID}
			inserted, err := c.InsertOlder(row, func(int) archive.Entry { return e })
			if err != nil {
				return err
			}
			if !inserted {
				return nil
			}
			exported[c.JID()][id] = true
			a.landed(b, c, fallback)
			res.Added++
		}
		return a.placeAppFile(s, c, id, pm, m.File, &res)
	})
	if err != nil {
		return res, fmt.Errorf("import from the WhatsApp app: %w", err)
	}
	return res, nil
}

// farOff is later than any message.
var farOff = time.Unix(1<<40, 0)

// untimedSince is the time from which chat's messages certainly aren't set to
// disappear, if one is known. That takes a timer known to be off, or for a
// chat whose timer nobody told, messages that WhatsApp sent this computer
// since settled without one. A disappearing message seen there lately rules
// it out: it is remembered for as long as the longest timer.
func (a *Archiver) untimedSince(chat string, c *archive.Chat, settled time.Time) (time.Time, bool) {
	if a.expiry.any(chat) {
		return time.Time{}, false
	}
	if timer, ok := a.timers.get(chat); ok {
		return time.Unix(timer.SetAt, 0), timer.Secs == 0
	}
	if c == nil {
		return time.Time{}, false
	}
	return time.Time{}, slices.ContainsFunc(c.Rows(), func(r archive.Row) bool {
		return r.TS > settled.Unix() && !strings.HasPrefix(r.ID, archive.ImportedID)
	})
}

// placeAppFile gives a line that says "omitted" the app's copy of its file.
func (a *Archiver) placeAppFile(s *waapp.Store, c *archive.Chat, id string, pm wa.ParsedMessage, file string, res *AppResult) error {
	if file == "" || !downloads(pm) || c.NoFile(id) {
		return nil
	}
	if e, ok := c.Get(id); !ok || e.Omitted == "" {
		return nil
	}
	src, err := s.Copy(file, a.ar.TmpDir(), wa.MaxMediaDownloadSize)
	if err != nil || src == "" {
		return err
	}
	name := archive.AttachmentName(c.Position(id), pm.Media.Type, pm.Timestamp.In(a.ar.Location()), pm.Media.Filename)
	placed, err := c.PlaceAttachment(id, src, name)
	if placed != "" {
		res.Files++
	}
	return err
}

// parsed is an app's message as the archiver knows messages.
func parsed(m waapp.Message, chat types.JID) wa.ParsedMessage {
	pm := wa.ParsedMessage{Chat: chat, ID: m.ID, SenderJID: m.Sender, FromMe: m.FromMe, Timestamp: m.Time.UTC()}
	switch m.Kind {
	case "text", "contact":
		pm.Text = m.Text
	case "location":
		if m.Lat != 0 || m.Lon != 0 {
			pm.Location = &wa.Location{Latitude: m.Lat, Longitude: m.Lon}
		}
	default:
		pm.Media = &wa.Media{Type: m.Kind, Caption: m.Text}
		if m.Kind == "document" {
			pm.Media.Filename = m.Title
		}
	}
	return pm
}
