package archiver

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
	"github.com/ferdousbhai/messages-for-omarchy/internal/waapp"
	"go.mau.fi/whatsmeow/types"
)

// AppResult counts what an import from WhatsApp's own app changed.
type AppResult struct {
	Chats   int       `json:"chats"` // with something new
	Saved   int       `json:"already_saved"`
	Added   int       `json:"added"`
	Files   int       `json:"files"`
	Unread  int       `json:"unreadable"` // of a kind that can't be saved
	Through time.Time `json:"through"`    // the newest message looked at
}

// ImportApp saves the messages WhatsApp's own app has and the chat folders
// don't, by their IDs. It looks only at those older than the longest
// disappearing-messages timer: the app's database doesn't say which messages
// have one, and the app itself has removed every older one that did. The
// later ones come from WhatsApp with their timers. It needs no connection.
func (a *Archiver) ImportApp(ctx context.Context, s *waapp.Store) (res AppResult, err error) {
	res.Through = a.now().Add(-wa.LongestTimer)
	if through := s.AsOf.Add(-wa.LongestTimer); through.Before(res.Through) {
		res.Through = through // the app removes what is due only while it runs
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
	current := ""
	exported := map[string]map[string]bool{} // chat → rows an export's line can't be
	res.Unread, err = s.Messages(ctx, res.Through, func(m waapp.Message) error {
		jid, perr := types.ParseJID(m.Chat)
		if perr != nil || jid.IsEmpty() || skipChat(jid) || jid.Server == "status" {
			return nil
		}
		if m.Chat != current {
			current = m.Chat
			if err := release(); err != nil {
				return err
			}
		}
		pm := parsed(m, jid)
		if a.expiry.wasRemoved(a.chatKey(ctx, jid).String(), pm.ID) {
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
