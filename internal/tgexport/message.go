package tgexport

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"time"
)

// The values of a message's "type".
const (
	TypeMessage     = "message"
	TypeService     = "service"
	TypeUnsupported = "unsupported" // written with its id only
)

// What "photo", "file", "thumbnail" and "contact_vcard" hold when the file
// itself is not in the folder: Telegram Desktop's own wording, which other
// tools reading an export recognise.
const (
	FileUnavailable = "(File unavailable, please try again later)"
	FileTooLarge    = "(File exceeds maximum size. Change data exporting settings to download.)"
	FileNotIncluded = "(File not included. Change data exporting settings to download.)"
)

const (
	messageIndent = 2 // the "{" of a message in "messages"
	fieldIndent   = 3 // its keys
)

// Peer is a name with the id it belongs to, as "from"/"from_id",
// "actor"/"actor_id" and "forwarded_from"/"forwarded_from_id" give them.
// An empty Name is written as null (a deleted account). ID is "user123",
// "chat123" or "channel123"; an empty one is left out.
type Peer struct {
	Name string
	ID   string
}

// Message is one entry of "messages". Fields are written in the order
// Telegram Desktop writes them, whatever order they are set in; an empty
// field is left out unless noted. A Message read from a file also carries,
// unseen, the keys this package does not know and the order all its keys
// came in, and writes them back in place.
type Message struct {
	ID   int64
	Type string // "" picks "service" when Actor, Action or ActionFields is set, else "message"
	// Date is written as "date" (local time, no zone) and "date_unixtime".
	Date   time.Time
	Edited time.Time // zero: never edited

	// Service messages. ActionFields are the keys that belong to the action
	// ("title", "members", "message_id", "duration_seconds",
	// "discard_reason", "inviter", "new_title", ...), written in the order
	// the table in actions.go gives for Action.
	Actor        *Peer
	Action       string
	ActionFields []Field

	// Ordinary messages.
	From             *Peer
	Author           string // "author": a channel post's signature
	ForwardedFrom    *Peer  // the name alone when the sender hides the account
	SavedFrom        *Peer  // "saved_from": only Name is written
	ReplyToMessageID int64
	ReplyToPeerID    string // with ReplyToMessageID, a reply to another chat
	ViaBot           string // "@name"

	// Media: at most one kind.
	Photo                     *Photo
	File                      *File
	MediaSpoiler              bool  // "media_spoiler": true
	SelfDestructPeriodSeconds int64 // of a photo or file
	Contact                   *Contact
	PlaceName, Address        string // a venue, with Location
	Location                  *Location
	LiveLocationPeriodSeconds int64
	GameTitle                 string
	GameDescription           string
	GameLink                  string
	Invoice                   *Invoice
	Poll                      *Poll
	TodoList                  *TodoList
	Giveaway                  *Giveaway
	GiveawayResults           *GiveawayResults
	PaidStarsAmount           *int64 // "paid_stars_amount": paid media

	// Text is written twice, as the export does: "text" (a string, or an
	// array mixing strings and objects once anything is formatted) and
	// "text_entities" (every part as an object). RichMessage, when set,
	// replaces both with "rich_message".
	Text             []TextPart
	RichMessage      *Value
	InlineBotButtons [][]Button
	Reactions        []Reaction

	keep   *kept
	date   isoDate
	edited isoDate
	text   *textAsRead
}

// textAsRead is a "text" that is not what "text_entities" beside it would
// give (another tool's file): kept so that an unchanged text is written back
// as it was.
type textAsRead struct {
	parts []TextPart
	value Value
}

// Photo is a photo, or the picture of a group-photo action.
type Photo struct {
	Path     string // "photo": the relative path, or one of the File* placeholders
	FileSize int64  // "photo_file_size", always written
	Width    int64  // "width" and "height" are written when both are known
	Height   int64
}

// File is a document of any kind.
type File struct {
	Path      string // "file": the relative path, or one of the File* placeholders
	Name      string // "file_name"
	Size      int64  // "file_size", always written
	Thumbnail *Thumbnail
	// MediaType is "sticker", "video_message", "voice_message", "animation",
	// "video_file" or "audio_file"; empty for any other file.
	MediaType       string
	StickerEmoji    string
	Performer       string // of an audio file
	Title           string
	MimeType        string
	DurationSeconds int64
	Width           int64
	Height          int64
}

// Thumbnail is a file's preview: "thumbnail" and "thumbnail_file_size".
type Thumbnail struct {
	Path string
	Size int64
}

