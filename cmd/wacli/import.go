package main

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
	"github.com/ferdousbhai/messages-for-omarchy/internal/waapp"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"

	"go.mau.fi/whatsmeow/types"
)

func newImportCmd(f *rootFlags) *subcmd.Command {
	var chat string
	cmd := &subcmd.Command{
		Use:   "import [<export.zip|folder>|<ChatStorage.sqlite>]",
		Short: "Add history from the WhatsApp app or a chat export",
		Long: `Merges an iPhone "Export chat" (zip or unzipped folder) into the matching
chat folder: messages already saved are matched by sender and time, missing
ones are added, and attachments fill in entries that say "… omitted". Use it
for history the phone won't send to linked devices. Importing twice is safe.

The chat is found from the export's name ("WhatsApp Chat - <name>.zip"); pass
--chat when that is ambiguous.

On a Mac, "wacli import" alone adds every chat the WhatsApp app there has, with
its files; elsewhere name a copy of its ChatStorage.sqlite. Link the account
first, and stop a running sync. Messages of the last 90 days are left out only
in chats where they are, or may be, set to disappear.`,
		Args: subcmd.MaximumNArgs(1),
		RunE: func(cmd *subcmd.Command, args []string) error {
			if len(args) == 0 || filepath.Base(args[0]) == waapp.File {
				if chat != "" {
					return out.Usage(errors.New("--chat is for a chat export; the app's chats are all imported"))
				}
				return importApp(f, args)
			}
			path, err := filepath.Abs(args[0])
			if err != nil {
				return err
			}
			res, err := execute(f, request{Op: "import", Account: f.account, File: path, Chat: chat})
			if err != nil {
				return err
			}
			if f.asJSON {
				return f.mode.Write(os.Stdout, out.Result{Data: res, Summary: "export merged"})
			}
			fmt.Printf("%v\n", res)
			return nil
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", "chat JID, phone number or name to merge into")
	addAccountFlag(cmd, f, oneAccountUsage)
	return cmd
}

// importApp reads WhatsApp's own app here, never in a running sync: macOS lets
// the terminal read the app's files when you allow it, and a service not.
func importApp(f *rootFlags, args []string) error {
	path, err := appPath(args)
	if err != nil {
		return err
	}
	ctx, cancel := signalContext()
	defer cancel()
	s, err := openSession(f, one(f.account))
	if err != nil {
		return err
	}
	defer s.close()
	res, err := s.accounts[0].importApp(ctx, path, f.account != "")
	if err != nil {
		return err
	}
	msg := fmt.Sprintf("%d messages added in %d chats, %d already saved, %d files",
		res.Added, res.Chats, res.Saved, res.Files)
	if res.LeftOut > 0 {
		msg += fmt.Sprintf("; %d of the last 90 days left out in %d chats where messages disappear or may: %s", res.LeftOut, len(res.LeftOutChats), out.SanitizeHuman(strings.Join(res.LeftOutChats, ", ")))
	}
	if res.Unread > 0 {
		msg += fmt.Sprintf("; %d of a kind wacli can't read left out", res.Unread)
	}
	if f.asJSON {
		return f.mode.Write(os.Stdout, out.Result{Data: res, Summary: msg})
	}
	fmt.Println(msg)
	return nil
}

func appPath(args []string) (string, error) {
	if len(args) == 1 {
		return filepath.Abs(args[0])
	}
	if runtime.GOOS != "darwin" {
		return "", out.WithHint(out.Usage(errors.New("name what to import: a chat export, or the WhatsApp app's "+waapp.File)), `Try: wacli import "WhatsApp Chat - <name>.zip"`)
	}
	return waapp.DefaultPath()
}

// importApp adds the app's messages to a, once it is sure they are a's: by
// the account the app names, or by yours (named) where it names none.
func (a *account) importApp(ctx context.Context, path string, named bool) (archiver.AppResult, error) {
	tmp, err := os.MkdirTemp(a.ar.TmpDir(), "import-")
	if err != nil {
		return archiver.AppResult{}, err
	}
	defer os.RemoveAll(tmp)
	store, err := waapp.Open(ctx, path, tmp)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			err = out.WithHint(err, "Allow your terminal under System Settings > Privacy & Security > Full Disk Access, then run it again")
		}
		return archiver.AppResult{}, err
	}
	defer store.Close()
	switch {
	case len(store.Accounts) == 0 && !named:
		return archiver.AppResult{}, out.WithHint(out.Usage(fmt.Errorf("%s doesn't say whose it is, and this account is %s", path, a.Label())), "If it is this account's, say so: wacli import --account <number>")
	case len(store.Accounts) > 0 && !slices.ContainsFunc(store.Accounts, a.is):
		return archiver.AppResult{}, out.Usage(fmt.Errorf("the WhatsApp app there is linked to another account than %s; nothing was imported", a.Label()))
	}
	return a.arc.ImportApp(ctx, store)
}

