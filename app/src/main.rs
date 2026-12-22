mod format;
mod model;
mod tools;
mod ui;

use gtk::{glib, prelude::*};
use std::cell::RefCell;
use std::rc::Rc;

/// The application's name on the session bus, which keeps it to one process: started again, the window that is
/// open is shown. GApplication only takes a reverse-DNS name with a dot in it; what the desktop knows the app by
/// is [`NAME`].
pub const APP_ID: &str = "com.ferdousbhai.Messages";
/// Omarchy's one name for the app: the command, the package, the `.desktop` file, the icon and the Wayland app id.
pub const NAME: &str = "messages";

/// What the bar widget's "Open Screener" hands the app: `messages messages:screener`.
fn is_screener_link(uri: &str) -> bool {
    uri.trim_end_matches('/') == "messages:screener"
}

/// Opens the Drafts review queue directly: `messages messages:drafts`.
fn is_drafts_link(uri: &str) -> bool {
    uri.trim_end_matches('/') == "messages:drafts"
}

/// What a click on a chat in the bar's card hands the app: `messages:chat/<messenger>/<account>/<id>`, the
/// account's folder and the chat's ID with letters, digits and `. _ ~ -` as they are and every other byte as `%XX`
/// (plugin/open.sh). A tool's `open` of a search hit hands one part more, the hit's message ID written the same
/// way: the chat is shown at that message.
/// Anything else is no chat.
fn chat_link(uri: &str) -> Option<(model::Key, Option<String>)> {
    let mut parts = uri.strip_prefix("messages:chat/")?.split('/');
    let (messenger, account, id) = (parts.next()?, parts.next()?, parts.next()?);
    let message = match parts.next() {
        Some(message) => Some(decoded(message).filter(|message| !message.is_empty())?),
        None => None,
    };
    if parts.next().is_some() {
        return None;
    }
    let messenger = tools::Messenger::ALL.into_iter().find(|m| m.source() == messenger)?;
    let (account, id) = (decoded(account)?, decoded(id)?);
    (!account.is_empty() && !id.is_empty()).then_some((model::Key { messenger, account, id }, message))
}

/// A part of a link with its `%XX` bytes put back; none when one is cut short or the bytes are no text.
fn decoded(part: &str) -> Option<String> {
    let mut bytes = Vec::with_capacity(part.len());
    let mut rest = part.bytes();
    while let Some(byte) = rest.next() {
        if byte != b'%' {
            bytes.push(byte);
            continue;
        }
        let hex = [rest.next()?, rest.next()?];
        bytes.push(u8::from_str_radix(std::str::from_utf8(&hex).ok()?, 16).ok()?);
    }
    String::from_utf8(bytes)
        .ok()
        .filter(|text| !text.chars().any(char::is_control))
}

fn main() -> glib::ExitCode {
    // Answered before GTK starts, so it works with no display: the package build and the release check ask it.
    if std::env::args().nth(1).as_deref() == Some("--version") {
        println!("{NAME} version {}", env!("CARGO_PKG_VERSION"));
        return glib::ExitCode::SUCCESS;
    }
    register_catalogs();
    // The main window, made at the first activate or open. The app can outlive it for a moment (a send still under
    // way holds the application), so being started again then makes a new window rather than showing a closed one.
    let main_ui: Rc<RefCell<Option<Rc<ui::Ui>>>> = Rc::default();
    let ensure = move |app: &gtk::Application| {
        let open = main_ui.borrow().clone().filter(|ui| ui.is_open());
        open.unwrap_or_else(|| {
            let ui = ui::Ui::new(app);
            main_ui.replace(Some(ui.clone()));
            ui
        })
    };
    let app = omui::application_opening(
        APP_ID,
        NAME,
        "Messages",
        include_str!("style.css"),
        {
            let ensure = ensure.clone();
            move |app| ensure(app).present()
        },
        move |app, files| {
            let ui = ensure(app);
            ui.present();
            for file in files {
                let uri = file.uri();
                if is_screener_link(&uri) {
                    ui.show_screener();
                } else if is_drafts_link(&uri) {
                    ui.show_drafts();
                } else if let Some((chat, message)) = chat_link(&uri) {
                    match message {
                        Some(message) => ui.show_message(chat, message),
                        None => ui.show_chat(chat),
                    }
                }
            }
        },
    );
    // `application_opening` shows a window that is there, and otherwise opens one through `ensure`, which makes it
    // anew when the last was closed while work held the app.
    app.run()
}

