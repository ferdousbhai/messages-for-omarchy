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

/// What a click on a chat in the bar's card hands the app: `messages:chat/<messenger>/<account>/<id>`, the
/// account's folder and the chat's ID with every byte that is not a letter or a digit as `%XX` (plugin/open.sh).
/// Anything else is no chat.
fn chat_link(uri: &str) -> Option<model::Key> {
    let mut parts = uri.strip_prefix("messages:chat/")?.split('/');
    let (messenger, account, id) = (parts.next()?, parts.next()?, parts.next()?);
    if parts.next().is_some() {
        return None;
    }
    let messenger = tools::Messenger::ALL.into_iter().find(|m| m.source() == messenger)?;
    let (account, id) = (decoded(account)?, decoded(id)?);
    (!account.is_empty() && !id.is_empty()).then_some(model::Key { messenger, account, id })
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
        {
            let ensure = ensure.clone();
            move |app, files| {
                let ui = ensure(app);
                ui.present();
                for file in files {
                    let uri = file.uri();
                    if is_screener_link(&uri) {
                        ui.show_screener();
                    } else if let Some(chat) = chat_link(&uri) {
                        ui.show_chat(chat);
                    }
                }
            }
        },
    );
    // `application_opening` shows a window that is there; one that was closed while work held the app is made anew.
    app.connect_activate(move |app| {
        if app.active_window().is_none() {
            ensure(app).present();
        }
    });
    app.run()
}

/// Before anything is translated; omui's own strings are in its catalog. English alone for now: its counted strings
/// have their singular forms here.
fn register_catalogs() {
    omui::i18n::register_all(&[("en", include_str!("i18n/en.json"))]);
    // Scripted QA switches to a made-up language to see the window follow; no build that ships has it.
}

#[cfg(test)]
mod tests {
    use super::*;

    /// `en.json` lists exactly the strings the window translates.
    #[test]
    fn the_catalogs_match_the_sources() {
        let root = std::path::Path::new(env!("CARGO_MANIFEST_DIR"));
        omui::i18n::CatalogCheck::new(root.join("src"), root.join("src/i18n")).assert_ok();
    }

    #[test]
    fn a_chat_link_names_a_chat_and_nothing_else() {
        let key = chat_link("messages:chat/whatsapp/My%20Home%27s%20%C3%A9/120363%40g.us%3B%20rm%20-rf%20%2F").unwrap();
        assert_eq!(key.messenger, tools::Messenger::WhatsApp);
        assert_eq!(key.account, "My Home's é");
        assert_eq!(key.id, "120363@g.us; rm -rf /");
        assert_eq!(chat_link("messages:chat/signal/Home/3").unwrap().id, "3");
        for not_one in [
            "messages:chat/whatsapp/Home",
            "messages:chat/whatsapp/Home/1/2",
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
    fn only_the_screener_link_opens_the_screener() {
        assert!(is_screener_link("messages:screener"));
        assert!(is_screener_link("messages:screener/"));
        assert!(!is_screener_link("messages:"));
        assert!(!is_screener_link("file:///home/alex/messages:screener"));
    }
}
