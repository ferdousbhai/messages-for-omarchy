//! The command-line tools the window is drawn from: wacli (WhatsApp), tgcli (Telegram), sigcli (Signal), gmsgcli
//! (Google Messages) and imsgcli (iMessage).
//! Each keeps its messenger's chats in a folder and has the same few commands with the same JSON, which is all that
//! is used here: `chats`, `messages`, `send`, `draft`, `mark-read`, `archive`, `screener`, `watch` and `doctor`. No GTK
//! in this file.
//!
//! What a tool prints is other people's words. It is only ever parsed as JSON and shown as plain text; a chat is
//! named to a command by its ID and its account's folder, each one argument of its own, never through a shell.

use serde::Deserialize;
use serde::de::DeserializeOwned;
use std::ffi::OsStr;
use std::fmt;
use std::io::{BufRead, BufReader, Read, Write};
use std::os::unix::net::UnixStream;
use std::os::unix::process::CommandExt;
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::time::Duration;

/// A messenger, in the order the window lists them.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, PartialOrd, Ord)]
pub enum Messenger {
    WhatsApp,
    Telegram,
    Signal,
    GoogleMessages,
    IMessage,
}

impl Messenger {
    pub const ALL: [Messenger; 5] = [
        Messenger::WhatsApp,
        Messenger::Telegram,
        Messenger::Signal,
        Messenger::GoogleMessages,
        Messenger::IMessage,
    ];

    /// Its tool's command.
    pub fn tool(self) -> &'static str {
        match self {
            Messenger::WhatsApp => "wacli",
            Messenger::Telegram => "tgcli",
            Messenger::Signal => "sigcli",
            Messenger::GoogleMessages => "gmsgcli",
            Messenger::IMessage => "imsgcli",
        }
    }

    /// What its tool's `watch` calls it (`source`), and the word for it in a link to a chat.
    pub fn source(self) -> &'static str {
        match self {
            Messenger::WhatsApp => "whatsapp",
            Messenger::Telegram => "telegram",
            Messenger::Signal => "signal",
            Messenger::GoogleMessages => "google-messages",
            Messenger::IMessage => "imessage",
        }
    }

    /// Its name, which is a brand's and the same in every language.
    pub fn name(self) -> &'static str {
        match self {
            Messenger::WhatsApp => "WhatsApp",
            Messenger::Telegram => "Telegram",
            Messenger::Signal => "Signal",
            Messenger::GoogleMessages => "Google Messages",
            Messenger::IMessage => "iMessage",
        }
    }

    /// Its bookkeeping folder name inside each account directory.
    pub fn meta_dir(self) -> &'static str {
        match self {
            Messenger::WhatsApp => ".wacli",
            Messenger::Telegram => ".tgcli",
            Messenger::Signal => ".sigcli",
            Messenger::GoogleMessages => ".gmsgcli",
            Messenger::IMessage => ".imsgcli",
        }
    }

    /// Whether its tool can block, report and delete. An iPhone keeps these to itself.
    pub fn removes(self) -> bool {
        self != Messenger::IMessage
    }

    /// Whether its tool can archive a chat. The others keep that on the phone.
    pub fn archives(self) -> bool {
        matches!(self, Messenger::WhatsApp | Messenger::Telegram)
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
    /// The draft is not the one shown any more (its error's code is `changed`): another was written in its place,
    /// by the sync or anything else, and nothing was sent or changed.
    Changed(String),
    /// It could not be run, or what it printed could not be read.
    Broken(String),
}

impl fmt::Display for Error {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Error::Old(m) => write!(f, "{} is too old for this window", m.tool()),
            Error::Said(text) | Error::Sent(text) | Error::Changed(text) | Error::Broken(text) => f.write_str(text),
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
    /// The running sync's `.send.sock` for read-only IPC when available; `None` under `MESSAGES_TOOLS_DIR`.
    pub socket: Option<PathBuf>,
}

/// The tools found on `PATH`, in the messengers' order. With `MESSAGES_TOOLS_DIR` set, only that folder is looked
/// in: the QA scripts name the one holding their stand-ins, so that no run of theirs starts a real tool.
pub fn installed() -> Vec<Tool> {
    let custom = std::env::var_os("MESSAGES_TOOLS_DIR");
    let use_socket = custom.is_none();
    let path = custom.or_else(|| std::env::var_os("PATH")).unwrap_or_default();
    Messenger::ALL
        .into_iter()
        .filter_map(|messenger| {
            std::env::split_paths(&path)
                .map(|dir| dir.join(messenger.tool()))
                .find(|program| is_program(program))
                .map(|program| Tool {
                    messenger,
                    program,
                    socket: use_socket.then(|| default_socket(messenger)).flatten(),
                })
        })
        .collect()
}

fn store_dir(messenger: Messenger) -> Option<PathBuf> {
    let env_key = match messenger {
        Messenger::WhatsApp => "WACLI_STORE_DIR",
        Messenger::Telegram => "TGCLI_STORE_DIR",
        Messenger::Signal => "SIGCLI_STORE_DIR",
        Messenger::GoogleMessages => "GMSGCLI_STORE_DIR",
        Messenger::IMessage => "IMSGCLI_STORE_DIR",
    };
    if let Some(dir) = std::env::var_os(env_key).filter(|s| !s.is_empty()) {
        return Some(PathBuf::from(dir));
    }
    if let Some(xdg) = std::env::var_os("XDG_STATE_HOME") {
        let p = PathBuf::from(&xdg);
        if p.is_absolute() {
            return Some(p.join(messenger.tool()));
        }
    }
    let home = PathBuf::from(std::env::var_os("HOME").filter(|s| !s.is_empty())?);
    let xdg_default = home.join(".local/state").join(messenger.tool());
    if messenger == Messenger::WhatsApp {
        let legacy = home.join(".wacli");
        if legacy.exists() && !xdg_default.exists() {
            return Some(legacy);
        }
    }
    Some(xdg_default)
}

fn default_socket(messenger: Messenger) -> Option<PathBuf> {
    Some(store_dir(messenger)?.join(".send.sock"))
}

