package gm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/util"
	"go.mau.fi/util/exhttp"
	"google.golang.org/protobuf/proto"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
)

// sessionFile holds the pairing's keys and the Google cookies it needs:
// whoever has it can read and send the phone's messages.
const sessionFile = "session.json"

// Paired reports whether dir holds a pairing, without connecting.
func Paired(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, sessionFile))
	return err == nil
}

// PhoneID names the phone dir's pairing is with: another one, or a phone
// that was reset, has another. "" without a pairing.
func PhoneID(dir string) string {
	auth, err := load(dir)
	if err != nil {
		return ""
	}
	return auth.DestRegID.String()
}

func load(dir string) (*libgm.AuthData, error) {
	b, err := os.ReadFile(filepath.Join(dir, sessionFile))
	if err != nil {
		return nil, err
	}
	auth := libgm.NewAuthData()
	if err := json.Unmarshal(b, auth); err != nil {
		return nil, fmt.Errorf("%s: not a usable pairing", sessionFile) // never quote what is in it
	}
	return auth, nil
}

// Client is one phone.
type Client struct {
	dir  string
	logf func(string, ...any)

	saveMu sync.Mutex
	auth   *libgm.AuthData

	mu   sync.Mutex
	cli  *libgm.Client
	sims map[string]*gmproto.SIMPayload // by the participant id you are on it
	raw  map[string]*gmproto.Conversation
	up   atomic.Bool
}

// Open opens the pairing in dir; nothing connects until Run.
func Open(dir string, logf func(string, ...any)) (*Client, error) {
	auth, err := load(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrUnpaired
	}
	if err != nil {
		return nil, err
	}
	return &Client{dir: dir, logf: logf, auth: auth, sims: map[string]*gmproto.SIMPayload{}, raw: map[string]*gmproto.Conversation{}}, nil
}

func newLib(auth *libgm.AuthData) *libgm.Client {
	c := libgm.NewClient(auth, nil, zerolog.Nop(), exhttp.SensibleClientSettings)
	c.BrowserDetails = proto.Clone(util.BrowserDetailsMessage).(*gmproto.BrowserDetails)
	c.BrowserDetails.OS = "gmsgcli" // what the phone lists this computer as
	return c
}

func save(dir string, auth *libgm.AuthData) error {
	b, err := json.Marshal(auth)
	if err != nil {
		return errors.New("the pairing could not be written down")
	}
	if err := fsutil.EnsurePrivateDir(dir); err != nil {
		return err
	}
	return fsutil.WriteFile(filepath.Join(dir, sessionFile), "", 0o600, b)
}

func (c *Client) save() {
	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	if err := save(c.dir, c.auth); err != nil {
		c.logf("warning: saving the pairing: %v", err)
	}
}

// IsConnected: the phone's messages come in, and requests reach it.
func (c *Client) IsConnected() bool { return c.up.Load() }

func (c *Client) lib() (*libgm.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cli == nil {
		return nil, ErrNotConnected
	}
	return c.cli, nil
}

const (
	settle   = 6 * time.Second  // libgm opens its session a few seconds after connecting
	retake   = time.Minute      // Google Messages open in a browser has the line: take it back after this,
	retakeTo = 15 * time.Minute // doubling up to this while the browser keeps taking it
)

