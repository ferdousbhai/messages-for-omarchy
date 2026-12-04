package tgexport

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The golden files under testdata are written by hand from the facts below,
// not produced by this package. Where each fact comes from ("json.cpp" is
// Telegram/SourceFiles/export/output/export_output_json.cpp, "types.cpp" is
// export/data/export_data_types.cpp, both in
// https://github.com/telegramdesktop/tdesktop at commit
// fca0d08b6852df2195e11db91f7a4e3be2cbc4a4, branch dev; "real exports" are
// result.json files of single-chat exports published in public
// repositories, twelve of which also pass TestRoundTripReferenceExport):
//
//   - One space of indentation per nesting level, "\n" line ends, ": "
//     after a key, no newline after the last "}": json.cpp:104-159,
//     2520-2544; real exports.
//   - Escapes: \n \r \t \" \\, other bytes below 0x20 as \u00XX in upper
//     case, U+2028 and U+2029 as \u2028 and \u2029; "/" and non-ASCII text
//     as they are: json.cpp:33-79; real exports (no \/ or \uXXXX for text in
//     any of them).
//   - The header is "name", "type", "id", "messages"; "name" is left out
//     for saved_messages, replies and verification_codes and is null when
//     empty; "id" is the bare id; an empty list is "[\n ]":
//     json.cpp:2979-3024, 3062-3067; a real saved_messages export.
//   - Key order of a message: json.cpp:1557-1567 (id, type, date,
//     date_unixtime), 1581-1584 (edited), 1698-2120 (actor, actor_id, action
//     and its keys), 2122-2146 (from, from_id, author, forwarded_from,
//     forwarded_from_id, saved_from, reply_to_message_id, reply_to_peer_id,
//     via_bot), 2148-2351 (media), 2353-2360 (text, text_entities or
//     rich_message), 2362-2423 (inline_bot_buttons), 2425-2485 (reactions).
//   - "date" is local time as Qt::ISODate without a zone, "date_unixtime" a
//     string: json.cpp:81-88; real exports.
//   - "from" is null for an account without a name; ids are "user1",
//     "chat1", "channel1": json.cpp:94-96, 1586-1596, 1612-1623.
//   - Messages moved from the basic group a supergroup grew out of come
//     first, their ids lowered by 1,000,000,000: types.cpp:33, 3510-3518; a
//     real export starting at id -999,9xx,xxx. Otherwise ascending by id:
//     export_api_wrap.cpp:2301-2330 (history is asked for from the lowest
//     id up).
//   - "text" is a string when empty or one plain part, else an array of
//     strings and objects; "text_entities" always an array of objects, "[]"
//     when empty; the one extra key of mention_name (a bare number),
//     custom_emoji, pre, text_link and blockquote: json.cpp:161-241; real
//     exports.
//   - "reactions" sits one column further right than its place: items at
//     five spaces, "]" at four: json.cpp:2425-2485 (the reaction is written
//     with two levels pushed, the list with one); real exports. A recent
//     reaction's "date" has no unix time: json.cpp:2466-2470.
//   - An array of formatted text inside "poll" and "todo_list" (question,
//     title, an answer's text) has its items at the column of its key and
//     its "]" one left of that: json.cpp:2241-2288 (SerializeText runs
//     before SerializeObject pushes its level). Not seen in a real export:
//     all polls found have plain text.
//   - File sizes are always written, zero included; "file_name",
//     "mime_type" and the like only when not empty; width and height only
//     together: json.cpp:1684-1691, 2152-2188. Media kinds and their order
//     of precedence: json.cpp:2163-2178.
//   - The three placeholder texts for a file that is not there:
//     json.cpp:1661-1683.
//   - Coordinates have six decimals (std::to_string of a double):
//     export_data_types.h:43-50, json.cpp:2202-2218; a real export. An
//     unusable point is "location_information": null: json.cpp:2203-2208.
//   - "invoice_information" is the object in a string, as are the "peers"
//     of "requested_peer": json.cpp:1597-1611 (push quotes a byte string),
//     2231-2240, 1915. Not seen in a real export.
//   - "completed" and "incompleted" are "[0,2]" on one line:
//     json.cpp:2006-2015. An empty "countries" is "[" and "]" on two lines:
//     json.cpp:140-159. Neither seen in a real export.
//   - A callback button has "dataBase64" then an empty "data":
//     json.cpp:2382-2399.
//   - A message Telegram Desktop cannot show is its id and "type":
//     "unsupported" only: json.cpp:1534-1540.
//   - "rich_message" replaces "text" and "text_entities":
//     json.cpp:1507-1525, 2353-2360. Not seen in a real export.
//   - File names: types.cpp:35-46 (photo_N@DD-MM-YYYY_HH-MM-SS.jpg),
//     1441-1489 (audio_N, video_N, file_N; the folder of each kind),
//     1546 (_thumb.jpg), 1596-1599 (contacts/contact_N.vcard);
//     export_output_file.cpp:99-123 (" (1)" before the first dot).

