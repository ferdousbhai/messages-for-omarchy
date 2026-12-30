package main

// examples is each command's EXAMPLES, by its path (cli.Help).
var examples = map[string]string{
	"": `
smscli chats --query sam
smscli search "ferry tickets" --since 2026-11-01
smscli messages --chat "Sam Lee" --limit 20
smscli send text --to "Sam Lee" --message "On my way"`,
	"auth": `
smscli auth
smscli auth --name galaxy
smscli auth --account galaxy
smscli auth --iphone`,
	"import": `
smscli import
smscli import ~/Backups/iphone
smscli import --name iphone --keep`,
	"sync": `
smscli sync
smscli sync --follow
systemctl --user enable --now smscli-sync`,
	"chats": `
smscli chats
smscli chats --query sam
smscli chats --account galaxy --json`,
	"messages": `
smscli messages --chat "Sam Lee"
smscli messages --chat +15550142 --limit 20 --json
smscli messages --chat "Book club" --before 1700000060000`,
	"search": `
smscli search ferry tickets
smscli search --exact "see you at one" --from Sam
smscli search invoice --chat "Book club" --since 2026-11-01 --before 2026-12-01
smscli search --any "passport visa" --none draft --all --json`,
	"open": `
smscli open "galaxy/+15550142"
smscli open "galaxy/+15550142#118"
smscli open`,
	"send": `
smscli send text --to "Sam Lee" --message "On my way"
smscli send file --to +15550142 --file ./minutes.pdf --caption "Minutes"
smscli send draft ~/SMS/Drafts/sam.md --dry-run`,
	"send text": `
smscli send text --to "Sam Lee" --message "On my way"
smscli send text --to +15550142 --message "Sounds good" --reply-to 118
smscli send text --to +15550142 --message "Thanks" --account galaxy`,
	"send file": `
smscli send file --to "Sam Lee" --file ./photo.jpg
smscli send file --to "Book club" --file ./minutes.pdf --caption "Minutes" --reply-to 118`,
	"react": `
smscli react --chat "Sam Lee" --id 118 --emoji 👍
smscli react --chat +15550142 --id 118 --remove --json`,
	"mark-read": `
smscli mark-read --chat "Sam Lee"
smscli mark-read --chat +15550142 --account galaxy`,
	"delete-chat": `
smscli delete-chat --chat "Book club"
smscli delete-chat --chat +15550142 --account galaxy --json`,
	"report-spam": `
smscli report-spam --chat "+15550142"
smscli report-spam --chat g12 --json`,
	"watch": `
smscli watch
smscli watch --chat "Book club" --include-mine
smscli watch --since 1700000000000
smscli watch --chat "Sam Lee" --since 1700000000000 --exit-on-first --timeout 2h`,
	"doctor": `
smscli doctor
smscli doctor --json`,
	"auth logout": `
smscli auth logout
smscli auth logout --account galaxy`,
}
