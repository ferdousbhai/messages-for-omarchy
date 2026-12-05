//! GitHub's notifications, asked of the `gh` command with its own sign-in and given as the tools give chats: the
//! ones the owner takes part in (a mention, a review asked of them, an issue or pull request of theirs, one they are
//! assigned or wrote in), each with its newest comment. Nothing is written but "read" and "done". No GTK in this file.
//!
//! What GitHub answers is other people's words: parsed as JSON and shown as plain text. A notification's ID becomes
//! part of an address, so only digits are ever taken for one.

use std::collections::HashMap;
use std::path::Path;
use std::process::{Command, Stdio};
use std::sync::Mutex;

use serde_json::Value;

use crate::tools::{Account, Chat, Error, Message, Messenger, Screen, Standing, unix_seconds};

/// How many notifications are listed: the ones written in last.
const LISTED: usize = 50;
/// How much of a comment is kept.
const KEPT: usize = 8000;

/// The newest comment of a listed notification, as of when the notification was last written in.
#[derive(Clone, Default)]
struct Comment {
    updated: String,
    from: String,
    text: String,
    url: String,
}

/// What the last listing held, so that the next asks GitHub only for the threads that changed, and a conversation
/// is shown without asking again.
#[derive(Default)]
struct Known {
    login: String,
    comments: HashMap<String, Comment>,
    chats: Vec<Chat>,
}

static KNOWN: Mutex<Option<Known>> = Mutex::new(None);

fn known<T>(with: impl FnOnce(&mut Known) -> T) -> T {
    let mut guard = KNOWN.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
    with(guard.get_or_insert_with(Known::default))
}

/// Runs `gh` with `args` and gives what it printed.
fn gh(program: &Path, args: &[&str]) -> Result<Vec<u8>, Error> {
    let output = Command::new(program)
        .args(args)
        .env("GH_PROMPT_DISABLED", "1")
        .env("NO_COLOR", "1")
        .stdin(Stdio::null())
        .output()
        .map_err(|e| Error::Broken(format!("gh: {e}")))?;
    if output.status.success() {
        return Ok(output.stdout);
    }
    let said = String::from_utf8_lossy(&output.stderr);
    if said.contains("gh auth login") || said.contains("HTTP 401") {
        return Err(Error::Said(
            "gh is not signed in to GitHub: run `gh auth login` in a terminal".into(),
        ));
    }
    let last = said
        .lines()
        .rev()
        .find(|line| !line.trim().is_empty())
        .unwrap_or("gh failed");
    Err(Error::Said(last.trim().to_string()))
}

fn json(printed: &[u8]) -> Result<Value, Error> {
    serde_json::from_slice(printed).map_err(|_| Error::Broken("gh gave an answer that could not be read".into()))
}

/// The account `gh` is signed in as; asked once.
fn login(program: &Path) -> Result<String, Error> {
    let have = known(|k| k.login.clone());
    if !have.is_empty() {
        return Ok(have);
    }
    let user = json(&gh(program, &["api", "user"])?)?;
    let login = user["login"].as_str().unwrap_or_default().to_string();
    if login.is_empty() {
        return Err(Error::Broken("gh did not say who is signed in".into()));
    }
    known(|k| k.login = login.clone());
    Ok(login)
}

/// Whether `id` is a notification's: digits only.
fn is_id(id: &str) -> bool {
    !id.is_empty() && id.len() <= 32 && id.bytes().all(|b| b.is_ascii_digit())
}

/// The page of a notification's subject, from its address in the API; its repository's where it has none there.
fn page(api: &str, kind: &str, repo: &str) -> String {
    const WEB: &str = "https://github.com/";
    if let Some(rest) = api.strip_prefix("https://api.github.com/repos/") {
        let parts: Vec<&str> = rest.split('/').collect();
        if let [owner, name, what, which] = parts[..] {
            match what {
                "issues" => return format!("{WEB}{rest}"),
                "pulls" => return format!("{WEB}{owner}/{name}/pull/{which}"),
                "commits" => return format!("{WEB}{owner}/{name}/commit/{which}"),
                _ => {}
            }
        }
    }
    if !repo.starts_with(WEB) {
        return String::new();
    }
    match kind {
        "Discussion" => format!("{repo}/discussions"),
        "Release" => format!("{repo}/releases"),
        "CheckSuite" => format!("{repo}/actions"),
        _ => repo.to_string(),
    }
}

