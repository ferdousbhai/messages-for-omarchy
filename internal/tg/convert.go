package tg

import (
	"bytes"
	"strconv"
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
		return Peer{PeerID: PeerID{Type: PeerChat, ID: c.ID}, Kind: KindGroup, Title: c.Title, Left: c.Left}, true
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
			Left:       c.Left,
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
			Media:      convertMedia(m.Media),
			TTLPeriod:  m.TTLPeriod,
			Buttons:    convertButtons(m.ReplyMarkup),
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
		return &Reply{MessageID: r.ReplyToMsgID, Peer: convertPeerID(r.ReplyToPeerID)}
	case *tg.MessageReplyStoryHeader:
		return &Reply{} // a reply to a story: to no message
	}
	return nil
}

func convertForward(f tg.MessageFwdHeader) *Forward {
	return &Forward{
		From:      convertPeerID(f.FromID),
		FromName:  f.FromName,
		Date:      unix(f.Date),
		SavedFrom: convertPeerID(f.SavedFromPeer),
	}
}

func convertReactions(r tg.MessageReactions) []Reaction {
	if len(r.Results) == 0 {
		return nil
	}
	out := make([]Reaction, 0, len(r.Results))
	at := make(map[string]int, len(r.Results))
	for _, c := range r.Results {
		re, key := reaction(c.Reaction)
		if key == "" {
			continue
		}
		re.Count = c.Count
		at[key] = len(out)
		out = append(out, re)
	}
	// Who chose which, as Telegram Desktop's export lists them.
	for _, p := range r.RecentReactions {
		if _, key := reaction(p.Reaction); key != "" {
			if i, ok := at[key]; ok {
				out[i].Recent = append(out[i].Recent, Reactor{From: convertPeerID(p.PeerID), Date: unix(p.Date)})
			}
		}
	}
	return out
}

// reaction is what a reaction is, without how many chose it, and a key
// that tells it apart from the others ("" for a kind not known here).
func reaction(r tg.ReactionClass) (Reaction, string) {
	switch x := r.(type) {
	case *tg.ReactionEmoji:
		return Reaction{Emoji: x.Emoticon}, "emoji " + x.Emoticon
	case *tg.ReactionCustomEmoji:
		return Reaction{CustomEmojiID: x.DocumentID}, "custom " + strconv.FormatInt(x.DocumentID, 10)
	case *tg.ReactionPaid:
		return Reaction{Paid: true}, "paid"
	}
	return Reaction{}, ""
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
			Phone: m.PhoneNumber, FirstName: m.FirstName, LastName: m.LastName, VCard: m.Vcard,
		}}
	case *tg.MessageMediaGeo:
		return &Media{Kind: MediaGeo, Geo: convertGeo(m.Geo)}
	case *tg.MessageMediaGeoLive:
		out := &Media{Kind: MediaGeoLive, Geo: convertGeo(m.Geo)}
		if out.Geo == nil {
			out.Geo = &Geo{NoPoint: true}
		}
		out.Geo.LivePeriod = m.Period
		return out
	case *tg.MessageMediaVenue:
		return &Media{Kind: MediaVenue, Geo: convertGeo(m.Geo), Venue: &Venue{Title: m.Title, Address: m.Address}}
	case *tg.MessageMediaPoll:
		return &Media{Kind: MediaPoll, Poll: convertPoll(m.Poll, m.Results)}
	case *tg.MessageMediaGame:
		return &Media{Kind: MediaGame, Title: m.Game.Title, Description: m.Game.Description}
	case *tg.MessageMediaInvoice:
		return &Media{
			Kind: MediaInvoice, Title: m.Title, Description: m.Description,
			Currency: m.Currency, TotalAmount: m.TotalAmount,
		}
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
		m.Document.File = FileRef{}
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
	out.VideoFile, out.Animated = video && !round, animated
	return out
}

func convertGeo(g tg.GeoPointClass) *Geo {
	point, ok := g.(*tg.GeoPoint)
	if !ok {
		return nil
	}
	return &Geo{Lat: point.Lat, Long: point.Long}
}

