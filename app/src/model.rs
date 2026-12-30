//! What the window shows, worked out from what the tools say: every messenger's chats as one list, which of them
//! each view holds, the counts beside the views, and an open conversation kept current as its messages change. No
//! GTK in this file.

use std::collections::{HashMap, HashSet, VecDeque};

use crate::tools::{Chat, Draft, Message, Messenger, Screen};

/// A chat among all the messengers' chats.
#[derive(Clone, Debug, PartialEq, Eq, Hash)]
pub struct Key {
    pub messenger: Messenger,
    pub account: String,
    pub id: String,
}

impl Chat {
    pub fn key(&self) -> Key {
        Key {
            messenger: self.messenger,
            account: self.account.clone(),
            id: self.id.clone(),
        }
    }

    /// Whether it is one of the unread chats the bar counts: let in, unread, and neither muted nor archived.
    pub fn counts(&self) -> bool {
        self.screen == Screen::In && self.unread && !self.muted && !self.archived
    }
}

/// One of the lists the sidebar offers.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum View {
    /// The chats that wait for a yes or a no.
    Screener,
    /// The chats with messages you haven't read, as the bar counts them: let in, and not muted or archived.
    Unread,
    /// Every messenger's chats that were let in.
    Inbox,
    /// Every chat with a pending draft (including archived, empty, and unsaved recipients).
    Drafts,
    /// One messenger's.
    Only(Messenger),
}

/// Every chat of every messenger, and the drafts that wait in them.
#[derive(Clone, Debug, Default)]
pub struct Inbox {
    chats: Vec<Chat>,
    by_key: HashMap<Key, usize>,
    drafts: HashMap<Key, Draft>,
    /// Synthetic chat rows for drafts whose recipient has no saved chat yet.
    draft_only: HashMap<Key, Chat>,
}

fn synthetic_chat(key: &Key, draft: &Draft) -> Chat {
    let name = if draft.name.trim().is_empty() {
        draft.chat.clone()
    } else {
        draft.name.clone()
    };
    Chat {
        messenger: key.messenger,
        account: key.account.clone(),
        id: key.id.clone(),
        name,
        group: false,
        self_chat: false,
        read_only: false,
        rich: true,
        last: draft.at.div_euclid(1000).max(0),
        unread: false,
        muted: false,
        archived: false,
        screen: Screen::In,
        last_from: String::new(),
        last_from_me: false,
        last_kind: String::new(),
        last_text: String::new(),
    }
}

/// What a message that `watch` told of did to its chat in the inbox.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Seen {
    /// No chat of the inbox has it: one that is new, which a listing brings.
    Unknown,
    /// Its chat is known, and was unread already or stays read.
    Known,
    /// Its chat was read, and is unread now.
    NowUnread,
}

impl Inbox {
    /// Takes one messenger's chats as its tool just listed them, in place of what was known of it. A tool says
    /// whether a chat is muted only while it is unread, so a chat listed read keeps what was known of that: when
    /// someone writes in it again, it is still not counted.
    pub fn set(&mut self, messenger: Messenger, chats: Vec<Chat>) {
        let mut chats = chats;
        let muted: HashSet<(&str, &str)> = self
            .chats
            .iter()
            .filter(|chat| chat.messenger == messenger && chat.muted)
            .map(|chat| (chat.account.as_str(), chat.id.as_str()))
            .collect();
        if !muted.is_empty() {
            for chat in chats.iter_mut().filter(|chat| !chat.unread) {
                if muted.contains(&(chat.account.as_str(), chat.id.as_str())) {
                    chat.muted = true;
                }
            }
        }
        drop(muted);
        self.chats.retain(|chat| chat.messenger != messenger);
        self.chats.extend(chats);
        self.rebuild_index();
        self.rebuild_draft_only();
    }

    fn rebuild_index(&mut self) {
        self.by_key.clear();
        self.by_key.reserve(self.chats.len());
        for (i, chat) in self.chats.iter().enumerate() {
            self.by_key.insert(chat.key(), i);
        }
    }

    fn rebuild_draft_only(&mut self) {
        self.draft_only.clear();
        for (key, draft) in &self.drafts {
            if !self.by_key.contains_key(key) {
                self.draft_only.insert(key.clone(), synthetic_chat(key, draft));
            }
        }
    }

    /// Takes one messenger's drafts as its tool just listed them, in place of what was known of them.
    pub fn set_drafts(&mut self, messenger: Messenger, drafts: Vec<Draft>) {
        self.drafts.retain(|key, _| key.messenger != messenger);
        for draft in drafts {
            let key = Key {
                messenger,
                account: draft.account.clone(),
                id: draft.chat.clone(),
            };
            self.drafts.insert(key, draft);
        }
        self.rebuild_draft_only();
    }

    /// Saves or restores one chat's draft locally.
    pub fn keep_draft(&mut self, key: &Key, draft: Draft) {
        if !self.by_key.contains_key(key) {
            self.draft_only.insert(key.clone(), synthetic_chat(key, &draft));
        }
        self.drafts.insert(key.clone(), draft);
    }

    /// The draft that waits in a chat.
    pub fn draft(&self, key: &Key) -> Option<&Draft> {
        self.drafts.get(key)
    }

    /// Keys of all currently known drafts for `messenger`.
    pub fn draft_keys(&self, messenger: Messenger) -> HashSet<Key> {
        self.drafts
            .keys()
            .filter(|key| key.messenger == messenger)
            .cloned()
            .collect()
    }

    /// The draft that waits in `chat`, short-circuiting without allocating a [`Key`] when no drafts exist.
    pub fn draft_of(&self, chat: &Chat) -> Option<&Draft> {
        if self.drafts.is_empty() {
            return None;
        }
        self.drafts.get(&chat.key())
    }

    /// Forgets a chat's draft: it was sent, or deleted.
    pub fn drop_draft(&mut self, key: &Key) {
        self.drafts.remove(key);
        self.draft_only.remove(key);
    }

    /// Whether `key` corresponds to a saved chat listed by its tool (as opposed to an unsaved draft-only recipient).
    pub fn is_saved(&self, key: &Key) -> bool {
        self.by_key.contains_key(key)
    }

    pub fn get(&self, key: &Key) -> Option<&Chat> {
        self.by_key
            .get(key)
            .and_then(|&i| self.chats.get(i))
            .or_else(|| self.draft_only.get(key))
    }

    fn get_mut(&mut self, key: &Key) -> Option<&mut Chat> {
        self.by_key.get(key).copied().and_then(|i| self.chats.get_mut(i))
    }

    /// Whether looking at the chat is reading it, which the messenger is told: only for a saved chat that was let in.
    /// One that waits in the Screener, was refused, or has no saved chat yet is looked at without a word to its sender.
    pub fn read_on_sight(&self, key: &Key) -> bool {
        self.by_key
            .get(key)
            .and_then(|&i| self.chats.get(i))
            .is_some_and(|chat| chat.screen == Screen::In)
    }

    /// The chat a tool's answer names: by its ID, or where the answer gave its name (sigcli's `send`), the one chat
    /// of that name. An empty account is any of the messenger's.
    pub fn find(&self, messenger: Messenger, account: &str, id_or_name: &str) -> Option<Key> {
        if !account.is_empty() {
            let direct = Key {
                messenger,
                account: account.to_string(),
                id: id_or_name.to_string(),
            };
            if self.by_key.contains_key(&direct) || self.draft_only.contains_key(&direct) {
                return Some(direct);
            }
        }
        let all = || self.chats.iter().chain(self.draft_only.values());
        let of = |chat: &&Chat| chat.messenger == messenger && (account.is_empty() || chat.account == account);
        if let Some(chat) = all().filter(of).find(|chat| chat.id == id_or_name) {
            return Some(chat.key());
        }
        let mut named = all().filter(of).filter(|chat| chat.name == id_or_name);
        match (named.next(), named.next()) {
            (Some(chat), None) => Some(chat.key()),
            _ => None,
        }
    }

    /// Every account a chat (or pending draft) is listed for, by messenger, in order.
    pub fn accounts(&self) -> Vec<(Messenger, String)> {
        let mut accounts: Vec<(Messenger, String)> = self
            .chats
            .iter()
            .filter(|chat| (chat.last > 0 || self.draft_of(chat).is_some()) && chat.screen != Screen::Out)
            .chain(self.draft_only.values())
            .map(|chat| (chat.messenger, chat.account.clone()))
            .collect();
        accounts.sort();
        accounts.dedup();
        accounts
    }