// Contact is a shared contact: "contact_information", and the vCard file
// when Telegram sent one ("contact_vcard", "contact_vcard_file_size").
type Contact struct {
	FirstName   string
	LastName    string
	PhoneNumber string // as Telegram Desktop formats it: see the package comment
	VCard       string // relative path or placeholder
	VCardSize   int64

	keep *kept
}

// Location is "location_information". Latitude and Longitude are written
// with six decimals. NoPoint writes null: a location message without a
// usable point.
type Location struct {
	Latitude  float64
	Longitude float64
	NoPoint   bool

	keep *kept
}

// Invoice is "invoice_information". Telegram Desktop writes the object
// inside a string; AsObject is set when a file holds it as a plain object,
// and keeps it so.
type Invoice struct {
	Title            string
	Description      string
	Amount           int64
	Currency         string
	ReceiptMessageID int64
	AsObject         bool

	keep *kept
}

// Poll is "poll".
type Poll struct {
	Question    []TextPart
	Closed      bool
	TotalVoters int64
	Answers     []PollAnswer

	keep *kept
}

type PollAnswer struct {
	Text   []TextPart
	Voters int64
	Chosen bool

	keep *kept
}

// TodoList is "todo_list". Its items are written under "answers".
type TodoList struct {
	Title             []TextPart
	OthersCanAppend   bool
	OthersCanComplete bool
	Items             []TodoItem

	keep *kept
}

type TodoItem struct {
	Text []TextPart
	ID   int64

	keep *kept
}

// Giveaway is "giveaway_information".
type Giveaway struct {
	Quantity           int64
	Months             int64
	UntilDate          time.Time
	Channels           []int64
	Countries          []string
	AdditionalPrize    string
	Stars              int64
	OnlyNewSubscribers bool

	keep  *kept
	until isoDate
}

// GiveawayResults is "giveaway_results".
type GiveawayResults struct {
	Channel              int64
	Winners              []int64
	AdditionalPrize      string
	UntilDate            time.Time
	LaunchMessageID      int64
	AdditionalPeersCount int64
	WinnersCount         int64
	UnclaimedCount       int64
	Months               int64
	Stars                int64
	Refunded             bool
	OnlyNewSubscribers   bool

	keep  *kept
	until isoDate
}

// TextPart is a run of text with one kind of formatting. Type is "plain",
// "bold", "italic", "underline", "strikethrough", "spoiler", "code", "pre",
// "blockquote", "link", "text_link", "mention", "mention_name", "hashtag",
// "cashtag", "bot_command", "email", "phone", "bank_card", "ton_address",
// "custom_emoji" or "unknown". Five types carry one more key.
type TextPart struct {
	Type       string
	Text       string
	Href       string // text_link: "href"
	Language   string // pre: "language"
	UserID     int64  // mention_name: "user_id"
	DocumentID string // custom_emoji: "document_id", the emoji's file path
	Collapsed  bool   // blockquote: "collapsed"

	keep *kept
}

// Plain is unformatted text as a message's Text.
func Plain(text string) []TextPart {
	if text == "" {
		return nil
	}
	return []TextPart{{Type: "plain", Text: text}}
}

// Button is one of "inline_bot_buttons". Type is "default", "url",
// "callback", "callback_with_password", "request_phone", "request_location",
// "request_poll", "request_peer", "switch_inline", "switch_inline_same",
// "game", "buy", "auth", "user_profile", "web_view", "simple_web_view",
// "copy_text" or "disabled".
type Button struct {
	Type string
	Text string
	// Data is "data": a URL, a query, whatever the type carries. A callback
	// button has its bytes in DataBase64 instead ("dataBase64": URL-safe
	// base64 without padding), and an empty "data" after it.
	Data        string
	DataBase64  string
	ForwardText string
	ButtonID    int64

	keep *kept
}

// Reaction is one of "reactions". Type is "emoji" (with Emoji),
// "custom_emoji" (with DocumentID, the emoji's file path) or "paid".
type Reaction struct {
	Type       string
	Count      int64
	Emoji      string
	DocumentID string
	Recent     []ReactionRecent

	keep *kept
}

// ReactionRecent is who reacted. Its date has no unix time beside it in the
// export, so it is read as local time in the store's zone.
type ReactionRecent struct {
	From Peer
	Date time.Time

	keep *kept
	date isoDate
}

// Encode is m as it stands in "messages": from "{" to "}", indented for
// its place there.
func (m *Message) Encode(loc *time.Location) []byte {
	return m.value(loc).AppendJSON(nil, messageIndent)
}

