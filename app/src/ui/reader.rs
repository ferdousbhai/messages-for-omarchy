//! The open conversation: who it is with, its messages oldest first, and the box a reply is written in. A chat that
//! waits in the Screener has a line across the top asking for the yes or no.

use gtk::{gdk, gio, glib, pango, prelude::*};
use omui::icons::name;
use omui::tr;
use std::cell::{Cell, RefCell};
use std::collections::{HashMap, VecDeque};
use std::path::Path;
use std::rc::{Rc, Weak};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Condvar, Mutex};
use std::time::Duration;

use super::Ui;
use crate::format::{
    Attachment, attachment, clock_of, day_label, day_number, day_number_ms, one_line, placeholder, played,
    quote_sender, quote_snippet,
};
use crate::model::{Conversation, can_edit, can_reply};
use crate::tools::{Chat, Draft, Message, Reaction, Screen};

/// The longest side of a picture shown in a conversation, in pixels; the file itself opens at a click.
const PICTURE: i32 = 320;
/// Maximum decoded picture thumbnails retained across chat switches (~15-25 MB worst case).
const MAX_CACHED_PICTURES: usize = 96;
/// Number of dedicated background threads decoding thumbnails so photos never starve tool commands on GLib's pool.
const THUMB_WORKERS: usize = 2;
/// How far the arrow keys and Page Up and Down move a recording, in microseconds, which GTK counts a stream in.
const SEEK_STEP: f64 = 5_000_000.0;
const SEEK_PAGE: f64 = 30_000_000.0;
/// How long a stopped stream stays alive before dropping so GStreamer's `GstPlay` worker finishes pausing and goes
/// idle first: in GStreamer 1.28.9, dropping `GtkGstMediaFile` while `GstPlay` is still posting state-change messages
/// can dispose `GstPlay` on its own worker thread and crash `gst_play_main`.
const RETIRE_DELAY: Duration = Duration::from_millis(250);
/// Upper bound on retired streams awaiting teardown, bounding memory and open descriptors under rapid chat switching.
const MAX_RETIRED: usize = 8;

/// Anchor widget and its viewport-relative Y offset while earlier messages settle above it.
type ScrollAnchor = Rc<RefCell<Option<(glib::WeakRef<gtk::Widget>, f64)>>>;

pub struct Reader {
    pub widget: gtk::Box,
    who: gtk::Label,
    place: gtk::Label,
    menu: gtk::MenuButton,
    /// What can be done to the chat (archive, block, report, delete), each an action of the `chat` group that is
    /// hidden from the menu where it does not apply.
    actions: gio::SimpleActionGroup,
    screening: gtk::Box,
    asking: gtk::Label,
    yes: gtk::Button,
    no: gtk::Button,
    block: gtk::Button,
    /// The box an answer is written in.
    composer: gtk::Box,
    earlier: gtk::Button,
    messages: gtk::Box,
    scroller: gtk::ScrolledWindow,
    text: gtk::TextView,
    save_draft: gtk::Button,
    send: gtk::Button,
    attach: gtk::Button,
    /// The line over the message box that says it holds a draft, with the button that deletes it.
    drafting: gtk::Box,
    draft_mark: gtk::Label,
    discard: gtk::Button,
    /// The line over the message box shown while editing a sent message, with Cancel.
    editing_bar: gtk::Box,
    cancel_edit: gtk::Button,
    /// The line over the message box shown while replying to (quoting) a message, with Cancel.
    replying_bar: gtk::Box,
    reply_mark: gtk::Label,
    cancel_reply: gtk::Button,
    /// The box is being written by the window, not typed in.
    writing: Cell<bool>,
    /// How many sends are in flight; whether the box holds a draft, can save one, holds an edit, or quotes a message.
    busy: Cell<usize>,
    drafted: Cell<bool>,
    can_save_draft: Cell<bool>,
    editing: Cell<bool>,
    replying: Cell<bool>,
    /// Whether the newest message stays in view as the conversation grows.
    stick: Rc<Cell<bool>>,
    /// True while our own scroll logic is updating `vadjustment` so `value-changed` does not treat it as user input.
    programmatic: Rc<Cell<bool>>,
    /// The last value set programmatically, used to recognise GTK's trailing `value-changed` after `changed`.
    expected_value: Rc<Cell<Option<f64>>>,
    /// Anchor widget and its viewport-relative Y offset while earlier messages settle above it.
    anchor: ScrollAnchor,
    /// The column wrapping `earlier` and `messages`, used to compute widget bounds for scroll anchoring.
    column: gtk::Box,
    /// The messages as they are drawn, in order.
    drawn: RefCell<Vec<Drawn>>,
    /// Decoded picture thumbnails retained across chat switches (bounded LRU).
    pictures: RefCell<PictureCache>,
    /// The pictures being scaled for the currently open chat, with the widgets waiting for each.
    scaling: RefCell<HashMap<String, Vec<glib::WeakRef<gtk::Picture>>>>,
    /// Dedicated cancellable thumbnail decoder pool.
    thumbs: ThumbnailPool,
    /// The recording that plays, or the last that did: starting another pauses it.
    playing: Rc<RefCell<Option<gtk::MediaFile>>>,
    /// Stopped streams waiting briefly for GStreamer's `GstPlay` thread to settle before teardown.
    retired: Rc<RetiredMedia>,
}

/// One message as the conversation draws it.
struct Drawn {
    message: Message,
    /// Its day's number ([`day`]).
    day: i64,
    /// Whether this bubble was drawn with an edit button.
    editable: bool,
    /// Whether this bubble was drawn with the reply and react buttons.
    replyable: bool,
    /// The top-level child appended to `messages` (either the bubble itself or a `.message-row` wrapping it).
    row: gtk::Widget,
    /// The `.bubble` widget itself (or the system label), which `.found` highlights.
    bubble: gtk::Widget,
    /// The line with its day's date, before the first message of each day.
    line: Option<gtk::Widget>,
}

