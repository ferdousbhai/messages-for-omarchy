//! The rows of the chat list. They are built again from their data after a switch of language and whenever the
//! chats change, so their text is written once, in the language of the moment.

use gtk::{glib, pango, prelude::*};

use crate::format::{draft_preview, one_line, preview, short_time_at};
use crate::tools::{Chat, Draft};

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

/// A small tag saying where a chat is: its messenger, and its account where the messenger has several. In a
/// messenger's own view (`own_view`) only the account is worth saying. A tag that names its messenger is in that
/// messenger's colour (its `source` as a class), so a mixed list tells them apart at a glance.
fn where_badge(chat: &Chat, own_view: bool, several_accounts: bool) -> Option<gtk::Label> {
    let text = match (own_view, several_accounts) {
        (true, false) => return None,
        (true, true) => one_line(&chat.account),
        (false, false) => chat.messenger.name().to_string(),
        (false, true) => format!("{} · {}", chat.messenger.name(), one_line(&chat.account)),
    };
    let l = gtk::Label::builder()
        .label(&text)
        .use_markup(false)
        .valign(gtk::Align::Center)
        .ellipsize(pango::EllipsizeMode::End)
        .max_width_chars(22)
        .build();
    l.add_css_class("account-badge");
    if !own_view {
        l.add_css_class(chat.messenger.source());
    }
    Some(l)
}

/// A chat's row. One a draft waits in says the draft where it would say who wrote last.
pub fn chat_row(
    chat: &Chat,
    draft: Option<&Draft>,
    own_view: bool,
    several_accounts: bool,
    now: Option<&glib::DateTime>,
) -> gtk::ListBoxRow {
    let top = gtk::Box::new(gtk::Orientation::Horizontal, 6);
    // A muted chat that is unread has its dot, fainter: the bar does not count it.
    let dot = label(if chat.unread { "●" } else { " " }, "unread-dot");
    omui::set_class(&dot, "muted", chat.unread && chat.muted);
    top.append(&dot);
    let name = one_line(&chat.name);
    let sender = label(&name, "sender");
    sender.set_hexpand(true);
    top.append(&sender);
    if chat.group {
        let group = omui::icon(omui::icons::name::USERS);
        group.set_pixel_size(12);
        group.add_css_class("time");
        top.append(&group);
    }
    top.append(&label(&short_time_at(chat.last, now), "time"));

    let body = gtk::Box::new(gtk::Orientation::Vertical, 2);
    body.append(&top);
    // What was said has the line; where the chat is comes at its end, and gives way first.
    let bottom = gtk::Box::new(gtk::Orientation::Horizontal, 8);
    bottom.set_margin_start(16);
    let snippet = match draft {
        Some(draft) => label(&draft_preview(draft), "snippet"),
        None => label(&preview(chat), "snippet"),
    };
    omui::set_class(&snippet, "draft", draft.is_some());
    snippet.set_hexpand(true);
    bottom.append(&snippet);
    if let Some(badge) = where_badge(chat, own_view, several_accounts) {
        bottom.append(&badge);
    }
    body.append(&bottom);
    if chat.counts() {
        body.add_css_class("unread");
    }
    let row = gtk::ListBoxRow::builder().child(&body).build();
    // What a screen reader says of the row, and what a QA script finds it by: the chat's name.
    row.update_property(&[gtk::accessible::Property::Label(&name)]);
    row
}
