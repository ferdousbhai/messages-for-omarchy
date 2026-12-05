//! `messages <command>`: one command over wacli, tgcli and sigcli, as the window is one window over them. It holds no
//! data and knows no messenger: a command that lists (`chats`, `search`, `screener`, `draft list`, `doctor`, `watch`)
//! asks every installed tool and answers once, each row saying its `messenger`; a command about one chat (`read`,
//! `send`, `draft`, `mark-read`, `archive`, `open`, a Screener decision) finds the tool that has the chat and becomes
//! that tool's command, so what is printed, and how it exits, is the tool's own. No GTK and no display in this file:
//! it is answered before the app starts.
//!
//! Output follows the tools' rule (the repository's `internal/out`): text at a terminal, one line of JSON
//! `{ok, data, summary, breadcrumbs, meta}` when piped or with `--json`, a failure on standard error as
//! `{ok:false, error:{code, kind, message, hint}}` with the same exit statuses.
//!
//! What a tool prints is other people's words: it is parsed as JSON, and text for a terminal has its control
//! characters taken out. A chat is named to a tool as an argument of its own, never through a shell.

use crate::tools::{self, Messenger, Tool};
use gtk::glib;
use serde_json::{Map, Value, json};
use std::io::{BufRead, BufReader, IsTerminal, Read, Write};
use std::process::{Command, Stdio};

/// The agent skill, installed by `messages skill install`.
pub const SKILL: &str = include_str!("../skill/SKILL.md");
/// Raised whenever [`SKILL`] changes (a test holds the two together): an installed skill is replaced by a higher one.
pub const SKILL_REVISION: u32 = 1;
#[cfg(test)]
const SKILL_CHECKSUM: u64 = 16655415903731200957;

/// Every command, with what it takes and what it does: the help, `commands`, and what the skill must name.
const COMMANDS: [(&str, &str, &str); 17] = [
    (
        "chats",
        "[--unread] [--query WORDS] [--account A] [--limit N]",
        "Every messenger's saved chats, the one written to last first",
    ),
    (
        "read",
        "--chat CHAT [--limit N] [--before UNIX_MS]",
        "A chat's newest messages (marks nothing read)",
    ),
    (
        "search",
        "[WORDS] [--from WHO] [--since DAY] [--before DAY] [--chat CHAT] [--limit N]",
        "Search every messenger's saved messages",
    ),
    (
        "send",
        "text --to CHAT --message TEXT | file --to CHAT --file PATH [--caption TEXT]",
        "Send a message",
    ),
    (
        "draft",
        "list | create --to CHAT --message TEXT | show ID | edit ID --message TEXT | send ID | delete ID",
        "Messages written and not sent yet",
    ),
    ("mark-read", "--chat CHAT", "Tell the messenger the chat was read"),
    ("archive", "--chat CHAT", "Move a chat into the messenger's archive"),
    ("unarchive", "--chat CHAT", "Move a chat out of the archive"),
    (
        "screener",
        "[list [--refused]] | approve CHAT | refuse CHAT | block CHAT",
        "New chats from people who are not known",
    ),
    (
        "watch",
        "[--since UNIX_MS] [--include-mine] [--chat CHAT]",
        "New messages as they are saved, one JSON object a line",
    ),
    ("doctor", "", "How every messenger stands: installed, linked, connected"),
    ("open", "ID", "Show a chat in the Messages window"),
    (
        "skill",
        "install [--force] | show | remove",
        "The agent skill for this command",
    ),
    ("commands", "", "This list, as JSON"),
    ("help", "", "This help"),
    (
        "auth",
        "--messenger M",
        "Link an account: the messenger's own tool does it (wacli auth, tgcli auth, sigcli auth)",
    ),
    (
        "sync",
        "--messenger M",
        "A tool's own commands (sync, backfill, refetch, import, logout) run with --messenger",
    ),
];

/// Flags that are followed by a value, in any tool.
const VALUE_FLAGS: [&str; 22] = [
    "--account",
    "--chat",
    "--to",
    "--message",
    "--file",
    "--caption",
    "--limit",
    "--before",
    "--since",
    "--query",
    "--from",
    "--exact",
    "--any",
    "--none",
    "--messenger",
    "--phone",
    "--history-days",
    "--idle-exit",
    "--requests",
    "--wait",
    "--check",
    "--dir",
];

/// Whether the app was started as a command: its first argument is a bare word, or asks for help. A link
/// (`messages:chat/…`), which is what else the app is started with, has a colon.
pub fn is_command(first: &str) -> bool {
    matches!(first, "--help" | "-h")
        || (!first.is_empty()
            && first.chars().all(|c| c.is_ascii_alphanumeric() || c == '-')
            && !first.starts_with('-'))
}

/// A failure, as the tools say theirs.
#[derive(Debug, PartialEq, Eq)]
pub struct Fail {
    code: &'static str,
    kind: &'static str,
    message: String,
    hint: String,
    exit: i32,
}

impl Fail {
    fn usage(message: impl Into<String>) -> Self {
        Fail {
            code: "usage",
            kind: "usage",
            message: message.into(),
            hint: "see `messages help`".into(),
            exit: 1,
        }
    }

    fn other(message: impl Into<String>) -> Self {
        Fail {
            code: "error",
            kind: "other",
            message: message.into(),
            hint: String::new(),
            exit: 1,
        }
    }

    fn not_found(message: impl Into<String>, hint: &str) -> Self {
        Fail {
            code: "not_found",
            kind: "not_found",
            message: message.into(),
            hint: hint.into(),
            exit: 2,
        }
    }

    fn ambiguous(message: impl Into<String>) -> Self {
        Fail {
            code: "ambiguous",
            kind: "usage",
            message: message.into(),
            hint: "pass the chat's id, --messenger or --account".into(),
            exit: 8,
        }
    }

    fn not_installed(message: impl Into<String>) -> Self {
        Fail {
            code: "not_installed",
            kind: "unavailable",
            message: message.into(),
            hint: "install wacli (WhatsApp), tgcli (Telegram) or sigcli (Signal)".into(),
            exit: 1,
        }
    }
}

/// How the command line asked for the result.
#[derive(Clone, Copy, Debug, Default)]
struct Mode {
    json: bool,
    quiet: bool,
    ids_only: bool,
    count: bool,
    styled: bool,
}

impl Mode {
    /// Reads the output flags, taking them out of `args` where `take` says so (a command answered here), and
    /// refuses two at once.
    fn read(args: &mut Vec<String>, take: bool) -> Result<Mode, Fail> {
        let mut has = |name: &str| {
            let found = args.iter().any(|a| a == name);
            if take {
                args.retain(|a| a != name);
            }
            found
        };
        let mode = Mode {
            json: has("--json"),
            quiet: has("--quiet"),
            ids_only: has("--ids-only"),
            count: has("--count"),
            styled: has("--styled"),
        };
        let asked = [mode.json, mode.quiet, mode.ids_only, mode.count, mode.styled];
        if asked.iter().filter(|set| **set).count() > 1 {
            return Err(Fail::usage(
                "pass one of --json, --quiet, --ids-only, --count and --styled",
            ));
        }
        Ok(mode)
    }

    /// Whether the result is for a program.
    fn machine(self, terminal: bool) -> bool {
        self.json || self.quiet || self.ids_only || self.count || (!self.styled && !terminal)
    }
}

/// Where a command writes.
pub struct Io<'a> {
    pub out: &'a mut dyn Write,
    pub err: &'a mut dyn Write,
    /// Whether standard output is a terminal.
    pub terminal: bool,
}

/// What a command line came to.
#[derive(Debug, PartialEq, Eq)]
pub enum Outcome {
    /// Answered here, with this exit status.
    Exit(i32),
    /// The command is this tool's: the process becomes it.
    Run(Tool, Vec<String>),
}

/// A result for a program, and its text for a person.
struct Answer {
    data: Value,
    summary: String,
    breadcrumbs: Vec<Value>,
    meta: Map<String, Value>,
    text: String,
}

