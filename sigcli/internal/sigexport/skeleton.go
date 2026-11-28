package sigexport

import (
	"crypto/rand"

	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
)

// Skeleton is the least a valid export holds: the account data, the
// account itself as recipient 1, and the "all chats" folder. It is how an
// account linked without a history transfer starts; a transfer brings the
// phone's own. The settings are Signal's defaults where the format wants a
// value: only the phone knows the real ones.
func Skeleton(profileKey []byte, given, family string) []*backuppb.Frame {
	folder := make([]byte, 16)
	_, _ = rand.Read(folder)
	return []*backuppb.Frame{
		{Item: &backuppb.Frame_Account{Account: &backuppb.AccountData{
			ProfileKey: profileKey, GivenName: given, FamilyName: family,
			AccountSettings: &backuppb.AccountData_AccountSettings{
				PhoneNumberSharingMode:  backuppb.AccountData_NOBODY,
				DefaultSentMediaQuality: backuppb.AccountData_STANDARD,
				AppTheme:                backuppb.AccountData_SYSTEM,
				CallsUseLessDataSetting: backuppb.AccountData_NEVER,
				UnreadBadgeType:         backuppb.AccountData_AccountSettings_UNREAD_MESSAGES,
			},
		}}},
		{Item: &backuppb.Frame_Recipient{Recipient: &backuppb.Recipient{Id: 1, Destination: &backuppb.Recipient_Self{Self: &backuppb.Self{}}}}},
		{Item: &backuppb.Frame_ChatFolder{ChatFolder: &backuppb.ChatFolder{
			FolderType: backuppb.ChatFolder_ALL, ShowMutedChats: true,
			IncludeAllIndividualChats: true, IncludeAllGroupChats: true, Id: folder,
		}}},
	}
}
