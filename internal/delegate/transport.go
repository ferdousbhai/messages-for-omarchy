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

// Linux's sockaddr_un.sun_path holds 108 bytes including the NUL byte.
const maxDirectSocketPath = 104

func socketPath(storeDir string) string {
	return filepath.Join(storeDir, socketName)
}

// shortSocketAddr returns an address that fits inside sun_path. When the
// direct path is too long (e.g. a deep --store or TMPDIR), it opens storeDir
// and addresses the socket via /proc/self/fd/<fd>/.send.sock on Linux, so
// bind and connect still target the exact socket in storeDir without chdir.
func shortSocketAddr(storeDir, path string) (addr string, dir *os.File, err error) {
	if len(path) <= maxDirectSocketPath || runtime.GOOS != "linux" {
		return path, nil, nil
	}
	dir, err = os.Open(storeDir)
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("/proc/self/fd/%d/%s", dir.Fd(), socketName), dir, nil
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
	addr, dir, err := shortSocketAddr(storeDir, path)
	if err != nil {
		return nil, err
	}
	if dir != nil {
		defer dir.Close()
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", addr)
	runtime.KeepAlive(dir)
	return conn, err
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
	addr, dir, err := shortSocketAddr(storeDir, path)
	if err != nil {
		return nil, err
	}
	if dir != nil {
		defer dir.Close()
	}
	ln, err := net.Listen("unix", addr)
	runtime.KeepAlive(dir)
	if err != nil {
		return nil, err
	}
	if dir != nil {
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
