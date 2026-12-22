//! The rows of the chat list: a virtualized `gtk::ListView` factory whose ~15-25 recycled widgets show only what is in
//! the viewport, backed by a `gio::ListStore` of lightweight [`ChatItem`] objects patched in place so refreshes,
//! incoming messages and mark-read never tear down the list or jump the scroll position.

use gtk::subclass::prelude::ObjectSubclassIsExt;
use gtk::{gio, glib, pango, prelude::*};
use std::cell::{Cell, RefCell};
use std::collections::{HashMap, HashSet};
use std::rc::Rc;
use std::time::{Duration, Instant};

use crate::format::{draft_preview, one_line, preview_parts, short_time_at};
use crate::model::{Inbox, Key};
use crate::tools::{Chat, Draft, Messenger};

/// Snapshot of the fields that draw one row in the chat list. Display strings (dates, previews, single-line names) are
/// formatted lazily only when a row is actually bound to a visible widget.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct RowData {
    pub key: Key,
    pub name: String,
    pub group: bool,
    pub last: i64,
    pub unread: bool,
    pub muted: bool,
    pub counts: bool,
    pub last_from: String,
    pub last_from_me: bool,
    pub last_kind: String,
    pub last_text: String,
    pub draft: Option<Draft>,
    pub own_view: bool,
    pub several_accounts: bool,
    /// Bumped on language switches or periodic clock ticks so visible rows reformat their text and timestamps.
    pub locale_rev: u64,
}

impl RowData {
    pub fn from_chat(
        chat: &Chat,
        draft: Option<&Draft>,
        own_view: bool,
        several_accounts: bool,
        locale_rev: u64,
    ) -> Self {
        let last = chat.last.max(draft.map_or(0, |d| d.at.div_euclid(1000)));
        Self {
            key: chat.key(),
            name: chat.name.clone(),
            group: chat.group,
            last,
            unread: chat.unread,
            muted: chat.muted,
            counts: chat.counts(),
            last_from: chat.last_from.clone(),
            last_from_me: chat.last_from_me,
            last_kind: chat.last_kind.clone(),
            last_text: chat.last_text.clone(),
            draft: draft.cloned(),
            own_view,
            several_accounts,
            locale_rev,
        }
    }

    /// Zero-allocation comparison against live inbox state so unchanged rows allocate nothing on refresh.
    pub fn matches(
        &self,
        chat: &Chat,
        draft: Option<&Draft>,
        own_view: bool,
        several_accounts: bool,
        locale_rev: u64,
    ) -> bool {
        let last = chat.last.max(draft.map_or(0, |d| d.at.div_euclid(1000)));
        self.locale_rev == locale_rev
            && self.own_view == own_view
            && self.several_accounts == several_accounts
            && self.last == last
            && self.unread == chat.unread
            && self.muted == chat.muted
            && self.counts == chat.counts()
            && self.group == chat.group
            && self.last_from_me == chat.last_from_me
            && self.key.messenger == chat.messenger
            && self.key.account == chat.account
            && self.key.id == chat.id
            && self.name == chat.name
            && self.last_kind == chat.last_kind
            && self.last_from == chat.last_from
            && self.last_text == chat.last_text
            && self.draft.as_ref() == draft
    }
}

type UpdateFn = Box<dyn Fn(&RowData)>;

mod imp {
    use super::*;
    use gtk::subclass::prelude::*;

    #[derive(Default)]
    pub struct ChatItem {
        pub(super) data: RefCell<Option<RowData>>,
        pub(super) listener: RefCell<Option<(u64, UpdateFn)>>,
        pub(super) next_token: Cell<u64>,
    }

    #[glib::object_subclass]
    impl ObjectSubclass for ChatItem {
        const NAME: &'static str = "MessagesChatItem";
        type Type = super::ChatItem;
    }

    impl ObjectImpl for ChatItem {}
}

