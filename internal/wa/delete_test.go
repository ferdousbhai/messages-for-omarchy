package wa

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types"
)

// Deleting a chat is one app-state change in regular_high, as a phone
// makes it: the chat, "1" to take its media too, and its newest message
// named by its key and time (a group's with who wrote it).
func TestDeleteChatPatchNamesTheNewestMessage(t *testing.T) {
	group := types.NewJID("120363000000000001", types.GroupServer)
	dana := types.NewJID("6281111111111", types.DefaultUserServer)
	at := time.Unix(1761280773, 0)
	p := deleteChatPatch(group, &LastMessage{ID: "G2", At: at, Sender: dana})
	if p.Type != appstate.WAPatchRegularHigh || len(p.Mutations) != 1 {
		t.Fatalf("patch %+v", p)
	}
	m := p.Mutations[0]
	if len(m.Index) != 3 || m.Index[0] != appstate.IndexDeleteChat || m.Index[1] != group.String() || m.Index[2] != "1" {
		t.Fatalf("index %v", m.Index)
	}
	r := m.Value.GetDeleteChatAction().GetMessageRange()
	if r.GetLastMessageTimestamp() != at.Unix() || len(r.GetMessages()) != 1 {
		t.Fatalf("range %v", r)
	}
	key := r.GetMessages()[0].GetKey()
	if key.GetID() != "G2" || key.GetFromMe() || key.GetRemoteJID() != group.String() || key.GetParticipant() != dana.String() {
		t.Fatalf("key %v", key)
	}

	// One-to-one, your own newest message: no participant.
	p = deleteChatPatch(dana, &LastMessage{ID: "M1", At: at, FromMe: true})
	key = p.Mutations[0].Value.GetDeleteChatAction().GetMessageRange().GetMessages()[0].GetKey()
	if key.GetParticipant() != "" || !key.GetFromMe() || key.GetRemoteJID() != dana.String() {
		t.Fatalf("key %v", key)
	}
	// A chat with no message to name is deleted up to now.
	p = deleteChatPatch(dana, nil)
	if r := p.Mutations[0].Value.GetDeleteChatAction().GetMessageRange(); len(r.GetMessages()) != 0 || time.Since(time.Unix(r.GetLastMessageTimestamp(), 0)) > time.Minute {
		t.Fatalf("range %v", r)
	}
}

// Leaving is for a group the account is in: one it is not among the
// members of is left alone.
func TestMemberFindsTheAccountByNumberOrHiddenID(t *testing.T) {
	info := &types.GroupInfo{Participants: []types.GroupParticipant{
		{JID: types.NewJID("6281111111111", types.DefaultUserServer)},
		{JID: types.NewJID("98765432109876", types.HiddenUserServer), PhoneNumber: types.NewJID("15550000000", types.DefaultUserServer)},
	}}
	if !member(info, []string{"15550000000"}) || !member(info, []string{"1", "98765432109876"}) {
		t.Fatal("the account wasn't found among the members")
	}
	if member(info, []string{"15559999999", "11111111111111"}) {
		t.Fatal("an account not among the members was found")
	}
	if !member(&types.GroupInfo{}, []string{"15550000000"}) {
		t.Fatal("a group given without members wasn't taken to have the account")
	}
}

// Without a connection nothing is sent.
func TestDeleteChatAndLeaveGroupNeedAConnection(t *testing.T) {
	c, err := New(Options{StorePath: newPairedSessionStore(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	group := types.NewJID("120363000000000001", types.GroupServer)
	if err := c.DeleteChat(ctx, group, nil); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("DeleteChat: %v", err)
	}
	if left, err := c.LeaveGroup(ctx, group); left || !errors.Is(err, ErrNotConnected) {
		t.Fatalf("LeaveGroup: %v, %v", left, err)
	}
}
