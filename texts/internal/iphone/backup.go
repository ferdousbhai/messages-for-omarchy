package iphone

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Backup is a backup of an iPhone on this computer, as `idevicebackup2`,
// Finder and iTunes make one: a folder of files named by a hash, and
// Manifest.db, which says what each one is.
type Backup struct {
	dir      string
	tmp      string // where what is read from it is unpacked, 0700
	manifest string // Manifest.db, readable
	keys     map[uint32][]byte
}

var (
	// ErrPassword: the backup is encrypted, and no password or a wrong one
	// was given.
	ErrPassword = errors.New("the backup is encrypted, and this is not its password")
	// ErrNoBackup: the folder is something else.
	ErrNoBackup = errors.New("no finished iPhone backup")
)

// FindBackup is the backup dir names: the folder itself, or the only one in it.
func FindBackup(dir string) (string, error) {
	has := func(d string) bool {
		_, err := os.Stat(filepath.Join(d, "Manifest.db"))
		return err == nil
	}
	if has(dir) {
		return dir, nil
	}
	list, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var found []string
	for _, e := range list {
		if d := filepath.Join(dir, e.Name()); has(d) {
			found = append(found, d)
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("%w in %s", ErrNoBackup, dir)
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("%s holds several backups; name one: %s", dir, strings.Join(found, ", "))
}

// OpenBackup opens the backup in dir. tmp is an empty private folder of the
// caller's, who removes it.
func OpenBackup(dir, tmp, password string) (*Backup, error) {
	b := &Backup{dir: dir, tmp: tmp, manifest: filepath.Join(tmp, "Manifest.db")}
	raw, err := os.ReadFile(filepath.Join(dir, "Manifest.plist"))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoBackup, err)
	}
	v, err := parsePlist(raw)
	if err != nil {
		return nil, fmt.Errorf("Manifest.plist: %w", err)
	}
	info, _ := v.(map[string]any)
	in := filepath.Join(dir, "Manifest.db")
	if enc, _ := info["IsEncrypted"].(bool); !enc {
		return b, copyFile(b.manifest, in)
	}
	if password == "" {
		return nil, ErrPassword
	}
	bag, _ := info["BackupKeyBag"].([]byte)
	if b.keys, err = unlock(bag, password); err != nil {
		return nil, err
	}
	key, _ := info["ManifestKey"].([]byte)
	k, err := b.unwrap(key)
	if err != nil {
		return nil, err
	}
	return b, b.decrypt(b.manifest, in, k, -1)
}

// Encrypted reports whether the backup in dir needs a password.
func Encrypted(dir string) bool {
	raw, err := os.ReadFile(filepath.Join(dir, "Manifest.plist"))
	if err != nil {
		return false
	}
	v, _ := parsePlist(raw)
	info, _ := v.(map[string]any)
	enc, _ := info["IsEncrypted"].(bool)
	return enc
}

// file is one file of the backup.
type file struct {
	ID   string `json:"fileID"`
	Path string `json:"relativePath"`
	Info string `json:"info"` // hex: a keyed archive with its key and size
}

// files lists what the backup has under a path that starts with prefix.
func (b *Backup) files(ctx context.Context, prefix string) (map[string]file, error) {
	m := map[string]file{}
	// Encrypted ones alone need the record that holds the key.
	info := "''"
	if b.keys != nil {
		info = "hex(file)"
	}
	err := query(ctx, b.manifest, fmt.Sprintf(
		"SELECT fileID, relativePath, %s AS info FROM Files WHERE flags = 1 AND domain IN ('HomeDomain', 'MediaDomain') AND substr(relativePath, 1, %d) = '%s'",
		info, len(prefix), strings.ReplaceAll(prefix, "'", "''")), func(f file) { m[f.Path] = f })
	if err != nil {
		return nil, fmt.Errorf("the backup's list of files: %w", err)
	}
	return m, nil
}

// extract writes one file of the backup to the path out.
func (b *Backup) extract(f file, out string) error {
	if len(f.ID) != 40 || strings.Trim(f.ID, "0123456789abcdef") != "" {
		return errors.New("a file with an odd name")
	}
	in := filepath.Join(b.dir, f.ID[:2], f.ID)
	if b.keys == nil {
		return copyFile(out, in)
	}
	raw, err := hex.DecodeString(f.Info)
	if err != nil {
		return err
	}
	v, err := parsePlist(raw)
	if err != nil {
		return err
	}
	arc, _ := v.(map[string]any)
	objs, _ := arc["$objects"].([]any)
	at := func(v any) any {
		if u, ok := v.(uid); ok && uint64(u) < uint64(len(objs)) {
			return objs[u]
		}
		return v
	}
	top, _ := arc["$top"].(map[string]any)
	rec, _ := at(top["root"]).(map[string]any)
	wrapped, _ := at(rec["EncryptionKey"]).(map[string]any)
	key, _ := at(wrapped["NS.data"]).([]byte)
	k, err := b.unwrap(key)
	if err != nil {
		return err
	}
	size, ok := rec["Size"].(int64)
	if !ok {
		size = -1
	}
	return b.decrypt(out, in, k, size)
}

func copyFile(out, in string) error {
	r, err := os.Open(in)
	if err != nil {
		return err
	}
	defer r.Close()
	return write(out, r)
}

func write(out string, r io.Reader) error {
	w, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, r)
	return errors.Join(err, w.Close())
}

