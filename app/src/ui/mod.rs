//! The window: a sidebar of views, the chats of the one chosen, and the conversation that is open. What it shows is
//! read from the tools (`crate::tools`) on worker threads and kept in `crate::model`; nothing here talks to a
//! messenger itself.
//!
//! Names and messages are other people's: every label that shows one is plain text, never markup.

mod dialogs;
mod reader;
mod rows;
pub mod shortcuts;

use gtk::{gio, glib, pango, prelude::*};
use omui::icons::name;
use omui::tr;
use std::cell::{Cell, RefCell};
use std::collections::{BTreeMap, HashMap};
use std::rc::Rc;
use std::time::Duration;

use crate::model::{Conversation, Inbox, Key, View};
use crate::tools::{self, Messenger, Screen, Tool, Watch, Watched};

/// How many messages a conversation asks for at a time.
const PAGE: usize = 80;
/// How long after a watch ended it is tried again: its sync may be starting.
const WATCH_AGAIN: Duration = Duration::from_secs(20);
/// How often the chats are asked for again whatever happened: what was read on a phone only shows that way where the
/// bar's line is not written.
const REFRESH: Duration = Duration::from_secs(120);

pub struct Ui {
    pub window: gtk::ApplicationWindow,
    pub shell: Rc<omui::Shell>,
    pub keys: omui::Keys,
    pub picker: Rc<dyn omui::FilePicker>,
    pub tools: Vec<Tool>,

    inbox: RefCell<Inbox>,
    view: Cell<View>,
    views: Vec<View>,
    nav: gtk::ListBox,
    badges: Vec<gtk::Label>,
    search: gtk::SearchEntry,
    title: gtk::Label,
    title_icon: gtk::Box,
    subtitle: gtk::Label,
    trouble: gtk::Label,
    /// The way back for a chat that was refused: only in the Screener, and only when there is one.
    refused: gtk::Button,
    list: gtk::ListBox,
    list_stack: gtk::Stack,
    empty: gtk::Label,
    /// The chats the list shows, row by row.
    shown: RefCell<Vec<Key>>,
    /// Set while the list is built again, so that the selection it restores opens nothing.
    building: Cell<bool>,
    /// Whether each messenger's chats have been listed at least once.
    listed: RefCell<HashMap<Messenger, bool>>,

    reader: reader::Reader,
    reader_stack: gtk::Stack,
    open: RefCell<Option<Key>>,
    conversation: RefCell<Conversation>,
    /// A chat the window was asked to show (a click in the bar's card) before its messenger's chats were listed.
    wanted: RefCell<Option<Key>>,
    /// Counts the conversations opened, so that an answer for one that is no longer open is dropped.
    opened: Cell<u64>,

    /// What is wrong with each messenger, in the tool's words or ours.
    troubles: RefCell<BTreeMap<Messenger, Trouble>>,
    watches: RefCell<HashMap<Messenger, Watch>>,
    /// The newest message each watch told of (unix ms): where the next one catches up from.
    seen: RefCell<HashMap<Messenger, i64>>,
    events: async_channel::Sender<(Messenger, Watched)>,
    refresh_queued: Cell<bool>,
    monitor: RefCell<Option<gio::FileMonitor>>,
}

/// Why a messenger's chats may be out of date.
#[derive(Clone, Debug, PartialEq, Eq)]
enum Trouble {
    /// Its tool is older than the window needs.
    Old,
    /// No sync is running to tell of new messages.
    NotSyncing,
    /// Its chats could not be listed.
    List(String),
}

