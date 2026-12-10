package tg

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/gotd/td/tgtest"
)

// The login flows, against the in-process test server (see run_test.go).
// Two-step verification's password check itself needs the server side of
// SRP, which the test server does not have; what is covered here is that
// the continuation is reached and how it ends without a password.

var loginOwner = &tg.User{ID: testSelf, AccessHash: 1, Self: true, FirstName: "Owner", Phone: "15550100"}

// signedOut makes users.getUsers refuse until authed is set, as Telegram
// does for a key that is not signed in.
func signedOut(d *tgtest.Dispatcher, authed *atomic.Bool) {
	d.HandleFunc(tg.UsersGetUsersRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
		if !authed.Load() {
			return server.SendErr(req, tgerr.New(401, "AUTH_KEY_UNREGISTERED"))
		}
		return server.SendVector(req, loginOwner)
	})
}

// newLogin is a client with no account yet, pointed at the test server.
func newLogin(t *testing.T, setup func(d *tgtest.Dispatcher)) (*Client, context.Context) {
	t.Helper()
	c, ctx := localServer(t, setup)
	c.forget()
	return c, ctx
}

func checkLoggedIn(t *testing.T, c *Client) {
	t.Helper()
	self, ok := c.Self()
	if !ok || self.ID != testSelf || self.FirstName != "Owner" || !c.IsAuthed() {
		t.Errorf("after login: self=%+v authed=%v", self, ok)
	}
	if got, ok := loadAccount(c.opts.Dir); !ok || got != self {
		t.Errorf("account file: %+v %v", got, ok)
	}
	if got := mode(t, filepath.Join(c.opts.Dir, sessionFile)); got != 0o600 {
		t.Errorf("session file mode %o", got)
	}
	// A new Client on the same directory is signed in without a login.
	re, err := New(testOptions(c.opts.Dir))
	if err != nil || !re.IsAuthed() {
		t.Errorf("reopened: authed=%v err=%v", re != nil && re.IsAuthed(), err)
	}
}

func TestLoginQR(t *testing.T) {
	t.Parallel()
	var (
		authed  atomic.Bool
		exports atomic.Int32
	)
	c, ctx := newLogin(t, func(d *tgtest.Dispatcher) {
		signedOut(d, &authed)
		d.HandleFunc(tg.AuthExportLoginTokenRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
			var r tg.AuthExportLoginTokenRequest
			if err := r.Decode(req.Buf); err != nil {
				return err
			}
			if r.APIID != 123456 || r.APIHash == "" {
				t.Errorf("login token asked with api id %d", r.APIID)
			}
			switch exports.Add(1) {
			case 1:
				// Expires at once, so the client must ask for another.
				return server.SendResult(req, &tg.AuthLoginToken{Expires: int(time.Now().Unix()), Token: []byte("first")})
			case 2:
				// The phone scans this one: Telegram tells the waiting
				// client with an update.
				session := req.Session
				go func() {
					time.Sleep(20 * time.Millisecond)
					_ = server.SendUpdates(context.Background(), session, &tg.UpdateLoginToken{})
				}()
				return server.SendResult(req, &tg.AuthLoginToken{Expires: int(time.Now().Add(time.Minute).Unix()), Token: []byte("second")})
			default:
				authed.Store(true)
				return server.SendResult(req, &tg.AuthLoginTokenSuccess{Authorization: &tg.AuthAuthorization{User: loginOwner}})
			}
		})
	})

	var (
		mu    sync.Mutex
		shown []QRCode
	)
	err := c.LoginQR(ctx, QRLogin{Show: func(_ context.Context, code QRCode) error {
		mu.Lock()
		shown = append(shown, code)
		mu.Unlock()
		return nil
	}})
	if err != nil {
		t.Fatalf("LoginQR: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(shown) != 2 {
		t.Fatalf("codes shown: %+v", shown)
	}
	// base64url of "first" and "second".
	if shown[0].URL != "tg://login?token=Zmlyc3Q=" || shown[1].URL != "tg://login?token=c2Vjb25k" {
		t.Errorf("urls: %q %q", shown[0].URL, shown[1].URL)
	}
	if !shown[1].Expires.After(shown[0].Expires) || time.Until(shown[1].Expires) > time.Minute {
		t.Errorf("expiries: %v %v", shown[0].Expires, shown[1].Expires)
	}
	checkLoggedIn(t, c)

	// Signed in already: no code is shown and nothing is exported.
	before := exports.Load()
	if err := c.LoginQR(ctx, QRLogin{Show: func(context.Context, QRCode) error {
		t.Error("a code was shown to a signed-in session")
		return nil
	}}); err != nil || exports.Load() != before {
		t.Errorf("second login: err=%v exports=%d", err, exports.Load()-before)
	}
}

