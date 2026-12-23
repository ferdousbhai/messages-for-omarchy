package tg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

func TestNewRequiresOwnCredentials(t *testing.T) {
	tests := map[string]func(*Options){
		"no api id":             func(o *Options) { o.APIID = 0 },
		"negative api id":       func(o *Options) { o.APIID = -1 },
		"no api hash":           func(o *Options) { o.APIHash = "  " },
		"Telegram Desktop's id": func(o *Options) { o.APIID = 2040 },
		"Telegram Android's id": func(o *Options) { o.APIID = 6 },
		"no dir":                func(o *Options) { o.Dir = "" },
	}
	for name, breakIt := range tests {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "account")
			opts := testOptions(dir)
			breakIt(&opts)
			if c, err := New(opts); err == nil || c != nil {
				t.Fatalf("New accepted the options: %v", err)
			}
			if _, err := os.Stat(dir); err == nil {
				t.Error("a refused client still created its directory")
			}
		})
	}
	// The zero Options has no credentials: there is no default to fall back on.
	if _, err := New(Options{}); err == nil || !strings.Contains(err.Error(), "my.telegram.org") {
		t.Errorf("zero options: %v", err)
	}
}

func TestNewRequiresHonestIdentity(t *testing.T) {
	tests := map[string]func(*Options){
		"no device model":    func(o *Options) { o.DeviceModel = "" },
		"no system version":  func(o *Options) { o.SystemVersion = "" },
		"no app version":     func(o *Options) { o.AppVersion = " " },
		"desktop app name":   func(o *Options) { o.AppVersion = "Telegram Desktop 6.9.1 x64" },
		"desktop short name": func(o *Options) { o.DeviceModel = "tdesktop" },
		"android app name":   func(o *Options) { o.AppVersion = "Telegram Android 11.0" },
		"lower case":         func(o *Options) { o.SystemVersion = "telegram web" },
	}
	for name, breakIt := range tests {
		t.Run(name, func(t *testing.T) {
			opts := testOptions(t.TempDir())
			breakIt(&opts)
			if _, err := New(opts); err == nil {
				t.Fatal("New accepted the identity")
			}
		})
	}
}

// What gotd is given is what the caller passed, and nothing of another app.
func TestIdentityPassedToGotd(t *testing.T) {
	opts := testOptions(t.TempDir())
	opts.DeviceModel, opts.SystemVersion, opts.AppVersion = "tgcli", "Arch Linux", "tgcli 1.2.3"
	c, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, withUpdates := range []bool{false, true} {
		var handler tg.UpdateDispatcher
		got := c.clientOptions(nil)
		if withUpdates {
			handler = tg.NewUpdateDispatcher()
			got = c.clientOptions(handler)
		}
		d := got.Device
		if d.DeviceModel != "tgcli" || d.SystemVersion != "Arch Linux" || d.AppVersion != "tgcli 1.2.3" {
			t.Errorf("device = %+v", d)
		}
		if d.SystemLangCode != "en" || d.LangCode != "en" {
			t.Errorf("language codes = %q %q", d.SystemLangCode, d.LangCode)
		}
		// The official apps name their language pack; this tool has none.
		if d.LangPack != "" || d.Params != nil {
			t.Errorf("device carries another client's parameters: %+v", d)
		}
		if got.NoUpdates == withUpdates {
			t.Errorf("NoUpdates = %v with handler=%v", got.NoUpdates, withUpdates)
		}
		if got.SessionStorage == nil || len(got.Middlewares) == 0 {
			t.Errorf("session storage or middlewares missing: %+v", got)
		}
		if _, ok := got.Middlewares[0].(passiveGuard); !ok {
			t.Errorf("the passive guard is not the outermost middleware: %T", got.Middlewares[0])
		}
	}
}

type recorder struct{ calls []string }

func (r *recorder) Invoke(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
	r.calls = append(r.calls, methodName(input))
	return nil
}