impl Reader {
    pub fn new() -> Self {
        let widget = gtk::Box::new(gtk::Orientation::Vertical, 0);
        let bar = gtk::Box::new(gtk::Orientation::Horizontal, 10);
        bar.add_css_class("toolbar");
        bar.add_css_class("reader-bar");
        let who = gtk::Label::builder()
            .xalign(0.0)
            .ellipsize(pango::EllipsizeMode::End)
            .use_markup(false)
            .build();
        who.add_css_class("who");
        bar.append(&who);
        let place = gtk::Label::builder()
            .xalign(0.0)
            .hexpand(true)
            .ellipsize(pango::EllipsizeMode::End)
            .use_markup(false)
            .build();
        place.add_css_class("where");
        bar.append(&place);
        let actions = gio::SimpleActionGroup::new();
        for action in CHAT_ACTIONS {
            actions.add_action(&gio::SimpleAction::new(action, None));
        }
        widget.insert_action_group("chat", Some(&actions));
        let menu = omui::icon_menu_button(name::MORE, "", &gio::Menu::new());
        menu.set_valign(gtk::Align::Center);
        omui::i18n::bind(&menu, |menu| {
            menu.set_menu_model(Some(&chat_menu()));
            menu.set_tooltip_text(Some(&tr("Chat menu")));
            menu.update_property(&[gtk::accessible::Property::Label(&tr("Chat menu"))]);
        });
        bar.append(&menu);
        widget.append(&bar);

        let screening = gtk::Box::new(gtk::Orientation::Horizontal, 8);
        screening.add_css_class("screening");
        screening.set_visible(false);
        let asking = gtk::Label::builder()
            .xalign(0.0)
            .hexpand(true)
            .wrap(true)
            .use_markup(false)
            .build();
        screening.append(&asking);
        let yes = gtk::Button::new();
        omui::i18n::bind_label(&yes, "Let in");
        omui::i18n::bind_tooltip(&yes, "A chat like any other from now on (y)");
        yes.add_css_class("suggested-action");
        let no = gtk::Button::new();
        omui::i18n::bind_label(&no, "Refuse");
        omui::i18n::bind_tooltip(&no, "Hide this chat here for good (n)");
        let block = gtk::Button::new();
        omui::i18n::bind_label(&block, "Block…");
        omui::i18n::bind_tooltip(&block, "Refuse, and block them on the messenger too");
        block.add_css_class("destructive-action");
        for button in [&yes, &no, &block] {
            button.set_valign(gtk::Align::Center);
            screening.append(button);
        }
        widget.append(&screening);

        let column = gtk::Box::new(gtk::Orientation::Vertical, 4);
        column.add_css_class("conversation");
        let earlier = gtk::Button::builder()
            .halign(gtk::Align::Center)
            .css_classes(["flat"])
            .visible(false)
            .build();
        omui::i18n::bind_label(&earlier, "Earlier messages");
        column.append(&earlier);
        let messages = gtk::Box::new(gtk::Orientation::Vertical, 4);
        messages.set_valign(gtk::Align::End);
        messages.set_vexpand(true);
        column.append(&messages);
        let scroller = gtk::ScrolledWindow::builder()
            .child(&column)
            .vexpand(true)
            .hexpand(true)
            .hscrollbar_policy(gtk::PolicyType::Never)
            .build();
        widget.append(&scroller);

        let drafting = gtk::Box::new(gtk::Orientation::Horizontal, 8);
        drafting.add_css_class("drafting");
        drafting.set_visible(false);
        let draft_mark = gtk::Label::builder()
            .xalign(0.0)
            .hexpand(true)
            .ellipsize(pango::EllipsizeMode::End)
            .use_markup(false)
            .build();
        drafting.append(&draft_mark);
        let discard = gtk::Button::builder().css_classes(["flat"]).build();
        omui::i18n::bind_label(&discard, "Discard");
        drafting.append(&discard);
        widget.append(&drafting);

        let editing_bar = gtk::Box::new(gtk::Orientation::Horizontal, 8);
        editing_bar.add_css_class("drafting");
        editing_bar.set_visible(false);
        let editing_mark = gtk::Label::builder().xalign(0.0).hexpand(true).build();
        omui::i18n::bind_label(&editing_mark, "Editing");
        editing_bar.append(&editing_mark);
        let cancel_edit = gtk::Button::builder().css_classes(["flat"]).build();
        omui::i18n::bind_label(&cancel_edit, "Cancel");
        editing_bar.append(&cancel_edit);
        widget.append(&editing_bar);

        let replying_bar = gtk::Box::new(gtk::Orientation::Horizontal, 8);
        replying_bar.add_css_class("drafting");
        replying_bar.set_visible(false);
        let reply_icon = omui::icon(name::REPLY);
        reply_icon.set_valign(gtk::Align::Center);
        replying_bar.append(&reply_icon);
        let reply_mark = gtk::Label::builder()
            .xalign(0.0)
            .hexpand(true)
            .ellipsize(pango::EllipsizeMode::End)
            .use_markup(false)
            .build();
        replying_bar.append(&reply_mark);
        let cancel_reply = gtk::Button::builder().css_classes(["flat"]).build();
        omui::i18n::bind_label(&cancel_reply, "Cancel");
        replying_bar.append(&cancel_reply);
        widget.append(&replying_bar);

        let composer = gtk::Box::new(gtk::Orientation::Horizontal, 8);
        composer.add_css_class("composer");
        let attach = omui::icon_button(name::ATTACH, "");
        omui::i18n::bind_tooltip(&attach, "Send a file (Ctrl+O)");
        attach.set_valign(gtk::Align::End);
        composer.append(&attach);
        let text = gtk::TextView::builder()
            .wrap_mode(gtk::WrapMode::WordChar)
            .accepts_tab(false)
            .build();
        omui::i18n::bind(&text, |text| {
            text.update_property(&[gtk::accessible::Property::Label(&tr("Message"))]);
        });
        let field = gtk::ScrolledWindow::builder()
            .child(&text)
            .hexpand(true)
            .hscrollbar_policy(gtk::PolicyType::Never)
            .propagate_natural_height(true)
            .max_content_height(220)
            .build();
        field.add_css_class("field");
        composer.append(&field);
        let save_draft = gtk::Button::builder()
            .css_classes(["flat"])
            .valign(gtk::Align::End)
            .visible(false)
            .build();
        omui::i18n::bind_label(&save_draft, "Save draft");
        omui::i18n::bind_tooltip(&save_draft, "Save draft (Ctrl+S)");
        composer.append(&save_draft);
        let send = gtk::Button::with_label(&tr("Send"));
        send.add_css_class("suggested-action");
        send.set_valign(gtk::Align::End);
        composer.append(&send);
        widget.append(&composer);

        // The view follows the newest message until it is scrolled away from, and keeps its anchor widget rock-solid
        // across multi-pass text wrapping and async thumbnail loads when older messages are prepended above it.
        let stick = Rc::new(Cell::new(true));
        let programmatic = Rc::new(Cell::new(false));
        let expected_value: Rc<Cell<Option<f64>>> = Rc::default();
        let anchor: ScrollAnchor = Rc::default();
        let adjustment = scroller.vadjustment();
        adjustment.connect_value_changed({
            let (stick, programmatic, expected_value, anchor) = (
                stick.clone(),
                programmatic.clone(),
                expected_value.clone(),
                anchor.clone(),
            );
            move |a| {
                if programmatic.get() {
                    return;
                }
                if expected_value.get().is_some_and(|exp| (a.value() - exp).abs() < 1.0) {
                    return;
                }
                expected_value.set(None);
                anchor.borrow_mut().take();
                stick.set(a.value() >= a.upper() - a.page_size() - 48.0);
            }
        });
        adjustment.connect_changed({
            let (stick, programmatic, expected_value, anchor, column) = (
                stick.clone(),
                programmatic.clone(),
                expected_value.clone(),
                anchor.clone(),
                column.clone(),
            );
            move |a| {
                let target = if let Some((weak_widget, viewport_y)) = anchor.borrow().as_ref() {
                    weak_widget
                        .upgrade()
                        .and_then(|w| w.compute_bounds(&column))
                        .map(|bounds| {
                            let max = (a.upper() - a.page_size()).max(a.lower());
                            (f64::from(bounds.y()) - *viewport_y).clamp(a.lower(), max)
                        })
                } else if stick.get() {
                    Some((a.upper() - a.page_size()).max(a.lower()))
                } else {
                    None
                };
                if let Some(target) = target {
                    set_adjustment(a, target, &programmatic, &expected_value);
                }
            }
        });

        Self {
            widget,
            who,
            place,
            menu,
            actions,
            screening,
            asking,
            yes,
            no,
            block,
            composer,
            earlier,
            messages,
            scroller,
            text,
            save_draft,
            send,
            attach,
            drafting,
            draft_mark,
            discard,
            editing_bar,
            cancel_edit,
            replying_bar,
            reply_mark,
            cancel_reply,
            writing: Cell::new(false),
            busy: Cell::new(0),
            drafted: Cell::new(false),
            can_save_draft: Cell::new(false),
            editing: Cell::new(false),
            replying: Cell::new(false),
            stick,
            programmatic,
            expected_value,
            anchor,
            column,
            drawn: RefCell::default(),
            pictures: RefCell::default(),
            scaling: RefCell::default(),
            thumbs: ThumbnailPool::new(),
            playing: Rc::default(),
            retired: Rc::default(),
        }
    }

    /// Writes the bar for the chat that is open, as the inbox has it now.
    pub fn show_chat(&self, ui: &Ui) {
        let Some(key) = ui.open.borrow().clone() else { return };
        let inbox = ui.inbox.borrow();
        let Some(chat) = inbox.get(&key) else { return };
        let name = one_line(&chat.name);
        if self.who.label().as_str() != name {
            self.who.set_label(&name);
        }
        let place = format!("{} · {}", chat.messenger.name(), one_line(&chat.account));
        if self.place.label().as_str() != place {
            self.place.set_label(&place);
        }
        if self.composer.is_visible() == chat.read_only {
            self.composer.set_visible(!chat.read_only);
        }
        let saved = inbox.is_saved(&key);
        let waiting = saved && chat.screen == Screen::Waiting;
        if self.screening.is_visible() != waiting {
            self.screening.set_visible(waiting);
        }
        if waiting {
            let asking = if chat.group {
                omui::tr!("You were added to {}. Let it in?", name)
            } else {
                omui::tr!("{} isn't someone you know. Let them in?", name)
            };
            if self.asking.label().as_str() != asking {
                self.asking.set_label(&asking);
            }
            // A group has nobody to block, and an iPhone lets nobody here do it.
            let blockable = !chat.group && chat.messenger.removes();
            if self.block.is_visible() != blockable {
                self.block.set_visible(blockable);
            }
        }
        let archivable = saved && chat.messenger.archives();
        self.enable("archive", archivable && chat.screen == Screen::In && !chat.archived);
        self.enable("unarchive", archivable && chat.archived);
        let removable = saved && chat.messenger.removes();
        self.enable("block", removable && !chat.group && chat.screen != Screen::Out);
        self.enable("spam", removable);
        self.enable("delete", removable);
        let menu = archivable || removable;
        if self.menu.is_visible() != menu {
            self.menu.set_visible(menu);
        }
    }

    fn enable(&self, action: &str, enabled: bool) {
        if let Some(action) = self.actions.lookup_action(action).and_downcast::<gio::SimpleAction>()
            && action.is_enabled() != enabled
        {
            action.set_enabled(enabled);
        }
    }

    /// Clears the drawn conversation widgets, pending thumbnail decodes and active playback when switching or closing
    /// chats, keeping the bounded decoded-thumbnail cache warm for instant return.
    pub fn clear(&self) {
        self.forget();
        omui::clear(&self.messages);
        self.earlier.set_sensitive(true);
        self.scaling.borrow_mut().clear();
        self.thumbs.cancel_pending();
        self.anchor.borrow_mut().take();
        self.expected_value.set(None);
        if let Some(media) = self.playing.take() {
            self.retired.retire(media);
        }
    }