func TestLoginQRNeedsPassword(t *testing.T) {
	t.Parallel()
	var (
		authed  atomic.Bool
		exports atomic.Int32
	)
	c, ctx := newLogin(t, func(d *tgtest.Dispatcher) {
		signedOut(d, &authed)
		d.HandleFunc(tg.AuthExportLoginTokenRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
			if exports.Add(1) == 1 {
				session := req.Session
				go func() {
					time.Sleep(20 * time.Millisecond)
					_ = server.SendUpdates(context.Background(), session, &tg.UpdateLoginToken{})
				}()
				return server.SendResult(req, &tg.AuthLoginToken{Expires: int(time.Now().Add(time.Minute).Unix()), Token: []byte("t")})
			}
			// The phone accepted, but the account has two-step verification.
			return server.SendErr(req, tgerr.New(401, "SESSION_PASSWORD_NEEDED"))
		})
	})
	err := c.LoginQR(ctx, QRLogin{Show: func(context.Context, QRCode) error { return nil }})
	if !errors.Is(err, ErrPasswordNeeded) {
		t.Fatalf("LoginQR without a password callback = %v, want ErrPasswordNeeded", err)
	}
	if c.IsAuthed() {
		t.Error("signed in without the password")
	}

	// With a callback the password is asked for; an error from it ends
	// the login.
	exports.Store(0)
	asked := 0
	nope := errors.New("user gave up")
	err = c.LoginQR(ctx, QRLogin{
		Show: func(context.Context, QRCode) error { return nil },
		Password: func(_ context.Context, wrong bool) (string, error) {
			asked++
			if wrong {
				t.Error("first question marked as a retry")
			}
			return "", nope
		},
	})
	if !errors.Is(err, nope) || asked != 1 {
		t.Errorf("err=%v, asked %d times", err, asked)
	}
}

func TestLoginPhone(t *testing.T) {
	t.Parallel()
	var (
		authed  atomic.Bool
		signIns atomic.Int32
	)
	c, ctx := newLogin(t, func(d *tgtest.Dispatcher) {
		signedOut(d, &authed)
		d.HandleFunc(tg.AuthSendCodeRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
			var r tg.AuthSendCodeRequest
			if err := r.Decode(req.Buf); err != nil {
				return err
			}
			if r.PhoneNumber != "+15550100" || r.APIID != 123456 {
				t.Errorf("code request: %+v", r)
			}
			return server.SendResult(req, &tg.AuthSentCode{Type: &tg.AuthSentCodeTypeApp{Length: 5}, PhoneCodeHash: "hash"})
		})
		d.HandleFunc(tg.AuthSignInRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
			var r tg.AuthSignInRequest
			if err := r.Decode(req.Buf); err != nil {
				return err
			}
			signIns.Add(1)
			if r.PhoneCodeHash != "hash" || r.PhoneCode != "12345" {
				return server.SendErr(req, tgerr.New(400, "PHONE_CODE_INVALID"))
			}
			authed.Store(true)
			return server.SendResult(req, &tg.AuthAuthorization{User: loginOwner})
		})
	})

	var infos []CodeInfo
	err := c.LoginPhone(ctx, PhoneLogin{
		Phone: func(context.Context) (string, error) { return "+15550100", nil },
		Code: func(_ context.Context, info CodeInfo) (string, error) {
			infos = append(infos, info)
			if !info.Wrong {
				return "00000", nil // a typo first
			}
			return "12345", nil
		},
	})
	if err != nil {
		t.Fatalf("LoginPhone: %v", err)
	}
	diff(t, infos, []CodeInfo{{Via: "app", Length: 5}, {Via: "app", Length: 5, Wrong: true}})
	if signIns.Load() != 2 {
		t.Errorf("%d sign-in attempts", signIns.Load())
	}
	checkLoggedIn(t, c)
}

func TestLoginPhoneFailures(t *testing.T) {
	t.Parallel()
	var authed atomic.Bool
	mode := "wrong code"
	c, ctx := newLogin(t, func(d *tgtest.Dispatcher) {
		signedOut(d, &authed)
		d.HandleFunc(tg.AuthSendCodeRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
			if mode == "flood" {
				return server.SendErr(req, tgerr.New(420, "FLOOD_WAIT_30"))
			}
			return server.SendResult(req, &tg.AuthSentCode{Type: &tg.AuthSentCodeTypeSMS{Length: 6}, PhoneCodeHash: "hash"})
		})
		d.HandleFunc(tg.AuthSignInRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
			switch mode {
			case "password":
				return server.SendErr(req, tgerr.New(401, "SESSION_PASSWORD_NEEDED"))
			case "no account":
				return server.SendResult(req, &tg.AuthAuthorizationSignUpRequired{})
			}
			return server.SendErr(req, tgerr.New(400, "PHONE_CODE_INVALID"))
		})
	})
	codes := 0
	login := PhoneLogin{
		Phone: func(context.Context) (string, error) { return "+15550100", nil },
		Code:  func(context.Context, CodeInfo) (string, error) { codes++; return "000000", nil },
	}

	// A wrong code can be retyped a few times, not forever.
	if err := c.LoginPhone(ctx, login); !errors.Is(err, ErrCodeInvalid) || codes != loginAttempts {
		t.Errorf("wrong code: err=%v after %d codes", err, codes)
	}
	mode = "password"
	if err := c.LoginPhone(ctx, login); !errors.Is(err, ErrPasswordNeeded) {
		t.Errorf("two-step verification without a callback: %v", err)
	}
	// A number with no account is not registered by this tool.
	mode = "no account"
	if err := c.LoginPhone(ctx, login); !errors.Is(err, ErrNoAccount) {
		t.Errorf("no account: %v", err)
	}
	// A flood wait on the code request is reported, never waited out and
	// retried: a retry would send another code.
	mode = "flood"
	codes = 0
	err := c.LoginPhone(ctx, login)
	var flood *FloodWaitError
	if !errors.As(err, &flood) || flood.Wait != 30*time.Second || codes != 0 {
		t.Errorf("flood on send code: %v (codes asked: %d)", err, codes)
	}
	if c.IsAuthed() {
		t.Error("signed in after failed logins")
	}
	if err := c.LoginPhone(ctx, PhoneLogin{}); err == nil {
		t.Error("a login without callbacks was accepted")
	}
}
