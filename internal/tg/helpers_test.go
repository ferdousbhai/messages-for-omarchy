package tg

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/tg"
)

func testOptions(dir string) Options {
	return Options{
		APIID: 123456, APIHash: "0123456789abcdef0123456789abcdef", Dir: dir,
		DeviceModel: "tgcli", SystemVersion: "Linux", AppVersion: "tgcli 0.0.0-test",
	}
}

// sleeps records the waits a client asked for instead of waiting.
type sleeps struct {
	mu   sync.Mutex
	list []time.Duration
}

func (s *sleeps) sleep(ctx context.Context, d time.Duration) error {
	s.mu.Lock()
	s.list = append(s.list, d)
	s.mu.Unlock()
	return ctx.Err()
}

func (s *sleeps) all() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.list...)
}

// newTestClient is a signed-in client whose requests go to inv through the
// same middlewares a real connection uses. Nothing touches the network.
func newTestClient(t *testing.T, inv tg.Invoker) (*Client, *sleeps) {
	t.Helper()
	c, err := New(testOptions(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	s := &sleeps{}
	c.flood.sleep, c.limiter.sleep = s.sleep, s.sleep
	c.self, c.authed = Self{ID: testSelf, FirstName: "Owner"}, true
	mw := c.middlewares()
	for i := len(mw) - 1; i >= 0; i-- {
		inv = mw[i].Handle(inv)
	}
	api := tg.NewClient(inv)
	c.setLive(&live{
		api: api,
		download: func(loc tg.InputFileLocationClass) *downloader.Builder {
			return downloader.NewDownloader().Download(api, loc)
		},
	})
	return c, s
}

func telegramReady() telegram.ConnectionStateEvent {
	return telegram.ConnectionStateEvent{DC: 2, State: telegram.ConnectionStateReady}
}