// DecodeMessage reads one entry of "messages". It fails on a key whose
// value is not of the kind Telegram Desktop writes; the store still keeps
// such a message as it is.
func DecodeMessage(raw []byte, loc *time.Location) (*Message, error) {
	v, err := ParseValue(raw, messageIndent)
	if err != nil {
		return nil, err
	}
	return messageFromValue(v, loc)
}

func (m *Message) kind() string {
	switch {
	case m.Type != "":
		return m.Type
	case m.Actor != nil || m.Action != "" || len(m.ActionFields) > 0:
		return TypeService
	}
	return TypeMessage
}

func (m *Message) value(loc *time.Location) Value {
	e := &enc{k: m.keep}
	kind := m.kind()
	e.put("id", Int(m.ID))
	e.put("type", String(kind))
	if kind == TypeUnsupported {
		return e.object()
	}
	e.put("date", String(m.date.format(m.Date, loc)))
	if !e.legacy("date_unixtime", "date") {
		e.put("date_unixtime", String(strconv.FormatInt(m.Date.Unix(), 10)))
	}
	if !m.Edited.IsZero() {
		e.put("edited", String(m.edited.format(m.Edited, loc)))
		if !e.legacy("edited_unixtime", "edited") {
			e.put("edited_unixtime", String(strconv.FormatInt(m.Edited.Unix(), 10)))
		}
	}
	if kind == TypeService {
		e.peer("actor", m.Actor)
		e.str("action", m.Action)
		for _, f := range sortedActionFields(m.Action, m.ActionFields) {
			e.put(f.Key, f.Value)
		}
	} else {
		e.peer("from", m.From)
		e.str("author", m.Author)
		e.peer("forwarded_from", m.ForwardedFrom)
		if m.SavedFrom != nil {
			e.put("saved_from", NameOrNull(m.SavedFrom.Name))
		}
		if m.ReplyToMessageID != 0 {
			e.put("reply_to_message_id", Int(m.ReplyToMessageID))
			e.str("reply_to_peer_id", m.ReplyToPeerID)
		}
		e.str("via_bot", m.ViaBot)
		m.media(e, loc)
	}
	switch {
	case m.RichMessage != nil:
		e.put("rich_message", *m.RichMessage)
	case m.text != nil && slices.Equal(m.text.parts, m.Text):
		e.put("text", m.text.value)
		e.put("text_entities", entitiesValue(m.Text))
	default:
		e.put("text", textValue(m.Text, 0))
		if !e.legacy("text_entities", "text") {
			e.put("text_entities", entitiesValue(m.Text))
		}
	}
	if len(m.InlineBotButtons) > 0 {
		rows := make([]Value, len(m.InlineBotButtons))
		for i, row := range m.InlineBotButtons {
			buttons := make([]Value, len(row))
			for j := range row {
				buttons[j] = row[j].value()
			}
			rows[i] = Array(buttons...)
		}
		e.put("inline_bot_buttons", Array(rows...))
	}
	if len(m.Reactions) > 0 {
		list := make([]Value, len(m.Reactions))
		for i := range m.Reactions {
			list[i] = m.Reactions[i].value(loc)
		}
		// One column further right than anything else in a message: the
		// export's own quirk.
		e.put("reactions", Array(list...).shifted(1))
	}
	return e.object()
}

// peer writes a name and its id: null for an empty name, no id key for an
// empty id.
func (e *enc) peer(label string, p *Peer) {
	if p == nil {
		return
	}
	e.put(label, NameOrNull(p.Name))
	e.str(label+"_id", p.ID)
}

// legacy reports that the object was read from an export too old to have
// key (it has sibling, which goes with it now): such a key is not added.
func (e *enc) legacy(key, sibling string) bool {
	return e.k != nil && e.k.had(sibling) && !e.k.had(key)
}

// size writes a file size, always: but a zero one is not added to an object
// read without it.
func (e *enc) size(key, sibling string, n int64) {
	if n != 0 || !e.legacy(key, sibling) {
		e.put(key, Int(n))
	}
}

