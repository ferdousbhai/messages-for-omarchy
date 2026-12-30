package tgarchiver

import (
	"encoding/base64"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// UnavailableEmoji is what the export writes for a custom emoji whose file
// it does not have. Custom emoji are never downloaded here.
const UnavailableEmoji = "(unavailable)"

// fetch is a message's file still to be downloaded.
type fetch struct {
	FileID int64              `json:"file_id"`
	Ref    tg.FileRef         `json:"ref"`
	Photo  bool               `json:"photo,omitempty"`
	File   tgexport.MediaFile `json:"file"` // how the file is named
}

// exportID is a peer as "from_id" and its like name it: "user123".
func exportID(id tg.PeerID) string { return string(StorePeer(id)) }

// peer is a name with its id, as known now. A deleted account, or anyone
// Telegram has not named, has no name: the export writes null.
func (n names) peer(id tg.PeerID) *tgexport.Peer {
	if id.IsZero() {
		return nil
	}
	return &tgexport.Peer{Name: n.name(id), ID: exportID(id)}
}

func (n names) name(id tg.PeerID) string {
	p, ok := n.get(id)
	if !ok || p.Deleted {
		return ""
	}
	return p.Name()
}

func (n names) users(ids []int64) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = n.name(tg.PeerID{Type: tg.PeerUser, ID: id})
	}
	return out
}

// convert is a message as the export writes it, with its file (if it has
// one to download) still a placeholder.
func (a *Archiver) convert(m *tg.Message, n names) *item {
	em := &tgexport.Message{ID: int64(m.ID), Date: m.Date, Edited: m.EditDate}
	it := &item{em: em, out: m.Out}
	if m.Action != nil {
		em.Type = tgexport.TypeService
		em.Action, em.ActionFields = convertAction(m, n)
		if !actorless[em.Action] {
			em.Actor = n.peer(m.From)
		}
		return it
	}
	em.From = n.peer(m.From)
	em.Author = m.PostAuthor
	if f := m.Forward; f != nil {
		em.ForwardedFrom = &tgexport.Peer{Name: f.FromName}
		if !f.From.IsZero() {
			em.ForwardedFrom = n.peer(f.From)
		}
		if !f.SavedFrom.IsZero() {
			em.SavedFrom = n.peer(f.SavedFrom)
		}
	}
	if r := m.ReplyTo; r != nil && r.MessageID != 0 {
		em.ReplyToMessageID = int64(r.MessageID)
		if !r.Peer.IsZero() && r.Peer != m.Peer {
			em.ReplyToPeerID = exportID(r.Peer)
		}
	}
	if m.ViaBotID != 0 {
		if bot, ok := n.get(tg.PeerID{Type: tg.PeerUser, ID: m.ViaBotID}); ok && bot.Username != "" {
			em.ViaBot = "@" + bot.Username
		}
	}
	em.Text = textParts(m.Text, m.Entities)
	em.InlineBotButtons = convertButtons(m.Buttons)
	em.Reactions = convertReactions(m.Reactions, n)
	if m.Media != nil {
		a.convertMedia(m, it)
	}
	return it
}