impl Ui {
    pub fn new(app: &gtk::Application) -> Rc<Self> {
        let window = gtk::ApplicationWindow::builder()
            .application(app)
            .title("Messages")
            .default_width(1320)
            .default_height(840)
            .build();
        window.set_icon_name(Some(crate::NAME));
        let tools = tools::installed();

        // Sidebar
        let sidebar = gtk::Box::new(gtk::Orientation::Vertical, 0);
        sidebar.add_css_class("sidebar");
        sidebar.set_width_request(200);
        let brand = gtk::Box::new(gtk::Orientation::Horizontal, 10);
        brand.add_css_class("brand");
        brand.append(&omui::icon(name::CHAT));
        brand.append(&gtk::Label::new(Some("messages")));
        sidebar.append(&brand);
        let compose_box = gtk::Box::new(gtk::Orientation::Horizontal, 0);
        compose_box.append(&omui::icon(name::COMPOSE));
        let compose_label = gtk::Label::builder().xalign(0.0).build();
        omui::i18n::bind_label(&compose_label, "New message");
        compose_box.append(&compose_label);
        let compose_btn = gtk::Button::builder().child(&compose_box).build();
        omui::i18n::bind_tooltip(&compose_btn, "New message (c)");
        compose_btn.add_css_class("suggested-action");
        compose_btn.add_css_class("compose");
        compose_btn.set_sensitive(!tools.is_empty());
        sidebar.append(&compose_btn);

        let mut views = vec![View::Screener, View::Unread, View::Inbox];
        views.extend(tools.iter().map(|tool| View::Only(tool.messenger)));
        let nav = gtk::ListBox::new();
        nav.set_selection_mode(gtk::SelectionMode::Single);
        nav.set_header_func(|row, _| {
            if row.index() == 3 {
                let heading = gtk::Label::builder().xalign(0.0).build();
                omui::i18n::bind_label(&heading, "Messengers");
                heading.add_css_class("nav-heading");
                row.set_header(Some(&heading));
            } else {
                row.set_header(gtk::Widget::NONE);
            }
        });
        let mut badges = Vec::new();
        let mut wide_only: Vec<gtk::Widget> = vec![brand.upcast(), compose_label.upcast()];
        for view in &views {
            let row_box = gtk::Box::new(gtk::Orientation::Horizontal, 0);
            row_box.append(&omui::icon(view_icon(*view)));
            let label = gtk::Label::builder().xalign(0.0).hexpand(true).build();
            let view = *view;
            omui::i18n::bind(&label, move |label| label.set_label(&view_title(view)));
            row_box.append(&label);
            wide_only.push(label.upcast());
            // The Screener's count asks for a decision; the others only say how much is unread.
            let badge = if view == View::Screener {
                omui::badge("", "")
            } else {
                gtk::Label::builder().css_classes(["count", "numeric"]).build()
            };
            badge.set_visible(false);
            row_box.append(&badge);
            badges.push(badge);
            nav.append(
                &gtk::ListBoxRow::builder()
                    .css_classes(["sidebar-row"])
                    .child(&row_box)
                    .build(),
            );
        }
        omui::single_tab_stop(&nav);
        sidebar.append(&nav);
        let spacer = gtk::Box::new(gtk::Orientation::Vertical, 0);
        spacer.set_vexpand(true);
        sidebar.append(&spacer);
        let accounts_box = gtk::Box::new(gtk::Orientation::Horizontal, 0);
        accounts_box.append(&omui::icon(name::USER));
        let accounts_label = gtk::Label::builder().xalign(0.0).build();
        omui::i18n::bind_label(&accounts_label, "Accounts");
        accounts_box.append(&accounts_label);
        wide_only.push(accounts_label.upcast());
        let accounts_btn = gtk::Button::builder()
            .child(&accounts_box)
            .css_classes(["flat", "sidebar-footer"])
            .build();
        omui::i18n::bind_tooltip(&accounts_btn, "Linked accounts: WhatsApp, Telegram, Signal");
        sidebar.append(&accounts_btn);
        let hint = gtk::Label::builder()
            .xalign(0.0)
            .css_classes(["hint", "dim-label", "caption"])
            .build();
        omui::i18n::bind_label(&hint, "? all shortcuts");
        sidebar.append(&hint);
        wide_only.push(hint.upcast());

        // The chats
        let middle = gtk::Box::new(gtk::Orientation::Vertical, 0);
        middle.set_width_request(260);
        let search = gtk::SearchEntry::new();
        omui::i18n::bind(&search, |search| search.set_placeholder_text(Some(&tr("Search chats"))));
        search.add_css_class("chat-search");
        middle.append(&search);
        let title_row = gtk::Box::new(gtk::Orientation::Horizontal, 8);
        title_row.add_css_class("column-title");
        let title_icon = gtk::Box::new(gtk::Orientation::Horizontal, 0);
        title_row.append(&title_icon);
        let title = gtk::Label::builder().xalign(0.0).build();
        title_row.append(&title);
        middle.append(&title_row);
        let subtitle = gtk::Label::builder()
            .xalign(0.0)
            .ellipsize(pango::EllipsizeMode::End)
            .build();
        subtitle.add_css_class("column-sub");
        middle.append(&subtitle);
        let trouble = gtk::Label::builder().xalign(0.0).wrap(true).visible(false).build();
        trouble.add_css_class("trouble");
        middle.append(&trouble);
        let refused = gtk::Button::builder()
            .halign(gtk::Align::Start)
            .css_classes(["flat", "refused"])
            .visible(false)
            .build();
        middle.append(&refused);
        let list = gtk::ListBox::new();
        list.set_selection_mode(gtk::SelectionMode::Single);
        list.add_css_class("chatlist");
        let empty = gtk::Label::builder()
            .wrap(true)
            .justify(gtk::Justification::Center)
            .build();
        empty.add_css_class("status-line");
        empty.add_css_class("empty");
        empty.set_valign(gtk::Align::Start);
        let scroller = gtk::ScrolledWindow::builder()
            .child(&list)
            .vexpand(true)
            .hscrollbar_policy(gtk::PolicyType::Never)
            .build();
        // ListBox::remove_all() also drops a placeholder, so the empty state is a stack page.
        let list_stack = gtk::Stack::new();
        list_stack.set_vexpand(true);
        list_stack.add_named(&scroller, Some("list"));
        list_stack.add_named(&empty, Some("empty"));
        middle.append(&list_stack);

        // The conversation
        let reader = reader::Reader::new();
        let placeholder = Rc::new(omui::EmptyState::new(Some(name::CHAT), "", None));
        let write_placeholder = {
            let placeholder = placeholder.clone();
            move || {
                placeholder.set_title(&tr("No chat is open"));
                placeholder.set_description(&tr(
                    "j / k to move · 1, 2 and 3 for the Screener, what is unread and the Inbox\n? for all keys",
                ));
            }
        };
        write_placeholder();
        omui::i18n::on_change(&placeholder.widget, write_placeholder);
        let reader_stack = gtk::Stack::new();
        reader_stack.add_named(&placeholder.widget, Some("empty"));
        reader_stack.add_named(&reader.widget, Some("chat"));
        reader_stack.set_visible_child_name("empty");

        let paned = gtk::Paned::builder()
            .orientation(gtk::Orientation::Horizontal)
            .start_child(&middle)
            .end_child(&reader_stack)
            .position(400)
            .shrink_start_child(false)
            .resize_start_child(false)
            .hexpand(true)
            .build();
        let root = gtk::Box::new(gtk::Orientation::Horizontal, 0);
        root.append(&sidebar);
        if tools.is_empty() {
            root.append(&setup_page());
        } else {
            root.append(&paned);
        }
        // In a narrow window (a tile beside others) the sidebar keeps its icons and gives its words away.
        omui::on_narrow(&root, 900, move |narrow| {
            for widget in &wide_only {
                widget.set_visible(!narrow);
            }
        });

        let shell = omui::Shell::new(&window, &root);
        let keys = omui::Keys::new(&window);
        let (events, incoming) = async_channel::unbounded();
        let ui = Rc::new(Self {
            window,
            shell,
            keys,
            picker: Rc::new(omui::PortalFilePicker::new()),
            tools,
            inbox: RefCell::default(),
            view: Cell::new(View::Inbox),
            views,
            nav,
            badges,
            search,
            title,
            title_icon,
            subtitle,
            trouble,
            refused,
            list,
            list_stack,
            empty,
            shown: RefCell::default(),
            building: Cell::new(false),
            listed: RefCell::default(),
            reader,
            reader_stack,
            open: RefCell::default(),
            conversation: RefCell::default(),
            wanted: RefCell::default(),
            opened: Cell::new(0),
            troubles: RefCell::default(),
            watches: RefCell::default(),
            seen: RefCell::default(),
            events,
            refresh_queued: Cell::new(false),
            monitor: RefCell::default(),
        });

        let weak = Rc::downgrade(&ui);
        compose_btn.connect_clicked({
            let weak = weak.clone();
            move |_| {
                if let Some(ui) = weak.upgrade() {
                    dialogs::new_message(&ui);
                }
            }
        });
        accounts_btn.connect_clicked({
            let weak = weak.clone();
            move |_| {
                if let Some(ui) = weak.upgrade() {
                    dialogs::accounts(&ui);
                }
            }
        });
        ui.refused.connect_clicked({
            let weak = weak.clone();
            move |_| {
                if let Some(ui) = weak.upgrade() {
                    dialogs::refused(&ui);
                }
            }
        });
        ui.nav.connect_row_selected({
            let weak = weak.clone();
            move |_, row| {
                if let (Some(ui), Some(row)) = (weak.upgrade(), row)
                    && let Some(view) = ui.views.get(row.index() as usize)
                    && ui.view.get() != *view
                {
                    ui.view.set(*view);
                    ui.show_view();
                }
            }
        });
        ui.list.connect_row_selected({
            let weak = weak.clone();
            move |_, row| {
                if let (Some(ui), Some(row)) = (weak.upgrade(), row)
                    && !ui.building.get()
                {
                    let key = ui.shown.borrow().get(row.index() as usize).cloned();
                    if let Some(key) = key {
                        ui.open_chat(&key);
                    }
                }
            }
        });
        ui.search.connect_search_changed({
            let weak = weak.clone();
            move |_| {
                if let Some(ui) = weak.upgrade() {
                    ui.rebuild_rows();
                }
            }
        });
        ui.search.connect_stop_search({
            let weak = weak.clone();
            move |search| {
                search.set_text("");
                if let Some(ui) = weak.upgrade() {
                    ui.list_focus();
                }
            }
        });
        reader::connect(&ui);
        ui.add_keys();
        shortcuts::install(&ui.window);
        omui::quit_keys(&ui.window);
        // Rows carry dates and words of ours; they are written again in the language of the moment.
        omui::i18n::on_change(&ui.window, {
            let weak = weak.clone();
            move || {
                if let Some(ui) = weak.upgrade() {
                    ui.show_view();
                    ui.show_trouble();
                    ui.render_conversation(false);
                }
            }
        });

        // What the watches tell of, on the main loop.
        glib::spawn_future_local({
            let weak = weak.clone();
            async move {
                while let Ok((messenger, event)) = incoming.recv().await {
                    let Some(ui) = weak.upgrade() else { break };
                    ui.watched(messenger, event);
                }
            }
        });
        // The watches are commands of their own: they end with the window, not some time after it.
        ui.window.connect_close_request({
            let weak = weak.clone();
            move |_| {
                if let Some(ui) = weak.upgrade() {
                    ui.watches.borrow_mut().clear();
                    ui.monitor.replace(None);
                }
                glib::Propagation::Proceed
            }
        });

        ui.select_nav(View::Inbox);
        ui.show_view();
        ui.refresh();
        for tool in ui.tools.clone() {
            ui.start_watch(&tool);
        }
        ui.follow_bar();
        glib::timeout_add_local(REFRESH, {
            let weak = weak.clone();
            move || match weak.upgrade() {
                Some(ui) if ui.is_open() => {
                    ui.refresh();
                    glib::ControlFlow::Continue
                }
                _ => glib::ControlFlow::Break,
            }
        });
        ui
    }