    /// Releases cached textures and stops thumbnail workers when the window closes.
    pub fn shutdown(&self) {
        self.clear();
        self.pictures.borrow_mut().clear();
        self.thumbs.shutdown();
    }

    /// Shows that another chat's messages are on their way.
    pub fn show_loading(&self) {
        self.clear();
        self.earlier.set_visible(false);
        let loading = gtk::Label::new(Some(&tr("Loading…")));
        loading.add_css_class("status-line");
        self.messages.append(&loading);
        self.stick.set(true);
    }

    /// Shows the empty conversation state for an unsaved draft-only recipient.
    pub fn show_new_draft_chat(&self) {
        self.clear();
        self.earlier.set_visible(false);
        let line = gtk::Label::new(Some(&tr("New conversation")));
        line.add_css_class("status-line");
        self.messages.append(&line);
        self.stick.set(true);
    }

    pub fn set_earlier_busy(&self, busy: bool) {
        self.earlier.set_sensitive(!busy);
    }

    pub fn composed(&self) -> String {
        let buffer = self.text.buffer();
        buffer.text(&buffer.start_iter(), &buffer.end_iter(), false).to_string()
    }

    /// Writes the message box. Nobody typed this: [`typing`](Self::typing) is false meanwhile.
    pub fn set_composed(&self, text: &str) {
        self.writing.set(true);
        self.text.buffer().set_text(text);
        self.writing.set(false);
    }

    pub fn cursor_to_end(&self) {
        let buffer = self.text.buffer();
        let end = buffer.end_iter();
        buffer.place_cursor(&end);
    }

    /// Whether a change to the message box is the keyboard's, and not the window writing it.
    pub fn typing(&self) -> bool {
        !self.writing.get()
    }

    pub fn is_busy(&self) -> bool {
        self.busy.get() > 0
    }

    fn update_composer(&self) {
        let busy = self.is_busy();
        let editing = self.editing.get();
        let drafted = self.drafted.get();
        let replying = self.replying.get();
        let can_save = self.can_save_draft.get();
        self.editing_bar.set_visible(editing);
        self.drafting.set_visible(!editing && drafted);
        self.replying_bar.set_visible(!editing && replying);
        omui::set_class(&self.composer, "drafted", editing || drafted || replying);
        self.save_draft.set_visible(!editing && can_save);
        self.save_draft.set_sensitive(!busy);
        self.send.set_sensitive(!busy);
        self.attach.set_sensitive(!busy && !drafted && !editing);
        self.discard.set_sensitive(!busy);
        self.cancel_edit.set_sensitive(!busy);
        self.cancel_reply.set_sensitive(!busy);
        if editing {
            self.send.set_label(&tr("Save"));
        } else {
            self.send.set_label(&tr("Send"));
        }
    }

    pub fn set_can_save_draft(&self, can: bool) {
        if self.can_save_draft.replace(can) != can {
            self.update_composer();
        }
    }

    pub fn set_sending(&self, sending: bool) {
        let count = if sending {
            self.busy.get() + 1
        } else {
            self.busy.get().saturating_sub(1)
        };
        self.busy.set(count);
        self.update_composer();
    }

    /// Marks the message box as holding a draft, or as not: the line over it says so, and what file the draft
    /// sends. A draft is sent or discarded as it is, so no other file is attached meanwhile.
    pub fn set_draft(&self, draft: Option<&Draft>) {
        self.drafted.set(draft.is_some());
        if let Some(draft) = draft {
            self.draft_mark.set_label(&crate::format::draft_mark(draft));
        }
        self.update_composer();
    }

    /// Marks the message box as editing `message_id`, or as back to normal composing, and highlights that message's
    /// row in the conversation.
    pub fn set_editing(&self, message_id: Option<&str>) {
        self.editing.set(message_id.is_some());
        self.update_composer();
        for one in self.drawn.borrow().iter() {
            let active = message_id.is_some_and(|id| one.message.id == id);
            omui::set_class(&one.row, "editing", active);
        }
    }

    /// Marks the message box as replying to (quoting) `target` (`(message_id, label)`), or clears it, and highlights
    /// that message's row in the conversation when drawn.
    pub fn set_replying(&self, target: Option<(&str, &str)>) {
        self.replying.set(target.is_some());
        if let Some((_, label)) = target {
            self.reply_mark.set_label(label);
        }
        self.update_composer();
        for one in self.drawn.borrow().iter() {
            let active = target.is_some_and(|(id, _)| one.message.id == id);
            omui::set_class(&one.row, "replying", active);
        }
    }

    pub fn focus_composer(&self) {
        if self.widget.is_mapped() {
            self.text.grab_focus();
        }
    }

    /// Brings one message that is drawn into view, in the middle of it where there is room, and marks it: the one the
    /// window was asked to show. The view no longer follows the newest message then, until it is scrolled back there.
    pub fn scroll_to(&self, message: &Message) {
        let drawn = self.drawn.borrow();
        for one in drawn.iter() {
            one.bubble.remove_css_class("found");
        }
        let Some(one) = drawn
            .iter()
            .find(|one| one.message.id == message.id && one.message.at == message.at)
        else {
            return;
        };
        one.bubble.add_css_class("found");
        let bubble = one.bubble.clone();
        drop(drawn);
        self.center(bubble, || {});
    }

    /// Brings a message's bubble into view, if it is drawn, and hands it to `then` once it is there.
    pub fn with_bubble(&self, message: &Message, then: impl FnOnce(gtk::Widget) + 'static) {
        let bubble = self
            .drawn
            .borrow()
            .iter()
            .find(|d| crate::model::same_message(&d.message, message))
            .map(|d| d.bubble.clone());
        let Some(bubble) = bubble else { return };
        let height = self.scroller.height() as f32;
        let shown = bubble
            .compute_bounds(&self.scroller)
            .is_some_and(|b| b.y() >= 0.0 && b.y() + b.height() <= height);
        if shown {
            then(bubble);
        } else {
            self.center(bubble.clone(), move || then(bubble));
        }
    }

    /// Scrolls the conversation so that `bubble` stands in its middle (or as near as its ends let it), then runs
    /// `then`.
    fn center(&self, bubble: gtk::Widget, then: impl FnOnce() + 'static) {
        self.stick.set(false);
        self.anchor.borrow_mut().take();
        let (column, adjustment) = (self.column.clone(), self.scroller.vadjustment());
        let then = Cell::new(Some(then));
        let (programmatic, expected_value, stick) = (
            self.programmatic.clone(),
            self.expected_value.clone(),
            self.stick.clone(),
        );
        // Where the message is drawn is known once it was laid out, which a frame does after its tick: the place is
        // read on the frames after this one, twice, since what wraps is laid out again at its width.
        let frames = Cell::new(0);
        self.scroller.add_tick_callback(move |_, _| {
            frames.set(frames.get() + 1);
            if frames.get() < 2 {
                return glib::ControlFlow::Continue;
            }
            if let Some(bounds) = bubble.compute_bounds(&column) {
                let middle = f64::from(bounds.y() + bounds.height() / 2.0);
                let last = (adjustment.upper() - adjustment.page_size()).max(adjustment.lower());
                let target = (middle - adjustment.page_size() / 2.0).clamp(adjustment.lower(), last);
                set_adjustment(&adjustment, target, &programmatic, &expected_value);
                stick.set(false);
            }
            if frames.get() < 3 {
                glib::ControlFlow::Continue
            } else {
                if let Some(then) = then.take() {
                    then();
                }
                glib::ControlFlow::Break
            }
        });
    }

    /// Has the next [`render`](Self::render) draw every message anew: after a switch of language, whose words its
    /// dates and placeholders are in.
    pub fn forget(&self) {
        self.drawn.borrow_mut().clear();
    }

