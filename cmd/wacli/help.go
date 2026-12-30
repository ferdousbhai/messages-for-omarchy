package main

// examples is each command's EXAMPLES, by its path (cli.Help).
var examples = map[string]string{
	"": `
wacli chats --query maya
wacli search "ferry tickets" --since 2026-11-01
wacli messages --chat "Book club" --limit 20
wacli send text --to +14155551212 --message "On my way"`,
	"auth": `
wacli auth
wacli auth --phone +14155551212
wacli auth --history-days 365`,
	"sync": `
wacli sync
wacli sync --follow
systemctl --user enable --now wacli-sync`,
	"backfill": `
wacli backfill --chat "Book club"
wacli backfill --all --requests 20`,
	"refetch": `
wacli refetch
wacli refetch --chat Maya --again`,
	"chats": `
wacli chats
wacli chats --query maya
wacli chats --account Personal --json`,
	"import": `
wacli import "WhatsApp Chat - Maya.zip"
wacli import ./export-folder --chat "Book club"
wacli import ChatStorage.sqlite --account +14155550100`,
	"messages": `
wacli messages --chat Maya
wacli messages --chat 14155550100@s.whatsapp.net --limit 20 --json
wacli messages --chat "Book club" --before 1700000060000`,
	"search": `
wacli search ferry tickets
wacli search --exact "see you at one" --from Maya
wacli search invoice --chat "Book club" --since 2026-11-01 --before 2026-12-01
wacli search --any "passport visa" --none draft --all --json`,
	"open": `
wacli open Personal/14155550100@s.whatsapp.net
wacli open "Personal/14155550100@s.whatsapp.net#3EB0C767D26A1B2E"
wacli open`,
	"send": `
wacli send text --to +14155551212 --message "On my way"
wacli send file --to "Book club" --file ./minutes.pdf --caption "Minutes"
wacli send draft ~/WhatsApp/Drafts/maya.md --dry-run`,
	"send text": `
wacli send text --to +14155551212 --message "On my way"
wacli send text --to Maya --message "Right above" --reply-to 3EB0C767D26A1B2E
wacli send text --to "Book club" --message "Line one\nLine two" --message-escapes`,
	"send file": `
wacli send file --to Maya --file ./photo.jpg
wacli send file --to "Book club" --file ./minutes.pdf --caption "Minutes" --reply-to 3EB0C767D26A1B2E`,
	"edit": `
wacli edit --chat Maya --id 3EB0C767D26A1B2E --message "On my way, 10 min"
wacli edit --chat "Book club" --id 3EB0C767D26A1B2E --message "Line one\nLine two" --message-escapes`,
	"react": `
wacli react --chat Maya --id 3EB0C767D26A1B2E --emoji 👍
wacli react --chat "Book club" --id 3EB0C767D26A1B2E --remove`,
	"mark-read": `
wacli mark-read --chat Maya
wacli mark-read --chat 14155550100@s.whatsapp.net --account Personal`,
	"archive": `
wacli archive --chat Maya
wacli archive --chat Maya --undo
wacli archive --chat 14155550100@s.whatsapp.net --account Personal`,
	"delete-chat": `
wacli delete-chat --chat Maya
wacli delete-chat --chat 120363000000000009@g.us --account Personal --json`,
	"report-spam": `
wacli report-spam --chat +14155550199
wacli report-spam --chat 14155550199@s.whatsapp.net --json`,
	"watch": `
wacli watch
wacli watch --chat "Book club" --include-mine
wacli watch --since 1700000000000
wacli watch --chat Maya --since 1700000000000 --exit-on-first --timeout 2h`,
	"doctor": `
wacli doctor
wacli doctor --check
wacli doctor --json`,
	"auth logout": `
wacli auth logout
wacli auth logout --account +15551234567`,
}
