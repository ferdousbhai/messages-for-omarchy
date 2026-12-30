// Package delegate provides the local, same-user transport for sync delegation.
package delegate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

const socketName = ".send.sock"

// sockaddr_un.sun_path holds 108 bytes on Linux and 104 on a Mac, including
// the NUL byte.
const maxDirectSocketPath = 103

func socketPath(storeDir string) string {
	return filepath.Join(storeDir, socketName)
}

// shortSocketAddr returns an address that fits inside sun_path. When the
// direct path is too long (e.g. a deep --store or TMPDIR), it goes by a short
// way to storeDir, so bind and connect still reach the exact socket there
// without chdir: Linux's /proc/self/fd/<fd>, elsewhere a link in a private
// folder of /tmp. done, when not nil, ends that way once the address was used.
func shortSocketAddr(storeDir, path string) (addr string, done func(), err error) {
	if len(path) <= maxDirectSocketPath {
		return path, nil, nil
	}
	if runtime.GOOS == "linux" {
		dir, err := os.Open(storeDir)
		if err != nil {
			return "", nil, err
		}
		return fmt.Sprintf("/proc/self/fd/%d/%s", dir.Fd(), socketName), func() { dir.Close() }, nil
	}
	target, err := filepath.Abs(storeDir)
	if err != nil {
		return "", nil, err
	}
	tmp, err := os.MkdirTemp("/tmp", "messages-")
	if err != nil {
		return "", nil, err
	}
	done = func() { _ = os.RemoveAll(tmp) }
	link := filepath.Join(tmp, "s")
	if err := os.Symlink(target, link); err != nil {
		done()
		return "", nil, err
	}
	return filepath.Join(link, socketName), done, nil
}

type unlinkListener struct {
	net.Listener
	path string
}

func (l *unlinkListener) Close() error {
	err := l.Listener.Close()
	_ = os.Remove(l.path)
	return err
}

func Dial(ctx context.Context, storeDir string) (net.Conn, error) {
	path := socketPath(storeDir)
	addr, done, err := shortSocketAddr(storeDir, path)
	if err != nil {
		return nil, err
	}
	if done != nil {
		defer done()
	}
	var d net.Dialer
	return d.DialContext(ctx, "unix", addr)
}

func Listen(storeDir string) (net.Listener, error) {
	path := socketPath(storeDir)
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	addr, done, err := shortSocketAddr(storeDir, path)
	if err != nil {
		return nil, err
	}
	if done != nil {
		defer done()
	}
	ln, err := net.Listen("unix", addr)
	if err != nil {
		return nil, err
	}
	if done != nil {
		if ul, ok := ln.(*net.UnixListener); ok {
			ul.SetUnlinkOnClose(false)
		}
		ln = &unlinkListener{Listener: ln, path: path}
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}

// Call sends req on conn and reads the one answer into resp. When ctx ends
// (Ctrl+C) the connection is closed, which tells the sync to stop the work,
// and ctx's error is returned.
func Call(ctx context.Context, conn net.Conn, req, resp any) error {
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	err := json.NewEncoder(conn).Encode(req)
	if err == nil {
		err = json.NewDecoder(conn).Decode(resp)
	}
	// Cancelled, whether while asking or while waiting: the closed connection is ours.
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Serve listens on the store's socket and runs handle for each connection,
// which it closes afterwards. quit is closed when stop is called: it ends
// streams that never finish by themselves. stop lets requests in flight
// finish before it returns, so the caller can shut down after it.
func Serve(storeDir string, handle func(conn net.Conn, quit <-chan struct{})) (stop func(), err error) {
	ln, err := Listen(storeDir)
	if err != nil {
		return nil, err
	}
	var wg sync.WaitGroup
	accepting := make(chan struct{})
	quit := make(chan struct{})
	go func() {
		defer close(accepting)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer conn.Close()
				handle(conn, quit)
			}()
		}
	}()
	return func() {
		ln.Close()
		<-accepting
		close(quit)
		wg.Wait()
	}, nil
}

// Receive reads a connection's request into req. The context it returns
// ends when the client goes away (it waits silently for the answer, so
// anything else it does is leaving): the work it asked for stops then.
func Receive(ctx context.Context, conn net.Conn, req any) (context.Context, context.CancelFunc, error) {
	dec := json.NewDecoder(conn)
	// A client that connects and says nothing must not hold up shutdown.
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	if err := dec.Decode(req); err != nil {
		return nil, nil, err
	}
	_ = conn.SetReadDeadline(time.Time{})
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		_, _ = io.Copy(io.Discard, io.MultiReader(dec.Buffered(), conn))
		cancel()
	}()
	return ctx, cancel, nil
}
