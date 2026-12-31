package wa

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sync"

	"github.com/ferdousbhai/messages-for-omarchy/internal/sqliteutil"
	_ "github.com/mattn/go-sqlite3"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types/events"
)

func (c *Client) init() (err error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	ctx := context.Background()
	dbLog := newWhatsmeowLogger("Database", os.Stderr)
	if err := sqliteutil.ChmodFiles(c.opts.StorePath, 0o600); err != nil {
		return err
	}
	// secure_delete: a message handled is wiped from the event buffer, not left
	// in the file's free space. immediate: decrypting waits for its turn to
	// write instead of failing halfway.
	container, err := sqlstore.New(ctx, "sqlite3", sqliteutil.FileURI(c.opts.StorePath, "_foreign_keys=on&_secure_delete=on&_txlock=immediate"), dbLog)
	if err != nil {
		return fmt.Errorf("open whatsmeow store: %w", err)
	}
	defer func() {
		if err != nil {
			_ = container.Close()
		}
	}()
	if err := sqliteutil.ChmodFiles(c.opts.StorePath, 0o600); err != nil {
		return err
	}

	deviceStore, err := container.GetFirstDevice(ctx)
	if err != nil {
		if err == sql.ErrNoRows {
			deviceStore = container.NewDevice()
		} else {
			return fmt.Errorf("get device store: %w", err)
		}
	}

	logger := newWhatsmeowLogger("Client", os.Stderr)
	c.client = whatsmeow.NewClient(deviceStore, logger)
	c.client.SetMediaHTTPClient(newDirectMediaHTTPClient())
	// Contact names from a full app-state sync arrive as events too, which is
	// what tells the archiver to rename chats still shown as numbers.
	c.client.EmitAppStateEventsOnFullSync = true
	// Persist recently-sent messages so whatsmeow can answer retry-receipts
	// across process restarts. Without this, recipients whose Signal session
	// has not been freshly bootstrapped (typically other linked devices) see
	// "Waiting for this message" indefinitely because whatsmeow can't find the
	// original plaintext to re-encrypt when the retry arrives.
	c.client.UseRetryMessageStore = true
	cli := c.client
	// A message is acknowledged once every handler has said it is saved.
	// Otherwise WhatsApp delivers it again, and it is read from the buffer.
	cli.SynchronousAck = true
	cli.EnableDecryptedEventBuffer = true
	storeFailed := func(err error) { cli.DangerousInternals().DispatchEvent(StoreFailed{Err: err}) }
	guardAppStateKeys(deviceStore)
	guardEventBuffer(deviceStore, storeFailed)
	var presenceMu sync.Mutex
	var presenceSent bool
	cli.AddEventHandler(func(evt any) {
		switch evt.(type) {
		case *events.PairSuccess:
			// Pairing's Device.Save replaced the stores.
			guardAppStateKeys(cli.Store)
			guardEventBuffer(cli.Store, storeFailed)
		case *events.Connected, *events.PushNameSetting:
			// Once, when logged in and the push name is known (after a new
			// link, it arrives later). Serialized so Connected and
			// PushNameSetting arriving together cannot interleave presence.
			go func() {
				presenceMu.Lock()
				defer presenceMu.Unlock()
				if presenceSent {
					return
				}
				presenceSent = sendInitialAvailablePresence(context.Background(), cli)
			}()
		}
	})
	// Let whatsmeow own bounded primary-device retries and cancellation for
	// eligible decryption failures.
	c.client.AutomaticMessageRerequestFromPhone = true
	c.container = container
	return nil
}
