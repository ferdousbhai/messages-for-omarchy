// Package sigjson writes and checks the lines of Signal's plaintext export
// (main.jsonl) with libsignal's own code: BackupJsonExporter, which Signal
// Desktop, Android and iOS call to write the same file, and its validator.
// Both are in libsignal_ffi.a; libsignalgo does not wrap them, so their C
// prototypes are declared here.
//
// The exporter is also where the export's policy lives: a chat item with a
// disappearing-message timer renders to no line at all, and a view-once
// message loses its attachment.
package sigjson

/*
#cgo LDFLAGS: -lsignal_ffi -ldl -lm -lz -lstdc++
#cgo darwin LDFLAGS: -framework Security -framework CoreFoundation
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

typedef struct SignalFfiError SignalFfiError;
typedef struct SignalBackupJsonExporter SignalBackupJsonExporter;
typedef struct { const uint8_t *base; size_t length; } SignalBorrowedBuffer;
typedef struct { SignalBackupJsonExporter *raw; } SignalMutPointerBackupJsonExporter;
typedef struct { const SignalBackupJsonExporter *raw; } SignalConstPointerBackupJsonExporter;
typedef struct { const int8_t *first; const int8_t *second; } SignalPairOfCStringPtrCStringPtr;
typedef struct { SignalPairOfCStringPtrCStringPtr *base; size_t length; size_t size_bytes; } SignalOwnedBufferOfMaxAlignedPairOfCStringPtrCStringPtr;
typedef struct { void *base; size_t length; size_t size_bytes; } SignalOwnedBufferOfMaxAlignedErased;

SignalFfiError *signal_backup_json_exporter_new(SignalMutPointerBackupJsonExporter *out, SignalBorrowedBuffer backup_info, bool should_validate);
SignalFfiError *signal_backup_json_exporter_get_initial_chunk(const int8_t **out, SignalConstPointerBackupJsonExporter exporter);
SignalFfiError *signal_backup_json_exporter_export_frames(SignalOwnedBufferOfMaxAlignedPairOfCStringPtrCStringPtr *out, SignalMutPointerBackupJsonExporter exporter, SignalBorrowedBuffer frames);
SignalFfiError *signal_backup_json_exporter_finish(SignalMutPointerBackupJsonExporter exporter);
SignalFfiError *signal_backup_json_exporter_destroy(SignalMutPointerBackupJsonExporter p);
SignalFfiError *signal_error_get_message(const int8_t **out, const SignalFfiError *err);
void signal_error_free(SignalFfiError *err);
void signal_free_string(const int8_t *buf);
void signal_free_owned_buffer_of_max_aligned(SignalOwnedBufferOfMaxAlignedErased buffer);
*/
import "C"

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"runtime"
	"sync"
	"unsafe"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
)

// exported is libsignal's answer for one frame: Text is empty when the
// frame was filtered out (a disappearing message), Problem is a validation
// or rendering complaint that did not stop the export.
type exported struct {
	Text    string
	Problem string
}

type exporter struct {
	ptr   *C.SignalBackupJsonExporter
	first string // the BackupInfo line
}

func ffiErr(e *C.SignalFfiError) error {
	if e == nil {
		return nil
	}
	defer C.signal_error_free(e)
	var msg *C.int8_t
	if e2 := C.signal_error_get_message(&msg, e); e2 != nil {
		C.signal_error_free(e2)
		return errors.New("libsignal error")
	}
	return errors.New(takeString(msg))
}

func borrow(b []byte) C.SignalBorrowedBuffer {
	if len(b) == 0 {
		return C.SignalBorrowedBuffer{}
	}
	return C.SignalBorrowedBuffer{base: (*C.uint8_t)(unsafe.Pointer(&b[0])), length: C.size_t(len(b))}
}

func takeString(s *C.int8_t) string {
	if s == nil {
		return ""
	}
	defer C.signal_free_string(s)
	return C.GoString((*C.char)(unsafe.Pointer(s)))
}