// decrypt undoes a file's AES-CBC. size is how long the phone says it is;
// for a database that was in use it can be off, and the padding decides.
func (b *Backup) decrypt(out, in string, key []byte, size int64) error {
	r, err := os.Open(in)
	if err != nil {
		return err
	}
	defer r.Close()
	st, err := r.Stat()
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	c := cbcReader{r: r, mode: cipher.NewCBCDecrypter(block, make([]byte, aes.BlockSize))}
	if err := write(out, &c); err != nil {
		return err
	}
	n := st.Size() - st.Size()%aes.BlockSize
	if pad := int64(c.last); pad >= 1 && pad <= aes.BlockSize && bytes.Count(c.tail[aes.BlockSize-pad:], []byte{c.last}) == int(pad) {
		n -= pad
	} else if size >= 0 && size < n && n-size < aes.BlockSize {
		n = size
	}
	return os.Truncate(out, n)
}

type cbcReader struct {
	r    io.Reader
	mode cipher.BlockMode
	buf  [32 << 10]byte
	left []byte
	tail [aes.BlockSize]byte
	last byte
}

func (c *cbcReader) Read(p []byte) (int, error) {
	if len(c.left) == 0 {
		n, err := io.ReadFull(c.r, c.buf[:])
		if n -= n % aes.BlockSize; n == 0 {
			if err == nil || errors.Is(err, io.ErrUnexpectedEOF) {
				err = io.EOF
			}
			return 0, err
		}
		c.left = c.buf[:n]
		c.mode.CryptBlocks(c.left, c.left)
		copy(c.tail[:], c.left[n-aes.BlockSize:])
		c.last = c.tail[aes.BlockSize-1]
	}
	n := copy(p, c.left)
	c.left = c.left[n:]
	return n, nil
}

// unwrap opens a key kept in the backup: four bytes that say which of the
// keybag's keys it is wrapped with, then the key.
func (b *Backup) unwrap(key []byte) ([]byte, error) {
	if len(key) < 4 {
		return nil, errors.New("a file without a key")
	}
	class := b.keys[binary.LittleEndian.Uint32(key)]
	if class == nil {
		return nil, errors.New("a file whose key the backup does not hold")
	}
	k, ok := aesUnwrap(class, key[4:])
	if !ok {
		return nil, errors.New("a file's key can't be opened")
	}
	return k, nil
}

// maxRounds bounds what a made-up backup can have this computer count to;
// a real one asks for ten million.
const maxRounds = 50_000_000

// unlock opens a keybag: tag, length, value, over and over; first its own
// values, then those of each key.
func unlock(bag []byte, password string) (map[uint32][]byte, error) {
	type class struct {
		id, wrap uint32
		key      []byte
	}
	attr := map[string][]byte{}
	var list []class
	num := func(b []byte) uint32 {
		if len(b) != 4 {
			return 0
		}
		return binary.BigEndian.Uint32(b)
	}
	uuids := 0
	for len(bag) >= 8 {
		tag, n := string(bag[:4]), binary.BigEndian.Uint32(bag[4:])
		if uint64(n) > uint64(len(bag)-8) {
			return nil, errors.New("the backup's keys can't be read")
		}
		v := bag[8 : 8+n]
		bag = bag[8+n:]
		if tag == "UUID" {
			if uuids++; uuids > 1 {
				list = append(list, class{})
			}
		}
		if len(list) == 0 {
			attr[tag] = v
			continue
		}
		c := &list[len(list)-1]
		switch tag {
		case "CLAS":
			c.id = num(v)
		case "WRAP":
			c.wrap = num(v)
		case "WPKY":
			c.key = v
		}
	}
	dpic, iter := num(attr["DPIC"]), num(attr["ITER"])
	if dpic == 0 || iter == 0 || dpic > maxRounds || iter > maxRounds {
		return nil, errors.New("the backup's keys are of a kind imsgcli does not know")
	}
	k, err := pbkdf2.Key(sha256.New, password, attr["DPSL"], int(dpic), 32)
	if err != nil {
		return nil, err
	}
	if k, err = pbkdf2.Key(sha1.New, string(k), attr["SALT"], int(iter), 32); err != nil {
		return nil, err
	}
	keys := map[uint32][]byte{}
	for _, c := range list {
		if c.wrap&2 == 0 || len(c.key) == 0 { // not by the password
			continue
		}
		open, ok := aesUnwrap(k, c.key)
		if !ok {
			return nil, ErrPassword
		}
		keys[c.id] = open
	}
	if len(keys) == 0 {
		return nil, errors.New("the backup holds no keys")
	}
	return keys, nil
}

// aesUnwrap is AES key unwrap (RFC 3394); ok is false for a wrong key.
func aesUnwrap(kek, wrapped []byte) (key []byte, ok bool) {
	block, err := aes.NewCipher(kek)
	if err != nil || len(wrapped) < 24 || len(wrapped)%8 != 0 {
		return nil, false
	}
	n := len(wrapped)/8 - 1
	r := bytes.Clone(wrapped[8:])
	var b [16]byte
	copy(b[:8], wrapped)
	for j := 5; j >= 0; j-- {
		for i := n; i >= 1; i-- {
			a := binary.BigEndian.Uint64(b[:8]) ^ uint64(n*j+i)
			binary.BigEndian.PutUint64(b[:8], a)
			copy(b[8:], r[(i-1)*8:i*8])
			block.Decrypt(b[:], b[:])
			copy(r[(i-1)*8:], b[8:])
		}
	}
	return r, binary.BigEndian.Uint64(b[:8]) == 0xa6a6a6a6a6a6a6a6
}