    pub fn present(&self) {
        self.window.present();
    }

    /// Whether the window is still there. Closed, it is gone for good, though the app may live a little longer for
    /// work that is under way.
    pub fn is_open(&self) -> bool {
        self.window.application().is_some()
    }

    /// Shows the Screener, as a click on it in the sidebar does: for `messages messages:screener`.
    pub fn show_screener(self: &Rc<Self>) {
        self.set_view(View::Screener);
    }

    /// Shows one chat, as choosing it in its list does: for a click on it in the bar's card
    /// (`messages messages:chat/…`). One that is not listed yet is shown once its messenger's chats are; one that
    /// was refused, or that no tool knows, is not shown at all.
    pub fn show_chat(self: &Rc<Self>, key: Key) {
        let screen = self.inbox.borrow().get(&key).map(|chat| chat.screen);
        match screen {
            Some(Screen::Out) => {}
            Some(screen) => {
                self.wanted.replace(None);
                if !self.search.text().is_empty() {
                    self.search.set_text("");
                }
                self.set_view(if screen == Screen::Waiting {
                    View::Screener
                } else {
                    View::Inbox
                });
                let row = self.shown.borrow().iter().position(|shown| *shown == key);
                if let Some(row) = row.and_then(|index| self.list.row_at_index(index as i32)) {
                    // Choosing the row is what opens the chat.
                    self.list.select_row(Some(&row));
                    row.grab_focus();
                }
            }
            None => {
                self.wanted.replace(Some(key));
            }
        }
    }

