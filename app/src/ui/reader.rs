//! The open conversation: who it is with, its messages oldest first, and the box a reply is written in. A chat that
//! waits in the Screener has a line across the top asking for the yes or no.

use gtk::{gdk, gio, glib, pango, prelude::*};
use omui::icons::name;
use omui::tr;
use std::cell::{Cell, RefCell};
use std::collections::HashMap;
use std::path::Path;
use std::rc::Rc;

use super::Ui;
use crate::format::{clock, day, one_line, placeholder};
use crate::model::Conversation;
use crate::tools::{Draft, Message, Screen};

/// The longest side of a picture shown in a conversation, in pixels; the file itself opens at a click.
const PICTURE: i32 = 320;

pub struct Reader {
    pub widget: gtk::Box,
    who: gtk::Label,
    place: gtk::Label,
    screening: gtk::Box,
    asking: gtk::Label,
    yes: gtk::Button,
    no: gtk::Button,
    block: gtk::Button,
    /// Opens the chat's page on the web: for a notification of GitHub's, which is answered there.
    page: gtk::Button,
    composer: gtk::Box,
    earlier: gtk::Button,
    messages: gtk::Box,
    scroller: gtk::ScrolledWindow,
    text: gtk::TextView,
    send: gtk::Button,
    attach: gtk::Button,
    /// The line over the message box that says it holds a draft, with the button that deletes it.
    drafting: gtk::Box,
    draft_mark: gtk::Label,
    discard: gtk::Button,
    /// The box is being written by the window, not typed in.
    writing: Cell<bool>,
    /// A message is on its way; the box holds a draft.
    busy: Cell<bool>,
    drafted: Cell<bool>,
    /// Whether the newest message stays in view as the conversation grows.
    stick: Rc<Cell<bool>>,
    /// How far from the end the view was before older messages were put above it.
    from_end: Rc<Cell<Option<f64>>>,
    /// The messages as they are drawn, in order.
    drawn: RefCell<Vec<Drawn>>,
    /// The pictures of the open chat already scaled for showing, by their file.
    pictures: Rc<RefCell<HashMap<String, gdk::Texture>>>,
    /// The pictures being scaled, by their file, with what waits to show each.
    scaling: Rc<RefCell<HashMap<String, Vec<glib::WeakRef<gtk::Picture>>>>>,
    /// Counts the chats opened, so that a picture scaled for one that is gone is not kept.
    chats: Rc<Cell<u64>>,
}

/// One message as the conversation draws it.
struct Drawn {
    message: Message,
    /// Its day's number ([`day`]).
    day: i64,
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
        let page = gtk::Button::builder().visible(false).valign(gtk::Align::Center).build();
        omui::i18n::bind_label(&page, "Open on GitHub");
        omui::i18n::bind_tooltip(&page, "The whole conversation, and where to answer (o)");
        bar.append(&page);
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
        omui::i18n::bind_tooltip(&discard, "Delete this draft; nothing is sent");
        drafting.append(&discard);
        widget.append(&drafting);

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
            .max_content_height(160)
            .build();
        field.add_css_class("field");
        composer.append(&field);
        let send = gtk::Button::new();
        omui::i18n::bind_label(&send, "Send");
        send.add_css_class("suggested-action");
        send.set_valign(gtk::Align::End);
        composer.append(&send);
        widget.append(&composer);

        // The view follows the newest message until it is scrolled away from, and keeps its place when older
        // messages are put above what is on screen.
        let stick = Rc::new(Cell::new(true));
        let from_end: Rc<Cell<Option<f64>>> = Rc::default();
        let adjustment = scroller.vadjustment();
        adjustment.connect_value_changed({
            let stick = stick.clone();
            move |a| stick.set(a.value() >= a.upper() - a.page_size() - 48.0)
        });
        adjustment.connect_changed({
            let (stick, from_end) = (stick.clone(), from_end.clone());
            move |a| {
                if let Some(distance) = from_end.take() {
                    a.set_value(a.upper() - distance);
                } else if stick.get() {
                    a.set_value(a.upper() - a.page_size());
                }
            }
        });