    /// Which messengers have more than one listed account (in the Inbox, Screener, or Drafts), without allocating.
    pub fn several_accounts(&self) -> HashSet<Messenger> {
        let mut first: HashMap<Messenger, &str> = HashMap::new();
        let mut several = HashSet::new();
        for chat in self
            .chats
            .iter()
            .filter(|chat| (chat.last > 0 || self.draft_of(chat).is_some()) && chat.screen != Screen::Out)
            .chain(self.draft_only.values())
        {
            if several.contains(&chat.messenger) {
                continue;
            }
            match first.get(&chat.messenger) {
                None => {
                    first.insert(chat.messenger, chat.account.as_str());
                }
                Some(&seen) if seen != chat.account => {
                    several.insert(chat.messenger);
                }
                Some(_) => {}
            }
        }
        several
    }

    /// Effective timestamp (unix seconds) for ordering and displaying a row: the newer of its last message and draft.
    pub fn effective_last(&self, chat: &Chat) -> i64 {
        let draft_at = self.draft_of(chat).map_or(0, |d| d.at.div_euclid(1000));
        chat.last.max(draft_at)
    }

    fn matches_query(&self, chat: &Chat, query: &str) -> bool {
        if query.is_empty() {
            return true;
        }
        if contains_ignore_case(&chat.name, query) || contains_ignore_case(&chat.last_text, query) {
            return true;
        }
        if let Some(draft) = self.draft_of(chat) {
            if contains_ignore_case(&draft.text, query) {
                return true;
            }
            if !draft.file.is_empty()
                && let Some(file_name) = std::path::Path::new(&draft.file).file_name().and_then(|n| n.to_str())
                && contains_ignore_case(file_name, query)
            {
                return true;
            }
        }
        false
    }

    /// The chats of a view whose name, newest message, or pending draft has `query` in it (all of them for an empty
    /// one), the one written to last first. A chat with nothing in it (and no draft) is not listed, and a refused one
    /// appears only in [`View::Drafts`] if it holds a draft. An archived chat is listed in Inbox/messenger views only
    /// when searched for ([`Inbox::archived`] has them otherwise), or in [`View::Drafts`] when it holds a draft.
    pub fn list(&self, view: View, query: &str) -> Vec<&Chat> {
        let query = query.trim().to_lowercase();
        let mut chats: Vec<&Chat> = match view {
            View::Drafts => self
                .chats
                .iter()
                .chain(self.draft_only.values())
                .filter(|chat| self.draft_of(chat).is_some())
                .filter(|chat| self.matches_query(chat, &query))
                .collect(),
            View::Screener => self
                .chats
                .iter()
                .filter(|chat| (chat.last > 0 || self.draft_of(chat).is_some()) && chat.screen == Screen::Waiting)
                .filter(|chat| self.matches_query(chat, &query))
                .collect(),
            View::Unread => self
                .chats
                .iter()
                .filter(|chat| chat.last > 0 && chat.counts())
                .filter(|chat| self.matches_query(chat, &query))
                .collect(),
            View::Inbox => self
                .chats
                .iter()
                .filter(|chat| {
                    (chat.last > 0 || self.draft_of(chat).is_some())
                        && chat.screen == Screen::In
                        && (!chat.archived || !query.is_empty())
                })
                .chain(self.draft_only.values())
                .filter(|chat| self.matches_query(chat, &query))
                .collect(),
            View::Only(messenger) => self
                .chats
                .iter()
                .filter(|chat| {
                    (chat.last > 0 || self.draft_of(chat).is_some())
                        && chat.screen == Screen::In
                        && chat.messenger == messenger
                        && (!chat.archived || !query.is_empty())
                })
                .chain(self.draft_only.values().filter(|chat| chat.messenger == messenger))
                .filter(|chat| self.matches_query(chat, &query))
                .collect(),
        };
        chats.sort_by(|a, b| {
            let (ta, tb) = if view == View::Drafts {
                (
                    self.draft_of(a).map_or(0, |d| d.at),
                    self.draft_of(b).map_or(0, |d| d.at),
                )
            } else {
                (self.effective_last(a), self.effective_last(b))
            };
            tb.cmp(&ta)
                .then_with(|| a.name.cmp(&b.name))
                .then_with(|| a.messenger.cmp(&b.messenger))
                .then_with(|| a.id.cmp(&b.id))
        });
        chats
    }

    /// The chats that were refused, by name: shown nowhere else, and listed for taking one back.
    pub fn refused(&self) -> Vec<&Chat> {
        let mut chats: Vec<&Chat> = self.chats.iter().filter(|chat| chat.screen == Screen::Out).collect();
        chats.sort_by(|a, b| {
            a.name
                .to_lowercase()
                .cmp(&b.name.to_lowercase())
                .then_with(|| a.id.cmp(&b.id))
        });
        chats
    }

    /// How many chats were refused.
    pub fn refused_count(&self) -> usize {
        self.chats.iter().filter(|chat| chat.screen == Screen::Out).count()
    }

    /// The archived chats a view leaves out (every messenger's, or one's), the one written to last first: listed
    /// for taking one out of the archive.
    pub fn archived(&self, view: View) -> Vec<&Chat> {
        let mut chats: Vec<&Chat> = self
            .chats
            .iter()
            .filter(|chat| chat.last > 0 && chat.screen == Screen::In && chat.archived)
            .filter(|chat| match view {
                View::Inbox => true,
                View::Only(messenger) => chat.messenger == messenger,
                View::Screener | View::Unread | View::Drafts => false,
            })
            .collect();
        chats.sort_by(|a, b| {
            b.last
                .cmp(&a.last)
                .then_with(|| a.name.cmp(&b.name))
                .then_with(|| a.id.cmp(&b.id))
        });
        chats
    }

    /// How many archived chats a view leaves out.
    pub fn archived_count(&self, view: View) -> usize {
        if matches!(view, View::Screener | View::Unread | View::Drafts) {
            return 0;
        }
        self.chats
            .iter()
            .filter(|chat| chat.last > 0 && chat.screen == Screen::In && chat.archived)
            .filter(|chat| match view {
                View::Inbox => true,
                View::Only(messenger) => chat.messenger == messenger,
                View::Screener | View::Unread | View::Drafts => false,
            })
            .count()
    }

    /// All sidebar view counts computed in one pass over the chats.
    pub fn counts(&self) -> ViewCounts {
        let mut counts = ViewCounts {
            drafts: self.drafts.len(),
            ..ViewCounts::default()
        };
        for chat in self.chats.iter().filter(|chat| chat.last > 0) {
            if chat.screen == Screen::Waiting {
                counts.screener += 1;
            }
            if chat.counts() {
                counts.unread += 1;
                *counts.by_messenger.entry(chat.messenger).or_insert(0) += 1;
            }
        }
        counts
    }

    /// The number beside a view: who waits, or how many of its chats are unread. The Inbox has none: every chat
    /// is in it, and what is unread has a view of its own.
    #[cfg(test)]
    pub fn count(&self, view: View) -> usize {
        self.counts().of(view)
    }

    /// Takes a message a tool's `watch` just told of: its chat's line says who wrote last and what, and a message
    /// from someone else that is newer than the chat's last makes it unread, unless the chat is `reading` (on
    /// screen, where that is reading it). An edit or a delete changes nothing here: a listing says whether it was
    /// of the newest message. Nor do reactions, which no chat's line shows.
    pub fn saw(&mut self, messenger: Messenger, message: &Message, reading: Option<&Key>) -> Seen {
        let key = Key {
            messenger,
            account: message.account.clone(),
            id: message.thread.clone(),
        };
        let is_reading = reading == Some(&key);
        let Some(chat) = self.get_mut(&key) else {
            return Seen::Unknown;
        };
        if matches!(message.kind.as_str(), "edit" | "delete" | "react") {
            return Seen::Known;
        }
        let at = message.at / 1000;
        // Times are to the second: one of the same second is the newest unless it is the very one known as that.
        let newer = at > chat.last || (at == chat.last && chat.last_text != message.text);
        if at >= chat.last {
            chat.last = at;
            chat.last_from = message.from.clone();
            chat.last_from_me = message.from_me;
            chat.last_kind = message.kind.clone();
            chat.last_text = message.text.clone();
        }
        if message.from_me {
            // Writing in a chat says you have seen it, and that you know them.
            chat.unread = false;
            chat.screen = Screen::In;
        } else if newer && !is_reading && !chat.unread {
            chat.unread = true;
            return Seen::NowUnread;
        }
        Seen::Known
    }

