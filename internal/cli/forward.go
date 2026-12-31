package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

// Response is a running sync's answer to a request: its result, or its
// failure. An error crosses as its text, so what a command needs of it
// beyond the words crosses beside it: what kind of failure it is, which
// decides the command's exit status, and what it means for a draft.
type Response struct {
	Result any    `json:"result"`
	Error  string `json:"error,omitempty"`
	// Draft is what a send's failure means for the draft that was sent
	// (draft.Mark): "sent" or "gone", where it must not be put back.
	Draft string `json:"draft,omitempty"`
	// Code, Kind, Hint and Exit are the failure's out.Error, where it has
	// one: a chat that isn't there fails alike with a sync running and
	// without. An older sync leaves them out.
	Code string `json:"code,omitempty"`
	Kind string `json:"kind,omitempty"`
	Hint string `json:"hint,omitempty"`
	Exit int    `json:"exit,omitempty"`
}

// Respond is the answer to a request that ended with res and err.
func Respond(res any, err error) Response {
	if err == nil {
		return Response{Result: res}
	}
	r := Response{Result: res, Error: err.Error(), Draft: draft.Mark(err)}
	if e := out.Describe(err); e.Code != "error" {
		r.Code, r.Kind, r.Hint, r.Exit = e.Code, e.Kind, e.Hint, e.Exit
	}
	return r
}

// Err is the failure r holds as the command that asked returns it, or nil.
func (r Response) Err() error {
	if r.Error == "" {
		return nil
	}
	err := errors.New(r.Error)
	if r.Code != "" {
		err = &out.Error{Code: r.Code, Kind: r.Kind, Hint: r.Hint, Exit: r.Exit, Err: err}
	}
	return draft.Marked(r.Draft, err)
}

// commands names the command that makes a request, where it is not the
// request's own word.
var commands = map[string]string{"read": "mark-read", "block": "screener block", "undraft": "draft"}

// Forward hands req, whose op is the word given, to the tool's running
// sync, which holds the store, and returns its answer. A sync that does
// not know the op is an older tool that is still the one running: the
// package was updated and the service not restarted.
func Forward(ctx context.Context, storeDir, tool, op string, req any) (any, error) {
	conn, err := delegate.Dial(ctx, storeDir)
	if err != nil {
		// Ctrl+C while connecting is not a sync that turned the request away.
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("another %s is running and is not accepting requests (only `%s sync --follow` does): %v", tool, tool, err)
	}
	defer func() { _ = conn.Close() }()
	// Ctrl+C closes the connection, which tells the sync to stop the work.
	var resp Response
	if err := delegate.Call(ctx, conn, req, &resp); err != nil {
		return nil, err
	}
	if strings.HasPrefix(resp.Error, "unknown op") {
		what := commands[op]
		if what == "" {
			what = op
		}
		return nil, fmt.Errorf("the running sync is an older %s without %s; update the %s it runs, then systemctl --user restart %s-sync", tool, what, tool, tool)
	}
	return resp.Result, resp.Err()
}

// ErrDirMismatch is returned by a running sync when a read RPC names an
// archive directory different from the one the sync serves, so the caller
// falls back to reading its own directory on disk.
var ErrDirMismatch = &out.Error{Code: "dir_mismatch", Kind: "other", Exit: out.ExitError, Err: errors.New("sync serves a different folder")}

// TryRead attempts a read-only RPC over the running sync's socket and decodes
// its result into dst. When no sync is listening, or it serves a different
// archive directory, handled is false and err is nil: the caller reads the
// disk. A sync that is there and gives no answer is an error: what is on disk
// may be behind it.
func TryRead(ctx context.Context, storeDir string, req any, dst any) (handled bool, err error) {
	dctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	conn, err := delegate.Dial(dctx, storeDir)
	cancel()
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return false, nil
	}
	if err != nil {
		return true, noAnswer(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	var resp struct {
		Result json.RawMessage `json:"result,omitempty"`
		Error  string          `json:"error,omitempty"`
		Draft  string          `json:"draft,omitempty"`
		Code   string          `json:"code,omitempty"`
		Kind   string          `json:"kind,omitempty"`
		Hint   string          `json:"hint,omitempty"`
		Exit   int             `json:"exit,omitempty"`
	}
	if err := delegate.Call(ctx, conn, req, &resp); err != nil {
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		return true, noAnswer(err)
	}
	if resp.Error != "" {
		if resp.Code == "dir_mismatch" {
			return false, nil
		}
		if strings.HasPrefix(resp.Error, "unknown op") {
			return true, noAnswer(errors.New("it is an older version"))
		}
		r := Response{Error: resp.Error, Draft: resp.Draft, Code: resp.Code, Kind: resp.Kind, Hint: resp.Hint, Exit: resp.Exit}
		return true, r.Err()
	}
	if err := json.Unmarshal(resp.Result, dst); err != nil {
		return true, noAnswer(err)
	}
	return true, nil
}

func noAnswer(err error) error {
	return fmt.Errorf("the running sync did not answer (%w); restart its service", err)
}
