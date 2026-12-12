package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

// Response is a running sync's answer to a request: its result, or its
// failure. An error crosses as its text, so what a command needs of it
// beyond the words crosses beside it: what kind of failure it is, which
// decides the command's exit status, and what it means for a draft.
type Response struct {
	Result any    `json:"result,omitempty"`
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