var utc = time.UTC

// at is the date of the golden chat's message n: a minute apart.
func at(n int64) time.Time { return time.Unix(1735084800+60*n, 0) }

var (
	ada  = &Peer{Name: "Ada Park", ID: "user101"}
	sam  = &Peer{Name: "Sam Lee", ID: "user102"}
	crew = &Peer{Name: "Harbor Lights Crew", ID: "channel1700000001"}
	bot  = &Peer{Name: "Tide Bot", ID: "user105"}
)

func goldenGroup() []*Message {
	msg := func(id int64, from *Peer) *Message { return &Message{ID: id, Date: at(id), From: from} }
	service := func(id int64, actor *Peer, action string, fields ...Field) *Message {
		return &Message{ID: id, Type: TypeService, Date: at(id), Actor: actor, Action: action, ActionFields: fields}
	}
	var out []*Message
	add := func(m *Message, set func(m *Message)) {
		if set != nil {
			set(m)
		}
		out = append(out, m)
	}

	add(&Message{ID: -999999999, Date: time.Unix(1735081200, 0), From: ada, Text: Plain("From the old group")}, nil)
	// Given out of order: the writer puts an action's keys in theirs.
	add(service(1, ada, "create_group",
		Field{"members", Names("Ada Park", "Sam Lee", "")},
		Field{"title", String("Harbor Lights")}), nil)
	groupPhoto := &Photo{Path: "photos/photo_1@25-12-2024_00-02-00.jpg", FileSize: 30111, Width: 640, Height: 640}
	add(service(2, crew, "edit_group_photo", groupPhoto.Fields()...), nil)
	add(service(3, sam, "phone_call",
		Field{"duration_seconds", Int(42)},
		Field{"discard_reason", String("hangup")}), nil)
	add(service(4, ada, "topic_edit",
		Field{"new_title", String("Night watch")},
		Field{"new_icon_emoji_id", Int(5312536423851630001)}), nil)
	add(service(5, &Peer{ID: "user104"}, "",
		Field{"information_text", String("The harbor master was here")}), nil)
	add(service(6, sam, "todo_completions",
		Field{"completed", InlineArray(Int(0), Int(2))},
		Field{"incompleted", InlineArray()}), nil)

	add(msg(7, ada), func(m *Message) {
		m.Text = Plain("He said \"hi\" \\ and/or left.\n\tTabbed\r\x01\x1f\u2028\u2029é ☕ 🚢")
	})
	add(msg(8, sam), func(m *Message) {
		m.Edited = time.Unix(1735085370, 0)
		m.ReplyToMessageID = 7
		m.Text = []TextPart{
			{Type: "plain", Text: "Read "},
			{Type: "bold", Text: "this"},
			{Type: "plain", Text: " at "},
			{Type: "text_link", Text: "the site", Href: "https://example.com/a?b=1&c=2"},
			{Type: "mention_name", Text: "Sam", UserID: 102},
			{Type: "pre", Text: "x := 1"},
			{Type: "blockquote", Text: "quoted"},
			{Type: "custom_emoji", Text: "🙂", DocumentID: "stickers/emoji.webp"},
			{Type: "mention", Text: "@noor"},
		}
	})
	add(msg(9, crew), func(m *Message) {
		m.Author = "Desk"
		m.ForwardedFrom = &Peer{Name: "Noor Haddad", ID: "user103"}
		m.SavedFrom = &Peer{Name: "Tide Tables"}
		m.ReplyToMessageID, m.ReplyToPeerID = 3, "channel1700000002"
		m.ViaBot = "@tidebot"
		m.Text = Plain("Fwd")
	})
	add(msg(10, &Peer{ID: "user104"}), func(m *Message) {
		m.ForwardedFrom = &Peer{Name: "Hidden Sender"}
		m.Text = []TextPart{{Type: "link", Text: "https://example.com/"}}
	})
	add(msg(11, ada), func(m *Message) {
		m.Photo = &Photo{Path: "photos/photo_2@25-12-2024_00-11-00.jpg", FileSize: 48213, Width: 1280, Height: 960}
		m.Reactions = []Reaction{
			{Type: "emoji", Count: 2, Emoji: "👍", Recent: []ReactionRecent{
				{From: *sam, Date: time.Unix(1735085520, 0)},
				{From: Peer{ID: "user104"}, Date: time.Unix(1735085550, 0)},
			}},
			{Type: "custom_emoji", Count: 1, DocumentID: "stickers/emoji.webp"},
			{Type: "paid", Count: 3},
		}
	})
	add(msg(12, sam), func(m *Message) {
		m.Photo = &Photo{Path: FileNotIncluded}
		m.MediaSpoiler = true
		m.SelfDestructPeriodSeconds = 10
	})
	add(msg(13, ada), func(m *Message) {
		m.File = &File{
			Path: "stickers/sticker.webp", Name: "sticker.webp", Size: 20480,
			Thumbnail: &Thumbnail{Path: "stickers/sticker.webp_thumb.jpg", Size: 1234},
			MediaType: "sticker", StickerEmoji: "🚢", MimeType: "image/webp", Width: 512, Height: 512,
		}
	})
	add(msg(14, sam), func(m *Message) {
		m.File = &File{
			Path: "voice_messages/audio_1@25-12-2024_00-14-00.ogg", Size: 15360,
			MediaType: "voice_message", MimeType: "audio/ogg", DurationSeconds: 7,
		}
	})
	add(msg(15, sam), func(m *Message) {
		m.File = &File{
			Path: "round_video_messages/file_1@25-12-2024_00-15-00.mp4", Size: 204800,
			Thumbnail: &Thumbnail{Path: "round_video_messages/file_1@25-12-2024_00-15-00.mp4_thumb.jpg", Size: 2048},
			MediaType: "video_message", MimeType: "video/mp4", DurationSeconds: 12, Width: 384, Height: 384,
		}
	})
	add(msg(16, ada), func(m *Message) {
		m.File = &File{
			Path: "video_files/tide.mp4", Name: "tide.mp4", Size: 99000,
			MediaType: "animation", MimeType: "video/mp4", DurationSeconds: 3, Width: 320, Height: 240,
		}
	})
	add(msg(17, ada), func(m *Message) {
		m.File = &File{
			Path: FileTooLarge, Name: "launch.mp4", Size: 2147483648,
			Thumbnail: &Thumbnail{Path: FileTooLarge, Size: 4096},
			MediaType: "video_file", MimeType: "video/mp4", DurationSeconds: 600, Width: 1920, Height: 1080,
		}
	})
	add(msg(18, sam), func(m *Message) {
		m.File = &File{
			Path: "files/song.mp3", Name: "song.mp3", Size: 4000000,
			MediaType: "audio_file", Performer: "The Gulls", Title: "Low Tide",
			MimeType: "audio/mpeg", DurationSeconds: 181,
		}
	})
	add(msg(19, sam), func(m *Message) {
		m.File = &File{Path: FileUnavailable, Name: "notes.pdf", MimeType: "application/pdf"}
		m.Text = Plain("See notes")
	})
	add(msg(20, ada), func(m *Message) {
		m.Contact = &Contact{
			FirstName: "Noor", LastName: "Haddad", PhoneNumber: "+1 555 010 0199",
			VCard: "contacts/contact_1.vcard", VCardSize: 86,
		}
	})
	add(msg(21, ada), func(m *Message) {
		m.Location = &Location{Latitude: 51.5074, Longitude: -0.1278}
		m.LiveLocationPeriodSeconds = 900
	})
	add(msg(22, ada), func(m *Message) {
		m.PlaceName, m.Address = "Pier 7", "7 Quay Road"
		m.Location = &Location{Latitude: 51.5}
	})
	add(msg(23, ada), func(m *Message) { m.Location = &Location{NoPoint: true} })
	add(msg(24, sam), func(m *Message) {
		m.Poll = &Poll{Question: Plain("Sail on Saturday?"), TotalVoters: 3, Answers: []PollAnswer{
			{Text: Plain("Yes"), Voters: 2, Chosen: true},
			{Text: Plain("No"), Voters: 1},
		}}
	})
	add(msg(25, sam), func(m *Message) {
		m.Poll = &Poll{
			Question:    []TextPart{{Type: "plain", Text: "Which "}, {Type: "bold", Text: "boat"}, {Type: "plain", Text: "?"}},
			Closed:      true,
			TotalVoters: 2,
			Answers: []PollAnswer{
				{Text: []TextPart{{Type: "plain", Text: "The "}, {Type: "italic", Text: "Gull"}}, Voters: 2},
			},
		}
	})
	add(msg(26, bot), func(m *Message) {
		m.Text = Plain("Pick one")
		m.InlineBotButtons = [][]Button{
			{
				{Type: "url", Text: "Open", Data: "https://example.com/"},
				{Type: "callback", Text: "Vote", DataBase64: "dm90ZQ"},
			},
			{
				{Type: "auth", Text: "Log in", Data: "https://example.com/login", ForwardText: "Sign in", ButtonID: 7},
			},
		}
	})
	add(msg(27, bot), func(m *Message) {
		m.GameTitle, m.GameDescription = "Sail Away", "Race the tide"
		m.GameLink = "https://t.me/tidebot?game=sail"
	})
	add(msg(28, bot), func(m *Message) {
		m.Invoice = &Invoice{Title: "Mooring fee", Description: "One night", Amount: 1500, Currency: "EUR", ReceiptMessageID: 29}
	})
	add(msg(29, ada), func(m *Message) {
		m.TodoList = &TodoList{Title: Plain("Before we sail"), OthersCanAppend: true, Items: []TodoItem{
			{Text: Plain("Check ropes"), ID: 1},
			{Text: []TextPart{{Type: "plain", Text: "Buy "}, {Type: "strikethrough", Text: "tea"}}, ID: 2},
		}}
	})
	newYear := time.Unix(1735689600, 0)
	add(msg(30, crew), func(m *Message) {
		m.Giveaway = &Giveaway{Quantity: 2, Months: 3, UntilDate: newYear, Channels: []int64{1700000002}}
	})
	add(msg(31, crew), func(m *Message) {
		m.GiveawayResults = &GiveawayResults{
			Channel: 1700000001, Winners: []int64{101, 102}, AdditionalPrize: "A flag", UntilDate: newYear,
			LaunchMessageID: 30, WinnersCount: 2, Months: 3, OnlyNewSubscribers: true,
		}
	})
	add(msg(32, crew), func(m *Message) { m.PaidStarsAmount = new(int64(25)) })
	add(msg(33, bot), func(m *Message) {
		rich := Object(
			Field{"rtl", Bool(false)},
			Field{"part", Bool(false)},
			Field{"blocks", Array(
				Object(
					Field{"type", String("paragraph")},
					Field{"text", Object(Field{"type", String("plain")}, Field{"text", String("Hello")})},
				),
				Object(Field{"type", String("divider")}),
			)},
		)
		m.RichMessage = &rich
	})
	add(&Message{ID: 34, Type: TypeUnsupported}, nil)
	add(service(35, nil, "proximity_reached",
		Field{"from", NameOrNull(ada.Name)}, Field{"from_id", String(ada.ID)},
		Field{"to", NameOrNull(sam.Name)}, Field{"to_id", String(sam.ID)},
		Field{"distance", Int(150)}), nil)
	add(service(36, ada, "requested_peer",
		Field{"button_id", Int(3)},
		Field{"peers", Stringified(Array(Int(101), Int(102)))}), nil)
	add(service(37, ada, "todo_append_tasks",
		Field{"items", TodoItems([]TodoItem{{Text: Plain("Fill the tank"), ID: 3}})}), nil)
	add(service(38, sam, "pin_message", Field{"message_id", Int(8)}), nil)
	return out
}