pub fn archive_dir_path(messenger: Messenger) -> Option<PathBuf> {
    let raw = match messenger {
        Messenger::WhatsApp => std::env::var_os("WACLI_DIR").filter(|s| !s.is_empty()),
        Messenger::Telegram => std::env::var_os("TGCLI_DIR").filter(|s| !s.is_empty()),
        Messenger::Signal => std::env::var_os("SIGCLI_DIR").filter(|s| !s.is_empty()),
        Messenger::GoogleMessages => std::env::var_os("GMSGCLI_DIR").filter(|s| !s.is_empty()),
        Messenger::IMessage => std::env::var_os("IMSGCLI_DIR").filter(|s| !s.is_empty()),
    };
    let path = match raw {
        Some(v) => PathBuf::from(v),
        None => {
            let home = PathBuf::from(std::env::var_os("HOME").filter(|s| !s.is_empty())?);
            home.join(messenger.name())
        }
    };
    if path.is_absolute() {
        Some(path)
    } else {
        Some(std::env::current_dir().ok()?.join(path))
    }
}

fn archive_dir(messenger: Messenger) -> Option<String> {
    archive_dir_path(messenger)?.to_str().map(str::to_owned)
}

fn default_account(messenger: Messenger) -> Option<String> {
    let key = match messenger {
        Messenger::WhatsApp => "WACLI_ACCOUNT",
        Messenger::Telegram => "TGCLI_ACCOUNT",
        Messenger::Signal => "SIGCLI_ACCOUNT",
        Messenger::GoogleMessages => "GMSGCLI_ACCOUNT",
        Messenger::IMessage => "IMSGCLI_ACCOUNT",
    };
    std::env::var(key).ok().filter(|s| !s.is_empty())
}

