package app

import (
	"maps"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/tool"
)

// examples is each command's EXAMPLES, by its path (cli.Help).
func examples() map[string]string {
	all := maps.Clone(exampleTexts)
	account := "galaxy"
	if tool.Current == tool.IMessage {
		account = "iphone"
		for _, no := range []string{"react", "delete-chat", "report-spam"} {
			delete(all, no)
		}
	} else {
		delete(all, "import")
	}
	for path, text := range all {
		if tool.Current == tool.IMessage {
			text = strings.ReplaceAll(text, " --reply-to 118", "")
		}
		all[path] = strings.ReplaceAll(tool.Text(text), "galaxy", account)
	}
	return all
}

var exampleTexts = map[string]string{
	"": `
{tool} chats --query sam
{tool} search "ferry tickets" --since 2026-11-01
{tool} messages --chat "Sam Lee" --limit 20
{tool} send text --to "Sam Lee" --message "On my way"`,
	"auth": `
{tool} auth
{tool} auth --name galaxy
{tool} auth --account galaxy`,
	"import": `
{tool} import
{tool} import ~/Backups/iphone
{tool} import --name iphone --keep`,
	"sync": `
{tool} sync
{tool} sync --follow
systemctl --user enable --now {tool}-sync`,
	"chats": `
{tool} chats
{tool} chats --query sam
{tool} chats --account galaxy --json`,
	"messages": `
{tool} messages --chat "Sam Lee"
{tool} messages --chat +15550142 --limit 20 --json
{tool} messages --chat "Book club" --before 1700000060000`,
	"search": `
{tool} search ferry tickets
{tool} search --exact "see you at one" --from Sam
{tool} search invoice --chat "Book club" --since 2026-11-01 --before 2026-12-01
{tool} search --any "passport visa" --none draft --all --json`,
	"open": `
{tool} open "galaxy/+15550142"
{tool} open "galaxy/+15550142#118"
{tool} open`,
	"send": `
{tool} send text --to "Sam Lee" --message "On my way"
{tool} send file --to +15550142 --file ./minutes.pdf --caption "Minutes"
{tool} send draft "~/{messenger}/Drafts/sam.md" --dry-run`,
	"send text": `
{tool} send text --to "Sam Lee" --message "On my way"
{tool} send text --to +15550142 --message "Sounds good" --reply-to 118
{tool} send text --to +15550142 --message "Thanks" --account galaxy`,
	"send file": `
{tool} send file --to "Sam Lee" --file ./photo.jpg
{tool} send file --to "Book club" --file ./minutes.pdf --caption "Minutes" --reply-to 118`,
	"react": `
{tool} react --chat "Sam Lee" --id 118 --emoji 👍
{tool} react --chat +15550142 --id 118 --remove --json`,
	"mark-read": `
{tool} mark-read --chat "Sam Lee"
{tool} mark-read --chat +15550142 --account galaxy`,
	"delete-chat": `
{tool} delete-chat --chat "Book club"
{tool} delete-chat --chat +15550142 --account galaxy --json`,
	"report-spam": `
{tool} report-spam --chat "+15550142"
{tool} report-spam --chat g12 --json`,
	"watch": `
{tool} watch
{tool} watch --chat "Book club" --include-mine
{tool} watch --since 1700000000000
{tool} watch --chat "Sam Lee" --since 1700000000000 --exit-on-first --timeout 2h`,
	"doctor": `
{tool} doctor
{tool} doctor --json`,
	"auth logout": `
{tool} auth logout
{tool} auth logout --account galaxy`,
}
