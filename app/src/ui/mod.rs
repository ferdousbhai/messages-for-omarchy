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
use std::collections::{BTreeMap, HashMap, HashSet};
use std::rc::{Rc, Weak};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use crate::model::{Conversation, ConversationCache, Inbox, Key, Seen, Told, View, can_react, can_reply};
use crate::tools::{self, Draft, Message, Messenger, Reported, Screen, Sent, Tool, Watch, Watched};

/// How many messages a conversation asks for at a time.
const PAGE: usize = 80;
/// How many pages further back a message the window was asked to show is looked for, after the newest.
const SEEK_PAGES: u32 = 12;
/// How long after a watch ended it is tried again: its sync may be starting.
const WATCH_AGAIN: Duration = Duration::from_secs(20);
/// How long a watch that started has to keep running to say its sync is: without one it ends at once.
const WATCH_ALIVE: Duration = Duration::from_secs(3);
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
    title_icon: gtk::Image,
    subtitle: gtk::Label,
    trouble: gtk::Label,
    /// The way back for a chat that was refused: only in the Screener, and only when there is one.
    refused: gtk::Button,
    /// The chats in the messengers' archives, which the Inbox and a messenger's list leave out.
    archived: gtk::Button,
    /// One-click jump bar to Drafts shown above other views whenever pending drafts exist.
    drafts_banner: gtk::Button,
    drafts_banner_label: gtk::Label,
    store: gio::ListStore,
    selection: gtk::SingleSelection,
    list: gtk::ListView,
    list_scroller: gtk::ScrolledWindow,
    focus_tracker: rows::FocusTracker,
    list_stack: gtk::Stack,
    empty: gtk::Label,
    /// The chats the list shows, row by row.
    shown: RefCell<Vec<Key>>,
    /// Bumped on language switches and periodic refreshes so visible rows reformat dates and translations.
    locale_rev: Cell<u64>,
    /// The last search query applied to the list, avoiding duplicate updates when clearing search programmatically.
    last_query: RefCell<String>,
    /// Set while the list selection is synced programmatically, so restoring it opens nothing.
    building: Cell<bool>,
    /// The messengers whose chats have been listed at least once.
    listed: RefCell<HashSet<Messenger>>,
    /// Counts the listings asked for, so that one asked for after something happened can be told apart.
    listings: Cell<u64>,
    /// The newest listing applied for each messenger, so an older slow listing never overwrites a newer one.
    applied_listing: RefCell<HashMap<Messenger, u64>>,
    /// The newest draft listing applied for each messenger, so an older slow listing never overwrites a newer one.
    applied_draft_listing: RefCell<HashMap<Messenger, u64>>,

    reader: reader::Reader,
    reader_stack: gtk::Stack,
    open: RefCell<Option<Key>>,
    conversation: RefCell<Conversation>,
    /// Whether the currently open chat has loaded at least one page, so switching away can cache it.
    loaded_open: Cell<bool>,
    /// Bounded LRU cache of recently opened chats' newest page.
    cache: RefCell<ConversationCache>,
    /// A chat the window was asked to show (a click in the bar's card, a new message just sent) that is not listed
    /// yet, and the first listing that settles it: there or not, it is shown or forgotten then. Its account is empty
    /// where any of its messenger's is meant, and its ID may be the chat's name (sigcli's `send` answers that).
    wanted: RefCell<Option<(Key, u64)>>,
    /// A message the window was asked to show in its chat (a search hit, from a tool's `open`), by its ID, and how
    /// many more pages back it is looked for: found, the view goes to it; not found, the chat stays at its end.
    seek: RefCell<Option<(Key, String, u32)>>,
    /// A page of earlier messages is on its way.
    paging: Cell<bool>,
    /// How far the chat on screen was read here (its `last`, unix seconds): a listing that says it is unread but
    /// knows of nothing newer is only behind.
    open_read: Cell<i64>,
    /// Counts the conversations opened, so that an answer for one that is no longer open is dropped.
    opened: Cell<u64>,
    /// The draft the message box holds: the open chat's, as it was last listed.
    drafting: RefCell<Option<Draft>>,
    /// The sent message currently being edited in the composer, if any.
    editing: RefCell<Option<Editing>>,
    /// The message currently being quoted in a reply from the composer, if any.
    replying: RefCell<Option<Replying>>,
    /// The last listing asked for before a draft of each messenger was sent or deleted here: what it and those before
    /// it say of that messenger's drafts is older than that.
    drafts_stale: RefCell<HashMap<Messenger, u64>>,

    /// What is wrong with each messenger, in the tool's words or ours.
    troubles: RefCell<BTreeMap<Messenger, Trouble>>,
    /// The watch running for each messenger, by the number of its run.
    watches: RefCell<HashMap<Messenger, (u64, Watch)>>,
    /// Counts the watches started: what one that ended tells of is its own run's.
    watch_runs: Cell<u64>,
    /// The messengers a watch was started for before.
    watched_before: RefCell<HashSet<Messenger>>,
    /// The newest message each watch told of (unix ms): where the next one catches up from.
    seen: RefCell<HashMap<Messenger, i64>>,
    /// The messages taken already, so that a catch-up's repeats are not.
    told: RefCell<Told>,
    events: EventQueue,
    /// The messengers whose chats are asked for again shortly.
    refresh_queued: RefCell<HashSet<Messenger>>,
    /// The messengers whose drafts are asked for again shortly.
    draft_refresh_queued: RefCell<HashSet<Messenger>>,
    monitor: RefCell<Option<gio::FileMonitor>>,
    /// File monitors on each account's `.<tool>` folder to pick up external `drafts.json` writes live.
    draft_monitors: RefCell<HashMap<(Messenger, String), gio::FileMonitor>>,
}

/// A sent message open in the composer for editing.
#[derive(Clone)]
struct Editing {
    key: Key,
    id: String,
    original: String,
    saved_input: String,
}

/// A message being quoted in a reply from the composer.
#[derive(Clone)]
struct Replying {
    key: Key,
    id: String,
    label: String,
}

/// A watch's run, and what it told of.
type Event = (Messenger, u64, Watched);

static NEXT_UI_ID: AtomicU64 = AtomicU64::new(1);

thread_local! {
    static EVENT_UIS: RefCell<HashMap<u64, Weak<Ui>>> = RefCell::default();
}

/// Batches watch events from background threads onto the GTK main loop without
/// waking it once per message during a burst.
#[derive(Clone)]
struct EventQueue {
    id: u64,
    inner: Arc<Mutex<(Vec<Event>, bool)>>,
}

impl EventQueue {
    fn new() -> Self {
        Self {
            id: NEXT_UI_ID.fetch_add(1, Ordering::Relaxed),
            inner: Arc::new(Mutex::new((Vec::new(), false))),
        }
    }

    fn push(&self, event: Event) {
        let schedule = {
            let mut state = self.inner.lock().unwrap_or_else(|e| e.into_inner());
            state.0.push(event);
            !std::mem::replace(&mut state.1, true)
        };
        if schedule {
            let id = self.id;
            glib::idle_add_once(move || drain_events(id));
        }
    }

    fn take(&self) -> Vec<Event> {
        let mut state = self.inner.lock().unwrap_or_else(|e| e.into_inner());
        state.1 = false;
        std::mem::take(&mut state.0)
    }
}

fn drain_events(id: u64) {
    let ui = EVENT_UIS.with(|uis| uis.borrow().get(&id).and_then(Weak::upgrade));
    let Some(ui) = ui else {
        EVENT_UIS.with(|uis| {
            uis.borrow_mut().remove(&id);
        });
        return;
    };
    let batch = ui.events.take();
    if !batch.is_empty() {
        ui.watched(batch);
    }
}

/// Why a messenger's chats may be out of date.
#[derive(Clone, Debug, PartialEq, Eq)]
enum Trouble {
    /// Its tool is older than the window needs: a listing said so, and the next one that works clears it.
    Old,
    /// Its running sync, or its tool, has no `watch`: said by the watch, and cleared by one that runs.
    WatchOld,
    /// No sync is running to tell of new messages.
    NotSyncing,
    /// Its chats could not be listed.
    List(String),
    /// Its drafts could not be listed: the ones known stay.
    Drafts(String),
    /// Its watch gave a line that could not be read.
    Watch(String),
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

