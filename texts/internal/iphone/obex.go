package iphone

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// The system's own Bluetooth programs do the talking: bluetoothd, and obexd
// for messages (the package bluez-obex). This file is what is asked of them,
// over D-Bus.

// Device is a phone Bluetooth knows.
type Device struct {
	Address, Name string
	Paired        bool
}

// link is an open message session with a phone; a made-up one in the tests.
type link interface {
	// List is the newest messages of the inbox.
	List(ctx context.Context, max uint16) ([]listed, error)
	// Get is a whole message, as a bMessage.
	Get(ctx context.Context, handle string) (string, error)
	MarkRead(ctx context.Context, handle string) error
	// Push sends a bMessage. errMaybe when it can't be said whether it did.
	Push(ctx context.Context, bmsg string) error
	// News is signalled when the phone announces a message, and closed when
	// the session is over.
	News() <-chan struct{}
	Close()
}

// listed is a message as the inbox lists it: Text may be cut short.
type listed struct {
	Handle, From, Name, Text, At string
	Read                         bool
}

var (
	errMaybe = errors.New("the phone has not said whether it took the message")
	// ErrForbidden: the phone keeps its messages from this computer.
	ErrForbidden = errors.New("the iPhone does not share its messages with this computer yet: on the phone, Settings → Bluetooth → ⓘ beside this computer → Show Notifications")
	errBusy      = errors.New("the iPhone refuses: another computer or program may have its messages open (it serves one at a time)")
	errNoObex    = errors.New("Bluetooth messages need the package bluez-obex (sudo pacman -S bluez-obex)")
)

const (
	obexName  = "org.bluez.obex"
	ifMAP     = "org.bluez.obex.MessageAccess1"
	ifMessage = "org.bluez.obex.Message1"
	ifXfer    = "org.bluez.obex.Transfer1"
	props     = "org.freedesktop.DBus.Properties"
	manager   = "org.freedesktop.DBus.ObjectManager"
	masUUID   = "00001132-0000-1000-8000-00805f9b34fb" // a phone that shares its messages
)

// Devices is the iPhones Bluetooth knows.
func Devices(ctx context.Context) ([]Device, error) {
	bus, err := dbus.ConnectSystemBus(dbus.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("the system bus: %w", err)
	}
	defer bus.Close()
	var all map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := bus.Object("org.bluez", "/").CallWithContext(ctx, manager+".GetManagedObjects", 0).Store(&all); err != nil {
		return nil, fmt.Errorf("Bluetooth does not answer: %w", err)
	}
	var list []Device
	for _, ifs := range all {
		p := ifs["org.bluez.Device1"]
		if p == nil {
			continue
		}
		d := Device{}
		var uuids []string
		var icon, modalias string
		get := func(k string, into any) {
			if v, ok := p[k]; ok {
				_ = v.Store(into)
			}
		}
		get("Address", &d.Address)
		get("Alias", &d.Name)
		get("Paired", &d.Paired)
		get("UUIDs", &uuids)
		get("Icon", &icon)
		get("Modalias", &modalias)
		messages := false
		for _, u := range uuids {
			messages = messages || strings.EqualFold(u, masUUID)
		}
		// 004C is Apple; its other things with Bluetooth share no messages.
		if strings.Contains(strings.ToLower(modalias), "v004c") && (messages || icon == "phone") {
			list = append(list, d)
		}
	}
	return list, nil
}

type obexLink struct {
	bus     *dbus.Conn
	path    dbus.ObjectPath
	news    chan struct{}
	signals chan *dbus.Signal

	mu    sync.Mutex
	ended map[dbus.ObjectPath]string // how transfers ended, until that was read
}

// dial opens a session with the phone at addr on the session bus. The
// session lives as long as this connection to the bus does.
func dial(ctx context.Context, addr string) (link, error) {
	bus, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("the session bus: %w", err)
	}
	return open(ctx, bus, addr)
}

func open(ctx context.Context, bus *dbus.Conn, addr string) (_ link, err error) {
	defer func() {
		if err != nil {
			bus.Close()
		}
	}()
	l := &obexLink{bus: bus, news: make(chan struct{}, 1), signals: make(chan *dbus.Signal, 256), ended: map[dbus.ObjectPath]string{}}
	// Listening before the session is there, so nothing is announced unheard.
	for _, member := range []string{"InterfacesAdded", "InterfacesRemoved"} {
		if err := bus.AddMatchSignalContext(ctx, dbus.WithMatchSender(obexName), dbus.WithMatchInterface(manager), dbus.WithMatchMember(member)); err != nil {
			return nil, err
		}
	}
	if err := bus.AddMatchSignalContext(ctx, dbus.WithMatchSender(obexName), dbus.WithMatchInterface(props), dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchArg(0, ifXfer)); err != nil {
		return nil, err
	}
	bus.Signal(l.signals)
	ask, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	err = bus.Object(obexName, "/org/bluez/obex").CallWithContext(ask, "org.bluez.obex.Client1.CreateSession", 0,
		addr, map[string]dbus.Variant{"Target": dbus.MakeVariant("map")}).Store(&l.path)
	if err != nil {
		return nil, refusal(err)
	}
	if err := l.session().CallWithContext(ask, ifMAP+".SetFolder", 0, "/telecom/msg").Err; err != nil {
		return nil, refusal(err)
	}
	go l.listen()
	return l, nil
}

