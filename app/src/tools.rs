//! The command-line tools the window is drawn from: wacli (WhatsApp), tgcli (Telegram) and sigcli (Signal). Each
//! keeps its messenger's chats in a folder and has the same few commands with the same JSON, which is all that
//! is used here: `chats`, `messages`, `send`, `draft`, `mark-read`, `archive`, `screener`, `watch` and `doctor`. No GTK
//! in this file.
//!
//! What a tool prints is other people's words. It is only ever parsed as JSON and shown as plain text; a chat is
//! named to a command by its ID and its account's folder, each one argument of its own, never through a shell.

use crate::github;
use serde::Deserialize;
use serde::de::DeserializeOwned;
use std::fmt;
use std::io::{BufRead, BufReader, Read};
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};

/// A messenger, in the order the window lists them.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, PartialOrd, Ord)]
pub enum Messenger {
    WhatsApp,
    Telegram,
    Signal,
    /// Not a messenger: the notifications of GitHub the owner takes part in, listed apart and counted apart.
    GitHub,
}

impl Messenger {
    pub const ALL: [Messenger; 4] = [
        Messenger::WhatsApp,
        Messenger::Telegram,
        Messenger::Signal,
        Messenger::GitHub,
    ];

    /// Whether its chats are conversations with people, which the Inbox, Unread and the bar are for; GitHub's
    /// notifications are listed only under its own name, and cannot be written in from here.
    pub fn chats(self) -> bool {
        self != Messenger::GitHub
    }

    /// Its tool's command.
    pub fn tool(self) -> &'static str {
        match self {
            Messenger::WhatsApp => "wacli",
            Messenger::Telegram => "tgcli",
            Messenger::Signal => "sigcli",
            // Not one of ours: GitHub's own command, asked through `crate::github`.
            Messenger::GitHub => "gh",
        }
    }

    /// What its tool's `watch` calls it (`source`), and the word for it in a link to a chat.
    pub fn source(self) -> &'static str {
        match self {
            Messenger::WhatsApp => "whatsapp",
            Messenger::Telegram => "telegram",
            Messenger::Signal => "signal",
            Messenger::GitHub => "github",
        }
    }

    /// Its name, which is a brand's and the same in every language.
    pub fn name(self) -> &'static str {
        match self {
            Messenger::WhatsApp => "WhatsApp",
            Messenger::Telegram => "Telegram",
            Messenger::Signal => "Signal",
            Messenger::GitHub => "GitHub",
        }
    }
}

/// Why a tool gave no answer.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Error {
    /// The tool is from before the commands the window needs.
    Old(Messenger),
    /// The tool said why, in its own words.
    Said(String),
    /// A draft's message went out, and the tool failed after that (its error's code is `sent`): the draft is gone,
    /// and sending it again would deliver it twice.
    Sent(String),
    /// It could not be run, or what it printed could not be read.
    Broken(String),
}

impl fmt::Display for Error {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Error::Old(m) => write!(f, "{} is too old for this window", m.tool()),
            Error::Said(text) | Error::Sent(text) | Error::Broken(text) => f.write_str(text),
        }
    }
}

/// What a tool answered on a worker thread, as `omui::background` hands it over: the thread's own failure is one
/// more way of getting no answer.
pub fn flat<T>(answer: Result<Result<T, Error>, String>) -> Result<T, Error> {
    answer.map_err(Error::Broken).and_then(|answer| answer)
}

/// An installed tool.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Tool {
    pub messenger: Messenger,
    pub program: PathBuf,
}

/// The tools found on `PATH`, in the messengers' order. With `MESSAGES_TOOLS_DIR` set, only that folder is looked
/// in: the QA scripts name the one holding their stand-ins, so that no run of theirs starts a real tool.
pub fn installed() -> Vec<Tool> {
    let path = std::env::var_os("MESSAGES_TOOLS_DIR")
        .or_else(|| std::env::var_os("PATH"))
        .unwrap_or_default();
    Messenger::ALL
        .into_iter()
        .filter_map(|messenger| {
            std::env::split_paths(&path)
                .map(|dir| dir.join(messenger.tool()))
                .find(|program| is_program(program))
                .map(|program| Tool { messenger, program })
        })
        .collect()
}

fn is_program(path: &Path) -> bool {
    use std::os::unix::fs::PermissionsExt;
    path.metadata()
        .is_ok_and(|m| m.is_file() && m.permissions().mode() & 0o111 != 0)
}

/// How the Screener has a chat (the tools' `screen`).
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Screen {
    In,
    Waiting,
    Out,
}

/// A saved chat, as a tool's `chats --json` gives it.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Chat {
    pub messenger: Messenger,
    /// The account's folder, which names the account to every command.
    pub account: String,
    /// The chat, as `watch` names its thread and `--chat` and `--to` take it.
    pub id: String,
    pub name: String,
    pub group: bool,
    /// When it was last written to, in unix seconds; 0 for a chat with nothing in it.
    pub last: i64,
    pub unread: bool,
    /// Unread, and muted or archived on the messenger: the bar does not count it, and nor does the window.
    pub muted: bool,
    /// In the messenger's archive: listed apart, as on a phone.
    pub archived: bool,
    pub screen: Screen,
    pub last_from: String,
    pub last_from_me: bool,
    pub last_kind: String,
    pub last_text: String,
    /// Its page on the web, where it has one (a notification of GitHub's): what opening it elsewhere opens.
    pub url: String,
}