    /// Draws the conversation's messages: where those drawn are still there in a row, only what came before and
    /// after them (an earlier page, a new message) is drawn, and a message that changed. `to_end` brings the newest
    /// into view; otherwise the view stays on what it showed.
    pub fn render(&self, ui: &Rc<Ui>, conversation: &Conversation, chat: Option<&Chat>, to_end: bool) {
        let adjustment = self.scroller.vadjustment();
        if to_end {
            self.anchor.borrow_mut().take();
            self.stick.set(true);
            let bottom = (adjustment.upper() - adjustment.page_size()).max(adjustment.lower());
            set_adjustment(&adjustment, bottom, &self.programmatic, &self.expected_value);
        }
        let now_ms = super::now_ms();
        let now = glib::DateTime::now_local().ok();
        let edit_label = tr("Edit");
        let reply_label = tr("Reply");
        let group = chat.is_some_and(|c| c.group);
        let editable = |m: &Message| chat.is_some_and(|c| can_edit(c, m, now_ms));
        let replyable = |m: &Message| chat.is_some_and(|c| can_reply(c, m));
        let editing_id = ui.editing_id();
        let replying_id = ui.replying_id();
        let messages = conversation.messages();
        let show_earlier = !conversation.complete && !messages.is_empty();
        if self.earlier.is_visible() != show_earlier {
            self.earlier.set_visible(show_earlier);
        }
        let mut drawn = self.drawn.borrow_mut();
        let first = drawn.first().map(|d| &d.message);
        let at = first.and_then(|first| messages.iter().position(|m| crate::model::same_message(first, m)));
        let in_a_row = at.filter(|&at| {
            messages.len() >= at + drawn.len()
                && drawn.iter().zip(&messages[at..]).all(|(d, m)| {
                    crate::model::same_message(&d.message, m) && (d.message.at == m.at || d.day == day_number_ms(m.at))
                })
        });
        let Some(at) = in_a_row else {
            self.anchor.borrow_mut().take();
            drawn.clear();
            omui::clear(&self.messages);
            if messages.is_empty() {
                let none = gtk::Label::new(Some(&tr("No messages are saved for this chat.")));
                none.add_css_class("status-line");
                self.messages.append(&none);
                return;
            }
            let mut last_day = 0;
            for message in messages {
                let can = editable(message);
                let can_rep = replyable(message);
                let one = self.draw(
                    ui,
                    message,
                    group,
                    can,
                    can_rep,
                    editing_id.as_deref(),
                    replying_id.as_deref(),
                    last_day,
                    now.as_ref(),
                    &edit_label,
                    &reply_label,
                );
                last_day = one.day;
                if let Some(line) = &one.line {
                    self.messages.append(line);
                }
                self.messages.append(&one.row);
                drawn.push(one);
            }
            return;
        };
        // A message that changed (an edit, a delete, or leaving its edit window) is drawn again in its place.
        let count = drawn.len();
        for (one, message) in drawn.iter_mut().zip(&messages[at..at + count]) {
            let can = editable(message);
            let can_rep = replyable(message);
            if one.message != *message || one.editable != can || one.replyable != can_rep {
                let when = glib::DateTime::from_unix_local(message.at.div_euclid(1000)).ok();
                let (row, bubble) = self.bubble(
                    ui,
                    message,
                    group,
                    can,
                    can_rep,
                    editing_id.as_deref(),
                    replying_id.as_deref(),
                    when.as_ref(),
                    &edit_label,
                    &reply_label,
                );
                self.messages.insert_child_after(&row, Some(&one.row));
                self.messages.remove(&one.row);
                one.row = row;
                one.bubble = bubble;
                one.editable = can;
                one.replyable = can_rep;
                one.message = message.clone();
            }
        }
        // Earlier messages go above, in order; anchor to the first existing row so multi-pass wrapping and late
        // thumbnail loads above it never shift what the reader is looking at.
        if at > 0 {
            if !to_end
                && !self.stick.get()
                && let Some(first_existing) = drawn.first()
            {
                let target_widget = first_existing.row.clone();
                if let Some(bounds) = target_widget.compute_bounds(&self.column) {
                    let viewport_y = f64::from(bounds.y()) - adjustment.value();
                    self.anchor.replace(Some((target_widget.downgrade(), viewport_y)));
                }
            }
            let mut before: Vec<Drawn> = Vec::with_capacity(at);
            let mut last_day = 0;
            let mut after: Option<gtk::Widget> = None;
            for message in &messages[..at] {
                let can = editable(message);
                let can_rep = replyable(message);
                let one = self.draw(
                    ui,
                    message,
                    group,
                    can,
                    can_rep,
                    editing_id.as_deref(),
                    replying_id.as_deref(),
                    last_day,
                    now.as_ref(),
                    &edit_label,
                    &reply_label,
                );
                last_day = one.day;
                for widget in one.line.iter().chain([&one.row]) {
                    self.messages.insert_child_after(widget, after.as_ref());
                    after = Some(widget.clone());
                }
                before.push(one);
            }
            if let Some(first) = drawn.first_mut()
                && first.day == last_day
                && let Some(line) = first.line.take()
            {
                self.messages.remove(&line);
            }
            drawn.splice(0..0, before);
        }
        // Newer ones go below.
        let mut last_day = drawn.last().map(|d| d.day).unwrap_or(0);
        for message in &messages[at + count..] {
            let can = editable(message);
            let can_rep = replyable(message);
            let one = self.draw(
                ui,
                message,
                group,
                can,
                can_rep,
                editing_id.as_deref(),
                replying_id.as_deref(),
                last_day,
                now.as_ref(),
                &edit_label,
                &reply_label,
            );
            last_day = one.day;
            if let Some(line) = &one.line {
                self.messages.append(line);
            }
            self.messages.append(&one.row);
            drawn.push(one);
        }
    }

    /// A message's bubble, after a line with its day's date where the message before it (of `last_day`) is of
    /// another day.
    #[allow(clippy::too_many_arguments)]
    fn draw(
        &self,
        ui: &Rc<Ui>,
        message: &Message,
        group: bool,
        editable: bool,
        replyable: bool,
        editing_id: Option<&str>,
        replying_id: Option<&str>,
        last_day: i64,
        now: Option<&glib::DateTime>,
        edit_label: &str,
        reply_label: &str,
    ) -> Drawn {
        let when = glib::DateTime::from_unix_local(message.at.div_euclid(1000)).ok();
        let number = when.as_ref().map(day_number).unwrap_or(0);
        let line = (number != last_day).then(|| {
            let text = when.as_ref().map(|when| day_label(when, now)).unwrap_or_default();
            let line = gtk::Label::builder()
                .label(&text)
                .use_markup(false)
                .halign(gtk::Align::Center)
                .build();
            line.add_css_class("day");
            line.upcast()
        });
        let (row, bubble) = self.bubble(
            ui,
            message,
            group,
            editable,
            replyable,
            editing_id,
            replying_id,
            when.as_ref(),
            edit_label,
            reply_label,
        );
        Drawn {
            message: message.clone(),
            day: number,
            editable,
            replyable,
            row,
            bubble,
            line,
        }
    }