// convertMedia fills in what the message carries besides text.
func (a *Archiver) convertMedia(m *tg.Message, it *item) {
	em, media := it.em, m.Media
	em.MediaSpoiler = media.Spoiler
	// placeholder says why the file is not there yet, and whether it is to
	// be fetched.
	placeholder := func(ref tg.FileRef, size int64) (string, bool) {
		switch {
		case ref.IsZero():
			return tgexport.FileUnavailable, false
		case a.opts.MaxFileBytes > 0 && size > a.opts.MaxFileBytes:
			return tgexport.FileTooLarge, false
		}
		return tgexport.FileNotIncluded, true
	}
	if media.SelfDestruct {
		em.SelfDestructPeriodSeconds = int64(media.TTLSeconds)
	}
	switch media.Kind {
	case tg.MediaPhoto:
		photo := &tgexport.Photo{Path: tgexport.FileNotIncluded}
		em.Photo = photo
		p := media.Photo
		if p == nil {
			return
		}
		photo.Width, photo.Height = int64(p.Width), int64(p.Height)
		if media.SelfDestruct {
			photo.Path = tgexport.FileUnavailable // its size too goes with the file
			return
		}
		photo.FileSize = p.Size
		var get bool
		if photo.Path, get = placeholder(p.File, p.Size); get {
			it.fetch = &fetch{FileID: p.ID, Ref: p.File, Photo: true, File: tgexport.MediaFile{Date: m.Date}}
		}
	case tg.MediaDocument:
		file := &tgexport.File{Path: tgexport.FileNotIncluded}
		em.File = file
		d := media.Document
		if d == nil {
			return
		}
		file.Name, file.MimeType = d.FileName, d.MimeType
		file.StickerEmoji, file.Performer, file.Title = d.StickerEmoji, d.Performer, d.Title
		file.DurationSeconds, file.Width, file.Height = int64(d.Duration), int64(d.Width), int64(d.Height)
		if d.Kind != tg.DocFile {
			file.MediaType = d.Kind
		}
		if media.SelfDestruct {
			file.Path = tgexport.FileUnavailable
			return
		}
		file.Size = d.Size
		var get bool
		if file.Path, get = placeholder(d.File, d.Size); get {
			it.fetch = &fetch{FileID: d.ID, Ref: d.File, File: tgexport.MediaFile{
				Name: d.FileName, Ext: extension(d.MimeType), Date: m.Date,
				Video: d.VideoFile, Animated: d.Animated, Sticker: d.Kind == tg.DocSticker,
				Voice: d.Kind == tg.DocVoice, Round: d.Kind == tg.DocRound,
			}}
		}
	case tg.MediaContact:
		if c := media.Contact; c != nil {
			em.Contact = &tgexport.Contact{FirstName: c.FirstName, LastName: c.LastName, PhoneNumber: phoneNumber(c.Phone)}
			it.vcard = c.VCard
		}
	case tg.MediaGeo, tg.MediaGeoLive, tg.MediaVenue:
		// A point Telegram Desktop can't place: null, and no key at all for
		// a venue.
		switch g := media.Geo; {
		case g != nil && !g.NoPoint && validGeo(g.Lat, g.Long):
			em.Location = &tgexport.Location{Latitude: g.Lat, Longitude: g.Long}
		case media.Kind != tg.MediaVenue:
			em.Location = &tgexport.Location{NoPoint: true}
		}
		if media.Kind == tg.MediaGeoLive && media.Geo != nil {
			em.LiveLocationPeriodSeconds = int64(media.Geo.LivePeriod)
		}
		if v := media.Venue; v != nil {
			em.PlaceName, em.Address = v.Title, v.Address
		}
	case tg.MediaPoll:
		if p := media.Poll; p != nil {
			poll := &tgexport.Poll{Question: tgexport.Plain(p.Question), Closed: p.Closed, TotalVoters: int64(p.TotalVoters)}
			for _, ans := range p.Answers {
				poll.Answers = append(poll.Answers, tgexport.PollAnswer{
					Text: tgexport.Plain(ans.Text), Voters: int64(ans.Voters), Chosen: ans.Chosen,
				})
			}
			em.Poll = poll
		}
	case tg.MediaGame:
		em.GameTitle, em.GameDescription = media.Title, media.Description
	case tg.MediaInvoice:
		em.Invoice = &tgexport.Invoice{
			Title: media.Title, Description: media.Description, Amount: media.TotalAmount, Currency: media.Currency,
		}
	}
}

// phoneNumber is a contact's number with its "+". Telegram Desktop also
// spaces it by country, from a table this tool does not have.
func phoneNumber(phone string) string {
	if phone != "" && strings.Trim(phone, "0123456789") == "" {
		return "+" + phone
	}
	return phone
}

// extensions names a file that has no name of its own by its content type:
// the common ones of Qt's table, which Telegram Desktop uses.
var extensions = map[string]string{
	"video/mp4": ".mp4", "video/quicktime": ".mov", "video/webm": ".webm", "video/x-matroska": ".mkv",
	"audio/ogg": ".ogg", "audio/mpeg": ".mp3", "audio/mp4": ".m4a", "audio/x-wav": ".wav", "audio/flac": ".flac",
	"image/jpeg": ".jpg", "image/png": ".png", "image/gif": ".gif", "image/webp": ".webp",
	"application/pdf": ".pdf", "application/zip": ".zip", "application/x-tgsticker": ".tgs", "text/plain": ".txt",
}

func extension(mimeType string) string { return extensions[strings.ToLower(mimeType)] }

// entityTypes maps Telegram's entity kinds to the export's part types.
var entityTypes = map[string]string{
	"mention": "mention", "hashtag": "hashtag", "bot_command": "bot_command", "url": "link", "email": "email",
	"bold": "bold", "italic": "italic", "code": "code", "pre": "pre", "text_url": "text_link",
	"mention_name": "mention_name", "input_message_entity_mention_name": "mention_name", "phone": "phone",
	"cashtag": "cashtag", "underline": "underline", "strike": "strikethrough", "blockquote": "blockquote",
	"bank_card": "bank_card", "spoiler": "spoiler", "custom_emoji": "custom_emoji",
}

