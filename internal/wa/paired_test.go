package wa

import (
	"testing"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func TestPairedMediaAssociations(t *testing.T) {
	img := func(paired waE2E.ContextInfo_PairedMediaType) *waProto.Message {
		return &waProto.Message{ImageMessage: &waE2E.ImageMessage{
			DirectPath: proto.String("/v/hd"), MediaKey: []byte{1, 2, 3},
			ContextInfo: &waE2E.ContextInfo{PairedMediaType: paired.Enum()},
		}}
	}
	vid := func(paired waE2E.ContextInfo_PairedMediaType) *waProto.Message {
		return &waProto.Message{VideoMessage: &waE2E.VideoMessage{
			DirectPath: proto.String("/v/hd"), MediaKey: []byte{1, 2, 3},
			ContextInfo: &waE2E.ContextInfo{PairedMediaType: paired.Enum()},
		}}
	}
	assoc := func(kind waE2E.MessageAssociation_AssociationType, parent string, inner *waProto.Message) *waProto.Message {
		return &waProto.Message{
			MessageContextInfo: &waE2E.MessageContextInfo{
				MessageAssociation: &waE2E.MessageAssociation{
					AssociationType:  kind.Enum(),
					ParentMessageKey: &waCommon.MessageKey{ID: proto.String(parent)},
				},
			},
			AssociatedChildMessage: wrap(inner),
		}
	}

	for _, tc := range []struct {
		name        string
		m           *waProto.Message
		wantChild   bool
		wantUpgrade bool
		wantParent  string
	}{
		{"HD image dual upload", assoc(waE2E.MessageAssociation_HD_IMAGE_DUAL_UPLOAD, "P1", img(waE2E.ContextInfo_HD_IMAGE_CHILD)), true, true, "P1"},
		{"HD video dual upload", assoc(waE2E.MessageAssociation_HD_VIDEO_DUAL_UPLOAD, "P2", vid(waE2E.ContextInfo_HD_VIDEO_CHILD)), true, true, "P2"},
		{"original image dual upload", assoc(assocOriginalImageDualUpload, "P3", img(pairedOriginalImageChild)), true, true, "P3"},
		{"original video dual upload", assoc(assocOriginalVideoDualUpload, "P4", vid(pairedOriginalVideoChild)), true, true, "P4"},
		{"motion photo clip", assoc(waE2E.MessageAssociation_MOTION_PHOTO, "P5", vid(waE2E.ContextInfo_MOTION_PHOTO_CHILD)), true, false, "P5"},
		{"HEVC video dual upload", assoc(waE2E.MessageAssociation_HEVC_VIDEO_DUAL_UPLOAD, "P6", vid(waE2E.ContextInfo_HEVC_VIDEO_CHILD)), true, false, "P6"},
		{"AV1 video dual upload", assoc(waE2E.MessageAssociation_AV1_VIDEO_DUAL_UPLOAD, "P7", vid(waE2E.ContextInfo_AV1_VIDEO_CHILD)), true, false, "P7"},
		{"streamed HD video dual upload", assoc(waE2E.MessageAssociation_STREAMED_HD_VIDEO_DUAL_UPLOAD, "P8", vid(waE2E.ContextInfo_STREAMED_VIDEO_CHILD)), true, false, "P8"},
		{"streamed HEVC video dual upload", assoc(assocStreamedHEVCVideoDualUpload, "P9", vid(waE2E.ContextInfo_STREAMED_VIDEO_CHILD)), true, false, "P9"},
		// Album items and SD parents are standalone messages, never paired children.
		{"album item with SD parent flag", assoc(waE2E.MessageAssociation_MEDIA_ALBUM, "ALB1", img(waE2E.ContextInfo_SD_IMAGE_PARENT)), false, false, ""},
		{"standalone SD photo parent", img(waE2E.ContextInfo_SD_IMAGE_PARENT), false, false, ""},
		{"standalone SD video parent", vid(waE2E.ContextInfo_SD_VIDEO_PARENT), false, false, ""},
		{"standalone motion photo parent", img(waE2E.ContextInfo_MOTION_PHOTO_PARENT), false, false, ""},
		// Fallback when MessageAssociation is absent: ContextInfo.pairedMediaType still classifies children.
		{"pairedMediaType HD image child only", img(waE2E.ContextInfo_HD_IMAGE_CHILD), true, true, ""},
		{"pairedMediaType motion child only", vid(waE2E.ContextInfo_MOTION_PHOTO_CHILD), true, false, ""},
		{"pairedMediaType HEVC child only", vid(waE2E.ContextInfo_HEVC_VIDEO_CHILD), true, false, ""},
	} {
		for i, pm := range both(tc.m) {
			if pm.PairedChild != tc.wantChild || pm.PairedUpgrade != tc.wantUpgrade || pm.PairedParent != tc.wantParent {
				t.Errorf("%s (%d): child=%v upgrade=%v parent=%q, want %v/%v/%q",
					tc.name, i, pm.PairedChild, pm.PairedUpgrade, pm.PairedParent, tc.wantChild, tc.wantUpgrade, tc.wantParent)
			}
		}
	}
}

// Own HD photos sent from the phone arrive wrapped in DeviceSentMessage, where
// MessageAssociation can sit on the outer wrapper (or an intermediate wrapper)
// even when the inner message also carries its own MessageContextInfo — a case
// whatsmeow's UnwrapRaw does not copy onto evt.Message.
func TestDeviceSentPreservesOuterMessageAssociation(t *testing.T) {
	inner := &waProto.Message{
		MessageContextInfo: &waE2E.MessageContextInfo{MessageSecret: []byte{9, 9, 9}},
		AssociatedChildMessage: wrap(&waProto.Message{ImageMessage: &waE2E.ImageMessage{
			DirectPath: proto.String("/v/hd"), MediaKey: []byte{1, 2, 3},
		}}),
	}
	hdAssoc := &waE2E.MessageAssociation{
		AssociationType:  waE2E.MessageAssociation_HD_IMAGE_DUAL_UPLOAD.Enum(),
		ParentMessageKey: &waCommon.MessageKey{ID: proto.String("PARENT1")},
	}
	cases := map[string]*waProto.Message{
		"on DeviceSentMessage outer": {
			MessageContextInfo: &waE2E.MessageContextInfo{MessageAssociation: hdAssoc},
			DeviceSentMessage:  &waE2E.DeviceSentMessage{DestinationJID: proto.String("120363000001@g.us"), Message: inner},
		},
		"on middle EphemeralMessage wrapper": {
			DeviceSentMessage: &waE2E.DeviceSentMessage{
				DestinationJID: proto.String("120363000001@g.us"),
				Message: &waProto.Message{
					MessageContextInfo: &waE2E.MessageContextInfo{MessageAssociation: hdAssoc},
					EphemeralMessage:   wrap(inner),
				},
			},
		},
	}
	for name, raw := range cases {
		evt := liveEvent(nil)
		evt.Info.IsFromMe = true
		evt.RawMessage = raw
		evt.UnwrapRaw()
		for i, pm := range []ParsedMessage{
			ParseLiveMessage(evt),
			ParseHistoryMessage("120363000001@g.us", &waProto.WebMessageInfo{Key: &waCommon.MessageKey{FromMe: proto.Bool(true)}, Message: raw}),
		} {
			if !pm.PairedChild || !pm.PairedUpgrade || pm.PairedParent != "PARENT1" {
				t.Errorf("%s (%d): child=%v upgrade=%v parent=%q", name, i, pm.PairedChild, pm.PairedUpgrade, pm.PairedParent)
			}
			if pm.Media == nil || pm.Media.DirectPath != "/v/hd" {
				t.Errorf("%s (%d): media=%+v", name, i, pm.Media)
			}
		}
	}
}

// Quoting a message that carries paired-media metadata never marks the reply
// itself as a paired child.
func TestReplyQuotingPairedChildIsNotPaired(t *testing.T) {
	reply := &waProto.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text: proto.String("looks good"),
			ContextInfo: &waE2E.ContextInfo{
				StanzaID: proto.String("HD1"),
				QuotedMessage: &waProto.Message{
					MessageContextInfo: &waE2E.MessageContextInfo{
						MessageAssociation: &waE2E.MessageAssociation{
							AssociationType:  waE2E.MessageAssociation_HD_IMAGE_DUAL_UPLOAD.Enum(),
							ParentMessageKey: &waCommon.MessageKey{ID: proto.String("SD1")},
						},
					},
					ImageMessage: &waE2E.ImageMessage{
						ContextInfo: &waE2E.ContextInfo{PairedMediaType: waE2E.ContextInfo_HD_IMAGE_CHILD.Enum()},
					},
				},
			},
		},
	}
	for i, pm := range both(reply) {
		if pm.PairedChild || pm.PairedUpgrade || pm.PairedParent != "" || pm.Text != "looks good" {
			t.Errorf("reply (%d): %+v", i, pm)
		}
	}
}

func TestPairedEditPreservesAssociation(t *testing.T) {
	edit := &waProto.Message{
		MessageContextInfo: &waE2E.MessageContextInfo{
			MessageAssociation: &waE2E.MessageAssociation{
				AssociationType:  waE2E.MessageAssociation_HD_IMAGE_DUAL_UPLOAD.Enum(),
				ParentMessageKey: &waCommon.MessageKey{ID: proto.String("P1")},
			},
		},
		ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
			Key:  &waCommon.MessageKey{ID: proto.String("H1")},
			EditedMessage: &waProto.Message{
				AssociatedChildMessage: wrap(&waProto.Message{
					ImageMessage: &waE2E.ImageMessage{Caption: proto.String("new caption")},
				}),
			},
		},
	}
	for i, pm := range both(edit) {
		if !pm.Edited || !pm.PairedChild || pm.PairedParent != "P1" || pm.Text != "new caption" {
			t.Errorf("edit (%d): %+v", i, pm)
		}
	}
}