    #[allow(clippy::too_many_arguments)]
    fn bubble(
        &self,
        ui: &Rc<Ui>,
        message: &Message,
        group: bool,
        editable: bool,
        replyable: bool,
        editing_id: Option<&str>,
        replying_id: Option<&str>,
        when: Option<&glib::DateTime>,
        edit_label: &str,
        reply_label: &str,
    ) -> (gtk::Widget, gtk::Widget) {
        if message.kind == "system" {
            let line = gtk::Label::builder()
                .label(&message.text)
                .use_markup(false)
                .wrap(true)
                .wrap_mode(pango::WrapMode::WordChar)
                .justify(gtk::Justification::Center)
                .halign(gtk::Align::Center)
                .build();
            line.add_css_class("system-line");
            let widget: gtk::Widget = line.upcast();
            return (widget.clone(), widget);
        }
        let bubble = gtk::Box::new(gtk::Orientation::Vertical, 2);
        bubble.add_css_class("bubble");
        bubble.set_halign(if message.from_me {
            gtk::Align::End
        } else {
            gtk::Align::Start
        });
        if message.from_me {
            bubble.add_css_class("mine");
        } else if group && !message.from.is_empty() {
            let from = gtk::Label::builder()
                .label(one_line(&message.from))
                .xalign(0.0)
                .use_markup(false)
                .build();
            from.add_css_class("from");
            bubble.append(&from);
        }
        if message.kind != "delete"
            && let Some(quote) = &message.quote
        {
            let qbox = gtk::Box::new(gtk::Orientation::Vertical, 1);
            let sender = quote_sender(quote);
            if !sender.is_empty() {
                let who = gtk::Label::builder()
                    .label(&sender)
                    .xalign(0.0)
                    .ellipsize(pango::EllipsizeMode::End)
                    .max_width_chars(44)
                    .use_markup(false)
                    .build();
                who.add_css_class("quote-from");
                qbox.append(&who);
            }
            let snippet_text = quote_snippet(quote);
            let snippet = gtk::Label::builder()
                .label(&snippet_text)
                .xalign(0.0)
                .ellipsize(pango::EllipsizeMode::End)
                .max_width_chars(48)
                .use_markup(false)
                .build();
            snippet.add_css_class("quote-text");
            qbox.append(&snippet);
            let qbtn = gtk::Button::builder()
                .css_classes(["flat", "quote"])
                .halign(gtk::Align::Fill)
                .child(&qbox)
                .build();
            let quote_a11y = if sender.is_empty() {
                snippet_text
            } else {
                format!("{sender}: {snippet_text}")
            };
            qbtn.update_property(&[gtk::accessible::Property::Label(&quote_a11y)]);
            if !quote.id.is_empty() {
                let (weak, target_id) = (Rc::downgrade(ui), quote.id.clone());
                qbtn.connect_clicked(move |_| {
                    if let Some(ui) = weak.upgrade() {
                        ui.jump_to_message(&target_id);
                    }
                });
            }
            bubble.append(&qbtn);
        }
        if !message.media.is_empty() && message.kind != "delete" {
            bubble.append(&self.attachment(ui, &message.media));
        }
        if let Some(words) = placeholder(message) {
            let gone = gtk::Label::builder()
                .label(&words)
                .xalign(0.0)
                .use_markup(false)
                .build();
            gone.add_css_class("gone");
            bubble.append(&gone);
        } else if !message.text.is_empty() {
            let text = gtk::Label::builder()
                .label(&message.text)
                .xalign(0.0)
                .use_markup(false)
                .wrap(true)
                .wrap_mode(pango::WrapMode::WordChar)
                .max_width_chars(56)
                .selectable(true)
                .build();
            if editable || replyable {
                let (actions, menu) = (gio::SimpleActionGroup::new(), gio::Menu::new());
                if replyable {
                    let reply = gio::SimpleAction::new("reply", None);
                    let (weak, msg) = (Rc::downgrade(ui), message.clone());
                    reply.connect_activate(move |_, _| {
                        if let Some(ui) = weak.upgrade() {
                            ui.start_reply(&msg);
                        }
                    });
                    actions.add_action(&reply);
                    menu.append(Some(reply_label), Some("msg.reply"));
                }
                if replyable {
                    let react = gio::SimpleAction::new("react", None);
                    let (weak, msg, at) = (Rc::downgrade(ui), message.clone(), bubble.downgrade());
                    react.connect_activate(move |_, _| {
                        if let (Some(ui), Some(at)) = (weak.upgrade(), at.upgrade()) {
                            ui.pick_reaction(at.upcast_ref(), &msg);
                        }
                    });
                    actions.add_action(&react);
                    menu.append(Some(&tr("React…")), Some("msg.react"));
                }
                if editable {
                    let edit = gio::SimpleAction::new("edit", None);
                    let (weak, msg) = (Rc::downgrade(ui), message.clone());
                    edit.connect_activate(move |_, _| {
                        if let Some(ui) = weak.upgrade() {
                            ui.start_edit(&msg);
                        }
                    });
                    actions.add_action(&edit);
                    menu.append(Some(edit_label), Some("msg.edit"));
                }
                text.insert_action_group("msg", Some(&actions));
                text.set_extra_menu(Some(&menu));
            }
            bubble.append(&text);
        }
        if !message.reactions.is_empty() && message.kind != "delete" {
            bubble.append(&reactions(&message.reactions));
        }
        let clock_text = when.map(clock_of).unwrap_or_default();
        let stamp = if message.edited && message.kind != "delete" {
            omui::tr!("Edited · {}", clock_text)
        } else {
            clock_text
        };
        let at = gtk::Label::builder().label(stamp).xalign(1.0).build();
        at.add_css_class("at");
        bubble.append(&at);
        let bubble_widget: gtk::Widget = bubble.upcast();
        let reactable = replyable;
        if !editable && !replyable {
            return (bubble_widget.clone(), bubble_widget);
        }
        // Its buttons go on the side away from the chat's edge: before your own message, after theirs.
        let row = gtk::Box::new(gtk::Orientation::Horizontal, 4);
        row.add_css_class("message-row");
        row.set_halign(bubble_widget.halign());
        row.set_accessible_role(gtk::AccessibleRole::Group);
        if editing_id.is_some_and(|id| message.id == id) {
            row.add_css_class("editing");
        }
        if replying_id.is_some_and(|id| message.id == id) {
            row.add_css_class("replying");
        }
        if !message.from_me {
            row.append(&bubble_widget);
        }
        if replyable {
            let reply = action_button(reply_label, &omui::icon(name::REPLY).upcast());
            let (weak, msg) = (Rc::downgrade(ui), message.clone());
            reply.connect_clicked(move |_| {
                if let Some(ui) = weak.upgrade() {
                    ui.start_reply(&msg);
                }
            });
            row.append(&reply);
        }
        if reactable {
            let react = action_button(&tr("React"), &gtk::Label::new(Some("☺\u{fe0e}")).upcast());
            let (weak, msg) = (Rc::downgrade(ui), message.clone());
            react.connect_clicked(move |button| {
                if let Some(ui) = weak.upgrade() {
                    ui.pick_reaction(button.upcast_ref(), &msg);
                }
            });
            row.append(&react);
        }
        if editable {
            let edit = action_button(edit_label, &omui::icon(name::EDIT).upcast());
            let (weak, msg) = (Rc::downgrade(ui), message.clone());
            edit.connect_clicked(move |_| {
                if let Some(ui) = weak.upgrade() {
                    ui.start_edit(&msg);
                }
            });
            row.append(&edit);
        }
        if message.from_me {
            row.append(&bubble_widget);
        }
        (row.upcast(), bubble_widget)
    }

    /// A picture is shown, scaled down; any other file is a button with its name. Either opens the file itself. A
    /// recording has a button beside its file's that plays it here ([`recording`](Self::recording)).
    fn attachment(&self, ui: &Rc<Ui>, file: &str) -> gtk::Widget {
        let path = Path::new(file);
        let file_name = path
            .file_name()
            .map(|n| n.to_string_lossy().to_string())
            .unwrap_or_default();
        let button = gtk::Button::builder()
            .css_classes(["flat", "file"])
            .halign(gtk::Align::Start)
            .build();
        button.set_tooltip_text(Some(&omui::tr!("Open {}", file_name)));
        let weak = Rc::downgrade(ui);
        let opened = file.to_string();
        button.connect_clicked(move |_| {
            if let Some(ui) = weak.upgrade() {
                let launcher = gtk::FileLauncher::new(Some(&gio::File::for_path(&opened)));
                let shell = ui.shell.clone();
                launcher.launch(Some(&ui.window), gio::Cancellable::NONE, move |result| {
                    if let Err(e) = result {
                        shell.toast(&omui::tr!("Couldn't open the file: {}", e));
                    }
                });
            }
        });
        let kind = attachment(file);
        if kind != Attachment::Picture {
            let content = gtk::Box::new(gtk::Orientation::Horizontal, 6);
            content.append(&omui::icon(match kind {
                Attachment::Video => name::VIDEO,
                Attachment::Audio => name::HEADPHONES,
                _ => name::FILE,
            }));
            content.append(
                &gtk::Label::builder()
                    .label(&file_name)
                    .use_markup(false)
                    .ellipsize(pango::EllipsizeMode::Middle)
                    .max_width_chars(40)
                    .build(),
            );
            button.set_child(Some(&content));
            return match kind {
                Attachment::File => button.upcast(),
                _ => self.recording(ui, &button, file, &file_name, kind == Attachment::Video),
            };
        }
        let picture = gtk::Picture::builder()
            .can_shrink(true)
            .content_fit(gtk::ContentFit::Contain)
            .build();
        picture.set_size_request(PICTURE / 2, PICTURE / 2);
        button.set_child(Some(&picture));
        button.update_property(&[gtk::accessible::Property::Label(&file_name)]);
        if let Some(texture) = self.pictures.borrow_mut().get(file) {
            show(&picture, &texture);
            return button.upcast();
        }
        // One that is being scaled already shows when that is done.
        if let Some(waiting) = self.scaling.borrow_mut().get_mut(file) {
            waiting.push(picture.downgrade());
            return button.upcast();
        }
        self.scaling
            .borrow_mut()
            .insert(file.to_string(), vec![picture.downgrade()]);
        // Decoded on a dedicated bounded worker pool so photo decoding never starves tool commands on GLib's pool,
        // and pending decodes are skipped immediately if the user switches chats.
        self.thumbs.enqueue(file.to_string());
        button.upcast()
    }

    fn apply_thumbs(&self, batch: Vec<(u64, String, Option<Thumbnail>)>) {
        let current = self.thumbs.generation();
        for (job_gen, file, thumb) in batch {
            if job_gen != current {
                continue;
            }
            let waiting = self.scaling.borrow_mut().remove(&file).unwrap_or_default();
            if let Some(thumb) = thumb {
                let texture: gdk::Texture =
                    gdk::MemoryTexture::new(thumb.width, thumb.height, thumb.format, &thumb.bytes, thumb.stride)
                        .upcast();
                for picture in waiting.iter().filter_map(|weak| weak.upgrade()) {
                    show(&picture, &texture);
                }
                self.pictures.borrow_mut().insert(file, texture);
            }
        }
    }

