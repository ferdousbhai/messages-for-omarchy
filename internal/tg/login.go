package tg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

var (
	// ErrPasswordNeeded: the account has two-step verification and no
	// password callback was given.
	ErrPasswordNeeded = errors.New("two-step verification password needed")
	// ErrPasswordInvalid: the two-step verification password was wrong on
	// every attempt.
	ErrPasswordInvalid = errors.New("wrong two-step verification password")
	// ErrCodeInvalid: the login code was wrong on every attempt.
	ErrCodeInvalid = errors.New("wrong login code")
	// ErrNoAccount: the phone number has no Telegram account. This tool
	// links a device to an existing account; it does not register one.
	ErrNoAccount = errors.New("no Telegram account with this phone number")
)

// loginAttempts is how often a wrong code or password may be retyped before
// the login fails. Telegram locks an account out after too many.
const loginAttempts = 3

// PasswordFunc asks for the two-step verification password. wrong is true
// when the previous answer was not accepted.
type PasswordFunc func(ctx context.Context, wrong bool) (string, error)

// QRCode is a login token to show as a QR code. The phone scans it under
// Settings → Devices → Link Desktop Device.
type QRCode struct {
	// URL is "tg://login?token=…", the content of the QR code.
	URL string
	// Expires is when Telegram stops accepting it; Show is then called
	// again with a new one.
	Expires time.Time
}

// QRLogin are the callbacks of a QR login.
type QRLogin struct {
	// Show displays a code. It is called again each time the code is
	// replaced and should return at once.
	Show func(ctx context.Context, code QRCode) error
	// Password is asked after the phone accepted, if the account has
	// two-step verification (optional; without it such an account fails
	// with ErrPasswordNeeded).
	Password PasswordFunc
}

// LoginQR links this device by QR code and saves the session. It returns
// when the phone accepted (and the password was given, if one is set), when
// ctx is done, or on an error. An already signed-in session returns nil
// without showing a code.
func (c *Client) LoginQR(ctx context.Context, l QRLogin) error {
	if l.Show == nil {
		return errors.New("QRLogin.Show is required")
	}
	// The phone's acceptance arrives as an update, so this connection asks
	// for updates; everything but the login token is ignored.
	dispatch := tg.NewUpdateDispatcher()
	accepted := qrlogin.OnLoginToken(dispatch)
	return c.session(ctx, c.clientOptions(dispatch), func(ctx context.Context, tgc *telegram.Client) error {
		if done, err := c.alreadyAuthed(ctx, tgc); done || err != nil {
			return err
		}
		// No password is given to gotd: it would ask once and give up on
		// a typo. The continuation below asks again.
		qr := qrlogin.NewQR(tgc.API(), c.opts.APIID, c.opts.APIHash, qrlogin.Options{Migrate: tgc.MigrateTo})
		_, err := qr.Auth(ctx, accepted, func(ctx context.Context, token qrlogin.Token) error {
			return l.Show(ctx, QRCode{URL: token.URL(), Expires: token.Expires()})
		})
		if tgerr.Is(err, "SESSION_PASSWORD_NEEDED") {
			err = c.password(ctx, tgc.Auth(), l.Password)
		}
		if err != nil {
			return err
		}
		return c.finishLogin(ctx, tgc)
	})
}

// CodeInfo says where Telegram sent the login code.
type CodeInfo struct {
	// Via is "app" (a message from Telegram in another signed-in app),
	// "sms", "call", "email_code", "fragment_sms", …
	Via string
	// Length of the code, zero if Telegram did not say.
	Length int
	// Wrong is true when the previous code was not accepted.
	Wrong bool
}

// PhoneLogin are the callbacks of a login by phone number.
type PhoneLogin struct {
	// Phone returns the number in international form.
	Phone func(ctx context.Context) (string, error)
	// Code returns the login code Telegram sent.
	Code func(ctx context.Context, info CodeInfo) (string, error)
	// Password is asked if the account has two-step verification
	// (optional; without it such an account fails with ErrPasswordNeeded).
	Password PasswordFunc
}