glib::wrapper! {
    /// One chat entry in the `gio::ListStore` backing the virtualized chat list.
    pub struct ChatItem(ObjectSubclass<imp::ChatItem>);
}

impl ChatItem {
    pub fn new(data: RowData) -> Self {
        let obj: Self = glib::Object::new();
        obj.imp().data.replace(Some(data));
        obj
    }

    pub fn matches(
        &self,
        chat: &Chat,
        draft: Option<&Draft>,
        own_view: bool,
        several_accounts: bool,
        locale_rev: u64,
    ) -> bool {
        self.imp()
            .data
            .borrow()
            .as_ref()
            .is_some_and(|d| d.matches(chat, draft, own_view, several_accounts, locale_rev))
    }

    /// Replaces the row's data and refreshes its bound visible widget (if any) in place.
    pub fn update(&self, data: RowData) {
        self.imp().data.replace(Some(data));
        if let Some((_, cb)) = self.imp().listener.borrow().as_ref()
            && let Some(data) = self.imp().data.borrow().as_ref()
        {
            cb(data);
        }
    }

    fn bind(&self, cb: UpdateFn) -> u64 {
        let imp = self.imp();
        let token = imp.next_token.get().wrapping_add(1);
        imp.next_token.set(token);
        if let Some(data) = imp.data.borrow().as_ref() {
            cb(data);
        }
        imp.listener.replace(Some((token, cb)));
        token
    }

    fn unbind(&self, token: u64) {
        let mut listener = self.imp().listener.borrow_mut();
        if listener.as_ref().is_some_and(|(t, _)| *t == token) {
            *listener = None;
        }
    }
}

/// Typed handles to the recycled widgets inside one materialized `GtkListItem`.
#[derive(Clone)]
struct RowWidgets {
    body: gtk::Box,
    dot: gtk::Label,
    sender: gtk::Label,
    group_icon: gtk::Image,
    draft_icon: gtk::Image,
    time: gtk::Label,
    snippet: gtk::Label,
    badge: gtk::Label,
}

fn label(text: &str, class: &str) -> gtk::Label {
    let l = gtk::Label::builder()
        .label(text)
        .xalign(0.0)
        .ellipsize(pango::EllipsizeMode::End)
        .single_line_mode(true)
        .use_markup(false)
        .build();
    l.add_css_class(class);
    l
}

fn set_label_if_changed(label: &gtk::Label, text: &str) {
    if label.label().as_str() != text {
        label.set_label(text);
    }
}

/// Caches the local clock briefly so binding a screenful of rows queries it once.
fn cached_now() -> Option<glib::DateTime> {
    thread_local! {
        static NOW: RefCell<Option<(Instant, Option<glib::DateTime>)>> = const { RefCell::new(None) };
    }
    NOW.with(|cell| {
        let mut guard = cell.borrow_mut();
        let fresh = guard
            .as_ref()
            .is_some_and(|(at, _)| at.elapsed() < Duration::from_secs(1));
        if !fresh {
            *guard = Some((Instant::now(), glib::DateTime::now_local().ok()));
        }
        guard.as_ref().and_then(|(_, dt)| dt.clone())
    })
}