    /// A voice message, a song or a video: a button beside its file's plays it here and pauses it, and once it was
    /// pressed a line under them says how far it has played and moves it. A video is shown over them, and a click on
    /// it does what the button does. Nothing of the file is read before the button is pressed, and one recording
    /// plays at a time. The controls are Strata's for a preview: the button, the time, the line.
    fn recording(&self, ui: &Rc<Ui>, open: &gtk::Button, file: &str, file_name: &str, video: bool) -> gtk::Widget {
        let column = gtk::Box::new(gtk::Orientation::Vertical, 2);
        column.set_halign(gtk::Align::Start);
        let play = gtk::Button::builder()
            .css_classes(["flat", "play"])
            .valign(gtk::Align::Center)
            .build();
        let icon = omui::icon(name::PLAY);
        play.set_child(Some(&icon));
        let time = gtk::Label::new(Some(&played(0, 0)));
        time.add_css_class("played");
        let seek = gtk::Scale::builder()
            .orientation(gtk::Orientation::Horizontal)
            .hexpand(true)
            .draw_value(false)
            .sensitive(false)
            .css_classes(["seek"])
            .build();
        seek.set_range(0.0, 0.0);
        seek.set_increments(SEEK_STEP, SEEK_PAGE);
        seek.update_property(&[gtk::accessible::Property::Label(file_name)]);
        let bar = gtk::Box::new(gtk::Orientation::Horizontal, 8);
        bar.set_visible(false);
        bar.append(&time);
        bar.append(&seek);
        // A video's picture, with a button in its middle while it does not play. The picture lies over a box of the
        // size it is shown at: as the child it would ask for the room of every pixel the video has.
        let screen = video.then(|| {
            let picture = gtk::Picture::builder()
                .can_shrink(true)
                .content_fit(gtk::ContentFit::Contain)
                .build();
            let room = gtk::Box::new(gtk::Orientation::Horizontal, 0);
            let middle = gtk::Button::builder()
                .css_classes(["play", "middle"])
                .halign(gtk::Align::Center)
                .valign(gtk::Align::Center)
                .child(&omui::icon(name::PLAY))
                .build();
            let overlay = gtk::Overlay::builder()
                .child(&room)
                .halign(gtk::Align::Start)
                .visible(false)
                .css_classes(["screen"])
                .build();
            overlay.add_overlay(&picture);
            overlay.add_overlay(&middle);
            column.append(&overlay);
            (overlay, picture, middle)
        });
        let row = gtk::Box::new(gtk::Orientation::Horizontal, 2);
        row.append(&play);
        row.append(open);
        column.append(&row);
        column.append(&bar);

        let parts = Rc::new(Recording {
            file: file.to_string(),
            name: file_name.to_string(),
            play,
            icon,
            time,
            seek,
            bar,
            screen,
            seeking: Rc::default(),
            last_secs: Cell::new((-1, -1)),
            stream: RefCell::default(),
            playing: self.playing.clone(),
            retired: self.retired.clone(),
            shell: ui.shell.clone(),
        });
        parts.name_buttons(false);
        let toggle = || {
            let pressed = Rc::downgrade(&parts);
            move || {
                if let Some(parts) = pressed.upgrade() {
                    parts.toggle();
                }
            }
        };
        let pressed = toggle();
        parts.play.connect_clicked(move |_| pressed());
        if let Some((_, picture, middle)) = &parts.screen {
            let pressed = toggle();
            middle.connect_clicked(move |_| pressed());
            let pressed = toggle();
            let click = gtk::GestureClick::new();
            click.connect_released(move |_, _, _, _| pressed());
            picture.add_controller(click);
        }
        parts.seek_by_hand();
        // The message is drawn no more (another chat, an edit): what it played stops. The column keeps the parts.
        column.connect_unrealize(move |_| parts.retire_stream());
        column.upcast()
    }
}

/// One recording's controls, and its stream once it was played.
struct Recording {
    file: String,
    name: String,
    play: gtk::Button,
    icon: gtk::Image,
    time: gtk::Label,
    seek: gtk::Scale,
    bar: gtk::Box,
    screen: Option<(gtk::Overlay, gtk::Picture, gtk::Button)>,
    /// The line is being dragged: it does not follow the stream meanwhile.
    seeking: Rc<Cell<bool>>,
    /// Whole seconds last written to `time`, avoiding per-frame label churn at 60 Hz during playback.
    last_secs: Cell<(i64, i64)>,
    stream: RefCell<Option<gtk::MediaFile>>,
    playing: Rc<RefCell<Option<gtk::MediaFile>>>,
    retired: Rc<RetiredMedia>,
    shell: Rc<omui::Shell>,
}

/// Bounded queue of paused `MediaFile`s waiting a short beat before their final unref.
#[derive(Default)]
struct RetiredMedia {
    next_id: Cell<u64>,
    pending: RefCell<VecDeque<(u64, gtk::MediaFile, glib::SourceId)>>,
}

impl RetiredMedia {
    fn retire(self: &Rc<Self>, media: gtk::MediaFile) {
        media.set_muted(true);
        media.pause();
        let id = self.next_id.get();
        self.next_id.set(id.wrapping_add(1));
        let weak = Rc::downgrade(self);
        let source = glib::timeout_add_local_once(RETIRE_DELAY, move || {
            if let Some(retired) = weak.upgrade() {
                retired.drop_by_id(id);
            }
        });
        let evicted = {
            let mut pending = self.pending.borrow_mut();
            pending.push_back((id, media, source));
            (pending.len() > MAX_RETIRED).then(|| pending.pop_front()).flatten()
        };
        if let Some((_, old_media, old_source)) = evicted {
            old_source.remove();
            drop(old_media);
        }
    }

    fn drop_by_id(&self, id: u64) {
        let removed = {
            let mut pending = self.pending.borrow_mut();
            pending
                .iter()
                .position(|(entry_id, _, _)| *entry_id == id)
                .and_then(|index| pending.remove(index))
        };
        if let Some((_, media, _source)) = removed {
            drop(media);
        }
    }

    fn clear(&self) {
        let drained: Vec<_> = self.pending.borrow_mut().drain(..).collect();
        for (_, media, source) in drained {
            source.remove();
            drop(media);
        }
    }
}

impl Drop for RetiredMedia {
    fn drop(&mut self) {
        self.clear();
    }
}

impl Recording {
    /// Stops and retires this recording's stream, detaching any video paintable first so the retirement queue holds
    /// the last reference.
    fn retire_stream(&self) {
        if let Some((_, picture, _)) = &self.screen {
            picture.set_paintable(gdk::Paintable::NONE);
        }
        if let Some(media) = self.stream.take() {
            let mut playing = self.playing.borrow_mut();
            if playing.as_ref() == Some(&media) {
                *playing = None;
            }
            drop(playing);
            self.retired.retire(media);
        }
    }

    /// Plays, or pauses what plays; what has ended starts again.
    fn toggle(self: &Rc<Self>) {
        let known = self.stream.borrow().clone();
        let Some(media) = known.or_else(|| self.open()) else {
            return;
        };
        if media.is_playing() {
            media.pause();
            return;
        }
        if let Some(other) = self.playing.replace(Some(media.clone()))
            && other != media
        {
            other.pause();
        }
        if media.is_ended() {
            media.seek(0);
        }
        self.bar.set_visible(true);
        media.play();
    }

    /// The file as a stream that keeps the controls as it is. It holds none of them: they hold it. A file that
    /// cannot be read is said here: GTK logs a failed assertion for one it is handed.
    fn open(self: &Rc<Self>) -> Option<gtk::MediaFile> {
        if let Err(error) = std::fs::File::open(&self.file) {
            self.shell.toast(&omui::tr!("Couldn't play {}: {}", self.name, error));
            return None;
        }
        let media = gtk::MediaFile::for_filename(&self.file);
        // The scripted checks make no sound on the desktop they are run from.
        media.set_muted(cfg!(feature = "qa"));
        self.stream.replace(Some(media.clone()));
        let follow = |property: &str, then: fn(&Recording, &gtk::MediaFile)| {
            let weak = Rc::downgrade(self);
            media.connect_notify_local(Some(property), move |media, _| {
                if let Some(parts) = weak.upgrade()
                    && parts.stream.borrow().as_ref() == Some(media)
                {
                    then(&parts, media);
                }
            });
        };
        follow("playing", |parts, media| parts.name_buttons(media.is_playing()));
        follow("timestamp", Recording::follow);
        follow("duration", Recording::follow);
        follow("seekable", Recording::follow);
        follow("prepared", Recording::show);
        follow("error", |parts, media| {
            let Some(error) = media.error() else { return };
            parts.shell.toast(&omui::tr!("Couldn't play {}: {}", parts.name, error));
            // Pressed again, it is tried again.
            parts.retire_stream();
            parts.bar.set_visible(false);
            if let Some((overlay, _, _)) = &parts.screen {
                overlay.set_visible(false);
            }
            parts.name_buttons(false);
        });
        if let Some((_, picture, _)) = &self.screen {
            picture.set_paintable(Some(&media));
        }
        Some(media)
    }

    /// The buttons say what a press does next.
    fn name_buttons(&self, playing: bool) {
        let says = if playing {
            omui::tr!("Pause {}", self.name)
        } else {
            omui::tr!("Play {}", self.name)
        };
        self.icon
            .set_icon_name(Some(if playing { name::PAUSE } else { name::PLAY }));
        self.play.set_tooltip_text(Some(&says));
        self.play.update_property(&[gtk::accessible::Property::Label(&says)]);
        if let Some((_, _, middle)) = &self.screen {
            middle.set_visible(!playing);
            middle.update_property(&[gtk::accessible::Property::Label(&says)]);
        }
    }

