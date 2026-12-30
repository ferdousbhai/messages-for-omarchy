package tg

import (
	"reflect"
	"testing"
	"time"

	"github.com/gotd/td/tg"
)

const testSelf = 1000

func user(id int64) PeerID    { return PeerID{Type: PeerUser, ID: id} }
func chat(id int64) PeerID    { return PeerID{Type: PeerChat, ID: id} }
func channel(id int64) PeerID { return PeerID{Type: PeerChannel, ID: id} }

func diff(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestSnake(t *testing.T) {
	for in, want := range map[string]string{
		"messageActionChatAddUser":      "chat_add_user",
		"messageActionSetMessagesTTL":   "set_messages_ttl",
		"messageActionPinMessage":       "pin_message",
		"messageActionContactSignUp":    "contact_sign_up",
		"messageActionSetChatWallPaper": "set_chat_wall_paper",
	} {
		if got := snake(in, "messageAction"); got != want {
			t.Errorf("snake(%q) = %q, want %q", in, got, want)
		}
	}
	if got := snake("messageEntityTextURL", "messageEntity"); got != "text_url" {
		t.Errorf("text url = %q", got)
	}
	if got := snake("inlineButtonTypeURLAuth", "inlineButtonType"); got != "url_auth" {
		t.Errorf("url auth = %q", got)
	}
}

func photo(ttl bool) *tg.Photo {
	return &tg.Photo{
		ID: 7, AccessHash: 70, FileReference: []byte("ref"), Date: 1700000000, DCID: 4,
		Sizes: []tg.PhotoSizeClass{
			&tg.PhotoStrippedSize{Type: "i", Bytes: []byte{1}},
			&tg.PhotoSize{Type: "m", W: 320, H: 240, Size: 1000},
			&tg.PhotoSizeProgressive{Type: "y", W: 1280, H: 960, Sizes: []int{100, 5000, 90000}},
			&tg.PhotoSize{Type: "x", W: 800, H: 600, Size: 40000},
		},
	}
}

func document(attrs ...tg.DocumentAttributeClass) *tg.Document {
	return &tg.Document{
		ID: 9, AccessHash: 90, FileReference: []byte("dref"), Date: 1700000000, DCID: 2,
		MimeType: "application/x-test", Size: 4096, Attributes: attrs,
		Thumbs: []tg.PhotoSizeClass{
			&tg.PhotoStrippedSize{Type: "i", Bytes: []byte{1}},
			&tg.PhotoSize{Type: "s", W: 90, H: 90, Size: 900},
			&tg.PhotoSize{Type: "m", W: 320, H: 320, Size: 9000},
		},
	}
}

func TestConvertMedia(t *testing.T) {
	photoRef := FileRef{Photo: true, ID: 7, AccessHash: 70, FileReference: []byte("ref"), DC: 4, Size: "y"}
	docRef := FileRef{ID: 9, AccessHash: 90, FileReference: []byte("dref"), DC: 2}
	when := time.Unix(1700000000, 0)
	doc := func(kind string, fill func(*Document)) *Media {
		d := &Document{ID: 9, Date: when, Kind: kind, MimeType: "application/x-test", Size: 4096, File: docRef}
		if fill != nil {
			fill(d)
		}
		return &Media{Kind: MediaDocument, Document: d}
	}
	ttl := &tg.MessageMediaPhoto{Photo: photo(true)}
	ttl.SetTTLSeconds(10)
	once := &tg.MessageMediaDocument{Document: document(&tg.DocumentAttributeVideo{W: 1, H: 2, Duration: 3})}
	once.SetTTLSeconds(0x7fffffff)

	tests := []struct {
		name string
		in   tg.MessageMediaClass
		want *Media
	}{
		{"none", nil, nil},
		{"empty", &tg.MessageMediaEmpty{}, nil},
		{"photo, largest size", &tg.MessageMediaPhoto{Photo: photo(false), Spoiler: true}, &Media{
			Kind: MediaPhoto, Spoiler: true,
			Photo: &Photo{ID: 7, Date: when, Width: 1280, Height: 960, Size: 90000, File: photoRef},
		}},
		{"photo, self-destructing", ttl, &Media{
			Kind: MediaPhoto, SelfDestruct: true, TTLSeconds: 10,
			Photo: &Photo{ID: 7, Date: when, Width: 1280, Height: 960, Size: 90000},
		}},
		{"video, view once", once, &Media{
			Kind: MediaDocument, SelfDestruct: true, TTLSeconds: 0x7fffffff,
			Document: &Document{
				ID: 9, Date: when, Kind: DocVideo, MimeType: "application/x-test", Size: 4096,
				Duration: 3, Width: 1, Height: 2, VideoFile: true,
			},
		}},
		{"file", &tg.MessageMediaDocument{Document: document(&tg.DocumentAttributeFilename{FileName: "notes.pdf"})},
			doc(DocFile, func(d *Document) { d.FileName = "notes.pdf" })},
		{"sticker", &tg.MessageMediaDocument{Document: document(
			&tg.DocumentAttributeImageSize{W: 512, H: 512},
			&tg.DocumentAttributeSticker{Alt: "🙂", Stickerset: &tg.InputStickerSetEmpty{}},
		)}, doc(DocSticker, func(d *Document) { d.Width, d.Height, d.StickerEmoji = 512, 512, "🙂" })},
		{"voice", &tg.MessageMediaDocument{Document: document(&tg.DocumentAttributeAudio{Voice: true, Duration: 12})},
			doc(DocVoice, func(d *Document) { d.Duration = 12 })},
		{"audio", &tg.MessageMediaDocument{Document: document(
			&tg.DocumentAttributeAudio{Duration: 200, Performer: "The Band", Title: "A Song"},
			&tg.DocumentAttributeFilename{FileName: "song.mp3"},
		)}, doc(DocAudio, func(d *Document) {
			d.Duration, d.Performer, d.Title, d.FileName = 200, "The Band", "A Song", "song.mp3"
		})},
		{"round video", &tg.MessageMediaDocument{Document: document(
			&tg.DocumentAttributeVideo{RoundMessage: true, Duration: 8.5, W: 384, H: 384},
		)}, doc(DocRound, func(d *Document) { d.Duration, d.Width, d.Height = 8.5, 384, 384 })},
		{"animation", &tg.MessageMediaDocument{Document: document(
			&tg.DocumentAttributeVideo{Duration: 2, W: 100, H: 50, Nosound: true},
			&tg.DocumentAttributeAnimated{},
		)}, doc(DocAnimation, func(d *Document) { d.Duration, d.Width, d.Height, d.VideoFile, d.Animated = 2, 100, 50, true, true })},
		{"video", &tg.MessageMediaDocument{Document: document(
			&tg.DocumentAttributeVideo{Duration: 61, W: 1920, H: 1080},
			&tg.DocumentAttributeFilename{FileName: "clip.mp4"},
		)}, doc(DocVideo, func(d *Document) {
			d.Duration, d.Width, d.Height, d.FileName, d.VideoFile = 61, 1920, 1080, "clip.mp4", true
		})},
		{"contact", &tg.MessageMediaContact{PhoneNumber: "15550100", FirstName: "Ada", LastName: "Quill", Vcard: "BEGIN:VCARD", UserID: 5},
			&Media{Kind: MediaContact, Contact: &Contact{Phone: "15550100", FirstName: "Ada", LastName: "Quill", VCard: "BEGIN:VCARD"}}},
		{"geo", &tg.MessageMediaGeo{Geo: &tg.GeoPoint{Lat: 51.5, Long: -0.12, AccuracyRadius: 30}},
			&Media{Kind: MediaGeo, Geo: &Geo{Lat: 51.5, Long: -0.12}}},
		{"live location", &tg.MessageMediaGeoLive{Geo: &tg.GeoPoint{Lat: 1, Long: 2}, Period: 900, Heading: 45},
			&Media{Kind: MediaGeoLive, Geo: &Geo{Lat: 1, Long: 2, LivePeriod: 900}}},
		{"venue", &tg.MessageMediaVenue{Geo: &tg.GeoPoint{Lat: 1, Long: 2}, Title: "Cafe", Address: "1 Road", Provider: "foursquare", VenueID: "v1", VenueType: "food"},
			&Media{Kind: MediaVenue, Geo: &Geo{Lat: 1, Long: 2}, Venue: &Venue{Title: "Cafe", Address: "1 Road"}}},
		{"poll", &tg.MessageMediaPoll{
			Poll: tg.Poll{ID: 3, Quiz: true, Closed: true, Question: tg.TextWithEntities{Text: "Tea?"}, Answers: []tg.PollAnswerClass{
				&tg.PollAnswer{Text: tg.TextWithEntities{Text: "Yes"}, Option: []byte{0}},
				&tg.PollAnswer{Text: tg.TextWithEntities{Text: "No"}, Option: []byte{1}},
			}},
			Results: tg.PollResults{TotalVoters: 5, Results: []tg.PollAnswerVoters{
				{Option: []byte{1}, Voters: 2},
				{Option: []byte{0}, Voters: 3, Chosen: true, Correct: true},
			}},
		}, &Media{Kind: MediaPoll, Poll: &Poll{Question: "Tea?", Closed: true, TotalVoters: 5, Answers: []PollAnswer{
			{Text: "Yes", Voters: 3, Chosen: true}, {Text: "No", Voters: 2},
		}}}},
		{"game", &tg.MessageMediaGame{Game: tg.Game{Title: "Chess", Description: "A game"}},
			&Media{Kind: MediaGame, Title: "Chess", Description: "A game"}},
		{"invoice", &tg.MessageMediaInvoice{Title: "Book", Description: "A book", Currency: "EUR", TotalAmount: 1250},
			&Media{Kind: MediaInvoice, Title: "Book", Description: "A book", Currency: "EUR", TotalAmount: 1250}},
		{"web page", &tg.MessageMediaWebPage{Webpage: &tg.WebPage{URL: "https://example.org", Title: "Example", Description: "An example"}},
			&Media{Kind: "web_page"}},
		{"dice", &tg.MessageMediaDice{Emoticon: "🎲", Value: 4}, &Media{Kind: "dice"}},
		{"unsupported", &tg.MessageMediaUnsupported{}, &Media{Kind: "unsupported"}},
		{"a kind with no fields here", &tg.MessageMediaGiveaway{}, &Media{Kind: "giveaway"}},
		{"story", &tg.MessageMediaStory{}, &Media{Kind: "story"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diff(t, convertMedia(tt.in), tt.want)
		})
	}
}

func TestSelfDestructingMediaHasNoFile(t *testing.T) {
	media := &tg.MessageMediaDocument{Document: document(&tg.DocumentAttributeAudio{Voice: true})}
	media.SetTTLSeconds(0x7fffffff)
	msg, ok := convertMessage(&tg.Message{ID: 1, PeerID: &tg.PeerUser{UserID: 5}, Media: media}, testSelf)
	if !ok || !msg.Media.SelfDestruct {
		t.Fatalf("message not marked self-destructing: %+v", msg)
	}
	if !msg.Media.Document.File.IsZero() {
		t.Fatalf("self-destructing media kept a file location: %+v", msg.Media.Document)
	}
	// A timer of zero seconds still carries the flag.
	zero := &tg.MessageMediaPhoto{Photo: photo(true)}
	zero.SetTTLSeconds(0)
	if m := convertMedia(zero); !m.SelfDestruct || !m.Photo.File.IsZero() {
		t.Fatalf("ttl flag with zero seconds not honoured: %+v", m)
	}
}

func TestConvertMessage(t *testing.T) {
	fwd := tg.MessageFwdHeader{
		Imported: true, FromID: &tg.PeerChannel{ChannelID: 77}, FromName: "Hidden Sender", Date: 1600000000,
		ChannelPost: 12, PostAuthor: "Editor", SavedFromPeer: &tg.PeerUser{UserID: 8}, SavedFromMsgID: 99,
	}
	full := &tg.Message{
		ID: 42, Out: true, Pinned: true, PeerID: &tg.PeerChat{ChatID: 300}, FromID: &tg.PeerUser{UserID: 5},
		Date: 1700000000, EditDate: 1700000100, Message: "hello world", ViaBotID: 66, PostAuthor: "Sig",
		GroupedID: 555, TTLPeriod: 86400,
		Entities: []tg.MessageEntityClass{
			&tg.MessageEntityBold{Offset: 0, Length: 5},
			&tg.MessageEntityTextURL{Offset: 6, Length: 5, URL: "https://example.org"},
			&tg.MessageEntityMentionName{Offset: 0, Length: 5, UserID: 5},
			&tg.MessageEntityPre{Offset: 0, Length: 5, Language: "go"},
			&tg.MessageEntityCustomEmoji{Offset: 0, Length: 2, DocumentID: 123},
			&tg.MessageEntityBlockquote{Offset: 0, Length: 11},
			&tg.MessageEntitySpoiler{Offset: 1, Length: 2},
		},
		ReplyTo: &tg.MessageReplyHeader{
			ReplyToMsgID: 40, ReplyToPeerID: &tg.PeerChannel{ChannelID: 9}, ReplyToTopID: 3, ForumTopic: true, QuoteText: "hello",
		},
		ReplyMarkup: &tg.ReplyInlineMarkup{Rows: []tg.KeyboardInlineButtonRow{{Buttons: []tg.KeyboardInlineButton{
			{Text: "Open", Type: &tg.InlineButtonTypeURL{URL: "https://example.org"}},
			{Text: "Tap", Type: &tg.InlineButtonTypeCallback{Data: []byte("d")}},
		}}, {Buttons: []tg.KeyboardInlineButton{
			{Text: "Copy", Type: &tg.InlineButtonTypeCopy{CopyText: "abc"}},
		}}}},
	}
	full.SetFwdFrom(fwd)
	full.SetReactions(tg.MessageReactions{Results: []tg.ReactionCount{
		{Reaction: &tg.ReactionEmoji{Emoticon: "👍"}, Count: 3},
		{Reaction: &tg.ReactionCustomEmoji{DocumentID: 44}, Count: 1},
		{Reaction: &tg.ReactionPaid{}, Count: 2},
	}})
	full.Reactions.Results[0].SetChosenOrder(0)

	got, ok := convertMessage(full, testSelf)
	if !ok {
		t.Fatal("message not converted")
	}
	want := Message{
		ID: 42, Peer: chat(300), From: user(5), Out: true,
		Date: time.Unix(1700000000, 0), EditDate: time.Unix(1700000100, 0), Text: "hello world",
		ViaBotID: 66, PostAuthor: "Sig", TTLPeriod: 86400,
		Entities: []Entity{
			{Kind: "bold", Offset: 0, Length: 5},
			{Kind: "text_url", Offset: 6, Length: 5, URL: "https://example.org"},
			{Kind: "mention_name", Offset: 0, Length: 5, UserID: 5},
			{Kind: "pre", Offset: 0, Length: 5, Language: "go"},
			{Kind: "custom_emoji", Offset: 0, Length: 2, CustomEmojiID: 123},
			{Kind: "blockquote", Offset: 0, Length: 11},
			{Kind: "spoiler", Offset: 1, Length: 2},
		},
		ReplyTo: &Reply{MessageID: 40, Peer: channel(9)},
		Forward: &Forward{
			From: channel(77), FromName: "Hidden Sender", Date: time.Unix(1600000000, 0), SavedFrom: user(8),
		},
		Reactions: []Reaction{
			{Emoji: "👍", Count: 3},
			{CustomEmojiID: 44, Count: 1},
			{Paid: true, Count: 2},
		},
		Buttons: [][]Button{
			{{Text: "Open", Kind: "url", URL: "https://example.org"}, {Text: "Tap", Kind: "callback", Data: []byte("d")}},
			{{Text: "Copy", Kind: "copy", CopyText: "abc"}},
		},
	}
	diff(t, got, want)

	if _, ok := convertMessage(&tg.MessageEmpty{ID: 1}, testSelf); ok {
		t.Error("an empty message was converted")
	}
	story, _ := convertMessage(&tg.Message{ID: 2, PeerID: &tg.PeerUser{UserID: 5},
		ReplyTo: &tg.MessageReplyStoryHeader{Peer: &tg.PeerUser{UserID: 5}, StoryID: 6}}, testSelf)
	diff(t, story.ReplyTo, &Reply{}) // a reply to a story is to no message
}

// Telegram leaves the sender out where the chat implies it.
func TestSender(t *testing.T) {
	tests := []struct {
		name string
		msg  *tg.Message
		want PeerID
	}{
		{"private, incoming", &tg.Message{PeerID: &tg.PeerUser{UserID: 5}}, user(5)},
		{"private, outgoing", &tg.Message{PeerID: &tg.PeerUser{UserID: 5}, Out: true}, user(testSelf)},
		{"group", &tg.Message{PeerID: &tg.PeerChat{ChatID: 3}, FromID: &tg.PeerUser{UserID: 6}}, user(6)},
		{"channel post", &tg.Message{PeerID: &tg.PeerChannel{ChannelID: 9}, Post: true}, channel(9)},
		{"sent as a channel", &tg.Message{PeerID: &tg.PeerChannel{ChannelID: 9}, FromID: &tg.PeerChannel{ChannelID: 10}}, channel(10)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := convertMessage(tt.msg, testSelf)
			diff(t, got.From, tt.want)
		})
	}
}