func (m *Message) media(e *enc, loc *time.Location) {
	if p := m.Photo; p != nil {
		p.put(e)
	}
	if f := m.File; f != nil {
		e.str("file", f.Path)
		e.str("file_name", f.Name)
		e.size("file_size", "file", f.Size)
		if t := f.Thumbnail; t != nil {
			e.str("thumbnail", t.Path)
			e.size("thumbnail_file_size", "thumbnail", t.Size)
		}
		e.str("media_type", f.MediaType)
		e.str("sticker_emoji", f.StickerEmoji)
		e.str("performer", f.Performer)
		e.str("title", f.Title)
		e.str("mime_type", f.MimeType)
		e.num("duration_seconds", f.DurationSeconds)
		if f.Width != 0 && f.Height != 0 {
			e.put("width", Int(f.Width))
			e.put("height", Int(f.Height))
		}
	}
	if m.MediaSpoiler {
		e.put("media_spoiler", Bool(true))
	}
	e.num("self_destruct_period_seconds", m.SelfDestructPeriodSeconds)
	if c := m.Contact; c != nil {
		ce := &enc{k: c.keep}
		ce.put("first_name", String(c.FirstName))
		ce.put("last_name", String(c.LastName))
		ce.put("phone_number", String(c.PhoneNumber))
		e.put("contact_information", ce.object())
		if c.VCard != "" {
			e.put("contact_vcard", String(c.VCard))
			e.put("contact_vcard_file_size", Int(c.VCardSize))
		}
	}
	e.str("place_name", m.PlaceName)
	e.str("address", m.Address)
	if l := m.Location; l != nil {
		if l.NoPoint {
			e.put("location_information", Null())
		} else {
			le := &enc{k: l.keep}
			le.put("latitude", Float(l.Latitude))
			le.put("longitude", Float(l.Longitude))
			e.put("location_information", le.object())
		}
	}
	e.num("live_location_period_seconds", m.LiveLocationPeriodSeconds)
	e.str("game_title", m.GameTitle)
	e.str("game_description", m.GameDescription)
	e.str("game_link", m.GameLink)
	if in := m.Invoice; in != nil {
		ie := &enc{k: in.keep}
		ie.put("title", String(in.Title))
		ie.put("description", String(in.Description))
		ie.put("amount", Int(in.Amount))
		ie.put("currency", String(in.Currency))
		ie.num("receipt_message_id", in.ReceiptMessageID)
		if in.AsObject {
			e.put("invoice_information", ie.object())
		} else {
			e.put("invoice_information", Stringified(ie.object()))
		}
	}
	if p := m.Poll; p != nil {
		pe := &enc{k: p.keep}
		// Formatted text inside a poll or a to-do list sits one column
		// left of where the rest of the file would put it.
		pe.put("question", textValue(p.Question, -1))
		pe.put("closed", Bool(p.Closed))
		pe.put("total_voters", Int(p.TotalVoters))
		answers := make([]Value, len(p.Answers))
		for i, a := range p.Answers {
			ae := &enc{k: a.keep}
			ae.put("text", textValue(a.Text, -1))
			ae.put("voters", Int(a.Voters))
			ae.put("chosen", Bool(a.Chosen))
			answers[i] = ae.object()
		}
		pe.put("answers", Array(answers...))
		e.put("poll", pe.object())
	}
	if t := m.TodoList; t != nil {
		te := &enc{k: t.keep}
		te.put("title", textValue(t.Title, -1))
		te.put("others_can_append", Bool(t.OthersCanAppend))
		te.put("others_can_complete", Bool(t.OthersCanComplete))
		te.put("answers", TodoItems(t.Items))
		e.put("todo_list", te.object())
	}
	if g := m.Giveaway; g != nil {
		ge := &enc{k: g.keep}
		ge.put("quantity", Int(g.Quantity))
		ge.put("months", Int(g.Months))
		ge.put("until_date", String(g.until.format(g.UntilDate, loc)))
		ge.put("channels", intsValue(g.Channels))
		countries := make([]Value, len(g.Countries))
		for i, c := range g.Countries {
			countries[i] = String(c)
		}
		ge.put("countries", Array(countries...))
		ge.put("additional_prize", String(g.AdditionalPrize))
		ge.put("stars", Int(g.Stars))
		ge.put("is_only_new_subscribers", Bool(g.OnlyNewSubscribers))
		e.put("giveaway_information", ge.object())
	}
	if g := m.GiveawayResults; g != nil {
		ge := &enc{k: g.keep}
		ge.put("channel", Int(g.Channel))
		ge.put("winners", intsValue(g.Winners))
		ge.put("additional_prize", String(g.AdditionalPrize))
		ge.put("until_date", String(g.until.format(g.UntilDate, loc)))
		ge.put("launch_message_id", Int(g.LaunchMessageID))
		ge.put("additional_peers_count", Int(g.AdditionalPeersCount))
		ge.put("winners_count", Int(g.WinnersCount))
		ge.put("unclaimed_count", Int(g.UnclaimedCount))
		ge.put("months", Int(g.Months))
		ge.put("stars", Int(g.Stars))
		ge.put("is_refunded", Bool(g.Refunded))
		ge.put("is_only_new_subscribers", Bool(g.OnlyNewSubscribers))
		e.put("giveaway_results", ge.object())
	}
	if m.PaidStarsAmount != nil {
		e.put("paid_stars_amount", Int(*m.PaidStarsAmount))
	}
}