    /// The time and the line say where the stream is.
    fn follow(&self, media: &gtk::MediaFile) {
        let (at, of) = (media.timestamp(), media.duration());
        let end = of.max(at) as f64;
        let adjustment = self.seek.adjustment();
        if adjustment.upper() != end {
            adjustment.set_upper(end);
        }
        let seekable = end > 0.0 && media.is_seekable();
        if self.seek.is_sensitive() != seekable {
            self.seek.set_sensitive(seekable);
        }
        if !self.seeking.get() {
            self.seek.set_value(at as f64);
        }
        let secs = (at.max(0) / 1_000_000, of.max(0) / 1_000_000);
        if self.last_secs.replace(secs) != secs {
            self.time.set_label(&played(at, of));
        }
    }

    /// A video's picture is shown once its size is known, no larger than a picture is.
    fn show(&self, media: &gtk::MediaFile) {
        let Some((overlay, _, _)) = &self.screen else {
            return;
        };
        let (width, height) = (media.intrinsic_width(), media.intrinsic_height());
        if !media.is_prepared() || !media.has_video() || width <= 0 || height <= 0 {
            return;
        }
        let scale = (f64::from(PICTURE) / f64::from(width.max(height))).min(1.0);
        if let Some(room) = overlay.child() {
            room.set_size_request(
                (f64::from(width) * scale).round() as i32,
                (f64::from(height) * scale).round() as i32,
            );
        }
        overlay.set_visible(true);
    }

    /// The line moves the stream, as Strata's does: a drag once, where it is let go; a key, a click beside the knob
    /// and the wheel at once.
    fn seek_by_hand(self: &Rc<Self>) {
        let drag = gtk::GestureDrag::new();
        let seeking = self.seeking.clone();
        drag.connect_drag_begin(move |_, _, _| seeking.set(true));
        let weak = Rc::downgrade(self);
        drag.connect_drag_end(move |_, _, _| {
            let Some(parts) = weak.upgrade() else { return };
            parts.seeking.set(false);
            parts.seek_to(parts.seek.value());
        });
        self.seek.add_controller(drag);
        let weak = Rc::downgrade(self);
        self.seek.connect_change_value(move |_, scroll, value| {
            let Some(parts) = weak.upgrade() else {
                return glib::Propagation::Proceed;
            };
            if scroll == gtk::ScrollType::Jump && parts.seeking.get() {
                return glib::Propagation::Proceed;
            }
            parts.seek_to(value);
            glib::Propagation::Stop
        });
    }

    fn seek_to(&self, place: f64) {
        let Some(media) = self.stream.borrow().clone() else {
            return;
        };
        if !media.is_seekable() {
            return;
        }
        // The very end would end the stream: the last place is a moment before it.
        let last = (media.duration() - 100_000).max(0);
        media.seek((place as i64).clamp(0, last));
    }
}

fn set_adjustment(
    adjustment: &gtk::Adjustment,
    target: f64,
    programmatic: &Cell<bool>,
    expected_value: &Cell<Option<f64>>,
) {
    expected_value.set(Some(target));
    programmatic.set(true);
    adjustment.set_value(target);
    programmatic.set(false);
}

/// Bounded LRU cache of decoded picture textures kept warm across chat switches.
#[derive(Default)]
struct PictureCache {
    entries: HashMap<String, gdk::Texture>,
    order: VecDeque<String>,
}

impl PictureCache {
    fn get(&mut self, file: &str) -> Option<gdk::Texture> {
        let texture = self.entries.get(file)?.clone();
        if let Some(pos) = self.order.iter().position(|f| f == file)
            && let Some(entry) = self.order.remove(pos)
        {
            self.order.push_back(entry);
        }
        Some(texture)
    }

    fn insert(&mut self, file: String, texture: gdk::Texture) {
        let existed = self.entries.insert(file.clone(), texture).is_some();
        if existed {
            if let Some(pos) = self.order.iter().position(|f| f == &file)
                && let Some(entry) = self.order.remove(pos)
            {
                self.order.push_back(entry);
            }
            return;
        }
        self.order.push_back(file);
        while self.order.len() > MAX_CACHED_PICTURES {
            if let Some(oldest) = self.order.pop_front() {
                self.entries.remove(&oldest);
            }
        }
    }

    fn clear(&mut self) {
        self.entries.clear();
        self.order.clear();
    }
}

static NEXT_THUMB_POOL_ID: AtomicU64 = AtomicU64::new(1);

thread_local! {
    static THUMB_UIS: RefCell<HashMap<u64, Weak<Ui>>> = RefCell::default();
}

type ThumbResult = (u64, String, Option<Thumbnail>);

struct ThumbQueue {
    jobs: VecDeque<(u64, String)>,
    shutdown: bool,
}

/// Dedicated bounded worker pool for image thumbnail decoding, with instant generation-based cancellation on chat
/// switches and batched delivery to the GTK main loop.
struct ThumbnailPool {
    id: u64,
    generation: Arc<AtomicU64>,
    queue: Arc<(Mutex<ThumbQueue>, Condvar)>,
    done: Arc<Mutex<(Vec<ThumbResult>, bool)>>,
    started: Cell<bool>,
}

impl ThumbnailPool {
    fn new() -> Self {
        Self {
            id: NEXT_THUMB_POOL_ID.fetch_add(1, Ordering::Relaxed),
            generation: Arc::new(AtomicU64::new(1)),
            queue: Arc::new((
                Mutex::new(ThumbQueue {
                    jobs: VecDeque::new(),
                    shutdown: false,
                }),
                Condvar::new(),
            )),
            done: Arc::new(Mutex::new((Vec::new(), false))),
            started: Cell::new(false),
        }
    }

    fn generation(&self) -> u64 {
        self.generation.load(Ordering::Acquire)
    }

    fn ensure_started(&self) {
        if self.started.replace(true) {
            return;
        }
        for _ in 0..THUMB_WORKERS {
            let (id, generation, queue, done) =
                (self.id, self.generation.clone(), self.queue.clone(), self.done.clone());
            std::thread::spawn(move || {
                loop {
                    let job = {
                        let (lock, cv) = &*queue;
                        let mut q = lock.lock().unwrap_or_else(|e| e.into_inner());
                        while q.jobs.is_empty() && !q.shutdown {
                            q = cv.wait(q).unwrap_or_else(|e| e.into_inner());
                        }
                        if q.shutdown {
                            return;
                        }
                        q.jobs.pop_front()
                    };
                    let Some((job_gen, file)) = job else { continue };
                    if generation.load(Ordering::Acquire) != job_gen {
                        continue;
                    }
                    let thumb = thumbnail(&file);
                    if generation.load(Ordering::Acquire) != job_gen {
                        continue;
                    }
                    let schedule = {
                        let mut state = done.lock().unwrap_or_else(|e| e.into_inner());
                        state.0.push((job_gen, file, thumb));
                        !std::mem::replace(&mut state.1, true)
                    };
                    if schedule {
                        glib::idle_add_once(move || drain_thumbs(id));
                    }
                }
            });
        }
    }

    fn enqueue(&self, file: String) {
        self.ensure_started();
        let job_gen = self.generation();
        let (lock, cv) = &*self.queue;
        let mut q = lock.lock().unwrap_or_else(|e| e.into_inner());
        if q.shutdown {
            return;
        }
        q.jobs.push_back((job_gen, file));
        cv.notify_one();
    }

    fn cancel_pending(&self) {
        self.generation.fetch_add(1, Ordering::AcqRel);
        let (lock, _) = &*self.queue;
        lock.lock().unwrap_or_else(|e| e.into_inner()).jobs.clear();
    }

    fn take_done(&self) -> Vec<ThumbResult> {
        let mut state = self.done.lock().unwrap_or_else(|e| e.into_inner());
        state.1 = false;
        std::mem::take(&mut state.0)
    }

    fn shutdown(&self) {
        THUMB_UIS.with(|uis| {
            uis.borrow_mut().remove(&self.id);
        });
        self.generation.fetch_add(1, Ordering::AcqRel);
        let (lock, cv) = &*self.queue;
        let mut q = lock.lock().unwrap_or_else(|e| e.into_inner());
        q.shutdown = true;
        q.jobs.clear();
        cv.notify_all();
    }
}

impl Drop for ThumbnailPool {
    fn drop(&mut self) {
        self.shutdown();
    }
}

fn drain_thumbs(id: u64) {
    let ui = THUMB_UIS.with(|uis| uis.borrow().get(&id).and_then(Weak::upgrade));
    let Some(ui) = ui else {
        THUMB_UIS.with(|uis| {
            uis.borrow_mut().remove(&id);
        });
        return;
    };
    let batch = ui.reader.thumbs.take_done();
    if !batch.is_empty() {
        ui.reader.apply_thumbs(batch);
    }
}