func TestConvertAction(t *testing.T) {
	edit := &tg.MessageActionTopicEdit{Title: "Renamed"}
	edit.SetClosed(true)
	edit.SetHidden(false)
	tests := []struct {
		in   tg.MessageActionClass
		want Action
	}{
		{&tg.MessageActionChatCreate{Title: "Trip", Users: []int64{1, 2}}, Action{Kind: "chat_create", Title: "Trip", UserIDs: []int64{1, 2}}},
		{&tg.MessageActionChatEditTitle{Title: "Trip 2"}, Action{Kind: "chat_edit_title", Title: "Trip 2"}},
		{&tg.MessageActionChatEditPhoto{Photo: &tg.PhotoEmpty{ID: 1}}, Action{Kind: "chat_edit_photo"}},
		{&tg.MessageActionChatDeletePhoto{}, Action{Kind: "chat_delete_photo"}},
		{&tg.MessageActionChatAddUser{Users: []int64{3}}, Action{Kind: "chat_add_user", UserIDs: []int64{3}}},
		{&tg.MessageActionChatDeleteUser{UserID: 4}, Action{Kind: "chat_delete_user", UserIDs: []int64{4}}},
		{&tg.MessageActionChatJoinedByLink{InviterID: 5}, Action{Kind: "chat_joined_by_link", InviterID: 5}},
		{&tg.MessageActionChatJoinedByRequest{}, Action{Kind: "chat_joined_by_request"}},
		{&tg.MessageActionChannelCreate{Title: "News"}, Action{Kind: "channel_create", Title: "News"}},
		{&tg.MessageActionChatMigrateTo{ChannelID: 9}, Action{Kind: "chat_migrate_to", ChannelID: 9}},
		{&tg.MessageActionChannelMigrateFrom{Title: "Old", ChatID: 3}, Action{Kind: "channel_migrate_from", Title: "Old", ChatID: 3}},
		{&tg.MessageActionPinMessage{}, Action{Kind: "pin_message"}},
		{&tg.MessageActionHistoryClear{}, Action{Kind: "history_clear"}},
		{&tg.MessageActionGameScore{GameID: 7, Score: 120}, Action{Kind: "game_score", Score: 120}},
		{&tg.MessageActionPaymentSent{Currency: "USD", TotalAmount: 500}, Action{Kind: "payment_sent", Currency: "USD", Amount: 500}},
		{&tg.MessageActionPhoneCall{Video: true, Duration: 65, Reason: &tg.PhoneCallDiscardReasonHangup{}},
			Action{Kind: "phone_call", Duration: 65, DiscardReason: "hangup"}},
		{&tg.MessageActionPhoneCall{Reason: &tg.PhoneCallDiscardReasonMissed{}}, Action{Kind: "phone_call", DiscardReason: "missed"}},
		{&tg.MessageActionPhoneCall{Reason: &tg.PhoneCallDiscardReasonMigrateConferenceCall{}},
			Action{Kind: "phone_call", DiscardReason: "migrate_conference_all"}}, // Telegram Desktop's spelling
		{&tg.MessageActionScreenshotTaken{}, Action{Kind: "screenshot_taken"}},
		{&tg.MessageActionCustomAction{Message: "Something happened"}, Action{Kind: "custom_action", Text: "Something happened"}},
		{&tg.MessageActionBotAllowed{Domain: "example.org"}, Action{Kind: "bot_allowed", Text: "example.org"}},
		{&tg.MessageActionContactSignUp{}, Action{Kind: "contact_sign_up"}},
		{&tg.MessageActionGeoProximityReached{FromID: &tg.PeerUser{UserID: 1}, ToID: &tg.PeerUser{UserID: 2}, Distance: 50},
			Action{Kind: "geo_proximity_reached", From: user(1), To: user(2), Distance: 50}},
		{&tg.MessageActionGroupCall{Duration: 300}, Action{Kind: "group_call", Duration: 300}},
		{&tg.MessageActionGroupCallScheduled{ScheduleDate: 1700000000}, Action{Kind: "group_call_scheduled", ScheduleDate: time.Unix(1700000000, 0)}},
		{&tg.MessageActionInviteToGroupCall{Users: []int64{8}}, Action{Kind: "invite_to_group_call", UserIDs: []int64{8}}},
		{&tg.MessageActionSetMessagesTTL{Period: 604800}, Action{Kind: "set_messages_ttl", Period: 604800}},
		{&tg.MessageActionWebViewDataSent{Text: "Submit"}, Action{Kind: "web_view_data_sent", Text: "Submit"}},
		{&tg.MessageActionGiftPremium{Currency: "USD", Amount: 999, Days: 90, Message: tg.TextWithEntities{Text: "Enjoy"}},
			Action{Kind: "gift_premium", Currency: "USD", Amount: 999, Days: 90, Text: "Enjoy"}},
		{&tg.MessageActionTopicCreate{Title: "General"}, Action{Kind: "topic_create", Title: "General"}},
		{edit, Action{Kind: "topic_edit", Title: "Renamed"}},
		{&tg.MessageActionRequestedPeer{ButtonID: 1, Peers: []tg.PeerClass{&tg.PeerChannel{ChannelID: 9}}},
			Action{Kind: "requested_peer", ButtonID: 1, Peers: []PeerID{channel(9)}}},
		{&tg.MessageActionConferenceCall{Active: true, Missed: false, Duration: 42},
			Action{Kind: "conference_call", Active: true, Duration: 42}},
		{&tg.MessageActionBotAllowed{App: &tg.BotApp{ID: 77, Title: "Shop"}},
			Action{Kind: "bot_allowed", AppID: 77, AppName: "Shop"}},
		{&tg.MessageActionSecureValuesSent{Types: []tg.SecureValueTypeClass{&tg.SecureValueTypePassport{}, &tg.SecureValueTypePhone{}}},
			Action{Kind: "secure_values_sent", Values: []string{"passport", "phone_number"}}},
		{&tg.MessageActionPaymentRefunded{Currency: "XTR", TotalAmount: 50, Peer: &tg.PeerUser{UserID: 7}, Charge: tg.PaymentCharge{ID: "ch_1"}},
			Action{Kind: "payment_refunded", Currency: "XTR", Amount: 50, Peer: user(7), TransactionID: "ch_1"}},
		{&tg.MessageActionGiftCode{Slug: "abc", Days: 90, Unclaimed: true, ViaGiveaway: true, BoostPeer: &tg.PeerChannel{ChannelID: 9}},
			Action{Kind: "gift_code", Slug: "abc", Days: 90, Unclaimed: true, ViaGiveaway: true, Peer: channel(9)}},
		{&tg.MessageActionGiveawayResults{WinnersCount: 3, UnclaimedCount: 1, Stars: true},
			Action{Kind: "giveaway_results", Winners: 3, UnclaimedCount: 1, StarsOnly: true}},
		{&tg.MessageActionPrizeStars{Stars: 100, Unclaimed: true, BoostPeer: &tg.PeerChannel{ChannelID: 9}, GiveawayMsgID: 44, TransactionID: "tx_1"},
			Action{Kind: "prize_stars", Stars: 100, Unclaimed: true, Peer: channel(9), GiveawayMsgID: 44, TransactionID: "tx_1"}},
		{&tg.MessageActionSetChatWallPaper{Same: true}, Action{Kind: "set_chat_wall_paper", Same: true}},
		{&tg.MessageActionBoostApply{Boosts: 2}, Action{Kind: "boost_apply", Boosts: 2}},
		{&tg.MessageActionSetChatTheme{Theme: &tg.ChatTheme{Emoticon: "🔥"}}, Action{Kind: "set_chat_theme", Text: "🔥"}},
		{&tg.MessageActionEmpty{}, Action{Kind: "empty"}},
	}
	for _, tt := range tests {
		t.Run(tt.want.Kind, func(t *testing.T) {
			diff(t, convertAction(tt.in), &tt.want)
		})
	}

	service, ok := convertMessage(&tg.MessageService{
		ID: 9, PeerID: &tg.PeerChat{ChatID: 3}, FromID: &tg.PeerUser{UserID: 5}, Date: 1700000000,
		Action:  &tg.MessageActionPinMessage{},
		ReplyTo: &tg.MessageReplyHeader{ReplyToMsgID: 4},
	}, testSelf)
	if !ok {
		t.Fatal("service message not converted")
	}
	diff(t, service, Message{
		ID: 9, Peer: chat(3), From: user(5), Date: time.Unix(1700000000, 0),
		Action: &Action{Kind: "pin_message"}, ReplyTo: &Reply{MessageID: 4},
	})
}