#[derive(Deserialize)]
struct ChatRow {
    account: String,
    name: String,
    id: Option<String>,
    #[serde(default)]
    kind: String,
    #[serde(default)]
    last: String,
    #[serde(default)]
    unread: bool,
    #[serde(default)]
    muted: bool,
    #[serde(default)]
    archived: bool,
    screen: Option<String>,
    #[serde(default)]
    last_from: String,
    #[serde(default)]
    last_from_me: bool,
    #[serde(default)]
    last_kind: String,
    #[serde(default)]
    last_text: String,
}

/// One message, as `messages --json` and `watch` give it.
#[derive(Clone, Debug, Default, PartialEq, Eq, Deserialize)]
pub struct Message {
    #[serde(default)]
    pub source: String,
    pub account: String,
    pub id: String,
    /// The chat's ID.
    pub thread: String,
    /// The chat's name.
    #[serde(default)]
    pub chat: String,
    /// Unix milliseconds.
    pub at: i64,
    #[serde(default)]
    pub from: String,
    #[serde(default)]
    pub from_me: bool,
    /// text, media, system, edit or delete.
    #[serde(default)]
    pub kind: String,
    #[serde(default)]
    pub text: String,
    /// The attachment's path, or empty.
    #[serde(default)]
    pub media: String,
}

/// A message that waits in a chat to be read, changed and sent, as `draft list --json` gives it: written by an
/// assistant through the tool, or (Telegram) on another device of the account.
#[derive(Clone, Debug, Default, PartialEq, Eq, Deserialize)]
pub struct Draft {
    /// What names it to the tool's `draft` commands.
    pub id: String,
    pub account: String,
    /// The chat's ID.
    pub chat: String,
    /// The message, or the file's caption.
    #[serde(default)]
    pub text: String,
    /// The file it sends, or empty.
    #[serde(default)]
    pub file: String,
}

/// How one account stands, from `doctor --json`.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Account {
    pub name: String,
    pub linked: bool,
    pub connected: bool,
    pub problems: Vec<String>,
}

/// How a tool stands, from `doctor --json`.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Standing {
    pub sync_running: bool,
    pub accounts: Vec<Account>,
}

/// What a tool answers for a message it sent.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Sent {
    /// The chat it went to: its ID, or where the tool gives only that (sigcli), its name.
    pub chat: String,
    /// What the tool says went not quite as asked, in its words (wacli: sent without the chat's
    /// disappearing-messages timer).
    pub warning: Option<String>,
}

#[derive(Deserialize)]
struct SentRow {
    #[serde(default)]
    chat: String,
    /// tgcli's: the chat's ID, where `chat` is its name.
    #[serde(default)]
    thread: String,
    #[serde(default)]
    warning: Option<String>,
}

impl From<SentRow> for Sent {
    fn from(row: SentRow) -> Self {
        Sent {
            chat: if row.thread.is_empty() { row.chat } else { row.thread },
            warning: row.warning.filter(|w| !w.trim().is_empty()),
        }
    }
}

/// What a tool answers: `{"ok":true,"data":…,"summary":…,"breadcrumbs":[…]}` on stdout, or on stderr
/// `{"ok":false,"error":{"code","kind","message","hint"}}`. An earlier tool answered
/// `{"success":…,"data":…,"error":"…"}` instead.
#[derive(Deserialize)]
struct Envelope<T> {
    #[serde(default)]
    ok: bool,
    data: Option<T>,
    error: Option<serde_json::Value>,
    success: Option<bool>,
}

impl Tool {
    /// Runs the tool with `args` and `--json` and reads what it answers.
    fn run<T: DeserializeOwned>(&self, args: &[&str]) -> Result<T, Error> {
        let output = Command::new(&self.program)
            .args(args)
            .arg("--json")
            .stdin(Stdio::null())
            .output()
            .map_err(|e| Error::Broken(format!("{}: {e}", self.messenger.tool())))?;
        // An answer is one line on stdout; a failure is one on stderr, after whatever the tool logged before it.
        let printed = if output.status.success() {
            &output.stdout
        } else {
            &output.stderr
        };
        let text = String::from_utf8_lossy(printed);
        let last = text
            .lines()
            .rev()
            .find(|line| !line.trim().is_empty())
            .unwrap_or_default();
        match serde_json::from_str::<Envelope<T>>(last) {
            Ok(Envelope {
                ok: true,
                data: Some(data),
                ..
            }) if output.status.success() => Ok(data),
            // An answer in the form the tools had before this app's: the tool is older than the app.
            Ok(Envelope { success: Some(_), .. }) => Err(Error::Old(self.messenger)),
            Ok(Envelope { error: Some(error), .. }) => {
                let message = error.get("message").and_then(|m| m.as_str()).unwrap_or(last);
                if error.get("code").and_then(|c| c.as_str()) == Some("sent") {
                    return Err(Error::Sent(message.trim().to_string()));
                }
                Err(self.said(message))
            }
            _ if output.status.success() => Err(Error::Broken(format!(
                "{} gave an answer that could not be read",
                self.messenger.tool()
            ))),
            _ => Err(self.said(last)),
        }
    }