func golden(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name, ResultFile))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func openStore(t *testing.T, root string) *Store {
	t.Helper()
	s, err := Open(Options{Root: root, Location: utc, Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func resultFile(t *testing.T, c *Chat) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(c.Dir(), ResultFile))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// sameBytes fails with the first line that differs.
func sameBytes(t *testing.T, got, want []byte) {
	t.Helper()
	if bytes.Equal(got, want) {
		return
	}
	g, w := bytes.Split(got, []byte("\n")), bytes.Split(want, []byte("\n"))
	for i := 0; i < len(g) || i < len(w); i++ {
		var gl, wl []byte
		if i < len(g) {
			gl = g[i]
		}
		if i < len(w) {
			wl = w[i]
		}
		if !bytes.Equal(gl, wl) {
			t.Fatalf("line %d differs\n got: %q\nwant: %q", i+1, gl, wl)
		}
	}
	t.Fatalf("files differ in length only: %d and %d bytes", len(got), len(want))
}

// TestGoldenGroup writes a chat holding every kind of message and compares
// it with the hand-written file, one message at a time (the live way) and
// in two batches out of order (the history way).
func TestGoldenGroup(t *testing.T) {
	want := golden(t, "group")
	msgs := goldenGroup()

	s := openStore(t, t.TempDir())
	live, created, err := s.EnsureChat(ChannelPeer(1700000001), ChatPrivateSupergroup, "Harbor Lights Crew", "")
	if err != nil || !created {
		t.Fatal(created, err)
	}
	for _, m := range msgs {
		if err := live.Append(m); err != nil {
			t.Fatal(err)
		}
	}
	sameBytes(t, resultFile(t, live), want)

	paged, _, err := openStore(t, t.TempDir()).EnsureChat(ChannelPeer(1700000001), ChatPrivateSupergroup, "Harbor Lights Crew", "")
	if err != nil {
		t.Fatal(err)
	}
	half := len(msgs) / 2
	if err := paged.Insert(msgs[half:]...); err != nil {
		t.Fatal(err)
	}
	if err := paged.Insert(msgs[:half]...); err != nil {
		t.Fatal(err)
	}
	sameBytes(t, resultFile(t, paged), want)
}

func TestGoldenSavedAndEmpty(t *testing.T) {
	s := openStore(t, t.TempDir())
	saved, _, err := s.EnsureChat(UserPeer(101), ChatSavedMessages, "Saved Messages", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := saved.Append(&Message{ID: 501, Date: time.Unix(1735088400, 0), From: ada, Text: Plain("Buy rope")}); err != nil {
		t.Fatal(err)
	}
	sameBytes(t, resultFile(t, saved), golden(t, "saved"))
	if got := filepath.Base(saved.Dir()); got != "Saved Messages" {
		t.Errorf("folder %q", got)
	}

	// A deleted account: no name to write, none for a folder.
	empty, _, err := s.EnsureChat(UserPeer(104), ChatPersonal, "", "")
	if err != nil {
		t.Fatal(err)
	}
	sameBytes(t, resultFile(t, empty), golden(t, "empty"))
	if got := filepath.Base(empty.Dir()); got != "user104" {
		t.Errorf("folder %q", got)
	}
}

// adopt copies a golden file into a new store as a folder it has no record
// of, and opens it.
func adopt(t *testing.T, name string) (*Store, *Chat) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "ChatExport_2024-12-25")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ResultFile), golden(t, name), 0o600); err != nil {
		t.Fatal(err)
	}
	s := openStore(t, root)
	chats := s.Chats()
	if len(chats) != 1 || chats[0].Folder != "ChatExport_2024-12-25" {
		t.Fatalf("not taken in: %+v", chats)
	}
	c, err := s.Chat(chats[0].Peer)
	if err != nil {
		t.Fatal(err)
	}
	return s, c
}

