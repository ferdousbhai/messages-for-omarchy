//! What the window shows, worked out from what the tools say: every messenger's chats as one list, which of them
//! each view holds, the counts beside the views, and an open conversation kept current as its messages change. No
//! GTK in this file.

use std::collections::{HashSet, VecDeque};

use crate::tools::{Chat, Message, Messenger, Screen};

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
        self.messenger.chats() && self.screen == Screen::In && self.unread && !self.muted && !self.archived
    }

    fn is(&self, key: &Key) -> bool {
        self.messenger == key.messenger && self.account == key.account && self.id == key.id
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
    /// One messenger's.
    Only(Messenger),
}

/// The numbers beside the views.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub struct Counts {
    pub waiting: usize,
    pub unread: usize,
    pub whatsapp: usize,
    pub telegram: usize,
    pub signal: usize,
    /// GitHub's unread notifications, which `unread` leaves out.
    pub github: usize,
}

impl Counts {
    pub fn of(&self, view: View) -> usize {
        match view {
            View::Screener => self.waiting,
            View::Unread => self.unread,
            // Every chat is here: what is unread has a view of its own, and its count.
            View::Inbox => 0,
            View::Only(Messenger::WhatsApp) => self.whatsapp,
            View::Only(Messenger::Telegram) => self.telegram,
            View::Only(Messenger::Signal) => self.signal,
            View::Only(Messenger::GitHub) => self.github,
        }
    }
}