fn apply(widgets: &RowWidgets, list_item: &gtk::ListItem, data: &RowData) {
    // A muted chat that is unread has its dot, fainter: the bar does not count it.
    set_label_if_changed(&widgets.dot, if data.unread { "●" } else { " " });
    omui::set_class(&widgets.dot, "muted", data.unread && data.muted);

    let name = one_line(&data.name);
    set_label_if_changed(&widgets.sender, &name);
    if widgets.group_icon.is_visible() != data.group {
        widgets.group_icon.set_visible(data.group);
    }
    let has_draft = data.draft.is_some();
    if widgets.draft_icon.is_visible() != has_draft {
        widgets.draft_icon.set_visible(has_draft);
    }
    let now = cached_now();
    set_label_if_changed(&widgets.time, &short_time_at(data.last, now.as_ref()));

    let snippet = match &data.draft {
        Some(draft) => draft_preview(draft),
        None => preview_parts(
            data.group,
            &data.last_from,
            data.last_from_me,
            &data.last_kind,
            &data.last_text,
        ),
    };
    set_label_if_changed(&widgets.snippet, &snippet);
    omui::set_class(&widgets.snippet, "draft", has_draft);

    // A small tag saying where a chat is: its messenger, and its account where the messenger has several. In a
    // messenger's own view (`own_view`) only the account is worth saying.
    let badge_text = match (data.own_view, data.several_accounts) {
        (true, false) => None,
        (true, true) => Some(one_line(&data.key.account)),
        (false, false) => Some(data.key.messenger.name().to_string()),
        (false, true) => Some(format!(
            "{} · {}",
            data.key.messenger.name(),
            one_line(&data.key.account)
        )),
    };
    match badge_text {
        Some(text) => {
            set_label_if_changed(&widgets.badge, &text);
            for messenger in Messenger::ALL {
                omui::set_class(
                    &widgets.badge,
                    messenger.source(),
                    !data.own_view && messenger == data.key.messenger,
                );
            }
            if !widgets.badge.is_visible() {
                widgets.badge.set_visible(true);
            }
        }
        None => {
            if widgets.badge.is_visible() {
                widgets.badge.set_visible(false);
            }
        }
    }

    omui::set_class(&widgets.body, "unread", data.counts);
    // What a screen reader says of the row, and what a QA script finds it by: the chat's name.
    list_item.set_accessible_label(&name);
}

struct BoundSlot {
    list_item: glib::WeakRef<gtk::ListItem>,
    widgets: RowWidgets,
    bound: Option<(ChatItem, u64)>,
}

/// Looks up the model position of whichever visible row in the `gtk::ListView` currently holds keyboard focus.
pub struct FocusTracker {
    slots: Rc<RefCell<HashMap<usize, BoundSlot>>>,
}

impl FocusTracker {
    pub fn focused_position(&self, window: &gtk::ApplicationWindow) -> Option<u32> {
        let focus = GtkWindowExt::focus(window)?;
        for slot in self.slots.borrow().values() {
            let Some(item) = slot.list_item.upgrade() else {
                continue;
            };
            if slot.bound.is_none() {
                continue;
            }
            let Some(row) = slot.widgets.body.parent() else {
                continue;
            };
            if focus == row || focus.is_ancestor(&row) {
                let pos = item.position();
                if pos != gtk::INVALID_LIST_POSITION {
                    return Some(pos);
                }
            }
        }
        None
    }

    /// Synchronously grabs keyboard focus on the materialized row at `pos`, returning whether one was found and
    /// focused.
    pub fn focus_position(&self, pos: u32) -> bool {
        let row = self.slots.borrow().values().find_map(|slot| {
            let item = slot.list_item.upgrade()?;
            (slot.bound.is_some() && item.position() == pos)
                .then(|| slot.widgets.body.parent())
                .flatten()
        });
        row.is_some_and(|row| row.grab_focus())
    }
}

