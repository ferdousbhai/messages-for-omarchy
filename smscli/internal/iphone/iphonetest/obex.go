package iphonetest

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// Phone is an iPhone on Bluetooth, behind stand-ins for obexd and bluetoothd
// on a bus of the test's own.
type Phone struct {
	Address string

	mu       sync.Mutex
	bus      *dbus.Conn
	inbox    []*heard
	sent     []string
	sessions int
	refuse   error
	push     string // how a push ends: "" complete, "error", "silent"
	next     int
}

type heard struct {
	handle, from, name, text, at string
	read                         bool
}

const (
	service = "org.bluez.obex"
	message = "org.bluez.obex.Message1"
)

// NewPhone starts the bus and puts it in the environment as both the
// session's and the system's.
func NewPhone(t testing.TB) *Phone {
	t.Helper()
	bin, err := exec.LookPath("dbus-daemon")
	if err != nil {
		if os.Getenv("CI") != "" && runtime.GOOS == "linux" {
			t.Fatal("dbus-daemon is not installed")
		}
		t.Skip("dbus-daemon is not installed")
	}
	dir, err := os.MkdirTemp("", "bus") // a socket's path has to be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	conf := filepath.Join(dir, "conf")
	if err := os.WriteFile(conf, []byte(`<busconfig><type>session</type><listen>unix:path=`+dir+`/s</listen><auth>EXTERNAL</auth>
<policy context="default"><allow send_destination="*" eavesdrop="true"/><allow eavesdrop="true"/><allow own="*"/></policy></busconfig>`), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "--config-file="+conf, "--nofork", "--print-address")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	addr = strings.TrimSpace(addr)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", addr)
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", addr)
	run := filepath.Join(dir, "run")
	if err := os.Mkdir(run, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", run)

	p := &Phone{Address: "AA:BB:CC:00:11:22"}
	if p.bus, err = dbus.Connect(addr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.bus.Close() })
	// All of it before the names are there to be called by: what is exported
	// later races with the calls being served (godbus). Which object is meant
	// is in the call's path.
	p.export(client{p}, "/org/bluez/obex", "org.bluez.obex.Client1")
	p.export(bluez{p}, "/", "org.freedesktop.DBus.ObjectManager")
	for iface, v := range map[string]any{"org.bluez.obex.MessageAccess1": session{p}, message: object{p}, "org.freedesktop.DBus.Properties": object{p}} {
		if err := p.bus.ExportSubtree(v, "/org/bluez/obex/client", iface); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{service, "org.bluez"} {
		if _, err := p.bus.RequestName(name, dbus.NameFlagDoNotQueue); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func (p *Phone) export(v any, path dbus.ObjectPath, iface string) {
	if err := p.bus.Export(v, path, iface); err != nil {
		panic(err)
	}
}

// Has puts a message in the inbox that the phone does not announce; Gets
// announces it. A text that is "" is a photo's.
func (p *Phone) Has(from, name, text string, at time.Time) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.next++
	m := &heard{handle: fmt.Sprintf("%04X", p.next), from: from, name: name, text: text, at: at.Format("20060102T150405")}
	p.inbox = append(p.inbox, m)
	return m.handle
}

func (p *Phone) Gets(from, name, text string, at time.Time) string {
	h := p.Has(from, name, text, at)
	p.mu.Lock()
	path := messagePath(p.sessions, h)
	p.mu.Unlock()
	_ = p.bus.Emit("/", "org.freedesktop.DBus.ObjectManager.InterfacesAdded", path, map[string]map[string]dbus.Variant{
		message: {"Status": dbus.MakeVariant("notification")},
	})
	return h
}

// Refuse has the phone turn sessions away with this error of obexd's ("" no longer).
func (p *Phone) Refuse(why string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refuse = nil
	if why != "" {
		p.refuse = errors.New(why)
	}
}

// Pushes says how what is sent ends: "" well, "error" or "silent".
func (p *Phone) Pushes(how string) { p.mu.Lock(); p.push = how; p.mu.Unlock() }

// Drop ends the session, as when the phone goes out of reach.
func (p *Phone) Drop() {
	p.mu.Lock()
	path := sessionPath(p.sessions)
	p.mu.Unlock()
	_ = p.bus.Emit("/", "org.freedesktop.DBus.ObjectManager.InterfacesRemoved", path, []string{"org.bluez.obex.Session1"})
}

// Sent is the bMessages the phone was given, Sessions how many there were.
func (p *Phone) Sent() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.sent...)
}
func (p *Phone) Sessions() int { p.mu.Lock(); defer p.mu.Unlock(); return p.sessions }