        Self {
            widget,
            who,
            place,
            screening,
            asking,
            yes,
            no,
            block,
            page,
            composer,
            earlier,
            messages,
            scroller,
            text,
            send,
            attach,
            drafting,
            draft_mark,
            discard,
            writing: Cell::new(false),
            busy: Cell::new(false),
            drafted: Cell::new(false),
            stick,
            from_end,
            drawn: RefCell::default(),
            pictures: Rc::default(),
            scaling: Rc::default(),
            chats: Rc::default(),
        }
    }

    /// Writes the bar for the chat that is open, as the inbox has it now.
    pub fn show_chat(&self, ui: &Ui) {
        let Some(key) = ui.open.borrow().clone() else { return };
        let inbox = ui.inbox.borrow();
        let Some(chat) = inbox.get(&key) else { return };
        let name = one_line(&chat.name);
        self.who.set_label(&name);
        self.place
            .set_label(&format!("{} · {}", chat.messenger.name(), one_line(&chat.account)));
        self.screening.set_visible(chat.screen == Screen::Waiting);
        self.asking.set_label(&if chat.group {
            omui::tr!("You were added to {}. Let it in?", name)
        } else {
            omui::tr!("{} isn't someone you know. Let them in?", name)
        });
        // A group has nobody to block.
        self.block.set_visible(!chat.group);
        // What is not a chat with people is answered on its page, not here.
        self.page.set_visible(!chat.url.is_empty());
        self.composer.set_visible(chat.messenger.chats());
    }

    /// Shows that another chat's messages are on their way: nothing of the last one stays, its pictures neither.
    pub fn show_loading(&self) {
        self.forget();
        omui::clear(&self.messages);
        self.pictures.borrow_mut().clear();
        self.scaling.borrow_mut().clear();
        self.chats.set(self.chats.get() + 1);
        self.earlier.set_visible(false);
        self.earlier.set_sensitive(true);
        let loading = gtk::Label::new(Some(&tr("Loading…")));
        loading.add_css_class("status-line");
        self.messages.append(&loading);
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

    /// Whether a change to the message box is the keyboard's, and not the window writing it.
    pub fn typing(&self) -> bool {
        !self.writing.get()
    }

    pub fn set_sending(&self, sending: bool) {
        self.busy.set(sending);
        self.send.set_sensitive(!sending);
        self.attach.set_sensitive(!sending && !self.drafted.get());
        self.discard.set_sensitive(!sending);
    }

    /// Marks the message box as holding a draft, or as not: the line over it says so, and what file the draft
    /// sends. A draft is sent or discarded as it is, so no other file is attached meanwhile.
    pub fn set_draft(&self, draft: Option<&Draft>) {
        self.drafted.set(draft.is_some());
        self.drafting.set_visible(draft.is_some());
        omui::set_class(&self.composer, "drafted", draft.is_some());
        self.attach.set_sensitive(!self.busy.get() && draft.is_none());
        if let Some(draft) = draft {
            self.draft_mark.set_label(&crate::format::draft_mark(draft));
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
        self.stick.set(false);
        self.from_end.set(None);
        let Some(column) = self.messages.parent() else { return };
        let (bubble, adjustment) = (one.bubble.clone(), self.scroller.vadjustment());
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
                adjustment.set_value((middle - adjustment.page_size() / 2.0).clamp(adjustment.lower(), last));
            }
            if frames.get() < 3 {
                glib::ControlFlow::Continue
            } else {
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
    pub fn render(&self, ui: &Rc<Ui>, conversation: &Conversation, group: bool, to_end: bool) {
        let adjustment = self.scroller.vadjustment();
        // What is put above what is on screen must not move it.
        let keep_place = || {
            if !to_end && !self.stick.get() {
                self.from_end.set(Some(adjustment.upper() - adjustment.value()));
            }
        };
        if to_end {
            self.stick.set(true);
        }
        let messages = conversation.messages();
        self.earlier.set_visible(!conversation.complete && !messages.is_empty());
        let mut drawn = self.drawn.borrow_mut();
        let first = drawn.first().map(|d| d.message.id.as_str());
        let at = first.and_then(|first| messages.iter().position(|m| m.id == first));
        let in_a_row = at.filter(|&at| {
            messages.len() >= at + drawn.len()
                && drawn
                    .iter()
                    .zip(&messages[at..])
                    .all(|(d, m)| d.message.id == m.id && d.day == day(m.at).0)
        });
        let Some(at) = in_a_row else {
            keep_place();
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
                let one = self.draw(ui, message, group, last_day);
                last_day = one.day;
                if let Some(line) = &one.line {
                    self.messages.append(line);
                }
                self.messages.append(&one.bubble);
                drawn.push(one);
            }
            return;
        };
        // A message that changed (an edit, a delete) is drawn again in its place.
        let count = drawn.len();
        for (one, message) in drawn.iter_mut().zip(&messages[at..at + count]) {
            if one.message != *message {
                let bubble = self.bubble(ui, message, group);
                self.messages.insert_child_after(&bubble, Some(&one.bubble));
                self.messages.remove(&one.bubble);
                one.bubble = bubble;
                one.message = message.clone();
            }
        }
        // Earlier messages go above, in order; the first drawn loses its day's line if they end on its day.
        if at > 0 {
            keep_place();
            let mut before: Vec<Drawn> = Vec::with_capacity(at);
            let mut last_day = 0;
            let mut after: Option<gtk::Widget> = None;
            for message in &messages[..at] {
                let one = self.draw(ui, message, group, last_day);
                last_day = one.day;
                for widget in one.line.iter().chain([&one.bubble]) {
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
            let one = self.draw(ui, message, group, last_day);
            last_day = one.day;
            if let Some(line) = &one.line {
                self.messages.append(line);
            }
            self.messages.append(&one.bubble);
            drawn.push(one);
        }
    }

    /// A message's bubble, after a line with its day's date where the message before it (of `last_day`) is of
    /// another day.
    fn draw(&self, ui: &Rc<Ui>, message: &Message, group: bool, last_day: i64) -> Drawn {
        let (number, text) = day(message.at);
        let line = (number != last_day).then(|| {
            let line = gtk::Label::builder()
                .label(&text)
                .use_markup(false)
                .halign(gtk::Align::Center)
                .build();
            line.add_css_class("day");
            line.upcast()
        });
        Drawn {
            message: message.clone(),
            day: number,
            bubble: self.bubble(ui, message, group),
            line,
        }
    }

    fn bubble(&self, ui: &Rc<Ui>, message: &Message, group: bool) -> gtk::Widget {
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
            return line.upcast();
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
            bubble.append(&text);
        }
        let at = gtk::Label::builder().label(clock(message.at)).xalign(1.0).build();
        at.add_css_class("at");
        bubble.append(&at);
        bubble.upcast()
    }

    /// A picture is shown, scaled down; any other file is a button with its name. Either opens the file itself.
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
        let extension = path
            .extension()
            .map(|e| e.to_string_lossy().to_lowercase())
            .unwrap_or_default();
        if !matches!(extension.as_str(), "jpg" | "jpeg" | "png" | "webp" | "gif") {
            let content = gtk::Box::new(gtk::Orientation::Horizontal, 6);
            content.append(&omui::icon(match extension.as_str() {
                "mp4" | "mov" | "webm" | "mkv" => name::VIDEO,
                "opus" | "ogg" | "mp3" | "m4a" | "aac" | "wav" => name::HEADPHONES,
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
            return button.upcast();
        }
        let picture = gtk::Picture::builder()
            .can_shrink(true)
            .content_fit(gtk::ContentFit::Contain)
            .build();
        picture.set_size_request(PICTURE / 2, PICTURE / 2);
        button.set_child(Some(&picture));
        button.update_property(&[gtk::accessible::Property::Label(&file_name)]);
        if let Some(texture) = self.pictures.borrow().get(file) {
            show(&picture, texture);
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
        // Scaled on a worker thread: a photo is many megabytes as it was taken, and a chat can hold dozens.
        let (pictures, scaling, chats, chat) = (
            self.pictures.clone(),
            self.scaling.clone(),
            self.chats.clone(),
            self.chats.get(),
        );
        let file = file.to_string();
        let scaled = file.clone();
        omui::background(
            move || thumbnail(&scaled),
            move |bytes| {
                if chats.get() != chat {
                    return;
                }
                let waiting = scaling.borrow_mut().remove(&file).unwrap_or_default();
                if let Ok(Some(bytes)) = bytes
                    && let Ok(texture) = gdk::Texture::from_bytes(&glib::Bytes::from_owned(bytes))
                {
                    for picture in waiting.iter().filter_map(|weak| weak.upgrade()) {
                        show(&picture, &texture);
                    }
                    pictures.borrow_mut().insert(file, texture);
                }
            },
        );
        button.upcast()
    }
}

fn show(picture: &gtk::Picture, texture: &gdk::Texture) {
    picture.set_size_request(texture.width().min(PICTURE), texture.height().min(PICTURE));
    picture.set_paintable(Some(texture));
}

/// A picture file as a PNG no larger than a conversation shows it, turned the way its camera held it.
fn thumbnail(file: &str) -> Option<Vec<u8>> {
    let pixbuf = gtk::gdk_pixbuf::Pixbuf::from_file_at_scale(file, PICTURE * 2, PICTURE * 2, true).ok()?;
    let pixbuf = pixbuf.apply_embedded_orientation().unwrap_or(pixbuf);
    pixbuf.save_to_bufferv("png", &[]).ok()
}

/// Wires the pane's buttons and keys to the window.
pub fn connect(ui: &Rc<Ui>) {
    let reader = &ui.reader;
    let on = |button: &gtk::Button, action: fn(&Rc<Ui>)| {
        let weak = Rc::downgrade(ui);
        button.connect_clicked(move |_| {
            if let Some(ui) = weak.upgrade() {
                action(&ui);
            }
        });
    };
    on(&reader.yes, |ui| ui.decide("approve"));
    on(&reader.no, |ui| ui.decide("refuse"));
    on(&reader.block, |ui| ui.decide("block"));
    on(&reader.earlier, |ui| ui.load_earlier());
    on(&reader.page, |ui| ui.open_page());
    on(&reader.send, |ui| ui.send());
    on(&reader.attach, attach);
    on(&reader.discard, |ui| ui.discard_draft());
    // A draft of words whose words are all taken out of the box is deleted, as a messenger does.
    let weak = Rc::downgrade(ui);
    reader.text.buffer().connect_changed(move |buffer| {
        if let Some(ui) = weak.upgrade()
            && ui.reader.typing()
            && buffer.char_count() == 0
        {
            ui.draft_emptied();
        }
    });

    // Enter sends, Shift+Enter is a new line, and Escape gives the keyboard back to the list.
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
            gdk::Key::Escape => {
                ui.list_focus();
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
}

/// Asks for a file and sends it to the open chat.
fn attach(ui: &Rc<Ui>) {
    if !ui.open.borrow().as_ref().is_some_and(|key| key.messenger.chats()) || ui.drafting.borrow().is_some() {
        return;
    }
    let weak = Rc::downgrade(ui);
    ui.picker.open(
        omui::PickOptions::new(&tr("Send a file")),
        Box::new(move |picked| {
            let Some(ui) = weak.upgrade() else { return };
            match picked {
                Ok(files) => {
                    if let Some(file) = files.into_iter().next() {
                        ui.send_file(file);
                    }
                }
                Err(omui::PickError::Cancelled) => {}
                Err(failed) => ui.shell.toast(&failed.to_string()),
            }
        }),
    );
}