func (p *Photo) put(e *enc) {
	e.str("photo", p.Path)
	e.size("photo_file_size", "photo", p.FileSize)
	if p.Width != 0 && p.Height != 0 {
		e.put("width", Int(p.Width))
		e.put("height", Int(p.Height))
	}
}

// Fields is the photo as the keys of a "edit_group_photo" or
// "suggest_profile_photo" action.
func (p *Photo) Fields() []Field {
	e := &enc{}
	p.put(e)
	return e.fields
}

func intsValue(ns []int64) Value {
	items := make([]Value, len(ns))
	for i, n := range ns {
		items[i] = Int(n)
	}
	return Array(items...)
}

// TodoItems is a to-do list's items as the export writes them: under
// "answers" in a list, under "items" in a "todo_append_tasks" action.
func TodoItems(items []TodoItem) Value {
	out := make([]Value, len(items))
	for i, it := range items {
		ie := &enc{k: it.keep}
		ie.put("text", textValue(it.Text, -1))
		ie.put("id", Int(it.ID))
		out[i] = ie.object()
	}
	return Array(out...)
}

// textValue is parts as "text" has them: a plain string while nothing is
// formatted, else an array of strings (plain runs) and objects.
func textValue(parts []TextPart, shift int8) Value {
	if len(parts) == 0 {
		return String("")
	}
	if len(parts) == 1 && parts[0].Type == "plain" {
		return String(parts[0].Text)
	}
	items := make([]Value, len(parts))
	for i := range parts {
		if parts[i].Type == "plain" {
			items[i] = String(parts[i].Text)
		} else {
			items[i] = parts[i].value()
		}
	}
	return Array(items...).shifted(shift)
}

// entitiesValue is parts as "text_entities" has them: each one an object.
func entitiesValue(parts []TextPart) Value {
	if len(parts) == 0 {
		return InlineArray()
	}
	items := make([]Value, len(parts))
	for i := range parts {
		items[i] = parts[i].value()
	}
	return Array(items...)
}

func (p *TextPart) value() Value {
	e := &enc{k: p.keep}
	e.put("type", String(p.Type))
	e.put("text", String(p.Text))
	// Each of these is written for its type even when empty; a part read
	// without it (an older export) stays without.
	always := func(key, forType string) bool {
		return p.Type == forType && !e.legacy(key, "type")
	}
	if p.UserID != 0 {
		e.put("user_id", Int(p.UserID))
	}
	if p.DocumentID != "" || always("document_id", "custom_emoji") {
		e.put("document_id", String(p.DocumentID))
	}
	if p.Language != "" || always("language", "pre") {
		e.put("language", String(p.Language))
	}
	if p.Href != "" || always("href", "text_link") {
		e.put("href", String(p.Href))
	}
	if p.Collapsed || always("collapsed", "blockquote") {
		e.put("collapsed", Bool(p.Collapsed))
	}
	return e.object()
}

func (b *Button) value() Value {
	e := &enc{k: b.keep}
	e.put("type", String(b.Type))
	e.str("text", b.Text)
	if b.DataBase64 != "" {
		e.put("dataBase64", String(b.DataBase64))
		e.put("data", String(b.Data))
	} else {
		e.str("data", b.Data)
	}
	e.str("forward_text", b.ForwardText)
	e.num("button_id", b.ButtonID)
	return e.object()
}

func (r *Reaction) value(loc *time.Location) Value {
	e := &enc{k: r.keep}
	e.put("type", String(r.Type))
	e.put("count", Int(r.Count))
	if r.Emoji != "" || r.Type == "emoji" {
		e.put("emoji", String(r.Emoji))
	}
	if r.DocumentID != "" || r.Type == "custom_emoji" {
		e.put("document_id", String(r.DocumentID))
	}
	if len(r.Recent) > 0 {
		recent := make([]Value, len(r.Recent))
		for i := range r.Recent {
			rc := &r.Recent[i]
			re := &enc{k: rc.keep}
			re.put("from", NameOrNull(rc.From.Name))
			re.put("from_id", String(rc.From.ID))
			re.put("date", String(rc.date.format(rc.Date, loc)))
			recent[i] = re.object()
		}
		e.put("recent", Array(recent...))
	}
	return e.object()
}

