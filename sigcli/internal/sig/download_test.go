package sig

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"go.mau.fi/mautrix-signal/pkg/signalmeow/web"
)

// paddedSize is how long Signal's apps make a file of size bytes before
// they encrypt it.
func paddedSize(size uint32) int64 {
	return int64(max(541, math.Floor(math.Pow(1.05, math.Ceil(math.Log(float64(size))/math.Log(1.05))))))
}

// encrypted is a file as Signal's apps upload it: padded, then IV,
// AES-256-CBC ciphertext and HMAC-SHA256.
func encrypted(t *testing.T, key, plain []byte) []byte {
	t.Helper()
	body := append(bytes.Clone(plain), make([]byte, paddedSize(uint32(len(plain)))-int64(len(plain)))...)
	n := aes.BlockSize - len(body)%aes.BlockSize
	body = append(body, bytes.Repeat([]byte{byte(n)}, n)...)
	block, err := aes.NewCipher(key[:32])
	if err != nil {
		t.Fatal(err)
	}
	iv := bytes.Repeat([]byte{9}, aes.BlockSize)
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(body, body)
	body = append(iv, body...)
	mac := hmac.New(sha256.New, key[32:])
	mac.Write(body)
	return mac.Sum(body)
}

func TestMaxEncryptedLeavesRoomForSignalsPadding(t *testing.T) {
	check := func(size uint32) {
		padded := paddedSize(size)
		if need := ivLen + padded + aes.BlockSize - padded%aes.BlockSize + macLen; need > maxEncrypted(size) {
			t.Errorf("a file of %d bytes takes %d encrypted, over the %d allowed", size, need, maxEncrypted(size))
		}
	}
	for size := uint32(1); size < 1<<16; size++ {
		check(size)
	}
	for size := float64(1 << 16); size < math.MaxUint32; size *= 1.05 { // and around where the padding steps up
		check(uint32(size) - 1)
		check(uint32(size))
		check(uint32(size) + 1)
	}
	check(math.MaxUint32)
}

// What a message declares is what is taken from Signal's servers: nothing is
// set aside for more, and more than that is not written.
func TestDownloadTakesNoMoreThanTheMessageSays(t *testing.T) {
	key := bytes.Repeat([]byte{5}, 64)
	plain := bytes.Repeat([]byte("harbour "), 5000)
	file := encrypted(t, key, plain)
	sum := sha256.Sum256(file)
	limit := maxEncrypted(uint32(len(plain)))
	const huge = 64 << 20

	announce := func(w http.ResponseWriter, status, size int) {
		w.Header().Set("Content-Length", strconv.Itoa(size))
		w.WriteHeader(status)
		w.(http.Flusher).Flush()
	}
	pour := func(w http.ResponseWriter) {
		chunk := make([]byte, 64<<10)
		for range huge / len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return // the client hung up
			}
		}
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch filepath.Base(r.URL.Path) {
		case "good":
			w.Write(file)
		case "announced":
			announce(w, http.StatusOK, huge)
			pour(w)
		case "unannounced":
			w.(http.Flusher).Flush()
			pour(w)
		case "zipped": // Go's client unpacks it on the way
			w.Header().Set("Content-Encoding", "gzip")
			zw := gzip.NewWriter(w)
			zw.Write(make([]byte, huge))
			zw.Close()
		case "gone":
			announce(w, http.StatusNotFound, huge)
			pour(w)
		case "broken":
			announce(w, http.StatusServiceUnavailable, huge)
			pour(w)
		}
	}))
	defer server.Close()
	web.SignalCertPool.AddCert(server.Certificate())
	defer func(host string) { web.CDNHosts[3] = host }(web.CDNHosts[3])
	web.CDNHosts[3] = server.Listener.Addr().String()

	c := &Client{}
	for _, tt := range []struct {
		key     string
		err     error // nil: any but ErrGone and ErrTooLarge
		written int64 // at most
	}{
		{key: "good"},
		{"announced", ErrTooLarge, 0},
		{"unannounced", ErrTooLarge, limit},
		{"zipped", ErrTooLarge, limit},
		{"gone", ErrGone, 0},
		{"broken", nil, 0},
	} {
		t.Run(tt.key, func(t *testing.T) {
			into, err := os.Create(filepath.Join(t.TempDir(), "dl"))
			if err != nil {
				t.Fatal(err)
			}
			defer into.Close()
			err = c.Download(context.Background(), Attachment{CDNKey: tt.key, CDNNumber: 3, Size: uint32(len(plain)), Key: key, Digest: sum[:]}, into)
			if tt.key == "good" {
				if got, rerr := os.ReadFile(into.Name()); err != nil || rerr != nil || !bytes.Equal(got, plain) {
					t.Fatalf("a good file: %v, %v, %d bytes", err, rerr, len(got))
				}
				return
			}
			if err == nil || tt.err != nil && !errors.Is(err, tt.err) || tt.err == nil && (errors.Is(err, ErrGone) || errors.Is(err, ErrTooLarge)) {
				t.Errorf("err = %v, want %v", err, tt.err)
			}
			st, err := into.Stat()
			if err != nil {
				t.Fatal(err)
			}
			// Blocks tells space set aside and not written, too.
			if set := st.Sys().(*syscall.Stat_t).Blocks * 512; st.Size() > tt.written || set > tt.written+(1<<20) || tt.written == 0 && set != 0 {
				t.Errorf("%d bytes written, %d set aside, want at most %d", st.Size(), set, tt.written)
			}
		})
	}
}