// TestRoundTrip reads each golden file and writes it back three ways: every
// message through Message, the whole file rewritten, and built anew in an
// empty chat. All give the same bytes, unknown keys included.
func TestRoundTrip(t *testing.T) {
	for _, name := range []string{"group", "saved", "empty", "unknown"} {
		t.Run(name, func(t *testing.T) {
			want := golden(t, name)
			_, c := adopt(t, name)
			var msgs []*Message
			for raw, err := range c.RawMessages() {
				if err != nil {
					t.Fatal(err)
				}
				m, err := DecodeMessage(raw, utc)
				if err != nil {
					t.Fatal(err)
				}
				if got := m.Encode(utc); !bytes.Equal(got, raw) {
					t.Errorf("message %d reads and writes back differently\n got: %s\nwant: %s", m.ID, got, raw)
				}
				msgs = append(msgs, m)
			}
			// From the other end the same messages come, newest first.
			back := len(msgs)
			for raw, err := range c.RawMessagesNewestFirst() {
				if back--; err != nil || back < 0 || !bytes.Equal(raw, msgs[back].Encode(utc)) {
					t.Fatalf("newest first, message %d: %s (%v)", back, raw, err)
				}
			}
			if back != 0 {
				t.Errorf("newest first left %d messages out", back)
			}
			// Replacing every message with itself rewrites the file whole.
			if err := c.Insert(msgs...); err != nil {
				t.Fatal(err)
			}
			sameBytes(t, resultFile(t, c), want)
			// Removing nothing and renaming to the same name change nothing.
			if _, err := c.Remove(123456); err != nil {
				t.Fatal(err)
			}
			if err := c.Rename(c.Header().Name); err != nil {
				t.Fatal(err)
			}
			sameBytes(t, resultFile(t, c), want)
		})
	}
}