// newExporter starts an export from a serialized BackupInfo.
func newExporter(backupInfo []byte, validate bool) (*exporter, error) {
	var out C.SignalMutPointerBackupJsonExporter
	var pin runtime.Pinner
	if len(backupInfo) > 0 {
		pin.Pin(&backupInfo[0])
	}
	err := ffiErr(C.signal_backup_json_exporter_new(&out, borrow(backupInfo), C.bool(validate)))
	pin.Unpin()
	if err != nil {
		return nil, err
	}
	x := &exporter{ptr: out.raw}
	var first *C.int8_t
	if err := ffiErr(C.signal_backup_json_exporter_get_initial_chunk(&first, C.SignalConstPointerBackupJsonExporter{raw: x.ptr})); err != nil {
		x.close()
		return nil, err
	}
	x.first = takeString(first)
	return x, nil
}

// frames converts varint-length-prefixed Frame messages, one answer each.
func (x *exporter) frames(delimited []byte) ([]exported, error) {
	if len(delimited) == 0 {
		return nil, nil
	}
	var out C.SignalOwnedBufferOfMaxAlignedPairOfCStringPtrCStringPtr
	var pin runtime.Pinner
	pin.Pin(&delimited[0])
	err := ffiErr(C.signal_backup_json_exporter_export_frames(&out, C.SignalMutPointerBackupJsonExporter{raw: x.ptr}, borrow(delimited)))
	pin.Unpin()
	if err != nil {
		return nil, err
	}
	defer C.signal_free_owned_buffer_of_max_aligned(C.SignalOwnedBufferOfMaxAlignedErased{
		base: unsafe.Pointer(out.base), length: out.length, size_bytes: out.size_bytes,
	})
	pairs := unsafe.Slice(out.base, int(out.length))
	lines := make([]exported, len(pairs))
	for i, p := range pairs {
		lines[i] = exported{Text: takeString(p.first), Problem: takeString(p.second)}
	}
	return lines, nil
}

func (x *exporter) finish() error {
	return ffiErr(C.signal_backup_json_exporter_finish(C.SignalMutPointerBackupJsonExporter{raw: x.ptr}))
}

func (x *exporter) close() {
	if x.ptr != nil {
		_ = ffiErr(C.signal_backup_json_exporter_destroy(C.SignalMutPointerBackupJsonExporter{raw: x.ptr}))
		x.ptr = nil
	}
}

// One exporter that does not validate renders every frame: without the
// validator it keeps nothing from one frame to the next.
var render struct {
	sync.Mutex
	x *exporter
}

func renderer() (*exporter, error) {
	if render.x == nil {
		info, _ := proto.Marshal(&backuppb.BackupInfo{Version: 1, MediaRootBackupKey: make([]byte, 32)})
		x, err := newExporter(info, false)
		if err != nil {
			return nil, err
		}
		render.x = x
	}
	return render.x, nil
}

// InfoLine renders the file's first line.
func InfoLine(info *backuppb.BackupInfo) (string, error) {
	b, err := proto.Marshal(info)
	if err != nil {
		return "", err
	}
	x, err := newExporter(b, false)
	if err != nil {
		return "", err
	}
	defer x.close()
	return x.first, nil
}

// Line renders one frame as its line, without the newline. It is "" for a
// frame the export's policy leaves out: a disappearing message.
func Line(f *backuppb.Frame) (string, error) {
	lines, err := Lines([]*backuppb.Frame{f})
	if err != nil {
		return "", err
	}
	return lines[0], nil
}

// Lines renders frames, one line each ("" for those left out).
func Lines(frames []*backuppb.Frame) ([]string, error) {
	var buf []byte
	for _, f := range frames {
		b, err := proto.Marshal(f)
		if err != nil {
			return nil, err
		}
		buf = protowire.AppendBytes(buf, b)
	}
	return RawLines(buf, len(frames))
}

// RawLines renders n varint-length-prefixed serialized frames: frames as a
// phone sent them go through without a Go type in between.
func RawLines(delimited []byte, n int) ([]string, error) {
	render.Lock()
	defer render.Unlock()
	x, err := renderer()
	if err != nil {
		return nil, err
	}
	res, err := x.frames(delimited)
	if err != nil {
		return nil, err
	}
	if len(res) != n {
		return nil, fmt.Errorf("libsignal rendered %d frames of %d", len(res), n)
	}
	out := make([]string, n)
	for i, r := range res {
		if r.Text == "" && r.Problem != "" {
			return nil, fmt.Errorf("frame %d: %s", i, r.Problem)
		}
		out[i] = r.Text
	}
	return out, nil
}

