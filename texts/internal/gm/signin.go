package gm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/coder/websocket"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
)

const (
	signInURL = "https://accounts.google.com/AccountChooser?continue=https://messages.google.com/web/config"
	configURL = "https://messages.google.com/web/config"
)

// wanted is every cookie kept from the sign-in window, with its domain. The
// last one is optional.
var wanted = map[string]string{
	"SID": "google.com", "HSID": "google.com", "SSID": "google.com",
	"APISID": "google.com", "SAPISID": "google.com",
	"OSID": "messages.google.com", "__Secure-1PSIDTS": "google.com",
}

// signIn opens a separate Chrome with an empty temporary profile, waits for the
// user to sign in there, and takes the Google Messages cookies and the page's
// security token. The profile is removed afterwards. Errors never carry values.
func signIn(ctx context.Context) (cookies map[string]string, token *libgm.BotGuardToken, err error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	profile, err := os.MkdirTemp("", "gmsgcli-signin-")
	if err != nil {
		return nil, nil, err
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	// Google Messages needs cookies another program can use, so this temporary
	// profile does not bind them to Chrome.
	browser, err := chrome()
	if err != nil {
		os.RemoveAll(profile)
		return nil, nil, err
	}
	cmd := exec.Command(browser, "--user-data-dir="+profile,
		"--no-first-run", "--no-default-browser-check", "--disable-sync", "--disable-extensions",
		"--disable-features=DeviceBoundSessions,EnableBoundSessionCredentials",
		"--remote-debugging-address=127.0.0.1", fmt.Sprintf("--remote-debugging-port=%d", port),
		"--window-size=960,800", signInURL)
	cmd.Env = append(os.Environ(), "TMPDIR="+profile)
	if err := cmd.Start(); err != nil {
		os.RemoveAll(profile)
		return nil, nil, err
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	var page *cdp
	defer func() {
		if page != nil {
			c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			page.call(c, "Browser.close", nil, nil)
			cancel()
		}
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
			<-exited
		}
		var rmErr error
		for range 12 { // helpers write for a moment after Chrome exits
			if rmErr = os.RemoveAll(profile); rmErr == nil {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if rmErr != nil {
			err = errors.Join(err, fmt.Errorf("remove the sign-in profile yourself: %s", profile))
		}
	}()

	for page == nil {
		if page, err = attach(ctx, port); err != nil {
			select {
			case <-exited:
				return nil, nil, errors.New("Chrome closed before it was ready")
			case <-ctx.Done():
				return nil, nil, errors.New("Chrome did not start")
			case <-time.After(300 * time.Millisecond):
			}
		}
	}
	for {
		if cookies, err = page.cookies(ctx); err != nil {
			return nil, nil, errors.New("the sign-in window closed before sign-in finished")
		}
		if cookies != nil {
			break
		}
		select {
		case <-ctx.Done():
			return nil, nil, errors.New("sign-in did not finish in 8 minutes")
		case <-time.After(time.Second):
		}
	}
	var r struct {
		Result struct {
			Value struct {
				Token string `json:"botguard_token"`
			} `json:"value"`
		} `json:"result"`
	}
	if err := page.call(ctx, "Runtime.evaluate", map[string]any{
		"expression": libgm.BotGuardExtractJS, "awaitPromise": true, "returnByValue": true,
	}, &r); err != nil {
		return nil, nil, errors.New("Google's browser check did not finish")
	}
	token, err = libgm.ParseBotGuardToken(r.Result.Value.Token)
	if err == nil && token == nil {
		err = errors.New("Google's browser check gave no token")
	}
	return cookies, token, err
}

// chrome is the browser to sign in with. Google turns away a window that a
// program starts in most other ways, and Omarchy has one of these.
func chrome() (string, error) {
	for _, name := range []string{"google-chrome-stable", "chromium", "google-chrome", "brave"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", errors.New("signing in to Google needs Chromium or Google Chrome: install one (omarchy pkg add chromium)")
}

// cdp is one page of the sign-in window, over Chrome's DevTools protocol.
type cdp struct {
	c  *websocket.Conn
	id int
}

func attach(ctx context.Context, port int) (*cdp, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/json/list", port), nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var pages []struct {
		Type string `json:"type"`
		WS   string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&pages); err != nil {
		return nil, err
	}
	for _, p := range pages {
		if p.Type == "page" {
			c, _, err := websocket.Dial(ctx, p.WS, nil)
			if err != nil {
				return nil, err
			}
			c.SetReadLimit(16 << 20)
			return &cdp{c: c}, nil
		}
	}
	return nil, errors.New("no page yet")
}

func (p *cdp) call(ctx context.Context, method string, params, result any) error {
	p.id++
	b, err := json.Marshal(map[string]any{"id": p.id, "method": method, "params": params})
	if params == nil {
		b, err = json.Marshal(map[string]any{"id": p.id, "method": method})
	}
	if err != nil {
		return err
	}
	if err := p.c.Write(ctx, websocket.MessageText, b); err != nil {
		return err
	}
	for {
		_, b, err := p.c.Read(ctx)
		if err != nil {
			return err
		}
		var m struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(b, &m); err != nil {
			return err
		}
		if m.ID != p.id {
			continue
		}
		if m.Error != nil {
			return errors.New(m.Error.Message)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(m.Result, result)
	}
}

// cookies returns nil until the window has reached Google Messages signed in.
func (p *cdp) cookies(ctx context.Context) (map[string]string, error) {
	var tree struct {
		FrameTree struct {
			Frame struct {
				URL string `json:"url"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := p.call(ctx, "Page.getFrameTree", nil, &tree); err != nil {
		return nil, err
	}
	u, err := url.Parse(tree.FrameTree.Frame.URL)
	if err != nil || u.Scheme != "https" || u.Host != "messages.google.com" || u.Path != "/web/config" {
		return nil, nil
	}
	var r struct {
		Cookies []struct{ Name, Value, Domain string } `json:"cookies"`
	}
	if err := p.call(ctx, "Network.getCookies", map[string]any{"urls": []string{configURL}}, &r); err != nil {
		return nil, err
	}
	got := map[string]string{}
	for _, c := range r.Cookies {
		if d, ok := wanted[c.Name]; ok && strings.TrimPrefix(c.Domain, ".") == d && c.Value != "" {
			got[c.Name] = c.Value
		}
	}
	for _, name := range libgm.RequiredCookies {
		if got[name] == "" {
			return nil, nil
		}
	}
	return got, nil
}

// PairOptions is how Pair talks to the person pairing.
type PairOptions struct {
	Say   func(string)       // a line of what to do next
	Emoji func(emoji string) // the emoji to tap on the phone
	Phone int                // which of the account's phones: 0 the one used last, 1 the next…
	Again string             // a session folder whose phone to pair with again; "" for none
}

// Pair signs in to the Google account a phone uses for Google Messages, in
// a browser window of its own, pairs with the phone and leaves the pairing
// in dir.
func Pair(ctx context.Context, dir string, o PairOptions) error {
	auth := libgm.NewAuthData()
	if old, err := load(o.Again); o.Again != "" && err == nil {
		auth.DestPhoneID, auth.DestPairedAt = old.DestPhoneID, old.DestPairedAt
	}
	cli := newLib(auth)
	cli.GaiaHackyDeviceSwitcher = o.Phone
	defer cli.Disconnect()
	o.Say("Sign in to the Google account the phone uses, in the Chrome window that opens.")
	cookies, token, err := signIn(ctx)
	if err != nil {
		return err
	}
	o.Say("Signed in. Asking the phone to pair…")
	auth.SetCookies(cookies)
	if err := cli.FetchConfig(ctx); err != nil {
		return why(err)
	}
	bg, stop := context.WithCancel(ctx)
	defer stop()
	emoji, sess, err := cli.StartGaiaPairing(ctx, bg, token)
	switch {
	case errors.Is(err, libgm.ErrNoDevicesFound):
		return errors.New("Google knows no phone for this account: open Google Messages on the phone, sign in there (its profile picture) and turn on Device pairing")
	case errors.Is(err, libgm.ErrPairingInitTimeout):
		return errors.New("the phone did not answer: open Google Messages on it and try again (with several phones on the account, --phone 2 asks the next one)")
	case errors.Is(err, libgm.ErrPhoneNotFound):
		return errors.New("the phone this account was paired with is no longer on that Google account; pair another as an account of its own (--name)")
	case err != nil:
		return why(err)
	}
	o.Emoji(emoji)
	switch _, err := cli.FinishGaiaPairing(ctx, sess); {
	case errors.Is(err, libgm.ErrIncorrectEmoji):
		return errors.New("another emoji was tapped on the phone; run it again")
	case errors.Is(err, libgm.ErrPairingCancelled):
		return errors.New("the pairing was cancelled on the phone")
	case errors.Is(err, libgm.ErrPairingTimeout):
		return errors.New("no emoji was tapped in time; run it again")
	case err != nil:
		return why(err)
	}
	cli.Disconnect()
	time.Sleep(2 * time.Second) // the phone needs a moment to save the pairing
	return save(dir, auth)
}