// Run connects and hands what the phone sends to handle, until ctx ends
// (nil), the pairing is over (ErrUnpaired) or the line breaks for good.
// handle must not block on requests to the phone.
func (c *Client) Run(ctx context.Context, handle func(any)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cli := newLib(c.auth)
	ended := make(chan error, 1)
	end := func(err error) {
		select {
		case ended <- err:
		default:
		}
	}
	setUp := func(up bool, why string) {
		if c.up.Swap(up) != up || !up {
			handle(Connection{Up: up, Why: why})
		}
	}
	var pushedOut atomic.Int64 // when a browser last took the line
	wait := retake
	cli.SetEventHandler(func(evt any) {
		if ctx.Err() != nil {
			return
		}
		switch e := evt.(type) {
		case *events.AuthTokenRefreshed, *events.CookiesUpdated:
			go c.save()
		case *events.GaiaLoggedOut, *gmproto.RevokePairData:
			end(ErrUnpaired)
		case *events.ListenFatalError:
			end(why(e.Error))
		case *events.PingFailed:
			if err := why(e.Error); errors.Is(err, ErrUnpaired) {
				end(err)
			}
		case *events.ListenTemporaryError:
			setUp(false, "no connection to Google")
		case *events.PhoneNotResponding:
			setUp(false, "the phone is not answering")
		case *events.ListenRecovered, *events.PhoneRespondingAgain:
			setUp(true, "")
			handle(CatchUp{})
		case *events.NoDataReceived:
			handle(CatchUp{})
		case *gmproto.UserAlertEvent:
			switch e.GetAlertType() {
			case gmproto.AlertType_BROWSER_ACTIVE:
				setUp(true, "")
				handle(CatchUp{})
			case gmproto.AlertType_MOBILE_DATABASE_SYNC_COMPLETE, gmproto.AlertType_PUSH_THROTTLE_ENDED:
				handle(CatchUp{})
			case gmproto.AlertType_BROWSER_INACTIVE, gmproto.AlertType_BROWSER_INACTIVE_FROM_TIMEOUT, gmproto.AlertType_BROWSER_INACTIVE_FROM_INACTIVITY:
				setUp(false, "Google Messages is open in a browser, which only one computer can be at a time")
				now := time.Now().UnixNano()
				if last := pushedOut.Swap(now); last != 0 && time.Duration(now-last) < 2*retakeTo {
					wait = min(wait*2, retakeTo)
				} else {
					wait = retake
				}
				time.AfterFunc(wait, func() {
					if ctx.Err() == nil && !c.up.Load() {
						if err := cli.SetActiveSession(ctx); err != nil {
							end(why(err))
						}
					}
				})
			}
		case *gmproto.Settings:
			c.mu.Lock()
			for _, s := range e.GetSIMCards() {
				c.sims[s.GetSIMParticipant().GetID()] = s.GetSIMData().GetSIMPayload()
			}
			c.mu.Unlock()
		case *gmproto.Conversation:
			v := c.seen(e)
			handle(&v)
		case *libgm.WrappedMessage:
			v := message(e.Message)
			handle(&v)
		}
	})
	if err := cli.Connect(ctx); err != nil {
		cli.Disconnect()
		return why(err)
	}
	c.mu.Lock()
	c.cli = cli
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.cli = nil
		c.mu.Unlock()
		c.up.Store(false)
		cli.Disconnect()
		c.save()
	}()
	ready := time.AfterFunc(settle, func() {
		if ctx.Err() == nil && !c.up.Load() && pushedOut.Load() == 0 {
			setUp(true, "")
			handle(CatchUp{})
		}
	})
	defer ready.Stop()
	select {
	case <-ctx.Done():
		return nil
	case err := <-ended:
		return err
	}
}

// why says in our own terms what an error of libgm's means. Its own text
// can hold what a server answered, so it is not passed on whole.
func why(err error) error {
	var h events.HTTPError
	var r events.RequestError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, events.ErrRequestedEntityNotFound), errors.Is(err, events.ErrInvalidCredentials),
		errors.Is(err, libgm.ErrPairingKeysRejected), errors.Is(err, libgm.ErrPairingPermissionDenied):
		return ErrUnpaired
	case errors.Is(err, libgm.ErrPhoneNotResponding), errors.Is(err, libgm.ErrConnectionClosed), errors.Is(err, libgm.ErrNoServerResponse):
		return ErrUncertain
	case errors.As(err, &h):
		if h.Action == "polling" && h.Resp.StatusCode == http.StatusUnauthorized {
			return ErrUnpaired
		}
		if h.Resp.StatusCode >= 500 {
			return fmt.Errorf("%w (Google answered %d)", ErrUncertain, h.Resp.StatusCode)
		}
		return fmt.Errorf("Google refused it (%d)", h.Resp.StatusCode)
	case errors.As(err, &r):
		return errors.New("Google refused it")
	}
	return err
}

// seen keeps the phone's own record of a chat, which some requests need.
func (c *Client) seen(v *gmproto.Conversation) Chat {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.raw[v.GetConversationID()] = v
	return chat(v)
}

// sim is which SIM a message in the chat goes out on: the chat's own.
func (c *Client) sim(ch Chat) *gmproto.SIMPayload {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.sims[ch.Outgoing]; s != nil {
		return s
	}
	return c.raw[ch.ID].GetSimCard().GetSIMData().GetSIMPayload()
}

// Chats is every chat in the phone's inbox and archive, newest first.
func (c *Client) Chats(ctx context.Context) ([]Chat, error) {
	cli, err := c.lib()
	if err != nil {
		return nil, err
	}
	var out []Chat
	had := map[string]bool{}
	for _, folder := range []gmproto.ListConversationsRequest_Folder{gmproto.ListConversationsRequest_INBOX, gmproto.ListConversationsRequest_ARCHIVE} {
		var cur *gmproto.Cursor
		for {
			r, err := cli.ListConversations(ctx, &gmproto.ListConversationsRequest{Count: 100, Folder: folder, Cursor: cur})
			if err != nil {
				return nil, why(err)
			}
			fresh := false
			for _, v := range r.GetConversations() {
				if id := v.GetConversationID(); id != "" && !had[id] {
					had[id], fresh = true, true
					out = append(out, c.seen(v))
				}
			}
			if cur = r.GetCursor(); !fresh || cur == nil {
				break
			}
		}
	}
	return out, nil
}