func convertPoll(p tg.Poll, r tg.PollResults) *Poll {
	out := &Poll{Question: p.Question.Text, Closed: p.Closed, TotalVoters: r.TotalVoters}
	for _, a := range p.Answers {
		answer, ok := a.(*tg.PollAnswer)
		if !ok {
			continue
		}
		pa := PollAnswer{Text: answer.Text.Text}
		for _, v := range r.Results {
			if bytes.Equal(v.Option, answer.Option) {
				pa.Voters, pa.Chosen = v.Voters, v.Chosen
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
		out.Score = a.Score
	case *tg.MessageActionPaymentSent:
		out.Currency, out.Amount = a.Currency, a.TotalAmount
		out.Recurring = recurringKind(a.RecurringInit, a.RecurringUsed)
	case *tg.MessageActionPaymentSentMe:
		out.Currency, out.Amount = a.Currency, a.TotalAmount
		out.Recurring = recurringKind(a.RecurringInit, a.RecurringUsed)
	case *tg.MessageActionPaymentRefunded:
		out.Currency, out.Amount, out.Peer, out.TransactionID = a.Currency, a.TotalAmount, convertPeerID(a.Peer), a.Charge.ID
	case *tg.MessageActionPhoneCall:
		out.Duration = a.Duration
		if a.Reason != nil {
			out.DiscardReason = snake(a.Reason.TypeName(), "phoneCallDiscardReason")
			if out.DiscardReason == "migrate_conference_call" {
				out.DiscardReason = "migrate_conference_all" // Telegram Desktop's spelling
			}
		}
	case *tg.MessageActionConferenceCall:
		out.Duration, out.Active, out.Missed = a.Duration, a.Active, a.Missed
		if len(a.OtherParticipants) > 0 {
			out.Peers = convertPeerIDs(a.OtherParticipants)
		}
	case *tg.MessageActionCustomAction:
		out.Text = a.Message
	case *tg.MessageActionBotAllowed:
		out.AttachMenu, out.FromRequest, out.Text = a.AttachMenu, a.FromRequest, a.Domain
		if app, ok := a.App.(*tg.BotApp); ok {
			out.AppID, out.AppName = app.ID, app.Title
		}
	case *tg.MessageActionSecureValuesSent:
		out.Values = convertSecureValueTypes(a.Types)
	case *tg.MessageActionSecureValuesSentMe:
		out.Values = convertSecureValueTypes(a.Values)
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
	case *tg.MessageActionSetChatTheme:
		if th, ok := a.Theme.(*tg.ChatTheme); ok {
			out.Text = th.Emoticon
		}
	case *tg.MessageActionSetChatWallPaper:
		out.Same = a.Same
	case *tg.MessageActionWebViewDataSent:
		out.Text = a.Text
	case *tg.MessageActionWebViewDataSentMe:
		out.Text = a.Text
	case *tg.MessageActionGiftPremium:
		out.Currency, out.Amount, out.Days, out.Text = a.Currency, a.Amount, a.Days, a.Message.Text
	case *tg.MessageActionGiftCode:
		out.Currency, out.Amount, out.Days, out.Text = a.Currency, a.Amount, a.Days, a.Message.Text
		out.Slug, out.Unclaimed, out.ViaGiveaway, out.Peer = a.Slug, a.Unclaimed, a.ViaGiveaway, convertPeerID(a.BoostPeer)
	case *tg.MessageActionGiveawayResults:
		out.Winners, out.UnclaimedCount, out.StarsOnly = a.WinnersCount, a.UnclaimedCount, a.Stars
	case *tg.MessageActionGiftStars:
		out.Currency, out.Amount, out.Stars = a.Currency, a.Amount, a.Stars
	case *tg.MessageActionGiveawayLaunch:
		out.Stars = a.Stars
	case *tg.MessageActionPrizeStars:
		out.Stars, out.Unclaimed, out.Peer, out.GiveawayMsgID, out.TransactionID = a.Stars, a.Unclaimed, convertPeerID(a.BoostPeer), a.GiveawayMsgID, a.TransactionID
	case *tg.MessageActionTopicCreate:
		out.Title = a.Title
	case *tg.MessageActionTopicEdit:
		out.Title = a.Title
		if icon, ok := a.GetIconEmojiID(); ok {
			out.IconEmojiID, out.HasIconEmojiID = icon, true
		}
	case *tg.MessageActionSuggestProfilePhoto:
		out.Photo = convertPhoto(a.Photo)
	case *tg.MessageActionRequestedPeer:
		out.ButtonID, out.Peers = a.ButtonID, convertPeerIDs(a.Peers)
	case *tg.MessageActionRequestedPeerSentMe:
		out.ButtonID = a.ButtonID
		for _, rp := range a.Peers {
			switch p := rp.(type) {
			case *tg.RequestedPeerUser:
				out.Peers = append(out.Peers, PeerID{Type: PeerUser, ID: p.UserID})
			case *tg.RequestedPeerChat:
				out.Peers = append(out.Peers, PeerID{Type: PeerChat, ID: p.ChatID})
			case *tg.RequestedPeerChannel:
				out.Peers = append(out.Peers, PeerID{Type: PeerChannel, ID: p.ChannelID})
			}
		}
	case *tg.MessageActionBoostApply:
		out.Boosts = a.Boosts
	}
	return out
}

func recurringKind(init, used bool) string {
	switch {
	case used:
		return "used"
	case init:
		return "init"
	}
	return ""
}

func convertSecureValueTypes(in any) []string {
	var types []tg.SecureValueTypeClass
	switch v := in.(type) {
	case []tg.SecureValueTypeClass:
		types = v
	case []tg.SecureValue:
		for _, sv := range v {
			types = append(types, sv.Type)
		}
	}
	if len(types) == 0 {
		return nil
	}
	out := make([]string, 0, len(types))
	for _, t := range types {
		switch t.(type) {
		case *tg.SecureValueTypePersonalDetails:
			out = append(out, "personal_details")
		case *tg.SecureValueTypePassport:
			out = append(out, "passport")
		case *tg.SecureValueTypeDriverLicense:
			out = append(out, "driver_license")
		case *tg.SecureValueTypeIdentityCard:
			out = append(out, "identity_card")
		case *tg.SecureValueTypeInternalPassport:
			out = append(out, "internal_passport")
		case *tg.SecureValueTypeAddress:
			out = append(out, "address_information")
		case *tg.SecureValueTypeUtilityBill:
			out = append(out, "utility_bill")
		case *tg.SecureValueTypeBankStatement:
			out = append(out, "bank_statement")
		case *tg.SecureValueTypeRentalAgreement:
			out = append(out, "rental_agreement")
		case *tg.SecureValueTypePassportRegistration:
			out = append(out, "passport_registration")
		case *tg.SecureValueTypeTemporaryRegistration:
			out = append(out, "temporary_registration")
		case *tg.SecureValueTypePhone:
			out = append(out, "phone_number")
		case *tg.SecureValueTypeEmail:
			out = append(out, "email")
		default:
			out = append(out, "")
		}
	}
	return out
}

func convertDialog(d *tg.Dialog) Dialog {
	out := Dialog{
		Peer:           Peer{PeerID: convertPeerID(d.Peer)},
		TopMessage:     d.TopMessage,
		UnreadCount:    d.UnreadCount,
		UnreadMark:     d.UnreadMark,
		ReadInboxMaxID: d.ReadInboxMaxID,
		MuteUntil:      unix(d.NotifySettings.MuteUntil),
		Archived:       d.FolderID == archiveFolder,
	}
	out.Draft, out.DraftReplyTo, out.DraftDate = convertDraft(d.Draft)
	return out
}

// convertDraft is a chat's draft as text, optional same-chat reply target ID,
// and when it was written: "" for none, with the time it was taken away where
// Telegram says.
func convertDraft(d tg.DraftMessageClass) (string, int, time.Time) {
	switch d := d.(type) {
	case *tg.DraftMessage:
		replyTo := 0
		if r, ok := d.ReplyTo.(*tg.InputReplyToMessage); ok && r.ReplyToPeerID == nil {
			replyTo = r.ReplyToMsgID
		}
		return d.Message, replyTo, unix(d.Date)
	case *tg.DraftMessageEmpty:
		return "", 0, unix(d.Date)
	}
	return "", 0, time.Time{}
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
			out = append(out, FolderChanged{Peer: convertPeerID(fp.Peer), Archived: fp.FolderID == archiveFolder})
		}
		return out
	case *tg.UpdateDraftMessage:
		// A chat's own draft; a forum topic's, or one of a Saved Messages
		// sub-chat, is not a chat of the list.
		if u.TopMsgID == 0 && u.SavedPeerID == nil {
			text, replyTo, date := convertDraft(u.Draft)
			return []Event{DraftChanged{Peer: convertPeerID(u.Peer), Text: text, ReplyTo: replyTo, Date: date}}
		}
	case *tg.UpdateMessageReactions:
		return []Event{ReactionsChanged{
			Peer: convertPeerID(u.Peer), MessageID: u.MsgID, Reactions: convertReactions(u.Reactions), Peers: peers,
		}}
	}
	return nil
}