    pub fn tool(&self, messenger: Messenger) -> Option<Tool> {
        self.tools.iter().find(|tool| tool.messenger == messenger).cloned()
    }

    fn add_keys(self: &Rc<Self>) {
        let on = |key: &str, action: fn(&Rc<Ui>)| {
            let ui = Rc::downgrade(self);
            self.keys.on(key, move || {
                if let Some(ui) = ui.upgrade().filter(|ui| !ui.tools.is_empty()) {
                    action(&ui);
                }
            });
        };
        on("j", |ui| ui.move_selection(1));
        on("k", |ui| ui.move_selection(-1));
        on("r", |ui| ui.reader.focus_composer());
        on("c", dialogs::new_message);
        on("/", |ui| {
            ui.search.grab_focus();
        });
        on("y", |ui| ui.decide("approve"));
        on("n", |ui| ui.decide("refuse"));
        on("<Shift>r", |ui| {
            ui.refresh();
            ui.shell.toast(&tr("Refreshed"));
        });
        for digit in 1..=9u8 {
            let ui = Rc::downgrade(self);
            self.keys.on(&digit.to_string(), move || {
                if let Some(ui) = ui.upgrade()
                    && let Some(view) = ui.views.get(usize::from(digit - 1))
                {
                    ui.set_view(*view);
                }
            });
        }
    }

    // ---- views and the list ----

    fn select_nav(&self, view: View) {
        if let Some(index) = self.views.iter().position(|v| *v == view) {
            self.nav.select_row(self.nav.row_at_index(index as i32).as_ref());
        }
    }

    fn set_view(self: &Rc<Self>, view: View) {
        if !self.views.contains(&view) {
            return;
        }
        self.view.set(view);
        self.select_nav(view);
        self.show_view();
        self.list_focus();
    }

    /// Writes the view's title and builds its rows.
    fn show_view(self: &Rc<Self>) {
        let view = self.view.get();
        omui::clear(&self.title_icon);
        self.title_icon.append(&omui::icon(view_icon(view)));
        self.title.set_label(&view_title(view));
        self.rebuild_rows();
    }

    fn list_focus(&self) {
        match self.list.selected_row() {
            Some(row) => row.grab_focus(),
            None => self.list.grab_focus(),
        };
    }

    /// Builds the rows of the view from what is known, keeping the open chat selected, and the counts beside them.
    fn rebuild_rows(self: &Rc<Self>) {
        let view = self.view.get();
        let query = self.search.text().to_string();
        let open = self.open.borrow().clone();
        self.building.set(true);
        self.list.remove_all();
        let mut shown = Vec::new();
        let counts;
        {
            let inbox = self.inbox.borrow();
            let chats = inbox.list(view, &query);
            // An account is only named where a messenger has more than one.
            let mut accounts: HashMap<Messenger, Vec<&str>> = HashMap::new();
            for chat in inbox
                .list(View::Inbox, "")
                .into_iter()
                .chain(inbox.list(View::Screener, ""))
            {
                let known = accounts.entry(chat.messenger).or_default();
                if !known.contains(&chat.account.as_str()) {
                    known.push(&chat.account);
                }
            }
            for chat in &chats {
                let several = accounts.get(&chat.messenger).is_some_and(|known| known.len() > 1);
                let row = rows::chat_row(chat, matches!(view, View::Only(_)), several);
                self.list.append(&row);
                if open.as_ref() == Some(&chat.key()) {
                    self.list.select_row(Some(&row));
                }
                shown.push(chat.key());
            }
            counts = inbox.counts();
        }
        let refused = self.inbox.borrow().refused().len();
        self.refused
            .set_label(&omui::trn!("{n} refused chats…", refused as i64));
        self.refused.set_visible(view == View::Screener && refused > 0);
        let none = shown.is_empty();
        self.shown.replace(shown);
        self.building.set(false);

        for (view, badge) in self.views.iter().zip(&self.badges) {
            let count = counts.of(*view);
            badge.set_label(&omui::i18n::format_int(count as i64));
            badge.set_visible(count > 0);
        }
        let all_listed = {
            let listed = self.listed.borrow();
            self.tools
                .iter()
                .all(|tool| listed.get(&tool.messenger).copied().unwrap_or(false))
        };
        self.subtitle.set_label(&match view {
            View::Screener => omui::trn!("{n} chats waiting", counts.waiting as i64),
            View::Inbox => omui::trn!("{n} unread chats", counts.unread as i64),
            _ => omui::trn!("{n} unread chats", counts.of(view) as i64),
        });
        self.empty.set_label(&if !all_listed && none {
            tr("Loading…")
        } else if !query.trim().is_empty() {
            tr("No chat matches.")
        } else if view == View::Screener {
            tr("Nobody is waiting.\n\nA chat that someone you don't know begins waits here for your yes or no.")
        } else if view == View::Unread {
            tr("Nothing unread.")
        } else {
            tr("No chats yet.")
        });
        self.list_stack
            .set_visible_child_name(if none { "empty" } else { "list" });
    }