/// Runs the command line (without the program's name) as the process: answers it, or becomes the tool it is for.
pub fn main(args: Vec<String>) -> i32 {
    use std::os::unix::process::CommandExt;
    refresh_skill();
    let (stdout, stderr) = (std::io::stdout(), std::io::stderr());
    let terminal = stdout.is_terminal();
    let (mut out, mut err) = (stdout.lock(), stderr.lock());
    let outcome = run(
        args,
        &tools::installed(),
        &mut Io {
            out: &mut out,
            err: &mut err,
            terminal,
        },
    );
    drop((out, err));
    match outcome {
        Outcome::Exit(status) => status,
        Outcome::Run(tool, args) => {
            let failed = Command::new(&tool.program).args(&args).exec();
            eprintln!("Error: {}: {failed}", tool.messenger.tool());
            1
        }
    }
}

/// Answers a command line, or says which tool it is for.
pub fn run(mut args: Vec<String>, tools: &[Tool], io: &mut Io) -> Outcome {
    let mode = Mode::read(&mut args, false);
    let machine = mode.as_ref().map_or(!io.terminal, |mode| mode.machine(io.terminal));
    match mode.and_then(|_| dispatch(args, tools, io)) {
        Ok(outcome) => outcome,
        Err(fail) => {
            // As a tool's: JSON where the result would have been, the words alone at a terminal.
            if machine {
                let hint = if fail.hint.is_empty() {
                    String::new()
                } else {
                    format!(",\"hint\":{}", json!(fail.hint))
                };
                let _ = writeln!(
                    io.err,
                    "{{\"ok\":false,\"error\":{{\"code\":{},\"kind\":{},\"message\":{}{hint}}}}}",
                    json!(fail.code),
                    json!(fail.kind),
                    json!(fail.message)
                );
            } else {
                let _ = writeln!(io.err, "Error: {}", clean(&fail.message));
                if !fail.hint.is_empty() {
                    let _ = writeln!(io.err, "{}", clean(&fail.hint));
                }
            }
            Outcome::Exit(fail.exit)
        }
    }
}

fn dispatch(mut args: Vec<String>, tools: &[Tool], io: &mut Io) -> Result<Outcome, Fail> {
    if args.iter().any(|a| a == "--help" || a == "-h") && args.first().is_none_or(|a| a.starts_with('-')) {
        args = vec!["help".into()];
    }
    let only = match take_value(&mut args, "--messenger")? {
        Some(word) => Some(messenger(&word)?),
        None => None,
    };
    let tools: Vec<Tool> = tools
        .iter()
        .filter(|tool| only.is_none_or(|m| m == tool.messenger))
        .cloned()
        .collect();
    let words = positionals(&args);
    let command = words.first().map(|(_, word)| word.as_str()).unwrap_or_default();
    let second = words.get(1).map(|(_, word)| word.as_str()).unwrap_or_default();
    // What needs no tool.
    if command != "help" && args.iter().any(|a| a == "--help" || a == "-h") {
        // One command's help: what it takes here. The flags a tool adds are in that tool's own help.
        let about: String = COMMANDS
            .iter()
            .filter(|(name, ..)| *name == command || (command == "messages" && *name == "read"))
            .map(|(name, usage, about)| format!("{about}\n\nUSAGE\n  messages {name} {usage}\n"))
            .collect();
        if about.is_empty() {
            return Err(Fail::usage(format!("unknown command \"{command}\"")));
        }
        return print(
            io,
            about
                + "\nAlso: --messenger whatsapp|telegram|signal, --account A, and the output flags (`messages help`).\n",
        );
    }
    match command {
        "help" => return print(io, HELP_HEAD.to_string() + &help_table()),
        "commands" => {
            let list: Vec<Value> = COMMANDS
                .iter()
                .map(|(name, usage, about)| json!({"name": name, "usage": format!("messages {name} {usage}").trim_end(), "description": about}))
                .collect();
            let mode = Mode::read(&mut args, true)?;
            return write(
                io,
                mode,
                Answer {
                    summary: format!("{} commands", list.len()),
                    data: Value::Array(list),
                    breadcrumbs: vec![],
                    meta: Map::new(),
                    text: help_table(),
                },
            );
        }
        "skill" => return skill(second, args.iter().any(|a| a == "--force"), tools::installed(), io),
        _ => {}
    }
    if tools.is_empty() {
        return Err(match only {
            Some(m) => Fail::not_installed(format!("{} is not installed, so there is no {}", m.tool(), m.name())),
            None => Fail::not_installed("no messenger's tool is installed"),
        });
    }
    match (command, second) {
        ("chats", _) => chats(args, &tools, io),
        ("search", _) if flag(&args, "--chat").is_none() => search(args, &tools, io),
        ("screener", "" | "list") => listed(args, &tools, io, "screener", "chat", None),
        ("draft", "list") => listed(args, &tools, io, "draft", "draft", Some("at")),
        ("doctor", _) => doctor(&tools, only, &mut args, io),
        ("watch", _) if flag(&args, "--chat").is_none() => watch(args, &tools, io),
        ("read" | "messages" | "mark-read" | "archive" | "unarchive" | "search" | "watch", _) => {
            target(args, &tools, Named::Flag("--chat"))
        }
        ("send", _) => target(args, &tools, Named::Flag("--to")),
        ("draft", "create") => target(args, &tools, Named::Flag("--to")),
        ("draft", "show" | "edit" | "send" | "delete") => target(args, &tools, Named::Ids(2)),
        ("screener", "approve" | "refuse" | "block") => target(args, &tools, Named::Words(2)),
        ("open", _) => target(args, &tools, Named::Ids(1)),
        ("auth" | "sync" | "backfill" | "refetch" | "import" | "logout", _) => match (only, tools.first()) {
            (Some(_), Some(tool)) => Ok(Outcome::Run(tool.clone(), args)),
            _ => Err(Fail {
                hint: format!(
                    "`messages {command} --messenger whatsapp|telegram|signal`, or the tool's own: wacli {command}, tgcli {command}, sigcli {command}"
                ),
                ..Fail::usage(format!("`{command}` is one messenger's: say which"))
            }),
        },
        ("", _) => Err(Fail::usage("no command")),
        _ => Err(Fail::usage(format!("unknown command \"{command}\""))),
    }
}

const HELP_HEAD: &str = "\
messages: WhatsApp, Telegram and Signal in one command, over wacli, tgcli and sigcli.
With no command it opens the Messages window.

USAGE
  messages <command> [flags]

A CHAT is a chat's name or its id from `messages chats`. Where several messengers
have a chat of that name, add --messenger whatsapp|telegram|signal (and --account
where several accounts do).

OUTPUT
  Text at a terminal; one line of JSON {ok, data, summary, breadcrumbs, meta} when
  piped or with --json. --quiet: the data alone. --ids-only, --count: for lists.
  --styled: text when piped too. A failure goes to standard error.

COMMANDS
";

fn help_table() -> String {
    let width = COMMANDS.iter().map(|(name, ..)| name.len()).max().unwrap_or(0);
    COMMANDS
        .iter()
        .map(|(name, usage, about)| {
            let usage = if usage.is_empty() {
                String::new()
            } else {
                format!("\n  {:width$}    messages {name} {usage}", "")
            };
            format!("  {name:width$}  {about}{usage}\n")
        })
        .collect()
}

fn print(io: &mut Io, text: String) -> Result<Outcome, Fail> {
    put(io, text.as_bytes())?;
    Ok(Outcome::Exit(0))
}

/// Writes to standard output; a reader that went away is no error.
fn put(io: &mut Io, bytes: &[u8]) -> Result<(), Fail> {
    match io.out.write_all(bytes).and_then(|()| io.out.flush()) {
        Err(error) if error.kind() != std::io::ErrorKind::BrokenPipe => Err(Fail::other(error.to_string())),
        _ => Ok(()),
    }
}