func TestConvertPeers(t *testing.T) {
	got := convertPeers([]tg.UserClass{
		&tg.User{ID: 1, AccessHash: 11, FirstName: "Ada", LastName: "Quill", Username: "ada", Phone: "15550100", Contact: true},
		&tg.User{ID: 2, AccessHash: 22, FirstName: "Helper", Bot: true, Usernames: []tg.Username{{Username: "old"}, {Username: "helperbot", Active: true}}},
		&tg.User{ID: 3, AccessHash: 33, Min: true, FirstName: "Seen"},
		&tg.UserEmpty{ID: 4},
	}, []tg.ChatClass{
		&tg.Chat{ID: 10, Title: "Family"},
		&tg.ChatForbidden{ID: 11, Title: "Gone"},
		&tg.Channel{ID: 20, AccessHash: 200, Title: "News", Broadcast: true, Username: "news"},
		&tg.Channel{ID: 21, AccessHash: 210, Title: "Club", Megagroup: true},
		&tg.Channel{ID: 22, AccessHash: 220, Title: "Topics", Megagroup: true, Forum: true},
		&tg.ChannelForbidden{ID: 23, AccessHash: 230, Title: "Left", Megagroup: true},
		&tg.ChatEmpty{ID: 24},
	})
	want := []Peer{
		{PeerID: user(1), Kind: KindUser, AccessHash: 11, FirstName: "Ada", LastName: "Quill", Username: "ada", Phone: "15550100", Contact: true},
		{PeerID: user(2), Kind: KindBot, AccessHash: 22, FirstName: "Helper", Username: "helperbot"},
		{PeerID: user(3), Kind: KindUser, AccessHash: 33, Min: true, FirstName: "Seen"},
		{PeerID: chat(10), Kind: KindGroup, Title: "Family"},
		{PeerID: chat(11), Kind: KindGroup, Title: "Gone"},
		{PeerID: channel(20), Kind: KindChannel, AccessHash: 200, Title: "News", Username: "news", Public: true},
		{PeerID: channel(21), Kind: KindSupergroup, AccessHash: 210, Title: "Club"},
		{PeerID: channel(22), Kind: KindForum, AccessHash: 220, Title: "Topics"},
		{PeerID: channel(23), Kind: KindSupergroup, AccessHash: 230, Title: "Left"},
	}
	diff(t, got, want)
	if got[0].Name() != "Ada Quill" || got[5].Name() != "News" {
		t.Errorf("names: %q, %q", got[0].Name(), got[5].Name())
	}
}