/// "<repository>#<number>: <title>", the number only for an issue or a pull request.
fn name(thread: &Value) -> String {
    let full = thread["repository"]["full_name"].as_str().unwrap_or_default();
    let repo = full.rsplit('/').next().unwrap_or(full);
    let api = thread["subject"]["url"].as_str().unwrap_or_default();
    let mut parts = api.rsplit('/');
    let number = match (parts.next(), parts.next()) {
        (Some(number), Some("issues" | "pulls")) if is_id(number) => format!("#{number}"),
        _ => String::new(),
    };
    format!(
        "{repo}{number}: {}",
        thread["subject"]["title"].as_str().unwrap_or_default()
    )
}

/// The comment at `api`: who wrote it and what it says. One that cannot be read (deleted, or a kind with no text)
/// is empty.
fn comment(program: &Path, api: &str) -> Comment {
    let Ok(Ok(value)) = gh(program, &["api", api]).map(|printed| json(&printed)) else {
        return Comment::default();
    };
    let from = value["user"]["login"].as_str().or(value["author"]["login"].as_str());
    let mut text = value["body"]
        .as_str()
        .unwrap_or_default()
        .replace("\r\n", "\n")
        .trim()
        .to_string();
    if text.len() > KEPT {
        let mut end = KEPT;
        while !text.is_char_boundary(end) {
            end -= 1;
        }
        text.truncate(end);
        text.push('…');
    }
    Comment {
        updated: String::new(),
        from: from.unwrap_or_default().to_string(),
        text,
        url: value["html_url"].as_str().unwrap_or_default().to_string(),
    }
}

/// The notifications the account takes part in that are not marked done, read or not, the one written in last
/// first.
pub fn chats(program: &Path) -> Result<Vec<Chat>, Error> {
    let login = login(program)?;
    let per_page = format!("per_page={LISTED}");
    let listed = json(&gh(
        program,
        &[
            "api",
            "--method",
            "GET",
            "notifications",
            "-f",
            "participating=true",
            "-f",
            "all=true",
            "-f",
            &per_page,
        ],
    )?)?;
    let threads: Vec<&Value> = listed.as_array().map(|list| list.iter().collect()).unwrap_or_default();
    let had = known(|k| k.comments.clone());
    // Only the threads written in since the last listing are asked for, a few at a time.
    let wanted: Vec<(String, String, String)> = threads
        .iter()
        .filter_map(|thread| {
            let id = thread["id"].as_str()?.to_string();
            let updated = thread["updated_at"].as_str().unwrap_or_default().to_string();
            let subject = &thread["subject"];
            let api = subject["latest_comment_url"].as_str().or(subject["url"].as_str())?;
            let fresh = had.get(&id).is_some_and(|comment| comment.updated == updated);
            (!fresh && api.starts_with("https://api.github.com/")).then(|| (id, updated, api.to_string()))
        })
        .collect();
    let mut comments: HashMap<String, Comment> = HashMap::new();
    for few in wanted.chunks(8) {
        std::thread::scope(|scope| {
            let asked: Vec<_> = few
                .iter()
                .map(|(id, updated, api)| (id, updated, scope.spawn(move || comment(program, api))))
                .collect();
            for (id, updated, answer) in asked {
                let mut comment = answer.join().unwrap_or_default();
                comment.updated = updated.clone();
                comments.insert(id.clone(), comment);
            }
        });
    }
    let mut chats = Vec::with_capacity(threads.len());
    let mut kept: HashMap<String, Comment> = HashMap::new();
    for thread in threads {
        let Some(id) = thread["id"].as_str().filter(|id| is_id(id)) else {
            continue;
        };
        let comment = comments.remove(id).or_else(|| had.get(id).cloned()).unwrap_or_default();
        let subject = &thread["subject"];
        let url = Some(comment.url.clone())
            .filter(|url| url.starts_with("https://github.com/"))
            .unwrap_or_else(|| {
                page(
                    subject["url"].as_str().unwrap_or_default(),
                    subject["type"].as_str().unwrap_or_default(),
                    thread["repository"]["html_url"].as_str().unwrap_or_default(),
                )
            });
        chats.push(Chat {
            messenger: Messenger::GitHub,
            account: login.clone(),
            id: id.to_string(),
            name: name(thread),
            // Several people write in a thread: who wrote is said, as in a group.
            group: true,
            last: unix_seconds(thread["updated_at"].as_str().unwrap_or_default()),
            unread: thread["unread"].as_bool().unwrap_or(false),
            muted: false,
            archived: false,
            screen: Screen::In,
            last_from_me: comment.from.eq_ignore_ascii_case(&login),
            last_from: comment.from.clone(),
            last_kind: if comment.text.is_empty() {
                String::new()
            } else {
                "text".into()
            },
            last_text: comment.text.clone(),
            url,
        });
        kept.insert(id.to_string(), comment);
    }
    known(|k| {
        k.comments = kept;
        k.chats = chats.clone();
    });
    Ok(chats)
}

