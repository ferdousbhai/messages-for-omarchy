use omui::tr;

/// Every key the window answers to, by section, as the shortcuts overlay lists them. docs/app.md has the same keys in
/// one table, in this order, and a test below fails when the two differ. The keys' names stay as they are in every
/// language; what they do is translated, and asked for each time the overlay opens.
pub fn sections() -> Vec<(String, Vec<(&'static str, String)>)> {
    vec![
        (
            tr("Chats"),
            vec![
                ("j / k", tr("Next / previous chat")),
                ("r", tr("Write in the open chat")),
                ("c", tr("New message")),
                ("y / n", tr("Screener: let in / refuse")),
                ("e", tr("Archive the open chat")),
                ("+", tr("React to the newest message")),
                ("R", tr("Refresh")),
            ],
        ),
        (
            tr("Views and search"),
            vec![
                ("1 2 3 4", tr("Screener · Unread · Inbox · Drafts")),
                ("5 …", tr("One messenger's chats, in the sidebar's order")),
                ("/", tr("Search")),
                ("Esc", tr("Clear the search, or leave the message you are writing")),
            ],
        ),
        (
            tr("Writing"),
            vec![
                ("Enter", tr("Send")),
                ("Shift+Enter", tr("A new line")),
                ("Ctrl+S", tr("Save draft")),
                ("Up", tr("Edit your last message")),
                ("Ctrl+O", tr("Send a file")),
            ],
        ),
        (
            tr("General"),
            vec![
                ("Ctrl+W", tr("Close this window")),
                ("Ctrl+Q", tr("Quit")),
                ("? / F1", tr("These shortcuts (while typing: F1)")),
            ],
        ),
    ]
}

/// The overlay of [`sections`]: `?` and F1 show it.
pub fn install(window: &impl gtk::prelude::IsA<gtk::Window>) {
    let overlay = omui::ShortcutOverlay::new(|| {
        sections()
            .into_iter()
            .map(|(title, keys)| {
                let keys: Vec<(&str, &str)> = keys.iter().map(|(key, does)| (*key, does.as_str())).collect();
                omui::ShortcutSection::new(&title, &keys)
            })
            .collect()
    });
    overlay.install(window, false);
}

#[cfg(test)]
mod tests {
    use super::*;

    /// docs/app.md's "Keys" table, row for row: change a key above and the failure prints the table to paste.
    #[test]
    fn the_docs_list_every_shortcut() {
        let _language = omui::i18n::lock_language();
        let rows: String = sections()
            .iter()
            .flat_map(|(_, keys)| keys.iter())
            .map(|(key, what)| format!("| `{key}` | {what} |\n"))
            .collect();
        let table = format!("| Key | Does |\n|---|---|\n{rows}\n");
        let docs = include_str!("../../../docs/app.md");
        assert!(
            docs.contains(&table),
            "docs/app.md's table of keys is out of step with the shortcuts; it should be:\n\n{table}"
        );
    }
}
