package delegate

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRoundTripLongPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("a", 70), strings.Repeat("b", 70))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := Listen(dir)
	if err != nil {
		t.Fatalf("Listen on %d-byte path: %v", len(socketPath(dir)), err)
	}
	done := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			defer conn.Close()
			_, err = conn.Write([]byte("ok"))
		}
		done <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	conn, err := Dial(ctx, dir)
	cancel()
	if err != nil {
		_ = ln.Close()
		t.Fatalf("Dial on long path: %v", err)
	}
	got, err := io.ReadAll(conn)
	_ = conn.Close()
	_ = ln.Close()
	if err != nil || string(got) != "ok" {
		t.Fatalf("reply = %q, err = %v", got, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(socketPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("socket left behind after Close: %v", err)
	}
}

func TestRoundTripAndRestart(t *testing.T) {
	dir, err := os.MkdirTemp("", "wacli-ipc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	for range 2 {
		ln, err := Listen(dir)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			conn, err := ln.Accept()
			if err == nil {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				_, err = conn.Write([]byte("reply"))
			}
			done <- err
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		conn, err := Dial(ctx, dir)
		cancel()
		if err != nil {
			_ = ln.Close()
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		got, err := io.ReadAll(conn)
		_ = conn.Close()
		_ = ln.Close()
		if err != nil || string(got) != "reply" {
			t.Fatalf("reply = %q, err = %v", got, err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestDialCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	conn, err := Dial(ctx, t.TempDir())
	if conn != nil {
		_ = conn.Close()
	}
	if err == nil {
		t.Fatal("dial unexpectedly succeeded")
	}
}

// A call cancelled before it was written says so, not that the connection it
// closed was closed.
func TestCallCancelledBeforeAsking(t *testing.T) {
	ours, theirs := net.Pipe()
	defer theirs.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var resp any
	if err := Call(ctx, ours, map[string]string{"op": "send"}, &resp); !errors.Is(err, context.Canceled) {
		t.Fatalf("Call = %v, want context.Canceled", err)
	}
}

func TestRefuseRegularFile(t *testing.T) {
	dir := t.TempDir()
	path := socketPath(dir)
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ln, err := Listen(dir); err == nil || !strings.Contains(err.Error(), "not a socket") {
		if ln != nil {
			_ = ln.Close()
		}
		t.Fatalf("error = %v, want not a socket", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "keep" {
		t.Fatalf("existing file = %q, err = %v", got, err)
	}
}