fn connect_unix(path: &Path) -> std::io::Result<UnixStream> {
    if path.as_os_str().len() <= 104 {
        return UnixStream::connect(path);
    }
    #[cfg(target_os = "linux")]
    if let (Some(parent), Some(name)) = (path.parent(), path.file_name()) {
        use std::os::fd::AsRawFd;
        let dir = std::fs::File::open(parent)?;
        let short = PathBuf::from(format!("/proc/self/fd/{}", dir.as_raw_fd())).join(name);
        let stream = UnixStream::connect(&short);
        drop(dir);
        return stream;
    }
    UnixStream::connect(path)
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

/// What `delete-chat` did beside deleting: whether a group was left first.
#[derive(Clone, Debug, Default, PartialEq, Eq, Deserialize)]
pub struct Deleted {
    #[serde(default)]
    pub left: bool,
}

/// What `report-spam` did: whether the messenger was told it was spam (WhatsApp never is), whether someone was
/// blocked, and whether a group was left. The chat was deleted either way.
#[derive(Clone, Debug, Default, PartialEq, Eq, Deserialize)]
pub struct Reported {
    #[serde(default)]
    pub reported: bool,
    #[serde(default)]
    pub blocked: bool,
    #[serde(default)]
    pub left: bool,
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
    /// Saved Messages (Telegram) or Note to Self (Signal): edits have no time limit there.
    pub self_chat: bool,
    /// Nobody can answer it: an SMS sender that is a name.
    pub read_only: bool,
    /// Its messages take reactions and quotes: not those of a plain text (SMS) chat.
    pub rich: bool,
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
}

#[derive(Deserialize)]
struct ChatRow {
    account: String,
    name: String,
    id: Option<String>,
    #[serde(default)]
    kind: String,
    /// The text tools' alone.
    rcs: Option<bool>,
    #[serde(default)]
    read_only: bool,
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
    pub account: String,
    pub id: String,
    /// The chat's ID.
    pub thread: String,
    /// Unix milliseconds.
    pub at: i64,
    #[serde(default)]
    pub from: String,
    #[serde(default)]
    pub from_me: bool,
    /// text, media, system, edit, react or delete.
    #[serde(default)]
    pub kind: String,
    #[serde(default)]
    pub text: String,
    /// The attachment's path, or empty.
    #[serde(default)]
    pub media: String,
    /// Whether the message was edited after sending.
    #[serde(default)]
    pub edited: bool,
    /// Its reactions as the chat's file has them (WhatsApp keeps none); a `react` names its message's new ones.
    #[serde(default)]
    pub reactions: Vec<Reaction>,
    /// The message this message replies to, where the chat's file holds it (Telegram and Signal; omitted on WhatsApp).
    #[serde(default)]
    pub quote: Option<Quote>,
}

/// The message a reply answers, as saved in the chat's file (Telegram and Signal).
#[derive(Clone, Debug, Default, PartialEq, Eq, Deserialize)]
pub struct Quote {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub from: String,
    #[serde(default)]
    pub from_me: bool,
    #[serde(default)]
    pub text: String,
    #[serde(default)]
    pub file: String,
}

/// One emoji on a message: how many chose it, and who, as far as the chat's file names them.
#[derive(Clone, Debug, Default, PartialEq, Eq, Deserialize)]
pub struct Reaction {
    pub emoji: String,
    #[serde(default)]
    pub count: u32,
    /// Their names; fewer than `count` where the messenger does not say who.
    #[serde(default)]
    pub from: Vec<String>,
    /// You are among them.
    #[serde(default)]
    pub mine: bool,
}

/// A message that waits in a chat to be read, changed and sent, as `draft list --json` gives it: written by an
/// assistant through the tool, in the app, or (Telegram) on another device of the account.
#[derive(Clone, Debug, Default, PartialEq, Eq, Deserialize)]
pub struct Draft {
    /// What names it to the tool's `draft` commands.
    pub id: String,
    pub account: String,
    /// The chat's ID (or unsaved recipient target).
    pub chat: String,
    /// The chat's name or recipient label when the draft was written.
    #[serde(default)]
    pub name: String,
    /// The message, or the file's caption.
    #[serde(default)]
    pub text: String,
    /// The file it sends, or empty.
    #[serde(default)]
    pub file: String,
    /// The message ID this draft replies to (quotes), or empty.
    #[serde(default)]
    pub reply_to: String,
    /// When the draft was last written, in unix milliseconds.
    #[serde(default)]
    pub at: i64,
    /// Whether the draft is synced to the messenger too (Telegram text drafts).
    #[serde(default)]
    pub cloud: bool,
    /// Its revision: what `draft edit` and `draft send` take as `--rev`, so that they act on this draft and on no
    /// other written in its place since it was listed.
    #[serde(default)]
    pub rev: String,
}

/// How one account stands, from `doctor --json`.
#[derive(Clone, Debug, Default, PartialEq, Eq, Deserialize)]
pub struct Account {
    #[serde(default, rename = "account")]
    pub name: String,
    #[serde(default)]
    pub linked: bool,
    #[serde(default)]
    pub connected: bool,
    #[serde(default)]
    pub problems: Vec<String>,
}

/// How a tool stands, from `doctor --json`.
#[derive(Clone, Debug, Default, PartialEq, Eq, Deserialize)]
pub struct Standing {
    #[serde(default)]
    pub sync_running: bool,
    #[serde(default)]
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
/// `{"ok":false,"error":{"code","kind","message","hint"}}`.
#[derive(Deserialize)]
struct Envelope<T> {
    #[serde(default)]
    ok: bool,
    data: Option<T>,
    error: Option<serde_json::Value>,
}

#[derive(Deserialize)]
struct RpcResponse<T> {
    result: Option<T>,
    #[serde(default)]
    error: String,
    #[serde(default)]
    code: String,
}

/// The variable that names the file Ghost reads what an answer was drawn from (its CONTRACTS.md, "Sources"): the
/// tools say there which chats a command showed. No tool this app runs for itself
/// is told: what the window lists is shown to nobody's question, and what `messages` lists it says itself.
const SOURCES: &str = "GHOST_SOURCES";

/// The last line of what a tool printed that says something.
fn last_line(text: &str) -> &str {
    text.lines()
        .rev()
        .find(|line| !line.trim().is_empty())
        .unwrap_or_default()
}

impl Tool {
    /// The tool as a command to run for this app: nothing to read, and not told of [`SOURCES`].
    fn command(&self) -> Command {
        let mut command = Command::new(&self.program);
        command.stdin(Stdio::null()).env_remove(SOURCES);
        command
    }

    /// Runs the tool with `args` and `--json`: whether it succeeded, and its answer. An answer is one line on
    /// stdout; a failure is one on stderr, after whatever the tool logged before it. When `args` contains `--`,
    /// `--json` goes before it so positional arguments starting with `-` are never parsed as flags.
    fn output<S: AsRef<OsStr>>(&self, args: &[S]) -> std::io::Result<(bool, String)> {
        let mut command = self.command();
        if let Some(pos) = args.iter().position(|a| a.as_ref() == OsStr::new("--")) {
            command.args(&args[..pos]).arg("--json").args(&args[pos..]);
        } else {
            command.args(args).arg("--json");
        }
        let output = command.output()?;
        let ok = output.status.success();
        let printed = if ok { &output.stdout } else { &output.stderr };
        Ok((ok, last_line(&String::from_utf8_lossy(printed)).to_string()))
    }

    /// Runs the tool with `args` and `--json` and reads what it answers.
    fn run<T: DeserializeOwned>(&self, args: &[&str]) -> Result<T, Error> {
        self.run_os(args)
    }

    fn run_os<T: DeserializeOwned, S: AsRef<OsStr>>(&self, args: &[S]) -> Result<T, Error> {
        let (ok, last) = self
            .output(args)
            .map_err(|e| Error::Broken(format!("{}: {e}", self.messenger.tool())))?;
        let last = last.as_str();
        match serde_json::from_str::<Envelope<T>>(last) {
            Ok(Envelope {
                ok: true,
                data: Some(data),
                ..
            }) if ok => Ok(data),
            Ok(Envelope { error: Some(error), .. }) => {
                let message = error.get("message").and_then(|m| m.as_str()).unwrap_or(last);
                match error.get("code").and_then(|c| c.as_str()) {
                    Some("sent") => return Err(Error::Sent(message.trim().to_string())),
                    Some("changed") => return Err(Error::Changed(message.trim().to_string())),
                    _ => {}
                }
                Err(self.said(message))
            }
            _ if ok => Err(Error::Broken(format!(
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

    /// Sends a read-only JSON request over the running sync's `.send.sock` when available.
    /// Returns `None` when no sync is listening, or it serves a different archive folder, so the
    /// caller runs the CLI. A sync that is there and gives no answer is an error.
    fn try_rpc<T: DeserializeOwned>(&self, req: &serde_json::Value) -> Option<Result<T, Error>> {
        let path = self.socket.as_deref()?;
        let mut stream = connect_unix(path).ok()?;
        let timeout = Some(Duration::from_secs(15));
        let _ = stream.set_read_timeout(timeout);
        let _ = stream.set_write_timeout(timeout);
        let broken = |why: String| {
            Some(Err(Error::Broken(format!(
                "{}: the running sync did not answer ({why}); restart it",
                self.messenger.tool()
            ))))
        };
        let line = format!("{req}\n");
        // Never half-close (Shutdown::Write): Go's delegate.Receive cancels the request context
        // as soon as it sees client EOF.
        let mut reply = String::new();
        if let Err(e) = stream
            .write_all(line.as_bytes())
            .and_then(|()| BufReader::new(stream).read_line(&mut reply))
        {
            return broken(e.to_string());
        }
        let resp: RpcResponse<T> = match serde_json::from_str(&reply) {
            Ok(resp) => resp,
            Err(e) => return broken(e.to_string()),
        };
        if !resp.error.is_empty() {
            if resp.code == "dir_mismatch" {
                return None;
            }
            return Some(Err(match resp.code.as_str() {
                "sent" => Error::Sent(resp.error.trim().to_string()),
                "changed" => Error::Changed(resp.error.trim().to_string()),
                _ => self.said(&resp.error),
            }));
        }
        match resp.result {
            Some(result) => Some(Ok(result)),
            None => broken("no result".into()),
        }
    }

    /// Every saved chat of every account.
    pub fn chats(&self) -> Result<Vec<Chat>, Error> {
        let mut req = serde_json::json!({ "op": "chats" });
        if let Some(dir) = archive_dir(self.messenger) {
            req["dir"] = serde_json::Value::String(dir);
        }
        if let Some(account) = default_account(self.messenger) {
            req["account"] = serde_json::Value::String(account);
        }
        let rows: Vec<ChatRow> = match self.try_rpc(&req) {
            Some(res) => res?,
            None => self.run(&["chats", "--limit", "0"])?,
        };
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
                    self_chat: matches!(row.kind.as_str(), "saved_messages" | "self"),
                    read_only: row.read_only,
                    rich: row.rcs.unwrap_or(true),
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
        let mut req = serde_json::json!({
            "op": "messages",
            "account": account,
            "chat": chat,
            "limit": limit,
        });
        if let Some(before) = before {
            req["before"] = serde_json::json!(before);
        }
        if let Some(dir) = archive_dir(self.messenger) {
            req["dir"] = serde_json::Value::String(dir);
        }
        if let Some(res) = self.try_rpc(&req) {
            return res;
        }
        let (limit, before) = (limit.to_string(), before.map(|at| at.to_string()));
        let mut args = vec!["messages", "--account", account, "--chat", chat, "--limit", &limit];
        if let Some(before) = &before {
            args.extend(["--before", before]);
        }
        self.run(&args)
    }

    pub fn send_text(&self, account: &str, to: &str, text: &str, reply_to: Option<&str>) -> Result<Sent, Error> {
        let mut args = vec!["send", "text", "--account", account, "--to", to, "--message", text];
        if let Some(id) = reply_to.filter(|id| !id.is_empty()) {
            args.extend(["--reply-to", id]);
        }
        self.run::<SentRow>(&args).map(Sent::from)
    }

    pub fn send_file(
        &self,
        account: &str,
        to: &str,
        file: &Path,
        caption: &str,
        reply_to: Option<&str>,
    ) -> Result<Sent, Error> {
        let mut args: Vec<&OsStr> = vec![
            OsStr::new("send"),
            OsStr::new("file"),
            OsStr::new("--account"),
            OsStr::new(account),
            OsStr::new("--to"),
            OsStr::new(to),
            OsStr::new("--file"),
            file.as_os_str(),
        ];
        if !caption.is_empty() {
            args.extend([OsStr::new("--caption"), OsStr::new(caption)]);
        }
        if let Some(id) = reply_to.filter(|id| !id.is_empty()) {
            args.extend([OsStr::new("--reply-to"), OsStr::new(id)]);
        }
        self.run_os::<SentRow, _>(&args).map(Sent::from)
    }

    /// Changes the text of a sent message for everyone in the chat.
    pub fn edit(&self, account: &str, chat: &str, id: &str, text: &str) -> Result<(), Error> {
        self.run::<serde_json::Value>(&[
            "edit",
            "--account",
            account,
            "--chat",
            chat,
            "--id",
            id,
            "--message",
            text,
        ])
        .map(drop)
    }

    /// Puts `emoji` on a message for everyone in the chat, in place of any reaction of yours there, or with `None`
    /// takes yours away.
    pub fn react(&self, account: &str, chat: &str, id: &str, emoji: Option<&str>) -> Result<(), Error> {
        let mut args = vec!["react", "--account", account, "--chat", chat, "--id", id];
        match emoji {
            Some(emoji) => args.extend(["--emoji", emoji]),
            None => args.push("--remove"),
        }
        self.run::<serde_json::Value>(&args).map(drop)
    }

    /// Every draft of every account.
    pub fn drafts(&self) -> Result<Vec<Draft>, Error> {
        let mut req = serde_json::json!({ "op": "drafts" });
        if let Some(dir) = archive_dir(self.messenger) {
            req["dir"] = serde_json::Value::String(dir);
        }
        if let Some(account) = default_account(self.messenger) {
            req["account"] = serde_json::Value::String(account);
        }
        if let Some(res) = self.try_rpc(&req) {
            return res;
        }
        self.run(&["draft", "list"])
    }

    /// Creates or replaces a text draft for `to` (a saved chat ID/name, or an unsaved WhatsApp/Telegram recipient).
    pub fn draft_create(&self, account: &str, to: &str, text: &str, reply_to: Option<&str>) -> Result<Draft, Error> {
        let mut args = vec!["draft", "create"];
        if !account.is_empty() {
            args.extend(["--account", account]);
        }
        args.extend(["--to", to, "--message", text]);
        if let Some(id) = reply_to.filter(|id| !id.is_empty()) {
            args.extend(["--reply-to", id]);
        }
        self.run(&args)
    }

    /// Updates `draft`'s text (or caption) and/or reply target by its revision, returning the updated draft.
    pub fn draft_edit(&self, draft: &Draft, text: Option<&str>, reply_to: Option<&str>) -> Result<Draft, Error> {
        if draft.rev.is_empty() {
            return Err(Error::Old(self.messenger));
        }
        let mut args = vec!["draft", "edit", "--rev", &draft.rev];
        if let Some(text) = text {
            args.extend(["--message", text]);
        }
        if let Some(reply_to) = reply_to {
            args.extend(["--reply-to", reply_to]);
        }
        args.extend(["--", &draft.id]);
        let edited: Draft = self.run(&args)?;
        if edited.rev.is_empty() {
            return Err(Error::Old(self.messenger));
        }
        Ok(edited)
    }

    /// Sends `draft` as it was listed, with `text` and/or `reply_to` in place of its own where given, and the draft is
    /// gone. Both steps go by its revision: the changes are written to that draft and no other, and the send takes the
    /// revision that wrote them, so a draft written anew in between (by the sync, the phone, an assistant) is neither
    /// changed nor sent ([`Error::Changed`]). One that could not be sent stays a draft, with the updates it was given
    /// (and its updated revision returned beside the error when the edit succeeded before the send failed).
    /// [`Error::Sent`] is of one that went out all the same. A draft listed without a revision is from a tool older
    /// than this window, which is not asked to send it.
    pub fn draft_send(
        &self,
        draft: &Draft,
        text: Option<&str>,
        reply_to: Option<&str>,
    ) -> Result<Sent, (Error, Option<Box<Draft>>)> {
        if draft.rev.is_empty() {
            return Err((Error::Old(self.messenger), None));
        }
        let mut rev = draft.rev.clone();
        let mut updated = None;
        if text.is_some() || reply_to.is_some() {
            let edited = self.draft_edit(draft, text, reply_to).map_err(|e| (e, None))?;
            rev = edited.rev.clone();
            updated = Some(Box::new(edited));
        }
        self.run::<SentRow>(&["draft", "send", "--rev", &rev, "--", &draft.id])
            .map(Sent::from)
            .map_err(|e| (e, updated))
    }

    /// Deletes a draft; nothing is sent.
    pub fn draft_delete(&self, id: &str) -> Result<(), Error> {
        self.run::<serde_json::Value>(&["draft", "delete", "--", id]).map(drop)
    }

    /// Tells the messenger the chat was read, as opening it on a phone does.
    pub fn mark_read(&self, account: &str, chat: &str) -> Result<(), Error> {
        self.run::<serde_json::Value>(&["mark-read", "--account", account, "--chat", chat])
            .map(drop)
    }

    /// Moves a chat into the messenger's archive, or out of it, as doing so on a phone does.
    pub fn archive(&self, account: &str, chat: &str, archived: bool) -> Result<(), Error> {
        let mut args = vec!["archive", "--account", account, "--chat", chat];
        if !archived {
            args.push("--undo");
        }
        self.run::<serde_json::Value>(&args).map(drop)
    }

    /// Deletes a chat as a phone does, on the phone and every other device too, and its saved copy here: a group is
    /// left first.
    pub fn delete_chat(&self, account: &str, chat: &str) -> Result<Deleted, Error> {
        self.run(&["delete-chat", "--account", account, "--chat", chat])
    }

    /// Reports a chat as spam where its messenger can be told, blocks who it is with, and deletes it as
    /// [`delete_chat`](Self::delete_chat) does.
    pub fn report_spam(&self, account: &str, chat: &str) -> Result<Reported, Error> {
        self.run(&["report-spam", "--account", account, "--chat", chat])
    }

    /// Decides a chat in the Screener: `approve`, `refuse` or `block`.
    pub fn screener(&self, decision: &str, account: &str, chat: &str) -> Result<(), Error> {
        self.run::<serde_json::Value>(&["screener", decision, "--account", account, "--", chat])
            .map(drop)
    }

    pub fn doctor(&self) -> Result<Standing, Error> {
        self.run(&["doctor"])
    }

    /// Follows the tool's running sync: `on` is called, on a thread of the watch's own, with each message as it is
    /// saved (your own too), and once with why the stream ended (no sync is running, or it stopped). With `since`
    /// (unix ms) the messages saved since then come first. Dropping the [`Watch`] ends it.
    pub fn watch(&self, since: Option<i64>, on: impl Fn(Watched) + Send + 'static) -> Result<Watch, Error> {
        let mut command = self.command();
        command.args(["watch", "--include-mine"]);
        if let Some(since) = since {
            command.args(["--since", &since.to_string()]);
        }
        // A window that ends without dropping its watches (a SIGTERM, a crash) would leave each command waiting for
        // its next message to find no one reading. The kernel ends it with the thread that started it instead: the
        // main thread here (the UI starts every watch), which lives as long as the app.
        let app = std::process::id() as libc::pid_t;
        // SAFETY: between fork and exec this calls only prctl, getppid and _exit, which are async-signal-safe.
        unsafe {
            command.pre_exec(move || {
                if libc::prctl(libc::PR_SET_PDEATHSIG, libc::SIGTERM) == -1 {
                    return Err(std::io::Error::last_os_error());
                }
                // The app may have ended before the signal was asked for.
                if libc::getppid() != app {
                    libc::_exit(0);
                }
                Ok(())
            });
        }
        let mut child = command
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .spawn()
            .map_err(|e| Error::Broken(format!("{}: {e}", self.messenger.tool())))?;
        let (stdout, stderr) = (child.stdout.take(), child.stderr.take());
        // Drain stderr concurrently so a verbose watch cannot block on a full stderr pipe.
        let stderr_tail = stderr.map(|mut stderr| {
            std::thread::spawn(move || {
                let mut tail = Vec::new();
                let mut buf = [0u8; 4096];
                while let Ok(n) = stderr.read(&mut buf) {
                    if n == 0 {
                        break;
                    }
                    tail.extend_from_slice(&buf[..n]);
                    if tail.len() > 16_384 {
                        let keep = tail.len() - 8_192;
                        tail.drain(..keep);
                    }
                }
                String::from_utf8_lossy(&tail).into_owned()
            })
        });
        std::thread::spawn(move || {
            if let Some(out) = stdout {
                let mut reader = BufReader::new(out);
                let mut buf = Vec::new();
                loop {
                    buf.clear();
                    match reader.read_until(b'\n', &mut buf) {
                        Ok(0) | Err(_) => break,
                        Ok(_) => match serde_json::from_str::<Message>(&String::from_utf8_lossy(&buf)) {
                            Ok(message) => on(Watched::Message(Box::new(message))),
                            // Dropping the pipe ends the command too.
                            Err(e) => {
                                on(Watched::Unreadable(e.to_string()));
                                return;
                            }
                        },
                    }
                }
            }
            let said = stderr_tail.and_then(|handle| handle.join().ok()).unwrap_or_default();
            on(Watched::Ended(last_line(&said).trim().to_string()));
        });
        Ok(Watch(Some(child)))
    }
}

/// What a watch hands over.
#[derive(Debug)]
pub enum Watched {
    Message(Box<Message>),
    /// A line that is no message; nothing after it is handed over.
    Unreadable(String),
    /// The stream ended, with the tool's last words.
    Ended(String),
}

/// A running `watch`; dropping it stops the command.
pub struct Watch(Option<Child>);

impl Drop for Watch {
    fn drop(&mut self) {
        let Some(mut child) = self.0.take() else { return };
        let _ = child.kill();
        if matches!(child.try_wait(), Ok(None)) {
            std::thread::spawn(move || {
                let _ = child.wait();
            });
        }
    }
}

/// An RFC 3339 time as the tools print one (`2026-11-30T09:18:51+08:00`, `…Z`, with or without fractions) in unix
/// seconds; 0 for Go's zero time and for anything else.
fn unix_seconds(text: &str) -> i64 {
    let Some((date, rest)) = text.split_once('T') else {
        return 0;
    };
    let mut ymd = date.split('-').map(|part| part.parse::<i64>().ok());
    let (Some(Some(year)), Some(Some(month)), Some(Some(day))) = (ymd.next(), ymd.next(), ymd.next()) else {
        return 0;
    };
    if !(1970..=9999).contains(&year) || !(1..=12).contains(&month) || !(1..=31).contains(&day) {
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
    if !(0..=23).contains(&hour) || !(0..=59).contains(&minute) || !(0..=60).contains(&second) {
        return 0;
    }
    let offset = match zone.split_at_checked(1) {
        Some((sign @ ("+" | "-"), hm)) => {
            let mut parts = hm.split(':').map(|part| part.parse::<i64>().ok());
            let (Some(Some(oh)), Some(Some(om))) = (parts.next(), parts.next()) else {
                return 0;
            };
            if !(0..=23).contains(&oh) || !(0..=59).contains(&om) {
                return 0;
            }
            let seconds = oh * 3600 + om * 60;
            if sign == "-" { -seconds } else { seconds }
        }
        Some(("Z", "")) | None => 0,
        _ => return 0,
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
        Tool {
            messenger,
            program,
            socket: None,
        }
    }

    struct ScratchDir(PathBuf);

    impl std::ops::Deref for ScratchDir {
        type Target = Path;
        fn deref(&self) -> &Path {
            &self.0
        }
    }

    impl Drop for ScratchDir {
        fn drop(&mut self) {
            let _ = std::fs::remove_dir_all(&self.0);
        }
    }

    fn scratch(name: &str) -> ScratchDir {
        let dir = std::env::temp_dir().join(format!("messages-tools-{name}-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        ScratchDir(dir)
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
        // Untrusted extreme/malformed values never overflow.
        assert_eq!(unix_seconds("9999999999999999-01-01T00:00:00Z"), 0);
        assert_eq!(unix_seconds("2023-11-14T25:00:00Z"), 0);
        assert_eq!(unix_seconds("2023-11-14T12:00:00+9999999999999999:00"), 0);
    }

    #[test]
    fn chats_are_read_as_the_tools_print_them() {
        let _alone = alone();
        let dir = scratch("chats");
        let tool = fake(
            &dir,
            Messenger::Telegram,
            r#"[ "$1" = chats ] && [ "$2" = --limit ] && [ "$3" = 0 ] && [ "$4" = --json ] || exit 9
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
                self_chat: false,
                read_only: false,
                rich: true,
                last: 1_700_000_000,
                unread: true,
                muted: true,
                archived: false,
                screen: Screen::Waiting,
                last_from: "Dana Lee".into(),
                last_from_me: false,
                last_kind: "text".into(),
                last_text: "<b>hi</b>".into(),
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
            tool.send_text("Home", "1", "hi", None),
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
            .send_text("My $HOME", "it's; rm -rf ~", "hello `id` \"you\"", None)
            .unwrap();
        assert_eq!(sent, Sent::default());
        let args = std::fs::read_to_string(&seen).unwrap();
        assert_eq!(
            args,
            "[send]\n[text]\n[--account]\n[My $HOME]\n[--to]\n[it's; rm -rf ~]\n[--message]\n[hello `id` \"you\"]\n[--json]\n"
        );
        std::fs::remove_file(&seen).unwrap();
        tool.send_text("Home", "1", "quoting", Some("MSG-9")).unwrap();
        assert_eq!(
            std::fs::read_to_string(&seen).unwrap(),
            "[send]\n[text]\n[--account]\n[Home]\n[--to]\n[1]\n[--message]\n[quoting]\n[--reply-to]\n[MSG-9]\n[--json]\n"
        );
        std::fs::remove_file(&seen).unwrap();
        tool.screener("refuse", "Home", "--help").unwrap();
        tool.messages("Home", "chat9", Some(1_700_000_000_000), 50).unwrap_err(); // `{}` is not a list
        let args = std::fs::read_to_string(&seen).unwrap();
        assert!(
            args.starts_with("[screener]\n[refuse]\n[--account]\n[Home]\n[--json]\n[--]\n[--help]\n"),
            "{args}"
        );
        assert!(
            args.contains("[--chat]\n[chat9]\n[--limit]\n[50]\n[--before]\n[1700000000000]\n"),
            "{args}"
        );
    }

    #[test]
    fn a_chat_is_deleted_or_reported_by_its_account_and_id() {
        let _alone = alone();
        let dir = scratch("deleted");
        let seen = dir.join("args");
        let answer = |data: &str| {
            format!(
                r#"for a in "$@"; do printf '%s\n' "[$a]" >> '{}'; done; echo '{{"ok":true,"data":{data},"summary":"","breadcrumbs":[]}}'"#,
                seen.display()
            )
        };
        let tool = fake(
            &dir,
            Messenger::Telegram,
            &answer(r#"{"chat":"chat9","deleted":true,"left":true}"#),
        );
        assert_eq!(tool.delete_chat("My Home", "--chat").unwrap(), Deleted { left: true });
        let tool = fake(
            &dir,
            Messenger::Telegram,
            &answer(r#"{"chat":"user7","reported":true,"blocked":true,"deleted":true,"left":false}"#),
        );
        assert_eq!(
            tool.report_spam("Home", "user7").unwrap(),
            Reported {
                reported: true,
                blocked: true,
                left: false
            }
        );
        assert_eq!(
            std::fs::read_to_string(&seen).unwrap(),
            "[delete-chat]\n[--account]\n[My Home]\n[--chat]\n[--chat]\n[--json]\n\
             [report-spam]\n[--account]\n[Home]\n[--chat]\n[user7]\n[--json]\n"
        );
        // A tool from before the commands says so, and the app says the tool is older than it.
        let old = fake(
            &dir,
            Messenger::Signal,
            r#"echo 'Error: unknown command "delete-chat" for "sigcli"' >&2; exit 1"#,
        );
        assert_eq!(old.delete_chat("Home", "3"), Err(Error::Old(Messenger::Signal)));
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
            whatsapp.send_text("Home", "1", "hi", None),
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
            telegram.send_text("Home", "Dana Lee", "hi", None),
            Ok(Sent {
                chat: "user7".into(),
                warning: None
            })
        );
    }

    /// A draft as `draft list` gives it, with a revision.
    fn listed(id: &str) -> Draft {
        Draft {
            id: id.into(),
            rev: "0123456789abcdef".into(),
            ..Draft::default()
        }
    }

    #[test]
    fn a_draft_that_went_out_and_then_failed_is_told_from_one_that_did_not_go() {
        let _alone = alone();
        let dir = scratch("draft-sent");
        let tool = fake(
            &dir,
            Messenger::Telegram,
            r#"for last in "$@"; do :; done
case "$last" in
Home/user7) echo '{"ok":false,"error":{"code":"sent","kind":"other","message":"sent, and no longer a draft: sent as message 5, but not saved: disk full","hint":"the message went out: do not send it again"}}' >&2 ;;
Home/user9) echo '{"ok":false,"error":{"code":"changed","kind":"other","message":"not sent: the draft Home/user9 changed since it was read","hint":"read it again"}}' >&2 ;;
*) echo '{"ok":false,"error":{"code":"error","kind":"other","message":"not sent, and still a draft: not connected to Telegram"}}' >&2 ;;
esac
exit 1"#,
        );
        assert_eq!(
            tool.draft_send(&listed("Home/user7"), None, None).map_err(|(e, _)| e),
            Err(Error::Sent(
                "sent, and no longer a draft: sent as message 5, but not saved: disk full".into()
            ))
        );
        assert_eq!(
            tool.draft_send(&listed("Home/user8"), None, None).map_err(|(e, _)| e),
            Err(Error::Said(
                "not sent, and still a draft: not connected to Telegram".into()
            ))
        );
        // Another draft is the chat's by now: told apart, so that the window shows it before it is sent.
        assert_eq!(
            tool.draft_send(&listed("Home/user9"), Some("Lunch at two?"), None)
                .map_err(|(e, _)| e),
            Err(Error::Changed(
                "not sent: the draft Home/user9 changed since it was read".into()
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
list) echo '{{"ok":true,"data":[{{"id":"Home/user7","account":"Home","chat":"user7","name":"Dana Lee","text":"Lunch at one?","file":"","at":1700000000000,"cloud":true,"rev":"aaaa"}},{{"id":"Home/chat9","account":"Home","chat":"chat9","name":"Book club","text":"","file":"/x/minutes.pdf","at":1,"cloud":false,"rev":"bbbb"}}],"summary":"","breadcrumbs":[]}}' ;;
edit) echo '{{"ok":true,"data":{{"id":"Home/user7","account":"Home","chat":"user7","name":"Dana Lee","text":"Lunch at two?","file":"","at":1700000000001,"cloud":true,"rev":"cccc","replaced":true}},"summary":"","breadcrumbs":[]}}' ;;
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
                name: "Dana Lee".into(),
                text: "Lunch at one?".into(),
                file: String::new(),
                reply_to: String::new(),
                at: 1_700_000_000_000,
                cloud: true,
                rev: "aaaa".into(),
            }
        );
        assert_eq!(drafts[1].file, "/x/minutes.pdf");
        // As it was listed, and with what was changed in the message box written into that draft first: the send
        // takes the revision the edit wrote.
        assert_eq!(tool.draft_send(&drafts[0], None, None).unwrap().chat, "user7");
        tool.draft_send(&drafts[0], Some("Lunch at two?"), None).unwrap();
        tool.draft_delete("Home/chat9").unwrap();
        // A draft listed without a revision is from an older tool, which is not asked to send it.
        assert_eq!(
            tool.draft_send(
                &Draft {
                    rev: String::new(),
                    ..drafts[0].clone()
                },
                None,
                None
            )
            .map_err(|(e, _)| e),
            Err(Error::Old(Messenger::Telegram))
        );
        assert_eq!(
            std::fs::read_to_string(&seen).unwrap(),
            "draft list --json\ndraft send --rev aaaa --json -- Home/user7\n\
             draft edit --rev aaaa --message Lunch at two? --json -- Home/user7\n\
             draft send --rev cccc --json -- Home/user7\ndraft delete --json -- Home/chat9\n"
        );
        // Creating a draft passes --account, --to, --message and optional --reply-to (omitting --account when empty).
        let create_seen = dir.join("create-seen");
        let creator = fake(
            &dir,
            Messenger::WhatsApp,
            &format!(
                r#"printf '%s\n' "$*" >> '{}'
echo '{{"ok":true,"data":{{"id":"Home/655550199@s.whatsapp.net","account":"Home","chat":"655550199@s.whatsapp.net","name":"+655550199","text":"Hello","file":"","reply_to":"MSG1","at":1700000000002,"cloud":false,"rev":"dddd","replaced":false}},"summary":"","breadcrumbs":[]}}'"#,
                create_seen.display()
            ),
        );
        let created = creator
            .draft_create("Home", "+655550199", "Hello", Some("MSG1"))
            .unwrap();
        assert_eq!(created.id, "Home/655550199@s.whatsapp.net");
        assert_eq!(created.name, "+655550199");
        assert_eq!(created.reply_to, "MSG1");
        assert_eq!(created.at, 1_700_000_000_002);
        let _ = creator.draft_create("", "+655550199", "Hello", None).unwrap();
        assert_eq!(
            std::fs::read_to_string(&create_seen).unwrap(),
            "draft create --account Home --to +655550199 --message Hello --reply-to MSG1 --json\n\
             draft create --to +655550199 --message Hello --json\n"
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
        let tool = fake(&dir, Messenger::WhatsApp, "echo 'not json'");
        let (tx, rx) = mpsc::channel();
        let _watch = tool.watch(None, move |event| tx.send(event).unwrap()).unwrap();
        let first = rx.recv_timeout(Duration::from_secs(10)).unwrap();
        assert!(matches!(first, Watched::Unreadable(_)), "{first:?}");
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
                is_program(&program).then_some(Tool {
                    messenger: m,
                    program,
                    socket: None,
                })
            })
            .collect();
        assert_eq!(found.len(), 1);
        assert_eq!(found[0].messenger, Messenger::Telegram);
    }

    #[test]
    fn archive_passes_undo_when_unarchiving() {
        let _alone = alone();
        let dir = scratch("archive");
        let tool = fake(
            &dir,
            Messenger::WhatsApp,
            r#"case "$*" in
"archive --account Home --chat 1 --json"|"archive --account Home --chat 1 --undo --json") ;;
*) exit 9 ;;
esac
echo '{"ok":true,"data":{"chat":"1","archived":true},"summary":"","breadcrumbs":[]}'"#,
        );
        tool.archive("Home", "1", true).unwrap();
        tool.archive("Home", "1", false).unwrap();
    }

    #[test]
    fn react_passes_the_emoji_or_remove_as_arguments() {
        let _alone = alone();
        let dir = scratch("react");
        let tool = fake(
            &dir,
            Messenger::WhatsApp,
            r#"case "$*" in
"react --account Home --chat user7 --id 42 --emoji 👍 --json"|"react --account Home --chat user7 --id 42 --remove --json") ;;
*) exit 9 ;;
esac
echo '{"ok":true,"data":{"chat":"user7","id":"42","emoji":""},"summary":"","breadcrumbs":[]}'"#,
        );
        tool.react("Home", "user7", "42", Some("👍")).unwrap();
        tool.react("Home", "user7", "42", None).unwrap();
    }

    #[test]
    fn edit_passes_chat_id_and_text_as_arguments() {
        let _alone = alone();
        let dir = scratch("edit");
        let tool = fake(
            &dir,
            Messenger::Telegram,
            r#"[ "$1 $2 $3 $4 $5 $6 $7 $8 $9 ${10}" = "edit --account Home --chat user7 --id 42 --message fixed --json" ] || exit 9
echo '{"ok":true,"data":{"chat":"user7","id":"42","edited":true},"summary":"edited 42 in user7","breadcrumbs":[]}'"#,
        );
        tool.edit("Home", "user7", "42", "fixed").unwrap();
    }

    fn bind_unix(path: &Path) -> std::os::unix::net::UnixListener {
        if path.as_os_str().len() <= 104 {
            return std::os::unix::net::UnixListener::bind(path).unwrap();
        }
        #[cfg(target_os = "linux")]
        {
            use std::os::fd::AsRawFd;
            let parent = std::fs::File::open(path.parent().unwrap()).unwrap();
            let short = PathBuf::from(format!("/proc/self/fd/{}", parent.as_raw_fd())).join(path.file_name().unwrap());
            let listener = std::os::unix::net::UnixListener::bind(&short).unwrap();
            drop(parent);
            listener
        }
        #[cfg(not(target_os = "linux"))]
        std::os::unix::net::UnixListener::bind(path).unwrap()
    }

    fn serve_once(
        sock: &Path,
        count: usize,
        reply: impl Fn(serde_json::Value) -> String + Send + 'static,
    ) -> std::thread::JoinHandle<()> {
        let listener = bind_unix(sock);
        std::thread::spawn(move || {
            for _ in 0..count {
                let (mut stream, _) = listener.accept().unwrap();
                let mut line = String::new();
                BufReader::new(&stream).read_line(&mut line).unwrap();
                let req: serde_json::Value = serde_json::from_str(&line).unwrap();
                let resp = reply(req);
                stream.write_all(resp.as_bytes()).unwrap();
                stream.write_all(b"\n").unwrap();
                stream.flush().unwrap();
            }
        })
    }

    #[test]
    fn read_rpcs_use_socket_without_spawning_cli() {
        let _alone = alone();
        let dir = scratch("rpc-fast");
        let sock = dir.join(".send.sock");
        // CLI fails if ever spawned.
        let mut tool = fake(&dir, Messenger::WhatsApp, "echo cli-should-not-run >&2; exit 9");
        tool.socket = Some(sock.clone());

        let server = serve_once(&sock, 4, |req| {
            match req["op"].as_str().unwrap_or("") {
            "chats" => r#"{"result":[{"account":"Home","name":"Dana","id":"1@s.whatsapp.net","kind":"dm","last":"2023-11-14T22:13:20Z","unread":true,"muted":false,"archived":false,"screen":"in","last_from":"Dana","last_from_me":false,"last_kind":"text","last_text":"hey"}]}"#.into(),
            "messages" => {
                assert_eq!(req["account"], "Home");
                assert_eq!(req["chat"], "1@s.whatsapp.net");
                assert_eq!(req["limit"], 25);
                assert_eq!(req["before"], 1_700_000_000_000i64);
                r#"{"result":[{"source":"whatsapp","account":"Home","id":"M1","thread":"1@s.whatsapp.net","at":1700000000000,"from":"Dana","from_me":false,"kind":"text","text":"hey","media":""}]}"#.into()
            }
            "drafts" => r#"{"result":[]}"#.into(),
            other => format!(r#"{{"error":"unexpected op {other}"}}"#),
        }
        });

        let chats = tool.chats().unwrap();
        assert_eq!(chats.len(), 1);
        assert_eq!(chats[0].name, "Dana");
        assert!(chats[0].unread);

        let msgs = tool
            .messages("Home", "1@s.whatsapp.net", Some(1_700_000_000_000), 25)
            .unwrap();
        assert_eq!(msgs.len(), 1);
        assert_eq!(msgs[0].id, "M1");
        assert_eq!(msgs[0].text, "hey");

        let drafts = tool.drafts().unwrap();
        assert!(drafts.is_empty());

        // Real error from running sync propagates without falling back to CLI.
        let err_sock = dir.join("err.sock");
        let err_server = serve_once(&err_sock, 1, |_| {
            r#"{"result":null,"error":"no saved chat \"Ghost\"","code":"not_found"}"#.into()
        });
        tool.socket = Some(err_sock);
        assert_eq!(
            tool.messages("Home", "Ghost", None, 50),
            Err(Error::Said("no saved chat \"Ghost\"".into()))
        );
        err_server.join().unwrap();

        // Trigger the 4th accept on the first server so it exits cleanly.
        tool.socket = Some(sock);
        assert!(tool.drafts().unwrap().is_empty());
        server.join().unwrap();
    }

    #[test]
    fn only_no_sync_or_another_folder_leaves_a_read_to_the_cli() {
        let _alone = alone();
        let dir = scratch("rpc-fallback");
        let mut tool = fake(
            &dir,
            Messenger::Signal,
            r#"echo '{"ok":true,"data":[{"id":"Home/1","account":"Home","chat":"1","name":"Dana","text":"from cli","file":"","at":1,"cloud":false,"rev":"r1"}],"summary":"","breadcrumbs":[]}'"#,
        );

        // 1. Missing socket -> CLI fallback.
        tool.socket = Some(dir.join("missing.sock"));
        let drafts = tool.drafts().unwrap();
        assert_eq!(drafts.len(), 1);
        assert_eq!(drafts[0].text, "from cli");

        // 2. A sync of another folder -> CLI fallback; one that is older, or answers nothing readable -> an error.
        let sock = dir.join(".send.sock");
        let replies = [
            r#"{"error":"sync serves a different folder","code":"dir_mismatch"}"#,
            r#"{"error":"unknown op \"drafts\""}"#,
            r#"{"result":[{"id":7}]}"#,
            r#"{"result":null}"#,
            "",
        ];
        let calls = std::sync::atomic::AtomicUsize::new(0);
        let server = serve_once(&sock, replies.len(), move |_| {
            replies[calls.fetch_add(1, std::sync::atomic::Ordering::SeqCst)].into()
        });
        tool.socket = Some(sock);
        assert_eq!(tool.drafts().unwrap()[0].text, "from cli");
        assert_eq!(tool.drafts(), Err(Error::Old(Messenger::Signal)));
        for _ in 2..replies.len() {
            assert!(matches!(tool.drafts(), Err(Error::Broken(e)) if e.contains("did not answer")));
        }
        server.join().unwrap();
    }

    #[test]
    fn read_rpc_connects_over_long_socket_path() {
        let _alone = alone();
        let dir = scratch("rpc-long");
        let deep = dir
            .join("a_very_long_directory_segment_to_exceed_sun_path")
            .join("another_very_long_directory_segment_beyond_104_bytes");
        std::fs::create_dir_all(&deep).unwrap();
        let sock = deep.join(".send.sock");
        assert!(sock.as_os_str().len() > 104, "len={}", sock.as_os_str().len());
        let server = serve_once(&sock, 1, |_| r#"{"result":[]}"#.into());
        let mut tool = fake(&dir, Messenger::Telegram, "exit 9");
        tool.socket = Some(sock);
        assert!(tool.drafts().unwrap().is_empty());
        server.join().unwrap();
    }
}
