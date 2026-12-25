package draft

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

const maxDraftFileBytes = 1 << 20 // 1 MiB

// FileDraft is a message loaded from a Markdown file with YAML frontmatter.
type FileDraft struct {
	Path    string `json:"path"`
	To      string `json:"to"`
	Account string `json:"account,omitempty"`
	File    string `json:"file,omitempty"`
	ReplyTo string `json:"reply_to,omitempty"`
	Text    string `json:"text"`
}

// Resolved is a validated target returned by --dry-run without sending.
type Resolved struct {
	Account string `json:"account"`
	Chat    string `json:"chat"`
	Name    string `json:"name,omitempty"`
}

// DryRunResult is what `<tool> send draft <path.md> --dry-run --json` returns.
type DryRunResult struct {
	DryRun  bool   `json:"dry_run"`
	Path    string `json:"path"`
	Account string `json:"account"`
	To      string `json:"to"`
	Chat    string `json:"chat"`
	Name    string `json:"name,omitempty"`
	Text    string `json:"text"`
	File    string `json:"file,omitempty"`
	ReplyTo string `json:"reply_to,omitempty"`
}

// SendFileCommand builds `<tool> send draft <path.md> [--dry-run] [--keep]`,
// shared across wacli, tgcli and sigcli. The parent `send` command provides
// `--account`.
type SendFileCommand struct {
	Tool         string
	Account      *string
	JSON         *bool
	Mode         *out.Mode
	Out          io.Writer
	Warn         io.Writer
	Resolve      func(account, to string) (Resolved, error)
	CheckReplyTo func(account, chat, id string) error
	Send         func(account string, fd FileDraft) (any, error)
}

// ParseFile reads and validates a Markdown draft file from disk.
func ParseFile(path string) (FileDraft, error) {
	if strings.TrimSpace(path) == "" {
		return FileDraft{}, out.Usage(errors.New("draft file path is required"))
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return FileDraft{}, err
	}
	st, err := os.Stat(abs)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return FileDraft{}, out.NotFound(fmt.Errorf("draft file %q not found", path))
	case err != nil:
		return FileDraft{}, err
	case !st.Mode().IsRegular():
		return FileDraft{}, out.Usage(fmt.Errorf("%s is not a regular file", abs))
	case st.Size() > maxDraftFileBytes:
		return FileDraft{}, out.Usage(fmt.Errorf("%s is larger than the 1 MB draft file limit", abs))
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return FileDraft{}, err
	}
	return ParseMarkdown(abs, data)
}

// ParseMarkdown parses a Markdown draft with YAML frontmatter delimited by ---.
// Relative `file:` paths are resolved against path's directory; `~/` expands
// against the current user's home directory.
func ParseMarkdown(path string, data []byte) (FileDraft, error) {
	raw := strings.TrimPrefix(string(data), "\ufeff")
	raw = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(raw)
	lines := strings.Split(raw, "\n")
	if len(lines) == 0 || strings.TrimRight(lines[0], " \t") != "---" {
		return FileDraft{}, out.Usage(errors.New("draft file must start with YAML frontmatter delimited by ---"))
	}
	closeIdx := -1
	for i := 1; i < len(lines); i++ {
		trimmed := strings.TrimRight(lines[i], " \t")
		if trimmed == "---" || trimmed == "..." {
			closeIdx = i
			break
		}
	}
	if closeIdx < 0 {
		return FileDraft{}, out.Usage(errors.New("draft frontmatter is missing a closing --- delimiter"))
	}

	fd := FileDraft{Path: path}
	var rawFile string
	for i := 1; i < closeIdx; i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, valRaw, ok := strings.Cut(line, ":")
		if !ok {
			return FileDraft{}, out.Usage(fmt.Errorf("frontmatter line %d: expected key: value", i+1))
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val, err := parseFrontmatterValue(valRaw)
		if err != nil {
			return FileDraft{}, out.Usage(fmt.Errorf("frontmatter line %d (%s): %w", i+1, key, err))
		}
		switch key {
		case "to":
			fd.To = val
		case "account":
			fd.Account = val
		case "file":
			rawFile = val
		case "reply_to":
			fd.ReplyTo = strings.TrimSpace(val)
		default:
			return FileDraft{}, out.Usage(fmt.Errorf("unknown frontmatter field %q (supported: to, account, file, reply_to)", key))
		}
	}

	if strings.TrimSpace(fd.To) == "" {
		return FileDraft{}, out.Usage(errors.New("draft frontmatter requires \"to\""))
	}
	if rawFile != "" {
		resolved, err := resolveDraftAttachment(path, rawFile)
		if err != nil {
			return FileDraft{}, err
		}
		fd.File = resolved
	}

	body := strings.Join(lines[closeIdx+1:], "\n")
	body = strings.Trim(body, "\n")
	if strings.TrimSpace(body) == "" {
		body = ""
	}
	fd.Text = body
	if fd.File == "" && fd.Text == "" {
		return FileDraft{}, out.Usage(errors.New("draft must have a message body or a \"file\" field"))
	}
	return fd, nil
}

