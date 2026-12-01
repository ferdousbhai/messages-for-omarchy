//! What the window shows, worked out from what the tools say: every messenger's chats as one list, which of them
//! each view holds, the counts beside the views, and an open conversation kept current as its messages change. No
//! GTK in this file.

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
        self.screen == Screen::In && self.unread && !self.muted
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
        }
    }
}

/// Every chat of every messenger.
#[derive(Clone, Debug, Default)]
pub struct Inbox {
    chats: Vec<Chat>,
}

impl Inbox {
    /// Takes one messenger's chats as its tool just listed them, in place of what was known of it.
    pub fn set(&mut self, messenger: Messenger, chats: Vec<Chat>) {
        self.chats.retain(|chat| chat.messenger != messenger);
        self.chats.extend(chats);
    }

    pub fn get(&self, key: &Key) -> Option<&Chat> {
        self.chats.iter().find(|chat| chat.is(key))
    }

    fn get_mut(&mut self, key: &Key) -> Option<&mut Chat> {
        self.chats.iter_mut().find(|chat| chat.is(key))
    }

    /// The chats of a view whose name or newest message has `query` in it (all of them for an empty one), the one
    /// written to last first. A chat with nothing in it is not listed, and a refused one nowhere.
    pub fn list(&self, view: View, query: &str) -> Vec<&Chat> {
        let query = query.trim().to_lowercase();
        let mut chats: Vec<&Chat> = self
            .chats
            .iter()
            .filter(|chat| chat.last > 0)
            .filter(|chat| match view {
                View::Screener => chat.screen == Screen::Waiting,
                View::Unread => chat.counts(),
                View::Inbox => chat.screen == Screen::In,
                View::Only(messenger) => chat.screen == Screen::In && chat.messenger == messenger,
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

    pub fn counts(&self) -> Counts {
        let mut counts = Counts::default();
        for chat in self.chats.iter().filter(|chat| chat.last > 0) {
            match chat.screen {
                Screen::Waiting => counts.waiting += 1,
                Screen::In if chat.counts() => {
                    counts.unread += 1;
                    match chat.messenger {
                        Messenger::WhatsApp => counts.whatsapp += 1,
                        Messenger::Telegram => counts.telegram += 1,
                        Messenger::Signal => counts.signal += 1,
                    }
                }
                _ => {}
            }
        }
        counts
    }

    /// Takes a message a tool's `watch` just told of: its chat's line says who wrote last and what, and the chat is
    /// unread unless it is yours or the chat is `open` on screen. Answers false for a chat that is not known yet,
    /// which is when to ask the tool for its chats again.
    pub fn saw(&mut self, messenger: Messenger, message: &Message, open: Option<&Key>) -> bool {
        let key = Key {
            messenger,
            account: message.account.clone(),
            id: message.thread.clone(),
        };
        let is_open = open == Some(&key);
        let Some(chat) = self.get_mut(&key) else { return false };
        match message.kind.as_str() {
            // A change to an older message says nothing new of the chat, unless it is the newest one that changed.
            "edit" | "delete" => {
                if message.kind == "delete" && chat.last_kind != "delete" {
                    return true;
                }
            }
            _ => {
                let at = message.at / 1000;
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
                    chat.muted = false;
                    chat.screen = Screen::In;
                } else if !is_open {
                    chat.unread = true;
                }
            }
        }
        true
    }

    pub fn set_unread(&mut self, key: &Key, unread: bool) {
        if let Some(chat) = self.get_mut(key) {
            chat.unread = unread;
            chat.muted &= unread;
        }
    }

    pub fn set_screen(&mut self, key: &Key, screen: Screen) {
        if let Some(chat) = self.get_mut(key) {
            chat.screen = screen;
        }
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

    /// Takes a page as `messages` printed it: messages that are here already are taken as they are now, and the
    /// rest find their place by time. Answers how many were new.
    pub fn merge(&mut self, page: Vec<Message>) -> usize {
        let mut added = 0;
        for message in page {
            match self.messages.iter_mut().find(|m| m.id == message.id) {
                Some(known) => *known = message,
                None => {
                    self.messages.push(message);
                    added += 1;
                }
            }
        }
        // Stable: messages of one moment stay in the order they came in, which is the file's.
        self.messages.sort_by_key(|m| m.at);
        added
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
                self.merge(vec![message.clone()]);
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
                signal: 0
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
        assert!(inbox.saw(
            Messenger::Signal,
            &message("s1", "S9", 950_000, false, "you there?"),
            None
        ));
        let top = inbox.list(View::Inbox, "")[0];
        assert!(top.name == "Sam" && top.unread && top.last == 950 && top.last_text == "you there?");
        // The same ID under another messenger is another chat.
        assert!(!inbox.saw(Messenger::Telegram, &message("s1", "S9", 950_000, false, "x"), None));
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
        // An older message that arrives late does not become the newest.
        inbox.saw(Messenger::Signal, &message("s1", "S0", 10_000, false, "old"), None);
        assert_eq!(inbox.get(&sam).unwrap().last_text, "here");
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
            open.merge(vec![
                message("c", "M3", 3000, false, "three"),
                message("c", "M4", 4000, true, "four")
            ]),
            2
        );
        // An older page, whose last message is the one already here.
        assert_eq!(open.oldest(), Some(3000));
        assert_eq!(
            open.merge(vec![
                message("c", "M1", 1000, false, "one"),
                message("c", "M2", 3000, false, "two"),
                message("c", "M3", 3000, false, "three"),
            ]),
            2
        );
        let ids = |open: &Conversation| open.messages().iter().map(|m| m.id.clone()).collect::<Vec<_>>();
        assert_eq!(ids(&open), ["M1", "M3", "M2", "M4"]);

        open.saw(&message("c", "M5", 5000, false, "five"));
        let mut edit = message("c", "M3:edit-6000", 6000, false, "three!");
        edit.kind = "edit".into();
        open.saw(&edit);
        let mut delete = message("c", "M4:delete-7000", 7000, true, "");
        delete.kind = "delete".into();
        open.saw(&delete);
        assert_eq!(ids(&open), ["M1", "M3", "M2", "M4", "M5"]);
        assert_eq!(open.messages()[1].text, "three!");
        assert!(open.messages()[3].kind == "delete" && open.messages()[3].text.is_empty());
        // A redelivery changes nothing.
        open.saw(&message("c", "M5", 5000, false, "five"));
        assert_eq!(open.messages().len(), 5);
    }
}