// Chat asks the phone about one chat.
func (c *Client) Chat(ctx context.Context, id string) (Chat, error) {
	cli, err := c.lib()
	if err != nil {
		return Chat{}, err
	}
	v, err := cli.GetConversation(ctx, id)
	if err != nil {
		return Chat{}, why(err)
	}
	if v.GetConversationID() == "" {
		return Chat{}, errors.New("the phone does not have that chat")
	}
	return c.seen(v), nil
}

// NewChat is the chat with a number, made on the phone if there is none.
func (c *Client) NewChat(ctx context.Context, number string) (Chat, error) {
	cli, err := c.lib()
	if err != nil {
		return Chat{}, err
	}
	r, err := cli.GetOrCreateConversation(ctx, &gmproto.GetOrCreateConversationRequest{
		Numbers: []*gmproto.ContactNumber{{MysteriousInt: 2, Number: number, Number2: number}},
	})
	if err != nil {
		return Chat{}, why(err)
	}
	if r.GetConversation().GetConversationID() == "" {
		return Chat{}, fmt.Errorf("the phone did not open a chat with %s", number)
	}
	return c.seen(r.GetConversation()), nil
}

// Page is where the next, older page of a chat begins.
type Page struct{ cur *gmproto.Cursor }

// Messages is a page of a chat, in the phone's order; next is nil at the
// chat's beginning.
func (c *Client) Messages(ctx context.Context, chatID string, from *Page) (msgs []Message, next *Page, err error) {
	cli, err := c.lib()
	if err != nil {
		return nil, nil, err
	}
	var cur *gmproto.Cursor
	if from != nil {
		cur = from.cur
	}
	r, err := cli.FetchMessages(ctx, chatID, 100, cur)
	if err != nil {
		return nil, nil, why(err)
	}
	for _, m := range r.GetMessages() {
		msgs = append(msgs, message(m))
	}
	if r.GetCursor() != nil && len(msgs) > 0 {
		next = &Page{r.GetCursor()}
	}
	return msgs, next, nil
}

// sendAgain is when a send the phone turned down for the moment is tried
// again, under the same name, so that it can't go out twice.
var sendAgain = []time.Duration{3 * time.Second, 8 * time.Second}

// NewTmpID names a message to send as Google's own page does.
func NewTmpID() string { return util.GenerateTmpID() }

// Send hands m to the phone. No error means the phone took it; whether it
// went out comes as a *Message, with its TmpID if the phone kept that.
func (c *Client) Send(ctx context.Context, to Chat, m Outgoing) error {
	cli, err := c.lib()
	if err != nil {
		return err
	}
	req := &gmproto.SendMessageRequest{
		ConversationID: to.ID, TmpID: m.TmpID, SIMPayload: c.sim(to),
		MessagePayload: &gmproto.MessagePayload{TmpID: m.TmpID, TmpID2: m.TmpID, ConversationID: to.ID, ParticipantID: to.Outgoing},
	}
	if m.ReplyTo != "" {
		req.Reply = &gmproto.ReplyPayload{MessageID: m.ReplyTo}
	}
	if m.File != "" {
		data, err := os.ReadFile(m.File)
		if err != nil {
			return err
		}
		kind := mime.TypeByExtension(filepath.Ext(m.File))
		if kind == "" {
			kind = http.DetectContentType(data)
		}
		if t, _, err := mime.ParseMediaType(kind); err == nil {
			kind = t
		}
		media, err := cli.UploadMedia(ctx, data, filepath.Base(m.File), kind)
		if err != nil {
			return fmt.Errorf("uploading the file: %v", why(err)) // nothing was sent yet, so never uncertain
		}
		req.MessagePayload.MessageInfo = append(req.MessagePayload.MessageInfo, &gmproto.MessageInfo{Data: &gmproto.MessageInfo_MediaContent{MediaContent: media}})
	}
	if m.Text != "" {
		req.MessagePayload.MessageInfo = append(req.MessagePayload.MessageInfo, &gmproto.MessageInfo{
			Data: &gmproto.MessageInfo_MessageContent{MessageContent: &gmproto.MessageContent{Content: m.Text}},
		})
	}
	for i := 0; ; i++ {
		r, err := cli.SendMessage(ctx, req)
		if err != nil {
			if ctx.Err() != nil { // asked, and nobody waited for the answer
				return ErrUncertain
			}
			return why(err)
		}
		switch r.GetStatus() {
		case gmproto.SendMessageResponse_SUCCESS:
			return nil
		case gmproto.SendMessageResponse_FAILURE_2, gmproto.SendMessageResponse_FAILURE_3:
			if i < len(sendAgain) {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(sendAgain[i]):
					continue
				}
			}
			return errors.New("the phone could not send it (no signal or SIM?)")
		case gmproto.SendMessageResponse_FAILURE_4:
			return errors.New("the phone would not send it: is Google Messages its default texting app?")
		}
		return errors.New("the phone would not send it")
	}
}