// Read is whether the message with this handle is read; SetRead reads it on
// the phone.
func (p *Phone) Read(handle string) bool {
	m := p.find(handle)
	p.mu.Lock()
	defer p.mu.Unlock()
	return m.read
}
func (p *Phone) SetRead(handle string) {
	m := p.find(handle)
	p.mu.Lock()
	m.read = true
	p.mu.Unlock()
}

func (p *Phone) find(handle string) *heard {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, m := range p.inbox {
		if m.handle == handle {
			return m
		}
	}
	return nil
}

func sessionPath(n int) dbus.ObjectPath {
	return dbus.ObjectPath(fmt.Sprintf("/org/bluez/obex/client/session%d", n))
}

func messagePath(n int, handle string) dbus.ObjectPath {
	return sessionPath(n) + dbus.ObjectPath("/message"+handle)
}

func fail(why string) *dbus.Error {
	return dbus.NewError("org.bluez.obex.Error.Failed", []any{why})
}

type bluez struct{ p *Phone }

func (b bluez) GetManagedObjects() (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, *dbus.Error) {
	device := func(addr, name, icon, modalias string, uuids ...string) map[string]map[string]dbus.Variant {
		return map[string]map[string]dbus.Variant{"org.bluez.Device1": {
			"Address": dbus.MakeVariant(addr), "Alias": dbus.MakeVariant(name), "Paired": dbus.MakeVariant(true),
			"Icon": dbus.MakeVariant(icon), "Modalias": dbus.MakeVariant(modalias), "UUIDs": dbus.MakeVariant(uuids),
		}}
	}
	return map[dbus.ObjectPath]map[string]map[string]dbus.Variant{
		"/org/bluez/hci0/dev_1": device(b.p.Address, "Alex's iPhone", "phone", "bluetooth:v004Cp7A07d1A05", "00001132-0000-1000-8000-00805f9b34fb"),
		"/org/bluez/hci0/dev_2": device("AA:BB:CC:00:11:33", "Alex's AirPods", "audio-headphones", "bluetooth:v004Cp2014dB072"),
		"/org/bluez/hci0/dev_3": device("AA:BB:CC:00:11:44", "Alex's Galaxy", "phone", "bluetooth:v0075p0100d0201", "00001132-0000-1000-8000-00805f9b34fb"),
	}, nil
}

type client struct{ p *Phone }

func (c client) CreateSession(addr string, args map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	p := c.p
	p.mu.Lock()
	defer p.mu.Unlock()
	if target, _ := args["Target"].Value().(string); addr != p.Address || target != "map" {
		return "", fail("no such phone")
	}
	if p.refuse != nil {
		return "", fail(p.refuse.Error())
	}
	p.sessions++
	return sessionPath(p.sessions), nil
}

type session struct{ p *Phone }

func (s session) SetFolder(name string) *dbus.Error {
	if name != "/telecom/msg" {
		return fail("Not Found")
	}
	return nil
}