func TestPassiveGuard(t *testing.T) {
	rec := &recorder{}
	c, _ := newTestClient(t, rec)
	api, err := c.api()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	peer := &tg.InputPeerUser{UserID: 5, AccessHash: 55}
	forbidden := map[string]func() error{
		"messages.readHistory": func() error {
			_, err := api.MessagesReadHistory(ctx, &tg.MessagesReadHistoryRequest{Peer: peer, MaxID: 1})
			return err
		},
		"channels.readHistory": func() error {
			_, err := api.ChannelsReadHistory(ctx, &tg.ChannelsReadHistoryRequest{Channel: &tg.InputChannel{ChannelID: 9}, MaxID: 1})
			return err
		},
		"messages.readMessageContents": func() error {
			_, err := api.MessagesReadMessageContents(ctx, []int{1})
			return err
		},
		"channels.readMessageContents": func() error {
			_, err := api.ChannelsReadMessageContents(ctx, &tg.ChannelsReadMessageContentsRequest{Channel: &tg.InputChannel{ChannelID: 9}, ID: []int{1}})
			return err
		},
		"messages.readMentions": func() error {
			_, err := api.MessagesReadMentions(ctx, &tg.MessagesReadMentionsRequest{Peer: peer})
			return err
		},
		"messages.setTyping": func() error {
			_, err := api.MessagesSetTyping(ctx, &tg.MessagesSetTypingRequest{Peer: peer, Action: &tg.SendMessageTypingAction{}})
			return err
		},
		"account.updateStatus": func() error {
			_, err := api.AccountUpdateStatus(ctx, false)
			return err
		},
		"messages.receivedMessages": func() error {
			_, err := api.MessagesReceivedMessages(ctx, 1)
			return err
		},
		"phone.receivedCall": func() error {
			_, err := api.PhoneReceivedCall(ctx, tg.InputPhoneCall{ID: 1})
			return err
		},
		"messages.sendScreenshotNotification": func() error {
			_, err := api.MessagesSendScreenshotNotification(ctx, &tg.MessagesSendScreenshotNotificationRequest{Peer: peer})
			return err
		},
		"messages.getMessagesViews": func() error {
			_, err := api.MessagesGetMessagesViews(ctx, &tg.MessagesGetMessagesViewsRequest{Peer: peer, ID: []int{1}, Increment: true})
			return err
		},
	}
	for name, call := range forbidden {
		if !forbiddenMethods[name] {
			t.Errorf("%s is not in the forbidden list", name)
		}
		if err := call(); !errors.Is(err, ErrForbiddenRequest) {
			t.Errorf("%s: %v, want ErrForbiddenRequest", name, err)
		}
	}
	if len(rec.calls) != 0 {
		t.Fatalf("forbidden requests reached the connection: %v", rec.calls)
	}
	// A method named like the forbidden ones is refused without being
	// listed: Telegram adds such methods over time.
	if _, err := api.MessagesReadFeaturedStickers(ctx, []int64{1}); !errors.Is(err, ErrForbiddenRequest) {
		t.Errorf("messages.readFeaturedStickers: %v, want ErrForbiddenRequest", err)
	}
	for _, name := range []string{"messages.readSomethingNew", "stories.receivedStory", "messages.setFutureTyping"} {
		if !reveals(name) {
			t.Errorf("%s would get through", name)
		}
	}
	for _, name := range []string{"messages.getHistory", "updates.getDifference", "upload.getFile", "auth.exportLoginToken", "messages.sendMessage"} {
		if reveals(name) {
			t.Errorf("%s is refused", name)
		}
	}
	// Reading does get through. (The recorder answers with no body, so
	// only that the call was made matters.)
	_, _ = api.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{Peer: peer})
	if len(rec.calls) != 1 || rec.calls[0] != "messages.getHistory" {
		t.Errorf("allowed request not passed on: %v", rec.calls)
	}
}

// MarkRead is the one way a read request leaves: for the chat it names, and
// only through it. The same request made any other way is still refused.
func TestMarkReadIsTheOnlyWayPastTheGuard(t *testing.T) {
	rec := &recorder{}
	c, _ := newTestClient(t, rec)
	c.peers.upsert([]Peer{
		{PeerID: user(7), Kind: KindUser, AccessHash: 77, FirstName: "Noor"},
		{PeerID: channel(20), Kind: KindSupergroup, AccessHash: 200, Title: "Harbor Lights"},
	})
	ctx := context.Background()
	if err := c.MarkRead(ctx, user(7), 41, false); err != nil {
		t.Fatal(err)
	}
	if err := c.MarkRead(ctx, channel(20), 9, true); err != nil {
		t.Fatal(err)
	}
	// Nothing to read up to, as for a chat that holds no saved message: the
	// mark alone is taken away, and nothing is read.
	if err := c.MarkRead(ctx, user(7), 0, true); err != nil {
		t.Fatal(err)
	}
	if err := c.MarkRead(ctx, user(7), 0, false); err != nil {
		t.Fatal(err)
	}
	want := []string{"messages.readHistory", "channels.readHistory", "messages.markDialogUnread", "messages.markDialogUnread"}
	if !slices.Equal(rec.calls, want) {
		t.Fatalf("MarkRead sent %v, want %v", rec.calls, want)
	}
	// A chat Telegram never named cannot be marked, and nothing is sent.
	if err := c.MarkRead(ctx, user(8), 1, false); !errors.Is(err, ErrPeerNotFound) {
		t.Errorf("an unknown chat: %v", err)
	}
	// Having marked one chat read opens nothing: the guard still refuses
	// the request from anywhere else, and every other revealing method even
	// from a context that was asked.
	api, _ := c.api()
	if _, err := api.MessagesReadHistory(ctx, &tg.MessagesReadHistoryRequest{Peer: &tg.InputPeerUser{UserID: 7, AccessHash: 77}, MaxID: 41}); !errors.Is(err, ErrForbiddenRequest) {
		t.Errorf("a read request outside MarkRead: %v", err)
	}
	owner := context.WithValue(ctx, ownerAsked{}, true)
	if _, err := api.MessagesSetTyping(owner, &tg.MessagesSetTypingRequest{Peer: &tg.InputPeerUser{UserID: 7}, Action: &tg.SendMessageTypingAction{}}); !errors.Is(err, ErrForbiddenRequest) {
		t.Errorf("typing, asked or not: %v", err)
	}
	if _, err := api.MessagesReadMessageContents(owner, []int{1}); !errors.Is(err, ErrForbiddenRequest) {
		t.Errorf("reading a message's contents, asked or not: %v", err)
	}
	if len(rec.calls) != len(want) {
		t.Errorf("more reached the connection: %v", rec.calls)
	}
}

