package sig

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"go.mau.fi/mautrix-signal/pkg/libsignalgo"
	"go.mau.fi/mautrix-signal/pkg/signalmeow"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/protobuf/backuppb"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/web"
	"google.golang.org/protobuf/proto"
)

// The history a phone transfers when a device is linked is one file on
// Signal's CDN: IV, AES-256-CBC ciphertext, HMAC-SHA256 over both. Inside
// is a gzip stream followed by zero padding; unzipped, varint-length-
// prefixed protobufs: one BackupInfo, then the backup's Frames.
//
// signalmeow reads this file too, but keeps only what its bridge needs
// (recipients, chats and ordinary messages, in its own tables) and throws
// the rest away. sigcli wants every frame as the phone wrote it, so it
// reads the file itself.

const (
	macLen = 32
	ivLen  = 16
)

// transferKeys derives the archive's keys from the one-time backup key the
// phone sent while linking, as signalmeow's deriveTransferKeys does.
func transferKeys(key *libsignalgo.BackupKey, aci libsignalgo.ServiceID) (aesKey, hmacKey [32]byte, err error) {
	id, err := key.DeriveBackupID(aci)
	if err != nil {
		return aesKey, hmacKey, err
	}
	mbk, err := libsignalgo.MessageBackupKeyFromBackupKeyAndID(key, id)
	if err != nil {
		return aesKey, hmacKey, err
	}
	if aesKey, err = mbk.GetAESKey(); err != nil {
		return aesKey, hmacKey, err
	}
	hmacKey, err = mbk.GetHMACKey()
	return aesKey, hmacKey, err
}

// readArchive checks and reads a transfer archive. The MAC over the whole
// file is checked before anything is decrypted. fn gets the serialized
// BackupInfo and next, which returns one serialized Frame at a time and
// io.EOF after the last, once the padding has been checked too.
// mediaRootKey is the account's: an archive made for another is refused.
//
// An archive that cannot be opened is an ErrBadArchive: it is the same at
// every try. What fn returns is returned as it is, a frame next could not
// read included: a disk that failed while the frames were saved says
// nothing of the archive, and fn's caller tells the two apart.
func readArchive(f *os.File, aesKey, hmacKey [32]byte, mediaRootKey []byte, fn func(info []byte, next func() ([]byte, error)) error) error {
	info, next, err := openArchive(f, aesKey, hmacKey, mediaRootKey)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBadArchive, err)
	}
	return fn(info, next)
}

// openArchive checks the archive and returns its first record and how to
// read the frames after it.
func openArchive(f *os.File, aesKey, hmacKey [32]byte, mediaRootKey []byte) (first []byte, next func() ([]byte, error), err error) {
	st, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	body := st.Size() - macLen
	if body < ivLen+aes.BlockSize || (body-ivLen)%aes.BlockSize != 0 {
		return nil, nil, errors.New("the history archive is cut off")
	}
	mac := hmac.New(sha256.New, hmacKey[:])
	if _, err := io.Copy(mac, io.NewSectionReader(f, 0, body)); err != nil {
		return nil, nil, err
	}
	want := make([]byte, macLen)
	if _, err := f.ReadAt(want, body); err != nil {
		return nil, nil, err
	}
	if !hmac.Equal(mac.Sum(nil), want) {
		return nil, nil, errors.New("the history archive failed its integrity check (wrong key, or damaged on the way)")
	}
	iv := make([]byte, ivLen)
	if _, err := f.ReadAt(iv, 0); err != nil {
		return nil, nil, err
	}
	block, err := aes.NewCipher(aesKey[:])
	if err != nil {
		return nil, nil, err
	}
	plain := bufio.NewReaderSize(&cbcReader{
		src: bufio.NewReaderSize(io.NewSectionReader(f, ivLen, body-ivLen), 1<<20),
		dec: cipher.NewCBCDecrypter(block, iv), left: body - ivLen,
	}, 1<<20)
	zr, err := gzip.NewReader(plain)
	if err != nil {
		return nil, nil, fmt.Errorf("the history archive is not what was expected: %w", err)
	}
	zr.Multistream(false) // zero padding follows the one stream
	chunks := bufio.NewReaderSize(zr, 1<<20)
	chunk := func() ([]byte, error) {
		for {
			n, err := binary.ReadUvarint(chunks)
			if err != nil {
				return nil, err // io.EOF at a chunk's start is the end
			}
			if n == 0 {
				continue
			}
			if n > 64<<20 {
				return nil, errors.New("the history archive holds a frame too large to be real")
			}
			buf := make([]byte, n)
			if _, err := io.ReadFull(chunks, buf); err != nil {
				return nil, fmt.Errorf("the history archive ends inside a frame: %w", err)
			}
			return buf, nil
		}
	}
	infoBytes, err := chunk()
	if err != nil {
		return nil, nil, fmt.Errorf("the history archive has no first record: %w", err)
	}
	var info backuppb.BackupInfo
	switch err := proto.Unmarshal(infoBytes, &info); {
	case err != nil:
		return nil, nil, err
	case info.GetVersion() != signalmeow.BackupVersion:
		return nil, nil, fmt.Errorf("the history archive is of version %d, which this sigcli does not read", info.GetVersion())
	case !hmac.Equal(info.GetMediaRootBackupKey(), mediaRootKey):
		return nil, nil, errors.New("the history archive is for another account (its media key differs)")
	}
	next = func() ([]byte, error) {
		buf, err := chunk()
		if !errors.Is(err, io.EOF) {
			return buf, err
		}
		// After the last frame: only zeroes may follow.
		pad := make([]byte, 4096)
		for {
			n, err := plain.Read(pad)
			for _, b := range pad[:n] {
				if b != 0 {
					return nil, errors.New("the history archive has data after its end")
				}
			}
			if errors.Is(err, io.EOF) {
				return nil, io.EOF
			}
			if err != nil {
				return nil, err
			}
		}
	}
	return infoBytes, next, nil
}