// refusal says what an error of obexd's comes down to.
func refusal(err error) error {
	var e dbus.Error
	text := err.Error()
	if errors.As(err, &e) && (e.Name == "org.freedesktop.DBus.Error.ServiceUnknown" || e.Name == "org.freedesktop.DBus.Error.NameHasNoOwner") {
		return errNoObex
	}
	switch low := strings.ToLower(text); {
	case strings.Contains(low, "forbidden"), strings.Contains(low, "0x43"):
		return ErrForbidden
	case strings.Contains(low, "connection refused"), strings.Contains(low, "(111)"):
		return errBusy
	}
	return fmt.Errorf("the iPhone can't be reached over Bluetooth (is it near, and is Bluetooth on?): %w", err)
}

func (l *obexLink) session() dbus.BusObject { return l.bus.Object(obexName, l.path) }

func (l *obexLink) message(handle string) dbus.BusObject {
	return l.bus.Object(obexName, l.path+"/message"+dbus.ObjectPath(handle))
}

func (l *obexLink) News() <-chan struct{} { return l.news }
func (l *obexLink) Close()                { l.bus.Close() }

func (l *obexLink) listen() {
	defer close(l.news)
	for s := range l.signals { // closed with the bus
		if len(s.Body) < 2 {
			continue
		}
		path, _ := s.Body[0].(dbus.ObjectPath)
		switch s.Name {
		case props + ".PropertiesChanged":
			changed, _ := s.Body[1].(map[string]dbus.Variant)
			if how, _ := changed["Status"].Value().(string); how == "complete" || how == "error" {
				l.mu.Lock()
				l.ended[s.Path] = how
				l.mu.Unlock()
			}
		case manager + ".InterfacesRemoved":
			if path == l.path {
				return
			}
		case manager + ".InterfacesAdded":
			ifs, _ := s.Body[1].(map[string]map[string]dbus.Variant)
			// One that is only listed has its sender; one announced has not.
			if m, ok := ifs[ifMessage]; ok && strings.HasPrefix(string(path), string(l.path)+"/") {
				if _, ours := m["Subject"]; !ours {
					select {
					case l.news <- struct{}{}:
					default:
					}
				}
			}
		}
	}
}

func (l *obexLink) List(ctx context.Context, max uint16) ([]listed, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var got map[dbus.ObjectPath]map[string]dbus.Variant
	if err := l.session().CallWithContext(ctx, ifMAP+".ListMessages", 0, "inbox", map[string]dbus.Variant{
		"MaxCount": dbus.MakeVariant(max), "SubjectLength": dbus.MakeVariant(uint8(255)),
	}).Store(&got); err != nil {
		return nil, fmt.Errorf("reading the iPhone's inbox: %w", err)
	}
	list := make([]listed, 0, len(got))
	for path, p := range got {
		handle, ok := strings.CutPrefix(string(path[strings.LastIndexByte(string(path), '/')+1:]), "message")
		if !ok || handle == "" {
			continue
		}
		m := listed{Handle: handle}
		for k, into := range map[string]any{"SenderAddress": &m.From, "Sender": &m.Name, "Subject": &m.Text, "Timestamp": &m.At, "Read": &m.Read} {
			if v, ok := p[k]; ok {
				_ = v.Store(into)
			}
		}
		list = append(list, m)
	}
	return list, nil
}

func (l *obexLink) MarkRead(ctx context.Context, handle string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return l.message(handle).CallWithContext(ctx, props+".Set", 0, ifMessage, "Read", dbus.MakeVariant(true)).Err
}

// staging is a file for obexd to read or write, which another program of
// yours does: in the runtime folder, in memory and only yours.
func staging() (path string, done func(), err error) {
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		return "", nil, errors.New("XDG_RUNTIME_DIR is not set, and a message is put nowhere else")
	}
	dir, err := os.MkdirTemp(base, "imsgcli-")
	if err != nil {
		return "", nil, err
	}
	return filepath.Join(dir, "message"), func() { os.RemoveAll(dir) }, nil
}

func (l *obexLink) Get(ctx context.Context, handle string) (string, error) {
	path, done, err := staging()
	if err != nil {
		return "", err
	}
	defer done()
	if err := l.transfer(ctx, 20*time.Second, l.message(handle), ifMessage+".Get", path, false); err != nil {
		return "", err
	}
	b, err := os.ReadFile(path)
	return string(b), err
}

func (l *obexLink) Push(ctx context.Context, bmsg string) error {
	path, done, err := staging()
	if err != nil {
		return err
	}
	defer done()
	if err := os.WriteFile(path, []byte(bmsg), 0o600); err != nil {
		return err
	}
	return l.transfer(ctx, 45*time.Second, l.session(), ifMAP+".PushMessage", path, "outbox", map[string]dbus.Variant{"Charset": dbus.MakeVariant("utf8")})
}

// transfer starts one and waits for its end. errMaybe is for one that
// started and whose end was not heard of.
func (l *obexLink) transfer(ctx context.Context, wait time.Duration, on dbus.BusObject, method string, args ...any) error {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var path dbus.ObjectPath
	var first map[string]dbus.Variant
	if err := on.CallWithContext(ctx, method, 0, args...).Store(&path, &first); err != nil {
		var refused dbus.Error
		if errors.As(err, &refused) {
			return fmt.Errorf("the iPhone refused: %w", err)
		}
		return errMaybe
	}
	// Its object goes soon after its end, which is therefore listened to; it
	// is asked as well, for an end from before this knew its name.
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for {
		l.mu.Lock()
		how := l.ended[path]
		delete(l.ended, path)
		l.mu.Unlock()
		if how == "" {
			var status dbus.Variant
			if l.bus.Object(obexName, path).CallWithContext(ctx, props+".Get", 0, ifXfer, "Status").Store(&status) == nil {
				how, _ = status.Value().(string)
			}
		}
		switch how {
		case "complete":
			return nil
		case "error":
			return errors.New("the iPhone refused the transfer")
		}
		select {
		case <-ctx.Done():
			return errMaybe
		case <-t.C:
		}
	}
}