    fn move_selection(self: &Rc<Self>, delta: i32) {
        let count = self.shown.borrow().len() as i32;
        if count == 0 {
            return;
        }
        let next = match self.list.selected_row() {
            Some(row) => (row.index() + delta).clamp(0, count - 1),
            None if delta > 0 => 0,
            None => count - 1,
        };
        if let Some(row) = self.list.row_at_index(next) {
            self.list.select_row(Some(&row));
            row.grab_focus();
        }
    }

    // ---- what the tools say ----

    /// Asks every tool for its chats again.
    pub fn refresh(self: &Rc<Self>) {
        for tool in self.tools.clone() {
            self.refresh_one(tool);
        }
    }

    fn refresh_one(self: &Rc<Self>, tool: Tool) {
        let weak = Rc::downgrade(self);
        let messenger = tool.messenger;
        omui::background(
            move || tool.chats(),
            move |result| {
                let Some(ui) = weak.upgrade().filter(|ui| ui.is_open()) else {
                    return;
                };
                ui.listed.borrow_mut().insert(messenger, true);
                match tools::flat(result) {
                    Ok(chats) => {
                        ui.inbox.borrow_mut().set(messenger, chats);
                        // The chat on screen is read as it is shown, whatever the tool had written down.
                        if let Some(open) = ui.open.borrow().as_ref()
                            && ui
                                .inbox
                                .borrow()
                                .get(open)
                                .is_some_and(|chat| chat.screen == Screen::In)
                        {
                            ui.inbox.borrow_mut().set_unread(open, false);
                        }
                        let listing = |t: &Trouble| matches!(t, Trouble::List(_) | Trouble::Old);
                        if ui.troubles.borrow().get(&messenger).is_some_and(listing) {
                            ui.troubles.borrow_mut().remove(&messenger);
                        }
                    }
                    Err(tools::Error::Old(_)) => {
                        ui.troubles.borrow_mut().insert(messenger, Trouble::Old);
                    }
                    Err(e) => {
                        ui.troubles.borrow_mut().insert(messenger, Trouble::List(e.to_string()));
                    }
                }
                ui.show_trouble();
                ui.rebuild_rows();
                ui.reader.show_chat(&ui);
                let wanted = ui.wanted.borrow().clone().filter(|key| key.messenger == messenger);
                if let Some(key) = wanted {
                    ui.wanted.replace(None);
                    ui.show_chat(key);
                    // Still not listed: no such chat, and the window stays as it is.
                    ui.wanted.replace(None);
                }
            },
        );
    }

    /// Asks for the chats again shortly: several things that each call for it (a burst of messages, the bar's line
    /// rewritten) cost one listing.
    fn refresh_soon(self: &Rc<Self>) {
        if self.refresh_queued.replace(true) {
            return;
        }
        let weak = Rc::downgrade(self);
        glib::timeout_add_local_once(Duration::from_millis(1500), move || {
            if let Some(ui) = weak.upgrade().filter(|ui| ui.is_open()) {
                ui.refresh_queued.set(false);
                ui.refresh();
            }
        });
    }

    /// The syncs write a line for the bar whenever what is unread or who waits changes: reading a chat on the phone
    /// shows here through it.
    fn follow_bar(self: &Rc<Self>) {
        let Some(dir) = std::env::var_os("XDG_RUNTIME_DIR") else {
            return;
        };
        let folder = gio::File::for_path(std::path::Path::new(&dir).join("messages"));
        let Ok(monitor) = folder.monitor_directory(gio::FileMonitorFlags::NONE, gio::Cancellable::NONE) else {
            return;
        };
        let weak = Rc::downgrade(self);
        // The line is also written every half minute to say the sync is alive; only one that says something else
        // is worth a listing.
        let said: RefCell<HashMap<String, String>> = RefCell::default();
        monitor.connect_changed(move |_, file, _, event| {
            if !matches!(
                event,
                gio::FileMonitorEvent::ChangesDoneHint
                    | gio::FileMonitorEvent::Renamed
                    | gio::FileMonitorEvent::Created
            ) {
                return;
            }
            let (Some(ui), Some(path)) = (weak.upgrade(), file.path()) else {
                return;
            };
            let Ok(text) = std::fs::read_to_string(&path) else {
                return;
            };
            let Ok(mut line) = serde_json::from_str::<serde_json::Value>(&text) else {
                return;
            };
            if let Some(object) = line.as_object_mut() {
                object.remove("at");
            }
            let now = line.to_string();
            let name = path.to_string_lossy().to_string();
            if said.borrow().get(&name) != Some(&now) {
                said.borrow_mut().insert(name, now);
                ui.refresh_soon();
            }
        });
        self.monitor.replace(Some(monitor));
    }