func messageFromValue(v Value, loc *time.Location) (*Message, error) {
	d := newDec(v, "message")
	m := &Message{}
	d.num("id", &m.ID)
	d.str("type", &m.Type)
	d.what = fmt.Sprintf("message %d", m.ID)
	m.Date = d.date("date", "date_unixtime", &m.date, loc)
	m.Edited = d.date("edited", "edited_unixtime", &m.edited, loc)

	if m.Type == TypeService {
		m.Actor = d.peer("actor")
		d.str("action", &m.Action)
	} else {
		m.From = d.peer("from")
		d.str("author", &m.Author)
		m.ForwardedFrom = d.peer("forwarded_from")
		if d.has("saved_from") {
			m.SavedFrom = &Peer{}
			d.name("saved_from", &m.SavedFrom.Name)
		}
		d.num("reply_to_message_id", &m.ReplyToMessageID)
		d.str("reply_to_peer_id", &m.ReplyToPeerID)
		d.str("via_bot", &m.ViaBot)
		m.readMedia(d, loc)
	}

	text, hasText := d.get("text")
	var err error
	if d.has("text_entities") {
		for _, it := range d.list("text_entities") {
			part, err := partFromValue(it)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", d.what, err)
			}
			m.Text = append(m.Text, part)
		}
		if hasText && !sameJSON(text, textValue(m.Text, 0)) {
			m.text = &textAsRead{parts: slices.Clone(m.Text), value: text}
		}
	} else if hasText {
		if m.Text, err = partsFromText(text); err != nil {
			return nil, fmt.Errorf("%s: %w", d.what, err)
		}
	}
	if rich, ok := d.get("rich_message"); ok {
		m.RichMessage = &rich
	}
	for _, row := range d.list("inline_bot_buttons") {
		if row.kind != KindArray {
			d.fail("inline_bot_buttons", "an array of rows")
		}
		buttons := make([]Button, 0, len(row.items))
		for _, it := range row.items {
			bd := newDec(it, d.what+": button")
			var b Button
			bd.str("type", &b.Type)
			bd.str("text", &b.Text)
			bd.str("dataBase64", &b.DataBase64)
			bd.str("data", &b.Data)
			bd.str("forward_text", &b.ForwardText)
			bd.num("button_id", &b.ButtonID)
			b.keep = bd.kept()
			d.sub(bd)
			buttons = append(buttons, b)
		}
		m.InlineBotButtons = append(m.InlineBotButtons, buttons)
	}
	for _, it := range d.list("reactions") {
		rd := newDec(it, d.what+": reaction")
		var r Reaction
		rd.str("type", &r.Type)
		rd.num("count", &r.Count)
		rd.str("emoji", &r.Emoji)
		rd.str("document_id", &r.DocumentID)
		for _, rv := range rd.list("recent") {
			cd := newDec(rv, d.what+": reaction")
			var rc ReactionRecent
			cd.name("from", &rc.From.Name)
			cd.str("from_id", &rc.From.ID)
			rc.Date = cd.date("date", "", &rc.date, loc)
			rc.keep = cd.kept()
			rd.sub(cd)
			r.Recent = append(r.Recent, rc)
		}
		r.keep = rd.kept()
		d.sub(rd)
		m.Reactions = append(m.Reactions, r)
	}
	if m.Type == TypeService {
		// Whatever else a service message holds belongs to its action.
		for i, f := range d.fields {
			if !d.used[i] {
				d.used[i] = true
				m.ActionFields = append(m.ActionFields, f)
			}
		}
	}
	m.keep = d.kept()
	return m, d.err
}

// sub takes over the first problem found in a nested object.
func (d *dec) sub(n *dec) {
	if d.err == nil {
		d.err = n.err
	}
}

func (d *dec) peer(label string) *Peer {
	if !d.has(label) {
		return nil
	}
	p := &Peer{}
	d.name(label, &p.Name)
	d.str(label+"_id", &p.ID)
	return p
}

// date reads a date key and, when unixKey is given and present, the unix
// time beside it.
func (d *dec) date(key, unixKey string, memo *isoDate, loc *time.Location) time.Time {
	var text, unix string
	if !d.has(key) {
		return time.Time{}
	}
	d.str(key, &text)
	if unixKey != "" {
		d.str(unixKey, &unix)
	}
	t, err := memo.parse(text, unix, loc)
	if err != nil && d.err == nil {
		d.err = fmt.Errorf("%s: %q: %w", d.what, key, err)
	}
	return t
}