/// Before anything is translated; omui's own strings are in its catalog. English alone for now: its counted strings
/// have their singular forms here.
fn register_catalogs() {
    omui::i18n::register_all(&[("en", include_str!("i18n/en.json"))]);
}

#[cfg(test)]
mod tests {
    use super::*;

    /// `en.json` lists exactly the strings the window translates.
    #[test]
    fn the_catalogs_match_the_sources() {
        let root = std::path::Path::new(env!("CARGO_MANIFEST_DIR"));
        omui::i18n::CatalogCheck::new(root.join("src"), root.join("src/i18n"))
            // The window's own helpers that take English: a dialog's heading, body and button, a page's two lines.
            .arguments("chat_list", &[1, 2, 4], false)
            .arguments("empty_state", &[0, 1], false)
            .assert_ok();
    }

    #[test]
    fn a_chat_link_names_a_chat_and_nothing_else() {
        let (key, message) =
            chat_link("messages:chat/whatsapp/My%20Home%27s%20%C3%A9/120363%40g.us%3B%20rm%20-rf%20%2F").unwrap();
        assert_eq!(key.messenger, tools::Messenger::WhatsApp);
        assert_eq!(key.account, "My Home's é");
        assert_eq!(key.id, "120363@g.us; rm -rf /");
        assert_eq!(message, None);
        assert_eq!(chat_link("messages:chat/signal/Home/3").unwrap().0.id, "3");
        // A search hit's link, as a tool's `open` writes it (internal/open's test has the same one).
        let (key, message) =
            chat_link("messages:chat/whatsapp/Home/15550001%40s.whatsapp.net/15550001%40s.whatsapp.net-41").unwrap();
        assert_eq!(key.id, "15550001@s.whatsapp.net");
        assert_eq!(message.as_deref(), Some("15550001@s.whatsapp.net-41"));
        for not_one in [
            "messages:chat/whatsapp/Home",
            "messages:chat/whatsapp/Home/1/",
            "messages:chat/whatsapp/Home/1/2/3",
            "messages:chat/whatsapp/Home/1/a%0Ab",
            "messages:chat/icq/Home/1",
            "messages:chat/whatsapp//1",
            "messages:chat/whatsapp/Home/%4",
            "messages:chat/whatsapp/Home/%zz",
            "messages:chat/whatsapp/Home/%FF",
            "messages:chat/whatsapp/Home/a%0Ab",
            "messages:screener",
            "file:///home/alex/messages:chat/whatsapp/Home/1",
        ] {
            assert!(chat_link(not_one).is_none(), "{not_one}");
        }
    }

    #[test]
    fn every_messenger_has_a_colour_for_its_tag() {
        let css = include_str!("style.css");
        for messenger in tools::Messenger::ALL {
            let rule = format!(".account-badge.{} {{", messenger.source());
            assert!(
                css.contains(&rule),
                "style.css has no colour for {}'s tag",
                messenger.name()
            );
        }
    }

    #[test]
    fn only_the_screener_link_opens_the_screener() {
        assert!(is_screener_link("messages:screener"));
        assert!(is_screener_link("messages:screener/"));
        assert!(!is_screener_link("messages:"));
        assert!(!is_screener_link("file:///home/alex/messages:screener"));
        assert!(is_drafts_link("messages:drafts"));
        assert!(is_drafts_link("messages:drafts/"));
        assert!(!is_drafts_link("messages:draft"));
        assert!(!is_drafts_link("file:///home/alex/messages:drafts"));
    }
}
