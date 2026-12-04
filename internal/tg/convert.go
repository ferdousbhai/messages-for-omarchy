package tg

import (
	"bytes"
	"strings"
	"time"
	"unicode"

	"github.com/gotd/td/tg"
)

// This file is the one place gotd's tg.* types become this package's types.

// unix is a Telegram timestamp as a time, zero for an absent one.
func unix(sec int) time.Time {
	if sec <= 0 {
		return time.Time{}
	}
	return time.Unix(int64(sec), 0)
}

// snake turns a TL constructor name into a kind string: the prefix is
// dropped and "ChatAddUser" becomes "chat_add_user", "TextURL" "text_url".
// Kinds are derived instead of listed so that a constructor Telegram adds
// later still arrives with a usable name.
func snake(typeName, prefix string) string {
	s := []rune(strings.TrimPrefix(typeName, prefix))
	var b strings.Builder
	for i, r := range s {
		if unicode.IsUpper(r) && i > 0 {
			prev := s[i-1]
			nextLower := i+1 < len(s) && unicode.IsLower(s[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				b.WriteByte('_')
			}
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

type typeNamer interface{ TypeName() string }

func convertPeerID(p tg.PeerClass) PeerID {
	switch p := p.(type) {
	case *tg.PeerUser:
		return PeerID{Type: PeerUser, ID: p.UserID}
	case *tg.PeerChat:
		return PeerID{Type: PeerChat, ID: p.ChatID}
	case *tg.PeerChannel:
		return PeerID{Type: PeerChannel, ID: p.ChannelID}
	}
	return PeerID{}
}

// activeUsername is the username a peer is reached by: the plain field, or
// the first active one of a peer holding several.
func activeUsername(username string, more []tg.Username) string {
	if username != "" {
		return username
	}
	for _, u := range more {
		if u.Active {
			return u.Username
		}
	}
	return ""
}

func convertUser(u tg.UserClass) (Peer, bool) {
	user, ok := u.(*tg.User)
	if !ok {
		return Peer{}, false
	}
	p := Peer{
		PeerID:     PeerID{Type: PeerUser, ID: user.ID},
		Kind:       KindUser,
		AccessHash: user.AccessHash,
		Min:        user.Min,
		FirstName:  user.FirstName,
		LastName:   user.LastName,
		Username:   activeUsername(user.Username, user.Usernames),
		Phone:      user.Phone,
		Deleted:    user.Deleted,
		Contact:    user.Contact || user.MutualContact,
	}
	if user.Bot {
		p.Kind = KindBot
	}
	return p, true
}

func convertChat(c tg.ChatClass) (Peer, bool) {
	switch c := c.(type) {
	case *tg.Chat:
		return Peer{PeerID: PeerID{Type: PeerChat, ID: c.ID}, Kind: KindGroup, Title: c.Title}, true
	case *tg.ChatForbidden:
		return Peer{PeerID: PeerID{Type: PeerChat, ID: c.ID}, Kind: KindGroup, Title: c.Title}, true
	case *tg.Channel:
		p := Peer{
			PeerID:     PeerID{Type: PeerChannel, ID: c.ID},
			Kind:       channelKind(c.Broadcast, c.Megagroup, c.Forum),
			AccessHash: c.AccessHash,
			Min:        c.Min,
			Title:      c.Title,
			Username:   activeUsername(c.Username, c.Usernames),
		}
		p.Public = p.Username != ""
		return p, true
	case *tg.ChannelForbidden:
		return Peer{
			PeerID:     PeerID{Type: PeerChannel, ID: c.ID},
			Kind:       channelKind(c.Broadcast, c.Megagroup, false),
			AccessHash: c.AccessHash,
			Title:      c.Title,
		}, true
	}
	return Peer{}, false
}

func channelKind(broadcast, megagroup, forum bool) PeerKind {
	switch {
	case forum:
		return KindForum
	case megagroup:
		return KindSupergroup
	case broadcast:
		return KindChannel
	}
	// Telegram's "gigagroup" and anything newer: members talk in it.
	return KindSupergroup
}

func convertPeers(users []tg.UserClass, chats []tg.ChatClass) []Peer {
	out := make([]Peer, 0, len(users)+len(chats))
	for _, u := range users {
		if p, ok := convertUser(u); ok {
			out = append(out, p)
		}
	}
	for _, c := range chats {
		if p, ok := convertChat(c); ok {
			out = append(out, p)
		}
	}
	return out
}

// convertMessage converts a regular or service message. selfID names the
// sender where Telegram leaves it out: in a private chat a message has no
// from_id, it is from this account when outgoing and from the peer when not.
// It reports false for an empty placeholder (a deleted message).
func convertMessage(m tg.MessageClass, selfID int64) (Message, bool) {
	switch m := m.(type) {
	case *tg.Message:
		out := Message{
			ID:         m.ID,
			Peer:       convertPeerID(m.PeerID),
			Out:        m.Out,
			Date:       unix(m.Date),
			EditDate:   unix(m.EditDate),
			Text:       m.Message,
			Entities:   convertEntities(m.Entities),
			ReplyTo:    convertReply(m.ReplyTo),
			ViaBotID:   m.ViaBotID,
			PostAuthor: m.PostAuthor,
			GroupedID:  m.GroupedID,
			Media:      convertMedia(m.Media),
			TTLPeriod:  m.TTLPeriod,
			Buttons:    convertButtons(m.ReplyMarkup),
			Pinned:     m.Pinned,
			Post:       m.Post,
		}
		out.From = sender(m.FromID, out.Peer, m.Out, selfID)
		if fwd, ok := m.GetFwdFrom(); ok {
			out.Forward = convertForward(fwd)
		}
		if r, ok := m.GetReactions(); ok {
			out.Reactions = convertReactions(r)
		}
		return out, true
	case *tg.MessageService:
		out := Message{
			ID:        m.ID,
			Peer:      convertPeerID(m.PeerID),
			Out:       m.Out,
			Date:      unix(m.Date),
			ReplyTo:   convertReply(m.ReplyTo),
			TTLPeriod: m.TTLPeriod,
			Post:      m.Post,
			Action:    convertAction(m.Action),
		}
		out.From = sender(m.FromID, out.Peer, m.Out, selfID)
		if r, ok := m.GetReactions(); ok {
			out.Reactions = convertReactions(r)
		}
		return out, true
	}
	return Message{}, false
}

func sender(from tg.PeerClass, peer PeerID, out bool, selfID int64) PeerID {
	if from != nil {
		return convertPeerID(from)
	}
	if peer.Type == PeerUser && out && selfID != 0 {
		return PeerID{Type: PeerUser, ID: selfID}
	}
	// A channel post, or an anonymous group admin: sent as the chat.
	return peer
}

func convertMessages(msgs []tg.MessageClass, selfID int64) []Message {
	out := make([]Message, 0, len(msgs))
	for _, m := range msgs {
		if c, ok := convertMessage(m, selfID); ok {
			out = append(out, c)
		}
	}
	return out
}

func convertEntities(in []tg.MessageEntityClass) []Entity {
	if len(in) == 0 {
		return nil
	}
	out := make([]Entity, 0, len(in))
	for _, e := range in {
		ent := Entity{
			Kind:   snake(e.TypeName(), "messageEntity"),
			Offset: e.GetOffset(),
			Length: e.GetLength(),
		}
		switch e := e.(type) {
		case *tg.MessageEntityTextURL:
			ent.URL = e.URL
		case *tg.MessageEntityMentionName:
			ent.UserID = e.UserID
		case *tg.MessageEntityPre:
			ent.Language = e.Language
		case *tg.MessageEntityCustomEmoji:
			ent.CustomEmojiID = e.DocumentID
		}
		out = append(out, ent)
	}
	return out
}

func convertReply(r tg.MessageReplyHeaderClass) *Reply {
	switch r := r.(type) {
	case *tg.MessageReplyHeader:
		return &Reply{
			MessageID:  r.ReplyToMsgID,
			Peer:       convertPeerID(r.ReplyToPeerID),
			TopID:      r.ReplyToTopID,
			ForumTopic: r.ForumTopic,
			QuoteText:  r.QuoteText,
		}
	case *tg.MessageReplyStoryHeader:
		return &Reply{StoryPeer: convertPeerID(r.Peer), StoryID: r.StoryID}
	}
	return nil
}

func convertForward(f tg.MessageFwdHeader) *Forward {
	return &Forward{
		From:           convertPeerID(f.FromID),
		FromName:       f.FromName,
		Date:           unix(f.Date),
		ChannelPost:    f.ChannelPost,
		PostAuthor:     f.PostAuthor,
		SavedFrom:      convertPeerID(f.SavedFromPeer),
		SavedFromMsgID: f.SavedFromMsgID,
		Imported:       f.Imported,
	}
}

func convertReactions(r tg.MessageReactions) []Reaction {
	if len(r.Results) == 0 {
		return nil
	}
	out := make([]Reaction, 0, len(r.Results))
	for _, c := range r.Results {
		re := Reaction{Count: c.Count}
		_, re.Chosen = c.GetChosenOrder()
		switch x := c.Reaction.(type) {
		case *tg.ReactionEmoji:
			re.Emoji = x.Emoticon
		case *tg.ReactionCustomEmoji:
			re.CustomEmojiID = x.DocumentID
		case *tg.ReactionPaid:
			re.Paid = true
		default:
			continue
		}
		out = append(out, re)
	}
	return out
}

func convertButtons(markup tg.ReplyMarkupClass) [][]Button {
	inline, ok := markup.(*tg.ReplyInlineMarkup)
	if !ok {
		return nil
	}
	rows := make([][]Button, 0, len(inline.Rows))
	for _, row := range inline.Rows {
		out := make([]Button, 0, len(row.Buttons))
		for _, b := range row.Buttons {
			btn := Button{Text: b.Text}
			if b.Type != nil {
				btn.Kind = snake(b.Type.TypeName(), "inlineButtonType")
			}
			switch t := b.Type.(type) {
			case *tg.InlineButtonTypeURL:
				btn.URL = t.URL
			case *tg.InlineButtonTypeURLAuth:
				btn.URL = t.URL
			case *tg.InlineButtonTypeWebView:
				btn.URL = t.URL
			case *tg.InlineButtonTypeCallback:
				btn.Data = t.Data
			case *tg.InlineButtonTypeUserProfile:
				btn.UserID = t.UserID
			case *tg.InlineButtonTypeCopy:
				btn.CopyText = t.CopyText
			case *tg.InlineButtonTypeSwitchInline:
				btn.CopyText = t.Query
			}
			out = append(out, btn)
		}
		rows = append(rows, out)
	}
	return rows
}

func convertMedia(m tg.MessageMediaClass) *Media {
	switch m := m.(type) {
	case nil, *tg.MessageMediaEmpty:
		return nil
	case *tg.MessageMediaPhoto:
		out := &Media{Kind: MediaPhoto, Spoiler: m.Spoiler, Photo: convertPhoto(m.Photo)}
		if ttl, ok := m.GetTTLSeconds(); ok {
			markSelfDestruct(out, ttl)
		}
		return out
	case *tg.MessageMediaDocument:
		out := &Media{Kind: MediaDocument, Spoiler: m.Spoiler, Document: convertDocument(m.Document)}
		if ttl, ok := m.GetTTLSeconds(); ok {
			markSelfDestruct(out, ttl)
		}
		return out
	case *tg.MessageMediaContact:
		return &Media{Kind: MediaContact, Contact: &Contact{
			Phone: m.PhoneNumber, FirstName: m.FirstName, LastName: m.LastName, VCard: m.Vcard, UserID: m.UserID,
		}}
	case *tg.MessageMediaGeo:
		return &Media{Kind: MediaGeo, Geo: convertGeo(m.Geo)}
	case *tg.MessageMediaGeoLive:
		out := &Media{Kind: MediaGeoLive, Geo: convertGeo(m.Geo)}
		if out.Geo == nil {
			out.Geo = &Geo{}
		}
		out.Geo.LivePeriod, out.Geo.Heading = m.Period, m.Heading
		return out
	case *tg.MessageMediaVenue:
		return &Media{Kind: MediaVenue, Geo: convertGeo(m.Geo), Venue: &Venue{
			Title: m.Title, Address: m.Address, Provider: m.Provider, VenueID: m.VenueID, Type: m.VenueType,
		}}
	case *tg.MessageMediaPoll:
		return &Media{Kind: MediaPoll, Poll: convertPoll(m.Poll, m.Results)}
	case *tg.MessageMediaGame:
		return &Media{Kind: MediaGame, Title: m.Game.Title, Description: m.Game.Description}
	case *tg.MessageMediaInvoice:
		return &Media{
			Kind: MediaInvoice, Title: m.Title, Description: m.Description,
			Currency: m.Currency, TotalAmount: m.TotalAmount,
		}
	case *tg.MessageMediaWebPage:
		out := &Media{Kind: MediaWebPage}
		if page, ok := m.Webpage.(*tg.WebPage); ok {
			out.URL, out.Title, out.Description = page.URL, page.Title, page.Description
		}
		return out
	case *tg.MessageMediaDice:
		return &Media{Kind: MediaDice, Emoji: m.Emoticon, Value: m.Value}
	case *tg.MessageMediaUnsupported:
		return &Media{Kind: MediaUnsupported}
	}
	return &Media{Kind: snake(m.TypeName(), "messageMedia")}
}

// markSelfDestruct records the timer and removes every file location, so
// that view-once and timed media cannot be fetched by any later code: the
// sender chose that it leaves no copy.
func markSelfDestruct(m *Media, ttl int) {
	m.SelfDestruct, m.TTLSeconds = true, ttl
	if m.Photo != nil {
		m.Photo.File = FileRef{}
	}
	if m.Document != nil {
		m.Document.File, m.Document.Thumb = FileRef{}, FileRef{}
	}
}

// largestSize picks the biggest downloadable size of a photo or thumbnail.
// Stripped and path sizes are inline previews, not files.
func largestSize(sizes []tg.PhotoSizeClass) (typ string, w, h int, bytes int64) {
	for _, s := range sizes {
		var (
			t      string
			sw, sh int
			sb     int64
		)
		switch s := s.(type) {
		case *tg.PhotoSize:
			t, sw, sh, sb = s.Type, s.W, s.H, int64(s.Size)
		case *tg.PhotoCachedSize:
			t, sw, sh, sb = s.Type, s.W, s.H, int64(len(s.Bytes))
		case *tg.PhotoSizeProgressive:
			t, sw, sh = s.Type, s.W, s.H
			for _, n := range s.Sizes {
				sb = max(sb, int64(n))
			}
		default:
			continue
		}
		if typ == "" || sw*sh > w*h || (sw*sh == w*h && sb > bytes) {
			typ, w, h, bytes = t, sw, sh, sb
		}
	}
	return typ, w, h, bytes
}

func convertPhoto(p tg.PhotoClass) *Photo {
	photo, ok := p.(*tg.Photo)
	if !ok {
		return nil
	}
	out := &Photo{ID: photo.ID, Date: unix(photo.Date)}
	typ, w, h, size := largestSize(photo.Sizes)
	out.Width, out.Height, out.Size = w, h, size
	if typ != "" {
		out.File = FileRef{
			Photo: true, ID: photo.ID, AccessHash: photo.AccessHash,
			FileReference: photo.FileReference, DC: photo.DCID, Size: typ,
		}
	}
	return out
}

func convertDocument(d tg.DocumentClass) *Document {
	doc, ok := d.(*tg.Document)
	if !ok {
		return nil
	}
	out := &Document{
		ID: doc.ID, Date: unix(doc.Date), Kind: DocFile, MimeType: doc.MimeType, Size: doc.Size,
		File: FileRef{ID: doc.ID, AccessHash: doc.AccessHash, FileReference: doc.FileReference, DC: doc.DCID},
	}
	if typ, _, _, _ := largestSize(doc.Thumbs); typ != "" {
		out.Thumb = out.File
		out.Thumb.Size = typ
	}
	var sticker, animated, video, round, audio, voice bool
	for _, a := range doc.Attributes {
		switch a := a.(type) {
		case *tg.DocumentAttributeFilename:
			out.FileName = a.FileName
		case *tg.DocumentAttributeImageSize:
			if out.Width == 0 {
				out.Width, out.Height = a.W, a.H
			}
		case *tg.DocumentAttributeSticker:
			sticker, out.StickerEmoji = true, a.Alt
		case *tg.DocumentAttributeCustomEmoji:
			sticker, out.StickerEmoji = true, a.Alt
		case *tg.DocumentAttributeAnimated:
			animated = true
		case *tg.DocumentAttributeVideo:
			video, round = true, a.RoundMessage
			out.Duration, out.Width, out.Height = a.Duration, a.W, a.H
		case *tg.DocumentAttributeAudio:
			audio, voice = true, a.Voice
			out.Duration, out.Performer, out.Title = float64(a.Duration), a.Performer, a.Title
		}
	}
	// The order Telegram Desktop's export decides in: a sticker may also be
	// a video, a GIF is a video marked animated.
	switch {
	case sticker:
		out.Kind = DocSticker
	case round:
		out.Kind = DocRound
	case animated:
		out.Kind = DocAnimation
	case video:
		out.Kind = DocVideo
	case voice:
		out.Kind = DocVoice
	case audio:
		out.Kind = DocAudio
	}
	return out
}

func convertGeo(g tg.GeoPointClass) *Geo {
	point, ok := g.(*tg.GeoPoint)
	if !ok {
		return nil
	}
	return &Geo{Lat: point.Lat, Long: point.Long, AccuracyRadius: point.AccuracyRadius}
}

func convertPoll(p tg.Poll, r tg.PollResults) *Poll {
	out := &Poll{
		ID: p.ID, Question: p.Question.Text, Closed: p.Closed, Quiz: p.Quiz,
		MultipleChoice: p.MultipleChoice, PublicVoters: p.PublicVoters, TotalVoters: r.TotalVoters,
	}
	for _, a := range p.Answers {
		answer, ok := a.(*tg.PollAnswer)
		if !ok {
			continue
		}
		pa := PollAnswer{Text: answer.Text.Text}
		for _, v := range r.Results {
			if bytes.Equal(v.Option, answer.Option) {
				pa.Voters, pa.Chosen, pa.Correct = v.Voters, v.Chosen, v.Correct
			}
		}
		out.Answers = append(out.Answers, pa)
	}
	return out
}

func convertPeerIDs(in []tg.PeerClass) []PeerID {
	out := make([]PeerID, 0, len(in))
	for _, p := range in {
		if id := convertPeerID(p); !id.IsZero() {
			out = append(out, id)
		}
	}
	return out
}

func convertAction(a tg.MessageActionClass) *Action {
	if a == nil {
		return nil
	}
	out := &Action{Kind: snake(a.TypeName(), "messageAction")}
	switch a := a.(type) {
	case *tg.MessageActionChatCreate:
		out.Title, out.UserIDs = a.Title, a.Users
	case *tg.MessageActionChatEditTitle:
		out.Title = a.Title
	case *tg.MessageActionChatEditPhoto:
		out.Photo = convertPhoto(a.Photo)
	case *tg.MessageActionChatAddUser:
		out.UserIDs = a.Users
	case *tg.MessageActionChatDeleteUser:
		out.UserIDs = []int64{a.UserID}
	case *tg.MessageActionChatJoinedByLink:
		out.InviterID = a.InviterID
	case *tg.MessageActionChannelCreate:
		out.Title = a.Title
	case *tg.MessageActionChatMigrateTo:
		out.ChannelID = a.ChannelID
	case *tg.MessageActionChannelMigrateFrom:
		out.Title, out.ChatID = a.Title, a.ChatID
	case *tg.MessageActionGameScore:
		out.GameID, out.Score = a.GameID, a.Score
	case *tg.MessageActionPaymentSent:
		out.Currency, out.Amount = a.Currency, a.TotalAmount
	case *tg.MessageActionPaymentSentMe:
		out.Currency, out.Amount = a.Currency, a.TotalAmount
	case *tg.MessageActionPaymentRefunded:
		out.Currency, out.Amount = a.Currency, a.TotalAmount
	case *tg.MessageActionPhoneCall:
		out.Duration, out.Video = a.Duration, a.Video
		if a.Reason != nil {
			out.DiscardReason = snake(a.Reason.TypeName(), "phoneCallDiscardReason")
		}
	case *tg.MessageActionConferenceCall:
		out.Duration, out.Video = a.Duration, a.Video
		out.Peers = convertPeerIDs(a.OtherParticipants)
		if a.Missed {
			out.DiscardReason = "missed"
		}
	case *tg.MessageActionCustomAction:
		out.Text = a.Message
	case *tg.MessageActionBotAllowed:
		out.Text = a.Domain
	case *tg.MessageActionGeoProximityReached:
		out.From, out.To, out.Distance = convertPeerID(a.FromID), convertPeerID(a.ToID), a.Distance
	case *tg.MessageActionGroupCall:
		out.Duration = a.Duration
	case *tg.MessageActionGroupCallScheduled:
		out.ScheduleDate = unix(a.ScheduleDate)
	case *tg.MessageActionInviteToGroupCall:
		out.UserIDs = a.Users
	case *tg.MessageActionSetMessagesTTL:
		out.Period = a.Period
	case *tg.MessageActionWebViewDataSent:
		out.Text = a.Text
	case *tg.MessageActionWebViewDataSentMe:
		out.Text = a.Text
	case *tg.MessageActionGiftPremium:
		out.Currency, out.Amount, out.Days, out.Text = a.Currency, a.Amount, a.Days, a.Message.Text
	case *tg.MessageActionGiftCode:
		out.Currency, out.Amount, out.Days, out.Text = a.Currency, a.Amount, a.Days, a.Message.Text
	case *tg.MessageActionGiftStars:
		out.Currency, out.Amount, out.Stars = a.Currency, a.Amount, a.Stars
	case *tg.MessageActionGiveawayLaunch:
		out.Stars = a.Stars
	case *tg.MessageActionPrizeStars:
		out.Stars = a.Stars
	case *tg.MessageActionTopicCreate:
		out.Title = a.Title
	case *tg.MessageActionTopicEdit:
		out.Title = a.Title
		if v, ok := a.GetClosed(); ok {
			out.Closed = &v
		}
		if v, ok := a.GetHidden(); ok {
			out.Hidden = &v
		}
	case *tg.MessageActionSuggestProfilePhoto:
		out.Photo = convertPhoto(a.Photo)
	case *tg.MessageActionRequestedPeer:
		out.Peers = convertPeerIDs(a.Peers)
	case *tg.MessageActionBoostApply:
		out.Boosts = a.Boosts
	}
	return out
}

func convertDialog(d *tg.Dialog) Dialog {
	out := Dialog{
		Peer:            Peer{PeerID: convertPeerID(d.Peer)},
		TopMessage:      d.TopMessage,
		UnreadCount:     d.UnreadCount,
		UnreadMark:      d.UnreadMark,
		ReadInboxMaxID:  d.ReadInboxMaxID,
		ReadOutboxMaxID: d.ReadOutboxMaxID,
		MuteUntil:       unix(d.NotifySettings.MuteUntil),
		FolderID:        d.FolderID,
		Archived:        d.FolderID == archiveFolder,
		Pinned:          d.Pinned,
	}
	out.Draft, out.DraftDate = convertDraft(d.Draft)
	return out
}

// convertDraft is a chat's draft as text and when it was written: "" for
// none, with the time it was taken away where Telegram says.
func convertDraft(d tg.DraftMessageClass) (string, time.Time) {
	switch d := d.(type) {
	case *tg.DraftMessage:
		return d.Message, unix(d.Date)
	case *tg.DraftMessageEmpty:
		return "", unix(d.Date)
	}
	return "", time.Time{}
}

// archiveFolder is the id of Telegram's one peer folder, the archive. (Chat
// filters, which the apps also call folders, are something else.)
const archiveFolder = 1

// convertUpdate turns one update into the events it stands for. Updates this
// package has no event for give nothing.
func convertUpdate(u tg.UpdateClass, selfID int64, peers []Peer) []Event {
	message := func(m tg.MessageClass, edited bool) []Event {
		msg, ok := convertMessage(m, selfID)
		if !ok {
			return nil
		}
		if edited {
			return []Event{EditedMessage{Message: msg, Peers: peers}}
		}
		return []Event{NewMessage{Message: msg, Peers: peers}}
	}
	switch u := u.(type) {
	case *tg.UpdateNewMessage:
		return message(u.Message, false)
	case *tg.UpdateNewChannelMessage:
		return message(u.Message, false)
	case *tg.UpdateEditMessage:
		return message(u.Message, true)
	case *tg.UpdateEditChannelMessage:
		return message(u.Message, true)
	case *tg.UpdateDeleteMessages:
		return []Event{DeletedMessages{IDs: u.Messages}}
	case *tg.UpdateDeleteChannelMessages:
		return []Event{DeletedMessages{ChannelID: u.ChannelID, IDs: u.Messages}}
	case *tg.UpdateChannelAvailableMessages:
		return []Event{MessagesUnavailable{
			Channel: PeerID{Type: PeerChannel, ID: u.ChannelID}, AvailableMinID: u.AvailableMinID,
		}}
	case *tg.UpdateReadHistoryInbox:
		return []Event{ReadInbox{Peer: convertPeerID(u.Peer), MaxID: u.MaxID, StillUnread: u.StillUnreadCount}}
	case *tg.UpdateReadChannelInbox:
		return []Event{ReadInbox{
			Peer: PeerID{Type: PeerChannel, ID: u.ChannelID}, MaxID: u.MaxID, StillUnread: u.StillUnreadCount,
		}}
	case *tg.UpdateReadHistoryOutbox:
		return []Event{ReadOutbox{Peer: convertPeerID(u.Peer), MaxID: u.MaxID}}
	case *tg.UpdateReadChannelOutbox:
		return []Event{ReadOutbox{Peer: PeerID{Type: PeerChannel, ID: u.ChannelID}, MaxID: u.MaxID}}
	case *tg.UpdateDialogUnreadMark:
		// A mark on a Saved Messages sub-chat is not a chat of the list.
		if p, ok := u.Peer.(*tg.DialogPeer); ok && u.SavedPeerID == nil {
			return []Event{DialogUnreadMark{Peer: convertPeerID(p.Peer), Unread: u.Unread}}
		}
	case *tg.UpdateNotifySettings:
		// Only a chat's own settings; the per-kind defaults and forum
		// topics are not about one chat.
		if p, ok := u.Peer.(*tg.NotifyPeer); ok {
			return []Event{NotifySettingsChanged{
				Peer: convertPeerID(p.Peer), MuteUntil: unix(u.NotifySettings.MuteUntil),
			}}
		}
	case *tg.UpdateFolderPeers:
		out := make([]Event, 0, len(u.FolderPeers))
		for _, fp := range u.FolderPeers {
			out = append(out, FolderChanged{
				Peer: convertPeerID(fp.Peer), FolderID: fp.FolderID, Archived: fp.FolderID == archiveFolder,
			})
		}
		return out
	case *tg.UpdateDraftMessage:
		// A chat's own draft; a forum topic's, or one of a Saved Messages
		// sub-chat, is not a chat of the list.
		if u.TopMsgID == 0 && u.SavedPeerID == nil {
			text, date := convertDraft(u.Draft)
			return []Event{DraftChanged{Peer: convertPeerID(u.Peer), Text: text, Date: date}}
		}
	case *tg.UpdateMessageReactions:
		return []Event{ReactionsChanged{
			Peer: convertPeerID(u.Peer), MessageID: u.MsgID, Reactions: convertReactions(u.Reactions),
		}}
	}
	return nil
}