/// Writes a result as the command line asked for it.
fn write(io: &mut Io, mode: Mode, answer: Answer) -> Result<Outcome, Fail> {
    if !mode.machine(io.terminal) {
        return print(io, answer.text);
    }
    if mode.ids_only || mode.count {
        let Value::Array(rows) = &answer.data else {
            return Err(Fail::usage(
                "this command's result is not a list: --count and --ids-only do not apply",
            ));
        };
        if mode.count {
            return print(io, format!("{}\n", rows.len()));
        }
        let mut ids = String::new();
        for row in rows {
            match row.get("id") {
                Some(Value::String(id)) if !id.is_empty() => ids += &format!("{id}\n"),
                Some(Value::Number(id)) => ids += &format!("{id}\n"),
                _ => {
                    return Err(Fail::usage(
                        "this command's results have no ids: --ids-only does not apply",
                    ));
                }
            }
        }
        return print(io, ids);
    }
    if mode.quiet {
        return print(io, format!("{}\n", answer.data));
    }
    // In the tools' order, which a person reading a line expects: whether it worked comes first.
    let meta = if answer.meta.is_empty() {
        String::new()
    } else {
        format!(",\"meta\":{}", Value::Object(answer.meta))
    };
    print(
        io,
        format!(
            "{{\"ok\":true,\"data\":{},\"summary\":{},\"breadcrumbs\":{}{meta}}}\n",
            answer.data,
            json!(answer.summary),
            Value::Array(answer.breadcrumbs)
        ),
    )
}

fn crumb(action: &str, command: &str, description: &str) -> Value {
    json!({"action": action, "command": command, "description": description})
}

/// A messenger by its word (`whatsapp`), or by its tool's name.
fn messenger(word: &str) -> Result<Messenger, Fail> {
    let word = word.to_lowercase();
    Messenger::ALL
        .into_iter()
        .find(|m| m.source() == word || m.tool() == word)
        .ok_or_else(|| Fail::usage(format!("no messenger is \"{word}\": whatsapp, telegram or signal")))
}

// The command line. A flag's value follows it, or is in the same argument after `=`.

fn flag_at(args: &[String], name: &str) -> Option<(usize, String)> {
    args.iter().enumerate().find_map(|(i, arg)| {
        if arg == name {
            return args.get(i + 1).map(|value| (i, value.clone()));
        }
        arg.strip_prefix(name)
            .and_then(|rest| rest.strip_prefix('='))
            .map(|value| (i, value.to_string()))
    })
}

fn flag(args: &[String], name: &str) -> Option<String> {
    flag_at(args, name).map(|(_, value)| value)
}

/// Takes a flag and its value out of `args`.
fn take_value(args: &mut Vec<String>, name: &str) -> Result<Option<String>, Fail> {
    let Some(at) = args
        .iter()
        .position(|a| a == name || a.starts_with(&format!("{name}=")))
    else {
        return Ok(None);
    };
    let found = args.remove(at);
    if let Some((_, value)) = found.split_once('=') {
        return Ok(Some(value.to_string()));
    }
    if at < args.len() {
        return Ok(Some(args.remove(at)));
    }
    Err(Fail::usage(format!("{name} needs a value")))
}

fn take_switch(args: &mut Vec<String>, name: &str) -> bool {
    let found = args.iter().any(|a| a == name);
    args.retain(|a| a != name);
    found
}

/// Sets a flag's value where the flag is, in the form it was given.
fn set_flag(args: &mut [String], name: &str, value: &str) {
    if let Some((at, _)) = flag_at(args, name) {
        if args[at] == name {
            args[at + 1] = value.to_string();
        } else {
            args[at] = format!("{name}={value}");
        }
    }
}

/// The arguments that are neither a flag nor a flag's value, with where each is.
fn positionals(args: &[String]) -> Vec<(usize, String)> {
    let mut found = Vec::new();
    let mut i = 0;
    while i < args.len() {
        let arg = &args[i];
        if arg.starts_with('-') && arg != "-" {
            i += if VALUE_FLAGS.contains(&arg.as_str()) { 2 } else { 1 };
            continue;
        }
        found.push((i, arg.clone()));
        i += 1;
    }
    found
}

/// The command line as the tools take it: `read` is their `messages`.
fn renamed(mut args: Vec<String>) -> Vec<String> {
    if let Some((at, word)) = positionals(&args).into_iter().next()
        && word == "read"
    {
        args[at] = "messages".into();
    }
    args
}

/// What a tool answered.
struct Told {
    data: Value,
    meta: Map<String, Value>,
}

/// Runs a tool with `args` and `--json` and reads its answer; a failure is its own words. The tool is not told
/// where `GHOST_SOURCES` names a file: what a list shows is said here ([`say`]), of the rows that are shown, and a
/// lookup made on the way to a command shows nothing.
fn ask(tool: &Tool, args: &[String]) -> Result<Told, String> {
    let name = tool.messenger.tool();
    let output = Command::new(&tool.program)
        .args(args)
        .arg("--json")
        .stdin(Stdio::null())
        .env_remove(SOURCES)
        .output()
        .map_err(|e| format!("{name}: {e}"))?;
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
    let envelope: Value = serde_json::from_str(last).unwrap_or(Value::Null);
    if output.status.success() && envelope["ok"] == json!(true) {
        return Ok(Told {
            data: envelope["data"].clone(),
            meta: envelope["meta"].as_object().cloned().unwrap_or_default(),
        });
    }
    let message = envelope["error"]["message"].as_str().unwrap_or(last).trim();
    Err(if message.is_empty() {
        format!("{name} gave no answer")
    } else {
        format!("{name}: {message}")
    })
}

/// The rows every tool listed, each tool's `meta`, and what the tools that failed said.
type Gathered = (Vec<Value>, Vec<Map<String, Value>>, Vec<String>);

/// Every tool's list for `args`, each row with its `messenger`, and what the tools that failed said. Fails only
/// when none answered.
fn gather(tools: &[Tool], args: &[String]) -> Result<Gathered, Fail> {
    let (mut rows, mut metas, mut warnings) = (Vec::new(), Vec::new(), Vec::new());
    // All at once: each reads its own folders.
    let answers: Vec<Result<Told, String>> = std::thread::scope(|scope| {
        let asked: Vec<_> = tools.iter().map(|tool| scope.spawn(move || ask(tool, args))).collect();
        asked
            .into_iter()
            .map(|one| one.join().unwrap_or_else(|_| Err("a tool could not be run".into())))
            .collect()
    });
    for (tool, answer) in tools.iter().zip(answers) {
        match answer {
            Ok(told) => {
                for mut row in told.data.as_array().cloned().unwrap_or_default() {
                    if let Some(fields) = row.as_object_mut() {
                        fields.insert("messenger".into(), json!(tool.messenger.source()));
                    }
                    rows.push(row);
                }
                metas.push(told.meta);
            }
            Err(said) => warnings.push(said),
        }
    }
    if metas.is_empty() {
        return Err(Fail::other(warnings.join("; ")));
    }
    Ok((rows, metas, warnings))
}

/// The variable that names the file Ghost reads what an answer was drawn from (its CONTRACTS.md, "Sources").
const SOURCES: &str = "GHOST_SOURCES";

/// Says the rows a list shows where [`SOURCES`] names a file, a line a row, as the tools say theirs (the
/// repository's `internal/sources`): `app` is the row's tool, which is whose `open` takes the `id`. The first 50;
/// `of` gives a row's id after its account's folder, its title, who wrote, when (unix ms) and what.
fn say(rows: &[Value], of: impl Fn(&Value) -> (String, String, String, i64, String)) {
    let Some(file) = std::env::var_os(SOURCES).filter(|file| !file.is_empty()) else {
        return;
    };
    let clip = |text: &str, most: usize| text.chars().take(most).collect::<String>();
    let mut lines = String::new();
    for row in rows.iter().take(50) {
        let (id, title, from, at, text) = of(row);
        let app = Messenger::ALL
            .into_iter()
            .find(|m| row["messenger"] == json!(m.source()))
            .map(Messenger::tool);
        let (Some(app), false, false) = (app, id.is_empty(), title.is_empty()) else {
            continue;
        };
        let mut line = format!(
            "{{\"app\":{},\"id\":{},\"how\":\"listed\",\"title\":{}",
            json!(app),
            json!(format!("{}/{id}", word_raw(row, "account"))),
            json!(clip(&title, 200))
        );
        if !from.is_empty() && from != title {
            line += &format!(",\"from\":{}", json!(clip(&from, 200)));
        }
        if at > 0 {
            line += &format!(",\"at\":{at}");
        }
        if !text.is_empty() {
            line += &format!(",\"text\":{}", json!(clip(&text, 300)));
        }
        lines += &(line + "}\n");
    }
    // A file that cannot be written changes nothing.
    if !lines.is_empty()
        && let Ok(mut file) = std::fs::OpenOptions::new().append(true).create(true).open(file)
    {
        let _ = file.write_all(lines.as_bytes());
    }
}

