# GitHub notifications (ghcli)

`ghcli` gives the Messages app, and an agent, the GitHub notifications you
take part in: a mention, a review asked of you, an issue or pull request of
yours, one you are assigned or wrote in. It is not a messenger and keeps no
folder: it asks GitHub through the [`gh`](https://cli.github.com) command,
with gh's own sign-in (`gh auth login`), each time it is run. It comes with
the `messages` package; `gh` is the `github-cli` package.

What it leaves out on purpose: notifications you only get by watching a
repository (pushes, CI, releases of projects you follow), and writing. It
posts no comment, and nothing here answers a thread: that is done on the
page, where the diff or the issue is.

## In the Messages app

GitHub has an entry of its own in the sidebar, under the messengers, when
`ghcli` is installed. Its notifications are in no other list: not in the
Inbox, not in Unread, and not in the bar's count.

- A row is `<repository>#<number>: <title>`, with who wrote last and the
  start of what they wrote. Read ones stay listed until they are done, as in
  GitHub's own inbox.
- Opening one shows its newest comment and tells GitHub you read it.
- **Open on GitHub** (`o`) opens its page in the browser, at that comment.
- `e` marks it done: it leaves the list here and your inbox on GitHub.
  GitHub has no way to undo that from outside; it brings the notification
  back by itself when someone writes in it again.
- New ones arrive within about a minute while the window is open.

## Commands

The commands and their `--json` are the other tools', as far as they apply
(see [commands.md](commands.md)); a notification is named by its ID.

```bash
ghcli chats [--query TEXT] [--json]
ghcli messages --chat <id> [--json]
ghcli mark-read --chat <id>
ghcli archive --chat <id>
ghcli watch [--since <unix ms>] [--include-mine]
ghcli doctor [--json]
```

- `chats`: the notifications not marked done, read or not, the one written
  in last first, 50 at most. `--json` rows have the other tools' fields
  (`account` is the GitHub login; `muted` and `archived` are always false,
  `screen` always `in`) and three of their own: `url` (the page on GitHub),
  `repo` (`owner/name`) and `reason` (why you were told: `mention`,
  `review_requested`, `author`, `assign`, `comment`, …).
- `messages`: the newest comment, as one message; `ref` is its page. For an
  issue or pull request nobody answered it is its own text. A kind GitHub
  gives no text for (a discussion, a check) is its title, as a `system`
  line. It marks nothing read.
- `mark-read`: tells GitHub you read it. It stays in your inbox there.
- `archive`: marks it done. There is no `unarchive`.
- `watch`: asks GitHub once a minute and prints a JSON line for each unread
  notification written in since the last time, as `messages` gives it. It
  ends at once when `gh` is missing or signed out.
- `doctor`: whether `gh` is installed and signed in, and as whom.

There is no `send`, `search`, `screener` or `sync`.

## What it keeps, and what it asks

Nothing but the newest comment of each listed notification, in
`~/.cache/ghcli/comments.json` (mode 600), so that a listing asks GitHub
only for the threads that changed. It holds no token: every request is
`gh api …`, on the endpoints `user`, `notifications`,
`notifications/threads/<id>` and the comment or issue address a
notification names.

A command that shows notifications says so where `GHOST_SOURCES` names a
file, as the other tools' do.