func TestConvertUpdate(t *testing.T) {
	msg := &tg.Message{ID: 5, PeerID: &tg.PeerUser{UserID: 7}, Date: 1700000000, Message: "hi"}
	post := &tg.Message{ID: 6, PeerID: &tg.PeerChannel{ChannelID: 9}, Post: true, Date: 1700000000, Message: "news"}
	converted := Message{ID: 5, Peer: user(7), From: user(7), Date: time.Unix(1700000000, 0), Text: "hi"}
	convertedPost := Message{ID: 6, Peer: channel(9), From: channel(9), Date: time.Unix(1700000000, 0), Text: "news"}
	edited := *msg
	edited.EditDate, edited.Message = 1700000050, "hi!"
	convertedEdit := converted
	convertedEdit.EditDate, convertedEdit.Text = time.Unix(1700000050, 0), "hi!"
	peers := []Peer{{PeerID: user(7), Kind: KindUser, FirstName: "Ada"}}
	muted := &tg.UpdateNotifySettings{Peer: &tg.NotifyPeer{Peer: &tg.PeerChat{ChatID: 3}}}
	muted.NotifySettings.SetMuteUntil(1800000000)
	savedMark := &tg.UpdateDialogUnreadMark{Unread: true, Peer: &tg.DialogPeer{Peer: &tg.PeerUser{UserID: 7}}}
	savedMark.SetSavedPeerID(&tg.PeerUser{UserID: 8})

	topicDraft := &tg.UpdateDraftMessage{Peer: &tg.PeerChannel{ChannelID: 9}, Draft: &tg.DraftMessage{Message: "in a topic", Date: 1700000000}}
	topicDraft.SetTopMsgID(4)
	draftGone := &tg.DraftMessageEmpty{}
	draftGone.SetDate(1700000090)

	tests := []struct {
		name string
		in   tg.UpdateClass
		want []Event
	}{
		{"a draft written on another device", &tg.UpdateDraftMessage{Peer: &tg.PeerUser{UserID: 7}, Draft: &tg.DraftMessage{Message: "see you", Date: 1700000060}},
			[]Event{DraftChanged{Peer: user(7), Text: "see you", Date: time.Unix(1700000060, 0)}}},
		{"a draft taken away", &tg.UpdateDraftMessage{Peer: &tg.PeerUser{UserID: 7}, Draft: draftGone},
			[]Event{DraftChanged{Peer: user(7), Date: time.Unix(1700000090, 0)}}},
		{"a draft taken away, undated", &tg.UpdateDraftMessage{Peer: &tg.PeerChat{ChatID: 3}, Draft: &tg.DraftMessageEmpty{}},
			[]Event{DraftChanged{Peer: chat(3)}}},
		{"a forum topic's draft", topicDraft, nil},
		{"new message", &tg.UpdateNewMessage{Message: msg}, []Event{NewMessage{Message: converted, Peers: peers}}},
		{"new channel message", &tg.UpdateNewChannelMessage{Message: post}, []Event{NewMessage{Message: convertedPost, Peers: peers}}},
		{"edit", &tg.UpdateEditMessage{Message: &edited}, []Event{EditedMessage{Message: convertedEdit, Peers: peers}}},
		{"channel edit", &tg.UpdateEditChannelMessage{Message: post}, []Event{EditedMessage{Message: convertedPost, Peers: peers}}},
		{"empty message", &tg.UpdateNewMessage{Message: &tg.MessageEmpty{ID: 1}}, nil},
		{"delete, account-wide ids", &tg.UpdateDeleteMessages{Messages: []int{1, 2}}, []Event{DeletedMessages{IDs: []int{1, 2}}}},
		{"delete in a channel", &tg.UpdateDeleteChannelMessages{ChannelID: 9, Messages: []int{3}}, []Event{DeletedMessages{ChannelID: 9, IDs: []int{3}}}},
		{"a channel's older messages gone", &tg.UpdateChannelAvailableMessages{ChannelID: 9, AvailableMinID: 40}, []Event{MessagesUnavailable{Channel: PeerID{Type: PeerChannel, ID: 9}, AvailableMinID: 40}}},
		{"read inbox", &tg.UpdateReadHistoryInbox{Peer: &tg.PeerUser{UserID: 7}, MaxID: 50, StillUnreadCount: 2},
			[]Event{ReadInbox{Peer: user(7), MaxID: 50, StillUnread: 2}}},
		{"read channel inbox", &tg.UpdateReadChannelInbox{ChannelID: 9, MaxID: 60, StillUnreadCount: 0},
			[]Event{ReadInbox{Peer: channel(9), MaxID: 60}}},
		{"read outbox", &tg.UpdateReadHistoryOutbox{Peer: &tg.PeerChat{ChatID: 3}, MaxID: 70}, nil},
		{"read channel outbox", &tg.UpdateReadChannelOutbox{ChannelID: 9, MaxID: 80}, nil},
		{"marked unread", &tg.UpdateDialogUnreadMark{Unread: true, Peer: &tg.DialogPeer{Peer: &tg.PeerUser{UserID: 7}}},
			[]Event{DialogUnreadMark{Peer: user(7), Unread: true}}},
		{"mark removed", &tg.UpdateDialogUnreadMark{Peer: &tg.DialogPeer{Peer: &tg.PeerChannel{ChannelID: 9}}},
			[]Event{DialogUnreadMark{Peer: channel(9)}}},
		{"mark on a folder", &tg.UpdateDialogUnreadMark{Unread: true, Peer: &tg.DialogPeerFolder{FolderID: 1}}, nil},
		{"mark inside saved messages", savedMark, nil},
		{"muted", muted, []Event{NotifySettingsChanged{Peer: chat(3), MuteUntil: time.Unix(1800000000, 0)}}},
		{"unmuted", &tg.UpdateNotifySettings{Peer: &tg.NotifyPeer{Peer: &tg.PeerChat{ChatID: 3}}},
			[]Event{NotifySettingsChanged{Peer: chat(3)}}},
		{"default notify settings", &tg.UpdateNotifySettings{Peer: &tg.NotifyUsers{}}, nil},
		{"archived and unarchived", &tg.UpdateFolderPeers{FolderPeers: []tg.FolderPeer{
			{Peer: &tg.PeerUser{UserID: 7}, FolderID: 1}, {Peer: &tg.PeerChannel{ChannelID: 9}, FolderID: 0},
		}}, []Event{FolderChanged{Peer: user(7), Archived: true}, FolderChanged{Peer: channel(9)}}},
		{"reactions", &tg.UpdateMessageReactions{Peer: &tg.PeerUser{UserID: 7}, MsgID: 5, Reactions: tg.MessageReactions{
			Results: []tg.ReactionCount{{Reaction: &tg.ReactionEmoji{Emoticon: "❤"}, Count: 1}},
		}}, []Event{ReactionsChanged{Peer: user(7), MessageID: 5, Reactions: []Reaction{{Emoji: "❤", Count: 1}}, Peers: peers}}},
		// Who chose which goes with each, as the export lists them.
		{"reactions and who chose them", &tg.UpdateMessageReactions{Peer: &tg.PeerChat{ChatID: 3}, MsgID: 6, Reactions: tg.MessageReactions{
			Results: []tg.ReactionCount{
				{Reaction: &tg.ReactionEmoji{Emoticon: "👍"}, Count: 2},
				{Reaction: &tg.ReactionCustomEmoji{DocumentID: 55}, Count: 1},
				{Reaction: &tg.ReactionPaid{}, Count: 4},
			},
			RecentReactions: []tg.MessagePeerReaction{
				{PeerID: &tg.PeerUser{UserID: 7}, Date: 1700000001, Reaction: &tg.ReactionEmoji{Emoticon: "👍"}},
				{PeerID: &tg.PeerUser{UserID: 8}, Date: 1700000002, Reaction: &tg.ReactionCustomEmoji{DocumentID: 55}},
				{PeerID: &tg.PeerUser{UserID: testSelf}, Date: 1700000003, Reaction: &tg.ReactionEmoji{Emoticon: "👍"}, My: true},
				{PeerID: &tg.PeerUser{UserID: 9}, Date: 1700000004, Reaction: &tg.ReactionEmoji{Emoticon: "🔥"}}, // counted nowhere
			},
		}}, []Event{ReactionsChanged{Peer: PeerID{Type: PeerChat, ID: 3}, MessageID: 6, Peers: peers, Reactions: []Reaction{
			{Emoji: "👍", Count: 2, Recent: []Reactor{{From: user(7), Date: time.Unix(1700000001, 0)}, {From: user(testSelf), Date: time.Unix(1700000003, 0)}}},
			{CustomEmojiID: 55, Count: 1, Recent: []Reactor{{From: user(8), Date: time.Unix(1700000002, 0)}}},
			{Paid: true, Count: 4},
		}}}},
		{"something with no event", &tg.UpdateUserStatus{UserID: 7, Status: &tg.UserStatusEmpty{}}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diff(t, convertUpdate(tt.in, testSelf, peers), tt.want)
		})
	}
}

