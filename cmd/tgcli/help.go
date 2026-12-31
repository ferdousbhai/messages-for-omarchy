package main

// examples is each visible command's EXAMPLES, by its path (cli.Help).
var examples = map[string]string{
	"": `
tgcli doctor
tgcli send draft ~/Telegram/Drafts/sam.md --dry-run
tgcli send text --to "Sam Lee" --message "On my way"
tgcli watch --chat "Book club"`,
	"auth": `
tgcli auth
tgcli auth --qr
tgcli auth --phone +15550100`,
	"sync": `
tgcli sync
tgcli sync --follow
systemctl --user enable --now tgcli-sync`,
	"backfill": `
tgcli backfill --chat "Sam Lee"
tgcli backfill --all --requests 20`,
	"open": `
tgcli open Personal/user7
tgcli open "Personal/user7#4211"
tgcli open`,
	"send": `
tgcli send text --to "Sam Lee" --message "On my way"
tgcli send file --to user102 --file ./minutes.pdf --caption "Minutes"
tgcli send draft ~/Telegram/Drafts/sam.md --dry-run`,
	"send text": `
tgcli send text --to "Sam Lee" --message "On my way"
tgcli send text --to user102 --message "Sounds good" --reply-to 42
tgcli send text --to user102 --message "Thanks" --account +15550100`,
	"send file": `
tgcli send file --to "Sam Lee" --file ./photo.jpg
tgcli send file --to "Book club" --file ./minutes.pdf --caption "Minutes" --reply-to 42`,
	"edit": `
tgcli edit --chat "Sam Lee" --id 42 --message "On my way now"
tgcli edit --chat user102 --id 42 --message "Line 1\nLine 2" --message-escapes --json`,
	"react": `
tgcli react --chat "Sam Lee" --id 42 --emoji 👍
tgcli react --chat user102 --id 42 --remove --json`,
	"mark-read": `
tgcli mark-read --chat "Sam Lee"
tgcli mark-read --chat user102 --account +15550100`,
	"archive": `
tgcli archive --chat "Sam Lee"
tgcli archive --chat "Sam Lee" --undo
tgcli archive --chat user102 --account +15550100`,
	"delete-chat": `
tgcli delete-chat --chat "Sam Lee"
tgcli delete-chat --chat channel1234567890 --account +15550100 --json`,
	"report-spam": `
tgcli report-spam --chat "Prize Desk"
tgcli report-spam --chat user555 --json`,
	"watch": `
tgcli watch
tgcli watch --chat "Book club" --include-mine
tgcli watch --since 1700000000000
tgcli watch --chat "Sam Lee" --since 1700000000000 --exit-on-first --timeout 2h`,
	"doctor": `
tgcli doctor
tgcli doctor --json`,
	"auth logout": `
tgcli auth logout
tgcli auth logout --account +15550100`,
}
