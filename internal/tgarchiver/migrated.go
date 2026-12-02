package tgarchiver

import (
	"bufio"
	"encoding/json"
	"os"
	"sync"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// migrations is .tgcli/migrated.json: the basic groups that were upgraded to
// a supergroup, by the supergroup. Telegram gives the supergroup an id of its
// own, so it gets a folder of its own, but it is the same chat: the Screener
// decides it as it decided the group (see screen.go).
type migrations struct {
	path, tmp string
	logf      func(string, ...any)

	mu   sync.Mutex
	from map[tgexport.PeerID]tgexport.PeerID // supergroup → the basic group it was
}

func loadMigrations(path, tmp string, logf func(string, ...any)) *migrations {
	m := &migrations{path: path, tmp: tmp, logf: logf, from: map[tgexport.PeerID]tgexport.PeerID{}}
	data, err := os.ReadFile(path)
	if err == nil && json.Unmarshal(data, &m.from) != nil {
		// Only the Screener's view of an upgraded group is lost: it is
		// decided as a new chat would be.
		logf("warning: %s was unreadable; it is started again", path)
		m.from = map[tgexport.PeerID]tgexport.PeerID{}
	}
	return m
}

// note records that the supergroup to was the basic group from. What is
// known already stays.
func (m *migrations) note(to, from tgexport.PeerID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.from[to]; ok {
		return
	}
	m.from[to] = from
	data, err := json.Marshal(m.from)
	if err == nil {
		err = fsutil.WriteAtomic(m.path, m.tmp, 0o600, func(w *bufio.Writer) error {
			_, err := w.Write(data)
			return err
		})
	}
	if err != nil {
		m.logf("warning: that %s was %s is not saved: %v", to, from, err)
	}
}

// of is the basic group the supergroup to was, if it was one.
func (m *migrations) of(to tgexport.PeerID) (tgexport.PeerID, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	from, ok := m.from[to]
	return from, ok
}

// noteMigration records an upgrade a service message tells of: the basic
// group's last message names the supergroup it became, and the supergroup's
// first names the group it was.
func (a *Archiver) noteMigration(m *tg.Message) {
	act := m.Action
	switch {
	case act == nil:
	case act.Kind == "chat_migrate_to" && act.ChannelID > 0 && m.Peer.Type == tg.PeerChat:
		a.migrated.note(tgexport.ChannelPeer(act.ChannelID), StorePeer(m.Peer))
	case act.Kind == "channel_migrate_from" && act.ChatID > 0 && m.Peer.Type == tg.PeerChannel:
		a.migrated.note(StorePeer(m.Peer), tgexport.GroupPeer(act.ChatID))
	}
}