fn with_warnings(mut meta: Map<String, Value>, warnings: Vec<String>) -> Map<String, Value> {
    if !warnings.is_empty() {
        meta.insert("warnings".into(), json!(warnings));
    }
    meta
}

fn text_warnings(warnings: &[String]) -> String {
    warnings.iter().map(|w| format!("warning: {}\n", clean(w))).collect()
}

fn plural(n: usize, one: &str) -> String {
    if n == 1 {
        format!("1 {one}")
    } else {
        format!("{n} {one}s")
    }
}

fn limit_of(args: &mut Vec<String>) -> Result<Option<usize>, Fail> {
    match take_value(args, "--limit")? {
        None => Ok(None),
        Some(text) => text
            .parse()
            .map(Some)
            .map_err(|_| Fail::usage(format!("--limit takes a number, not \"{text}\""))),
    }
}

fn chats(mut args: Vec<String>, tools: &[Tool], io: &mut Io) -> Result<Outcome, Fail> {
    let mode = Mode::read(&mut args, true)?;
    let (unread, limit) = (take_switch(&mut args, "--unread"), limit_of(&mut args)?);
    let (mut rows, _, warnings) = gather(tools, &args)?;
    if unread {
        rows.retain(|row| row["unread"] == json!(true));
    }
    rows.sort_by_key(|row| std::cmp::Reverse(tools::unix_seconds(row["last"].as_str().unwrap_or_default())));
    rows.truncate(limit.unwrap_or(usize::MAX));
    say(&rows, |row| {
        (
            word_raw(row, "id"),
            word_raw(row, "name"),
            word_raw(row, "last_from"),
            tools::unix_seconds(row["last"].as_str().unwrap_or_default()) * 1000,
            word_raw(row, "last_text"),
        )
    });
    let table = rows
        .iter()
        .map(|row| {
            let mut marks = Vec::new();
            for (field, mark) in [("unread", "unread"), ("archived", "archived")] {
                if row[field] == json!(true) {
                    marks.push(mark);
                }
            }
            match row["screen"].as_str() {
                Some("waiting") => marks.push("waiting"),
                Some("out") => marks.push("refused"),
                _ => {}
            }
            vec![
                when(tools::unix_seconds(row["last"].as_str().unwrap_or_default())),
                word(row, "messenger"),
                word(row, "account"),
                word(row, "name"),
                marks.join(","),
                word(row, "id"),
            ]
        })
        .collect();
    let text = columns(&["LAST", "MESSENGER", "ACCOUNT", "NAME", "", "ID"], table) + &text_warnings(&warnings);
    write(
        io,
        mode,
        Answer {
            summary: plural(rows.len(), "chat"),
            data: Value::Array(rows),
            breadcrumbs: vec![
                crumb(
                    "read",
                    "messages read --chat <id> --messenger <messenger> --account <account>",
                    "A chat's newest messages",
                ),
                crumb("search", "messages search <words>", "Search every chat"),
            ],
            meta: with_warnings(Map::new(), warnings),
            text,
        },
    )
}

fn search(mut args: Vec<String>, tools: &[Tool], io: &mut Io) -> Result<Outcome, Fail> {
    let mode = Mode::read(&mut args, true)?;
    // Each tool is asked for as many as are wanted in all; the newest of them all are kept.
    let all = args.iter().any(|a| a == "--all");
    let limit = match flag(&args, "--limit") {
        None => 25,
        Some(text) => text
            .parse()
            .map_err(|_| Fail::usage(format!("--limit takes a number, not \"{text}\"")))?,
    };
    let (mut rows, metas, warnings) = gather(tools, &args)?;
    rows.sort_by_key(|row| std::cmp::Reverse(row["at"].as_i64().unwrap_or(0)));
    let mut more = metas.iter().any(|meta| meta.get("more") == Some(&json!(true)));
    if !all && rows.len() > limit {
        rows.truncate(limit);
        more = true;
    }
    // A hit's id ends in its message's, or in its time where it has none.
    say(&rows, |row| {
        let at = row["at"].as_i64().unwrap_or(0);
        let message = match word_raw(row, "id") {
            id if id.is_empty() => at.to_string(),
            id => id,
        };
        (
            format!("{}#{message}", word_raw(row, "thread")),
            word_raw(row, "chat"),
            word_raw(row, "from"),
            at,
            word_raw(row, "text"),
        )
    });
    let table = rows
        .iter()
        .map(|row| {
            vec![
                when(row["at"].as_i64().unwrap_or(0) / 1000),
                word(row, "messenger"),
                word(row, "chat"),
                format!(
                    "{}: {}",
                    word(row, "from"),
                    short(row["text"].as_str().unwrap_or_default(), 100)
                ),
            ]
        })
        .collect();
    let text = columns(&["WHEN", "MESSENGER", "CHAT", "MESSAGE"], table) + &text_warnings(&warnings);
    let mut meta = Map::new();
    meta.insert("more".into(), json!(more));
    meta.insert("limit".into(), json!(limit));
    write(
        io,
        mode,
        Answer {
            summary: plural(rows.len(), "message"),
            data: Value::Array(rows),
            breadcrumbs: vec![crumb(
                "around",
                "messages read --chat <thread> --messenger <messenger> --account <account> --before <at>",
                "What was said up to a hit, in its chat",
            )],
            meta: with_warnings(meta, warnings),
            text,
        },
    )
}

/// A list every tool gives the same (`screener`, `draft list`), the newest first where its rows have a time.
fn listed(
    mut args: Vec<String>,
    tools: &[Tool],
    io: &mut Io,
    command: &str,
    one: &str,
    newest: Option<&str>,
) -> Result<Outcome, Fail> {
    let mode = Mode::read(&mut args, true)?;
    let (mut rows, _, warnings) = gather(tools, &args)?;
    if let Some(field) = newest {
        rows.sort_by_key(|row| std::cmp::Reverse(row[field].as_i64().unwrap_or(0)));
    }
    // A draft with its own words; a chat in the Screener named and no more.
    say(&rows, |row| match command {
        "draft" => (
            word_raw(row, "chat"),
            word_raw(row, "name"),
            String::new(),
            row["at"].as_i64().unwrap_or(0),
            word_raw(row, "text"),
        ),
        _ => (
            word_raw(row, "id"),
            word_raw(row, "name"),
            String::new(),
            0,
            String::new(),
        ),
    });
    let table = rows
        .iter()
        .map(|row| {
            let about = match command {
                "draft" if !word(row, "file").is_empty() => format!("[{}] {}", word(row, "file"), word(row, "text")),
                "draft" => short(row["text"].as_str().unwrap_or_default(), 100),
                _ => word(row, "state"),
            };
            vec![
                word(row, "messenger"),
                word(row, "account"),
                word(row, "name"),
                about,
                word(row, "id"),
            ]
        })
        .collect();
    let last = if command == "draft" { "DRAFT" } else { "STATE" };
    let text = columns(&["MESSENGER", "ACCOUNT", "NAME", last, "ID"], table) + &text_warnings(&warnings);
    let breadcrumbs = if command == "draft" {
        vec![crumb(
            "send",
            "messages draft send <id> --messenger <messenger>",
            "Send a draft as it is",
        )]
    } else {
        vec![crumb(
            "approve",
            "messages screener approve <id> --messenger <messenger> --account <account>",
            "Let a chat in",
        )]
    };
    write(
        io,
        mode,
        Answer {
            summary: plural(rows.len(), one),
            data: Value::Array(rows),
            breadcrumbs,
            meta: with_warnings(Map::new(), warnings),
            text,
        },
    )
}