    /// Whether the chat is unread here; muted or not, it stays as it was known.
    pub fn set_unread(&mut self, key: &Key, unread: bool) {
        if let Some(chat) = self.get_mut(key) {
            chat.unread = unread;
        }
    }

    pub fn set_archived(&mut self, key: &Key, archived: bool) {
        if let Some(chat) = self.get_mut(key) {
            chat.archived = archived;
        }
    }

    pub fn set_screen(&mut self, key: &Key, screen: Screen) {
        if let Some(chat) = self.get_mut(key) {
            chat.screen = screen;
        }
    }

    /// Forgets a chat that was deleted, here or on another device, with its draft: no listing has it any more.
    pub fn remove(&mut self, key: &Key) {
        if let Some(idx) = self.by_key.remove(key) {
            self.chats.swap_remove(idx);
            if let Some(moved) = self.chats.get(idx) {
                self.by_key.insert(moved.key(), idx);
            }
        }
        self.drafts.remove(key);
        self.draft_only.remove(key);
    }
}

/// Case-insensitive substring match against an already-lowercased needle, avoiding heap allocations on ASCII text.
fn contains_ignore_case(haystack: &str, needle_lower: &str) -> bool {
    if needle_lower.is_empty() {
        return true;
    }
    if haystack.is_ascii() && needle_lower.is_ascii() {
        let (h, n) = (haystack.as_bytes(), needle_lower.as_bytes());
        return h.len() >= n.len() && h.windows(n.len()).any(|w| w.eq_ignore_ascii_case(n));
    }
    haystack.to_lowercase().contains(needle_lower)
}

/// Sidebar counts computed in a single pass over the inbox.
#[derive(Debug, Default)]
pub struct ViewCounts {
    screener: usize,
    unread: usize,
    drafts: usize,
    by_messenger: HashMap<Messenger, usize>,
}

impl ViewCounts {
    pub fn of(&self, view: View) -> usize {
        match view {
            View::Screener => self.screener,
            View::Unread => self.unread,
            View::Inbox => 0,
            View::Drafts => self.drafts,
            View::Only(messenger) => self.by_messenger.get(&messenger).copied().unwrap_or(0),
        }
    }
}

/// What the message box does when the drafts are listed, or a chat is opened: `held` is the draft it holds (the
/// open chat's, as it was last listed), `listed` the chat's draft now, and `composed` what the box says. Answers
/// the text to put in the box, where it changes, and the draft the box holds from now on.
///
/// The box takes a draft only while it is empty or says a draft nobody changed: what is being typed is never
/// written over. A draft that changed elsewhere under words changed here is held all the same, so that sending
/// sends these words as that draft; one that went (sent or deleted elsewhere) leaves them a message of their own.
pub fn box_after(held: Option<&Draft>, listed: Option<&Draft>, composed: &str) -> (Option<String>, Option<Draft>) {
    match (held, listed) {
        (Some(held), Some(listed)) if held == listed => (None, Some(listed.clone())),
        (None, None) => (None, None),
        (None, Some(listed)) if composed.trim().is_empty() => (Some(listed.text.clone()), Some(listed.clone())),
        (None, Some(_)) => (None, None),
        (Some(held), Some(listed)) if composed == held.text => (Some(listed.text.clone()), Some(listed.clone())),
        (Some(_), Some(listed)) => (None, Some(listed.clone())),
        (Some(held), None) if composed == held.text => (Some(String::new()), None),
        (Some(_), None) => (None, None),
    }
}

/// The messages the watches told of lately, so that one told of again is not taken twice: a watch that starts again
/// catches up from the second of the newest message it told of, which comes again. Only the newest are kept.
#[derive(Debug, Default)]
pub struct Told {
    known: HashSet<(Messenger, String, String)>,
    order: VecDeque<(Messenger, String, String)>,
}

impl Told {
    /// How many it keeps: far more than a catch-up repeats.
    const KEPT: usize = 4096;

    /// Whether this is the first time `message` is told of; it is known from now on.
    pub fn first_time(&mut self, messenger: Messenger, message: &Message) -> bool {
        let key = if message.id.is_empty() {
            format!(
                "@{}\0{}\0{}\0{}\0{}",
                message.at, message.thread, message.from, message.kind, message.text
            )
        } else {
            message.id.clone()
        };
        let one = (messenger, message.account.clone(), key);
        if !self.known.insert(one.clone()) {
            return false;
        }
        self.order.push_back(one);
        if self.order.len() > Self::KEPT
            && let Some(oldest) = self.order.pop_front()
        {
            self.known.remove(&oldest);
        }
        true
    }
}

/// Whether two messages represent the same entry: by ID when non-empty, or by
/// timestamp + sender + content for ID-less messages (such as imported or
/// system lines).
pub fn same_message(a: &Message, b: &Message) -> bool {
    if !a.id.is_empty() || !b.id.is_empty() {
        a.id == b.id
    } else {
        a.at == b.at
            && a.from == b.from
            && a.from_me == b.from_me
            && a.kind == b.kind
            && a.text == b.text
            && a.media == b.media
    }
}

/// The messages of the chat that is open, oldest first.
#[derive(Clone, Debug, Default)]
pub struct Conversation {
    messages: Vec<Message>,
    /// Nothing older is saved: the last page asked for came back short.
    pub complete: bool,
}

impl Conversation {
    pub fn messages(&self) -> &[Message] {
        &self.messages
    }

    /// The time to ask for older messages from (unix ms): the oldest one's.
    pub fn oldest(&self) -> Option<i64> {
        self.messages.first().map(|m| m.at)
    }

    /// Takes a page of older messages, as `messages --before` printed it: they go before those here, the ones here
    /// already are taken as the page has them now, and all keep their order by time. Answers how many were new.
    pub fn merge_older(&mut self, page: Vec<Message>) -> usize {
        self.merge(page, true)
    }

    /// Takes the newest page, or new messages: they go after those here, the ones here already are taken as the
    /// page has them now. Answers how many were new.
    pub fn merge_newer(&mut self, page: Vec<Message>) -> usize {
        self.merge(page, false)
    }

    fn merge(&mut self, page: Vec<Message>, older: bool) -> usize {
        let existing_ids: HashSet<&str> = self
            .messages
            .iter()
            .filter(|m| !m.id.is_empty())
            .map(|m| m.id.as_str())
            .collect();
        let added = page
            .iter()
            .filter(|m| {
                if !m.id.is_empty() {
                    !existing_ids.contains(m.id.as_str())
                } else {
                    !self.messages.iter().any(|known| same_message(known, m))
                }
            })
            .count();
        drop(existing_ids);

        let page_ids: HashSet<&str> = page
            .iter()
            .filter(|m| !m.id.is_empty())
            .map(|m| m.id.as_str())
            .collect();
        let has_idless = page.iter().any(|m| m.id.is_empty());
        let mut rest = std::mem::take(&mut self.messages);
        rest.retain(|known| {
            if !known.id.is_empty() {
                !page_ids.contains(known.id.as_str())
            } else {
                !has_idless || !page.iter().any(|m| same_message(known, m))
            }
        });
        drop(page_ids);

        if older {
            self.messages = page;
            self.messages.extend(rest);
        } else {
            self.messages = rest;
            self.messages.extend(page);
        }
        // Stable: messages of one moment stay in the order they came in, which is the file's.
        self.messages.sort_by_key(|m| m.at);
        added
    }

    /// The message a search hit's ID names, where it is among those here: by its own ID, or by its time (unix ms)
    /// where it has none, which is what a tool's `search` says for it then.
    pub fn hit(&self, wanted: &str) -> Option<&Message> {
        self.messages.iter().find(|m| {
            if m.id.is_empty() {
                m.at.to_string() == wanted
            } else {
                m.id == wanted
            }
        })
    }