func (s session) ListMessages(folder string, filter map[string]dbus.Variant) (map[dbus.ObjectPath]map[string]dbus.Variant, *dbus.Error) {
	limit, ok := filter["MaxCount"].Value().(uint16)
	length, ok2 := filter["SubjectLength"].Value().(uint8)
	if folder != "inbox" || !ok || !ok2 {
		return nil, dbus.NewError("org.bluez.obex.Error.InvalidArguments", []any{"wrong"})
	}
	p := s.p
	p.mu.Lock()
	defer p.mu.Unlock()
	got := map[dbus.ObjectPath]map[string]dbus.Variant{}
	for _, m := range p.inbox[max(0, len(p.inbox)-int(limit)):] {
		text := m.text
		if len(text) > min(int(length), 128) { // where the iPhone cuts, whatever it is asked
			text = strings.ToValidUTF8(text[:128], "")
		}
		got[messagePath(p.sessions, m.handle)] = map[string]dbus.Variant{
			"SenderAddress": dbus.MakeVariant(m.from), "Sender": dbus.MakeVariant(m.name), "Subject": dbus.MakeVariant(text),
			"Timestamp": dbus.MakeVariant(m.at), "Read": dbus.MakeVariant(m.read), "Type": dbus.MakeVariant("sms-gsm"),
		}
	}
	return got, nil
}

func (s session) PushMessage(file, folder string, args map[string]dbus.Variant) (dbus.ObjectPath, map[string]dbus.Variant, *dbus.Error) {
	b, err := os.ReadFile(file)
	if charset, _ := args["Charset"].Value().(string); err != nil || folder != "outbox" || charset != "utf8" {
		return "", nil, fail("Not Acceptable")
	}
	s.p.mu.Lock()
	how := s.p.push
	if how != "error" {
		s.p.sent = append(s.p.sent, string(b))
	}
	s.p.mu.Unlock()
	return s.p.transfer(how), map[string]dbus.Variant{}, nil
}

// transfer is one that ends as how says, and is gone the moment it has.
func (p *Phone) transfer(how string) dbus.ObjectPath {
	p.mu.Lock()
	p.next++
	path := dbus.ObjectPath(fmt.Sprintf("/org/bluez/obex/client/session%d/transfer%d", p.sessions, p.next))
	p.mu.Unlock()
	if how == "silent" {
		return path
	}
	if how == "" {
		how = "complete"
	}
	time.AfterFunc(20*time.Millisecond, func() {
		_ = p.bus.Emit(path, "org.freedesktop.DBus.Properties.PropertiesChanged", "org.bluez.obex.Transfer1",
			map[string]dbus.Variant{"Status": dbus.MakeVariant(how)}, []string{})
	})
	return path
}

type object struct{ p *Phone }

func (o object) at(call dbus.Message) *heard {
	path, _ := call.Headers[dbus.FieldPath].Value().(dbus.ObjectPath)
	_, handle, _ := strings.Cut(string(path), "/message")
	return o.p.find(handle)
}

func (o object) Get(call dbus.Message, target string, _ bool) (dbus.ObjectPath, map[string]dbus.Variant, *dbus.Error) {
	m := o.at(call)
	if m == nil {
		return "", nil, fail("no such message")
	}
	text := strings.ReplaceAll(m.text, "\n", "\r\n")
	b := strings.Join([]string{
		"BEGIN:BMSG", "VERSION:1.0", "STATUS:UNREAD", "TYPE:SMS_GSM", "FOLDER:telecom/msg/INBOX",
		"BEGIN:VCARD", "VERSION:2.1", "N:" + m.name, "TEL:7:" + m.from, "END:VCARD",
		"BEGIN:BENV", "BEGIN:BBODY", "CHARSET:UTF-8", fmt.Sprintf("LENGTH:%d", len(text)+22), "BEGIN:MSG", text, "END:MSG", "END:BBODY", "END:BENV", "END:BMSG", "",
	}, "\r\n")
	if err := os.WriteFile(target, []byte(b), 0o600); err != nil {
		return "", nil, fail(err.Error())
	}
	return o.p.transfer(""), map[string]dbus.Variant{}, nil
}

func (o object) Set(call dbus.Message, iface, name string, v dbus.Variant) *dbus.Error {
	m := o.at(call)
	read, ok := v.Value().(bool)
	if m == nil || iface != message || name != "Read" || !ok {
		return fail("no such property")
	}
	o.p.mu.Lock()
	m.read = read
	o.p.mu.Unlock()
	return nil
}