// cbcReader decrypts a CBC stream and takes the PKCS7 padding off its end.
type cbcReader struct {
	src     io.Reader
	dec     cipher.BlockMode
	left    int64 // ciphertext not yet read
	buf     []byte
	backing []byte
}

func (r *cbcReader) Read(p []byte) (int, error) {
	if len(r.buf) == 0 {
		if r.left == 0 {
			return 0, io.EOF
		}
		n := min(r.left, 64<<10)
		if int64(cap(r.backing)) < n {
			r.backing = make([]byte, n)
		}
		r.buf = r.backing[:n]
		if _, err := io.ReadFull(r.src, r.buf); err != nil {
			return 0, err
		}
		r.dec.CryptBlocks(r.buf, r.buf)
		if r.left -= n; r.left == 0 {
			pad := int(r.buf[len(r.buf)-1])
			if pad == 0 || pad > aes.BlockSize || pad > len(r.buf) {
				return 0, errors.New("the history archive's padding is wrong")
			}
			r.buf = r.buf[:len(r.buf)-pad]
		}
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

// TransferPending reports whether the phone was asked, while linking, to
// transfer its message history, and that history has not been taken yet.
func (c *Client) TransferPending() bool {
	return c.dev != nil && c.dev.EphemeralBackupKey != nil
}

// SkipTransfer ends the wait for a history transfer for good: the history
// can then only come with a new link.
func (c *Client) SkipTransfer(ctx context.Context) error {
	if c.dev == nil {
		return nil
	}
	c.dev.EphemeralBackupKey = nil
	return c.dev.DeviceStore.PutDevice(ctx, &c.dev.DeviceData)
}

// Transfer waits for the history the phone transfers after linking (up to
// an hour: the phone has to make and upload it), downloads it, checks it,
// and hands its frames to fn (see readArchive). Only when fn returns nil is
// the transfer done with; stopped before that, the next call starts over.
// It returns ErrNoTransfer when there is no history to take (none was asked
// for, or the phone declined), ErrBadArchive when the history came and
// cannot be used, fn's own error when fn failed, and any other error when
// the history is simply not here yet (the phone is still preparing it, the
// connection dropped): the caller may ask again, also after a restart, for
// as long as it chooses to wait.
func (c *Client) Transfer(ctx context.Context, fn func(info []byte, next func() ([]byte, error)) error) error {
	if !c.TransferPending() {
		return ErrNoTransfer
	}
	cli := c.client()
	if cli == nil {
		return ErrNotConnected
	}
	meta, err := cli.WaitForTransfer(ctx)
	switch {
	case err == nil && meta.Error == signalmeow.TransferErrorContinueWithoutUpload: // the phone's own answer: none
		if err := c.SkipTransfer(ctx); err != nil {
			return err
		}
		return ErrNoTransfer
	case err != nil:
		// Not ready yet, or no connection: nothing is given up. The
		// one-time key stays, and the caller asks again.
		return fmt.Errorf("the phone's message history is not here yet: %w", err)
	case meta.Error != "":
		return fmt.Errorf("%w: the phone asks for this device to be linked again (%s)", ErrBadArchive, meta.Error)
	}
	aesKey, hmacKey, err := transferKeys(c.dev.EphemeralBackupKey, c.dev.ACIServiceID())
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(c.opts.Dir, "transfer-archive"), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	resp, err := web.GetAttachment(ctx, "/attachments/"+meta.Key, meta.CDN)
	if err != nil {
		return fmt.Errorf("downloading the history archive: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("downloading the history archive: %s", resp.Status)
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		return fmt.Errorf("downloading the history archive: %w", err)
	}
	if c.dev.MediaRootBackupKey == nil {
		return errors.New("history transfer: missing media root backup key")
	}
	// From here the archive is in hand: one that cannot be opened cannot be
	// the next time either (ErrBadArchive). What fn fails at is fn's.
	if err := readArchive(f, aesKey, hmacKey, c.dev.MediaRootBackupKey[:], fn); err != nil {
		return err
	}
	return c.SkipTransfer(ctx)
}