    fn start_watch(self: &Rc<Self>, tool: &Tool) {
        let messenger = tool.messenger;
        let events = self.events.clone();
        let since = self.seen.borrow().get(&messenger).copied();
        // Dropping the last one first: the command it ran is gone before the next starts.
        self.watches.borrow_mut().remove(&messenger);
        match tool.watch(since, move |event| {
            let _ = events.send_blocking((messenger, event));
        }) {
            Ok(watch) => {
                self.watches.borrow_mut().insert(messenger, watch);
            }
            Err(e) => {
                self.troubles
                    .borrow_mut()
                    .insert(messenger, Trouble::List(e.to_string()));
                self.show_trouble();
            }
        }
    }

    fn watched(self: &Rc<Self>, messenger: Messenger, event: Watched) {
        if !self.is_open() {
            return;
        }
        match event {
            Watched::Message(message) => {
                if self.troubles.borrow().get(&messenger) == Some(&Trouble::NotSyncing) {
                    self.troubles.borrow_mut().remove(&messenger);
                    self.show_trouble();
                }
                let newest = self.seen.borrow().get(&messenger).copied().unwrap_or(0).max(message.at);
                self.seen.borrow_mut().insert(messenger, newest);
                let key = Key {
                    messenger,
                    account: message.account.clone(),
                    id: message.thread.clone(),
                };
                let is_open = self.open.borrow().as_ref() == Some(&key);
                let open = self.open.borrow().clone();
                let known = self.inbox.borrow_mut().saw(messenger, &message, open.as_ref());
                if !known {
                    self.refresh_soon(); // a chat that is new
                }
                if is_open {
                    self.conversation.borrow_mut().saw(&message);
                    self.render_conversation(true);
                    // Read as it arrives on screen, like any chat that is open in a messenger.
                    if !message.from_me && !matches!(message.kind.as_str(), "edit" | "delete") {
                        self.mark_read(&key);
                    }
                }
                self.rebuild_rows();
            }
            Watched::Ended(why) => {
                // The watch's own command is gone; its sync may be stopped, starting, or older than `watch`.
                self.watches.borrow_mut().remove(&messenger);
                if !matches!(self.troubles.borrow().get(&messenger), Some(Trouble::Old)) {
                    let trouble = if why.contains("older") {
                        Trouble::Old
                    } else {
                        Trouble::NotSyncing
                    };
                    self.troubles.borrow_mut().insert(messenger, trouble);
                    self.show_trouble();
                }
                let weak = Rc::downgrade(self);
                glib::timeout_add_local_once(WATCH_AGAIN, move || {
                    if let Some(ui) = weak.upgrade().filter(|ui| ui.is_open())
                        && let Some(tool) = ui.tool(messenger)
                    {
                        ui.start_watch(&tool);
                    }
                });
            }
        }
    }

    /// Says under the list's title what is wrong, a messenger a line.
    fn show_trouble(&self) {
        let lines: Vec<String> = self
            .troubles
            .borrow()
            .iter()
            .map(|(messenger, trouble)| match trouble {
                Trouble::Old => omui::tr!(
                    "{0}: {1} is older than Messages needs. Update it, then restart its sync.",
                    messenger.name(),
                    messenger.tool()
                ),
                Trouble::NotSyncing => omui::tr!(
                    "{}: no sync is running, so new messages don't arrive. Accounts turns it on.",
                    messenger.name()
                ),
                Trouble::List(error) => omui::tr!("{}: couldn't list the chats: {}", messenger.name(), error),
            })
            .collect();
        self.trouble.set_label(&lines.join("\n"));
        self.trouble.set_visible(!lines.is_empty());
    }

    // ---- the conversation ----

    /// Opens a chat: its newest messages, and where it was let in, the messenger is told it was read.
    pub fn open_chat(self: &Rc<Self>, key: &Key) {
        if self.open.borrow().as_ref() == Some(key) {
            return;
        }
        let Some(tool) = self.tool(key.messenger) else { return };
        // Whether it is unread is asked now: a listing that arrives while its messages load shows the chat on
        // screen as read, which must not be taken for the messenger having been told.
        let unread = self.inbox.borrow().get(key).is_some_and(|chat| chat.unread);
        self.open.replace(Some(key.clone()));
        self.conversation.replace(Conversation::default());
        let opened = self.opened.get() + 1;
        self.opened.set(opened);
        self.reader_stack.set_visible_child_name("chat");
        self.reader.show_chat(self);
        self.reader.show_loading();
        let weak = Rc::downgrade(self);
        let asked = key.clone();
        let key = key.clone();
        omui::background(
            move || tool.messages(&asked.account, &asked.id, None, PAGE),
            move |result| {
                let Some(ui) = weak.upgrade().filter(|ui| ui.opened.get() == opened) else {
                    return;
                };
                match tools::flat(result) {
                    Ok(page) => {
                        let mut conversation = ui.conversation.borrow_mut();
                        conversation.complete = page.len() < PAGE;
                        conversation.merge(page);
                    }
                    Err(e) => ui.shell.toast(&omui::tr!("Couldn't open the chat: {}", e)),
                }
                ui.render_conversation(true);
                // A chat that waits in the Screener is looked at without a word to its sender.
                let let_in = ui
                    .inbox
                    .borrow()
                    .get(&key)
                    .is_some_and(|chat| chat.screen == Screen::In);
                if let_in && unread {
                    ui.mark_read(&key);
                }
            },
        );
    }