    /// Takes what `watch` told of this chat: a new message goes at the end, an edit changes the text of the message
    /// it names, a reaction its reactions, and a delete leaves that message in place with nothing in it, as its line
    /// in the folder is.
    pub fn saw(&mut self, message: &Message) {
        let changed = |suffix: &str| {
            message
                .id
                .rsplit_once(suffix)
                .map(|(id, _)| id.to_string())
                .filter(|id| !id.is_empty())
        };
        match message.kind.as_str() {
            "edit" => {
                if let Some(id) = changed(":edit-")
                    && let Some(known) = self.messages.iter_mut().find(|m| m.id == id)
                {
                    known.text = message.text.clone();
                    known.edited = true;
                }
            }
            "react" => {
                if let Some(id) = changed(":react-")
                    && let Some(known) = self.messages.iter_mut().find(|m| m.id == id)
                {
                    known.reactions = message.reactions.clone();
                }
            }
            "delete" => {
                if let Some(id) = changed(":delete-")
                    && let Some(known) = self.messages.iter_mut().find(|m| m.id == id)
                {
                    known.kind = "delete".into();
                    known.text.clear();
                    known.media.clear();
                    known.edited = false;
                    known.reactions.clear();
                    known.quote = None;
                }
            }
            _ => {
                self.merge_newer(vec![message.clone()]);
            }
        }
    }

    /// Reconciles the newest page just loaded from disk into this conversation without losing either older pages
    /// already paged back into or newer messages delivered live by `watch` while the load was in flight. Messages
    /// inside the page's time window that are no longer on disk (e.g. deleted in Telegram while no watch ran) are
    /// dropped.
    pub fn reconcile_newest(&mut self, page: Vec<Message>, limit: usize) {
        if self.messages.is_empty() {
            self.complete = page.len() < limit;
            self.messages = page;
            self.messages.sort_by_key(|m| m.at);
            return;
        }
        let Some(page_first) = page.first().map(|m| m.at) else {
            // Empty on disk: drop everything unless live messages arrived.
            if self.messages.len() <= limit {
                self.complete = true;
            }
            return;
        };
        let page_last = page.last().map(|m| m.at).unwrap_or(page_first);
        let has_older = self.messages.first().is_some_and(|m| m.at < page_first);
        let page_ids: HashSet<&str> = page
            .iter()
            .filter(|m| !m.id.is_empty())
            .map(|m| m.id.as_str())
            .collect();
        let has_idless = page.iter().any(|m| m.id.is_empty());
        let mut kept = Vec::with_capacity(self.messages.len().max(page.len()));
        for known in std::mem::take(&mut self.messages) {
            // Keep older paged history strictly before the newest page, and live watch messages strictly after it.
            let outside_window = known.at < page_first || known.at > page_last;
            if outside_window {
                let in_page = if !known.id.is_empty() {
                    page_ids.contains(known.id.as_str())
                } else {
                    has_idless && page.iter().any(|m| same_message(&known, m))
                };
                if !in_page {
                    kept.push(known);
                }
            }
        }
        drop(page_ids);
        kept.extend(page);
        kept.sort_by_key(|m| m.at);
        self.messages = kept;
        if !has_older {
            self.complete = self.messages.len() < limit;
        }
    }

    /// Trims to at most the newest `limit` messages, for caching a chat's initial view when leaving it.
    pub fn trim_to_newest(&self, limit: usize) -> Self {
        if self.messages.len() <= limit {
            return self.clone();
        }
        let start = self.messages.len() - limit;
        Self {
            messages: self.messages[start..].to_vec(),
            complete: false,
        }
    }

    /// The newest message of this conversation that can be edited right now, for Up-arrow editing in an empty box.
    pub fn last_editable(&self, chat: &Chat, now_ms: i64) -> Option<&Message> {
        self.messages.iter().rev().find(|m| can_edit(chat, m, now_ms))
    }

    /// The message a key reacts to: the newest someone else wrote, or else your own newest.
    pub fn last_reactable(&self, chat: &Chat) -> Option<&Message> {
        let mut reactable = self.messages.iter().rev().filter(|m| can_react(chat, m));
        let newest = reactable.clone().next();
        reactable.find(|m| !m.from_me).or(newest)
    }
}

/// Bounded LRU cache of recently opened chats' newest page so switching back between chats renders immediately
/// without a "Loading…" flash while fresh messages revalidate in the background.
#[derive(Debug, Default)]
pub struct ConversationCache {
    entries: HashMap<Key, Conversation>,
    order: VecDeque<Key>,
}

impl ConversationCache {
    const CAPACITY: usize = 24;

    pub fn get(&mut self, key: &Key) -> Option<Conversation> {
        let conv = self.entries.get(key)?.clone();
        self.touch(key);
        Some(conv)
    }

    pub fn put(&mut self, key: Key, conversation: &Conversation, page_limit: usize) {
        let trimmed = conversation.trim_to_newest(page_limit);
        let existed = self.entries.insert(key.clone(), trimmed).is_some();
        if existed {
            self.touch(&key);
            return;
        }
        self.order.push_back(key);
        while self.order.len() > Self::CAPACITY {
            if let Some(oldest) = self.order.pop_front() {
                self.entries.remove(&oldest);
            }
        }
    }

    pub fn saw(&mut self, key: &Key, message: &Message, page_limit: usize) {
        if let Some(conv) = self.entries.get_mut(key) {
            conv.saw(message);
            if conv.messages.len() > page_limit {
                let drop_count = conv.messages.len() - page_limit;
                conv.messages.drain(..drop_count);
                conv.complete = false;
            }
        }
    }

    pub fn remove(&mut self, key: &Key) {
        if self.entries.remove(key).is_some() {
            self.order.retain(|k| k != key);
        }
    }

    fn touch(&mut self, key: &Key) {
        if let Some(pos) = self.order.iter().position(|k| k == key) {
            let k = self.order.remove(pos).expect("index in bounds");
            self.order.push_back(k);
        }
    }
}

/// Whether a message can be reacted to: one of text or with a file, by its messenger's id (a line a tool wrote itself
/// has none, or one with a `:` in it), not deleted, in a chat whose messages take reactions.
pub fn can_react(chat: &Chat, message: &Message) -> bool {
    chat.rich
        && matches!(message.kind.as_str(), "text" | "media")
        && !message.id.is_empty()
        && !message.id.contains(':')
}

/// Whether `message` can be quoted in a reply: the same messages.
pub fn can_reply(chat: &Chat, message: &Message) -> bool {
    can_react(chat, message)
}