var unmarshal = protojson.UnmarshalOptions{DiscardUnknown: true}

// Parse reads a line back into a frame. Fields this build does not know (a
// newer app wrote them) are dropped.
func Parse(line []byte) (*backuppb.Frame, error) {
	f := &backuppb.Frame{}
	if err := unmarshal.Unmarshal(line, f); err != nil {
		return nil, err
	}
	return f, nil
}

// ParseInfo reads the first line back.
func ParseInfo(line []byte) (*backuppb.BackupInfo, error) {
	info := &backuppb.BackupInfo{}
	if err := unmarshal.Unmarshal(line, info); err != nil {
		return nil, err
	}
	return info, nil
}

// Validate runs libsignal's validator, as for a plaintext export, over a
// whole main.jsonl. It returns what the validator objects to, a line each
// (none: the file is a valid export); the error is for a file that could
// not be read at all.
func Validate(r io.Reader) (problems []string, err error) {
	br := bufio.NewReaderSize(r, 1<<20)
	first, err := readLine(br)
	if err != nil {
		return nil, fmt.Errorf("line 1: %w", err)
	}
	info, err := ParseInfo(first)
	if err != nil {
		return nil, fmt.Errorf("line 1: %w", err)
	}
	// libsignal's validator checks the pre-sanitization backup schema even
	// though BackupJsonExporter strips secret keys before writing JSON.
	// Fill empty sanitized key fields in memory only so sanitized exports
	// validate cleanly.
	restoreSanitizedInfo(info)
	infoBytes, err := proto.Marshal(info)
	if err != nil {
		return nil, err
	}
	x, err := newExporter(infoBytes, true)
	if err != nil {
		return nil, err
	}
	defer x.close()
	var batch []byte
	lineNo, batchStart := 1, 2
	flush := func() error {
		res, err := x.frames(batch)
		if err != nil {
			return err
		}
		for i, r := range res {
			if r.Problem != "" {
				problems = append(problems, fmt.Sprintf("line %d: %s", batchStart+i, r.Problem))
			}
		}
		batch, batchStart = batch[:0], lineNo+1
		return nil
	}
	for {
		line, err := readLine(br)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return problems, err
		}
		lineNo++
		f, err := Parse(line)
		if err != nil {
			return problems, fmt.Errorf("line %d: %w", lineNo, err)
		}
		restoreSanitizedFrame(f)
		b, err := proto.Marshal(f)
		if err != nil {
			return problems, err
		}
		batch = protowire.AppendBytes(batch, b)
		if len(batch) > 1<<20 {
			if err := flush(); err != nil {
				return problems, err
			}
		}
	}
	if err := flush(); err != nil {
		return problems, err
	}
	if err := x.finish(); err != nil {
		problems = append(problems, err.Error())
	}
	return problems, nil
}

// readLine returns the next line without its newline; a last line without
// one is an error (a line is whole or not there).
func readLine(br *bufio.Reader) ([]byte, error) {
	line, err := br.ReadBytes('\n')
	if err != nil {
		if errors.Is(err, io.EOF) && len(line) > 0 {
			return nil, errors.New("the last line has no newline")
		}
		return nil, err
	}
	return bytes.TrimSuffix(line, []byte("\n")), nil
}

// DecodeInfo reads a serialized BackupInfo, as a backup's first record
// holds it.
func DecodeInfo(b []byte) (*backuppb.BackupInfo, error) {
	info := &backuppb.BackupInfo{}
	return info, proto.Unmarshal(b, info)
}

func syntheticKey(n int, tag uint64) []byte {
	b := make([]byte, n)
	for i := range n {
		b[i] = byte(tag>>((i%8)*8)) ^ byte(i+1)
	}
	return b
}

// restoreSanitizedInfo fills secret fields that libsignal's Sanitizer clears
// on export but its backup validator requires to be well-formed.
func restoreSanitizedInfo(info *backuppb.BackupInfo) {
	if len(info.MediaRootBackupKey) == 0 {
		info.MediaRootBackupKey = syntheticKey(32, 1)
	}
}