/// How every messenger stands: each installed tool's `doctor`, and the ones that are not installed.
fn doctor(tools: &[Tool], only: Option<Messenger>, args: &mut Vec<String>, io: &mut Io) -> Result<Outcome, Fail> {
    let mode = Mode::read(args, true)?;
    let (mut rows, mut text, mut warnings) = (Vec::new(), String::new(), Vec::new());
    for m in Messenger::ALL.into_iter().filter(|m| only.is_none_or(|o| o == *m)) {
        let mut row = Map::new();
        row.insert("messenger".into(), json!(m.source()));
        row.insert("tool".into(), json!(m.tool()));
        let told = tools
            .iter()
            .find(|tool| tool.messenger == m)
            .map(|tool| ask(tool, &["doctor".to_string()]));
        row.insert("installed".into(), json!(told.is_some()));
        match told {
            None => text += &format!("{}: {} is not installed\n", m.name(), m.tool()),
            Some(Err(said)) => {
                text += &format!("{}: {}\n", m.name(), clean(&said));
                warnings.push(said);
            }
            Some(Ok(told)) => {
                let sync = if told.data["sync_running"] == json!(true) {
                    "sync running"
                } else {
                    "sync not running"
                };
                text += &format!("{}: {sync}\n", m.name());
                for account in told.data["accounts"].as_array().into_iter().flatten() {
                    let state = match (account["linked"] == json!(true), account["connected"] == json!(true)) {
                        (false, _) => "not linked",
                        (true, true) => "connected",
                        (true, false) => "not connected",
                    };
                    text += &format!("  {}: {state}\n", word(account, "account"));
                    for problem in account["problems"].as_array().into_iter().flatten() {
                        text += &format!("    {}\n", clean(problem.as_str().unwrap_or_default()));
                    }
                }
                for problem in told.data["problems"].as_array().into_iter().flatten() {
                    text += &format!("  {}\n", clean(problem.as_str().unwrap_or_default()));
                }
                row.extend(told.data.as_object().cloned().unwrap_or_default());
            }
        }
        rows.push(Value::Object(row));
    }
    write(
        io,
        mode,
        Answer {
            summary: plural(tools.len(), "messenger") + " installed",
            data: Value::Array(rows),
            breadcrumbs: vec![crumb(
                "link",
                "wacli auth | tgcli auth | sigcli auth",
                "Link an account, at a terminal",
            )],
            meta: with_warnings(Map::new(), warnings),
            text,
        },
    )
}

/// Every running sync's new messages on one stream, a line as its tool wrote it (each says its `source`). It ends
/// when the last tool's stream has.
fn watch(mut args: Vec<String>, tools: &[Tool], io: &mut Io) -> Result<Outcome, Fail> {
    Mode::read(&mut args, true)?;
    let (lines, incoming) = std::sync::mpsc::channel::<Result<String, String>>();
    let mut children = Vec::new();
    for tool in tools {
        let name = tool.messenger.tool();
        let mut child = Command::new(&tool.program)
            .args(&args)
            .stdin(Stdio::null())
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .spawn()
            .map_err(|e| Fail::other(format!("{name}: {e}")))?;
        let (stdout, stderr, lines) = (child.stdout.take(), child.stderr.take(), lines.clone());
        children.push(child);
        std::thread::spawn(move || {
            for line in stdout.into_iter().flat_map(|out| BufReader::new(out).lines()) {
                let Ok(line) = line else { break };
                if lines.send(Ok(line)).is_err() {
                    return;
                }
            }
            let mut said = String::new();
            if let Some(mut stderr) = stderr {
                let _ = stderr.read_to_string(&mut said);
            }
            let why = said.lines().rev().find(|l| !l.trim().is_empty()).unwrap_or_default();
            let _ = lines.send(Err(format!("{name}: {}", why.trim())));
        });
    }
    drop(lines);
    let mut gone = false;
    for line in incoming {
        match line {
            // The reader went away: nothing more to tell.
            Ok(line) => gone = writeln!(io.out, "{line}").and_then(|()| io.out.flush()).is_err(),
            Err(ended) => drop(writeln!(io.err, "{}", clean(&ended))),
        }
        if gone {
            break;
        }
    }
    for mut child in children {
        let _ = child.kill();
        let _ = child.wait();
    }
    Ok(Outcome::Exit(if gone { 0 } else { 7 }))
}

/// Where a command names its chat.
enum Named {
    /// As a flag's value: a name or an id.
    Flag(&'static str),
    /// As the arguments from this one on: names or ids.
    Words(usize),
    /// As the arguments from this one on: `<account folder>/<chat id>`, with `#<message>` for a search hit.
    Ids(usize),
}

/// A command about one chat: the tool that has the chat, with the command line it takes. Where there is more than
/// one tool to choose from, the chat is found among their saved chats and named to its tool by its id and account.
fn target(args: Vec<String>, tools: &[Tool], named: Named) -> Result<Outcome, Fail> {
    let mut args = renamed(args);
    if let [tool] = tools {
        return Ok(Outcome::Run(tool.clone(), args));
    }
    let account = flag(&args, "--account");
    let words = positionals(&args);
    let mut found: Vec<(Tool, Option<Chat>)> = Vec::new();
    match named {
        Named::Flag(name) => {
            let reference = flag(&args, name).ok_or_else(|| Fail::usage(format!("pass {name}")))?;
            let (tool, chat) = find(tools, &reference, account.as_deref())?;
            if let Some(chat) = &chat {
                set_flag(&mut args, name, &chat.id);
            }
            found.push((tool, chat));
        }
        Named::Words(from) => {
            for (at, reference) in words.iter().skip(from) {
                let (tool, chat) = find(tools, reference, account.as_deref())?;
                if let Some(chat) = &chat {
                    args[*at] = chat.id.clone();
                }
                found.push((tool, chat));
            }
        }
        Named::Ids(from) => {
            for (_, id) in words.iter().skip(from) {
                let (folder, rest) = id
                    .split_once('/')
                    .ok_or_else(|| Fail::usage(format!("\"{id}\" is not an id: <account folder>/<chat id>")))?;
                let chat = rest.rsplit_once('#').map_or(rest, |(chat, _)| chat);
                found.push((find_id(tools, folder, chat)?, None));
            }
        }
    }
    let Some((tool, _)) = found.first().cloned() else {
        return Err(Fail::usage("name a chat"));
    };
    if found.iter().any(|(other, _)| other.messenger != tool.messenger) {
        return Err(Fail::usage(
            "these are chats of several messengers: one messenger at a time",
        ));
    }
    // The account the chat was found in, where the command line named none and every chat is in the same one.
    let accounts: Vec<&str> = found
        .iter()
        .filter_map(|(_, chat)| chat.as_ref().map(|chat| chat.account.as_str()))
        .collect();
    if account.is_none()
        && accounts.len() == found.len()
        && let Some(first) = accounts.first()
        && accounts.iter().all(|a| a == first)
    {
        args.extend(["--account".to_string(), first.to_string()]);
    }
    Ok(Outcome::Run(tool, args))
}

/// A saved chat, as far as a command needs it named.
#[derive(Clone, Debug, PartialEq, Eq)]
struct Chat {
    account: String,
    id: String,
    name: String,
}

fn saved(tool: &Tool, account: Option<&str>, query: Option<&str>) -> Vec<Chat> {
    let mut args = vec!["chats".to_string()];
    for (name, value) in [("--account", account), ("--query", query)] {
        if let Some(value) = value {
            args.extend([name.to_string(), value.to_string()]);
        }
    }
    // A tool that fails here (no such account in it, not set up) has no such chat.
    let rows = ask(tool, &args).map(|told| told.data).unwrap_or_default();
    rows.as_array()
        .into_iter()
        .flatten()
        .map(|row| Chat {
            account: word_raw(row, "account"),
            id: word_raw(row, "id"),
            name: word_raw(row, "name"),
        })
        .filter(|chat| !chat.id.is_empty())
        .collect()
}

/// The tool that has the chat `reference` names: by its id, else by its whole name, else the one tool whose own
/// search for those words finds anything (which then reads the reference itself).
fn find(tools: &[Tool], reference: &str, account: Option<&str>) -> Result<(Tool, Option<Chat>), Fail> {
    let all: Vec<(Tool, Chat)> = tools
        .iter()
        .flat_map(|tool| saved(tool, account, None).into_iter().map(|chat| (tool.clone(), chat)))
        .collect();
    for same in [
        (|chat: &Chat, reference: &str| chat.id == reference) as fn(&Chat, &str) -> bool,
        |chat, reference| chat.name.to_lowercase() == reference.to_lowercase(),
    ] {
        let matches: Vec<&(Tool, Chat)> = all.iter().filter(|(_, chat)| same(chat, reference)).collect();
        match matches.as_slice() {
            [] => continue,
            [(tool, chat)] => return Ok((tool.clone(), Some(chat.clone()))),
            [(tool, _), rest @ ..] if rest.iter().all(|(other, _)| other.messenger == tool.messenger) => {
                // Several accounts of one messenger have it: its tool says so, in its words.
                return Ok((tool.clone(), None));
            }
            several => return Err(several_have(reference, several.iter().map(|(t, c)| (t, c)))),
        }
    }
    let partly: Vec<(Tool, Chat)> = tools
        .iter()
        .flat_map(|tool| {
            saved(tool, account, Some(reference))
                .into_iter()
                .map(|chat| (tool.clone(), chat))
        })
        .collect();
    match partly.first() {
        None => Err(Fail::not_found(
            format!("no saved chat is \"{reference}\" (see `messages chats`)"),
            "to write to someone with no saved chat, pass --messenger and their number or username",
        )),
        Some((tool, _)) if partly.iter().all(|(other, _)| other.messenger == tool.messenger) => {
            Ok((tool.clone(), None))
        }
        Some(_) => Err(several_have(reference, partly.iter().map(|(t, c)| (t, c)))),
    }
}

fn several_have<'a>(reference: &str, chats: impl Iterator<Item = (&'a Tool, &'a Chat)>) -> Fail {
    let list: Vec<String> = chats
        .take(8)
        .map(|(tool, chat)| {
            format!(
                "{} {} ({}, id {})",
                tool.messenger.source(),
                chat.name,
                chat.account,
                chat.id
            )
        })
        .collect();
    Fail::ambiguous(format!("\"{reference}\" is several chats: {}", list.join("; ")))
}