func parseFrontmatterValue(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	switch s[0] {
	case '"':
		var b strings.Builder
		escaped := false
		for i := 1; i < len(s); i++ {
			ch := s[i]
			if escaped {
				switch ch {
				case '"', '\\', '/':
					b.WriteByte(ch)
				case 'n':
					b.WriteByte('\n')
				case 'r':
					b.WriteByte('\r')
				case 't':
					b.WriteByte('\t')
				default:
					b.WriteByte('\\')
					b.WriteByte(ch)
				}
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				rest := strings.TrimSpace(s[i+1:])
				if rest != "" && !strings.HasPrefix(rest, "#") {
					return "", errors.New("unexpected trailing characters after closing quote")
				}
				return b.String(), nil
			}
			b.WriteByte(ch)
		}
		return "", errors.New("unterminated double-quoted string")
	case '\'':
		var b strings.Builder
		for i := 1; i < len(s); i++ {
			if s[i] == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					b.WriteByte('\'')
					i++
					continue
				}
				rest := strings.TrimSpace(s[i+1:])
				if rest != "" && !strings.HasPrefix(rest, "#") {
					return "", errors.New("unexpected trailing characters after closing quote")
				}
				return b.String(), nil
			}
			b.WriteByte(s[i])
		}
		return "", errors.New("unterminated single-quoted string")
	default:
		for i := 0; i < len(s); i++ {
			if s[i] == '#' && i > 0 && (s[i-1] == ' ' || s[i-1] == '\t') {
				s = s[:i]
				break
			}
		}
		return strings.TrimSpace(s), nil
	}
}

func resolveDraftAttachment(draftPath, rawFile string) (string, error) {
	p := rawFile
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory for %q: %w", rawFile, err)
		}
		if p == "~" {
			p = home
		} else {
			p = filepath.Join(home, p[2:])
		}
	} else if !filepath.IsAbs(p) {
		p = filepath.Join(filepath.Dir(draftPath), p)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(abs)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "", out.NotFound(fmt.Errorf("attachment file %q not found", rawFile))
	case err != nil:
		return "", err
	case !st.Mode().IsRegular():
		return "", fmt.Errorf("%s is not a regular file", abs)
	}
	return abs, nil
}

