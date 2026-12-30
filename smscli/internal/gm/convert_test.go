package gm

import (
	"testing"

	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
)

func TestState(t *testing.T) {
	for code, want := range map[gmproto.MessageStatusType]State{
		gmproto.MessageStatusType_OUTGOING_COMPLETE:               Sent,
		gmproto.MessageStatusType_OUTGOING_SENDING:                Sending,
		gmproto.MessageStatusType_OUTGOING_FAILED_GENERIC:         Failed,
		gmproto.MessageStatusType_OUTGOING_DRAFT:                  Unknown,
		gmproto.MessageStatusType_INCOMING_COMPLETE:               Received,
		gmproto.MessageStatusType_INCOMING_YET_TO_MANUAL_DOWNLOAD: Waiting,
		gmproto.MessageStatusType_INCOMING_DELETED:                Retracted,
		gmproto.MessageStatusType_MESSAGE_DELETED:                 Deleted,
		gmproto.MessageStatusType(199):                            Unreadable, // from a newer phone
		gmproto.MessageStatusType(299):                            System,
	} {
		if got, _ := state(code); got != want {
			t.Errorf("state(%v) = %v, want %v", code, got, want)
		}
	}
}

func TestMessage(t *testing.T) {
	m := message(&gmproto.Message{
		MessageID: "5", ConversationID: "7", ParticipantID: "2", Timestamp: 1764300000000000,
		MessageStatus: &gmproto.MessageStatus{Status: gmproto.MessageStatusType_INCOMING_COMPLETE},
		MessageInfo: []*gmproto.MessageInfo{
			{Data: &gmproto.MessageInfo_MessageContent{MessageContent: &gmproto.MessageContent{Content: "Tide's at six"}}},
			{Data: &gmproto.MessageInfo_MediaContent{MediaContent: &gmproto.MediaContent{MimeType: "image/png", ThumbnailMediaID: "small", Size: 9}}},
		},
	})
	if m.FromMe || m.State != Received || m.Text != "Tide's at six" || m.From.ID != "2" || m.At.Unix() != 1764300000 {
		t.Errorf("message: %+v", m)
	}
	if len(m.Media) != 1 || m.Media[0].Mime != "image/png" || !m.Media[0].Thumb || m.Media[0].ID != "small" {
		t.Errorf("media: %+v", m.Media)
	}
}

func TestChat(t *testing.T) {
	c := chat(&gmproto.Conversation{
		ConversationID: "7", Name: "Sam Okafor", Status: gmproto.ConversationStatus_SPAM_FOLDER, Type: gmproto.ConversationType_RCS,
		Participants: []*gmproto.Participant{
			{ID: &gmproto.SmallInfo{ParticipantID: "1", Number: "+15550100"}, IsMe: true},
			{ID: &gmproto.SmallInfo{ParticipantID: "2", Number: "+15550142"}, FullName: "Sam Okafor", ContactID: "9"},
			{ID: &gmproto.SmallInfo{ParticipantID: "3", Number: "+15550143"}, FullName: "+15550143", ContactID: "0"},
		},
	})
	other, ok := c.Other()
	if !c.Spam || !c.RCS || !ok || other.Number != "+15550142" || !other.Contact || c.People[2].Contact {
		t.Errorf("chat: %+v", c)
	}
}