// Blocking is for users, and asks Telegram once.
func TestBlock(t *testing.T) {
	rec := &recorder{}
	c, _ := newTestClient(t, rec)
	c.peers.upsert([]Peer{{PeerID: user(7), Kind: KindUser, AccessHash: 77, FirstName: "Noor"}})
	ctx := context.Background()
	if err := c.Block(ctx, user(7)); err != nil || !slices.Equal(rec.calls, []string{"contacts.block"}) {
		t.Fatalf("Block: %v, sent %v", err, rec.calls)
	}
	if err := c.Block(ctx, chat(3)); err == nil || len(rec.calls) != 1 {
		t.Errorf("a group was blocked: %v, sent %v", err, rec.calls)
	}
}

// goName is the name gotd generates for a method: "messages.readHistory"
// is Client.MessagesReadHistory and MessagesReadHistoryRequest.
func goName(method string) string {
	ns, name, _ := strings.Cut(method, ".")
	return strings.ToUpper(ns[:1]) + ns[1:] + strings.ToUpper(name[:1]) + name[1:]
}

// No file of this package may call, or even name, a method that marks
// something read, shows typing or sets the account online. passive.go is the
// one exception: it lists them in order to refuse them. gotd's message
// helper package is refused too, because its builders can send typing.
func TestSourceNeverAcknowledges(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) < 8 {
		t.Fatalf("source files not found: %v %v", files, err)
	}
	var needles []string
	for method := range forbiddenMethods {
		needles = append(needles, regexp.QuoteMeta(method), goName(method))
	}
	needles = append(needles,
		`td/telegram/message"`, `td/telegram/message/`, // typing lives behind these
		`UpdateStatus\(`, `SetTyping`, `Read(History|MessageContents|Mentions|Reactions|Discussion)(Request|\()`,
		`SetOffline|SetOnline|UserStatusOnline`,
	)
	forbidden := regexp.MustCompile(strings.Join(needles, "|"))
	if !forbidden.MatchString("api.MessagesReadHistory(ctx, req)") || !forbidden.MatchString(`"account.updateStatus"`) ||
		!forbidden.MatchString("api.ChannelsReadMessageContents(") {
		t.Fatal("the scan does not catch what it is for")
	}
	scanned := 0
	for _, file := range files {
		if file == "passive.go" || strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		scanned++
		for i, line := range strings.Split(string(src), "\n") {
			if m := forbidden.FindString(line); m != "" {
				t.Errorf("%s:%d names %q: this client never marks read, types or goes online", file, i+1, m)
			}
		}
	}
	if scanned < 8 {
		t.Fatalf("only %d files scanned", scanned)
	}
}

// The package must not carry anyone's credentials: no api_hash-shaped
// constant anywhere in its non-test source.
func TestSourceHasNoEmbeddedHash(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	hash := regexp.MustCompile(`\b[0-9a-f]{32}\b`)
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if m := hash.Find(src); m != nil {
			t.Errorf("%s contains what looks like an api_hash: %s", file, m)
		}
	}
}

func TestRunNeedsLogin(t *testing.T) {
	c, err := New(testOptions(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if c.IsAuthed() || c.IsConnected() {
		t.Error("a new directory is signed in")
	}
	// Nothing is dialled for an account that was never signed in.
	if err := c.Run(context.Background(), nil, nil); !errors.Is(err, ErrNotAuthed) {
		t.Errorf("Run = %v, want ErrNotAuthed", err)
	}
	if err := c.Logout(context.Background()); !errors.Is(err, ErrNotAuthed) {
		t.Errorf("Logout = %v, want ErrNotAuthed", err)
	}
	if _, err := c.History(context.Background(), user(1), 0, 10); !errors.Is(err, ErrNotConnected) {
		t.Errorf("History = %v, want ErrNotConnected", err)
	}
	if _, err := c.SendText(context.Background(), user(1), "hi", 0); !errors.Is(err, ErrNotConnected) {
		t.Errorf("SendText = %v, want ErrNotConnected", err)
	}
	if err := c.DownloadFile(context.Background(), FileRef{ID: 1}, "x"); !errors.Is(err, ErrNotConnected) {
		t.Errorf("DownloadFile = %v, want ErrNotConnected", err)
	}
}