/// Builds the `gtk::SignalListItemFactory` that recycles row widgets for the chat `gtk::ListView`, together with a
/// [`FocusTracker`] over its materialized rows.
pub fn factory() -> (gtk::SignalListItemFactory, FocusTracker) {
    let factory = gtk::SignalListItemFactory::new();
    let slots: Rc<RefCell<HashMap<usize, BoundSlot>>> = Rc::default();
    let tracker = FocusTracker { slots: slots.clone() };

    factory.connect_setup({
        let slots = slots.clone();
        move |_, obj| {
            let Some(list_item) = obj.downcast_ref::<gtk::ListItem>() else {
                return;
            };
            let top = gtk::Box::new(gtk::Orientation::Horizontal, 6);
            let dot = label(" ", "unread-dot");
            top.append(&dot);
            let sender = label("", "sender");
            sender.set_hexpand(true);
            top.append(&sender);
            let group_icon = omui::icon(omui::icons::name::USERS);
            group_icon.set_pixel_size(12);
            group_icon.add_css_class("time");
            group_icon.set_visible(false);
            top.append(&group_icon);
            let draft_icon = omui::icon(omui::icons::name::EDIT);
            draft_icon.set_pixel_size(12);
            draft_icon.add_css_class("draft-icon");
            draft_icon.set_visible(false);
            top.append(&draft_icon);
            let time = label("", "time");
            top.append(&time);

            let body = gtk::Box::new(gtk::Orientation::Vertical, 2);
            body.append(&top);
            // What was said has the line; where the chat is comes at its end, and gives way first.
            let bottom = gtk::Box::new(gtk::Orientation::Horizontal, 8);
            bottom.set_margin_start(16);
            let snippet = label("", "snippet");
            snippet.set_hexpand(true);
            bottom.append(&snippet);
            let badge = gtk::Label::builder()
                .use_markup(false)
                .valign(gtk::Align::Center)
                .ellipsize(pango::EllipsizeMode::End)
                .max_width_chars(22)
                .visible(false)
                .build();
            badge.add_css_class("account-badge");
            bottom.append(&badge);
            body.append(&bottom);

            list_item.set_child(Some(&body));
            let key = list_item.as_ptr() as usize;
            slots.borrow_mut().insert(
                key,
                BoundSlot {
                    list_item: list_item.downgrade(),
                    widgets: RowWidgets {
                        body,
                        dot,
                        sender,
                        group_icon,
                        draft_icon,
                        time,
                        snippet,
                        badge,
                    },
                    bound: None,
                },
            );
        }
    });

    factory.connect_bind({
        let slots = slots.clone();
        move |_, obj| {
            let Some(list_item) = obj.downcast_ref::<gtk::ListItem>() else {
                return;
            };
            let Some(item) = list_item.item().and_downcast::<ChatItem>() else {
                return;
            };
            let key = list_item.as_ptr() as usize;
            let (widgets, prev) = {
                let mut map = slots.borrow_mut();
                let Some(slot) = map.get_mut(&key) else { return };
                (slot.widgets.clone(), slot.bound.take())
            };
            if let Some((old_item, old_token)) = prev {
                old_item.unbind(old_token);
            }
            let weak_item = list_item.downgrade();
            let token = item.bind(Box::new(move |data| {
                if let Some(list_item) = weak_item.upgrade() {
                    apply(&widgets, &list_item, data);
                }
            }));
            if let Some(slot) = slots.borrow_mut().get_mut(&key) {
                slot.bound = Some((item, token));
            }
        }
    });

    factory.connect_unbind({
        let slots = slots.clone();
        move |_, obj| {
            let Some(list_item) = obj.downcast_ref::<gtk::ListItem>() else {
                return;
            };
            let key = list_item.as_ptr() as usize;
            let prev = slots.borrow_mut().get_mut(&key).and_then(|slot| slot.bound.take());
            if let Some((old_item, old_token)) = prev {
                old_item.unbind(old_token);
            }
        }
    });

    factory.connect_teardown(move |_, obj| {
        if let Some(list_item) = obj.downcast_ref::<gtk::ListItem>() {
            let key = list_item.as_ptr() as usize;
            if let Some(slot) = slots.borrow_mut().remove(&key)
                && let Some((old_item, old_token)) = slot.bound
            {
                old_item.unbind(old_token);
            }
        }
    });

    (factory, tracker)
}

fn same_key(key: &Key, chat: &Chat) -> bool {
    key.messenger == chat.messenger && key.account == chat.account && key.id == chat.id
}