/// Every chat of every messenger.
#[derive(Clone, Debug, Default)]
pub struct Inbox {
    chats: Vec<Chat>,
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
        for chat in chats.iter_mut().filter(|chat| !chat.unread) {
            if let Some(known) = self.get(&chat.key()) {
                chat.muted = known.muted;
            }
        }
        self.chats.retain(|chat| chat.messenger != messenger);
        self.chats.extend(chats);
    }

    pub fn get(&self, key: &Key) -> Option<&Chat> {
        self.chats.iter().find(|chat| chat.is(key))
    }

    fn get_mut(&mut self, key: &Key) -> Option<&mut Chat> {
        self.chats.iter_mut().find(|chat| chat.is(key))
    }

    /// Whether looking at the chat is reading it, which the messenger is told: only for a chat that was let in. One
    /// that waits in the Screener, or was refused, is looked at without a word to its sender.
    pub fn read_on_sight(&self, key: &Key) -> bool {
        self.get(key).is_some_and(|chat| chat.screen == Screen::In)
    }

    /// The chat a tool's answer names: by its ID, or where the answer gave its name (sigcli's `send`), the one chat
    /// of that name. An empty account is any of the messenger's.
    pub fn find(&self, messenger: Messenger, account: &str, id_or_name: &str) -> Option<Key> {
        let of = |chat: &&Chat| chat.messenger == messenger && (account.is_empty() || chat.account == account);
        if let Some(chat) = self.chats.iter().filter(of).find(|chat| chat.id == id_or_name) {
            return Some(chat.key());
        }
        let mut named = self.chats.iter().filter(of).filter(|chat| chat.name == id_or_name);
        match (named.next(), named.next()) {
            (Some(chat), None) => Some(chat.key()),
            _ => None,
        }
    }

    /// Every account a chat is listed for (in the Inbox or the Screener), by messenger, in order.
    pub fn accounts(&self) -> Vec<(Messenger, String)> {
        let mut accounts: Vec<(Messenger, String)> = self
            .chats
            .iter()
            .filter(|chat| chat.messenger.chats() && chat.last > 0 && chat.screen != Screen::Out)
            .map(|chat| (chat.messenger, chat.account.clone()))
            .collect();
        accounts.sort();
        accounts.dedup();
        accounts
    }

    /// The chats of a view whose name or newest message has `query` in it (all of them for an empty one), the one
    /// written to last first. A chat with nothing in it is not listed, and a refused one nowhere. An archived chat
    /// is listed only when searched for: [`Inbox::archived`] has them otherwise.
    pub fn list(&self, view: View, query: &str) -> Vec<&Chat> {
        let query = query.trim().to_lowercase();
        let mut chats: Vec<&Chat> = self
            .chats
            .iter()
            .filter(|chat| chat.last > 0)
            .filter(|chat| match view {
                View::Screener => chat.screen == Screen::Waiting,
                View::Unread => chat.counts(),
                View::Inbox => {
                    chat.messenger.chats() && chat.screen == Screen::In && (!chat.archived || !query.is_empty())
                }
                View::Only(messenger) => {
                    chat.screen == Screen::In && chat.messenger == messenger && (!chat.archived || !query.is_empty())
                }
            })
            .filter(|chat| {
                query.is_empty()
                    || chat.name.to_lowercase().contains(&query)
                    || chat.last_text.to_lowercase().contains(&query)
            })
            .collect();
        chats.sort_by(|a, b| {
            b.last
                .cmp(&a.last)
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

    /// The archived chats a view leaves out (every messenger's, or one's), the one written to last first: listed
    /// for taking one out of the archive.
    pub fn archived(&self, view: View) -> Vec<&Chat> {
        let mut chats: Vec<&Chat> = self
            .chats
            .iter()
            .filter(|chat| chat.last > 0 && chat.screen == Screen::In && chat.archived)
            .filter(|chat| match view {
                View::Inbox => chat.messenger.chats(),
                View::Only(messenger) => chat.messenger == messenger,
                View::Screener | View::Unread => false,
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

    pub fn counts(&self) -> Counts {
        let mut counts = Counts::default();
        for chat in self.chats.iter().filter(|chat| chat.last > 0) {
            if !chat.messenger.chats() {
                counts.github += usize::from(chat.unread);
                continue;
            }
            match chat.screen {
                Screen::Waiting => counts.waiting += 1,
                Screen::In if chat.counts() => {
                    counts.unread += 1;
                    match chat.messenger {
                        Messenger::WhatsApp => counts.whatsapp += 1,
                        Messenger::Telegram => counts.telegram += 1,
                        Messenger::Signal => counts.signal += 1,
                        Messenger::GitHub => {}
                    }
                }
                _ => {}
            }
        }
        counts
    }

    /// Takes a message a tool's `watch` just told of: its chat's line says who wrote last and what, and a message
    /// from someone else that is newer than the chat's last makes it unread, unless the chat is `reading` (on
    /// screen, where that is reading it). An edit or a delete changes nothing here: a listing says whether it was
    /// of the newest message.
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
        if matches!(message.kind.as_str(), "edit" | "delete") {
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

    /// Takes a chat out of what is known: a notification marked done, which its tool lists no more.
    pub fn remove(&mut self, key: &Key) {
        self.chats.retain(|chat| !chat.is(key));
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
        let one = (messenger, message.account.clone(), message.id.clone());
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
        let added = page.iter().filter(|m| !self.has(&m.id)).count();
        let mut rest = std::mem::take(&mut self.messages);
        rest.retain(|known| !page.iter().any(|m| m.id == known.id));
        self.messages = page;
        self.messages.extend(rest);
        // Stable: messages of one moment stay in the order they came in, which is the file's.
        self.messages.sort_by_key(|m| m.at);
        added
    }

    /// Takes the newest page, or new messages: they go after those here, the ones here already are taken as the
    /// page has them now. Answers how many were new.
    pub fn merge_newer(&mut self, page: Vec<Message>) -> usize {
        let added = page.iter().filter(|m| !self.has(&m.id)).count();
        self.messages.retain(|known| !page.iter().any(|m| m.id == known.id));
        self.messages.extend(page);
        self.messages.sort_by_key(|m| m.at);
        added
    }

    fn has(&self, id: &str) -> bool {
        self.messages.iter().any(|m| m.id == id)
    }

    /// Takes what `watch` told of this chat: a new message goes at the end, an edit changes the text of the message
    /// it names, and a delete leaves that message in place with nothing in it, as its line in the folder is.
    pub fn saw(&mut self, message: &Message) {
        let changed = |suffix: &str| message.id.rsplit_once(suffix).map(|(id, _)| id.to_string());
        match message.kind.as_str() {
            "edit" => {
                if let Some(id) = changed(":edit-")
                    && let Some(known) = self.messages.iter_mut().find(|m| m.id == id)
                {
                    known.text = message.text.clone();
                }
            }
            "delete" => {
                if let Some(id) = changed(":delete-")
                    && let Some(known) = self.messages.iter_mut().find(|m| m.id == id)
                {
                    known.kind = "delete".into();
                    known.text.clear();
                    known.media.clear();
                }
            }
            _ => {
                self.merge_newer(vec![message.clone()]);
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn chat(messenger: Messenger, id: &str, name: &str, last: i64) -> Chat {
        Chat {
            messenger,
            account: "Home".into(),
            id: id.into(),
            name: name.into(),
            group: false,
            last,
            unread: false,
            muted: false,
            archived: false,
            url: String::new(),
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
    fn the_inbox_is_every_messenger_newest_first() {
        let inbox = inbox();
        assert_eq!(
            names(&inbox.list(View::Inbox, "")),
            ["Book club", "Sam", "Dana Lee", "Loud group"]
        );
        assert_eq!(names(&inbox.list(View::Screener, "")), ["Stranger"]);
        // What is unread is what the bar counts: not a muted chat, a waiting one or a refused one.
        assert_eq!(names(&inbox.list(View::Unread, "")), ["Dana Lee"]);
        assert_eq!(inbox.counts().of(View::Unread), 1);
        assert_eq!(inbox.counts().of(View::Inbox), 0);
        assert_eq!(names(&inbox.list(View::Only(Messenger::WhatsApp), "")), ["Dana Lee"]);
        assert_eq!(names(&inbox.list(View::Inbox, " dAnA ")), ["Dana Lee"]);
        assert_eq!(names(&inbox.list(View::Inbox, "hello")).len(), 4);
        assert_eq!(names(&inbox.refused()), ["Spam"]);
        // A refused chat is unread nowhere, and a waiting one only waits.
        let counts = inbox.counts();
        assert_eq!(
            counts,
            Counts {
                waiting: 1,
                unread: 1,
                whatsapp: 1,
                telegram: 0,
                signal: 0,
                github: 0
            }
        );
        assert_eq!(counts.of(View::Screener), 1);
        assert_eq!(counts.of(View::Only(Messenger::Telegram)), 0);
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
    fn github_is_listed_and_counted_apart() {
        let mut inbox = Inbox::default();
        let mut review = chat(Messenger::GitHub, "101", "tides#7: Tide table is off by an hour", 300);
        review.unread = true;
        let key = review.key();
        inbox.set(Messenger::GitHub, vec![review]);
        inbox.set(Messenger::Signal, vec![chat(Messenger::Signal, "s1", "Sam", 200)]);
        let names = |inbox: &Inbox, view| -> Vec<String> {
            inbox.list(view, "").iter().map(|chat| chat.name.clone()).collect()
        };
        // Not among the chats with people, nor in what the bar counts; only under its own name.
        assert_eq!(names(&inbox, View::Inbox), ["Sam"]);
        assert!(names(&inbox, View::Unread).is_empty());
        assert_eq!(
            names(&inbox, View::Only(Messenger::GitHub)),
            ["tides#7: Tide table is off by an hour"]
        );
        let counts = inbox.counts();
        assert!(counts.unread == 0 && counts.github == 1 && counts.of(View::Only(Messenger::GitHub)) == 1);
        // Nothing is sent from it.
        assert_eq!(inbox.accounts(), [(Messenger::Signal, "Home".to_string())]);
        // Marked done, it is gone.
        inbox.remove(&key);
        assert!(names(&inbox, View::Only(Messenger::GitHub)).is_empty() && inbox.counts().github == 0);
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
        assert!(names(&inbox, View::Unread, "").is_empty() && inbox.counts().unread == 0);
        assert_eq!(names(&inbox, View::Inbox, "landlord"), ["Old landlord"]);
        assert_eq!(inbox.archived(View::Inbox).len(), 1);
        assert_eq!(inbox.archived(View::Only(Messenger::Signal)).len(), 1);
        assert!(
            inbox.archived(View::Only(Messenger::Telegram)).is_empty() && inbox.archived(View::Screener).is_empty()
        );
        // Taken out of the archive, it is a chat like any other.
        inbox.set_archived(&key, false);
        assert_eq!(names(&inbox, View::Inbox, ""), ["Sam", "Old landlord"]);
        assert!(inbox.archived(View::Inbox).is_empty() && inbox.counts().unread == 1);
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
        assert_eq!(inbox.counts().unread, 1);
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
}