func (m *Message) readMedia(d *dec, loc *time.Location) {
	if d.has("photo") {
		m.Photo = &Photo{}
		d.str("photo", &m.Photo.Path)
		d.num("photo_file_size", &m.Photo.FileSize)
		d.num("width", &m.Photo.Width)
		d.num("height", &m.Photo.Height)
	}
	if d.has("file") {
		f := &File{}
		m.File = f
		d.str("file", &f.Path)
		d.str("file_name", &f.Name)
		d.num("file_size", &f.Size)
		if d.has("thumbnail") {
			f.Thumbnail = &Thumbnail{}
			d.str("thumbnail", &f.Thumbnail.Path)
			d.num("thumbnail_file_size", &f.Thumbnail.Size)
		}
		d.str("media_type", &f.MediaType)
		d.str("sticker_emoji", &f.StickerEmoji)
		d.str("performer", &f.Performer)
		d.str("title", &f.Title)
		d.str("mime_type", &f.MimeType)
		d.num("duration_seconds", &f.DurationSeconds)
		d.num("width", &f.Width)
		d.num("height", &f.Height)
	}
	d.boolean("media_spoiler", &m.MediaSpoiler)
	d.num("self_destruct_period_seconds", &m.SelfDestructPeriodSeconds)
	if v, ok := d.get("contact_information"); ok {
		c := &Contact{}
		m.Contact = c
		cd := newDec(v, d.what+": contact_information")
		cd.str("first_name", &c.FirstName)
		cd.str("last_name", &c.LastName)
		cd.str("phone_number", &c.PhoneNumber)
		c.keep = cd.kept()
		d.sub(cd)
		d.str("contact_vcard", &c.VCard)
		d.num("contact_vcard_file_size", &c.VCardSize)
	}
	d.str("place_name", &m.PlaceName)
	d.str("address", &m.Address)
	if v, ok := d.get("location_information"); ok {
		l := &Location{NoPoint: v.IsNull()}
		m.Location = l
		if !l.NoPoint {
			ld := newDec(v, d.what+": location_information")
			ld.float("latitude", &l.Latitude)
			ld.float("longitude", &l.Longitude)
			l.keep = ld.kept()
			d.sub(ld)
		}
	}
	d.num("live_location_period_seconds", &m.LiveLocationPeriodSeconds)
	d.str("game_title", &m.GameTitle)
	d.str("game_description", &m.GameDescription)
	d.str("game_link", &m.GameLink)
	if v, ok := d.get("invoice_information"); ok {
		in := &Invoice{AsObject: v.kind == KindObject}
		m.Invoice = in
		if inner, isString := v.Str(); isString {
			var err error
			if v, err = ParseValue([]byte(inner), fieldIndent); err != nil {
				d.fail("invoice_information", "an object in a string")
			}
		}
		id := newDec(v, d.what+": invoice_information")
		id.str("title", &in.Title)
		id.str("description", &in.Description)
		id.num("amount", &in.Amount)
		id.str("currency", &in.Currency)
		id.num("receipt_message_id", &in.ReceiptMessageID)
		in.keep = id.kept()
		d.sub(id)
	}
	if v, ok := d.get("poll"); ok {
		p := &Poll{}
		m.Poll = p
		pd := newDec(v, d.what+": poll")
		p.Question = pd.text("question")
		pd.boolean("closed", &p.Closed)
		pd.num("total_voters", &p.TotalVoters)
		for _, it := range pd.list("answers") {
			ad := newDec(it, d.what+": poll answer")
			var a PollAnswer
			a.Text = ad.text("text")
			ad.num("voters", &a.Voters)
			ad.boolean("chosen", &a.Chosen)
			a.keep = ad.kept()
			pd.sub(ad)
			p.Answers = append(p.Answers, a)
		}
		p.keep = pd.kept()
		d.sub(pd)
	}
	if v, ok := d.get("todo_list"); ok {
		t := &TodoList{}
		m.TodoList = t
		td := newDec(v, d.what+": todo_list")
		t.Title = td.text("title")
		td.boolean("others_can_append", &t.OthersCanAppend)
		td.boolean("others_can_complete", &t.OthersCanComplete)
		for _, it := range td.list("answers") {
			id := newDec(it, d.what+": todo item")
			var item TodoItem
			item.Text = id.text("text")
			id.num("id", &item.ID)
			item.keep = id.kept()
			td.sub(id)
			t.Items = append(t.Items, item)
		}
		t.keep = td.kept()
		d.sub(td)
	}
	if v, ok := d.get("giveaway_information"); ok {
		g := &Giveaway{}
		m.Giveaway = g
		gd := newDec(v, d.what+": giveaway_information")
		gd.num("quantity", &g.Quantity)
		gd.num("months", &g.Months)
		g.UntilDate = gd.date("until_date", "", &g.until, loc)
		g.Channels = gd.ints("channels")
		for _, c := range gd.list("countries") {
			s, ok := c.Str()
			if !ok {
				gd.fail("countries", "an array of strings")
			}
			g.Countries = append(g.Countries, s)
		}
		gd.str("additional_prize", &g.AdditionalPrize)
		gd.num("stars", &g.Stars)
		gd.boolean("is_only_new_subscribers", &g.OnlyNewSubscribers)
		g.keep = gd.kept()
		d.sub(gd)
	}
	if v, ok := d.get("giveaway_results"); ok {
		g := &GiveawayResults{}
		m.GiveawayResults = g
		gd := newDec(v, d.what+": giveaway_results")
		gd.num("channel", &g.Channel)
		g.Winners = gd.ints("winners")
		gd.str("additional_prize", &g.AdditionalPrize)
		g.UntilDate = gd.date("until_date", "", &g.until, loc)
		gd.num("launch_message_id", &g.LaunchMessageID)
		gd.num("additional_peers_count", &g.AdditionalPeersCount)
		gd.num("winners_count", &g.WinnersCount)
		gd.num("unclaimed_count", &g.UnclaimedCount)
		gd.num("months", &g.Months)
		gd.num("stars", &g.Stars)
		gd.boolean("is_refunded", &g.Refunded)
		gd.boolean("is_only_new_subscribers", &g.OnlyNewSubscribers)
		g.keep = gd.kept()
		d.sub(gd)
	}
	if d.has("paid_stars_amount") {
		m.PaidStarsAmount = new(int64)
		d.num("paid_stars_amount", m.PaidStarsAmount)
	}
}

