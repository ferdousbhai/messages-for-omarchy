//! Times and one-line summaries as the window shows them, in the language Omarchy is set to. They are written again
//! after a switch of language by whatever shows them.

use gtk::glib;
use omui::i18n::{format_datetime, format_time_short};
use omui::tr;

#[cfg(test)]
use crate::tools::Chat;
use crate::tools::{Draft, Message, Quote};

/// A time in a list (unix seconds), formatted relative to `now` so building many rows queries the local clock once.
pub fn short_time_at(seconds: i64, now: Option<&glib::DateTime>) -> String {
    let (Ok(when), Some(now)) = (glib::DateTime::from_unix_local(seconds), now) else {
        return String::new();
    };
    let age = now.difference(&when).as_seconds();
    if when.ymd() == now.ymd() {
        format_time_short(&when)
    } else if (0..6 * 24 * 3600).contains(&age) {
        format_datetime(&when, &tr("%a"))
    } else if when.year() == now.year() {
        // Short, as a list has little room: "Nov 28".
        format_datetime(&when, &tr("%b %-d"))
    } else {
        format_datetime(&when, &tr("%Y-%m-%d"))
    }
}

/// A time in a list (unix seconds): the time of day for today, the weekday within the last week, the day and month
/// this year, and the whole date before that.
#[cfg(test)]
pub fn short_time(seconds: i64) -> String {
    short_time_at(seconds, glib::DateTime::now_local().ok().as_ref())
}

/// The time of day of an already-decoded local timestamp.
pub fn clock_of(when: &glib::DateTime) -> String {
    format_time_short(when)
}

/// The time of day of a message (unix ms).
#[cfg(test)]
pub fn clock(ms: i64) -> String {
    glib::DateTime::from_unix_local(ms.div_euclid(1000))
        .map(|when| clock_of(&when))
        .unwrap_or_default()
}

/// A comparable day identifier for an already-decoded local timestamp.
pub fn day_number(when: &glib::DateTime) -> i64 {
    i64::from(when.year()) * 1000 + i64::from(when.day_of_year())
}

/// The day divider text for an already-decoded local timestamp, relative to `now` (queried once per render).
pub fn day_label(when: &glib::DateTime, now: Option<&glib::DateTime>) -> String {
    let Some(now) = now else {
        return String::new();
    };
    if when.ymd() == now.ymd() {
        tr("Today")
    } else if when.year() == now.year() {
        format_datetime(when, &tr("%A, %B %-d"))
    } else {
        format_datetime(when, &tr("%A, %B %-d %Y"))
    }
}

/// The day's number for a message (unix ms), without formatting a string.
pub fn day_number_ms(ms: i64) -> i64 {
    glib::DateTime::from_unix_local(ms.div_euclid(1000))
        .map(|when| day_number(&when))
        .unwrap_or(0)
}

/// The day a message was sent (unix ms), for the line between two days of a conversation, and the day's number to
/// tell two days apart by.
#[cfg(test)]
pub fn day(ms: i64) -> (i64, String) {
    let (Ok(when), Ok(now)) = (
        glib::DateTime::from_unix_local(ms.div_euclid(1000)),
        glib::DateTime::now_local(),
    ) else {
        return (0, String::new());
    };
    (day_number(&when), day_label(&when, Some(&now)))
}

/// One line of any text: its line ends and tabs as spaces, and no more of it than a row shows.
pub fn one_line(text: &str) -> String {
    let mut line = String::new();
    for word in text.split_whitespace().take(60) {
        if !line.is_empty() {
            line.push(' ');
        }
        line.push_str(word);
    }
    match line.char_indices().nth(240) {
        Some((end, _)) => format!("{}…", &line[..end]),
        None => line,
    }
}

/// What a message is in a few words when it has none of its own: a file, a deleted message.
fn without_words(kind: &str, text: &str) -> String {
    match kind {
        "delete" => tr("Message deleted"),
        "media" if text.trim().is_empty() => tr("Attachment"),
        _ => one_line(text),
    }
}

/// A chat's line in the list from its newest message fields: who wrote last and what.
pub fn preview_parts(group: bool, last_from: &str, last_from_me: bool, last_kind: &str, last_text: &str) -> String {
    let what = without_words(last_kind, last_text);
    if last_kind == "system" || last_kind.is_empty() {
        what
    } else if last_from_me {
        omui::tr!("You: {}", what)
    } else if group && !last_from.is_empty() {
        omui::tr!("{}: {}", one_line(last_from), what)
    } else {
        what
    }
}

/// A chat's line in the list: who wrote last and what.
#[cfg(test)]
pub fn preview(chat: &Chat) -> String {
    preview_parts(
        chat.group,
        &chat.last_from,
        chat.last_from_me,
        &chat.last_kind,
        &chat.last_text,
    )
}