// LoginPhone links this device with a login code and saves the session. An
// already signed-in session returns nil without asking anything.
func (c *Client) LoginPhone(ctx context.Context, l PhoneLogin) error {
	if l.Phone == nil || l.Code == nil {
		return errors.New("PhoneLogin.Phone and PhoneLogin.Code are required")
	}
	return c.session(ctx, c.clientOptions(nil), func(ctx context.Context, tgc *telegram.Client) error {
		if done, err := c.alreadyAuthed(ctx, tgc); done || err != nil {
			return err
		}
		phone, err := l.Phone(ctx)
		if err != nil {
			return err
		}
		a := tgc.Auth()
		sent, err := a.SendCode(ctx, phone, auth.SendCodeOptions{})
		if err != nil {
			return fmt.Errorf("send login code: %w", err)
		}
		switch s := sent.(type) {
		case *tg.AuthSentCode:
			if err := c.signIn(ctx, a, phone, s, l); err != nil {
				return err
			}
		case *tg.AuthSentCodeSuccess:
			// Telegram signed the session in without a code.
			if _, ok := s.Authorization.(*tg.AuthAuthorization); !ok {
				return ErrNoAccount
			}
		default:
			return fmt.Errorf("telegram answered the code request with %T, which this tool cannot complete", sent)
		}
		return c.finishLogin(ctx, tgc)
	})
}

func (c *Client) signIn(ctx context.Context, a *auth.Client, phone string, sent *tg.AuthSentCode, l PhoneLogin) error {
	info := CodeInfo{}
	if sent.Type != nil {
		info.Via = snake(sent.Type.TypeName(), "auth.sentCodeType")
		if n, ok := sent.Type.(interface{ GetLength() int }); ok {
			info.Length = n.GetLength()
		}
	}
	for attempt := 0; attempt < loginAttempts; attempt++ {
		code, err := l.Code(ctx, info)
		if err != nil {
			return err
		}
		_, err = a.SignIn(ctx, phone, code, sent.PhoneCodeHash)
		var signUp *auth.SignUpRequired
		switch {
		case err == nil:
			return nil
		case errors.Is(err, auth.ErrPasswordAuthNeeded):
			return c.password(ctx, a, l.Password)
		case errors.As(err, &signUp):
			return ErrNoAccount
		case tgerr.Is(err, "PHONE_CODE_INVALID", "PHONE_CODE_EMPTY"):
			info.Wrong = true
		default:
			return fmt.Errorf("sign in: %w", err)
		}
	}
	return ErrCodeInvalid
}

// password completes a login on an account with two-step verification.
func (c *Client) password(ctx context.Context, a *auth.Client, ask PasswordFunc) error {
	if ask == nil {
		return ErrPasswordNeeded
	}
	for attempt := 0; attempt < loginAttempts; attempt++ {
		pw, err := ask(ctx, attempt > 0)
		if err != nil {
			return err
		}
		_, err = a.Password(ctx, pw)
		if errors.Is(err, auth.ErrPasswordInvalid) {
			continue
		}
		if err != nil {
			return fmt.Errorf("check password: %w", err)
		}
		return nil
	}
	return ErrPasswordInvalid
}

// alreadyAuthed reports whether the saved session is signed in, recording
// the account if so.
func (c *Client) alreadyAuthed(ctx context.Context, tgc *telegram.Client) (bool, error) {
	status, err := tgc.Auth().Status(ctx)
	if err != nil {
		return false, fmt.Errorf("check authorization: %w", err)
	}
	if !status.Authorized {
		return false, nil
	}
	if status.User.Bot {
		return false, errors.New("this session belongs to a bot, not a user account")
	}
	c.setSelf(status.User)
	return true, nil
}

func (c *Client) finishLogin(ctx context.Context, tgc *telegram.Client) error {
	self, err := tgc.Self(ctx)
	if err != nil {
		return fmt.Errorf("signed in, but could not read the account: %w", err)
	}
	c.setSelf(self)
	return nil
}