func (d *dec) float(key string, dst *float64) {
	if v, ok := d.get(key); ok {
		f, ok := v.Float()
		if !ok {
			d.fail(key, "a number")
		}
		*dst = f
	}
}

func (d *dec) ints(key string) []int64 {
	var out []int64
	for _, it := range d.list(key) {
		n, ok := it.Int()
		if !ok {
			d.fail(key, "an array of whole numbers")
		}
		out = append(out, n)
	}
	return out
}

// text reads a key holding text as "text" does.
func (d *dec) text(key string) []TextPart {
	v, ok := d.get(key)
	if !ok {
		return nil
	}
	parts, err := partsFromText(v)
	if err != nil && d.err == nil {
		d.err = fmt.Errorf("%s: %q: %w", d.what, key, err)
	}
	return parts
}

func partsFromText(v Value) ([]TextPart, error) {
	switch v.kind {
	case KindString:
		return Plain(v.s), nil
	case KindArray:
		parts := make([]TextPart, 0, len(v.items))
		for _, it := range v.items {
			if s, ok := it.Str(); ok {
				parts = append(parts, TextPart{Type: "plain", Text: s})
				continue
			}
			part, err := partFromValue(it)
			if err != nil {
				return nil, err
			}
			parts = append(parts, part)
		}
		return parts, nil
	}
	return nil, fmt.Errorf("text is neither a string nor an array")
}

func partFromValue(v Value) (TextPart, error) {
	d := newDec(v, "text part")
	var p TextPart
	d.str("type", &p.Type)
	d.str("text", &p.Text)
	d.num("user_id", &p.UserID)
	d.str("document_id", &p.DocumentID)
	d.str("language", &p.Language)
	d.str("href", &p.Href)
	d.boolean("collapsed", &p.Collapsed)
	p.keep = d.kept()
	return p, d.err
}

func sameJSON(a, b Value) bool {
	return bytes.Equal(a.AppendJSON(nil, fieldIndent), b.AppendJSON(nil, fieldIndent))
}

// PlainText is the message's text without its formatting.
func (m *Message) PlainText() string {
	var b []byte
	for _, p := range m.Text {
		b = append(b, p.Text...)
	}
	return string(b)
}

// ActionField is one of the action's keys.
func (m *Message) ActionField(key string) (Value, bool) {
	if i := fieldIndex(m.ActionFields, key); i >= 0 {
		return m.ActionFields[i].Value, true
	}
	return Value{}, false
}