// TestUnknownKeysSurviveChanges changes a message a newer Telegram Desktop
// wrote and checks that only the change shows: every unknown key keeps its
// value and its place, in the message, in nested objects and in the header.
func TestUnknownKeysSurviveChanges(t *testing.T) {
	_, c := adopt(t, "unknown")
	m, err := c.Message(7001)
	if err != nil {
		t.Fatal(err)
	}
	if m.Photo.Width != 100 || m.Text[1].Type != "wave" || m.Reactions[0].Recent[0].From.Name != "Ada Park" {
		t.Fatalf("read wrongly: %+v", m)
	}
	m.Reactions[0].Count = 2
	m.Edited = time.Unix(1735092300, 0)
	m.ViaBot = "@tidebot"
	if err := c.Replace(m); err != nil {
		t.Fatal(err)
	}
	if err := c.Rename("Sam Lee (boat)"); err != nil {
		t.Fatal(err)
	}
	want := string(golden(t, "unknown"))
	for _, change := range [][2]string{
		{`"name": "Sam Lee",`, `"name": "Sam Lee (boat)",`},
		{"      \"count\": 1,\n", "      \"count\": 2,\n"},
		// New keys go where Telegram Desktop writes them, between the
		// known keys around them.
		{"   \"date_unixtime\": \"1735092000\",\n", "   \"date_unixtime\": \"1735092000\",\n   \"edited\": \"2024-12-25T02:05:00\",\n   \"edited_unixtime\": \"1735092300\",\n"},
		{"   \"from_id\": \"user102\",\n   \"from_badge\"", "   \"from_id\": \"user102\",\n   \"via_bot\": \"@tidebot\",\n   \"from_badge\""},
	} {
		if !bytes.Contains([]byte(want), []byte(change[0])) {
			t.Fatalf("the golden file has no %q", change[0])
		}
		want = string(bytes.Replace([]byte(want), []byte(change[0]), []byte(change[1]), 1))
	}
	sameBytes(t, resultFile(t, c), []byte(want))

	// A service message keeps the keys of an action this package has never
	// heard of, as the action's fields.
	svc, err := c.Message(7003)
	if err != nil {
		t.Fatal(err)
	}
	if flag, _ := svc.ActionField("flag"); svc.Action != "raise_flag" || flag.s != "blue peter" {
		t.Errorf("service message: %+v", svc)
	}
}