// Cmd returns the `send draft <path.md>` subcommand.
func (c SendFileCommand) Cmd() *subcmd.Command {
	t := c.Tool
	var dryRun, keep bool
	cmd := &subcmd.Command{
		Use:   "draft <path.md>",
		Short: "Send a Markdown draft file and remove it on success",
		Long: `Reads a Markdown file with YAML frontmatter (to, optional account, optional
file where the body becomes the caption) and sends it through the same send
pipeline as ` + "`" + t + ` send text` + "`" + ` and ` + "`" + t + ` send file` + "`" + `.

With --dry-run, parses the draft and validates the recipient without sending
or removing the file.

On a confirmed send (or a "sent" point-of-no-return error where the message
went out but local saving failed), the draft file is deleted so it cannot be
sent twice unless --keep is passed. On a normal failure before sending, the
draft file is left untouched.`,
		Example: ex(
			t+" send draft ~/Drafts/maya.md --dry-run",
			t+" send draft ~/Drafts/maya.md",
			t+" send draft ~/Drafts/maya.md --keep --account Personal",
		),
		Args: subcmd.ExactArgs(1),
		RunE: func(cmd *subcmd.Command, args []string) error {
			fd, err := ParseFile(args[0])
			if err != nil {
				if out.Describe(err).Hint == "" {
					return out.WithHint(err, fmt.Sprintf("Nothing was sent; fix the draft file and verify with `%s send draft %s --dry-run`", t, out.Quote(args[0])))
				}
				return err
			}
			acct := fd.Account
			if cmd.Flags().Changed("account") && c.Account != nil {
				acct = *c.Account
			} else if acct == "" && c.Account != nil {
				acct = *c.Account
			}
			if fd.ReplyTo != "" && c.CheckReplyTo == nil {
				return out.Usage(fmt.Errorf("reply_to is not supported by %s", c.Tool))
			}
			if dryRun {
				return c.runDryRun(acct, fd)
			}
			return c.runSend(acct, fd, keep)
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "validate the draft and recipient without sending or deleting the file")
	cmd.Flags().BoolVar(&keep, "keep", false, "keep the draft file after sending instead of deleting it")
	return cmd
}

func (c SendFileCommand) runDryRun(acct string, fd FileDraft) error {
	resolved, err := c.Resolve(acct, fd.To)
	if err != nil {
		return err
	}
	if fd.ReplyTo != "" && c.CheckReplyTo != nil {
		if err := c.CheckReplyTo(resolved.Account, resolved.Chat, fd.ReplyTo); err != nil {
			return err
		}
	}
	res := DryRunResult{
		DryRun:  true,
		Path:    fd.Path,
		Account: resolved.Account,
		To:      fd.To,
		Chat:    resolved.Chat,
		Name:    resolved.Name,
		Text:    fd.Text,
		File:    fd.File,
		ReplyTo: fd.ReplyTo,
	}
	target := resolved.Chat
	if resolved.Name != "" {
		target = resolved.Name
	}
	if *c.JSON {
		return c.Mode.Write(c.Out, out.Result{Data: res, Summary: "dry run: ready to send to " + target})
	}
	fmt.Fprintf(c.Out, "Dry run: would send to %s (%s, account %s)\n", out.SanitizeHuman(target), out.SanitizeHuman(resolved.Chat), out.SanitizeHuman(resolved.Account))
	if fd.File != "" {
		fmt.Fprintf(c.Out, "File: %s\n", out.SanitizeHuman(fd.File))
	}
	if fd.ReplyTo != "" {
		fmt.Fprintf(c.Out, "Reply to: %s\n", out.SanitizeHuman(fd.ReplyTo))
	}
	if fd.Text != "" {
		fmt.Fprintf(c.Out, "Text: %s\n", out.SanitizeHuman(fd.Text))
	}
	fmt.Fprintf(c.Out, "Nothing was sent; draft kept at %s\n", out.SanitizeHuman(fd.Path))
	return nil
}

func (c SendFileCommand) runSend(acct string, fd FileDraft, keep bool) error {
	res, err := c.Send(acct, fd)
	switch {
	case WasSent(err):
		if !keep {
			if rmErr := os.Remove(fd.Path); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				return &out.Error{
					Code: "sent", Kind: "other", Exit: out.ExitError,
					Err:  fmt.Errorf("sent, and could not remove draft %s (%v): %w", fd.Path, rmErr, err),
					Hint: "the message went out: remove the draft file manually and do not send it again",
				}
			}
		}
		prefix := "sent, and draft removed"
		if keep {
			prefix = "sent (draft kept)"
		}
		return &out.Error{
			Code: "sent", Kind: "other", Exit: out.ExitError,
			Err:  fmt.Errorf("%s: %w", prefix, err),
			Hint: "the message went out: do not send it again",
		}
	case err != nil:
		return err
	}

	if !keep {
		if rmErr := os.Remove(fd.Path); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return &out.Error{
				Code: "sent", Kind: "other", Exit: out.ExitError,
				Err:  fmt.Errorf("sent, but could not remove draft %s: %w", fd.Path, rmErr),
				Hint: "the message went out: remove the draft file manually and do not send it again",
			}
		}
	}

	outData := res
	var m map[string]any
	if orig, ok := res.(map[string]any); ok {
		m = make(map[string]any, len(orig)+2)
		maps.Copy(m, orig)
		m["draft_removed"] = !keep
		outData = m
	}
	if *c.JSON || m == nil {
		summary := "sent draft"
		if m != nil {
			summary = fmt.Sprintf("sent %v to %v", m["id"], m["chat"])
		}
		return c.Mode.Write(c.Out, out.Result{Data: outData, Summary: summary})
	}
	warn := c.Warn
	if warn == nil {
		warn = c.Out
	}
	if warning, ok := m["warning"]; ok {
		fmt.Fprintf(warn, "warning: %s\n", out.SanitizeHuman(fmt.Sprint(warning)))
	}
	if note, ok := m["note"]; ok {
		fmt.Fprintf(c.Out, "note: %s\n", out.SanitizeHuman(fmt.Sprint(note)))
	}
	_, err = fmt.Fprintf(c.Out, "Sent %v to %s\n", m["id"], out.SanitizeHuman(fmt.Sprint(m["chat"])))
	return err
}