/// The name of the file a draft sends.
fn draft_file(draft: &Draft) -> String {
    let name = std::path::Path::new(&draft.file).file_name();
    one_line(&name.map(|name| name.to_string_lossy().to_string()).unwrap_or_default())
}

/// A chat's line in the list while a draft waits in it: the draft, in place of who wrote last.
pub fn draft_preview(draft: &Draft) -> String {
    let words = one_line(&draft.text);
    match (draft.file.is_empty(), words.is_empty()) {
        (true, _) => omui::tr!("Draft: {}", words),
        (false, true) => omui::tr!("Draft: {}", draft_file(draft)),
        (false, false) => omui::tr!("Draft: {}", format!("{} · {}", draft_file(draft), words)),
    }
}

/// The line over the message box while it holds a draft.
pub fn draft_mark(draft: &Draft) -> String {
    if draft.file.is_empty() {
        tr("Draft")
    } else {
        omui::tr!("Draft · sends {}", draft_file(draft))
    }
}

/// Strips the 8-digit sequence prefix (`00000439-`) WhatsApp archive filenames carry.
fn clean_media_name(file: &str) -> String {
    let base = std::path::Path::new(file)
        .file_name()
        .map(|n| n.to_string_lossy().to_string())
        .unwrap_or_default();
    let trimmed = if base.len() > 9 && base.as_bytes()[8] == b'-' && base.as_bytes()[..8].iter().all(u8::is_ascii_digit)
    {
        &base[9..]
    } else {
        &base
    };
    one_line(trimmed)
}

/// The line over the message box while replying to `message` (quoting it).
pub fn reply_mark(message: &Message) -> String {
    let who = if message.from_me {
        tr("You")
    } else {
        one_line(&message.from)
    };
    let words = one_line(&message.text);
    let file = if message.media.is_empty() {
        String::new()
    } else {
        clean_media_name(&message.media)
    };
    let what = match (file.is_empty(), words.is_empty()) {
        (true, false) => words,
        (false, true) => file,
        (false, false) => format!("{file} · {words}"),
        (true, true) if message.kind == "media" => tr("Attachment"),
        (true, true) => String::new(),
    };
    match (who.is_empty(), what.is_empty()) {
        (true, true) => tr("Replying to a message"),
        (false, true) => omui::tr!("Replying to {}", who),
        (true, false) => omui::tr!("Replying to {}", what),
        (false, false) => omui::tr!("Replying to {} · {}", who, what),
    }
}

/// Sender label inside a message bubble's quoted-reply header.
pub fn quote_sender(quote: &Quote) -> String {
    if quote.from_me {
        tr("You")
    } else {
        one_line(&quote.from)
    }
}

/// One-line content snippet inside a message bubble's quoted-reply header.
pub fn quote_snippet(quote: &Quote) -> String {
    let words = one_line(&quote.text);
    let file = if quote.file.is_empty() {
        String::new()
    } else {
        clean_media_name(&quote.file)
    };
    match (file.is_empty(), words.is_empty()) {
        (true, false) => words,
        (false, true) => file,
        (false, false) => format!("{file} · {words}"),
        (true, true) => tr("Replied to a message"),
    }
}

/// A message's words in its bubble, when it has none: a file that was not saved, a deleted message.
pub fn placeholder(message: &Message) -> Option<String> {
    match message.kind.as_str() {
        "delete" => Some(tr("This message was deleted")),
        "media" if message.media.is_empty() && message.text.trim().is_empty() => Some(tr("Attachment not saved")),
        _ => None,
    }
}

/// What a conversation does with a saved file, which its name's ending says.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Attachment {
    /// Shown, scaled down.
    Picture,
    /// Played where it is, at a press: a voice message, a song.
    Audio,
    /// Played where it is too, with its picture.
    Video,
    /// A button that opens it.
    File,
}

pub fn attachment(file: &str) -> Attachment {
    let ending = std::path::Path::new(file)
        .extension()
        .map(|e| e.to_string_lossy().to_lowercase())
        .unwrap_or_default();
    match ending.as_str() {
        "jpg" | "jpeg" | "png" | "webp" | "gif" => Attachment::Picture,
        "opus" | "ogg" | "oga" | "mp3" | "m4a" | "aac" | "wav" | "flac" => Attachment::Audio,
        "mp4" | "mov" | "webm" | "mkv" | "m4v" | "3gp" => Attachment::Video,
        _ => Attachment::File,
    }
}

