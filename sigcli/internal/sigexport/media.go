package sigexport

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
)

// An attachment is files/<first two hex characters>/<sha-256 of its
// content, hex>[.<extension>], as the apps write it. A frame names its
// file only by locatorInfo.plaintextHash (the same 32 bytes, base64), and
// the extension differs from app to app: find a file by its hash.

var (
	fileExt = regexp.MustCompile(`^[A-Za-z\d](?:[\w+.-]{0,30}[A-Za-z\d])?$`)
	// Desktop's isFileDangerous: types it never names a file with.
	dangerousExt = regexp.MustCompile(`(?i)\.(ADE|ADP|APK|BAT|CAB|CHM|CMD|COM|CPL|DIAGCAB|DLL|DMG|EXE|HTA|INF|INS|ISP|JAR|JS|JSE|LIB|LNK|MDE|MHT|MSC|MSI|MSP|MST|NSH|PIF|PS1|PSC1|PSM1|PSRC|REG|SCR|SCT|SETTINGCONTENT-MS|SHB|SYS|VB|VBE|VBS|VXD|WSC|WSF|WSH)[.\s]*$`)
)

func validExt(ext string) bool {
	return fileExt.MatchString(ext) && !dangerousExt.MatchString("."+ext)
}

// Extension is the extension Signal Desktop gives an attachment's file
// (without the dot; "" for none): the file name's own if it is a plain,
// harmless one, else what the content type says. As Node's extname, a
// name that only starts with a dot (".bashrc") has none.
func Extension(fileName, contentType string) string {
	base := fileName[strings.LastIndexByte(fileName, '/')+1:]
	if i := strings.LastIndexByte(base, '.'); i > 0 && validExt(base[i+1:]) {
		return base[i+1:]
	}
	if contentType == "text/x-signal-plain" {
		return "txt"
	}
	for _, p := range []string{"application/x-", "application/", "audio/", "image/", "video/", "text/x-"} {
		if sub, ok := strings.CutPrefix(contentType, p); ok {
			if validExt(sub) {
				return sub
			}
			return "" // Desktop stops at the first prefix that fits
		}
	}
	return ""
}

func (s *Store) mediaDir(hash []byte) (dir, name string) {
	name = hex.EncodeToString(hash)
	return filepath.Join(s.opts.Root, FilesDir, name[:2]), name
}

// MediaFile is the path of the attachment with this content hash, if it is
// in the folder.
func (s *Store) MediaFile(hash []byte) (string, bool) {
	if len(hash) != 32 {
		return "", false
	}
	dir, name := s.mediaDir(hash)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if n := e.Name(); n == name || strings.HasPrefix(n, name+".") {
			return filepath.Join(dir, n), true
		}
	}
	return "", false
}

// TempDir is where a download is written before PutMedia moves it into
// place (the same filesystem as the folder). It is emptied by Open.
func (s *Store) TempDir() (string, error) {
	dir := s.MetaPath("tmp")
	return dir, fsutil.EnsurePrivateDir(dir)
}

// PutMedia moves a finished file into files/ under its content hash and
// returns where it is. A file with that hash already there is kept.
func (s *Store) PutMedia(tmp string, hash []byte, ext string) (string, error) {
	if len(hash) != 32 {
		return "", fmt.Errorf("a content hash of %d bytes", len(hash))
	}
	if have, ok := s.MediaFile(hash); ok {
		return have, os.Remove(tmp)
	}
	dir, name := s.mediaDir(hash)
	for _, d := range []string{filepath.Join(s.opts.Root, FilesDir), dir} {
		if err := fsutil.EnsurePrivateDir(d); err != nil {
			return "", err
		}
	}
	if ext != "" {
		name += "." + ext
	}
	path := filepath.Join(dir, name)
	if err := os.Chmod(tmp, 0o600); err != nil {
		return "", err
	}
	fsutil.Sync(tmp)
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	fsutil.Sync(dir)
	return path, nil
}
