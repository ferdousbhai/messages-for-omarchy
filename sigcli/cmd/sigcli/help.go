package main

// examples is each command's EXAMPLES, by its path (cli.Help).
var examples = map[string]string{
	"": `
sigcli chats --query sam
sigcli search "ferry tickets" --since 2026-11-01
sigcli messages --chat "Sam Lee" --limit 20
sigcli send text --to "Sam Lee" --message "On my way"`,
	"auth": `
sigcli auth
sigcli auth --idle-exit 5m`,
	"sync": `
sigcli sync
sigcli sync --follow
systemctl --user enable --now sigcli-sync`,
	"chats": `
sigcli chats
sigcli chats --query sam
sigcli chats --account +15550100 --json`,
	"messages": `
sigcli messages --chat "Sam Lee"
sigcli messages --chat 3 --limit 20 --json
sigcli messages --chat "Book club" --before 1700000060000`,
	"search": `
sigcli search ferry tickets
sigcli search --exact "see you at one" --from Sam
sigcli search invoice --chat "Book club" --since 2026-11-01 --before 2026-12-01
sigcli search --any "passport visa" --none draft --all --json`,
	"open": `
sigcli open Personal/3
sigcli open "Personal/3#1764000000000"
sigcli open`,
	"send": `
sigcli send text --to "Sam Lee" --message "On my way"
sigcli send file --to 3 --file ./minutes.pdf --caption "Minutes"
sigcli send draft ~/Signal/Drafts/sam.md --dry-run`,
	"send text": `
sigcli send text --to "Sam Lee" --message "On my way"
sigcli send text --to 3 --message "Sounds good" --reply-to 1764300001001-2
sigcli send text --to 3 --message "Thanks" --account +15550100`,
	"send file": `
sigcli send file --to "Sam Lee" --file ./photo.jpg
sigcli send file --to "Book club" --file ./minutes.pdf --caption "Minutes" --reply-to 1764300001001-2`,
	"edit": `
sigcli edit --chat "Sam Lee" --id 1764300001001-1 --message "On my way now"
sigcli edit --chat 3 --id 1764300001001-1 --message "Line 1\nLine 2" --message-escapes --json`,
	"react": `
sigcli react --chat "Sam Lee" --id 1764300001001-2 --emoji 👍
sigcli react --chat 3 --id 1764300001001-2 --remove --json`,
	"mark-read": `
sigcli mark-read --chat "Sam Lee"
sigcli mark-read --chat 3 --account +15550100`,
	"delete-chat": `
sigcli delete-chat --chat "Book club"
sigcli delete-chat --chat 3 --account +15550100 --json`,
	"report-spam": `
sigcli report-spam --chat "+15550142"
sigcli report-spam --chat 7 --json`,
	"watch": `
sigcli watch
sigcli watch --chat "Book club" --include-mine
sigcli watch --since 1700000000000
sigcli watch --chat "Sam Lee" --since 1700000000000 --exit-on-first --timeout 2h`,
	"doctor": `
sigcli doctor
sigcli doctor --verify
sigcli doctor --json`,
	"auth logout": `
sigcli auth logout
sigcli auth logout --account +15550100`,
}