/// Whether `message` in `chat` can be edited at `now_ms` (unix ms): your own saved text message within its messenger's
/// edit window (WhatsApp 20m, Telegram 48h or Saved Messages, Signal 24h or Note to Self; never a text). The tool
/// itself still has the final word (e.g. Signal's 10-edit cap or a disappearing-messages chat).
pub fn can_edit(chat: &Chat, message: &Message, now_ms: i64) -> bool {
    if !message.from_me || message.kind != "text" || !message.media.is_empty() || message.id.is_empty() {
        return false;
    }
    let window_ms = match chat.messenger {
        Messenger::WhatsApp => 20 * 60 * 1000,
        Messenger::Telegram => {
            if chat.self_chat {
                return true;
            }
            48 * 3600 * 1000
        }
        Messenger::Signal => {
            if chat.self_chat {
                return true;
            }
            24 * 3600 * 1000
        }
        Messenger::GoogleMessages | Messenger::IMessage => return false,
    };
    now_ms.saturating_sub(message.at) <= window_ms
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::tools::Reaction;

    fn chat(messenger: Messenger, id: &str, name: &str, last: i64) -> Chat {
        Chat {
            messenger,
            account: "Home".into(),
            id: id.into(),
            name: name.into(),
            group: false,
            self_chat: false,
            read_only: false,
            rich: true,
            last,
            unread: false,
            muted: false,
            archived: false,
            screen: Screen::In,
            last_from: name.into(),
            last_from_me: false,
            last_kind: "text".into(),
            last_text: "hello".into(),
        }
    }

    fn message(thread: &str, id: &str, at: i64, from_me: bool, text: &str) -> Message {
        Message {
            account: "Home".into(),
            id: id.into(),
            thread: thread.into(),
            at,
            from: if from_me { "Alex".into() } else { "Dana Lee".into() },
            from_me,
            kind: "text".into(),
            text: text.into(),
            ..Message::default()
        }
    }

    /// A search hit is found by its ID, and one without an ID by its time, as `search` says it.
    #[test]
    fn a_hit_is_found_by_its_id_or_its_time() {
        let mut open = Conversation::default();
        open.merge_newer(vec![
            message("a", "M1", 1_000, false, "one"),
            message("a", "", 2_000, false, "two"),
            message("a", "3000", 4_000, true, "three"),
        ]);
        assert_eq!(open.hit("M1").map(|m| m.text.as_str()), Some("one"));
        assert_eq!(open.hit("2000").map(|m| m.text.as_str()), Some("two"));
        // An ID that reads like a time is an ID.
        assert_eq!(open.hit("3000").map(|m| m.text.as_str()), Some("three"));
        assert!(open.hit("4000").is_none());
        assert!(open.hit("").is_none());
    }

    #[test]
    fn idless_messages_do_not_clobber_each_other() {
        let mut open = Conversation::default();
        assert_eq!(
            open.merge_newer(vec![
                message("a", "", 2_000, false, "second"),
                message("a", "", 3_000, false, "third"),
            ]),
            2
        );
        assert_eq!(
            open.merge_older(vec![
                message("a", "", 1_000, false, "first"),
                message("a", "", 2_000, false, "second"),
            ]),
            1
        );
        let texts: Vec<&str> = open.messages().iter().map(|m| m.text.as_str()).collect();
        assert_eq!(texts, ["first", "second", "third"]);

        let mut told = Told::default();
        let a = message("a", "", 1_000, false, "first");
        let b = message("a", "", 2_000, false, "second");
        assert!(told.first_time(Messenger::WhatsApp, &a));
        assert!(!told.first_time(Messenger::WhatsApp, &a));
        assert!(told.first_time(Messenger::WhatsApp, &b));
    }

    fn names(chats: &[&Chat]) -> Vec<String> {
        chats.iter().map(|chat| chat.name.clone()).collect()
    }

    fn inbox() -> Inbox {
        let mut inbox = Inbox::default();
        let mut waiting = chat(Messenger::WhatsApp, "w2", "Stranger", 400);
        waiting.screen = Screen::Waiting;
        waiting.unread = true;
        let mut refused = chat(Messenger::WhatsApp, "w3", "Spam", 500);
        refused.screen = Screen::Out;
        refused.unread = true;
        let mut unread = chat(Messenger::WhatsApp, "w1", "Dana Lee", 100);
        unread.unread = true;
        inbox.set(
            Messenger::WhatsApp,
            vec![unread, waiting, refused, chat(Messenger::WhatsApp, "w4", "Empty", 0)],
        );
        inbox.set(
            Messenger::Telegram,
            vec![chat(Messenger::Telegram, "t1", "Book club", 300)],
        );
        let mut muted = chat(Messenger::Signal, "s2", "Loud group", 50);
        muted.unread = true;
        muted.muted = true;
        inbox.set(
            Messenger::Signal,
            vec![chat(Messenger::Signal, "s1", "Sam", 200), muted],
        );
        inbox
    }

    #[test]
    fn a_deleted_chat_leaves_the_inbox_with_its_draft() {
        let mut inbox = inbox();
        let dana = Key {
            messenger: Messenger::WhatsApp,
            account: "Home".into(),
            id: "w1".into(),
        };
        inbox.set_drafts(Messenger::WhatsApp, vec![draft("w1", "See you")]);
        assert!(inbox.draft(&dana).is_some());
        inbox.remove(&dana);
        assert!(inbox.get(&dana).is_none() && inbox.draft(&dana).is_none());
        assert_eq!(names(&inbox.list(View::Inbox, "")), ["Book club", "Sam", "Loud group"]);
        assert_eq!(inbox.count(View::Unread), 0);
        // The same ID in another messenger is another chat.
        let mut other = dana.clone();
        other.messenger = Messenger::Telegram;
        inbox.remove(&other);
        assert_eq!(names(&inbox.list(View::Inbox, "")).len(), 3);
    }

    #[test]
    fn the_inbox_is_every_messenger_newest_first() {
        let inbox = inbox();
        assert_eq!(
            names(&inbox.list(View::Inbox, "")),
            ["Book club", "Sam", "Dana Lee", "Loud group"]
        );
        assert_eq!(names(&inbox.list(View::Screener, "")), ["Stranger"]);
        // What is unread is what the bar counts: not a muted chat, a waiting one or a refused one.
        assert_eq!(names(&inbox.list(View::Unread, "")), ["Dana Lee"]);
        assert_eq!(inbox.count(View::Unread), 1);
        assert_eq!(inbox.count(View::Inbox), 0);
        assert_eq!(names(&inbox.list(View::Only(Messenger::WhatsApp), "")), ["Dana Lee"]);
        assert_eq!(names(&inbox.list(View::Inbox, " dAnA ")), ["Dana Lee"]);
        assert_eq!(names(&inbox.list(View::Inbox, "hello")).len(), 4);
        assert_eq!(names(&inbox.refused()), ["Spam"]);
        // A refused chat is unread nowhere, and a waiting one only waits.
        assert_eq!(inbox.count(View::Screener), 1);
        assert_eq!(inbox.count(View::Only(Messenger::WhatsApp)), 1);
        assert_eq!(inbox.count(View::Only(Messenger::Telegram)), 0);
        assert_eq!(inbox.count(View::Only(Messenger::Signal)), 0);
    }

    #[test]
    fn listing_a_messenger_again_replaces_only_its_chats() {
        let mut inbox = inbox();
        inbox.set(Messenger::Telegram, vec![chat(Messenger::Telegram, "t2", "Kim", 900)]);
        assert_eq!(
            names(&inbox.list(View::Inbox, "")),
            ["Kim", "Sam", "Dana Lee", "Loud group"]
        );
    }

    #[test]
    fn a_new_message_moves_its_chat_up_and_makes_it_unread() {
        let mut inbox = inbox();
        let sam = Key {
            messenger: Messenger::Signal,
            account: "Home".into(),
            id: "s1".into(),
        };
        assert_eq!(
            inbox.saw(
                Messenger::Signal,
                &message("s1", "S9", 950_000, false, "you there?"),
                None
            ),
            Seen::NowUnread
        );
        let top = inbox.list(View::Inbox, "")[0];
        assert!(top.name == "Sam" && top.unread && top.last == 950 && top.last_text == "you there?");
        // The same ID under another messenger is another chat.
        assert_eq!(
            inbox.saw(Messenger::Telegram, &message("s1", "S9", 950_000, false, "x"), None),
            Seen::Unknown
        );
        // One that arrives in the chat on screen is read as it comes.
        inbox.set_unread(&sam, false);
        inbox.saw(
            Messenger::Signal,
            &message("s1", "S10", 960_000, false, "hello?"),
            Some(&sam),
        );
        assert!(!inbox.get(&sam).unwrap().unread);
        // Your own, from any device, says you have seen the chat.
        inbox.saw(Messenger::Signal, &message("s1", "S11", 970_000, false, "…"), None);
        inbox.saw(Messenger::Signal, &message("s1", "S12", 980_000, true, "here"), None);
        let sam_now = inbox.get(&sam).unwrap();
        assert!(!sam_now.unread && sam_now.last_from_me && sam_now.last_text == "here");
        // An older message that arrives late does not become the newest, nor make the chat unread.
        inbox.saw(Messenger::Signal, &message("s1", "S0", 10_000, false, "old"), None);
        assert_eq!(inbox.get(&sam).unwrap().last_text, "here");
        assert!(!inbox.get(&sam).unwrap().unread);
    }

    #[test]
    fn a_message_told_of_again_does_not_make_its_chat_unread() {
        let mut inbox = inbox();
        let sam = Key {
            messenger: Messenger::Signal,
            account: "Home".into(),
            id: "s1".into(),
        };
        let last = message("s1", "S9", 950_000, false, "you there?");
        inbox.saw(Messenger::Signal, &last, None);
        inbox.set_unread(&sam, false);
        // A watch that starts again catches up from the second of the newest message it told of, which comes again.
        assert_eq!(inbox.saw(Messenger::Signal, &last, None), Seen::Known);
        assert!(!inbox.get(&sam).unwrap().unread);
        // Another of the same second is new.
        assert_eq!(
            inbox.saw(Messenger::Signal, &message("s1", "S10", 950_500, false, "hello?"), None),
            Seen::NowUnread
        );
        // An edit or a delete says nothing of what is unread.
        let mut edit = message("s1", "S10:edit-960000", 960_000, false, "hello??");
        edit.kind = "edit".into();
        inbox.set_unread(&sam, false);
        assert_eq!(inbox.saw(Messenger::Signal, &edit, None), Seen::Known);
        assert!(!inbox.get(&sam).unwrap().unread);
    }

    #[test]
    fn a_message_is_taken_once() {
        let mut told = Told::default();
        let one = message("s1", "S9", 950_000, false, "you there?");
        assert!(told.first_time(Messenger::Signal, &one));
        assert!(!told.first_time(Messenger::Signal, &one));
        // The same ID in another messenger, or another account, is another message.
        assert!(told.first_time(Messenger::Telegram, &one));
        let mut elsewhere = one.clone();
        elsewhere.account = "Work".into();
        assert!(told.first_time(Messenger::Signal, &elsewhere));
        // Only the newest are kept.
        for n in 0..Told::KEPT {
            told.first_time(Messenger::WhatsApp, &message("w", &format!("W{n}"), 0, false, ""));
        }
        assert!(told.known.len() == Told::KEPT && told.first_time(Messenger::Signal, &one));
    }

    #[test]
    fn an_archived_chat_is_listed_apart() {
        let mut inbox = Inbox::default();
        let mut old = chat(Messenger::Signal, "s2", "Old landlord", 50);
        old.archived = true;
        old.unread = true;
        let key = old.key();
        inbox.set(Messenger::Signal, vec![chat(Messenger::Signal, "s1", "Sam", 200), old]);
        let names = |inbox: &Inbox, view, query: &str| -> Vec<String> {
            inbox.list(view, query).iter().map(|chat| chat.name.clone()).collect()
        };
        // Not in the Inbox, its messenger's list or Unread, and not counted; a search finds it.
        assert_eq!(names(&inbox, View::Inbox, ""), ["Sam"]);
        assert_eq!(names(&inbox, View::Only(Messenger::Signal), ""), ["Sam"]);
        assert!(names(&inbox, View::Unread, "").is_empty() && inbox.count(View::Unread) == 0);
        assert_eq!(names(&inbox, View::Inbox, "landlord"), ["Old landlord"]);
        assert_eq!(inbox.archived(View::Inbox).len(), 1);
        assert_eq!(inbox.archived(View::Only(Messenger::Signal)).len(), 1);
        assert!(
            inbox.archived(View::Only(Messenger::Telegram)).is_empty() && inbox.archived(View::Screener).is_empty()
        );
        // Taken out of the archive, it is a chat like any other.
        inbox.set_archived(&key, false);
        assert_eq!(names(&inbox, View::Inbox, ""), ["Sam", "Old landlord"]);
        assert!(inbox.archived(View::Inbox).is_empty() && inbox.count(View::Unread) == 1);
    }

    #[test]
    fn a_muted_chat_stays_muted_once_read() {
        let mut inbox = inbox();
        let loud = Key {
            messenger: Messenger::Signal,
            account: "Home".into(),
            id: "s2".into(),
        };
        inbox.set_unread(&loud, false);
        // Listed read, as after it was opened: its tool says nothing of it being muted.
        inbox.set(
            Messenger::Signal,
            vec![
                chat(Messenger::Signal, "s1", "Sam", 200),
                chat(Messenger::Signal, "s2", "Loud group", 50),
            ],
        );
        assert!(inbox.get(&loud).unwrap().muted);
        assert_eq!(
            inbox.saw(Messenger::Signal, &message("s2", "L1", 990_000, false, "again"), None),
            Seen::NowUnread
        );
        let chat = inbox.get(&loud).unwrap();
        assert!(chat.unread && chat.muted && !chat.counts());
        assert_eq!(inbox.count(View::Unread), 1);
    }

    #[test]
    fn only_a_chat_that_was_let_in_is_read_by_looking() {
        let inbox = inbox();
        let key = |id: &str| Key {
            messenger: Messenger::WhatsApp,
            account: "Home".into(),
            id: id.into(),
        };
        assert!(inbox.read_on_sight(&key("w1")));
        assert!(!inbox.read_on_sight(&key("w2")), "waiting");
        assert!(!inbox.read_on_sight(&key("w3")), "refused");
        assert!(!inbox.read_on_sight(&key("nobody")));
    }

    #[test]
    fn a_tools_answer_finds_its_chat_by_id_or_its_one_name() {
        let mut inbox = inbox();
        assert_eq!(
            inbox.find(Messenger::Signal, "", "Sam").map(|k| k.id),
            Some("s1".into())
        );
        assert_eq!(
            inbox.find(Messenger::WhatsApp, "Home", "w1").map(|k| k.id),
            Some("w1".into())
        );
        assert_eq!(inbox.find(Messenger::WhatsApp, "Work", "w1"), None);
        assert_eq!(inbox.find(Messenger::Telegram, "", "Sam"), None);
        let mut twin = chat(Messenger::Signal, "s9", "Sam", 10);
        twin.account = "Work".into();
        let mut signal: Vec<Chat> = vec![chat(Messenger::Signal, "s1", "Sam", 200), twin];
        signal.push(chat(Messenger::Signal, "s2", "Loud group", 50));
        inbox.set(Messenger::Signal, signal);
        assert_eq!(inbox.find(Messenger::Signal, "", "Sam"), None, "two are named so");
        assert_eq!(
            inbox.find(Messenger::Signal, "Work", "Sam").map(|k| k.id),
            Some("s9".into())
        );
        assert_eq!(
            inbox.accounts(),
            [
                (Messenger::WhatsApp, "Home".to_string()),
                (Messenger::Telegram, "Home".to_string()),
                (Messenger::Signal, "Home".to_string()),
                (Messenger::Signal, "Work".to_string()),
            ]
        );
    }

    #[test]
    fn answering_a_waiting_chat_lets_it_in() {
        let mut inbox = inbox();
        inbox.saw(
            Messenger::WhatsApp,
            &message("w2", "W9", 990_000, true, "who is this?"),
            None,
        );
        assert!(inbox.list(View::Screener, "").is_empty());
        assert_eq!(names(&inbox.list(View::Inbox, ""))[0], "Stranger");
        let key = Key {
            messenger: Messenger::WhatsApp,
            account: "Home".into(),
            id: "w2".into(),
        };
        inbox.set_screen(&key, Screen::Out);
        assert!(!names(&inbox.list(View::Inbox, "")).contains(&"Stranger".to_string()));
    }

    #[test]
    fn a_conversation_follows_pages_edits_and_deletes() {
        let mut open = Conversation::default();
        assert_eq!(
            open.merge_newer(vec![
                message("c", "M3", 3000, false, "three"),
                message("c", "M4", 4000, true, "four")
            ]),
            2
        );
        // An older page, whose last messages are of the moment asked from: the one already here, and one of that
        // moment before it, which stays before it.
        assert_eq!(open.oldest(), Some(3000));
        assert_eq!(
            open.merge_older(vec![
                message("c", "M1", 1000, false, "one"),
                message("c", "M2", 3000, false, "two"),
                message("c", "M3", 3000, false, "three"),
            ]),
            2
        );
        let ids = |open: &Conversation| open.messages().iter().map(|m| m.id.clone()).collect::<Vec<_>>();
        assert_eq!(ids(&open), ["M1", "M2", "M3", "M4"]);
        // The newest page again, as after a watch started anew: one more of the last moment comes after.
        assert_eq!(
            open.merge_newer(vec![
                message("c", "M4", 4000, true, "four"),
                message("c", "M4b", 4000, false, "four too"),
            ]),
            1
        );
        assert_eq!(ids(&open), ["M1", "M2", "M3", "M4", "M4b"]);

        open.saw(&message("c", "M5", 5000, false, "five"));
        let mut edit = message("c", "M3:edit-6000", 6000, false, "three!");
        edit.kind = "edit".into();
        open.saw(&edit);
        let mut delete = message("c", "M4:delete-7000", 7000, true, "");
        delete.kind = "delete".into();
        open.saw(&delete);
        assert_eq!(ids(&open), ["M1", "M2", "M3", "M4", "M4b", "M5"]);
        assert_eq!(open.messages()[2].text, "three!");
        assert!(open.messages()[3].kind == "delete" && open.messages()[3].text.is_empty());
        // A redelivery changes nothing.
        open.saw(&message("c", "M5", 5000, false, "five"));
        assert_eq!(open.messages().len(), 6);
    }

    fn draft(chat: &str, text: &str) -> Draft {
        Draft {
            id: format!("Home/{chat}"),
            account: "Home".into(),
            chat: chat.into(),
            name: chat.into(),
            text: text.into(),
            file: String::new(),
            reply_to: String::new(),
            at: 0,
            cloud: false,
            rev: format!("rev of {text}"),
        }
    }

    #[test]
    fn drafts_view_sorting_search_and_unsaved_recipients() {
        let mut inbox = inbox();
        // Draft on an older chat (Dana Lee, last=100) bumps it above Book club (last=300) when draft.at is newer.
        let mut dana_draft = draft("w1", "Lunch at one?");
        dana_draft.at = 500_000;
        // Draft on an unsaved phone number (not in chats).
        let unsaved = Draft {
            id: "Home/655550199@s.whatsapp.net".into(),
            account: "Home".into(),
            chat: "655550199@s.whatsapp.net".into(),
            name: "+655550199".into(),
            text: "Checking in".into(),
            file: String::new(),
            reply_to: String::new(),
            at: 600_000,
            cloud: false,
            rev: "r-new".into(),
        };
        // Draft on an empty saved chat (w4, last=0) and an archived chat.
        let mut empty_draft = draft("w4", "First note");
        empty_draft.at = 450_000;
        inbox.set_drafts(Messenger::WhatsApp, vec![dana_draft, unsaved.clone(), empty_draft]);

        let mut archived = chat(Messenger::Telegram, "t9", "Old Thread", 10);
        archived.archived = true;
        inbox.set(
            Messenger::Telegram,
            vec![chat(Messenger::Telegram, "t1", "Book club", 300), archived],
        );
        let mut arch_draft = draft("t9", "Follow up");
        arch_draft.file = "/tmp/agenda.pdf".into();
        arch_draft.at = 550_000;
        inbox.set_drafts(Messenger::Telegram, vec![arch_draft]);

        // Drafts view lists every pending draft newest first (including unsaved, archived, empty).
        assert_eq!(inbox.count(View::Drafts), 4);
        assert_eq!(
            names(&inbox.list(View::Drafts, "")),
            ["+655550199", "Old Thread", "Dana Lee", "Empty"]
        );
        // Inbox includes unsaved and empty-with-draft chats, bumped by draft.at, while keeping archived hidden.
        assert_eq!(
            names(&inbox.list(View::Inbox, "")),
            ["+655550199", "Dana Lee", "Empty", "Book club", "Sam", "Loud group"]
        );
        // Search matches draft text and draft file basename.
        assert_eq!(names(&inbox.list(View::Inbox, "checking")), ["+655550199"]);
        assert_eq!(names(&inbox.list(View::Drafts, "agenda.pdf")), ["Old Thread"]);

        // Draft-only chat is retrievable and findable, but not saved and never marked read on sight.
        let unsaved_key = Key {
            messenger: Messenger::WhatsApp,
            account: "Home".into(),
            id: "655550199@s.whatsapp.net".into(),
        };
        assert!(!inbox.is_saved(&unsaved_key));
        assert!(!inbox.read_on_sight(&unsaved_key));
        assert_eq!(inbox.get(&unsaved_key).map(|c| c.name.as_str()), Some("+655550199"));
        assert_eq!(
            inbox.find(Messenger::WhatsApp, "Home", "655550199@s.whatsapp.net"),
            Some(unsaved_key.clone())
        );

        // Dropping the unsaved draft removes its synthetic chat too.
        inbox.drop_draft(&unsaved_key);
        assert!(inbox.get(&unsaved_key).is_none());
        assert_eq!(inbox.count(View::Drafts), 3);
    }

    #[test]
    fn a_messengers_drafts_are_its_chats() {
        let mut inbox = inbox();
        inbox.set_drafts(Messenger::WhatsApp, vec![draft("w1", "Lunch at one?")]);
        inbox.set_drafts(Messenger::Telegram, vec![draft("t1", "Chapter five")]);
        let dana = chat(Messenger::WhatsApp, "w1", "Dana Lee", 100).key();
        let club = chat(Messenger::Telegram, "t1", "Book club", 300).key();
        assert_eq!(inbox.draft(&dana).map(|d| d.text.as_str()), Some("Lunch at one?"));
        // The same ID in another messenger is another chat.
        assert!(inbox.draft(&chat(Messenger::Signal, "w1", "x", 1).key()).is_none());
        // A listing replaces one messenger's drafts only.
        inbox.set_drafts(Messenger::WhatsApp, vec![]);
        assert!(inbox.draft(&dana).is_none());
        assert!(inbox.draft(&club).is_some());
        inbox.drop_draft(&club);
        assert!(inbox.draft(&club).is_none());
    }

    #[test]
    fn the_message_box_takes_a_draft_without_writing_over_what_is_typed() {
        let (one, two) = (draft("w1", "Lunch at one?"), draft("w1", "Lunch at two?"));
        // An empty box takes the chat's draft; one being typed in does not, and the draft waits.
        assert_eq!(
            box_after(None, Some(&one), " "),
            (Some("Lunch at one?".into()), Some(one.clone()))
        );
        assert_eq!(box_after(None, Some(&one), "Running late"), (None, None));
        assert_eq!(box_after(None, None, "Running late"), (None, None));
        // Listed again as it is: nothing changes, whatever was done to its words here.
        assert_eq!(
            box_after(Some(&one), Some(&one), "Lunch at one, sharp"),
            (None, Some(one.clone()))
        );
        // Changed elsewhere: shown, unless its words were changed here, which then are what it will say.
        assert_eq!(
            box_after(Some(&one), Some(&two), "Lunch at one?"),
            (Some("Lunch at two?".into()), Some(two.clone()))
        );
        assert_eq!(
            box_after(Some(&one), Some(&two), "Lunch at one, sharp"),
            (None, Some(two.clone()))
        );
        // Sent or deleted elsewhere: it leaves the box, and words changed here stay as a message of their own.
        assert_eq!(
            box_after(Some(&one), None, "Lunch at one?"),
            (Some(String::new()), None)
        );
        assert_eq!(box_after(Some(&one), None, "Lunch at one, sharp"), (None, None));
    }

    #[test]
    fn editability_follows_each_messengers_window_and_self_chat() {
        let now = 1_700_100_000_000;
        let wa = chat(Messenger::WhatsApp, "w1", "Dana Lee", 100);
        let tg = chat(Messenger::Telegram, "t1", "Sam", 100);
        let mut tg_saved = chat(Messenger::Telegram, "t0", "Saved Messages", 100);
        tg_saved.self_chat = true;
        let sig = chat(Messenger::Signal, "s1", "Kim", 100);
        let mut sig_self = chat(Messenger::Signal, "s0", "Note to Self", 100);
        sig_self.self_chat = true;

        // WhatsApp: 20 minutes.
        assert!(can_edit(
            &wa,
            &message("w1", "m1", now - 19 * 60 * 1000, true, "hi"),
            now
        ));
        assert!(!can_edit(
            &wa,
            &message("w1", "m1", now - 21 * 60 * 1000, true, "hi"),
            now
        ));
        // Telegram: 48 hours; unlimited in Saved Messages.
        assert!(can_edit(
            &tg,
            &message("t1", "1", now - 47 * 3600 * 1000, true, "hi"),
            now
        ));
        assert!(!can_edit(
            &tg,
            &message("t1", "1", now - 49 * 3600 * 1000, true, "hi"),
            now
        ));
        assert!(can_edit(
            &tg_saved,
            &message("t0", "1", now - 200 * 3600 * 1000, true, "note"),
            now
        ));
        // Signal: 24 hours; unlimited in Note to Self.
        assert!(can_edit(
            &sig,
            &message("s1", "1-1", now - 23 * 3600 * 1000, true, "hi"),
            now
        ));
        assert!(!can_edit(
            &sig,
            &message("s1", "1-1", now - 25 * 3600 * 1000, true, "hi"),
            now
        ));
        assert!(can_edit(
            &sig_self,
            &message("s0", "1-1", now - 200 * 3600 * 1000, true, "note"),
            now
        ));
        // Someone else's, empty id, media, or deleted cannot be edited.
        assert!(!can_edit(&tg, &message("t1", "1", now - 1000, false, "theirs"), now));
        assert!(!can_edit(&tg, &message("t1", "", now - 1000, true, "no id"), now));
        let mut media = message("t1", "2", now - 1000, true, "cap");
        media.kind = "media".into();
        assert!(!can_edit(&tg, &media, now));

        // Conversation::saw marks edited, and last_editable picks the newest editable own text message.
        let mut conv = Conversation::default();
        conv.merge_newer(vec![
            message("t1", "1", now - 60_000, true, "first"),
            message("t1", "2", now - 30_000, true, "second"),
            message("t1", "3", now - 10_000, false, "reply"),
        ]);
        assert_eq!(conv.last_editable(&tg, now).map(|m| m.id.as_str()), Some("2"));
        let mut edit = message("t1", "2:edit-1", now - 5_000, true, "second fixed");
        edit.kind = "edit".into();
        conv.saw(&edit);
        let updated = conv.messages().iter().find(|m| m.id == "2").unwrap();
        assert_eq!(updated.text, "second fixed");
        assert!(updated.edited);
    }

    #[test]
    fn reactions_change_the_message_they_name_and_no_chat_line() {
        let mut conv = Conversation::default();
        conv.merge_newer(vec![
            message("t1", "1", 1_000, false, "theirs"),
            message("t1", "2", 2_000, true, "mine"),
        ]);
        let thumbs = vec![Reaction {
            emoji: "👍".into(),
            count: 2,
            from: vec!["Dana Lee".into(), "Alex".into()],
            mine: true,
        }];
        let mut react = message("t1", "1:react-3000", 3_000, false, "theirs");
        react.kind = "react".into();
        react.reactions = thumbs.clone();
        conv.saw(&react);
        assert_eq!(conv.messages().len(), 2, "a reaction is no message of its own");
        assert_eq!(conv.messages()[0].reactions, thumbs);
        // The last taken away: the frame has none.
        react.id = "1:react-4000".into();
        react.reactions.clear();
        conv.saw(&react);
        assert!(conv.messages()[0].reactions.is_empty());

        // A reaction changes no chat's line, and leaves it read.
        let mut inbox = Inbox::default();
        inbox.set(
            Messenger::Telegram,
            vec![chat(Messenger::Telegram, "t1", "Dana Lee", 2)],
        );
        let key = Key {
            messenger: Messenger::Telegram,
            account: "Home".into(),
            id: "t1".into(),
        };
        react.at = 9_000;
        assert_eq!(inbox.saw(Messenger::Telegram, &react, None), Seen::Known);
        let after = inbox.get(&key).unwrap();
        assert!(!after.unread && after.last_text == "hello" && after.last == 2);

        let any = chat(Messenger::Telegram, "t1", "Dana Lee", 100);
        // `+` reacts to the newest message someone else wrote; with none, to your own newest.
        assert_eq!(conv.last_reactable(&any).map(|m| m.id.as_str()), Some("1"));
        let mut mine_only = Conversation::default();
        mine_only.merge_newer(vec![message("t1", "2", 2_000, true, "mine")]);
        assert_eq!(mine_only.last_reactable(&any).map(|m| m.id.as_str()), Some("2"));
        // Not a line a tool wrote, a deleted message, or one without an id.
        let mut system = message("t1", "5", 5_000, false, "pinned");
        system.kind = "system".into();
        let mut gone = message("t1", "6", 6_000, false, "");
        gone.kind = "delete".into();
        for m in [
            system,
            gone,
            message("t1", "", 7_000, false, "imported"),
            message("t1", "wacli:join:1", 8_000, false, "x"),
        ] {
            assert!(!can_react(&any, &m), "{m:?}");
        }
        // A plain text's chat takes none; an RCS one does. Neither can be edited.
        let mut sms = chat(Messenger::GoogleMessages, "+15550142", "Dana Lee", 100);
        assert!(can_react(&sms, &message("+15550142", "7", 1_000, false, "hi")));
        sms.rich = false;
        assert!(!can_react(&sms, &message("+15550142", "7", 1_000, false, "hi")));
        assert!(!can_edit(&sms, &message("+15550142", "8", 1_000, true, "mine"), 1_000));
    }

    #[test]
    fn conversation_cache_trims_to_newest_page_and_tracks_live_updates() {
        let mut cache = ConversationCache::default();
        let key = Key {
            messenger: Messenger::WhatsApp,
            account: "Home".into(),
            id: "w1".into(),
        };
        let mut conv = Conversation {
            complete: true,
            ..Default::default()
        };
        conv.merge_newer(vec![
            message("w1", "1", 1_000, false, "one"),
            message("w1", "2", 2_000, false, "two"),
            message("w1", "3", 3_000, false, "three"),
        ]);
        // Caching with limit 2 keeps only the newest 2 and marks complete=false.
        cache.put(key.clone(), &conv, 2);
        let got = cache.get(&key).unwrap();
        assert!(!got.complete);
        assert_eq!(
            got.messages().iter().map(|m| m.id.as_str()).collect::<Vec<_>>(),
            ["2", "3"]
        );
        // Live watch message updates cached conversation and stays bounded to limit.
        cache.saw(&key, &message("w1", "4", 4_000, false, "four"), 2);
        let got = cache.get(&key).unwrap();
        assert_eq!(
            got.messages().iter().map(|m| m.id.as_str()).collect::<Vec<_>>(),
            ["3", "4"]
        );
        // Reconciling with a fresh page drops messages deleted while watch was off, while keeping newer live ones.
        let mut live = got;
        live.saw(&message("w1", "5", 5_000, false, "live"));
        live.reconcile_newest(
            vec![
                message("w1", "2", 2_000, false, "two"),
                message("w1", "4", 4_000, false, "four-edited"),
            ],
            3,
        );
        assert_eq!(
            live.messages()
                .iter()
                .map(|m| (m.id.as_str(), m.text.as_str()))
                .collect::<Vec<_>>(),
            [("2", "two"), ("4", "four-edited"), ("5", "live")]
        );
        cache.remove(&key);
        assert!(cache.get(&key).is_none());
    }

    #[test]
    fn case_insensitive_search_handles_ascii_and_unicode() {
        assert!(contains_ignore_case("Dana Lee", "dana"));
        assert!(contains_ignore_case("Book CLUB", "club"));
        assert!(!contains_ignore_case("Book club", "clubhouse"));
        assert!(contains_ignore_case("Café Éclair", "café"));
        assert!(contains_ignore_case("Café Éclair", "éclair"));
    }

    #[test]
    fn replying_is_enabled_for_text_and_media_messages_only() {
        let any = chat(Messenger::WhatsApp, "w1", "Dana Lee", 100);
        let text = message("w1", "M1", 1_000, false, "hello");
        let own = message("w1", "M2", 2_000, true, "my message");
        let mut media = message("w1", "M3", 3_000, true, "");
        media.kind = "media".into();
        media.media = "/tmp/00000439-NIB.pdf".into();
        let mut deleted = message("w1", "M4", 4_000, false, "");
        deleted.kind = "delete".into();
        let mut system = message("w1", "M5", 5_000, false, "joined");
        system.kind = "system".into();

        assert!(can_reply(&any, &text));
        assert!(can_reply(&any, &own));
        assert!(can_reply(&any, &media));
        assert!(!can_reply(&any, &deleted));
        assert!(!can_reply(&any, &system));
        assert!(!can_reply(&any, &message("w1", "", 6_000, false, "no id")));
        assert!(!can_reply(&any, &message("w1", "wacli:sys:1", 7_000, false, "colon")));
    }
}