    /// Tells the messenger the chat was read, and shows it read here at once.
    fn mark_read(self: &Rc<Self>, key: &Key) {
        let Some(tool) = self.tool(key.messenger) else { return };
        self.inbox.borrow_mut().set_unread(key, false);
        self.rebuild_rows();
        let weak = Rc::downgrade(self);
        let asked = key.clone();
        omui::background(
            move || tool.mark_read(&asked.account, &asked.id),
            move |result| {
                if let (Some(ui), Ok(Err(e))) = (weak.upgrade(), result)
                    && ui.is_open()
                {
                    ui.shell.toast(&omui::tr!("Couldn't mark the chat read: {}", e));
                }
            },
        );
    }

    /// Asks for the page before the oldest message on screen.
    fn load_earlier(self: &Rc<Self>) {
        let (Some(key), Some(before)) = (self.open.borrow().clone(), self.conversation.borrow().oldest()) else {
            return;
        };
        let Some(tool) = self.tool(key.messenger) else { return };
        let opened = self.opened.get();
        let weak = Rc::downgrade(self);
        self.reader.set_earlier_busy(true);
        omui::background(
            move || tool.messages(&key.account, &key.id, Some(before), PAGE),
            move |result| {
                let Some(ui) = weak.upgrade().filter(|ui| ui.opened.get() == opened) else {
                    return;
                };
                ui.reader.set_earlier_busy(false);
                match tools::flat(result) {
                    Ok(page) => {
                        // The page ends with the messages of the moment asked from, which are here already.
                        let added = ui.conversation.borrow_mut().merge(page);
                        if added == 0 {
                            ui.conversation.borrow_mut().complete = true;
                        }
                        ui.render_conversation(false);
                    }
                    Err(e) => ui.shell.toast(&omui::tr!("Couldn't load earlier messages: {}", e)),
                }
            },
        );
    }

    fn render_conversation(self: &Rc<Self>, to_end: bool) {
        let group = self
            .open
            .borrow()
            .as_ref()
            .and_then(|key| self.inbox.borrow().get(key).map(|c| c.group));
        self.reader
            .render(self, &self.conversation.borrow(), group.unwrap_or(false), to_end);
    }

    /// Sends what is in the composer to the open chat. The message shows when its tool's sync has saved it.
    fn send(self: &Rc<Self>) {
        let Some(key) = self.open.borrow().clone() else { return };
        let text = self.reader.composed();
        if text.trim().is_empty() {
            return;
        }
        let Some(tool) = self.tool(key.messenger) else { return };
        self.reader.set_composed("");
        self.reader.set_sending(true);
        let weak = Rc::downgrade(self);
        let sent = text.clone();
        let to = key.clone();
        omui::background(
            move || tool.send_text(&to.account, &to.id, &sent),
            move |result| {
                let Some(ui) = weak.upgrade() else { return };
                ui.reader.set_sending(false);
                match tools::flat(result) {
                    Ok(()) => ui.after_sending(&key),
                    Err(e) => {
                        // What was typed comes back, unless something else was typed meanwhile.
                        if ui.open.borrow().as_ref() == Some(&key) && ui.reader.composed().is_empty() {
                            ui.reader.set_composed(&text);
                        }
                        ui.shell.toast(&omui::tr!("Not sent: {}", e));
                    }
                }
            },
        );
    }

    /// Sends a file to the open chat, with what is in the composer as its caption.
    fn send_file(self: &Rc<Self>, file: std::path::PathBuf) {
        let Some(key) = self.open.borrow().clone() else { return };
        let Some(tool) = self.tool(key.messenger) else { return };
        let caption = self.reader.composed();
        self.reader.set_composed("");
        self.reader.set_sending(true);
        let name = file
            .file_name()
            .map(|n| n.to_string_lossy().to_string())
            .unwrap_or_default();
        self.shell.toast(&omui::tr!("Sending {}…", name));
        let weak = Rc::downgrade(self);
        let to = key.clone();
        omui::background(
            move || tool.send_file(&to.account, &to.id, &file, caption.trim()),
            move |result| {
                let Some(ui) = weak.upgrade() else { return };
                ui.reader.set_sending(false);
                match tools::flat(result) {
                    Ok(()) => ui.after_sending(&key),
                    Err(e) => ui.shell.toast(&omui::tr!("Not sent: {}", e)),
                }
            },
        );
    }

    /// A sent message comes back through the watch; where none runs, the chat is read again instead.
    fn after_sending(self: &Rc<Self>, key: &Key) {
        self.inbox.borrow_mut().set_screen(key, Screen::In);
        if self.watches.borrow().contains_key(&key.messenger) {
            return;
        }
        self.refresh_soon();
        if self.open.borrow().as_ref() == Some(key)
            && let Some(tool) = self.tool(key.messenger)
        {
            let opened = self.opened.get();
            let weak = Rc::downgrade(self);
            let key = key.clone();
            omui::background(
                move || tool.messages(&key.account, &key.id, None, PAGE),
                move |result| {
                    if let (Some(ui), Ok(Ok(page))) = (weak.upgrade(), result)
                        && ui.opened.get() == opened
                    {
                        ui.conversation.borrow_mut().merge(page);
                        ui.render_conversation(true);
                    }
                },
            );
        }
    }