    /// A tool's own error: one from before a command existed is cobra's "unknown command" or "unknown flag", and
    /// from a running sync that is older than the command, "unknown op".
    fn said(&self, error: &str) -> Error {
        if error.contains("unknown command") || error.contains("unknown flag") || error.contains("unknown op") {
            return Error::Old(self.messenger);
        }
        Error::Said(error.trim().to_string())
    }

    /// Every saved chat of every account.
    pub fn chats(&self) -> Result<Vec<Chat>, Error> {
        if self.messenger == Messenger::GitHub {
            return github::chats(&self.program);
        }
        let rows: Vec<ChatRow> = self.run(&["chats"])?;
        rows.into_iter()
            .map(|row| {
                // A tool from before the Screener says nothing of it, and names a chat in a field of its own.
                let (Some(id), Some(screen)) = (row.id, row.screen) else {
                    return Err(Error::Old(self.messenger));
                };
                Ok(Chat {
                    messenger: self.messenger,
                    account: row.account,
                    id,
                    name: row.name,
                    group: row.kind.contains("group") || row.kind.contains("channel"),
                    last: unix_seconds(&row.last),
                    unread: row.unread,
                    muted: row.unread && row.muted,
                    archived: row.archived,
                    screen: match screen.as_str() {
                        "waiting" => Screen::Waiting,
                        "out" => Screen::Out,
                        _ => Screen::In,
                    },
                    last_from: row.last_from,
                    last_from_me: row.last_from_me,
                    last_kind: row.last_kind,
                    last_text: row.last_text,
                    url: String::new(),
                })
            })
            .collect()
    }

    /// The newest `limit` messages of a chat, oldest first; with `before` (unix ms) the ones sent at or before it.
    pub fn messages(
        &self,
        account: &str,
        chat: &str,
        before: Option<i64>,
        limit: usize,
    ) -> Result<Vec<Message>, Error> {
        if self.messenger == Messenger::GitHub {
            // One message, the newest comment: nothing is before it.
            return if before.is_some() {
                Ok(Vec::new())
            } else {
                github::messages(&self.program, chat)
            };
        }
        let (limit, before) = (limit.to_string(), before.map(|at| at.to_string()));
        let mut args = vec!["messages", "--account", account, "--chat", chat, "--limit", &limit];
        if let Some(before) = &before {
            args.extend(["--before", before]);
        }
        self.run(&args)
    }

    pub fn send_text(&self, account: &str, to: &str, text: &str) -> Result<Sent, Error> {
        self.run::<SentRow>(&["send", "text", "--account", account, "--to", to, "--message", text])
            .map(Sent::from)
    }

    pub fn send_file(&self, account: &str, to: &str, file: &Path, caption: &str) -> Result<Sent, Error> {
        let file = file.to_string_lossy();
        let mut args = vec!["send", "file", "--account", account, "--to", to, "--file", &*file];
        if !caption.is_empty() {
            args.extend(["--caption", caption]);
        }
        self.run::<SentRow>(&args).map(Sent::from)
    }

    /// Every draft of every account.
    pub fn drafts(&self) -> Result<Vec<Draft>, Error> {
        if self.messenger == Messenger::GitHub {
            return Ok(Vec::new());
        }
        self.run(&["draft", "list"])
    }

    /// Sends a draft, with `text` in place of its own where that is given, and the draft is gone. One that could
    /// not be sent stays a draft, with the text it was given. [`Error::Sent`] is of one that went out all the same.
    pub fn draft_send(&self, id: &str, text: Option<&str>) -> Result<Sent, Error> {
        if let Some(text) = text {
            self.run::<serde_json::Value>(&["draft", "edit", id, "--message", text])?;
        }
        self.run::<SentRow>(&["draft", "send", id]).map(Sent::from)
    }

    /// Deletes a draft; nothing is sent.
    pub fn draft_delete(&self, id: &str) -> Result<(), Error> {
        self.run::<serde_json::Value>(&["draft", "delete", id]).map(drop)
    }

    /// Tells the messenger the chat was read, as opening it on a phone does.
    pub fn mark_read(&self, account: &str, chat: &str) -> Result<(), Error> {
        if self.messenger == Messenger::GitHub {
            return github::mark_read(&self.program, chat);
        }
        self.run::<serde_json::Value>(&["mark-read", "--account", account, "--chat", chat])
            .map(drop)
    }

    /// Moves a chat into the messenger's archive, or out of it, as doing so on a phone does.
    pub fn archive(&self, account: &str, chat: &str, archived: bool) -> Result<(), Error> {
        if self.messenger == Messenger::GitHub {
            // Done, which GitHub has no way back from.
            return if archived {
                github::done(&self.program, chat)
            } else {
                Ok(())
            };
        }
        let command = if archived { "archive" } else { "unarchive" };
        self.run::<serde_json::Value>(&[command, "--account", account, "--chat", chat])
            .map(drop)
    }