/// The tool whose account folder `folder` has a chat with the id `chat`.
fn find_id(tools: &[Tool], folder: &str, chat: &str) -> Result<Tool, Fail> {
    let have: Vec<&Tool> = tools
        .iter()
        .filter(|tool| {
            saved(tool, None, None)
                .iter()
                .any(|one| one.account == folder && one.id == chat)
        })
        .collect();
    match have.as_slice() {
        [] => Err(Fail::not_found(
            format!("no saved chat is \"{folder}/{chat}\" (see `messages chats`)"),
            "an id is <account folder>/<chat id>",
        )),
        [tool] => Ok((*tool).clone()),
        _ => Err(Fail::ambiguous(format!(
            "\"{folder}/{chat}\" is a chat of several messengers"
        ))),
    }
}

// Text for a terminal.

/// Other people's words without what a terminal would act on.
fn clean(text: &str) -> String {
    text.chars().map(|c| if c.is_control() { ' ' } else { c }).collect()
}

fn word_raw(row: &Value, field: &str) -> String {
    row[field].as_str().unwrap_or_default().to_string()
}

fn word(row: &Value, field: &str) -> String {
    clean(&word_raw(row, field))
}

fn short(text: &str, most: usize) -> String {
    let text = clean(text);
    if text.chars().count() <= most {
        return text;
    }
    text.chars().take(most).collect::<String>() + "…"
}

/// A time in this computer's zone; nothing for a chat with no message.
fn when(seconds: i64) -> String {
    if seconds <= 0 {
        return String::new();
    }
    glib::DateTime::from_unix_local(seconds)
        .and_then(|time| time.format("%Y-%m-%d %H:%M"))
        .map(|text| text.to_string())
        .unwrap_or_default()
}

fn columns(heads: &[&str], rows: Vec<Vec<String>>) -> String {
    if rows.is_empty() {
        return "nothing\n".into();
    }
    let mut widths: Vec<usize> = heads.iter().map(|head| head.chars().count()).collect();
    for row in &rows {
        for (width, cell) in widths.iter_mut().zip(row) {
            *width = (*width).max(cell.chars().count());
        }
    }
    let line = |cells: Vec<String>| {
        let padded: Vec<String> = cells
            .iter()
            .zip(&widths)
            .map(|(cell, width)| format!("{cell}{}", " ".repeat(width - cell.chars().count())))
            .collect();
        padded.join("  ").trim_end().to_string() + "\n"
    };
    line(heads.iter().map(|head| head.to_string()).collect()) + &rows.into_iter().map(line).collect::<String>()
}

// The skill: written once where agents share skills (`~/.agents/skills/messages`) and linked for Claude Code, as the
// tools write theirs (the repository's `internal/skill`). Only a folder with this command's marker is ever replaced
// or removed.

const MARKER: &str = ".managed-by-messages";

fn skill(action: &str, force: bool, tools: Vec<Tool>, io: &mut Io) -> Result<Outcome, Fail> {
    let home = std::env::var_os("HOME")
        .map(std::path::PathBuf::from)
        .ok_or_else(|| Fail::other("HOME is not set"))?;
    let (dir, claude) = (
        home.join(".agents/skills/messages"),
        home.join(".claude/skills/messages"),
    );
    let failed = |e: std::io::Error| Fail::other(e.to_string());
    let managed = dir.join(MARKER).exists();
    let points_here = std::fs::read_link(&claude).is_ok()
        && std::fs::canonicalize(&claude)
            .ok()
            .is_some_and(|to| std::fs::canonicalize(&dir).is_ok_and(|dir| dir == to));
    let mut done = Vec::new();
    match action {
        "show" => return print(io, SKILL.to_string()),
        "install" => {
            if dir.exists() && !managed {
                if !force {
                    return Err(Fail::other(format!(
                        "{} exists and wasn't installed by messages; pass --force to replace it (the old one is kept as a backup)",
                        dir.display()
                    )));
                }
                let stamp = std::time::SystemTime::now()
                    .duration_since(std::time::UNIX_EPOCH)
                    .map_or(0, |d| d.as_secs());
                let backup = home.join(format!(".agents/messages-skill.bak-{stamp}"));
                std::fs::rename(&dir, &backup).map_err(failed)?;
                done.push(format!("kept the previous skill as {}", backup.display()));
            }
            std::fs::create_dir_all(&dir).map_err(failed)?;
            // The marker first and last: a crash in between leaves a skill that is this command's, and outdated.
            if !dir.join(MARKER).exists() {
                std::fs::write(dir.join(MARKER), "revision 0\n").map_err(failed)?;
            }
            let part = dir.join(".SKILL.md.part");
            std::fs::write(&part, SKILL).map_err(failed)?;
            std::fs::rename(&part, dir.join("SKILL.md")).map_err(failed)?;
            std::fs::write(dir.join(MARKER), format!("revision {SKILL_REVISION}\n")).map_err(failed)?;
            done.push(format!("installed {}", dir.display()));
            if home.join(".claude").is_dir() {
                if points_here {
                    done.push(format!("linked for Claude Code: {}", claude.display()));
                } else if claude.symlink_metadata().is_ok() {
                    done.push(format!("left {} alone (messages did not make it)", claude.display()));
                } else {
                    std::fs::create_dir_all(home.join(".claude/skills")).map_err(failed)?;
                    std::os::unix::fs::symlink("../../.agents/skills/messages", &claude).map_err(failed)?;
                    done.push(format!("linked for Claude Code: {}", claude.display()));
                }
            }
            // One skill is the point: each tool takes its own out, which touches only one it installed.
            for tool in tools {
                let removed = Command::new(&tool.program)
                    .args(["skill", "remove"])
                    .stdin(Stdio::null())
                    .output();
                if let Ok(output) = removed
                    && output.status.success()
                    && !String::from_utf8_lossy(&output.stdout).contains("no skill installed")
                {
                    done.push(format!(
                        "took out {}'s own skill, which this one covers (back with: {} skill install)",
                        tool.messenger.tool(),
                        tool.messenger.tool()
                    ));
                }
            }
        }
        "remove" => {
            if !dir.exists() {
                return print(io, "no skill installed\n".into());
            }
            if !managed {
                return Err(Fail::other(format!(
                    "{} wasn't installed by messages; remove it yourself",
                    dir.display()
                )));
            }
            if points_here {
                std::fs::remove_file(&claude).map_err(failed)?;
                done.push(format!("removed {}", claude.display()));
            }
            for file in ["SKILL.md", ".SKILL.md.part", MARKER] {
                let _ = std::fs::remove_file(dir.join(file));
            }
            std::fs::remove_dir(&dir).map_err(|_| {
                Fail::other(format!(
                    "left {}: it has files messages didn't put there",
                    dir.display()
                ))
            })?;
            done.push(format!("removed {}", dir.display()));
        }
        _ => return Err(Fail::usage("messages skill install [--force] | show | remove")),
    }
    print(io, done.join("\n") + "\n")
}