    // ---- the Screener ----

    /// Decides the open chat, when it waits: `approve`, `refuse` or `block`.
    fn decide(self: &Rc<Self>, decision: &'static str) {
        let Some(key) = self.open.borrow().clone() else { return };
        let Some((name, screen)) = self
            .inbox
            .borrow()
            .get(&key)
            .map(|chat| (chat.name.clone(), chat.screen))
        else {
            return;
        };
        if screen != Screen::Waiting {
            return;
        }
        if decision == "block" {
            let weak = Rc::downgrade(self);
            let blocked = name.clone();
            omui::confirmf(
                &self.window,
                "Block {}?",
                "{} is blocked on the messenger itself, on your phone too, and the chat is hidden here. Unblocking is done on your phone.",
                "_Block",
                &[&name],
                omui::Appearance::Destructive,
                move || {
                    if let Some(ui) = weak.upgrade() {
                        ui.decided(&key, &blocked, "block");
                    }
                },
            );
            return;
        }
        self.decided(&key, &name, decision);
    }

    /// Lets a refused chat in after all, from the list of them.
    pub fn take_back(self: &Rc<Self>, key: &Key, name: &str) {
        self.decided(key, name, "approve");
    }

    fn decided(self: &Rc<Self>, key: &Key, name: &str, decision: &'static str) {
        let Some(tool) = self.tool(key.messenger) else { return };
        let now = if decision == "approve" { Screen::In } else { Screen::Out };
        self.inbox.borrow_mut().set_screen(key, now);
        if now == Screen::Out {
            self.close_chat();
        }
        self.rebuild_rows();
        self.reader.show_chat(self);
        let weak = Rc::downgrade(self);
        let (asked, name) = (key.clone(), name.to_string());
        let key = key.clone();
        omui::background(
            move || tool.screener(decision, &asked.account, &asked.id),
            move |result| {
                let Some(ui) = weak.upgrade().filter(|ui| ui.is_open()) else {
                    return;
                };
                match tools::flat(result) {
                    Ok(()) => match decision {
                        "approve" => {
                            ui.shell.toast(&omui::tr!("Let {} in", name));
                            // Now that it is a chat like any other, opening it is reading it.
                            if ui.open.borrow().as_ref() == Some(&key) {
                                ui.mark_read(&key);
                            }
                        }
                        "block" => ui.shell.toast(&omui::tr!("Blocked {}", name)),
                        _ => {
                            let weak = Rc::downgrade(&ui);
                            let key = key.clone();
                            let undone = name.clone();
                            ui.shell
                                .add_toast(omui::Toast::new(&omui::tr!("Refused {}", name)).seconds(10).action(
                                    &tr("Let in instead"),
                                    move || {
                                        if let Some(ui) = weak.upgrade() {
                                            ui.inbox.borrow_mut().set_screen(&key, Screen::Waiting);
                                            ui.decided(&key, &undone, "approve");
                                        }
                                    },
                                ));
                        }
                    },
                    Err(e) => {
                        ui.inbox.borrow_mut().set_screen(&key, Screen::Waiting);
                        ui.rebuild_rows();
                        ui.reader.show_chat(&ui);
                        ui.shell.toast(&omui::tr!("Couldn't decide {}: {}", name, e));
                    }
                }
            },
        );
    }

    fn close_chat(&self) {
        self.open.replace(None);
        self.conversation.replace(Conversation::default());
        self.opened.set(self.opened.get() + 1);
        self.reader_stack.set_visible_child_name("empty");
    }

    /// Opens the chat a new message was just sent to, once the tools list it.
    pub fn sent_to_new(self: &Rc<Self>) {
        self.set_view(View::Inbox);
        self.refresh_soon();
    }
}

fn view_title(view: View) -> String {
    match view {
        View::Screener => tr("Screener"),
        View::Unread => tr("Unread"),
        View::Inbox => tr("Inbox"),
        View::Only(messenger) => messenger.name().to_string(),
    }
}

fn view_icon(view: View) -> &'static str {
    match view {
        View::Screener => name::USERS,
        View::Unread => name::CIRCLE,
        View::Inbox => name::CHAT,
        View::Only(Messenger::WhatsApp) => name::PHONE,
        View::Only(Messenger::Telegram) => name::FORWARD,
        View::Only(Messenger::Signal) => name::LOCK,
    }
}

/// What the window shows in place of the chats when no tool is installed.
fn setup_page() -> gtk::Widget {
    let page = Rc::new(omui::EmptyState::new(Some(name::CHAT), "", None));
    let write = {
        let page = page.clone();
        move || {
            page.set_title(&tr("No messenger is set up"));
            page.set_description(&tr(
                "Messages shows what wacli (WhatsApp), tgcli (Telegram) and sigcli (Signal) save.\n\nInstall at least one of them, link your account from Accounts in the sidebar, then open Messages again.",
            ));
        }
    };
    write();
    omui::i18n::on_change(&page.widget, write);
    page.widget.set_hexpand(true);
    page.widget.clone().upcast()
}