func TestConvertDialog(t *testing.T) {
	d := &tg.Dialog{
		Peer: &tg.PeerChannel{ChannelID: 9}, TopMessage: 80, UnreadCount: 4, UnreadMark: true, Pinned: true,
		ReadInboxMaxID: 76, ReadOutboxMaxID: 70,
	}
	d.SetFolderID(1)
	d.NotifySettings.SetMuteUntil(1800000000)
	diff(t, convertDialog(d), Dialog{
		Peer: Peer{PeerID: channel(9)}, TopMessage: 80, UnreadCount: 4, UnreadMark: true,
		ReadInboxMaxID: 76, MuteUntil: time.Unix(1800000000, 0), Archived: true,
	})
	// The chat's draft comes with it.
	d.SetDraft(&tg.DraftMessage{Message: "not sent yet", Date: 1700000060})
	if got := convertDialog(d); got.Draft != "not sent yet" || !got.DraftDate.Equal(time.Unix(1700000060, 0)) {
		t.Errorf("draft %q at %v", got.Draft, got.DraftDate)
	}
}

func TestPeerIDString(t *testing.T) {
	for _, id := range []PeerID{user(1), chat(22), channel(333)} {
		back, ok := ParsePeerID(id.String())
		if !ok || back != id {
			t.Errorf("%v did not round trip: %v %v", id, back, ok)
		}
	}
	for _, bad := range []string{"", "user", "user:", "user:x", "bot:1", "user:-1", "123"} {
		if _, ok := ParsePeerID(bad); ok {
			t.Errorf("ParsePeerID(%q) accepted", bad)
		}
	}
}