// restoreSanitizedFrame fills secret fields stripped by libsignal's Sanitizer
// so an exported JSON line can be checked by libsignal's backup validator.
func restoreSanitizedFrame(f *backuppb.Frame) {
	switch it := f.GetItem().(type) {
	case *backuppb.Frame_Account:
		a := it.Account
		if len(a.ProfileKey) == 0 {
			a.ProfileKey = syntheticKey(32, 2)
		}
		if a.UsernameLink != nil && len(a.UsernameLink.Entropy) == 0 {
			a.UsernameLink.Entropy = syntheticKey(32, 3)
		}
		if d := a.DonationSubscriberData; d != nil && len(d.SubscriberId) == 0 {
			d.SubscriberId = syntheticKey(32, 4)
		}
		if b := a.BackupsSubscriberData; b != nil {
			if len(b.SubscriberId) == 0 {
				b.SubscriberId = syntheticKey(32, 5)
			}
			if pt, ok := b.IapSubscriptionId.(*backuppb.AccountData_IAPSubscriberData_PurchaseToken); ok && pt.PurchaseToken == "" {
				pt.PurchaseToken = "sanitized"
			}
		}
	case *backuppb.Frame_Recipient:
		r := it.Recipient
		switch d := r.GetDestination().(type) {
		case *backuppb.Recipient_Group:
			if len(d.Group.MasterKey) == 0 {
				d.Group.MasterKey = syntheticKey(32, r.Id+100)
			}
		case *backuppb.Recipient_CallLink:
			if len(d.CallLink.RootKey) == 0 {
				d.CallLink.RootKey = syntheticKey(16, r.Id+200)
			}
		}
	case *backuppb.Frame_InstalledStickerPack:
		if len(it.InstalledStickerPack.PackKey) == 0 {
			it.InstalledStickerPack.PackKey = syntheticKey(32, 6)
		}
	case *backuppb.Frame_HiddenStickerPack:
		if len(it.HiddenStickerPack.PackKey) == 0 {
			it.HiddenStickerPack.PackKey = syntheticKey(32, 9)
		}
	case *backuppb.Frame_FavoriteStickerList:
		for i, st := range it.FavoriteStickerList.FavoriteSticker {
			if len(st.PackKey) == 0 {
				st.PackKey = syntheticKey(32, uint64(i)+300)
			}
		}
	case *backuppb.Frame_ChatItem:
		restoreSanitizedChatItem(it.ChatItem)
	}
}

func restoreSanitizedChatItem(it *backuppb.ChatItem) {
	if it == nil {
		return
	}
	for _, rev := range it.Revisions {
		restoreSanitizedChatItem(rev)
	}
	if gb := it.GetGiftBadge(); gb != nil && len(gb.ReceiptCredentialPresentation) == 0 {
		gb.State = backuppb.GiftBadge_FAILED
	}
	if st := it.GetStickerMessage().GetSticker(); st != nil && len(st.PackKey) == 0 {
		st.PackKey = syntheticKey(32, 7)
	}
	restoreLocatorKeys(it.ProtoReflect())
}

// restoreLocatorKeys walks any FilePointer_LocatorInfo inside m and supplies
// a placeholder key when content info is present (transit or plaintextHash)
// and Sanitizer cleared Key.
func restoreLocatorKeys(m protoreflect.Message) {
	if loc, ok := m.Interface().(*backuppb.FilePointer_LocatorInfo); ok {
		hasContent := loc.TransitCdnKey != nil || len(loc.GetPlaintextHash()) > 0
		if hasContent && len(loc.Key) == 0 {
			loc.Key = syntheticKey(64, 8)
		}
		return
	}
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if fd.Kind() != protoreflect.MessageKind {
			return true
		}
		switch {
		case fd.IsList():
			list := v.List()
			for i := range list.Len() {
				restoreLocatorKeys(list.Get(i).Message())
			}
		case fd.IsMap():
			if fd.MapValue().Kind() == protoreflect.MessageKind {
				v.Map().Range(func(_ protoreflect.MapKey, mv protoreflect.Value) bool {
					restoreLocatorKeys(mv.Message())
					return true
				})
			}
		default:
			restoreLocatorKeys(v.Message())
		}
		return true
	})
}