fn show(picture: &gtk::Picture, texture: &gdk::Texture) {
    let (width, height) = (texture.width(), texture.height());
    if width > 0 && height > 0 {
        let scale = (f64::from(PICTURE) / f64::from(width.max(height))).min(1.0);
        picture.set_size_request(
            (f64::from(width) * scale).round() as i32,
            (f64::from(height) * scale).round() as i32,
        );
    }
    picture.set_paintable(Some(texture));
}

struct Thumbnail {
    bytes: glib::Bytes,
    width: i32,
    height: i32,
    stride: usize,
    format: gdk::MemoryFormat,
}

/// A picture file decoded and scaled to raw pixel bytes no larger than a conversation shows it, turned the way its
/// camera held it. Passing raw pixels to `gdk::MemoryTexture` avoids PNG encoding on the worker and decoding again on
/// the main thread.
fn thumbnail(file: &str) -> Option<Thumbnail> {
    let pixbuf = gtk::gdk_pixbuf::Pixbuf::from_file_at_scale(file, PICTURE * 2, PICTURE * 2, true).ok()?;
    let pixbuf = pixbuf.apply_embedded_orientation().unwrap_or(pixbuf);
    if pixbuf.bits_per_sample() != 8 {
        return None;
    }
    let format = match pixbuf.n_channels() {
        3 => gdk::MemoryFormat::R8g8b8,
        4 => gdk::MemoryFormat::R8g8b8a8,
        _ => return None,
    };
    let stride = usize::try_from(pixbuf.rowstride()).ok()?;
    Some(Thumbnail {
        bytes: pixbuf.read_pixel_bytes(),
        width: pixbuf.width(),
        height: pixbuf.height(),
        stride,
        format,
    })
}

/// The actions of the chat menu, by their name in the `chat` group.
/// A button beside a message, which shows when the pointer or the keyboard is on the message's row.
fn action_button(label: &str, child: &gtk::Widget) -> gtk::Button {
    let button = gtk::Button::builder()
        .css_classes(["flat", "msg-action"])
        .valign(gtk::Align::Center)
        .build();
    button.set_child(Some(child));
    button.set_tooltip_text(Some(label));
    button.update_property(&[gtk::accessible::Property::Label(label)]);
    button
}

/// A message's reactions, under its words: each emoji with how many chose it, more than one, and who, where the
/// messenger says, when the pointer is on it. Yours stand out.
fn reactions(list: &[Reaction]) -> gtk::Widget {
    let row = gtk::Box::new(gtk::Orientation::Horizontal, 4);
    row.add_css_class("reactions");
    for reaction in list {
        let emoji = shown_emoji(&reaction.emoji);
        let text = if reaction.count > 1 {
            format!("{emoji} {}", reaction.count)
        } else {
            emoji
        };
        let chip = gtk::Label::builder().label(&text).use_markup(false).build();
        chip.add_css_class("reaction");
        if reaction.mine {
            chip.add_css_class("mine");
        }
        if !reaction.from.is_empty() {
            chip.set_tooltip_text(Some(&reaction.from.join(", ")));
        }
        row.append(&chip);
    }
    row.upcast()
}

/// An emoji drawn as one: Telegram names its reactions without the selector that asks for it ("❤" for "❤️").
fn shown_emoji(emoji: &str) -> String {
    let mut chars = emoji.chars();
    match (chars.next(), chars.next()) {
        (Some(one), None) if !one.is_ascii() => format!("{one}\u{fe0f}"),
        _ => emoji.to_string(),
    }
}

const CHAT_ACTIONS: [&str; 5] = ["archive", "unarchive", "block", "spam", "delete"];

/// The chat menu: archiving apart from what cannot be undone. An item whose action does not apply to the open chat is
/// hidden.
fn chat_menu() -> gio::Menu {
    let item = |label: String, action: &str| {
        let item = gio::MenuItem::new(Some(&label), Some(&format!("chat.{action}")));
        item.set_attribute_value("hidden-when", Some(&"action-disabled".to_variant()));
        item
    };
    let keep = gio::Menu::new();
    keep.append_item(&item(tr("Archive"), "archive"));
    keep.append_item(&item(tr("Unarchive"), "unarchive"));
    let end = gio::Menu::new();
    end.append_item(&item(tr("Block…"), "block"));
    end.append_item(&item(tr("Report spam and delete…"), "spam"));
    end.append_item(&item(tr("Delete chat…"), "delete"));
    let menu = gio::Menu::new();
    menu.append_section(None, &keep);
    menu.append_section(None, &end);
    menu
}

/// Wires the pane's buttons and keys to the window.
pub fn connect(ui: &Rc<Ui>) {
    let reader = &ui.reader;
    THUMB_UIS.with(|uis| {
        uis.borrow_mut().insert(reader.thumbs.id, Rc::downgrade(ui));
    });
    let act = |name: &str, action: fn(&Rc<Ui>)| {
        let Some(found) = reader.actions.lookup_action(name).and_downcast::<gio::SimpleAction>() else {
            return;
        };
        let weak = Rc::downgrade(ui);
        found.connect_activate(move |_, _| {
            if let Some(ui) = weak.upgrade() {
                action(&ui);
            }
        });
    };
    act("archive", |ui| ui.archive_open());
    act("unarchive", |ui| ui.unarchive_open());
    act("block", |ui| ui.block_open());
    act("spam", |ui| ui.report_open());
    act("delete", |ui| ui.delete_open());
    let on = |button: &gtk::Button, action: fn(&Rc<Ui>)| super::on_click(ui, button, action);
    on(&reader.yes, |ui| ui.decide("approve"));
    on(&reader.no, |ui| ui.decide("refuse"));
    on(&reader.block, |ui| ui.decide("block"));
    on(&reader.earlier, |ui| ui.load_earlier());
    on(&reader.save_draft, |ui| ui.save_draft());
    on(&reader.send, |ui| ui.send());
    on(&reader.attach, attach);
    on(&reader.discard, |ui| ui.discard_draft());
    on(&reader.cancel_edit, |ui| ui.cancel_edit());
    on(&reader.cancel_reply, |ui| ui.cancel_reply());
    // A draft of words whose words are all taken out of the box is deleted, as a messenger does;
    // otherwise keep Save draft visibility in sync with what is in the box.
    let weak = Rc::downgrade(ui);
    reader.text.buffer().connect_changed(move |buffer| {
        if let Some(ui) = weak.upgrade() {
            if ui.reader.typing() && !ui.is_editing() && buffer.char_count() == 0 {
                ui.draft_emptied();
            }
            ui.update_save_draft();
        }
    });

    // Enter sends (or saves an edit), Shift+Enter is a new line, Up in an empty box edits your last message, and
    // Escape cancels an edit or gives the keyboard back to the list.
    let keys = gtk::EventControllerKey::new();
    keys.set_propagation_phase(gtk::PropagationPhase::Capture);
    let weak = Rc::downgrade(ui);
    keys.connect_key_pressed(move |_, key, _, modifiers| {
        let Some(ui) = weak.upgrade() else {
            return glib::Propagation::Proceed;
        };
        let plain = !modifiers
            .intersects(gdk::ModifierType::SHIFT_MASK | gdk::ModifierType::CONTROL_MASK | gdk::ModifierType::ALT_MASK);
        match key {
            gdk::Key::Return | gdk::Key::KP_Enter if plain => {
                ui.send();
                glib::Propagation::Stop
            }
            gdk::Key::Up if plain && ui.reader.composed().is_empty() && !ui.is_editing() => {
                if ui.edit_last() {
                    glib::Propagation::Stop
                } else {
                    glib::Propagation::Proceed
                }
            }
            gdk::Key::Escape => {
                if ui.is_editing() {
                    ui.cancel_edit();
                } else if ui.is_replying() {
                    ui.cancel_reply();
                } else {
                    ui.list_focus();
                }
                glib::Propagation::Stop
            }
            _ => glib::Propagation::Proceed,
        }
    });
    reader.text.add_controller(keys);

    let weak = Rc::downgrade(ui);
    ui.keys.on_always("<Control>o", move || {
        if let Some(ui) = weak.upgrade() {
            attach(&ui);
        }
    });
    let weak = Rc::downgrade(ui);
    ui.keys.on_always("<Control>s", move || {
        if let Some(ui) = weak.upgrade() {
            ui.save_draft();
        }
    });
}

/// Asks for a file and sends it to the open chat.
fn attach(ui: &Rc<Ui>) {
    if ui.reader.is_busy() || ui.drafting.borrow().is_some() || ui.is_editing() {
        return;
    }
    let Some(target) = ui.open.borrow().clone() else { return };
    let weak = Rc::downgrade(ui);
    ui.picker.open(
        omui::PickOptions::new(&tr("Send a file")),
        Box::new(move |picked| {
            let Some(ui) = weak.upgrade() else { return };
            match picked {
                Ok(files) => {
                    if let Some(file) = files.into_iter().next() {
                        ui.send_file(target, file);
                    }
                }
                Err(omui::PickError::Cancelled) => {}
                Err(failed) => ui.shell.toast(&failed.to_string()),
            }
        }),
    );
}