// textParts cuts a text into its formatted runs, as Telegram Desktop does:
// the entities in order, each as its own part, with plain parts between.
// An entity that starts inside an earlier one (bold inside a link), is
// empty or runs past the end is skipped, so no text is written twice.
// Offsets count UTF-16 code units.
func textParts(text string, entities []tg.Entity) []tgexport.TextPart {
	if text == "" {
		return nil
	}
	if len(entities) == 0 {
		return tgexport.Plain(text)
	}
	units := utf16.Encode([]rune(text))
	mid := func(from, n int) string {
		from = min(max(from, 0), len(units))
		to := min(max(from+n, from), len(units))
		return string(utf16.Decode(units[from:to]))
	}
	var parts []tgexport.TextPart
	offset := 0
	for _, e := range entities {
		if e.Offset < offset || e.Length <= 0 || e.Offset+e.Length > len(units) {
			continue
		}
		if e.Offset > offset {
			parts = append(parts, tgexport.TextPart{Type: "plain", Text: mid(offset, e.Offset-offset)})
		}
		part := tgexport.TextPart{Type: entityTypes[e.Kind], Text: mid(e.Offset, e.Length)}
		switch part.Type {
		case "":
			part.Type = "unknown"
		case "text_link":
			part.Href = e.URL
		case "pre":
			part.Language = e.Language
		case "mention_name":
			part.UserID = e.UserID
		case "custom_emoji":
			part.DocumentID = UnavailableEmoji
		}
		parts = append(parts, part)
		offset = e.Offset + e.Length
	}
	if offset < len(units) {
		parts = append(parts, tgexport.TextPart{Type: "plain", Text: mid(offset, len(units)-offset)})
	}
	return parts
}