/// A notification's newest comment, as the one message of its conversation: the rest is on its page. One GitHub
/// gives no words for (a discussion, a check) is its title, as a system line.
pub fn messages(program: &Path, chat: &str) -> Result<Vec<Message>, Error> {
    let find = || known(|k| k.chats.iter().find(|c| c.id == chat).cloned());
    let found = match find() {
        Some(found) => found,
        None => {
            chats(program)?;
            find().ok_or_else(|| Error::Said("GitHub no longer lists this notification".into()))?
        }
    };
    let words = !found.last_text.is_empty();
    Ok(vec![Message {
        source: Messenger::GitHub.source().into(),
        account: found.account,
        id: format!("{}:{}", found.id, found.last),
        thread: found.id,
        at: found.last * 1000,
        from: found.last_from,
        from_me: found.last_from_me,
        kind: if words { "text".into() } else { "system".into() },
        text: if words { found.last_text } else { found.name.clone() },
        chat: found.name,
        media: String::new(),
    }])
}

fn thread(program: &Path, method: &str, chat: &str) -> Result<(), Error> {
    if !is_id(chat) {
        return Err(Error::Broken("not a notification's ID".into()));
    }
    gh(
        program,
        &["api", "--method", method, &format!("notifications/threads/{chat}")],
    )
    .map(drop)
}

/// Tells GitHub the notification was read, as opening it there does.
pub fn mark_read(program: &Path, chat: &str) -> Result<(), Error> {
    thread(program, "PATCH", chat)
}

/// Marks the notification done, which takes it out of the inbox on GitHub. There is no way back.
pub fn done(program: &Path, chat: &str) -> Result<(), Error> {
    thread(program, "DELETE", chat)?;
    known(|k| {
        k.chats.retain(|c| c.id != chat);
        k.comments.remove(chat);
    });
    Ok(())
}

/// Whether `gh` is signed in, and as whom.
pub fn doctor(program: &Path) -> Standing {
    let (name, problems) = match login(program) {
        Ok(login) => (login, Vec::new()),
        Err(e) => (String::new(), vec![e.to_string()]),
    };
    let fine = problems.is_empty();
    Standing {
        sync_running: fine,
        accounts: vec![Account {
            name,
            linked: fine,
            connected: fine,
            problems,
        }],
    }
}

#[cfg(test)]
pub(crate) fn forget() {
    *KNOWN.lock().unwrap_or_else(|poisoned| poisoned.into_inner()) = None;
}
