package iphone

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// query runs sql on the database at path, which it only reads, and hands over
// each row. It is the system's sqlite3 that reads it, so imsgcli
// carries no database engine for the one command that needs it.
func query[T any](ctx context.Context, path, sql string, row func(T)) error {
	bin, err := exec.LookPath("sqlite3")
	if err != nil {
		return errors.New("sqlite3 is not installed (sudo pacman -S sqlite)")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-batch", "-readonly", "-json", path)
	cmd.Env = []string{"HOME=/nonexistent", "LC_ALL=C.UTF-8"} // no ~/.sqliterc
	cmd.Stdin = strings.NewReader(".bail on\n.timeout 5000\n" + sql + ";\n")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	dec := json.NewDecoder(out)
	var bad error
	if tok, err := dec.Token(); err == nil && tok == json.Delim('[') { // nothing at all for no rows
		for dec.More() {
			var t T
			if bad = dec.Decode(&t); bad != nil {
				cancel()
				break
			}
			row(t)
		}
	}
	err = cmd.Wait()
	if bad != nil {
		return bad
	}
	if err != nil {
		if s := strings.TrimSpace(stderr.String()); s != "" {
			return fmt.Errorf("sqlite3: %s", s)
		}
		return fmt.Errorf("sqlite3: %w", err)
	}
	return nil
}

// columns is the columns the table has: iOS versions differ.
func columns(ctx context.Context, path, table string) (map[string]bool, error) {
	m := map[string]bool{}
	err := query(ctx, path, "SELECT name FROM pragma_table_info('"+table+"')", func(c struct{ Name string }) { m[c.Name] = true })
	return m, err
}