// is reports whether id is a's number or hidden ID.
func (a *account) is(id string) bool {
	jid, err := types.ParseJID(id)
	if err != nil || jid.User == "" {
		return false
	}
	own := jid.ToNonAD().String()
	return own == a.JID || own == a.wa.LinkedJID() || own == a.wa.LinkedLID()
}

// doImport needs no connection, only the archive.
func doImport(ctx context.Context, ar *archive.Archive, r request, lidOf func(types.JID) types.JID) (any, error) {
	dir, unpacked := r.File, false
	if strings.EqualFold(filepath.Ext(r.File), ".zip") {
		// Unpack inside the archive (same disk, cleared after a crash),
		// so attachments can be moved into place rather than copied.
		tmp, err := os.MkdirTemp(ar.TmpDir(), "import-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmp)
		if err := unzipFlat(ctx, r.File, tmp); err != nil {
			return nil, err
		}
		dir, unpacked = tmp, true
	}
	target := r.Chat
	if target == "" {
		target = exportChatName(r.File)
	}
	jid, err := resolveChat(ar, target, lidOf)
	if err != nil {
		return nil, err
	}
	c, err := ar.Chat(jid.String())
	if err != nil {
		return nil, fmt.Errorf("%s has no chat folder yet, so there is no chat to merge the export into: %w", jid, err)
	}
	entries, err := ar.ReadExport(dir)
	if err != nil {
		return nil, err
	}
	res, err := c.Merge(ctx, entries, dir, unpacked)
	if err != nil {
		return nil, err
	}
	msg := fmt.Sprintf("%s: %d already saved, %d added, %d attachments restored",
		filepath.Base(c.Dir()), res.Matched, res.Added, res.MediaRestored)
	if res.Removed > 0 {
		msg += fmt.Sprintf(", %d left out (disappearing messages removed when their time was up)", res.Removed)
	}
	if res.Skipped > 0 {
		msg += fmt.Sprintf(", %d skipped (dated in the future)", res.Skipped)
	}
	return msg, nil
}

// exportChatName is the chat name in an export's file or folder name
// ("WhatsApp Chat - Dr. Smith.zip" → "Dr. Smith"); only ".zip" is an
// extension, so a dot in the name stays.
func exportChatName(path string) string {
	name := filepath.Base(strings.TrimRight(path, string(filepath.Separator)))
	if strings.EqualFold(filepath.Ext(name), ".zip") {
		name = name[:len(name)-len(".zip")]
	}
	return strings.TrimPrefix(name, "WhatsApp Chat - ")
}

// Limits for unpacking an export zip, which may come from someone else: a
// file as large as WhatsApp media can be, and a bound on the whole.
const maxImportFile = wa.MaxMediaDownloadSize

var (
	maxImportTotal int64 = 64 << 30
	maxImportFiles       = 500_000
)

// unzipFlat extracts the top-level files of an export; exports have no
// subfolders, and anything else is refused rather than written outside dst.
func unzipFlat(ctx context.Context, src, dst string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer zr.Close()
	// Exports are mostly media, already compressed: a zip that unpacks to
	// far more than its size is not one.
	limit := maxImportTotal
	if st, err := os.Stat(src); err == nil {
		limit = min(limit, 20*st.Size()+256<<20)
	}
	if len(zr.File) > maxImportFiles {
		return fmt.Errorf("export zip has %d files; an export has at most one per message", len(zr.File))
	}
	var total int64
	for _, zf := range zr.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if zf.FileInfo().IsDir() || strings.HasPrefix(filepath.Base(zf.Name), "._") || strings.Contains(zf.Name, "__MACOSX") {
			continue
		}
		name := filepath.Base(zf.Name)
		if name != zf.Name || name == "." || name == ".." {
			return fmt.Errorf("unexpected path in export zip: %q", zf.Name)
		}
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(filepath.Join(dst, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			rc.Close()
			return err
		}
		var n int64
		n, err = io.Copy(out, io.LimitReader(rc, min(maxImportFile, limit-total)+1))
		total += n
		switch {
		case err != nil:
		case n > maxImportFile:
			err = fmt.Errorf("%s in export zip is larger than %d bytes", name, int64(maxImportFile))
		case total > limit:
			err = fmt.Errorf("export zip unpacks to more than %d bytes", limit)
		}
		rc.Close()
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}