    /// Decides a chat in the Screener: `approve`, `refuse` or `block`.
    pub fn screener(&self, decision: &str, account: &str, chat: &str) -> Result<(), Error> {
        self.run::<serde_json::Value>(&["screener", decision, "--account", account, chat])
            .map(drop)
    }

    pub fn doctor(&self) -> Result<Standing, Error> {
        if self.messenger == Messenger::GitHub {
            return Ok(github::doctor(&self.program));
        }
        let data: serde_json::Value = self.run(&["doctor"])?;
        let accounts = data["accounts"].as_array().cloned().unwrap_or_default();
        Ok(Standing {
            sync_running: data["sync_running"].as_bool().unwrap_or(false),
            accounts: accounts
                .iter()
                .map(|a| Account {
                    name: a["account"].as_str().unwrap_or_default().to_string(),
                    linked: a["linked"].as_bool().unwrap_or(false),
                    connected: a["connected"].as_bool().unwrap_or(false),
                    problems: a["problems"]
                        .as_array()
                        .map(|list| list.iter().filter_map(|p| p.as_str().map(str::to_string)).collect())
                        .unwrap_or_default(),
                })
                .collect(),
        })
    }

    /// Follows the tool's running sync: `on` is called, on a thread of the watch's own, with each message as it is
    /// saved (your own too), and once with why the stream ended (no sync is running, or it stopped). With `since`
    /// (unix ms) the messages saved since then come first. Dropping the [`Watch`] ends it.
    pub fn watch(&self, since: Option<i64>, on: impl Fn(Watched) + Send + 'static) -> Result<Watch, Error> {
        if self.messenger == Messenger::GitHub {
            // Nothing streams from GitHub: the window lists its notifications again every two minutes.
            return Ok(Watch(None));
        }
        let mut command = Command::new(&self.program);
        command.args(["watch", "--include-mine"]);
        if let Some(since) = since {
            command.args(["--since", &since.to_string()]);
        }
        let mut child = command
            .stdin(Stdio::null())
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .spawn()
            .map_err(|e| Error::Broken(format!("{}: {e}", self.messenger.tool())))?;
        let (stdout, stderr) = (child.stdout.take(), child.stderr.take());
        std::thread::spawn(move || {
            for line in stdout.into_iter().flat_map(|out| BufReader::new(out).lines()) {
                let Ok(line) = line else { break };
                if let Ok(message) = serde_json::from_str::<Message>(&line) {
                    on(Watched::Message(Box::new(message)));
                }
            }
            let mut said = String::new();
            if let Some(mut stderr) = stderr {
                let _ = stderr.read_to_string(&mut said);
            }
            let why = said
                .lines()
                .rev()
                .find(|line| !line.trim().is_empty())
                .unwrap_or_default();
            on(Watched::Ended(why.trim().to_string()));
        });
        Ok(Watch(Some(child)))
    }
}

/// What a watch hands over.
#[derive(Debug)]
pub enum Watched {
    Message(Box<Message>),
    /// The stream ended, with the tool's last words.
    Ended(String),
}

/// A running `watch`; dropping it stops the command.
pub struct Watch(Option<Child>);

impl Drop for Watch {
    fn drop(&mut self) {
        if let Some(child) = &mut self.0 {
            let _ = child.kill();
            let _ = child.wait();
        }
    }
}