fn update_at(
    store: &gio::ListStore,
    index: usize,
    chat: &Chat,
    inbox: &Inbox,
    own_view: bool,
    several: &HashSet<Messenger>,
    locale_rev: u64,
) {
    let Some(item) = store.item(index as u32).and_downcast::<ChatItem>() else {
        return;
    };
    let draft = inbox.draft_of(chat);
    let sev = several.contains(&chat.messenger);
    if !item.matches(chat, draft, own_view, sev, locale_rev) {
        item.update(RowData::from_chat(chat, draft, own_view, sev, locale_rev));
    }
}

/// Patches `store` and `shown` to match `chats` with minimal model mutations:
/// - Identical order: updates only changed rows in place (zero splices, zero scroll or focus churn).
/// - Single row moved (e.g. a chat receives a message and rises to the top): removes and inserts that one item.
/// - General change (add/remove/filter/view switch): keeps common prefix and suffix intact and applies one `splice`.
///
/// Returns `true` if item positions in `store` changed.
pub fn sync_store(
    store: &gio::ListStore,
    shown: &mut Vec<Key>,
    chats: &[&Chat],
    inbox: &Inbox,
    own_view: bool,
    several: &HashSet<Messenger>,
    locale_rev: u64,
) -> bool {
    let old_len = shown.len();
    let new_len = chats.len();

    let mut prefix = 0;
    while prefix < old_len && prefix < new_len && same_key(&shown[prefix], chats[prefix]) {
        prefix += 1;
    }

    // Fast path 1: identical key order — update changed items in place with zero model mutations.
    if prefix == old_len && prefix == new_len {
        for (i, chat) in chats.iter().enumerate() {
            update_at(store, i, chat, inbox, own_view, several, locale_rev);
        }
        return false;
    }

    let mut suffix = 0;
    while suffix < old_len - prefix
        && suffix < new_len - prefix
        && same_key(&shown[old_len - 1 - suffix], chats[new_len - 1 - suffix])
    {
        suffix += 1;
    }

    // Fast path 2: a single chat moved up or down (the common case when a message arrives in a chat below row 0).
    if old_len == new_len && old_len - prefix - suffix >= 2 {
        let (first, last) = (prefix, old_len - 1 - suffix);
        let single_move =
            if same_key(&shown[last], chats[first]) && (first..last).all(|i| same_key(&shown[i], chats[i + 1])) {
                Some((last, first))
            } else if same_key(&shown[first], chats[last]) && (first..last).all(|i| same_key(&shown[i + 1], chats[i])) {
                Some((first, last))
            } else {
                None
            };
        if let Some((from, to)) = single_move
            && let Some(moved) = store.item(from as u32)
        {
            store.remove(from as u32);
            store.insert(to as u32, &moved);
            let key = shown.remove(from);
            shown.insert(to, key);
            for (i, chat) in chats.iter().enumerate() {
                update_at(store, i, chat, inbox, own_view, several, locale_rev);
            }
            return true;
        }
    }

    // Update unchanged prefix and suffix items in place before splicing the middle range.
    for (i, chat) in chats[..prefix].iter().enumerate() {
        update_at(store, i, chat, inbox, own_view, several, locale_rev);
    }
    for k in 0..suffix {
        let old_i = old_len - suffix + k;
        let new_i = new_len - suffix + k;
        update_at(store, old_i, chats[new_i], inbox, own_view, several, locale_rev);
    }

    let removed = (old_len - prefix - suffix) as u32;
    let added: Vec<ChatItem> = chats[prefix..new_len - suffix]
        .iter()
        .map(|chat| {
            ChatItem::new(RowData::from_chat(
                chat,
                inbox.draft_of(chat),
                own_view,
                several.contains(&chat.messenger),
                locale_rev,
            ))
        })
        .collect();
    store.splice(prefix as u32, removed, &added);

    let new_keys = chats[prefix..new_len - suffix].iter().map(|chat| chat.key());
    shown.splice(prefix..old_len - suffix, new_keys);
    true
}
