package wa

import (
	"context"
	"fmt"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// resolvePNToLID uses the supplied session, falling back to the original JID
// when neither its stored mappings nor (with network) a user-info lookup
// resolves it.
func resolvePNToLID(ctx context.Context, cli *whatsmeow.Client, jid types.JID, network bool) types.JID {
	if cli == nil || cli.Store == nil {
		return jid
	}
	pn := jid.ToNonAD()
	if ownPN := cli.Store.GetJID().ToNonAD(); pn == ownPN {
		if ownLID := cli.Store.GetLID().ToNonAD(); !ownLID.IsEmpty() {
			return ownLID
		}
	}
	if cli.Store.LIDs == nil {
		return jid
	}
	lid, err := cli.Store.LIDs.GetLIDForPN(ctx, pn)
	if err == nil && !lid.IsEmpty() {
		return lid
	}
	if !network {
		return jid
	}
	info, err := cli.GetUserInfo(ctx, []types.JID{pn})
	if err == nil {
		if resolved := info[pn].LID.ToNonAD(); !resolved.IsEmpty() {
			return resolved
		}
	}
	return jid
}

func (c *Client) GetContact(ctx context.Context, jid types.JID) (types.ContactInfo, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || cli.Store == nil || cli.Store.Contacts == nil {
		return types.ContactInfo{}, fmt.Errorf("contacts store not available")
	}
	return cli.Store.Contacts.GetContact(ctx, jid)
}

func (c *Client) ResolveLIDToPN(ctx context.Context, jid types.JID) types.JID {
	if jid.Server != types.HiddenUserServer {
		return jid
	}
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || cli.Store == nil || cli.Store.LIDs == nil {
		return jid
	}
	pn, err := cli.Store.LIDs.GetPNForLID(ctx, jid.ToNonAD())
	if err != nil || pn.IsEmpty() {
		return jid
	}
	return pn
}

// LookupPNToLID is ResolvePNToLID from stored mappings only: no network.
func (c *Client) LookupPNToLID(ctx context.Context, jid types.JID) types.JID {
	if jid.Server != types.DefaultUserServer {
		return jid
	}
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	return resolvePNToLID(ctx, cli, jid, false)
}

func (c *Client) ResolvePNToLID(ctx context.Context, jid types.JID) types.JID {
	if jid.Server != types.DefaultUserServer {
		return jid
	}
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	return resolvePNToLID(ctx, cli, jid, true)
}

// StoreLIDMapping records that a hidden ID (LID) and a phone number are the
// same person, as a history sync's conversation says.
func (c *Client) StoreLIDMapping(ctx context.Context, lid, pn string) {
	l, err1 := types.ParseJID(lid)
	p, err2 := types.ParseJID(pn)
	if p.Server == types.LegacyUserServer {
		p.Server = types.DefaultUserServer
	}
	if err1 != nil || err2 != nil || l.Server != types.HiddenUserServer || p.Server != types.DefaultUserServer {
		return
	}
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || cli.Store == nil || cli.Store.LIDs == nil {
		return
	}
	_ = cli.Store.LIDs.PutLIDMapping(ctx, l.ToNonAD(), p.ToNonAD())
}

// ChatArchived reports whether the chat is in the archive on the phone, as
// WhatsApp's synced settings last said.
func (c *Client) ChatArchived(ctx context.Context, jid types.JID) bool {
	return c.chatSetting(ctx, jid, func(s types.LocalChatSettings) bool { return s.Archived })
}

// ChatQuiet reports whether the chat is muted or archived on the phone, as
// WhatsApp's synced settings last said.
func (c *Client) ChatQuiet(ctx context.Context, jid types.JID) bool {
	return c.chatSetting(ctx, jid, func(s types.LocalChatSettings) bool {
		return s.Archived || s.MutedUntil.After(time.Now())
	})
}

// chatSettingJIDs returns jid and, when known, its alternate PN/LID form,
// without duplicates.
func (c *Client) chatSettingJIDs(ctx context.Context, jid types.JID) []types.JID {
	primary := jid.ToNonAD()
	if primary.IsEmpty() {
		return nil
	}
	var alt types.JID
	switch primary.Server {
	case types.DefaultUserServer:
		alt = c.LookupPNToLID(ctx, primary).ToNonAD()
	case types.HiddenUserServer:
		alt = c.ResolveLIDToPN(ctx, primary).ToNonAD()
	}
	if !alt.IsEmpty() && alt != primary {
		return []types.JID{primary, alt}
	}
	return []types.JID{primary}
}

// chatSetting reports whether the phone's settings for the chat are as is
// says, stored under its number or its hidden ID, whichever the phone used.
func (c *Client) chatSetting(ctx context.Context, jid types.JID, is func(types.LocalChatSettings) bool) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || cli.Store == nil || cli.Store.ChatSettings == nil {
		return false
	}
	for _, j := range c.chatSettingJIDs(ctx, jid) {
		s, err := cli.Store.ChatSettings.GetChatSettings(ctx, j)
		if err == nil && s.Found && is(s) {
			return true
		}
	}
	return false
}