// React puts emoji on a message, in place of had; "" takes had away.
func (c *Client) React(ctx context.Context, in Chat, msgID, emoji, had string) error {
	cli, err := c.lib()
	if err != nil {
		return err
	}
	action := gmproto.SendReactionRequest_ADD
	switch {
	case emoji == "":
		action, emoji = gmproto.SendReactionRequest_REMOVE, had
	case had != "":
		action = gmproto.SendReactionRequest_SWITCH
	}
	r, err := cli.SendReaction(ctx, &gmproto.SendReactionRequest{
		MessageID: msgID, ReactionData: gmproto.MakeReactionData(emoji), Action: action, SIMPayload: c.sim(in),
	})
	return took(r.GetSuccess(), err)
}

func took(ok bool, err error) error {
	if err != nil {
		return why(err)
	}
	if !ok {
		return errors.New("the phone would not do it")
	}
	return nil
}

// MarkRead marks the chat read up to a message.
func (c *Client) MarkRead(ctx context.Context, chatID, msgID string) error {
	cli, err := c.lib()
	if err != nil {
		return err
	}
	return why(cli.MarkRead(ctx, chatID, msgID))
}

// DeleteChat deletes the chat on the phone.
func (c *Client) DeleteChat(ctx context.Context, ch Chat) error {
	cli, err := c.lib()
	if err != nil {
		return err
	}
	return why(cli.DeleteConversation(ctx, ch.ID, number(ch)))
}

// Leave leaves an RCS group.
func (c *Client) Leave(ctx context.Context, ch Chat) error {
	cli, err := c.lib()
	if err != nil {
		return err
	}
	r, err := cli.LeaveRCSGroup(ctx, &gmproto.LeaveRCSGroupRequest{ConversationID: ch.ID, SIMPayload: c.sim(ch)})
	return took(r.GetSuccess(), err)
}

// Block blocks who the chat is with, and with report tells Google it is
// spam.
func (c *Client) Block(ctx context.Context, ch Chat, report bool) error {
	cli, err := c.lib()
	if err != nil {
		return err
	}
	action := gmproto.ConversationActionStatus_BLOCK
	if report {
		action = gmproto.ConversationActionStatus_BLOCK_AND_REPORT
	}
	data := &gmproto.DeleteConversationData{ConversationID: ch.ID}
	if n := number(ch); n != "" {
		data.Phone = &n
	}
	r, err := cli.UpdateConversation(ctx, &gmproto.UpdateConversationRequest{
		Action: action, ConversationID: ch.ID, Action5: &gmproto.ConversationAction5{Field2: true},
		Data: &gmproto.UpdateConversationRequest_DeleteData{DeleteData: data},
	})
	return took(r.GetSuccess(), err)
}

func number(ch Chat) string {
	if ch.Group {
		return ""
	}
	p, _ := ch.Other()
	return p.Number
}

// Download writes an attachment to w.
func (c *Client) Download(ctx context.Context, m Media, w io.Writer) error {
	cli, err := c.lib()
	if err != nil {
		return err
	}
	r, _, err := cli.DownloadMedia(ctx, m.ID, m.Key)
	if err != nil {
		return why(err)
	}
	defer r.Close()
	_, err = io.Copy(w, r)
	return err
}

// Upload asks the phone to upload a message's attachment again, in full. It
// answers the message as it is now; the new upload may come later, as a
// *Message.
func (c *Client) Upload(ctx context.Context, msgID, part string) (Message, error) {
	cli, err := c.lib()
	if err != nil {
		return Message{}, err
	}
	m, err := cli.GetFullSizeImage(ctx, msgID, part)
	if err != nil {
		return Message{}, why(err)
	}
	if m == nil {
		return Message{}, errors.New("the phone no longer has the file")
	}
	return message(m), nil
}

// Unpair ends the pairing, on the phone too when it can be reached.
func (c *Client) Unpair(ctx context.Context) error {
	cli := newLib(c.auth)
	err := cli.Connect(ctx)
	if err == nil {
		select {
		case <-ctx.Done():
		case <-time.After(settle):
		}
		err = cli.Unpair(ctx)
		time.Sleep(time.Second) // it is sent without an answer
	}
	cli.Disconnect()
	if rmErr := os.Remove(filepath.Join(c.dir, sessionFile)); rmErr != nil {
		return rmErr
	}
	if err != nil {
		return fmt.Errorf("%w: remove it on the phone too, in Google Messages → Device pairing", ErrNotTold)
	}
	return nil
}

// ErrNotTold: the pairing's keys are gone from here, and the phone was not
// told.
var ErrNotTold = errors.New("the phone could not be told")