        let mut views = vec![View::Screener, View::Unread, View::Inbox, View::Drafts];
        views.extend(tools.iter().map(|tool| View::Only(tool.messenger)));
        let nav = gtk::ListBox::new();
        nav.set_selection_mode(gtk::SelectionMode::Single);
        nav.set_header_func(|row, _| {
            if row.index() == 4 {
                if row.header().is_none() {
                    let heading = gtk::Label::builder().xalign(0.0).build();
                    omui::i18n::bind_label(&heading, "Messengers");
                    heading.add_css_class("nav-heading");
                    row.set_header(Some(&heading));
                }
            } else if row.header().is_some() {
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
            // The Screener and Drafts counts both ask for a decision; the others say how much is unread.
            let badge = if matches!(view, View::Screener | View::Drafts) {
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
        omui::i18n::bind_tooltip(&accounts_btn, "Accounts");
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
        // Virtualized filtering takes <1 ms, so cut GTK's sluggish 150 ms default search delay.
        search.set_search_delay(40);
        omui::i18n::bind(&search, |search| search.set_placeholder_text(Some(&tr("Search chats"))));
        search.add_css_class("chat-search");
        middle.append(&search);
        let title_row = gtk::Box::new(gtk::Orientation::Horizontal, 8);
        title_row.add_css_class("column-title");
        let title_icon = omui::icon(view_icon(View::Inbox));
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
        let trouble = gtk::Label::builder()
            .xalign(0.0)
            .wrap(true)
            .use_markup(false)
            .visible(false)
            .build();
        trouble.add_css_class("trouble");
        middle.append(&trouble);
        let refused = gtk::Button::builder()
            .halign(gtk::Align::Start)
            .css_classes(["flat", "refused"])
            .visible(false)
            .build();
        middle.append(&refused);
        let archived = gtk::Button::builder()
            .halign(gtk::Align::Start)
            .css_classes(["flat", "refused"])
            .visible(false)
            .build();
        middle.append(&archived);
        let drafts_banner_box = gtk::Box::new(gtk::Orientation::Horizontal, 6);
        let drafts_banner_icon = omui::icon(name::EDIT);
        drafts_banner_icon.set_pixel_size(14);
        drafts_banner_box.append(&drafts_banner_icon);
        let drafts_banner_label = gtk::Label::builder().xalign(0.0).hexpand(true).build();
        drafts_banner_box.append(&drafts_banner_label);
        let drafts_banner_arrow = omui::icon(name::FORWARD);
        drafts_banner_arrow.set_pixel_size(14);
        drafts_banner_box.append(&drafts_banner_arrow);
        let drafts_banner = gtk::Button::builder()
            .child(&drafts_banner_box)
            .css_classes(["flat", "drafts-bar"])
            .visible(false)
            .build();
        middle.append(&drafts_banner);
        let store = gio::ListStore::new::<rows::ChatItem>();
        let selection = gtk::SingleSelection::builder()
            .model(&store)
            .autoselect(false)
            .can_unselect(true)
            .build();
        let (factory, focus_tracker) = rows::factory();
        let list = gtk::ListView::builder()
            .model(&selection)
            .factory(&factory)
            .tab_behavior(gtk::ListTabBehavior::Item)
            .build();
        list.add_css_class("chatlist");
        let empty = gtk::Label::builder()
            .wrap(true)
            .justify(gtk::Justification::Center)
            .build();
        empty.add_css_class("status-line");
        empty.add_css_class("empty");
        empty.set_valign(gtk::Align::Start);
        let list_scroller = gtk::ScrolledWindow::builder()
            .child(&list)
            .vexpand(true)
            .hscrollbar_policy(gtk::PolicyType::Never)
            .build();
        let list_stack = gtk::Stack::new();
        list_stack.set_vexpand(true);
        list_stack.add_named(&list_scroller, Some("list"));
        list_stack.add_named(&empty, Some("empty"));
        middle.append(&list_stack);

        // The conversation
        let reader = reader::Reader::new();
        let placeholder = empty_state(
            "No chat is open",
            "j / k to move · 1–4 for Screener, Unread, Inbox and Drafts\n? for all keys",
            &window,
        );
        let reader_stack = gtk::Stack::new();
        reader_stack.add_named(&placeholder, Some("empty"));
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
            root.append(&setup_page(&window));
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
        let events = EventQueue::new();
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
            archived,
            drafts_banner,
            drafts_banner_label,
            store,
            selection,
            list,
            list_scroller,
            focus_tracker,
            list_stack,
            empty,
            shown: RefCell::default(),
            locale_rev: Cell::new(0),
            last_query: RefCell::default(),
            building: Cell::new(false),
            listed: RefCell::default(),
            listings: Cell::new(0),
            applied_listing: RefCell::default(),
            applied_draft_listing: RefCell::default(),
            reader,
            reader_stack,
            open: RefCell::default(),
            conversation: RefCell::default(),
            loaded_open: Cell::new(false),
            cache: RefCell::default(),
            wanted: RefCell::default(),
            seek: RefCell::default(),
            paging: Cell::new(false),
            open_read: Cell::new(0),
            opened: Cell::new(0),
            drafting: RefCell::default(),
            editing: RefCell::default(),
            replying: RefCell::default(),
            drafts_stale: RefCell::default(),
            troubles: RefCell::default(),
            watches: RefCell::default(),
            watch_runs: Cell::new(0),
            watched_before: RefCell::default(),
            seen: RefCell::default(),
            told: RefCell::default(),
            events,
            refresh_queued: RefCell::default(),
            draft_refresh_queued: RefCell::default(),
            monitor: RefCell::default(),
            draft_monitors: RefCell::default(),
        });

        let weak = Rc::downgrade(&ui);
        on_click(&ui, &compose_btn, dialogs::new_message);
        on_click(&ui, &accounts_btn, dialogs::accounts);
        on_click(&ui, &ui.refused, dialogs::refused);
        on_click(&ui, &ui.archived, dialogs::archived);
        on_click(&ui, &ui.drafts_banner, |ui| ui.show_drafts());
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
        ui.selection.connect_selected_notify({
            let weak = weak.clone();
            move |selection| {
                if let Some(ui) = weak.upgrade()
                    && !ui.building.get()
                {
                    let pos = selection.selected();
                    if pos != gtk::INVALID_LIST_POSITION
                        && let Some(key) = ui.shown.borrow().get(pos as usize).cloned()
                    {
                        ui.open_chat(&key);
                    }
                }
            }
        });
        ui.list.connect_activate({
            let weak = weak.clone();
            move |_, pos| {
                if let Some(ui) = weak.upgrade()
                    && !ui.building.get()
                {
                    if ui.selection.selected() != pos {
                        ui.selection.set_selected(pos);
                    }
                    if let Some(key) = ui.shown.borrow().get(pos as usize).cloned() {
                        let already_open = ui.open.borrow().as_ref() == Some(&key);
                        ui.open_chat(&key);
                        if already_open && ui.drafting.borrow().is_some() {
                            ui.reader.focus_composer();
                        }
                    }
                }
            }
        });
        ui.search.connect_search_changed({
            let weak = weak.clone();
            move |_| {
                if let Some(ui) = weak.upgrade() {
                    let query = ui.search.text().to_string();
                    if *ui.last_query.borrow() != query {
                        ui.rebuild_rows();
                    }
                }
            }
        });
        ui.search.connect_stop_search({
            let weak = weak.clone();
            move |search| {
                search.set_text("");
                if let Some(ui) = weak.upgrade() {
                    if !ui.last_query.borrow().is_empty() {
                        ui.rebuild_rows();
                    }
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
                    ui.locale_rev.set(ui.locale_rev.get().wrapping_add(1));
                    ui.show_view();
                    ui.show_trouble();
                    ui.reader.show_chat(&ui);
                    ui.reader.set_draft(ui.drafting.borrow().as_ref());
                    ui.reader.set_editing(ui.editing_id().as_deref());
                    ui.refresh_reply_label();
                    ui.reader.forget();
                    ui.render_conversation(false);
                }
            }
        });

        // What the watches tell of, on the main loop: all that is waiting at once, so that a burst of messages costs
        // one drawing of the list and of the conversation, not one each.
        EVENT_UIS.with(|uis| {
            uis.borrow_mut().insert(ui.events.id, weak.clone());
        });
        // A message that arrived while the window was behind others is read once it is in front,
        // and external drafts are rechecked.
        ui.window.connect_is_active_notify({
            let weak = weak.clone();
            move |window| {
                if let Some(ui) = weak.upgrade()
                    && window.is_active()
                {
                    if let Some(open) = ui.open.borrow().clone() {
                        let unread = ui.inbox.borrow().get(&open).is_some_and(|chat| chat.unread);
                        if unread && ui.inbox.borrow().read_on_sight(&open) {
                            ui.mark_read(&open);
                        }
                    }
                    ui.sync_draft_monitors();
                    for tool in ui.tools.clone() {
                        ui.refresh_drafts_soon(tool.messenger);
                    }
                }
            }
        });
        // The watches are commands of their own: they end with the window, not some time after it.
        ui.window.connect_close_request({
            let weak = weak.clone();
            move |_| {
                if let Some(ui) = weak.upgrade() {
                    EVENT_UIS.with(|uis| {
                        uis.borrow_mut().remove(&ui.events.id);
                    });
                    ui.watches.borrow_mut().clear();
                    ui.monitor.replace(None);
                    ui.draft_monitors.borrow_mut().clear();
                    ui.reader.shutdown();
                }
                glib::Propagation::Proceed
            }
        });

        ui.select_nav(View::Inbox);
        ui.show_view();
        ui.refresh();
        for tool in &ui.tools {
            ui.start_watch(tool.messenger);
        }
        ui.follow_bar();
        ui.sync_draft_monitors();
        glib::timeout_add_local(REFRESH, {
            let weak = weak.clone();
            move || match weak.upgrade() {
                Some(ui) if ui.is_open() => {
                    ui.locale_rev.set(ui.locale_rev.get().wrapping_add(1));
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

    /// Shows the Drafts queue, opening the first pending draft immediately: for `messages messages:drafts` and the
    /// Drafts jump bar.
    pub fn show_drafts(self: &Rc<Self>) {
        self.set_view(View::Drafts);
        self.open_first_draft_if_needed();
    }

    /// In the Drafts view, automatically selects and opens the first pending draft when nothing drafted is open.
    fn open_first_draft_if_needed(self: &Rc<Self>) {
        if self.view.get() != View::Drafts {
            return;
        }
        let shown = self.shown.borrow();
        let Some(first) = shown.first().cloned() else {
            return;
        };
        let open_in_list = self.open.borrow().as_ref().is_some_and(|key| shown.contains(key));
        drop(shown);
        if !open_in_list {
            self.selection.set_selected(0);
            self.open_chat(&first);
        }
    }

    /// Shows one chat, as choosing it in its list does: for a click on it in the bar's card
    /// (`messages messages:chat/…`). One that is not listed yet is shown once its messenger's chats are, which are
    /// asked for at once; one that was refused (without a draft), or that no tool knows, is not shown at all.
    pub fn show_chat(self: &Rc<Self>, key: Key) {
        let messenger = key.messenger;
        if self.reveal(&key) {
            self.wanted.replace(None);
            // Always recheck drafts on warm deep-links (e.g. an agent ran `draft create` then `open`).
            self.refresh_drafts(messenger);
            return;
        }
        self.want(key);
    }

    /// Shows one chat at one of its messages, a search hit: for `messages messages:chat/…/<message>`, which a tool's
    /// `open` hands the app. The chat is shown as [`show_chat`](Self::show_chat) shows it, and the view goes to the
    /// message once it is among those loaded, earlier pages asked for until it is ([`SEEK_PAGES`] at most). A message
    /// further back than that, or that is not in the chat, leaves the chat at its newest.
    pub fn show_message(self: &Rc<Self>, key: Key, message: String) {
        self.seek.replace(Some((key.clone(), message, SEEK_PAGES)));
        self.show_chat(key);
        // The chat was open already: its messages are here, or on their way.
        self.seek_message();
    }

    /// Goes on looking for the message the window was asked to show, with what is loaded of its chat now.
    fn seek_message(self: &Rc<Self>) {
        let Some((key, message, pages)) = self.seek.borrow().clone() else {
            return;
        };
        if self.open.borrow().as_ref() != Some(&key) || self.paging.get() {
            return;
        }
        let (found, loaded, complete) = {
            let conversation = self.conversation.borrow();
            (
                conversation.hit(&message).cloned(),
                !conversation.messages().is_empty(),
                conversation.complete,
            )
        };
        if let Some(found) = found {
            self.seek.replace(None);
            self.reader.scroll_to(&found);
        } else if complete || (loaded && pages == 0) {
            self.seek.replace(None);
        } else if loaded {
            self.seek.replace(Some((key, message, pages - 1)));
            self.load_earlier();
        }
    }

    /// Waits for a chat to be listed: the listing asked for now settles it, or where its messenger's chats were not
    /// listed yet, the first.
    fn want(self: &Rc<Self>, key: Key) {
        let messenger = key.messenger;
        let listed = self.listed.borrow().contains(&messenger);
        self.wanted
            .replace(Some((key, if listed { self.listings.get() + 1 } else { 0 })));
        if listed && let Some(tool) = self.tool(messenger) {
            self.refresh_one(tool);
        }
    }

    /// Chooses a chat that is listed, which opens it: false for one that is not, or has nothing in it yet and no
    /// draft (no list shows it). A refused one without a draft is not shown, and is done with; an archived one without
    /// a draft, which the Inbox leaves out, is opened without a row.
    fn reveal(self: &Rc<Self>, key: &Key) -> bool {
        let Some((screen, last, archived, has_draft)) = ({
            let inbox = self.inbox.borrow();
            inbox
                .get(key)
                .map(|chat| (chat.screen, chat.last, chat.archived, inbox.draft(key).is_some()))
        }) else {
            return false;
        };
        if screen == Screen::Out && !has_draft {
            self.seek.replace(None);
            return true;
        }
        if last == 0 && !has_draft {
            return false;
        }
        let search_cleared = !self.search.text().is_empty();
        if search_cleared {
            self.last_query.replace(String::new());
            self.search.set_text("");
        }
        let target_view = if screen == Screen::Out || (has_draft && (archived || self.view.get() == View::Drafts)) {
            View::Drafts
        } else if screen == Screen::Waiting {
            View::Screener
        } else {
            View::Inbox
        };
        if self.view.get() != target_view {
            self.set_view(target_view);
        } else if search_cleared {
            self.rebuild_rows();
        }
        let row = self.shown.borrow().iter().position(|shown| shown == key);
        match row {
            Some(index) => {
                let pos = index as u32;
                if self.selection.selected() == pos {
                    self.open_chat(key);
                } else {
                    self.selection.set_selected(pos);
                }
                self.focus_row(pos);
            }
            // An archived chat has no row in the Inbox, and is opened all the same.
            None => self.open_chat(key),
        }
        true
    }

    /// Runs `job` on a worker thread, and `done` with its answer on the main loop, while the window is open.
    fn work<T: Send + 'static>(
        self: &Rc<Self>,
        job: impl FnOnce() -> Result<T, tools::Error> + Send + 'static,
        done: impl FnOnce(&Rc<Ui>, Result<T, tools::Error>) + 'static,
    ) {
        let weak = Rc::downgrade(self);
        omui::background(job, move |answer| {
            if let Some(ui) = weak.upgrade().filter(|ui| ui.is_open()) {
                done(&ui, tools::flat(answer));
            }
        });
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
        on("e", |ui| ui.archive_open());
        on("+", |ui| ui.react_last());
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
        if self.view.get() != view {
            self.view.set(view);
            self.select_nav(view);
            self.show_view();
        }
        self.list_focus();
    }

    /// Writes the view's title and builds its rows.
    fn show_view(self: &Rc<Self>) {
        let view = self.view.get();
        self.title_icon.set_icon_name(Some(view_icon(view)));
        self.title.set_label(&view_title(view));
        self.rebuild_rows();
        self.open_first_draft_if_needed();
    }

    fn focus_row(&self, pos: u32) {
        if pos >= self.store.n_items() {
            return;
        }
        // Grab focus synchronously when the row is already materialized so keyboard shortcuts leave the composer or
        // search box right away, then let `scroll_to` bring off-screen rows into view and move GTK's focus cursor.
        if !self.focus_tracker.focus_position(pos) {
            self.list.grab_focus();
        }
        self.list.scroll_to(pos, gtk::ListScrollFlags::FOCUS, None);
    }

    fn list_focus(&self) {
        let sel = self.selection.selected();
        if sel != gtk::INVALID_LIST_POSITION && sel < self.store.n_items() {
            self.focus_row(sel);
        } else if self.store.n_items() > 0 {
            self.focus_row(0);
        } else {
            self.list.grab_focus();
        }
    }

    /// Reconciles the virtualized chat list with the current view and search query, patching only changed rows in
    /// place so refreshes and incoming messages keep the scroll position, selection and keyboard focus steady.
    fn rebuild_rows(self: &Rc<Self>) {
        let view = self.view.get();
        let query = self.search.text().to_string();
        self.last_query.replace(query.clone());
        let open = self.open.borrow().clone();
        let had_focus = GtkWindowExt::focus(&self.window)
            .is_some_and(|focus| focus == *self.list.upcast_ref::<gtk::Widget>() || focus.is_ancestor(&self.list));
        let focused_at = had_focus
            .then(|| self.focus_tracker.focused_position(&self.window))
            .flatten();
        let at_top = self.list_scroller.vadjustment().value() <= 1.0;
        let locale_rev = self.locale_rev.get();
        self.building.set(true);
        let (changed, refused, archived, counts) = {
            let inbox = self.inbox.borrow();
            let chats = inbox.list(view, &query);
            // An account is only named where a messenger has more than one.
            let several = inbox.several_accounts();
            let own_view = matches!(view, View::Only(_));
            let mut shown = self.shown.borrow_mut();
            let changed = rows::sync_store(&self.store, &mut shown, &chats, &inbox, own_view, &several, locale_rev);
            (
                changed,
                inbox.refused_count(),
                inbox.archived_count(view),
                inbox.counts(),
            )
        };
        let count = self.shown.borrow().len() as u32;
        let none = count == 0;
        let want_sel = open
            .as_ref()
            .and_then(|key| self.shown.borrow().iter().position(|shown| shown == key))
            .map_or(gtk::INVALID_LIST_POSITION, |i| i as u32);
        if self.selection.selected() != want_sel {
            self.selection.set_selected(want_sel);
        }
        self.building.set(false);

        let refused_label = omui::trn!("{n} refused chats…", refused as i64);
        if self.refused.label().as_deref() != Some(refused_label.as_str()) {
            self.refused.set_label(&refused_label);
        }
        let show_refused = view == View::Screener && refused > 0;
        if self.refused.is_visible() != show_refused {
            self.refused.set_visible(show_refused);
        }
        let archived_label = omui::trn!("{n} archived chats…", archived as i64);
        if self.archived.label().as_deref() != Some(archived_label.as_str()) {
            self.archived.set_label(&archived_label);
        }
        let show_archived = archived > 0 && query.is_empty();
        if self.archived.is_visible() != show_archived {
            self.archived.set_visible(show_archived);
        }
        let draft_count = counts.of(View::Drafts);
        let drafts_label = omui::trn!("{n} drafts", draft_count as i64);
        if self.drafts_banner_label.label().as_str() != drafts_label {
            self.drafts_banner_label.set_label(&drafts_label);
        }
        let show_drafts_banner = view != View::Drafts && draft_count > 0 && query.is_empty();
        if self.drafts_banner.is_visible() != show_drafts_banner {
            self.drafts_banner.set_visible(show_drafts_banner);
        }

        for (view, badge) in self.views.iter().zip(&self.badges) {
            let count = counts.of(*view);
            let show = count > 0;
            if show {
                let text = omui::i18n::format_int(count as i64);
                if badge.label().as_str() != text {
                    badge.set_label(&text);
                }
            }
            if badge.is_visible() != show {
                badge.set_visible(show);
            }
        }
        let all_listed = {
            let listed = self.listed.borrow();
            self.tools.iter().all(|tool| listed.contains(&tool.messenger))
        };
        let subtitle = match view {
            View::Screener => omui::trn!("{n} chats waiting", counts.of(view) as i64),
            View::Drafts => omui::trn!("{n} drafts", counts.of(view) as i64),
            // Every chat is in the Inbox: what it says is how many are unread.
            View::Inbox => omui::trn!("{n} unread chats", counts.of(View::Unread) as i64),
            _ => omui::trn!("{n} unread chats", counts.of(view) as i64),
        };
        if self.subtitle.label().as_str() != subtitle {
            self.subtitle.set_label(&subtitle);
        }
        if none {
            let empty_text = if !all_listed {
                tr("Loading…")
            } else if !query.trim().is_empty() {
                tr("No chat matches.")
            } else if view == View::Screener {
                tr("Nobody is waiting.\n\nA chat that someone you don't know begins waits here for your yes or no.")
            } else if view == View::Unread {
                tr("Nothing unread.")
            } else if view == View::Drafts {
                tr("No drafts.")
            } else {
                tr("No chats yet.")
            };
            if self.empty.label().as_str() != empty_text {
                self.empty.set_label(&empty_text);
            }
        }
        let page = if none { "empty" } else { "list" };
        if self.list_stack.visible_child_name().as_deref() != Some(page) {
            self.list_stack.set_visible_child_name(page);
        }
        if changed {
            if had_focus {
                if count == 0 {
                    self.list.grab_focus();
                } else {
                    let target = if want_sel != gtk::INVALID_LIST_POSITION {
                        want_sel
                    } else if let Some(at) = focused_at {
                        at.min(count - 1)
                    } else {
                        0
                    };
                    if self.focus_tracker.focused_position(&self.window) != Some(target) {
                        self.focus_row(target);
                    }
                }
            } else if at_top && count > 0 {
                // Keep the newest row pinned at the top when chats load or new messages arrive above row 0.
                self.list.scroll_to(0, gtk::ListScrollFlags::NONE, None);
                self.list_scroller.vadjustment().set_value(0.0);
            }
        }
    }

    fn move_selection(self: &Rc<Self>, delta: i32) {
        let count = self.shown.borrow().len() as i32;
        if count == 0 {
            return;
        }
        let selected = self.selection.selected();
        let next = if selected != gtk::INVALID_LIST_POSITION {
            (selected as i32 + delta).clamp(0, count - 1) as u32
        } else if delta > 0 {
            0
        } else {
            (count - 1) as u32
        };
        self.selection.set_selected(next);
        self.focus_row(next);
    }

    // ---- what the tools say ----

    /// Asks every tool for its chats again.
    pub fn refresh(self: &Rc<Self>) {
        for tool in self.tools.clone() {
            self.refresh_one(tool);
        }
    }

    fn refresh_one(self: &Rc<Self>, tool: Tool) {
        let messenger = tool.messenger;
        let listing = self.listings.get() + 1;
        self.listings.set(listing);
        self.work(
            // The chats do not wait on the drafts: where those cannot be listed, the ones known stay.
            move || Ok((tool.chats()?, tool.drafts())),
            move |ui, answer| {
                ui.listed.borrow_mut().insert(messenger);
                if listing < ui.applied_listing.borrow().get(&messenger).copied().unwrap_or(0) {
                    return;
                }
                ui.applied_listing.borrow_mut().insert(messenger, listing);
                let mut trouble_changed = false;
                match answer {
                    Ok((chats, drafts)) => {
                        ui.inbox.borrow_mut().set(messenger, chats);
                        // A listing asked for before a draft was sent or deleted here still has it.
                        let stale = ui.drafts_stale.borrow().get(&messenger).copied().unwrap_or(0);
                        let applied_draft = ui.applied_draft_listing.borrow().get(&messenger).copied().unwrap_or(0);
                        let mut drafts_trouble = None;
                        match drafts {
                            Ok(drafts) if listing > stale && listing >= applied_draft => {
                                ui.applied_draft_listing.borrow_mut().insert(messenger, listing);
                                ui.inbox.borrow_mut().set_drafts(messenger, drafts);
                                ui.sync_open_after_drafts(messenger);
                            }
                            Ok(_) => {}
                            Err(e) => drafts_trouble = Some(Trouble::Drafts(said(&e))),
                        }
                        ui.listed_open(messenger);
                        ui.sync_draft_monitors();
                        let listing_trouble =
                            |t: &Trouble| matches!(t, Trouble::List(_) | Trouble::Drafts(_) | Trouble::Old);
                        if let Some(next) = drafts_trouble {
                            trouble_changed =
                                ui.troubles.borrow_mut().insert(messenger, next.clone()).as_ref() != Some(&next);
                        } else if ui.troubles.borrow().get(&messenger).is_some_and(listing_trouble) {
                            ui.troubles.borrow_mut().remove(&messenger);
                            trouble_changed = true;
                        }
                    }
                    Err(tools::Error::Old(_)) => {
                        trouble_changed =
                            ui.troubles.borrow_mut().insert(messenger, Trouble::Old) != Some(Trouble::Old);
                    }
                    Err(e) => {
                        let next = Trouble::List(said(&e));
                        trouble_changed =
                            ui.troubles.borrow_mut().insert(messenger, next.clone()).as_ref() != Some(&next);
                    }
                }
                if trouble_changed {
                    ui.show_trouble();
                }
                ui.rebuild_rows();
                ui.open_first_draft_if_needed();
                if ui.open.borrow().as_ref().is_some_and(|k| k.messenger == messenger) {
                    ui.reader.show_chat(ui);
                }
                let wanted = ui.wanted.borrow().clone().filter(|(key, _)| key.messenger == messenger);
                if let Some((want, settles)) = wanted {
                    let found = ui.inbox.borrow().find(messenger, &want.account, &want.id);
                    match found {
                        Some(key) => {
                            ui.wanted.replace(None);
                            ui.reveal(&key);
                        }
                        // Still not listed: no such chat, and the window stays as it is.
                        None if listing >= settles => {
                            ui.wanted.replace(None);
                            ui.seek.replace(None);
                        }
                        None => {}
                    }
                }
            },
        );
    }

    /// What a listing says of the chat on screen. Unread there, but with nothing newer than it was read up to here,
    /// the tool has not yet written down that it was read; with something newer, it is read now if the window is in
    /// front, and once it is otherwise.
    fn listed_open(self: &Rc<Self>, messenger: Messenger) {
        let Some(open) = self.open.borrow().clone().filter(|key| key.messenger == messenger) else {
            return;
        };
        let Some((unread, last)) = self.inbox.borrow().get(&open).map(|chat| (chat.unread, chat.last)) else {
            return;
        };
        if !unread || !self.inbox.borrow().read_on_sight(&open) {
            return;
        }
        if last <= self.open_read.get() {
            self.inbox.borrow_mut().set_unread(&open, false);
        } else if self.window.is_active() {
            self.mark_read(&open);
        }
    }

    /// Re-fetches only `messenger`'s drafts (fast local RPC / CLI call) and updates the list and open composer.
    fn refresh_drafts(self: &Rc<Self>, messenger: Messenger) {
        let Some(tool) = self.tool(messenger) else { return };
        let listing = self.listings.get() + 1;
        self.listings.set(listing);
        self.work(
            move || tool.drafts(),
            move |ui, answer| {
                let drafts = match answer {
                    Ok(drafts) => drafts,
                    Err(e) => {
                        ui.troubles.borrow_mut().insert(messenger, Trouble::Drafts(said(&e)));
                        ui.show_trouble();
                        return;
                    }
                };
                if matches!(ui.troubles.borrow().get(&messenger), Some(Trouble::Drafts(_))) {
                    ui.troubles.borrow_mut().remove(&messenger);
                    ui.show_trouble();
                }
                let stale = ui.drafts_stale.borrow().get(&messenger).copied().unwrap_or(0);
                let applied = ui.applied_draft_listing.borrow().get(&messenger).copied().unwrap_or(0);
                if listing <= stale || listing < applied {
                    return;
                }
                ui.applied_draft_listing.borrow_mut().insert(messenger, listing);
                let notify = ui.listed.borrow().contains(&messenger);
                let before = notify.then(|| ui.inbox.borrow().draft_keys(messenger));
                ui.inbox.borrow_mut().set_drafts(messenger, drafts);
                ui.sync_open_after_drafts(messenger);
                ui.rebuild_rows();
                ui.open_first_draft_if_needed();
                if let Some(before) = before {
                    ui.notify_new_drafts(messenger, &before);
                }
                let wanted = ui.wanted.borrow().clone().filter(|(key, _)| key.messenger == messenger);
                if let Some((want, _)) = wanted
                    && let Some(key) = ui.inbox.borrow().find(messenger, &want.account, &want.id)
                {
                    ui.wanted.replace(None);
                    ui.reveal(&key);
                }
            },
        );
    }

    /// Surfaces externally created drafts (e.g. from an AI agent or Telegram phone) with a clickable toast.
    fn notify_new_drafts(self: &Rc<Self>, messenger: Messenger, before: &HashSet<Key>) {
        let open = self.open.borrow().clone();
        let mut added: Vec<(Key, String)> = {
            let inbox = self.inbox.borrow();
            inbox
                .draft_keys(messenger)
                .into_iter()
                .filter(|key| !before.contains(key) && open.as_ref() != Some(key))
                .map(|key| {
                    let name = inbox
                        .get(&key)
                        .map(|c| c.name.clone())
                        .unwrap_or_else(|| key.id.clone());
                    (key, name)
                })
                .collect()
        };
        if added.is_empty() {
            return;
        }
        let weak = Rc::downgrade(self);
        if added.len() == 1 {
            let (key, name) = added.remove(0);
            self.shell.add_toast(
                omui::Toast::new(&omui::tr!("New draft for {}", crate::format::one_line(&name)))
                    .seconds(6)
                    .action(&tr("Open"), move || {
                        if let Some(ui) = weak.upgrade() {
                            ui.show_chat(key.clone());
                        }
                    }),
            );
        } else {
            let count = added.len() as i64;
            self.shell.add_toast(
                omui::Toast::new(&omui::trn!("{n} new drafts", count))
                    .seconds(6)
                    .action(&tr("View"), move || {
                        if let Some(ui) = weak.upgrade() {
                            ui.show_drafts();
                        }
                    }),
            );
        }
    }

    fn sync_open_after_drafts(self: &Rc<Self>, messenger: Messenger) {
        let Some(open) = self.open.borrow().clone().filter(|k| k.messenger == messenger) else {
            return;
        };
        if self.inbox.borrow().get(&open).is_none() && !self.reader.is_busy() {
            self.close_chat();
            return;
        }
        self.show_draft();
        self.reader.show_chat(self);
    }

    /// Debounces rapid `drafts.json` writes before re-fetching a messenger's drafts.
    fn refresh_drafts_soon(self: &Rc<Self>, messenger: Messenger) {
        if !self.draft_refresh_queued.borrow_mut().insert(messenger) {
            return;
        }
        let weak = Rc::downgrade(self);
        glib::timeout_add_local_once(Duration::from_millis(150), move || {
            if let Some(ui) = weak.upgrade().filter(|ui| ui.is_open()) {
                ui.draft_refresh_queued.borrow_mut().remove(&messenger);
                ui.refresh_drafts(messenger);
            }
        });
    }

    /// Watches each account's `.<tool>` folder for `drafts.json` updates so drafts written by an agent,
    /// CLI command, or Telegram sync appear immediately without waiting for the 2-minute refresh timer.
    fn sync_draft_monitors(self: &Rc<Self>) {
        if std::env::var_os("MESSAGES_TOOLS_DIR").is_some() {
            return;
        }
        let known_accounts = self.inbox.borrow().accounts();
        for tool in &self.tools {
            let messenger = tool.messenger;
            let Some(root) = tools::archive_dir_path(messenger) else {
                continue;
            };
            let mut accounts: Vec<String> = known_accounts
                .iter()
                .filter(|(m, _)| *m == messenger)
                .map(|(_, a)| a.clone())
                .collect();
            if let Ok(entries) = std::fs::read_dir(&root) {
                for entry in entries.flatten() {
                    if let Ok(ft) = entry.file_type()
                        && ft.is_dir()
                        && entry.path().join(messenger.meta_dir()).is_dir()
                        && let Some(name) = entry.file_name().to_str()
                    {
                        accounts.push(name.to_string());
                    }
                }
            }
            accounts.sort();
            accounts.dedup();
            for account in accounts {
                if self.draft_monitors.borrow().contains_key(&(messenger, account.clone())) {
                    continue;
                }
                let meta_dir = root.join(&account).join(messenger.meta_dir());
                if !meta_dir.is_dir() {
                    continue;
                }
                let folder = gio::File::for_path(&meta_dir);
                let Ok(monitor) = folder.monitor_directory(gio::FileMonitorFlags::NONE, gio::Cancellable::NONE) else {
                    continue;
                };
                let weak = Rc::downgrade(self);
                monitor.connect_changed(move |_, file, other, event| {
                    let relevant = matches!(
                        event,
                        gio::FileMonitorEvent::ChangesDoneHint
                            | gio::FileMonitorEvent::Created
                            | gio::FileMonitorEvent::MovedIn
                            | gio::FileMonitorEvent::Renamed
                            | gio::FileMonitorEvent::Changed
                            | gio::FileMonitorEvent::Deleted
                    );
                    if !relevant {
                        return;
                    }
                    let is_drafts =
                        |f: &gio::File| f.basename().as_deref() == Some(std::path::Path::new("drafts.json"));
                    if !is_drafts(file) && !other.is_some_and(is_drafts) {
                        return;
                    }
                    if let Some(ui) = weak.upgrade().filter(|ui| ui.is_open()) {
                        ui.refresh_drafts_soon(messenger);
                    }
                });
                self.draft_monitors.borrow_mut().insert((messenger, account), monitor);
            }
        }
    }

    /// Asks for one messenger's chats again shortly: several things that each call for it (a burst of messages, the
    /// bar's line rewritten) cost one listing.
    fn refresh_soon(self: &Rc<Self>, messenger: Messenger) {
        if !self.refresh_queued.borrow_mut().insert(messenger) {
            return;
        }
        let weak = Rc::downgrade(self);
        glib::timeout_add_local_once(Duration::from_millis(1500), move || {
            if let Some(ui) = weak.upgrade().filter(|ui| ui.is_open()) {
                ui.refresh_queued.borrow_mut().remove(&messenger);
                if let Some(tool) = ui.tool(messenger) {
                    ui.refresh_one(tool);
                }
            }
        });
    }

    /// The syncs write a line for the bar (`<messenger>.json`) whenever what is unread or who waits changes, and
    /// every half minute to say they are alive: reading a chat on the phone shows here through it, and a sync that
    /// started is known by it.
    fn follow_bar(self: &Rc<Self>) {
        let Some(dir) = std::env::var_os("XDG_RUNTIME_DIR") else {
            return;
        };
        let path = std::path::Path::new(&dir).join("messages");
        if std::fs::create_dir_all(&path).is_ok() {
            use std::os::unix::fs::PermissionsExt;
            let _ = std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o700));
        }
        let folder = gio::File::for_path(&path);
        let Ok(monitor) = folder.monitor_directory(gio::FileMonitorFlags::NONE, gio::Cancellable::NONE) else {
            return;
        };
        let weak = Rc::downgrade(self);
        // Only a line that says something new is worth a listing. Seed from any bar files already present on startup
        // (since `Ui::new` already kicked off an initial refresh) so unchanged 30 s heartbeats do not re-list chats.
        let mut initial: HashMap<Messenger, String> = HashMap::new();
        for messenger in Messenger::ALL {
            let file_path = path.join(format!("{}.json", messenger.source()));
            if let Some(payload) = bar_payload(&file_path) {
                initial.insert(messenger, payload);
            }
        }
        let said: RefCell<HashMap<Messenger, String>> = RefCell::new(initial);
        monitor.connect_changed(move |_, file, other, event| {
            let file = match event {
                gio::FileMonitorEvent::ChangesDoneHint
                | gio::FileMonitorEvent::Created
                | gio::FileMonitorEvent::MovedIn => file,
                gio::FileMonitorEvent::Renamed => other.unwrap_or(file),
                _ => return,
            };
            let (Some(ui), Some(path)) = (weak.upgrade(), file.path()) else {
                return;
            };
            let Some(messenger) = path
                .file_name()
                .and_then(|name| name.to_str())
                .and_then(|name| name.strip_suffix(".json"))
                .and_then(|stem| Messenger::ALL.into_iter().find(|m| m.source() == stem))
            else {
                return;
            };
            let Some(now) = bar_payload(&path) else {
                return;
            };
            ui.sync_runs(messenger);
            if said.borrow().get(&messenger) != Some(&now) {
                said.borrow_mut().insert(messenger, now);
                ui.refresh_soon(messenger);
            }
        });
        self.monitor.replace(Some(monitor));
    }

    /// A messenger's sync is known to be running: what said otherwise goes, and a watch that is not running starts.
    fn sync_runs(self: &Rc<Self>, messenger: Messenger) {
        self.sync_alive(messenger);
        if !self.watches.borrow().contains_key(&messenger) {
            self.start_watch(messenger);
        }
    }

    /// A messenger's sync showed that it runs: what said it does not is said no more.
    fn sync_alive(&self, messenger: Messenger) {
        let gone = matches!(
            self.troubles.borrow().get(&messenger),
            Some(Trouble::NotSyncing | Trouble::WatchOld | Trouble::Watch(_))
        );
        if gone {
            self.troubles.borrow_mut().remove(&messenger);
            self.show_trouble();
        }
    }

    /// Whether `run` is the watch that runs for a messenger now.
    fn is_run(&self, messenger: Messenger, run: u64) -> bool {
        self.watches.borrow().get(&messenger).map(|(r, _)| *r) == Some(run)
    }

    fn start_watch(self: &Rc<Self>, messenger: Messenger) {
        let Some(tool) = self.tool(messenger) else { return };
        let run = self.watch_runs.get() + 1;
        self.watch_runs.set(run);
        let again = !self.watched_before.borrow_mut().insert(messenger);
        let events = self.events.clone();
        let since = self.seen.borrow().get(&messenger).copied();
        // Dropping the last one first: the command it ran is gone before the next starts.
        self.watches.borrow_mut().remove(&messenger);
        match tool.watch(since, move |event| {
            events.push((messenger, run, event));
        }) {
            Ok(watch) => {
                self.watches.borrow_mut().insert(messenger, (run, watch));
                // Without a sync a watch ends at once; one still running a moment later has one.
                let weak = Rc::downgrade(self);
                glib::timeout_add_local_once(WATCH_ALIVE, move || {
                    let Some(ui) = weak.upgrade().filter(|ui| ui.is_open()) else {
                        return;
                    };
                    if !ui.is_run(messenger, run) {
                        return;
                    }
                    ui.sync_runs(messenger);
                    if again {
                        // What was saved while no watch ran is caught up from the folders.
                        ui.refresh_soon(messenger);
                        ui.reload_open(messenger, false);
                    }
                });
            }
            Err(e) => {
                self.troubles.borrow_mut().insert(messenger, Trouble::List(said(&e)));
                self.show_trouble();
            }
        }
    }

    /// Takes what the watches told of: the list and the conversation are drawn once for all of it, and the chat on
    /// screen is read once.
    fn watched(self: &Rc<Self>, batch: Vec<Event>) {
        if !self.is_open() {
            return;
        }
        let mut open = self.open.borrow().clone();
        let (mut rows, mut drawn, mut read) = (false, false, false);
        for (messenger, run, event) in batch {
            let message = match event {
                Watched::Message(message) => message,
                Watched::Ended(why) => {
                    let old = ["older", "unknown command", "unknown flag"]
                        .iter()
                        .any(|words| why.contains(words));
                    let trouble = if old { Trouble::WatchOld } else { Trouble::NotSyncing };
                    self.watch_ended(messenger, run, trouble, why.contains("fell behind"));
                    continue;
                }
                Watched::Unreadable(why) => {
                    self.watch_ended(messenger, run, Trouble::Watch(why), false);
                    continue;
                }
            };
            self.sync_alive(messenger);
            let newest = self.seen.borrow().get(&messenger).copied().unwrap_or(0).max(message.at);
            self.seen.borrow_mut().insert(messenger, newest);
            if !self.told.borrow_mut().first_time(messenger, &message) {
                continue;
            }
            let key = Key {
                messenger,
                account: message.account.clone(),
                id: message.thread.clone(),
            };
            if message.kind == "gone" {
                // Deleted on another device, or by a command: the chat is no more.
                self.inbox.borrow_mut().remove(&key);
                if open.as_ref() == Some(&key) {
                    open = None;
                    (drawn, read) = (false, false);
                    self.close_chat();
                }
                self.cache.borrow_mut().remove(&key);
                self.refresh_soon(messenger);
                rows = true;
                continue;
            }
            let is_open = open.as_ref() == Some(&key);
            // Read as it arrives on screen, like any chat that is open in a messenger: while the window is in front,
            // and never one that waits in the Screener.
            let reading = is_open && self.window.is_active() && self.inbox.borrow().read_on_sight(&key);
            let change = matches!(message.kind.as_str(), "edit" | "delete");
            // A message's reactions changed: no chat's row shows them, and nobody wrote anything to read.
            let react = message.kind == "react";
            let seen = self
                .inbox
                .borrow_mut()
                .saw(messenger, &message, reading.then_some(&key));
            // A chat that is new; one that is unread now, which a muted one only is here when its tool says so; or a
            // change, which may be to the newest message its row shows.
            if seen != Seen::Known || change {
                self.refresh_soon(messenger);
            }
            rows |= !react;
            if is_open {
                if message.kind == "delete"
                    && let Some((gone_id, _)) = message.id.rsplit_once(":delete-")
                {
                    if self.editing_id().as_deref() == Some(gone_id) {
                        self.cancel_edit();
                    }
                    if self.replying_id().as_deref() == Some(gone_id) {
                        self.cancel_reply();
                    }
                }
                self.conversation.borrow_mut().saw(&message);
                drawn = true;
                read |= reading && !message.from_me && !change && !react;
            } else {
                self.cache.borrow_mut().saw(&key, &message, PAGE);
            }
        }
        if drawn {
            self.render_conversation(false);
        }
        match open {
            Some(open) if read => self.mark_read(&open),
            _ if rows => self.rebuild_rows(),
            _ => {}
        }
    }

    /// A watch is over: its sync is stopped, starting, or older than `watch`, it said something unreadable, or it
    /// fell behind.
    fn watch_ended(self: &Rc<Self>, messenger: Messenger, run: u64, trouble: Trouble, behind: bool) {
        // One that was replaced already says nothing of the one that runs.
        if !self.is_run(messenger, run) {
            return;
        }
        self.watches.borrow_mut().remove(&messenger);
        if behind {
            // Too much at once for it, or the sync stopping, which the next one says.
            self.start_watch(messenger);
            return;
        }
        if self.troubles.borrow().get(&messenger) != Some(&Trouble::Old) {
            self.troubles.borrow_mut().insert(messenger, trouble);
            self.show_trouble();
        }
        let weak = Rc::downgrade(self);
        glib::timeout_add_local_once(WATCH_AGAIN, move || {
            if let Some(ui) = weak.upgrade().filter(|ui| ui.is_open())
                && !ui.watches.borrow().contains_key(&messenger)
            {
                ui.start_watch(messenger);
            }
        });
    }

    /// Says under the list's title what is wrong, a messenger a line.
    fn show_trouble(&self) {
        let lines: Vec<String> = self
            .troubles
            .borrow()
            .iter()
            .map(|(messenger, trouble)| match trouble {
                Trouble::Old | Trouble::WatchOld => omui::tr!(
                    "{0}: {1} is older than Messages needs. Update it, then restart its sync.",
                    messenger.name(),
                    messenger.tool()
                ),
                Trouble::NotSyncing => omui::tr!(
                    "{}: no sync is running, so new messages don't arrive. Accounts turns it on.",
                    messenger.name()
                ),
                Trouble::List(error) => omui::tr!("{}: couldn't list the chats: {}", messenger.name(), error),
                Trouble::Drafts(error) => omui::tr!("{}: couldn't list the drafts: {}", messenger.name(), error),
                Trouble::Watch(error) => omui::tr!("{}: couldn't read a new message: {}", messenger.name(), error),
            })
            .collect();
        self.trouble.set_label(&lines.join("\n"));
        self.trouble.set_visible(!lines.is_empty());
    }

    // ---- the conversation ----

    /// Saves the currently open chat's newest page in the LRU cache if it has loaded.
    fn cache_open(&self) {
        if self.loaded_open.get()
            && let Some(prev) = self.open.borrow().clone()
        {
            self.cache.borrow_mut().put(prev, &self.conversation.borrow(), PAGE);
        }
    }

    /// Opens a chat: its newest messages, and where it was let in, the messenger is told it was read.
    pub fn open_chat(self: &Rc<Self>, key: &Key) {
        if self.open.borrow().as_ref() == Some(key) {
            return;
        }
        let Some(tool) = self.tool(key.messenger) else { return };
        self.cache_open();
        // How it stands is asked now: a listing that arrives while its messages load shows the chat on screen as
        // read, which must not be taken for the messenger having been told, and a chat let in meanwhile (y, before
        // its messages are here) is read by that.
        let (unread, last) = self
            .inbox
            .borrow()
            .get(key)
            .map(|chat| (chat.unread, chat.last))
            .unwrap_or_default();
        let let_in = self.inbox.borrow().read_on_sight(key);
        let is_saved = self.inbox.borrow().is_saved(key);
        self.leave_edit();
        self.leave_reply();
        self.leave_draft();
        // Never carry unsent non-draft text from the previous chat into the next one (which would also block its draft).
        if !self.reader.composed().is_empty() {
            self.reader.set_composed("");
        }
        self.open.replace(Some(key.clone()));
        // A message asked for in another chat is not looked for in this one.
        if self.seek.borrow().as_ref().is_some_and(|(sought, ..)| sought != key) {
            self.seek.replace(None);
        }
        self.paging.set(false);
        self.show_draft();
        self.open_read.set(if unread { 0 } else { last });
        let opened = self.opened.get() + 1;
        self.opened.set(opened);
        self.reader_stack.set_visible_child_name("chat");
        self.reader.show_chat(self);
        if !is_saved {
            self.conversation.replace(Conversation::default());
            self.loaded_open.set(false);
            self.reader.show_new_draft_chat();
            return;
        }
        let from_cache = self.cache.borrow_mut().get(key);
        let had_cache = from_cache.is_some();
        if let Some(cached) = from_cache {
            self.conversation.replace(cached);
            self.loaded_open.set(true);
            self.reader.clear();
            self.refresh_reply_label();
            self.render_conversation(true);
        } else {
            self.conversation.replace(Conversation::default());
            self.loaded_open.set(false);
            self.reader.show_loading();
        }
        let asked = key.clone();
        let key = key.clone();
        self.work(
            move || tool.messages(&asked.account, &asked.id, None, PAGE),
            move |ui, answer| {
                if ui.opened.get() != opened {
                    return;
                }
                let loaded = match answer {
                    Ok(page) => {
                        let mut conversation = ui.conversation.borrow_mut();
                        if had_cache {
                            conversation.reconcile_newest(page, PAGE);
                        } else {
                            conversation.complete = page.len() < PAGE;
                            conversation.merge_newer(page);
                        }
                        ui.loaded_open.set(true);
                        ui.cache.borrow_mut().put(key.clone(), &conversation, PAGE);
                        true
                    }
                    Err(e) => {
                        ui.seek.replace(None);
                        ui.shell.toast(&omui::tr!("Couldn't open the chat: {}", said(&e)));
                        false
                    }
                };
                // On a cache hit the conversation is already drawn at its end; avoid yanking scroll if the user
                // already scrolled up while the background revalidation was in flight.
                ui.refresh_reply_label();
                ui.render_conversation(!had_cache);
                ui.seek_message();
                // A chat that waits in the Screener is looked at without a word to its sender, and a chat that
                // couldn't be opened isn't marked read either.
                let still_unread = ui.inbox.borrow().get(&key).is_some_and(|chat| chat.unread);
                if loaded && let_in && still_unread && ui.inbox.borrow().read_on_sight(&key) {
                    ui.mark_read(&key);
                }
            },
        );
    }

    /// Tells the messenger the chat was read, and shows it read here at once.
    fn mark_read(self: &Rc<Self>, key: &Key) {
        let Some(tool) = self.tool(key.messenger) else { return };
        self.inbox.borrow_mut().set_unread(key, false);
        if self.open.borrow().as_ref() == Some(key)
            && let Some(chat) = self.inbox.borrow().get(key)
        {
            self.open_read.set(chat.last);
        }
        self.rebuild_rows();
        let asked = key.clone();
        self.work(
            move || tool.mark_read(&asked.account, &asked.id),
            |ui, answer| {
                if let Err(e) = answer {
                    ui.shell.toast(&omui::tr!("Couldn't mark the chat read: {}", said(&e)));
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
        self.reader.set_earlier_busy(true);
        self.paging.set(true);
        self.work(
            move || tool.messages(&key.account, &key.id, Some(before), PAGE),
            move |ui, answer| {
                if ui.opened.get() != opened {
                    return;
                }
                ui.reader.set_earlier_busy(false);
                ui.paging.set(false);
                match answer {
                    Ok(page) => {
                        // The page ends with the messages of the moment asked from, which are here already.
                        let short = page.len() < PAGE;
                        let added = ui.conversation.borrow_mut().merge_older(page);
                        if short || added == 0 {
                            ui.conversation.borrow_mut().complete = true;
                        }
                        ui.refresh_reply_label();
                        ui.render_conversation(false);
                        ui.seek_message();
                    }
                    Err(e) => {
                        ui.seek.replace(None);
                        ui.shell
                            .toast(&omui::tr!("Couldn't load earlier messages: {}", said(&e)));
                    }
                }
            },
        );
    }

    /// Asks for the newest page of the chat on screen again, when it is `messenger`'s, and puts what is new in it;
    /// `to_end` brings the newest into view.
    fn reload_open(self: &Rc<Self>, messenger: Messenger, to_end: bool) {
        let Some(key) = self.open.borrow().clone().filter(|key| key.messenger == messenger) else {
            return;
        };
        let Some(tool) = self.tool(messenger) else { return };
        let opened = self.opened.get();
        self.work(
            move || tool.messages(&key.account, &key.id, None, PAGE),
            move |ui, answer| {
                if let Ok(page) = answer
                    && ui.opened.get() == opened
                {
                    ui.conversation.borrow_mut().merge_newer(page);
                    ui.render_conversation(to_end);
                }
            },
        );
    }

    fn render_conversation(self: &Rc<Self>, to_end: bool) {
        let chat = self
            .open
            .borrow()
            .as_ref()
            .and_then(|key| self.inbox.borrow().get(key).cloned());
        self.reader
            .render(self, &self.conversation.borrow(), chat.as_ref(), to_end);
    }

    // ---- editing a sent message ----

    pub fn is_editing(&self) -> bool {
        self.editing.borrow().is_some()
    }

    pub fn editing_id(&self) -> Option<String> {
        self.editing.borrow().as_ref().map(|ed| ed.id.clone())
    }

    pub fn start_edit(self: &Rc<Self>, message: &Message) {
        if self.reader.is_busy() || message.id.is_empty() || !message.from_me || message.kind != "text" {
            return;
        }
        let Some(key) = self.open.borrow().clone() else { return };
        let saved_input = self
            .editing
            .borrow()
            .as_ref()
            .map(|ed| ed.saved_input.clone())
            .unwrap_or_else(|| self.reader.composed());
        self.editing.replace(Some(Editing {
            key,
            id: message.id.clone(),
            original: message.text.clone(),
            saved_input,
        }));
        self.reader.set_composed(&message.text);
        self.reader.cursor_to_end();
        self.reader.set_editing(Some(&message.id));
        self.reader.focus_composer();
    }

    pub fn edit_last(self: &Rc<Self>) -> bool {
        let Some(key) = self.open.borrow().clone() else {
            return false;
        };
        let Some(chat) = self.inbox.borrow().get(&key).cloned() else {
            return false;
        };
        let Some(message) = self.conversation.borrow().last_editable(&chat, now_ms()).cloned() else {
            return false;
        };
        self.start_edit(&message);
        true
    }

    pub fn cancel_edit(self: &Rc<Self>) {
        let Some(ed) = self.editing.take() else { return };
        self.reader.set_editing(None);
        if self.open.borrow().as_ref() == Some(&ed.key) {
            self.reader.set_composed(&ed.saved_input);
            self.show_draft();
        }
        self.reader.focus_composer();
    }

    // ---- replying to (quoting) a message ----

    pub fn is_replying(&self) -> bool {
        self.replying.borrow().is_some()
    }

    pub fn replying_id(&self) -> Option<String> {
        self.replying.borrow().as_ref().map(|r| r.id.clone())
    }

    fn reply_label_for(&self, id: &str) -> String {
        if let Some(message) = self.conversation.borrow().messages().iter().find(|m| m.id == id) {
            crate::format::reply_mark(message)
        } else {
            tr("Replying to a message")
        }
    }

    fn set_reply_target(&self, key: Key, id: String) {
        let label = self.reply_label_for(&id);
        self.reader.set_replying(Some((&id, &label)));
        self.replying.replace(Some(Replying { key, id, label }));
    }

    fn refresh_reply_label(&self) {
        let open = self.open.borrow().clone();
        let next = {
            let mut replying = self.replying.borrow_mut();
            if let Some(rep) = replying.as_mut()
                && open.as_ref() == Some(&rep.key)
            {
                rep.label = self.reply_label_for(&rep.id);
                Some((rep.id.clone(), rep.label.clone()))
            } else {
                None
            }
        };
        if let Some((id, label)) = next {
            self.reader.set_replying(Some((&id, &label)));
        }
    }

    pub fn start_reply(self: &Rc<Self>, message: &Message) {
        if self.reader.is_busy() || !self.shown_chat().is_some_and(|chat| can_reply(&chat, message)) {
            return;
        }
        if self.is_editing() {
            self.cancel_edit();
        }
        let Some(key) = self.open.borrow().clone() else { return };
        let label = crate::format::reply_mark(message);
        self.replying.replace(Some(Replying {
            key,
            id: message.id.clone(),
            label: label.clone(),
        }));
        self.reader.set_replying(Some((&message.id, &label)));
        self.update_save_draft();
        self.reader.focus_composer();
    }

    pub fn jump_to_message(&self, id: &str) {
        let target = self
            .conversation
            .borrow()
            .messages()
            .iter()
            .find(|m| m.id == id)
            .cloned();
        if let Some(message) = target {
            self.reader.scroll_to(&message);
        }
    }

    pub fn cancel_reply(&self) {
        if self.replying.take().is_some() {
            self.reader.set_replying(None);
            self.update_save_draft();
            self.reader.focus_composer();
        }
    }

    fn leave_reply(&self) {
        if self.replying.take().is_some() {
            self.reader.set_replying(None);
        }
    }

    // ---- reactions ----

    /// The open chat as the inbox has it.
    fn shown_chat(&self) -> Option<tools::Chat> {
        self.inbox.borrow().get(self.open.borrow().as_ref()?).cloned()
    }

    /// Opens the reactions at the newest message someone else wrote in the open chat (or else your own newest).
    fn react_last(self: &Rc<Self>) {
        let Some(chat) = self.shown_chat() else { return };
        let Some(message) = self.conversation.borrow().last_reactable(&chat).cloned() else {
            return;
        };
        let (weak, target) = (Rc::downgrade(self), message.clone());
        self.reader.with_bubble(&message, move |bubble| {
            if let Some(ui) = weak.upgrade() {
                ui.pick_reaction(&bubble, &target);
            }
        });
    }

    /// A row of emoji at `anchor` to react to `message` with, in the open chat, yours marked; and Take back where
    /// there is a reaction of yours to take back, or may be one: WhatsApp keeps none to tell.
    pub fn pick_reaction(self: &Rc<Self>, anchor: &gtk::Widget, message: &Message) {
        let Some(key) = self.open.borrow().clone() else { return };
        if !self.shown_chat().is_some_and(|chat| can_react(&chat, message)) || self.tool(key.messenger).is_none() {
            return;
        }
        let popover = gtk::Popover::new();
        popover.add_css_class("react-picker");
        let row = gtk::Box::new(gtk::Orientation::Horizontal, 2);
        let bare = |emoji: &str| emoji.replace('\u{fe0f}', "");
        let mine = message.reactions.iter().find(|r| r.mine).map(|r| bare(&r.emoji));
        let choices = quick_reactions(key.messenger)
            .iter()
            .map(|emoji| (Some(*emoji), (*emoji).to_owned()));
        let back = (mine.is_some() || key.messenger == Messenger::WhatsApp).then(|| (None, tr("Take back")));
        for (emoji, label) in choices.chain(back) {
            let button = gtk::Button::with_label(&label);
            button.add_css_class("flat");
            if emoji.is_some_and(|emoji| mine.as_deref() == Some(bare(emoji).as_str())) {
                button.add_css_class("mine");
            }
            let (weak, picker, key, id) = (
                Rc::downgrade(self),
                popover.downgrade(),
                key.clone(),
                message.id.clone(),
            );
            button.connect_clicked(move |_| {
                if let Some(picker) = picker.upgrade() {
                    picker.popdown();
                }
                if let Some(ui) = weak.upgrade() {
                    ui.react(key.clone(), id.clone(), emoji);
                }
            });
            row.append(&button);
        }
        popover.set_child(Some(&row));
        popover.set_parent(anchor);
        popover.connect_closed(|popover| {
            let popover = popover.clone();
            glib::idle_add_local_once(move || {
                if popover.parent().is_some() {
                    popover.unparent();
                }
            });
        });
        popover.popup();
    }

    /// Puts `emoji` on a message for everyone in its chat, or with `None` takes yours away. The chat's watch brings
    /// the reactions as they are now; WhatsApp keeps none, so a toast says it was done.
    fn react(self: &Rc<Self>, key: Key, id: String, emoji: Option<&'static str>) {
        let Some(tool) = self.tool(key.messenger) else { return };
        let asked = key.clone();
        self.work(
            move || tool.react(&asked.account, &asked.id, &id, emoji),
            move |ui, answer| match answer {
                Ok(()) if key.messenger == Messenger::WhatsApp => ui.shell.toast(&match emoji {
                    Some(emoji) => omui::tr!("Reacted {}", emoji),
                    None => tr("Took back your reaction"),
                }),
                Ok(()) => {
                    if !ui.watches.borrow().contains_key(&key.messenger) && ui.open.borrow().as_ref() == Some(&key) {
                        ui.reload_open(key.messenger, false);
                    }
                }
                Err(e) => ui.shell.toast(&omui::tr!("Couldn't react: {}", said(&e))),
            },
        );
    }

    fn leave_edit(&self) {
        if self.editing.take().is_some() {
            self.reader.set_composed("");
            self.reader.set_editing(None);
        }
    }

    fn save_edit(self: &Rc<Self>, ed: Editing) {
        let new_text = self.reader.composed();
        if new_text.trim().is_empty() {
            self.editing.replace(Some(ed));
            return;
        }
        if new_text == ed.original {
            self.editing.replace(Some(ed));
            self.cancel_edit();
            return;
        }
        let Some(tool) = self.tool(ed.key.messenger) else {
            self.editing.replace(Some(ed));
            return;
        };
        self.reader.set_editing(None);
        self.reader.set_composed("");
        self.reader.set_sending(true);
        let (key, msg_id, sent) = (ed.key.clone(), ed.id.clone(), new_text.clone());
        self.work(
            move || tool.edit(&key.account, &key.id, &msg_id, &sent),
            move |ui, answer| {
                ui.reader.set_sending(false);
                match answer {
                    Ok(()) => {
                        if ui.open.borrow().as_ref() == Some(&ed.key)
                            && ui.editing.borrow().is_none()
                            && ui.reader.composed().is_empty()
                        {
                            if !ed.saved_input.is_empty() {
                                ui.reader.set_composed(&ed.saved_input);
                            }
                            ui.show_draft();
                        }
                        if !ui.watches.borrow().contains_key(&ed.key.messenger) {
                            ui.refresh_soon(ed.key.messenger);
                            if ui.open.borrow().as_ref() == Some(&ed.key) {
                                ui.reload_open(ed.key.messenger, false);
                            }
                        }
                    }
                    Err(e) => {
                        if ui.open.borrow().as_ref() == Some(&ed.key)
                            && ui.editing.borrow().is_none()
                            && ui.reader.composed().is_empty()
                        {
                            ui.reader.set_composed(&new_text);
                            ui.reader.cursor_to_end();
                            ui.reader.set_editing(Some(&ed.id));
                            ui.editing.replace(Some(ed));
                        }
                        ui.shell.toast(&omui::tr!("Couldn't edit: {}", said(&e)));
                    }
                }
            },
        );
    }

    // ---- the open chat's draft ----

    /// Puts the open chat's draft in the message box, as the drafts are listed now ([`model::box_after`]).
    fn show_draft(&self) {
        if self.editing.borrow().is_some() {
            return;
        }
        let Some(key) = self.open.borrow().clone() else { return };
        let listed = self.inbox.borrow().draft(&key).cloned();
        let held = self.drafting.borrow().clone();
        let (text, holds) = crate::model::box_after(held.as_ref(), listed.as_ref(), &self.reader.composed());
        if let Some(text) = text {
            self.reader.set_composed(&text);
            if let Some(reply_to) = holds
                .as_ref()
                .filter(|d| !d.reply_to.is_empty())
                .map(|d| d.reply_to.clone())
            {
                self.set_reply_target(key.clone(), reply_to);
            } else {
                self.leave_reply();
            }
        } else if held.as_ref().map(|d| &d.rev) != holds.as_ref().map(|d| &d.rev) {
            let held_reply = held.as_ref().map(|d| d.reply_to.as_str()).unwrap_or("");
            let next_reply = holds.as_ref().map(|d| d.reply_to.as_str()).unwrap_or("");
            if held_reply != next_reply {
                if next_reply.is_empty() {
                    self.leave_reply();
                } else {
                    self.set_reply_target(key.clone(), next_reply.to_string());
                }
            }
        }
        self.reader.set_draft(holds.as_ref());
        self.drafting.replace(holds);
        self.update_save_draft();
    }

    /// Shows "Save draft" only when there is unsaved or modified draft text (or reply target) in the open chat's
    /// composer.
    pub fn update_save_draft(&self) {
        if self.editing.borrow().is_some() || self.open.borrow().is_none() {
            self.reader.set_can_save_draft(false);
            return;
        }
        let composed = self.reader.composed();
        let reply_id = self.replying_id().unwrap_or_default();
        let can = match self.drafting.borrow().as_ref() {
            Some(held) => {
                (composed != held.text || reply_id != held.reply_to)
                    && (!held.file.is_empty() || !composed.trim().is_empty())
            }
            None => !composed.trim().is_empty(),
        };
        self.reader.set_can_save_draft(can);
    }

    /// Explicitly saves the open chat's composer text (and quoted reply, if any) as a draft (creating a new draft or
    /// updating the held one).
    pub fn save_draft(self: &Rc<Self>) {
        if self.reader.is_busy() || self.is_editing() {
            return;
        }
        let Some(key) = self.open.borrow().clone() else { return };
        let text = self.reader.composed();
        let reply_id = self.replying_id().unwrap_or_default();
        let held = self.drafting.borrow().clone();
        if held.as_ref().is_none_or(|d| d.file.is_empty()) && text.trim().is_empty() {
            return;
        }
        if held.as_ref().is_some_and(|d| d.text == text && d.reply_to == reply_id) {
            return;
        }
        let Some(tool) = self.tool(key.messenger) else { return };
        self.reader.set_sending(true);
        self.drafts_stale
            .borrow_mut()
            .insert(key.messenger, self.listings.get());
        let asked_key = key.clone();
        let words = text.clone();
        let reply_arg = reply_id.clone();
        self.work(
            move || match held {
                Some(draft) => {
                    let text_change = (words != draft.text).then_some(words.as_str());
                    let reply_change = (reply_arg != draft.reply_to).then_some(reply_arg.as_str());
                    tool.draft_edit(&draft, text_change, reply_change)
                }
                None => tool.draft_create(
                    &asked_key.account,
                    &asked_key.id,
                    &words,
                    (!reply_arg.is_empty()).then_some(reply_arg.as_str()),
                ),
            },
            move |ui, answer| {
                ui.reader.set_sending(false);
                match answer {
                    Ok(saved) => {
                        ui.inbox.borrow_mut().keep_draft(&key, saved.clone());
                        if ui.open.borrow().as_ref() == Some(&key) && ui.editing.borrow().is_none() {
                            ui.drafting.replace(Some(saved.clone()));
                            ui.reader.set_draft(Some(&saved));
                            if saved.reply_to.is_empty() {
                                ui.leave_reply();
                            } else {
                                ui.set_reply_target(key.clone(), saved.reply_to.clone());
                            }
                            ui.update_save_draft();
                        }
                        ui.rebuild_rows();
                        ui.shell.toast(&tr("Draft saved"));
                    }
                    Err(tools::Error::Changed(_)) => {
                        ui.shell
                            .toast(&tr("The draft changed before it was saved. Here it is now."));
                    }
                    Err(e) => {
                        ui.shell.toast(&omui::tr!("Couldn't save the draft: {}", said(&e)));
                    }
                }
                ui.drafts_stale.borrow_mut().insert(key.messenger, ui.listings.get());
                ui.refresh_drafts_soon(key.messenger);
            },
        );
    }

    /// Takes the draft out of the message box, where it holds one: another chat is opened, or none. The draft stays
    /// as it is saved; what was changed in the box and not sent is not kept.
    fn leave_draft(&self) {
        if self.drafting.take().is_some() {
            self.reader.set_composed("");
            self.reader.set_draft(None);
        }
        self.reader.set_can_save_draft(false);
    }

    /// The draft the box holds is done with here (sent, or deleted): no row and no box shows it from now on, and
    /// no listing asked for before this brings it back.
    fn draft_done(self: &Rc<Self>, key: &Key) {
        self.drafting.replace(None);
        self.reader.set_draft(None);
        self.reader.set_can_save_draft(false);
        self.inbox.borrow_mut().drop_draft(key);
        self.drafts_stale
            .borrow_mut()
            .insert(key.messenger, self.listings.get());
        self.rebuild_rows();
    }

    /// Deletes the draft the message box holds. Nothing is sent.
    pub fn discard_draft(self: &Rc<Self>) {
        let (Some(key), Some(draft)) = (self.open.borrow().clone(), self.drafting.borrow().clone()) else {
            return;
        };
        let Some(tool) = self.tool(key.messenger) else { return };
        let was_saved = self.inbox.borrow().is_saved(&key);
        self.leave_reply();
        self.draft_done(&key);
        // Emptied by hand, the box is empty already, and is not written while the keyboard writes it.
        if !self.reader.composed().is_empty() {
            self.reader.set_composed("");
        }
        if !was_saved {
            self.close_chat();
        }
        self.open_first_draft_if_needed();
        self.work(
            move || tool.draft_delete(&draft.id),
            move |ui, answer| {
                if let Err(e) = answer {
                    ui.shell.toast(&omui::tr!("Couldn't delete the draft: {}", said(&e)));
                }
                // Listed again either way: one that could not be deleted is still there.
                ui.drafts_stale.borrow_mut().insert(key.messenger, ui.listings.get());
                ui.refresh_soon(key.messenger);
            },
        );
    }

    /// The message box was emptied by hand: a draft of words alone is deleted with its last word. One with a file
    /// only loses its caption.
    pub fn draft_emptied(self: &Rc<Self>) {
        if self
            .drafting
            .borrow()
            .as_ref()
            .is_some_and(|draft| draft.file.is_empty())
        {
            self.discard_draft();
        }
    }

    /// Sends the draft the message box holds, with the words (and reply target) the box says now. It is sent as it was
    /// shown: a draft written in its place meanwhile (by the sync, the phone, an assistant) is not sent, but shown, to
    /// be read first.
    fn send_draft(self: &Rc<Self>, key: Key, draft: Draft) {
        let text = self.reader.composed();
        if draft.file.is_empty() && text.trim().is_empty() {
            return;
        }
        let Some(tool) = self.tool(key.messenger) else { return };
        let was_saved = self.inbox.borrow().is_saved(&key);
        let recipient_name = self
            .inbox
            .borrow()
            .get(&key)
            .map(|c| c.name.clone())
            .unwrap_or_else(|| key.id.clone());
        let reply = self.replying.take();
        self.reader.set_replying(None);
        let reply_id = reply.as_ref().map(|r| r.id.as_str()).unwrap_or("");
        let was_reply = !reply_id.is_empty();
        self.draft_done(&key);
        self.reader.set_composed("");
        self.reader.set_sending(true);
        let shown = draft.clone();
        let words = (text != draft.text).then(|| text.clone());
        let reply_change = (reply_id != draft.reply_to).then(|| reply_id.to_string());
        let weak = Rc::downgrade(self);
        omui::background(
            move || tool.draft_send(&shown, words.as_deref(), reply_change.as_deref()),
            move |answer| {
                let Some(ui) = weak.upgrade().filter(|ui| ui.is_open()) else {
                    return;
                };
                ui.reader.set_sending(false);
                let result = match answer {
                    Ok(res) => res,
                    Err(err) => Err((tools::Error::Broken(err), None)),
                };
                match result {
                    Ok(sent) => {
                        let in_drafts_with_more = ui.view.get() == View::Drafts && !ui.shown.borrow().is_empty();
                        if in_drafts_with_more {
                            ui.warn(&sent);
                            ui.shell
                                .toast(&omui::tr!("Sent to {}", crate::format::one_line(&recipient_name)));
                            if !was_saved && ui.open.borrow().as_ref() == Some(&key) {
                                ui.close_chat();
                            }
                            ui.open_first_draft_if_needed();
                        } else if !was_saved {
                            if ui.open.borrow().as_ref() == Some(&key) {
                                ui.close_chat();
                            }
                            ui.sent_to_new(key.messenger, &key.account, &sent);
                        } else {
                            ui.after_sending(&key, &sent);
                            if key.messenger == Messenger::WhatsApp && was_reply {
                                ui.shell.toast(&tr("Sent as reply"));
                            }
                        }
                    }
                    // It went out, and is no draft any more: nothing comes back to be sent a second time.
                    Err((e @ tools::Error::Sent(_), _)) => {
                        if !was_saved && ui.open.borrow().as_ref() == Some(&key) {
                            ui.close_chat();
                        }
                        ui.shell.toast(&said(&e));
                        ui.open_first_draft_if_needed();
                    }
                    // Nothing was sent: the chat's draft is another by now. Listed again below, it is in the box as it
                    // is now (unless something was typed there meanwhile), and goes only when sent again.
                    Err((tools::Error::Changed(_), _)) => ui.shell.toast(&tr(
                        "The draft changed before it was sent. Here it is now: send it if it is what you want.",
                    )),
                    Err((e, updated)) => {
                        // Still a draft: restore the latest known revision (the edited one if edit succeeded before
                        // send failed) to the inbox unconditionally, and back into the box if this chat is still open.
                        let restored = updated.map(|d| *d).unwrap_or(draft);
                        ui.inbox.borrow_mut().keep_draft(&key, restored.clone());
                        if ui.open.borrow().as_ref() == Some(&key) && ui.reader.composed().is_empty() {
                            ui.reader.set_composed(&text);
                            ui.reader.set_draft(Some(&restored));
                            ui.drafting.replace(Some(restored));
                            if let Some(rep) = reply {
                                ui.reader.set_replying(Some((&rep.id, &rep.label)));
                                ui.replying.replace(Some(rep));
                            }
                            ui.update_save_draft();
                        }
                        ui.rebuild_rows();
                        ui.shell.toast(&omui::tr!("Not sent: {}", said(&e)));
                    }
                }
                ui.drafts_stale.borrow_mut().insert(key.messenger, ui.listings.get());
                ui.refresh_soon(key.messenger);
            },
        );
    }

    /// Sends what is in the composer to the open chat (or saves an edit). The change shows when its tool's sync has saved it.
    fn send(self: &Rc<Self>) {
        if self.reader.is_busy() {
            return;
        }
        if let Some(ed) = self.editing.take() {
            return self.save_edit(ed);
        }
        let Some(key) = self.open.borrow().clone() else { return };
        let held = self.drafting.borrow().clone();
        if let Some(draft) = held {
            return self.send_draft(key, draft);
        }
        let text = self.reader.composed();
        if text.trim().is_empty() {
            return;
        }
        let Some(tool) = self.tool(key.messenger) else { return };
        let reply = self.replying.take();
        self.reader.set_replying(None);
        self.reader.set_composed("");
        self.reader.set_sending(true);
        let sent = text.clone();
        let to = key.clone();
        let reply_id = reply.as_ref().map(|r| r.id.clone());
        let had_reply = reply_id.is_some();
        self.work(
            move || tool.send_text(&to.account, &to.id, &sent, reply_id.as_deref()),
            move |ui, answer| {
                ui.reader.set_sending(false);
                match answer {
                    Ok(sent) => {
                        ui.after_sending(&key, &sent);
                        if key.messenger == Messenger::WhatsApp && had_reply {
                            ui.shell.toast(&tr("Sent as reply"));
                        }
                    }
                    Err(e) => {
                        // What was typed comes back, unless something else was typed meanwhile.
                        if ui.open.borrow().as_ref() == Some(&key) && ui.reader.composed().is_empty() {
                            ui.reader.set_composed(&text);
                            if let Some(rep) = reply {
                                ui.reader.set_replying(Some((&rep.id, &rep.label)));
                                ui.replying.replace(Some(rep));
                            }
                            ui.update_save_draft();
                        }
                        ui.shell.toast(&omui::tr!("Not sent: {}", said(&e)));
                    }
                }
            },
        );
    }

    /// Sends a file to `key`, with what is in the composer as its caption if `key` is still open.
    fn send_file(self: &Rc<Self>, key: Key, file: std::path::PathBuf) {
        if self.reader.is_busy() {
            return;
        }
        let Some(tool) = self.tool(key.messenger) else { return };
        let same_open = self.open.borrow().as_ref() == Some(&key);
        let caption = if same_open {
            self.reader.composed()
        } else {
            String::new()
        };
        let reply = if same_open { self.replying.take() } else { None };
        if same_open {
            self.reader.set_replying(None);
            self.reader.set_composed("");
        }
        self.reader.set_sending(true);
        let name = file
            .file_name()
            .map(|n| n.to_string_lossy().to_string())
            .unwrap_or_default();
        self.shell.toast(&omui::tr!("Sending {}…", name));
        let to = key.clone();
        let restore_caption = caption.clone();
        let reply_id = reply.as_ref().map(|r| r.id.clone());
        let had_reply = reply_id.is_some();
        self.work(
            move || tool.send_file(&to.account, &to.id, &file, caption.trim(), reply_id.as_deref()),
            move |ui, answer| {
                ui.reader.set_sending(false);
                match answer {
                    Ok(sent) => {
                        ui.after_sending(&key, &sent);
                        if key.messenger == Messenger::WhatsApp && had_reply {
                            ui.shell.toast(&tr("Sent as reply"));
                        }
                    }
                    Err(e) => {
                        if ui.open.borrow().as_ref() == Some(&key) && ui.reader.composed().is_empty() {
                            if !restore_caption.is_empty() {
                                ui.reader.set_composed(&restore_caption);
                            }
                            if let Some(rep) = reply {
                                ui.reader.set_replying(Some((&rep.id, &rep.label)));
                                ui.replying.replace(Some(rep));
                            }
                            ui.update_save_draft();
                        }
                        ui.shell.toast(&omui::tr!("Not sent: {}", said(&e)));
                    }
                }
            },
        );
    }

    /// Writing in a chat lets it in. A sent message comes back through the watch; where none runs, the chat is read
    /// again instead.
    fn after_sending(self: &Rc<Self>, key: &Key, sent: &Sent) {
        self.warn(sent);
        self.inbox.borrow_mut().set_screen(key, Screen::In);
        self.rebuild_rows();
        self.reader.show_chat(self);
        if self.watches.borrow().contains_key(&key.messenger) {
            return;
        }
        self.refresh_soon(key.messenger);
        if self.open.borrow().as_ref() == Some(key) {
            self.reload_open(key.messenger, true);
        }
    }

    /// What a tool said went not quite as asked with a message it sent, in its words.
    fn warn(&self, sent: &Sent) {
        if let Some(warning) = &sent.warning {
            self.shell
                .add_toast(omui::Toast::new(&crate::format::one_line(warning)).seconds(10));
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
            self.block_open();
            return;
        }
        self.decided(&key, &name, decision);
    }

    /// Asks, then has the messenger block who the open chat is with, and refuses the chat here: from the Screener,
    /// and from the chat menu for any chat that is not a group.
    fn block_open(self: &Rc<Self>) {
        let Some((key, name, group)) = self.on_screen() else {
            return;
        };
        if group {
            return;
        }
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
    }

    /// The open chat: its key, its name, and whether it is a group.
    fn on_screen(&self) -> Option<(Key, String, bool)> {
        let key = self.open.borrow().clone()?;
        let inbox = self.inbox.borrow();
        let chat = inbox.get(&key)?;
        Some((key, chat.name.clone(), chat.group))
    }

    fn decided(self: &Rc<Self>, key: &Key, name: &str, decision: &'static str) {
        self.decided_with(key, name, decision, None);
    }

    pub fn decided_with(
        self: &Rc<Self>,
        key: &Key,
        name: &str,
        decision: &'static str,
        on_fail: Option<Box<dyn FnOnce()>>,
    ) {
        let Some(tool) = self.tool(key.messenger) else { return };
        let Some(before) = self.inbox.borrow().get(key).map(|chat| chat.screen) else {
            return;
        };
        let now = if decision == "approve" { Screen::In } else { Screen::Out };
        self.inbox.borrow_mut().set_screen(key, now);
        if now == Screen::Out {
            self.close_chat();
        }
        self.rebuild_rows();
        self.reader.show_chat(self);
        let (asked, name) = (key.clone(), name.to_string());
        let key = key.clone();
        self.work(
            move || tool.screener(decision, &asked.account, &asked.id),
            move |ui, answer| match answer {
                Ok(()) => match decision {
                    "approve" => {
                        ui.shell.toast(&omui::tr!("Let {} in", name));
                        // Now that it is a chat like any other, opening it is reading it.
                        let unread = ui.inbox.borrow().get(&key).is_some_and(|chat| chat.unread);
                        if ui.open.borrow().as_ref() == Some(&key) && unread && ui.inbox.borrow().read_on_sight(&key) {
                            ui.mark_read(&key);
                        }
                    }
                    "block" => ui.shell.toast(&omui::tr!("Blocked {}", name)),
                    _ => {
                        let weak = Rc::downgrade(ui);
                        let key = key.clone();
                        let undone = name.clone();
                        ui.shell
                            .add_toast(omui::Toast::new(&omui::tr!("Refused {}", name)).seconds(10).action(
                                &tr("Let in instead"),
                                move || {
                                    if let Some(ui) = weak.upgrade() {
                                        ui.decided(&key, &undone, "approve");
                                    }
                                },
                            ));
                    }
                },
                Err(e) => {
                    // As it was before, whatever that was.
                    ui.inbox.borrow_mut().set_screen(&key, before);
                    ui.rebuild_rows();
                    ui.reader.show_chat(ui);
                    if let Some(on_fail) = on_fail {
                        on_fail();
                    }
                    ui.shell.toast(&omui::tr!("Couldn't decide {}: {}", name, said(&e)));
                }
            },
        );
    }

    // ---- deleting, and reporting spam ----

    /// Asks, then deletes the open chat as a phone does: on the phone too, a group left first, and its saved history
    /// here with it.
    fn delete_open(self: &Rc<Self>) {
        let Some((key, name, group)) = self.on_screen() else {
            return;
        };
        let weak = Rc::downgrade(self);
        let asked = name.clone();
        let yes = move || {
            if let Some(ui) = weak.upgrade() {
                ui.delete_chat(&key, &asked, false);
            }
        };
        if group {
            omui::confirmf(
                &self.window,
                "Delete {}?",
                "You leave {}, and the chat is deleted on your phone too, with its saved history here. This can't be undone.",
                "_Delete",
                &[&name],
                omui::Appearance::Destructive,
                yes,
            );
        } else {
            omui::confirmf(
                &self.window,
                "Delete {}?",
                "The chat with {} is deleted on your phone too, and its saved history here goes with it. This can't be undone.",
                "_Delete",
                &[&name],
                omui::Appearance::Destructive,
                yes,
            );
        }
    }

    /// Asks, then reports the open chat as spam where its messenger can be told (WhatsApp cannot), blocks who it is
    /// with, and deletes it as [`delete_open`](Self::delete_open) does.
    fn report_open(self: &Rc<Self>) {
        let Some((key, name, group)) = self.on_screen() else {
            return;
        };
        let told = key.messenger != Messenger::WhatsApp;
        let weak = Rc::downgrade(self);
        let asked = name.clone();
        let yes = move || {
            if let Some(ui) = weak.upgrade() {
                ui.delete_chat(&key, &asked, true);
            }
        };
        let (window, look) = (&self.window, omui::Appearance::Destructive);
        match (told, group) {
            (true, false) => omui::confirmf(
                window,
                "Report and delete {}?",
                "{} is reported to the messenger and blocked, and the chat is deleted on your phone too, with its saved history here.",
                "_Report and delete",
                &[&name],
                look,
                yes,
            ),
            (true, true) => omui::confirmf(
                window,
                "Report and delete {}?",
                "{} is reported to the messenger and you leave it, and the chat is deleted on your phone too, with its saved history here.",
                "_Report and delete",
                &[&name],
                look,
                yes,
            ),
            (false, false) => omui::confirmf(
                window,
                "Report and delete {}?",
                "WhatsApp can't be told from here: report it on your phone first if it should know. {} is blocked, and the chat is deleted on your phone too, with its saved history here.",
                "_Report and delete",
                &[&name],
                look,
                yes,
            ),
            (false, true) => omui::confirmf(
                window,
                "Report and delete {}?",
                "WhatsApp can't be told from here: report it on your phone first if it should know. You leave {}, and the chat is deleted on your phone too, with its saved history here.",
                "_Report and delete",
                &[&name],
                look,
                yes,
            ),
        }
    }

    /// Deletes a chat through its tool, reporting it first when `spam`, and takes it out of the window once the tool
    /// did. Nothing changes here before that: what cannot be undone is shown done only when it is.
    fn delete_chat(self: &Rc<Self>, key: &Key, name: &str, spam: bool) {
        let Some(tool) = self.tool(key.messenger) else { return };
        let (asked, name) = (key.clone(), name.to_string());
        let key = key.clone();
        self.work(
            move || {
                if spam {
                    tool.report_spam(&asked.account, &asked.id)
                } else {
                    tool.delete_chat(&asked.account, &asked.id).map(|deleted| Reported {
                        left: deleted.left,
                        ..Reported::default()
                    })
                }
            },
            move |ui, answer| match answer {
                Ok(did) => {
                    ui.forget_chat(&key);
                    let done = match (spam, did.reported, did.left) {
                        (true, true, _) => omui::tr!("Reported and deleted {}", name),
                        (true, false, _) => {
                            omui::tr!("Deleted {}; {} wasn't told it was spam", name, key.messenger.name())
                        }
                        (false, _, true) => omui::tr!("Left and deleted {}", name),
                        (false, _, false) => omui::tr!("Deleted {}", name),
                    };
                    ui.shell.toast(&done);
                }
                Err(e) if spam => ui.shell.toast(&omui::tr!("Couldn't report {}: {}", name, said(&e))),
                Err(e) => ui.shell.toast(&omui::tr!("Couldn't delete {}: {}", name, said(&e))),
            },
        );
    }

    /// A chat that is no more, deleted here or on another device: out of the lists, off the screen if it was open,
    /// and listed again soon, so that a listing asked for before it went does not bring it back for long.
    fn forget_chat(self: &Rc<Self>, key: &Key) {
        self.inbox.borrow_mut().remove(key);
        if self.open.borrow().as_ref() == Some(key) {
            self.close_chat();
        }
        self.cache.borrow_mut().remove(key);
        self.rebuild_rows();
        self.refresh_soon(key.messenger);
    }

    // ---- the archive ----

    /// Takes the open chat out of its messenger's archive.
    fn unarchive_open(self: &Rc<Self>) {
        let Some(key) = self.open.borrow().clone() else { return };
        let name = self
            .inbox
            .borrow()
            .get(&key)
            .filter(|chat| chat.archived)
            .map(|chat| chat.name.clone());
        if let Some(name) = name {
            self.set_archived(&key, &name, false);
        }
    }

    /// Archives the open chat, when it is a chat like any other.
    fn archive_open(self: &Rc<Self>) {
        let Some(key) = self.open.borrow().clone() else { return };
        let Some((name, plain)) = self
            .inbox
            .borrow()
            .get(&key)
            .map(|chat| (chat.name.clone(), chat.screen == Screen::In && !chat.archived))
        else {
            return;
        };
        if plain {
            self.set_archived(&key, &name, true);
        }
    }

    /// Moves a chat into its messenger's archive, or out of it: on the phone too.
    pub fn set_archived(self: &Rc<Self>, key: &Key, name: &str, archived: bool) {
        self.set_archived_with(key, name, archived, None);
    }

    pub fn set_archived_with(
        self: &Rc<Self>,
        key: &Key,
        name: &str,
        archived: bool,
        on_fail: Option<Box<dyn FnOnce()>>,
    ) {
        let Some(tool) = self.tool(key.messenger) else { return };
        if !key.messenger.archives() {
            self.shell.toast(&tr("Archive this chat on your phone"));
            return;
        }
        self.inbox.borrow_mut().set_archived(key, archived);
        if archived && self.open.borrow().as_ref() == Some(key) {
            self.close_chat();
        }
        self.rebuild_rows();
        self.reader.show_chat(self);
        let (asked, name) = (key.clone(), name.to_string());
        let key = key.clone();
        self.work(
            move || tool.archive(&asked.account, &asked.id, archived),
            move |ui, answer| match answer {
                Ok(()) if archived => {
                    let weak = Rc::downgrade(ui);
                    let undone = name.clone();
                    ui.shell
                        .add_toast(omui::Toast::new(&omui::tr!("Archived {}", name)).seconds(10).action(
                            &tr("Undo"),
                            move || {
                                if let Some(ui) = weak.upgrade() {
                                    ui.set_archived(&key, &undone, false);
                                }
                            },
                        ));
                }
                Ok(()) => ui.shell.toast(&omui::tr!("Unarchived {}", name)),
                Err(e) => {
                    ui.inbox.borrow_mut().set_archived(&key, !archived);
                    ui.rebuild_rows();
                    ui.reader.show_chat(ui);
                    if let Some(on_fail) = on_fail {
                        on_fail();
                    }
                    let msg = if archived {
                        omui::tr!("Couldn't archive {}: {}", name, said(&e))
                    } else {
                        omui::tr!("Couldn't unarchive {}: {}", name, said(&e))
                    };
                    ui.shell.toast(&msg);
                }
            },
        );
    }

    fn close_chat(&self) {
        self.cache_open();
        self.loaded_open.set(false);
        self.leave_edit();
        self.leave_reply();
        self.leave_draft();
        self.open.replace(None);
        // A message that was looked for in it is not looked for when it is opened again.
        self.seek.replace(None);
        self.conversation.replace(Conversation::default());
        self.opened.set(self.opened.get() + 1);
        self.reader.clear();
        self.reader_stack.set_visible_child_name("empty");
    }

    /// Opens the chat a new draft was just saved for (from the New message dialog).
    pub fn drafted_new(self: &Rc<Self>, messenger: Messenger, saved: Draft, fallback_who: &str) {
        let key = Key {
            messenger,
            account: saved.account.clone(),
            id: saved.chat.clone(),
        };
        let label = if saved.name.trim().is_empty() {
            fallback_who.to_string()
        } else {
            saved.name.clone()
        };
        self.inbox.borrow_mut().keep_draft(&key, saved);
        self.drafts_stale.borrow_mut().insert(messenger, self.listings.get());
        self.rebuild_rows();
        self.reveal(&key);
        self.show_draft();
        self.shell.toast(&omui::tr!("Draft saved for {}", label));
        self.refresh_drafts_soon(messenger);
    }

    /// Opens the chat a new message was just sent to (`sent`, from `account` of `messenger`: empty where its tool
    /// chose), once its tool lists it.
    pub fn sent_to_new(self: &Rc<Self>, messenger: Messenger, account: &str, sent: &Sent) {
        self.warn(sent);
        self.set_view(View::Inbox);
        if sent.chat.is_empty() {
            if let Some(tool) = self.tool(messenger) {
                self.refresh_one(tool);
            }
            return;
        }
        let key = Key {
            messenger,
            account: account.to_string(),
            id: sent.chat.clone(),
        };
        let found = self.inbox.borrow().find(messenger, account, &sent.chat);
        match found {
            // Listed already: shown at once, and listed again for its newest message.
            Some(key) if self.reveal(&key) => self.refresh_soon(messenger),
            _ => self.want(key),
        }
    }
}

/// Reads a bar status file (`<messenger>.json`) and strips its heartbeat `at` timestamp so callers can compare
/// whether the actual unread/waiting content changed.
fn bar_payload(path: &std::path::Path) -> Option<String> {
    let text = std::fs::read_to_string(path).ok()?;
    let mut line = serde_json::from_str::<serde_json::Value>(&text).ok()?;
    if let Some(object) = line.as_object_mut() {
        object.remove("at");
    }
    Some(line.to_string())
}

/// Current wall clock in unix milliseconds, for checking message edit windows.
fn now_ms() -> i64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0)
}

/// The reactions a picker offers: the messenger's own first ones. Telegram has no 😂 or 😮 among its reactions.
fn quick_reactions(messenger: Messenger) -> &'static [&'static str] {
    match messenger {
        Messenger::Telegram => &["👍", "❤️", "🔥", "🤣", "😢", "🙏"],
        Messenger::WhatsApp | Messenger::Signal | Messenger::GoogleMessages | Messenger::IMessage => {
            &["👍", "❤️", "😂", "😮", "😢", "🙏"]
        }
    }
}

/// A tool's error as the window shows it: in the tool's words, or ours where it is too old.
fn said(error: &tools::Error) -> String {
    match error {
        tools::Error::Old(messenger) => omui::tr!("{} is too old for this window", messenger.tool()),
        other => other.to_string(),
    }
}

fn view_title(view: View) -> String {
    match view {
        View::Screener => tr("Screener"),
        View::Unread => tr("Unread"),
        View::Inbox => tr("Inbox"),
        View::Drafts => tr("Drafts"),
        View::Only(messenger) => messenger.name().to_string(),
    }
}

fn view_icon(view: View) -> &'static str {
    match view {
        View::Screener => name::USERS,
        View::Unread => name::CIRCLE,
        View::Inbox => name::CHAT,
        View::Drafts => name::EDIT,
        View::Only(Messenger::WhatsApp) => name::PHONE,
        View::Only(Messenger::Telegram) => name::FORWARD,
        View::Only(Messenger::Signal) => name::LOCK,
        View::Only(Messenger::GoogleMessages) => name::MAIL,
        View::Only(Messenger::IMessage) => name::MAIL,
    }
}

/// What the window shows in place of the chats when no tool is installed.
fn setup_page(anchor: &impl IsA<gtk::Widget>) -> gtk::Widget {
    let page = empty_state(
        "No messenger is set up",
        "Messages shows what wacli (WhatsApp), tgcli (Telegram) and sigcli (Signal) save.\n\nInstall at least one of them, link your account from Accounts in the sidebar, then open Messages again.",
        anchor,
    );
    page.set_hexpand(true);
    page
}

/// A page that says something is not there, in the language of the moment. The words are the callers' literals,
/// which the catalog check reads there. Anchored to `anchor` (not `page.widget`) so the listener does not form a
/// reference cycle with `page`.
fn empty_state(title: &'static str, description: &'static str, anchor: &impl IsA<gtk::Widget>) -> gtk::Widget {
    let page = Rc::new(omui::EmptyState::new(Some(name::CHAT), "", None));
    let write = {
        let page = page.clone();
        move || {
            page.set_title(&omui::i18n::translate(title));
            page.set_description(&omui::i18n::translate(description));
        }
    };
    write();
    omui::i18n::on_change(anchor, write);
    page.widget.clone().upcast()
}

/// Has a click on `button` do `action`, for as long as the window is there.
fn on_click(ui: &Rc<Ui>, button: &gtk::Button, action: fn(&Rc<Ui>)) {
    let weak = Rc::downgrade(ui);
    button.connect_clicked(move |_| {
        if let Some(ui) = weak.upgrade() {
            action(&ui);
        }
    });
}