/// An RFC 3339 time as the tools print one (`2026-11-30T09:18:51+08:00`, `…Z`, with or without fractions) in unix
/// seconds; 0 for Go's zero time and for anything else.
pub(crate) fn unix_seconds(text: &str) -> i64 {
    let Some((date, rest)) = text.split_once('T') else {
        return 0;
    };
    let mut ymd = date.split('-').map(|part| part.parse::<i64>().ok());
    let (Some(Some(year)), Some(Some(month)), Some(Some(day))) = (ymd.next(), ymd.next(), ymd.next()) else {
        return 0;
    };
    if year < 1970 || !(1..=12).contains(&month) || !(1..=31).contains(&day) {
        return 0;
    }
    let zone_at = rest.find(['Z', '+', '-']).unwrap_or(rest.len());
    let (clock, zone) = rest.split_at(zone_at);
    let mut hms = clock
        .split(':')
        .map(|part| part.split('.').next().and_then(|whole| whole.parse::<i64>().ok()));
    let (Some(Some(hour)), Some(Some(minute)), Some(Some(second))) = (hms.next(), hms.next(), hms.next()) else {
        return 0;
    };
    let offset = match zone.split_at_checked(1) {
        Some((sign @ ("+" | "-"), hm)) => {
            let mut parts = hm.split(':').map(|part| part.parse::<i64>().unwrap_or(0));
            let seconds = parts.next().unwrap_or(0) * 3600 + parts.next().unwrap_or(0) * 60;
            if sign == "-" { -seconds } else { seconds }
        }
        _ => 0,
    };
    // Days since 1970-01-01 of a date in the Gregorian calendar (Howard Hinnant's days_from_civil).
    let y = if month <= 2 { year - 1 } else { year };
    let era = y.div_euclid(400);
    let yoe = y.rem_euclid(400);
    let doy = (153 * (if month > 2 { month - 3 } else { month + 9 }) + 2) / 5 + day - 1;
    let days = era * 146_097 + yoe * 365 + yoe / 4 - yoe / 100 + doy - 719_468;
    days * 86_400 + hour * 3600 + minute * 60 + second - offset
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::PermissionsExt;
    use std::sync::mpsc;
    use std::time::Duration;

    /// Held by every test that writes a stand-in tool and runs it. A command started on another thread at that
    /// moment would inherit the script still open for writing, and Linux refuses to run a file that is ("Text file
    /// busy").
    static ONE_AT_A_TIME: std::sync::Mutex<()> = std::sync::Mutex::new(());

    fn alone() -> std::sync::MutexGuard<'static, ()> {
        ONE_AT_A_TIME.lock().unwrap_or_else(|poisoned| poisoned.into_inner())
    }

    /// A stand-in tool: a shell script that answers as `body` says.
    fn fake(dir: &Path, messenger: Messenger, body: &str) -> Tool {
        let program = dir.join(messenger.tool());
        std::fs::write(&program, format!("#!/bin/sh\n{body}\n")).unwrap();
        std::fs::set_permissions(&program, std::fs::Permissions::from_mode(0o755)).unwrap();
        Tool { messenger, program }
    }

    fn scratch(name: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!("messages-tools-{name}-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        dir
    }

    /// A stand-in for `gh`: made-up notifications, and a record of what it was asked in `<dir>/asked`.
    #[test]
    fn github_notifications_are_chats_with_a_page() {
        let _alone = alone();
        github::forget();
        let dir = scratch("github");
        let asked = dir.join("asked");
        let tool = fake(
            &dir,
            Messenger::GitHub,
            &format!(
                r#"echo "$*" >> '{asked}'
case "$*" in
  "api user") echo '{{"login":"sam"}}' ;;
  *" notifications "*) cat <<'JSON'
[{{"id":"101","unread":true,"reason":"mention","updated_at":"2023-11-14T22:13:20Z",
  "subject":{{"title":"Tide table is off by an hour","url":"https://api.github.com/repos/harbour/tides/issues/7",
   "latest_comment_url":"https://api.github.com/repos/harbour/tides/issues/comments/900","type":"Issue"}},
  "repository":{{"full_name":"harbour/tides","html_url":"https://github.com/harbour/tides"}}}},
 {{"id":"103","unread":false,"reason":"author","updated_at":"2023-11-13T22:13:20Z",
  "subject":{{"title":"Which harbour next?","url":null,"latest_comment_url":null,"type":"Discussion"}},
  "repository":{{"full_name":"harbour/tides","html_url":"https://github.com/harbour/tides"}}}}]
JSON
  ;;
  "api https://api.github.com/repos/harbour/tides/issues/comments/900")
    printf '%s\n' '{{"body":"@sam it is, since the clocks changed\r\nsee the log","html_url":"https://github.com/harbour/tides/issues/7#issuecomment-900","user":{{"login":"maya"}}}}' ;;
  "api --method PATCH notifications/threads/101"|"api --method DELETE notifications/threads/101") ;;
  *) echo "gh: HTTP 404" >&2; exit 1 ;;
