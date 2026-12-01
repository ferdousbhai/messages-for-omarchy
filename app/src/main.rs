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
                if files.iter().any(|file| is_screener_link(&file.uri())) {
                    ui.show_screener();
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
    fn only_the_screener_link_opens_the_screener() {
        assert!(is_screener_link("messages:screener"));
        assert!(is_screener_link("messages:screener/"));
        assert!(!is_screener_link("messages:"));
        assert!(!is_screener_link("file:///home/alex/messages:screener"));
    }
}