/// Brings an installed skill of this command's up to the one in this build, the first time a new build runs a
/// command. A courtesy: a failure is silent, and a skill that is not this command's is not touched.
fn refresh_skill() {
    let Some(home) = std::env::var_os("HOME").map(std::path::PathBuf::from) else {
        return;
    };
    let dir = home.join(".agents/skills/messages");
    let installed = std::fs::read_to_string(dir.join(MARKER))
        .ok()
        .and_then(|marker| marker.trim().strip_prefix("revision ")?.parse::<u32>().ok());
    if installed.is_some_and(|revision| revision < SKILL_REVISION) {
        let part = dir.join(".SKILL.md.part");
        if std::fs::write(&part, SKILL).is_ok() && std::fs::rename(&part, dir.join("SKILL.md")).is_ok() {
            let _ = std::fs::write(dir.join(MARKER), format!("revision {SKILL_REVISION}\n"));
        }
    }
}

/// FNV-1a, to notice that the skill changed.
#[cfg(test)]
fn checksum(text: &str) -> u64 {
    text.bytes().fold(0xcbf2_9ce4_8422_2325, |hash, byte| {
        (hash ^ u64::from(byte)).wrapping_mul(0x0100_0000_01b3)
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::tools::tests::{alone, fake, scratch};

    /// A stand-in tool that has these chats (`account id name`, a line each) and answers `chats`, with `--account`
    /// and `--query` as the tools do, and a search with one hit at `at`.
    fn tool(dir: &std::path::Path, messenger: Messenger, chats: &str, at: i64) -> Tool {
        let source = messenger.source();
        let rows = chats
            .lines()
            .map(|line| {
                let mut parts = line.splitn(3, ' ');
                let (account, id, name) = (parts.next().unwrap(), parts.next().unwrap(), parts.next().unwrap());
                format!(
                    r#"{{"account":"{account}","id":"{id}","name":"{name}","unread":{},"screen":"in","last":"2023-11-14T22:13:{:02}Z"}}"#,
                    name.ends_with('!'),
                    at % 60
                )
            })
            .collect::<Vec<_>>()
            .join("\n");
        fake(
            dir,
            messenger,
            &format!(
                r#"rows='{rows}'
account= query=
case "$1" in
chats)
  shift
  while [ $# -gt 0 ]; do case "$1" in --account) account=$2; shift ;; --query) query=$2; shift ;; esac; shift; done
  out=$(printf '%s\n' "$rows" | grep -F "\"account\":\"$account" | grep -iF "$query" | paste -sd, -)
  echo "{{\"ok\":true,\"data\":[$out],\"summary\":\"\",\"breadcrumbs\":[]}}" ;;
search) echo '{{"ok":true,"data":[{{"source":"{source}","account":"Home","id":"m","thread":"t","chat":"C","at":{at},"from":"F","text":"hi\u001b[2J"}}],"summary":"","breadcrumbs":[],"meta":{{"more":false,"limit":25}}}}' ;;
screener) echo '{{"ok":false,"error":{{"code":"error","kind":"other","message":"store locked"}}}}' >&2; exit 1 ;;
*) exit 9 ;;
esac"#
            ),
        )
    }

    /// Runs a command line as piped (or at a terminal), and gives what it came to with what it wrote.
    fn ran(tools: &[Tool], terminal: bool, line: &[&str]) -> (Outcome, String, String) {
        let (mut out, mut err) = (Vec::new(), Vec::new());
        let outcome = run(
            line.iter().map(|word| word.to_string()).collect(),
            tools,
            &mut Io {
                out: &mut out,
                err: &mut err,
                terminal,
            },
        );
        (
            outcome,
            String::from_utf8(out).unwrap(),
            String::from_utf8(err).unwrap(),
        )
    }

    fn three(name: &str) -> Vec<Tool> {
        let dir = scratch(name);
        vec![
            tool(
                &dir,
                Messenger::WhatsApp,
                "Home 1@s.whatsapp.net Dana Lee\nHome 9@g.us Book club!",
                1_700_000_000_005,
            ),
            tool(
                &dir,
                Messenger::Telegram,
                "Home user7 Sam Rivera\nWork user8 Dana Lee",
                1_700_000_000_030,
            ),
            tool(&dir, Messenger::Signal, "Home 3 Kim Park!", 1_700_000_000_010),
        ]
    }

    fn line(words: &[&str]) -> Vec<String> {
        words.iter().map(|word| word.to_string()).collect()
    }

    #[test]
    fn a_bare_word_is_a_command_and_a_link_is_not() {
        for command in ["chats", "mark-read", "help", "--help", "-h", "bogus"] {
            assert!(is_command(command), "{command}");
        }
        for not_one in [
            "messages:screener",
            "messages:chat/whatsapp/Home/1",
            "--gapplication-service",
            "",
            "a/b",
        ] {
            assert!(!is_command(not_one), "{not_one}");
        }
    }

    #[test]
    fn chats_are_every_messengers_newest_first() {
        let _alone = alone();
        let tools = three("cli-chats");
        let (outcome, out, err) = ran(&tools, false, &["chats"]);
        assert_eq!((outcome, err.as_str()), (Outcome::Exit(0), ""));
        assert!(out.starts_with(r#"{"ok":true,"data":["#), "{out}");
        let answer: Value = serde_json::from_str(&out).unwrap();
        let named: Vec<(&str, &str)> = answer["data"]
            .as_array()
            .unwrap()
            .iter()
            .map(|row| (row["messenger"].as_str().unwrap(), row["name"].as_str().unwrap()))
            .collect();
        assert_eq!(
            named,
            [
                ("telegram", "Sam Rivera"),
                ("telegram", "Dana Lee"),
                ("signal", "Kim Park!"),
                ("whatsapp", "Dana Lee"),
                ("whatsapp", "Book club!")
            ]
        );
        assert_eq!(answer["summary"], "5 chats");
        // The front's own flags, and the tools' output flags answered here.
        assert_eq!(ran(&tools, false, &["chats", "--unread", "--count"]).1, "2\n");
        assert_eq!(
            ran(&tools, false, &["chats", "--limit", "1", "--ids-only"]).1,
            "user7\n"
        );
        assert_eq!(
            ran(&tools, false, &["chats", "--messenger", "signal", "--count"]).1,
            "1\n"
        );
        assert_eq!(ran(&tools, false, &["chats", "--query", "dana", "--count"]).1, "2\n");
        let (_, text, _) = ran(&tools, true, &["chats", "--limit", "1"]);
        assert!(
            text.starts_with("LAST") && text.contains("telegram   Home     Sam Rivera"),
            "{text}"
        );
        let (outcome, _, err) = ran(&tools, false, &["chats", "--json", "--count"]);
        assert_eq!(outcome, Outcome::Exit(1));
        assert!(err.starts_with(r#"{"ok":false,"error":{"code":"usage""#), "{err}");
    }

    #[test]
    fn a_search_keeps_the_newest_of_every_messengers_hits() {
        let _alone = alone();
        let tools = three("cli-search");
        let (_, out, _) = ran(&tools, false, &["search", "hi", "--limit", "2"]);
        let answer: Value = serde_json::from_str(&out).unwrap();
        let from: Vec<&str> = answer["data"]
            .as_array()
            .unwrap()
            .iter()
            .map(|row| row["messenger"].as_str().unwrap())
            .collect();
        assert_eq!(from, ["telegram", "signal"]);
        assert_eq!(answer["meta"], json!({"more": true, "limit": 2}));
        // At a terminal, what someone wrote cannot move the cursor or clear the screen.
        let (_, text, _) = ran(&tools, true, &["search", "hi"]);
        assert!(text.contains("F: hi [2J") && !text.contains('\u{1b}'), "{text:?}");
    }

    #[test]
    fn a_messenger_that_fails_is_a_warning_while_another_answers() {
        let _alone = alone();
        let dir = scratch("cli-warn");
        let failing = tool(&dir, Messenger::WhatsApp, "Home 1 Dana Lee", 1);
        let answering = fake(
            &dir,
            Messenger::Telegram,
            r#"echo '{"ok":true,"data":[{"account":"Home","id":"chat9","name":"Free Coins","state":"waiting"}],"summary":"","breadcrumbs":[]}'"#,
        );
        let (outcome, out, _) = ran(&[failing.clone(), answering], false, &["screener"]);
        assert_eq!(outcome, Outcome::Exit(0));
        let answer: Value = serde_json::from_str(&out).unwrap();
        assert_eq!(answer["data"][0]["messenger"], "telegram");
        assert_eq!(answer["meta"]["warnings"], json!(["wacli: store locked"]));
        // With nobody to answer, it is the failure.
        let (outcome, out, err) = ran(&[failing], false, &["screener"]);
        assert_eq!((outcome, out.as_str()), (Outcome::Exit(1), ""));
        assert!(err.contains("wacli: store locked"), "{err}");
    }

    #[test]
    fn a_command_about_a_chat_becomes_its_tools() {
        let _alone = alone();
        let tools = three("cli-target");
        let to = |messenger: Messenger, words: &[&str]| {
            Outcome::Run(
                tools.iter().find(|t| t.messenger == messenger).unwrap().clone(),
                line(words),
            )
        };
        // By a name one chat has: named to its tool by its id and its account.
        assert_eq!(
            ran(&tools, false, &["read", "--chat", "sam rivera", "--limit", "5"]).0,
            to(
                Messenger::Telegram,
                &["messages", "--chat", "user7", "--limit", "5", "--account", "Home"]
            )
        );
        // By an id, with the output flags left for the tool.
        assert_eq!(
            ran(
                &tools,
                false,
                &["send", "text", "--to=3", "--message", "Dana Lee", "--json"]
            )
            .0,
            to(
                Messenger::Signal,
                &[
                    "send",
                    "text",
                    "--to=3",
                    "--message",
                    "Dana Lee",
                    "--json",
                    "--account",
                    "Home"
                ]
            )
        );
        // A name two messengers have is nobody's until one is said.
        let (outcome, _, err) = ran(&tools, false, &["mark-read", "--chat", "Dana Lee"]);
        assert_eq!(outcome, Outcome::Exit(8));
        assert!(
            err.contains(r#""code":"ambiguous""#)
                && err.contains("whatsapp Dana Lee")
                && err.contains("telegram Dana Lee"),
            "{err}"
        );
        assert_eq!(
            ran(
                &tools,
                false,
                &["mark-read", "--chat", "Dana Lee", "--messenger", "telegram"]
            )
            .0,
            to(Messenger::Telegram, &["mark-read", "--chat", "Dana Lee"])
        );
        assert_eq!(
            ran(&tools, false, &["mark-read", "--chat", "Dana Lee", "--account", "Work"]).0,
            to(
                Messenger::Telegram,
                &["mark-read", "--chat", "user8", "--account", "Work"]
            )
        );
        // Part of a name only one messenger has anything like: its tool reads it.
        assert_eq!(
            ran(&tools, false, &["archive", "--chat", "book"]).0,
            to(Messenger::WhatsApp, &["archive", "--chat", "book"])
        );
        let (outcome, _, err) = ran(&tools, false, &["read", "--chat", "nobody"]);
        assert_eq!(outcome, Outcome::Exit(2));
        assert!(err.contains(r#""code":"not_found""#), "{err}");
        assert_eq!(ran(&tools, false, &["read"]).0, Outcome::Exit(1));
        // A draft's id and a search hit's, and a Screener decision's chat.
        assert_eq!(
            ran(&tools, false, &["draft", "send", "Work/user8"]).0,
            to(Messenger::Telegram, &["draft", "send", "Work/user8"])
        );
        assert_eq!(
            ran(&tools, false, &["open", "Home/1@s.whatsapp.net#M5"]).0,
            to(Messenger::WhatsApp, &["open", "Home/1@s.whatsapp.net#M5"])
        );
        assert_eq!(ran(&tools, false, &["open", "Home/nothing"]).0, Outcome::Exit(2));
        assert_eq!(
            ran(&tools, false, &["screener", "approve", "Kim Park!"]).0,
            to(Messenger::Signal, &["screener", "approve", "3", "--account", "Home"])
        );
        assert_eq!(
            ran(&tools, false, &["screener", "approve", "Kim Park!", "Sam Rivera"]).0,
            Outcome::Exit(1)
        );
        // One messenger's own commands go to it only by name.
        assert_eq!(ran(&tools, false, &["auth"]).0, Outcome::Exit(1));
        assert_eq!(
            ran(&tools, false, &["backfill", "--messenger", "wacli", "--chat", "x"]).0,
            to(Messenger::WhatsApp, &["backfill", "--chat", "x"])
        );
        // With one tool installed there is nothing to find.
        assert_eq!(
            ran(&tools[..1], false, &["read", "--chat", "anyone at all"]).0,
            Outcome::Run(tools[0].clone(), line(&["messages", "--chat", "anyone at all"]))
        );
    }

    #[test]
    fn nothing_installed_is_said_and_help_needs_no_tool() {
        let (outcome, _, err) = ran(&[], true, &["chats"]);
        assert_eq!(outcome, Outcome::Exit(1));
        assert!(err.starts_with("Error: no messenger's tool is installed"), "{err}");
        let (outcome, _, err) = ran(&[], false, &["chats", "--messenger", "icq"]);
        assert_eq!(outcome, Outcome::Exit(1));
        assert!(err.contains("no messenger is"), "{err}");
        let (outcome, text, _) = ran(&[], true, &["--help"]);
        assert_eq!(outcome, Outcome::Exit(0));
        assert!(
            text.contains("COMMANDS") && text.contains("messages read --chat CHAT"),
            "{text}"
        );
        let (_, out, _) = ran(&[], false, &["commands"]);
        let answer: Value = serde_json::from_str(&out).unwrap();
        assert_eq!(answer["data"].as_array().unwrap().len(), COMMANDS.len());
        let (outcome, text, _) = ran(&[], true, &["read", "--help"]);
        assert_eq!(outcome, Outcome::Exit(0));
        assert!(text.contains("messages read --chat CHAT [--limit N]"), "{text}");
        let (outcome, _, err) = ran(&[], true, &["bogus"]);
        assert_eq!(outcome, Outcome::Exit(1));
        assert!(err.starts_with("Error: no messenger's tool is installed"), "{err}");
    }

    /// The skill names every command, and a change to it comes with a higher revision.
    #[test]
    fn the_skill_names_every_command_and_has_its_revision() {
        for (name, ..) in COMMANDS {
            if !matches!(name, "help" | "commands" | "skill" | "sync" | "auth") {
                assert!(
                    SKILL.contains(&format!("messages {name}")) || SKILL.contains(&format!(" {name} ")),
                    "{name}"
                );
            }
        }
        assert!(SKILL.contains("## Limits"));
        assert_eq!(
            checksum(SKILL),
            SKILL_CHECKSUM,
            "the skill changed: raise SKILL_REVISION and set SKILL_CHECKSUM to this"
        );
    }
}