esac"#,
                asked = asked.display()
            ),
        );
        let chats = tool.chats().unwrap();
        assert_eq!(chats.len(), 2);
        let (issue, talk) = (&chats[0], &chats[1]);
        assert_eq!(
            (
                issue.account.as_str(),
                issue.id.as_str(),
                issue.name.as_str(),
                issue.last,
                issue.unread
            ),
            (
                "sam",
                "101",
                "tides#7: Tide table is off by an hour",
                1_700_000_000,
                true
            )
        );
        assert_eq!(
            (
                issue.last_from.as_str(),
                issue.last_from_me,
                issue.last_text.as_str(),
                issue.url.as_str()
            ),
            (
                "maya",
                false,
                "@sam it is, since the clocks changed\nsee the log",
                "https://github.com/harbour/tides/issues/7#issuecomment-900"
            )
        );
        // A discussion has no address in the API: no words, and its repository's discussions to open.
        assert_eq!(
            (
                talk.name.as_str(),
                talk.unread,
                talk.last_text.as_str(),
                talk.url.as_str()
            ),
            (
                "tides: Which harbour next?",
                false,
                "",
                "https://github.com/harbour/tides/discussions"
            )
        );
        // A conversation is the newest comment, or the title where GitHub gives no words; nothing is older.
        let shown = tool.messages("sam", "101", None, 80).unwrap();
        assert_eq!(shown.len(), 1);
        assert_eq!(
            (shown[0].from.as_str(), shown[0].kind.as_str(), shown[0].at),
            ("maya", "text", 1_700_000_000_000)
        );
        let titled = tool.messages("sam", "103", None, 80).unwrap();
        assert_eq!(
            (titled[0].kind.as_str(), titled[0].text.as_str()),
            ("system", "tides: Which harbour next?")
        );
        assert!(tool.messages("sam", "101", Some(1), 80).unwrap().is_empty());
        // Listed again unchanged, the comment is not asked for twice.
        tool.chats().unwrap();
        tool.mark_read("sam", "101").unwrap();
        tool.archive("sam", "101", true).unwrap();
        // Only a notification's ID is ever part of an address.
        assert!(tool.mark_read("sam", "101/../../user").is_err() && tool.archive("sam", "", true).is_err());
        let asked = std::fs::read_to_string(&asked).unwrap();
        let lines: Vec<&str> = asked.lines().collect();
        assert_eq!(
            lines,
            [
                "api user",
                "api --method GET notifications -f participating=true -f all=true -f per_page=50",
                "api https://api.github.com/repos/harbour/tides/issues/comments/900",
                "api --method GET notifications -f participating=true -f all=true -f per_page=50",
                "api --method PATCH notifications/threads/101",
                "api --method DELETE notifications/threads/101",
            ]
        );
        let standing = tool.doctor().unwrap();
        assert!(standing.sync_running && standing.accounts[0].name == "sam" && standing.accounts[0].connected);
    }

    #[test]
    fn a_signed_out_gh_says_what_to_run() {
        let _alone = alone();
        github::forget();
        let dir = scratch("github-out");
        let tool = fake(
            &dir,
            Messenger::GitHub,
            "echo 'To get started with GitHub CLI, please run:  gh auth login' >&2; exit 4",
        );
        let Err(Error::Said(why)) = tool.chats() else {
            panic!("a signed-out gh listed chats")
        };
        assert!(why.contains("gh auth login"));
        let standing = tool.doctor().unwrap();
        assert!(
            !standing.sync_running
                && !standing.accounts[0].linked
                && standing.accounts[0].problems[0].contains("gh auth login")
        );
    }

    #[test]
    fn times_are_read_in_any_zone() {
        assert_eq!(unix_seconds("1970-01-01T00:00:00Z"), 0);
        assert_eq!(unix_seconds("2023-11-14T22:13:20Z"), 1_700_000_000);
        assert_eq!(unix_seconds("2023-11-15T06:13:20+08:00"), 1_700_000_000);
        assert_eq!(unix_seconds("2023-11-14T17:13:20.123456-05:00"), 1_700_000_000);
        assert_eq!(unix_seconds("2024-02-29T00:00:00Z"), 1_709_164_800);
        // Go's zero time, for a chat with nothing in it.
        assert_eq!(unix_seconds("0001-01-01T00:00:00Z"), 0);
        assert_eq!(unix_seconds(""), 0);
        assert_eq!(unix_seconds("yesterday"), 0);
    }

    #[test]
    fn chats_are_read_as_the_tools_print_them() {
        let _alone = alone();
        let dir = scratch("chats");
        let tool = fake(
            &dir,
            Messenger::Telegram,
            r#"[ "$1" = chats ] && [ "$2" = --json ] || exit 9
echo '{"ok":true,"data":[{"account":"Home","name":"Dana Lee","id":"user7","kind":"personal_chat","path":"/x","messages":3,"last":"2023-11-14T22:13:20Z","history_complete":true,"unread":true,"muted":true,"screen":"waiting","last_from":"Dana Lee","last_from_me":false,"last_kind":"text","last_text":"<b>hi</b>"},{"account":"Home","name":"Book club","id":"chat9","kind":"private_group","last":"0001-01-01T00:00:00Z","unread":false,"screen":"in","last_from":"","last_from_me":false,"last_kind":"","last_text":""}],"summary":"","breadcrumbs":[]}'"#,
        );
        let chats = tool.chats().unwrap();
        assert_eq!(chats.len(), 2);
        assert_eq!(
            chats[0],
            Chat {
                messenger: Messenger::Telegram,
                account: "Home".into(),
                id: "user7".into(),
                name: "Dana Lee".into(),
                group: false,
                last: 1_700_000_000,
                unread: true,
                muted: true,
                archived: false,
                screen: Screen::Waiting,
                last_from: "Dana Lee".into(),
                last_from_me: false,
                last_kind: "text".into(),
                last_text: "<b>hi</b>".into(),
                url: String::new(),
            }
        );
        assert!(chats[1].group && chats[1].last == 0 && chats[1].screen == Screen::In);
    }

    #[test]
    fn a_tool_from_before_the_screener_is_too_old() {
        let _alone = alone();
        let dir = scratch("old");
        let rows = fake(
            &dir,
            Messenger::WhatsApp,
            r#"echo '{"ok":true,"data":[{"account":"Home","name":"Dana Lee","jid":"1@s.whatsapp.net","kind":"dm","last":"2023-11-14T22:13:20Z"}],"summary":"","breadcrumbs":[]}'"#,
        );
        assert_eq!(rows.chats(), Err(Error::Old(Messenger::WhatsApp)));
        // One that answers in the envelope the tools had before, whether it worked or not.
        let envelope = fake(
            &dir,
            Messenger::WhatsApp,
            r#"echo '{"success":true,"data":[],"error":null}'"#,
        );
        assert_eq!(envelope.chats(), Err(Error::Old(Messenger::WhatsApp)));
        let failed = fake(
            &dir,
            Messenger::WhatsApp,
            r#"echo '{"success":false,"data":null,"error":"store locked"}' >&2; exit 1"#,
        );
        assert_eq!(failed.chats(), Err(Error::Old(Messenger::WhatsApp)));
        let command = fake(
            &dir,
            Messenger::Signal,
            r#"echo 'unknown command "mark-read" for "sigcli"' >&2; exit 1"#,
        );
        assert_eq!(command.mark_read("Home", "1"), Err(Error::Old(Messenger::Signal)));
        let sync = fake(
            &dir,
            Messenger::Telegram,
            r#"echo '{"ok":false,"error":{"code":"error","kind":"other","message":"unknown op \"read\""}}' >&2; exit 1"#,
        );
        assert_eq!(sync.mark_read("Home", "1"), Err(Error::Old(Messenger::Telegram)));
    }

    #[test]
    fn a_failure_is_the_tools_own_words() {
        let _alone = alone();
        let dir = scratch("failure");
        let tool = fake(
            &dir,
            Messenger::WhatsApp,
            r#"echo 'note: reconnecting' >&2
echo '{"ok":false,"error":{"code":"error","kind":"other","message":"not connected to WhatsApp"}}' >&2; exit 1"#,
        );
        assert_eq!(
            tool.send_text("Home", "1", "hi"),
            Err(Error::Said("not connected to WhatsApp".into()))
        );
    }

    /// What is typed and who it is for reach the tool as arguments of their own, each whole: no shell reads them.
    /// A chat ID such as `--help` is handed over as one argument too, which is all this shows: what the tool makes of
    /// an argument that looks like a flag is its own parsing.
    #[test]
    fn words_reach_the_tool_whole() {
        let _alone = alone();
        let dir = scratch("args");
        let seen = dir.join("seen");
        let tool = fake(
            &dir,
            Messenger::WhatsApp,
            &format!(
                r#"for a in "$@"; do printf '%s\n' "[$a]" >> '{}'; done; echo '{{"ok":true,"data":{{}},"summary":"","breadcrumbs":[]}}'"#,
                seen.display()
            ),
        );
        let sent = tool
            .send_text("My $HOME", "it's; rm -rf ~", "hello `id` \"you\"")
            .unwrap();
        assert_eq!(sent, Sent::default());
        let args = std::fs::read_to_string(&seen).unwrap();
        assert_eq!(
            args,
            "[send]\n[text]\n[--account]\n[My $HOME]\n[--to]\n[it's; rm -rf ~]\n[--message]\n[hello `id` \"you\"]\n[--json]\n"
        );
        std::fs::remove_file(&seen).unwrap();
        tool.screener("refuse", "Home", "--help").unwrap();
        tool.messages("Home", "chat9", Some(1_700_000_000_000), 50).unwrap_err(); // `{}` is not a list
        let args = std::fs::read_to_string(&seen).unwrap();
        assert!(
            args.starts_with("[screener]\n[refuse]\n[--account]\n[Home]\n[--help]\n[--json]\n"),
            "{args}"
        );
        assert!(
            args.contains("[--chat]\n[chat9]\n[--limit]\n[50]\n[--before]\n[1700000000000]\n"),
            "{args}"
        );
    }

    #[test]
    fn a_send_answers_its_chat_and_any_warning() {
        let _alone = alone();
        let dir = scratch("sent");
        let whatsapp = fake(
            &dir,
            Messenger::WhatsApp,
            r#"echo '{"ok":true,"data":{"id":"M9","chat":"1@s.whatsapp.net","warning":"sent without a disappearing-messages timer: x"},"summary":"","breadcrumbs":[]}'"#,
        );
        assert_eq!(
            whatsapp.send_text("Home", "1", "hi"),
            Ok(Sent {
                chat: "1@s.whatsapp.net".into(),
                warning: Some("sent without a disappearing-messages timer: x".into())
            })
        );
        let telegram = fake(
            &dir,
            Messenger::Telegram,
            r#"echo '{"ok":true,"data":{"id":5,"chat":"Dana Lee","thread":"user7"},"summary":"","breadcrumbs":[]}'"#,
        );
        assert_eq!(
            telegram.send_text("Home", "Dana Lee", "hi"),
            Ok(Sent {
                chat: "user7".into(),
                warning: None
            })
        );
    }

    #[test]
    fn a_draft_that_went_out_and_then_failed_is_told_from_one_that_did_not_go() {
        let _alone = alone();
        let dir = scratch("draft-sent");
        let tool = fake(
            &dir,
            Messenger::Telegram,
            r#"case "$3" in
Home/user7) echo '{"ok":false,"error":{"code":"sent","kind":"other","message":"sent, and no longer a draft: sent as message 5, but not saved: disk full","hint":"the message went out: do not send it again"}}' >&2 ;;
*) echo '{"ok":false,"error":{"code":"error","kind":"other","message":"not sent, and still a draft: not connected to Telegram"}}' >&2 ;;
esac
exit 1"#,
        );
        assert_eq!(
            tool.draft_send("Home/user7", None),
            Err(Error::Sent(
                "sent, and no longer a draft: sent as message 5, but not saved: disk full".into()
            ))
        );
        assert_eq!(
            tool.draft_send("Home/user8", None),
            Err(Error::Said(
                "not sent, and still a draft: not connected to Telegram".into()
            ))
        );
    }

    #[test]
    fn drafts_are_read_and_sent_by_their_id() {
        let _alone = alone();
        let dir = scratch("drafts");
        let seen = dir.join("seen");
        let tool = fake(
            &dir,
            Messenger::Telegram,
            &format!(
                r#"printf '%s\n' "$*" >> '{}'
case "$2" in
list) echo '{{"ok":true,"data":[{{"id":"Home/user7","account":"Home","chat":"user7","name":"Dana Lee","text":"Lunch at one?","file":"","at":1700000000000,"cloud":true}},{{"id":"Home/chat9","account":"Home","chat":"chat9","name":"Book club","text":"","file":"/x/minutes.pdf","at":1,"cloud":false}}],"summary":"","breadcrumbs":[]}}' ;;
send) echo '{{"ok":true,"data":{{"id":5,"chat":"Dana Lee","thread":"user7"}},"summary":"","breadcrumbs":[]}}' ;;
*) echo '{{"ok":true,"data":{{}},"summary":"","breadcrumbs":[]}}' ;;
esac"#,
                seen.display()
            ),
        );
        let drafts = tool.drafts().unwrap();
        assert_eq!(drafts.len(), 2);
        assert_eq!(
            drafts[0],
            Draft {
                id: "Home/user7".into(),
                account: "Home".into(),
                chat: "user7".into(),
                text: "Lunch at one?".into(),
                file: String::new(),
            }
        );
        assert_eq!(drafts[1].file, "/x/minutes.pdf");
        // As it is, and with what was changed in the message box written into it first.
        assert_eq!(tool.draft_send("Home/user7", None).unwrap().chat, "user7");
        tool.draft_send("Home/user7", Some("Lunch at two?")).unwrap();
        tool.draft_delete("Home/chat9").unwrap();
        assert_eq!(
            std::fs::read_to_string(&seen).unwrap(),
            "draft list --json\ndraft send Home/user7 --json\ndraft edit Home/user7 --message Lunch at two? --json\n\
             draft send Home/user7 --json\ndraft delete Home/chat9 --json\n"
        );
    }

    #[test]
    fn doctor_says_how_each_account_stands() {
        let _alone = alone();
        let dir = scratch("doctor");
        let tool = fake(
            &dir,
            Messenger::Signal,
            r#"echo '{"ok":true,"data":{"sync_running":true,"accounts":[{"account":"Home","linked":true,"connected":false,"problems":["sync is running but not connected to Signal"]},{"account":"Work","linked":false}],"problems":[]},"summary":"","breadcrumbs":[]}'"#,
        );
        let standing = tool.doctor().unwrap();
        assert!(standing.sync_running);
        assert_eq!(standing.accounts.len(), 2);
        assert_eq!(
            standing.accounts[0].problems,
            ["sync is running but not connected to Signal"]
        );
        assert!(!standing.accounts[1].linked && standing.accounts[1].name == "Work");
    }

    #[test]
    fn a_watch_hands_over_messages_and_then_why_it_ended() {
        let _alone = alone();
        let dir = scratch("watch");
        let tool = fake(
            &dir,
            Messenger::WhatsApp,
            r#"[ "$1 $2 $3 $4" = "watch --include-mine --since 5" ] || exit 9
echo '{"source":"whatsapp","account":"Home","id":"M1","thread":"1@s.whatsapp.net","chat":"Dana Lee","at":1700000000000,"from":"Dana Lee","from_me":false,"kind":"text","text":"hi","media":"","ref":"/x/_chat.txt"}'
echo 'not json'
echo 'watch ended: the sync stopped; run again with --since 1700000000000 to catch up' >&2
exit 1"#,
        );
        let (tx, rx) = mpsc::channel();
        let _watch = tool.watch(Some(5), move |event| tx.send(event).unwrap()).unwrap();
        match rx.recv_timeout(Duration::from_secs(10)).unwrap() {
            Watched::Message(m) => assert!(m.id == "M1" && m.text == "hi" && m.at == 1_700_000_000_000 && !m.from_me),
            other => panic!("{other:?}"),
        }
        match rx.recv_timeout(Duration::from_secs(10)).unwrap() {
            Watched::Ended(why) => assert!(why.starts_with("watch ended: the sync stopped"), "{why}"),
            other => panic!("{other:?}"),
        }
    }

    #[test]
    fn only_programs_on_the_path_are_installed() {
        let _alone = alone();
        let dir = scratch("installed");
        fake(&dir, Messenger::Telegram, "true");
        std::fs::write(dir.join("sigcli"), "not a program").unwrap();
        let found: Vec<Tool> = Messenger::ALL
            .into_iter()
            .filter_map(|m| {
                let program = dir.join(m.tool());
                is_program(&program).then_some(Tool { messenger: m, program })
            })
            .collect();
        assert_eq!(found.len(), 1);
        assert_eq!(found[0].messenger, Messenger::Telegram);
    }
}