/// How far a recording has played and how long it is, as Strata writes it under a preview: `0:07/1:12`. Both are
/// in microseconds, which GTK counts a stream in; one whose length is not known yet is `0:00`.
pub fn played(at: i64, of: i64) -> String {
    let minutes = |microseconds: i64| {
        let seconds = microseconds.max(0) / 1_000_000;
        format!("{}:{:02}", seconds / 60, seconds % 60)
    };
    format!("{}/{}", minutes(at), minutes(of))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::tools::{Messenger, Screen};

    fn chat(kind: &str, text: &str, from_me: bool, group: bool) -> Chat {
        Chat {
            messenger: Messenger::Signal,
            account: "Home".into(),
            id: "1".into(),
            name: "Book club".into(),
            group,
            self_chat: false,
            read_only: false,
            rich: true,
            last: 1,
            unread: false,
            muted: false,
            archived: false,
            screen: Screen::In,
            last_from: "Dana Lee".into(),
            last_from_me: from_me,
            last_kind: kind.into(),
            last_text: text.into(),
        }
    }

    #[test]
    fn a_preview_is_one_line_saying_who_and_what() {
        let _language = omui::i18n::lock_language();
        assert_eq!(
            preview(&chat("text", "see you\n\tat  one", false, false)),
            "see you at one"
        );
        assert_eq!(preview(&chat("text", "see you", false, true)), "Dana Lee: see you");
        assert_eq!(preview(&chat("text", "on my way", true, true)), "You: on my way");
        assert_eq!(preview(&chat("media", "", false, false)), "Attachment");
        assert_eq!(preview(&chat("media", "the menu", true, false)), "You: the menu");
        assert_eq!(preview(&chat("delete", "", false, true)), "Dana Lee: Message deleted");
        assert_eq!(
            preview(&chat("system", "Dana Lee added you", false, true)),
            "Dana Lee added you"
        );
        let long = preview(&chat("text", &"é".repeat(1000), false, false));
        assert_eq!(long.chars().count(), 241);
    }

    #[test]
    fn times_follow_how_old_they_are() {
        let _language = omui::i18n::lock_language();
        // 2021-06-15 12:00 UTC: a past year is a whole date, whatever the zone.
        assert!(short_time(1_623_758_400).starts_with("2021-"));
        assert!(clock(1_623_758_400_000).contains(':'));
        let (number, text) = day(1_623_758_400_000);
        assert!(number > 2_021_000 && text.contains("2021"), "{number} {text}");
        assert_ne!(day(1_623_758_400_000).0, day(1_623_758_400_000 + 2 * 86_400_000).0);
        assert_eq!(short_time(i64::MAX), "");
    }

    #[test]
    fn a_file_is_played_shown_or_opened_by_its_ending() {
        assert_eq!(attachment("/a/PTT-0001.opus"), Attachment::Audio);
        assert_eq!(attachment("/a/Song.MP3"), Attachment::Audio);
        assert_eq!(attachment("/a/VID-0001.mp4"), Attachment::Video);
        assert_eq!(attachment("/a/clip.MOV"), Attachment::Video);
        assert_eq!(attachment("/a/IMG-0001.jpg"), Attachment::Picture);
        assert_eq!(attachment("/a/menu.pdf"), Attachment::File);
        assert_eq!(attachment("/a/mp4"), Attachment::File);
        assert_eq!(attachment(""), Attachment::File);
    }

    #[test]
    fn a_recording_says_how_far_it_played_of_how_long() {
        assert_eq!(played(0, 0), "0:00/0:00");
        assert_eq!(played(7_900_000, 72_000_000), "0:07/1:12");
        assert_eq!(played(3_600_000_000, 3_725_000_000), "60:00/62:05");
        assert_eq!(played(-5, -1), "0:00/0:00");
    }

    #[test]
    fn reply_mark_names_sender_clean_attachment_and_snippet() {
        let _language = omui::i18n::lock_language();
        let make = |from: &str, from_me: bool, kind: &str, text: &str, media: &str| Message {
            account: "Home".into(),
            id: "M1".into(),
            thread: "w1".into(),
            at: 1_000,
            from: from.into(),
            from_me,
            kind: kind.into(),
            text: text.into(),
            media: media.into(),
            edited: false,
            reactions: vec![],
            quote: None,
        };
        assert_eq!(
            reply_mark(&make("Alex", true, "media", "Here is the NIB", "/a/00000439-NIB.pdf")),
            "Replying to You · NIB.pdf · Here is the NIB"
        );
        assert_eq!(
            reply_mark(&make("Alex", true, "media", "", "/a/00000439-NIB.pdf")),
            "Replying to You · NIB.pdf"
        );
        assert_eq!(
            reply_mark(&make("Dana Lee", false, "text", "See you\nat one", "")),
            "Replying to Dana Lee · See you at one"
        );
        assert_eq!(reply_mark(&make("", false, "text", "", "")), "Replying to a message");

        let q = Quote {
            id: "42".into(),
            from: "Sam Rivera".into(),
            from_me: false,
            text: "See you\nat one".into(),
            file: "itinerary.pdf".into(),
        };
        assert_eq!(quote_sender(&q), "Sam Rivera");
        assert_eq!(quote_snippet(&q), "itinerary.pdf · See you at one");
        assert_eq!(
            quote_sender(&Quote {
                from_me: true,
                ..Default::default()
            }),
            "You"
        );
        assert_eq!(quote_snippet(&Quote::default()), "Replied to a message");
    }
}