func convertReactions(in []tg.Reaction, n names) []tgexport.Reaction {
	out := make([]tgexport.Reaction, 0, len(in))
	for _, r := range in {
		re := tgexport.Reaction{Count: int64(r.Count)}
		switch {
		case r.Paid:
			re.Type = "paid"
		case r.CustomEmojiID != 0:
			re.Type, re.DocumentID = "custom_emoji", UnavailableEmoji
		default:
			re.Type, re.Emoji = "emoji", r.Emoji
		}
		for _, who := range r.Recent {
			if from := n.peer(who.From); from != nil {
				re.Recent = append(re.Recent, tgexport.ReactionRecent{From: *from, Date: who.Date})
			}
		}
		out = append(out, re)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// buttonTypes maps Telegram's inline button kinds to the export's.
var buttonTypes = map[string]string{
	"url": "url", "callback": "callback", "switch_inline": "switch_inline", "game": "game", "buy": "buy",
	"url_auth": "auth", "user_profile": "user_profile", "web_view": "web_view", "copy": "copy_text",
	"disabled": "disabled", "request_phone": "request_phone", "request_geo_location": "request_location",
	"request_poll": "request_poll", "request_peer": "request_peer", "simple_web_view": "simple_web_view",
}

func convertButtons(rows [][]tg.Button) [][]tgexport.Button {
	if len(rows) == 0 {
		return nil
	}
	out := make([][]tgexport.Button, len(rows))
	for i, row := range rows {
		out[i] = make([]tgexport.Button, len(row))
		for j, b := range row {
			btn := tgexport.Button{Type: buttonTypes[b.Kind], Text: b.Text, Data: b.URL}
			switch btn.Type {
			case "":
				btn.Type = "default"
			case "callback":
				btn.DataBase64 = base64.RawURLEncoding.EncodeToString(b.Data)
			case "user_profile":
				btn.Data = strconv.FormatInt(b.UserID, 10)
			case "copy_text", "switch_inline":
				btn.Data = b.CopyText
			}
			out[i][j] = btn
		}
	}
	return out
}

// actions maps Telegram's service actions to the export's names. One that
// is not here is written under Telegram's own name, with no keys.
var actions = map[string]string{
	"chat_create": "create_group", "chat_edit_title": "edit_group_title", "chat_edit_photo": "edit_group_photo",
	"chat_delete_photo": "delete_group_photo", "chat_add_user": "invite_members",
	"chat_delete_user": "remove_members", "chat_joined_by_link": "join_group_by_link",
	"channel_create": "create_channel", "chat_migrate_to": "migrate_to_supergroup",
	"channel_migrate_from": "migrate_from_group", "pin_message": "pin_message", "history_clear": "clear_history",
	"game_score": "score_in_game", "payment_sent": "send_payment", "payment_sent_me": "send_payment",
	"payment_refunded": "refunded_payment", "phone_call": "phone_call", "conference_call": "conference_call",
	"screenshot_taken": "take_screenshot", "bot_allowed": "allow_sending_messages",
	"secure_values_sent": "send_passport_values", "secure_values_sent_me": "send_passport_values",
	"contact_sign_up": "joined_telegram", "geo_proximity_reached": "proximity_reached",
	"group_call": "group_call", "invite_to_group_call": "invite_to_group_call",
	"set_messages_ttl": "set_messages_ttl", "group_call_scheduled": "group_call_scheduled",
	"set_chat_theme": "edit_chat_theme", "chat_joined_by_request": "join_group_by_request",
	"web_view_data_sent": "send_webview_data", "web_view_data_sent_me": "send_webview_data",
	"gift_premium": "send_premium_gift", "topic_create": "topic_created", "topic_edit": "topic_edit",
	"suggest_profile_photo": "suggest_profile_photo", "requested_peer": "requested_peer",
	"requested_peer_sent_me": "requested_peer", "set_chat_wall_paper": "set_chat_wallpaper",
	"set_same_chat_wall_paper": "set_same_chat_wallpaper", "boost_apply": "boost_apply",
	"gift_code": "gift_code_prize", "giveaway_launch": "giveaway_launch", "giveaway_results": "giveaway_results",
	"gift_stars": "send_stars_gift", "prize_stars": "stars_prize",
	"custom_action": "", // free text: no "action" at all
}

// actorless are the actions Telegram Desktop writes without an "actor".
var actorless = map[string]bool{
	"send_payment": true, "allow_sending_messages": true,
	"attach_menu_bot_allowed": true, "web_app_bot_allowed": true,
	"send_passport_values": true, "proximity_reached": true,
	"send_webview_data": true, "gift_code_prize": true,
	"giveaway_launch": true, "giveaway_results": true, "refunded_payment": true,
}

// validGeo reports a point Telegram Desktop accepts (ValidGeoCoordinates);
// (0, 0) is one.
func validGeo(lat, long float64) bool {
	return !math.IsNaN(lat) && !math.IsNaN(long) && math.Abs(lat) <= 90 && math.Abs(long) <= 180
}

// convertAction is a service message's "action" and the keys that go with
// it. The message an action is about (the one pinned, the game played, the
// invoice paid) is the one the service message replies to.
func convertAction(m *tg.Message, n names) (string, []tgexport.Field) {
	act := m.Action
	name, ok := actions[act.Kind]
	if !ok {
		return act.Kind, nil
	}
	var fields []tgexport.Field
	put := func(key string, v tgexport.Value) { fields = append(fields, tgexport.Field{Key: key, Value: v}) }
	num := func(key string, v int64) { put(key, tgexport.Int(v)) }
	about := int64(0)
	if m.ReplyTo != nil {
		about = int64(m.ReplyTo.MessageID)
	}
	photo := func() {
		// The picture itself is not fetched: a group's photo is not one of
		// its messages' files.
		p := &tgexport.Photo{Path: tgexport.FileNotIncluded}
		if act.Photo != nil {
			p.FileSize, p.Width, p.Height = act.Photo.Size, int64(act.Photo.Width), int64(act.Photo.Height)
		}
		fields = append(fields, p.Fields()...)
	}
	switch name {
	case "create_group":
		put("title", tgexport.String(act.Title))
		put("members", tgexport.Names(n.users(act.UserIDs)...))
	case "edit_group_title", "create_channel", "migrate_from_group", "topic_created":
		put("title", tgexport.String(act.Title))
	case "edit_group_photo", "suggest_profile_photo":
		photo()
	case "invite_members", "remove_members", "invite_to_group_call":
		put("members", tgexport.Names(n.users(act.UserIDs)...))
	case "join_group_by_link":
		put("inviter", tgexport.NameOrNull(n.name(tg.PeerID{Type: tg.PeerUser, ID: act.InviterID})))
	case "pin_message":
		if about != 0 {
			num("message_id", about)
		}
	case "score_in_game":
		if about != 0 {
			num("game_message_id", about)
		}
		num("score", int64(act.Score))
	case "send_payment":
		num("amount", act.Amount)
		put("currency", tgexport.String(act.Currency))
		if about != 0 {
			num("invoice_message_id", about)
		}
		if act.Recurring != "" {
			put("recurring", tgexport.String(act.Recurring))
		}
	case "refunded_payment":
		num("amount", act.Amount)
		put("currency", tgexport.String(act.Currency))
		put("peer_name", tgexport.NameOrNull(n.name(act.Peer)))
		put("peer_id", tgexport.String(exportID(act.Peer)))
		put("charge_id", tgexport.String(act.TransactionID))
	case "phone_call":
		if act.Duration > 0 {
			num("duration_seconds", int64(act.Duration))
		}
		if act.DiscardReason != "" {
			put("discard_reason", tgexport.String(act.DiscardReason))
		}
	case "conference_call":
		if act.Duration > 0 {
			num("duration_seconds", int64(act.Duration))
		}
		put("is_active", tgexport.Bool(act.Active))
		put("is_missed", tgexport.Bool(act.Missed))
	case "allow_sending_messages":
		switch {
		case act.AttachMenu:
			return "attach_menu_bot_allowed", nil
		case act.FromRequest:
			return "web_app_bot_allowed", nil
		case act.AppID != 0:
			num("reason_app_id", act.AppID)
			put("reason_app_name", tgexport.String(act.AppName))
		case act.Text != "":
			put("reason_domain", tgexport.String(act.Text))
		}
	case "send_passport_values":
		vals := make([]tgexport.Value, len(act.Values))
		for i, v := range act.Values {
			vals[i] = tgexport.String(v)
		}
		put("values", tgexport.Array(vals...))
	case "proximity_reached":
		put("from", tgexport.NameOrNull(n.name(act.From)))
		put("from_id", tgexport.String(exportID(act.From)))
		put("to", tgexport.NameOrNull(n.name(act.To)))
		put("to_id", tgexport.String(exportID(act.To)))
		num("distance", int64(act.Distance))
	case "group_call":
		if act.Duration > 0 {
			num("duration", int64(act.Duration))
		}
	case "set_messages_ttl":
		num("period", int64(act.Period))
	case "group_call_scheduled":
		num("schedule_date", act.ScheduleDate.Unix())
	case "edit_chat_theme":
		if act.Text != "" {
			put("emoticon", tgexport.String(act.Text))
		}
	case "set_chat_wallpaper", "set_same_chat_wallpaper":
		if act.Same {
			name = "set_same_chat_wallpaper"
		}
		if about != 0 {
			num("message_id", about)
		}
	case "send_webview_data":
		put("button_text", tgexport.String(act.Text))
	case "send_premium_gift":
		if act.Days > 0 {
			num("days", int64(act.Days))
		}
	case "gift_code_prize":
		put("gift_code", tgexport.String(act.Slug))
		if !act.Peer.IsZero() {
			put("boost_peer_id", tgexport.String(exportID(act.Peer)))
		}
		num("days", int64(act.Days))
		put("unclaimed", tgexport.Bool(act.Unclaimed))
		put("via_giveaway", tgexport.Bool(act.ViaGiveaway))
	case "giveaway_results":
		num("winners", int64(act.Winners))
		num("unclaimed", int64(act.UnclaimedCount))
		put("stars", tgexport.Bool(act.StarsOnly))
	case "send_stars_gift":
		if act.Stars != 0 {
			num("amount_whole", act.Stars)
			num("amount_nano", 0)
		}
	case "topic_edit":
		if act.Title != "" {
			put("new_title", tgexport.String(act.Title))
		}
		if act.HasIconEmojiID {
			num("new_icon_emoji_id", act.IconEmojiID)
		}
	case "requested_peer":
		num("button_id", int64(act.ButtonID))
		ids := make([]tgexport.Value, len(act.Peers))
		for i, p := range act.Peers {
			ids[i] = tgexport.Int(p.ID)
		}
		put("peers", tgexport.Stringified(tgexport.Array(ids...)))
	case "boost_apply":
		num("boosts", int64(act.Boosts))
	case "stars_prize":
		put("boost_peer_id", tgexport.String(exportID(act.Peer)))
		put("boost_peer_name", tgexport.NameOrNull(n.name(act.Peer)))
		num("stars", act.Stars)
		put("is_unclaimed", tgexport.Bool(act.Unclaimed))
		num("giveaway_msg_id", int64(act.GiveawayMsgID))
		put("transaction_id", tgexport.String(act.TransactionID))
	case "":
		put("information_text", tgexport.String(act.Text))
	}
	return name, fields
}
