//! The window's two dialogs: a new message to someone there is no chat with yet, and the accounts, which says how
//! each messenger stands and starts the setup in a terminal.

use gtk::prelude::*;
use omui::tr;
use std::path::PathBuf;
use std::process::{Command, Stdio};
use std::rc::Rc;

use super::{Ui, said};
use crate::format::one_line;
use crate::model::{Key, View};
use crate::tools::{self, Chat, Messenger, Standing};

/// The accounts a message can be sent from: every one a chat was listed for, and a messenger with none by itself
/// (its tool picks its only account).
fn senders(ui: &Ui) -> Vec<(Messenger, String)> {
    let mut senders = ui.inbox.borrow().accounts();
    for tool in &ui.tools {
        if !senders.iter().any(|(messenger, _)| *messenger == tool.messenger) {
            senders.push((tool.messenger, String::new()));
        }
    }
    senders.sort();
    senders
}

/// Asks who to write to and what, and sends it.
pub fn new_message(ui: &Rc<Ui>) {
    if ui.tools.is_empty() || ui.shell.dialog_open() {
        return;
    }
    let senders = senders(ui);
    let names: Vec<String> = senders
        .iter()
        .map(|(messenger, account)| match account.as_str() {
            "" => messenger.name().to_string(),
            account => format!("{} · {}", messenger.name(), one_line(account)),
        })
        .collect();
    let model = gtk::StringList::new(&names.iter().map(String::as_str).collect::<Vec<_>>());
    // The messenger of the view on screen, or of the chat that is open, is the one most likely meant.
    let preferred = match ui.view.get() {
        View::Only(messenger) => Some(messenger),
        _ => ui.open.borrow().as_ref().map(|key| key.messenger),
    };
    let selected = senders
        .iter()
        .position(|(messenger, _)| Some(*messenger) == preferred)
        .unwrap_or(0);

    let dialog = omui::Dialog::new(Some(""), Some(""));
    dialog.set_heading_translated("New message");
    dialog.set_body_translated(
        "To someone you have a chat with, or a phone number with its country code. Telegram also takes a @username.",
    );
    let group = omui::Group::new("", "");
    let (from_row, from) = omui::combo_row(&tr("From"), "", &model, selected as u32);
    let (to_row, to) = omui::entry_row(&tr("To"), "");
    let (text_row, text) = omui::entry_row(&tr("Message"), "");
    to.set_activates_default(true);
    text.set_activates_default(true);
    for row in [&from_row, &to_row, &text_row] {
        group.add(&row.widget);
    }
    dialog.set_extra_child(Some(group.widget.upcast_ref()));
    dialog.add_response("cancel", "_Cancel");
    dialog.set_response_translated("cancel", "_Cancel");
    dialog.add_response("draft", "Save _draft");
    dialog.set_response_translated("draft", "Save _draft");
    dialog.add_response("send", "_Send");
    dialog.set_response_translated("send", "_Send");
    dialog.set_response_appearance("send", omui::Appearance::Suggested);
    dialog.set_default_response("send");
    dialog.set_close_response("cancel");
    dialog.set_response_enabled("draft", false);
    dialog.set_response_enabled("send", false);
    let ready = {
        let (dialog, to, text) = (dialog.downgrade(), to.clone(), text.clone());
        move || {
            if let Some(dialog) = dialog.upgrade() {
                let ok = !to.text().trim().is_empty() && !text.text().trim().is_empty();
                dialog.set_response_enabled("draft", ok);
                dialog.set_response_enabled("send", ok);
            }
        }
    };
    to.connect_changed({
        let ready = ready.clone();
        move |_| ready()
    });
    text.connect_changed(move |_| ready());

    let focus = to.clone();
    let weak = Rc::downgrade(ui);
    dialog.connect_response(move |_, response| {
        if response != "send" && response != "draft" {
            return;
        }
        let Some(ui) = weak.upgrade() else { return };
        let Some((messenger, account)) = senders.get(from.selected() as usize).cloned() else {
            return;
        };
        let Some(tool) = ui.tool(messenger) else { return };
        let (to, text) = (to.text().trim().to_string(), text.text().to_string());
        let (who, from) = (to.clone(), account.clone());
        if response == "draft" {
            ui.work(
                move || tool.draft_create(&account, &to, &text, None),
                move |ui, answer| match answer {
                    Ok(saved) => ui.drafted_new(messenger, saved, &who),
                    Err(e) => ui.shell.toast(&omui::tr!("Couldn't save the draft: {}", said(&e))),
                },
            );
            return;
        }
        ui.work(
            move || tool.send_text(&account, &to, &text, None),
            move |ui, answer| match answer {
                Ok(sent) => {
                    ui.shell.toast(&omui::tr!("Sent to {}", who));
                    ui.sent_to_new(messenger, &from, &sent);
                }
                Err(e) => ui.shell.toast(&omui::tr!("Not sent: {}", said(&e))),
            },
        );
    });
    dialog.present(&ui.window);
    focus.grab_focus();
}

/// How an account stands, in a few words.
fn standing(messenger: Messenger, sync_running: bool, account: &tools::Account) -> String {
    if !account.linked {
        tr("Needs linking")
    } else if !sync_running {
        tr("Linked, but nothing is saving: its sync isn't running")
    } else if account.connected {
        tr("Connected")
    } else if let Some(problem) = account.problems.first() {
        one_line(problem)
    } else {
        omui::tr!("Connecting to {}", messenger.name())
    }
}

/// Says how every messenger's accounts stand, and offers the setup.
pub fn accounts(ui: &Rc<Ui>) {
    if ui.shell.dialog_open() {
        return;
    }
    let dialog = omui::Dialog::new(Some(""), Some(""));
    dialog.set_heading_translated("Accounts");
    dialog.set_body_translated(
        "Each messenger is kept by its own tool, which saves your chats to a folder. Set up links an account (a QR code to scan with your phone, or Telegram's login code) and turns the saving on, in a terminal.",
    );
    let column = gtk::Box::new(gtk::Orientation::Vertical, 12);
    dialog.set_extra_child(Some(column.upcast_ref()));
    dialog.set_content_size(520, -1);
    dialog.add_response("close", "_Close");
    dialog.set_response_translated("close", "_Close");
    dialog.add_response("setup", "_Set up…");
    dialog.set_response_translated("setup", "_Set up…");
    dialog.set_response_appearance("setup", omui::Appearance::Suggested);
    dialog.set_close_response("close");

    if ui.tools.is_empty() {
        let group = omui::Group::new("", "");
        group.add(
            &omui::Row::new(
                &tr("No messenger tool is installed"),
                &tr("Install wacli, tgcli or sigcli first."),
            )
            .widget,
        );
        column.append(&group.widget);
    }
    for tool in ui.tools.clone() {
        let messenger = tool.messenger;
        let group = omui::Group::new(messenger.name(), "");
        let checking = omui::Row::new(&tr("Checking…"), "");
        group.add(&checking.widget);
        column.append(&group.widget);
        omui::background(
            move || tool.doctor(),
            move |result| {
                group.remove(&checking.widget);
                match tools::flat(result) {
                    Ok(Standing { accounts, .. }) if accounts.is_empty() => {
                        group.add(&omui::Row::new(&tr("No account is linked"), "").widget);
                    }
                    Ok(Standing { sync_running, accounts }) => {
                        for account in &accounts {
                            let row =
                                omui::Row::new(&one_line(&account.name), &standing(messenger, sync_running, account));
                            group.add(&row.widget);
                        }
                    }
                    Err(e) => group.add(&omui::Row::new(&tr("Couldn't ask its tool"), &one_line(&said(&e))).widget),
                }
            },
        );
    }

    let weak = Rc::downgrade(ui);
    dialog.connect_response(move |_, response| {
        if response != "setup" {
            return;
        }
        let Some(ui) = weak.upgrade() else { return };
        match set_up() {
            Ok(()) => ui.shell.toast(&tr(
                "The setup is in a terminal. Messages picks up the account once it is linked.",
            )),
            Err(why) => ui.shell.toast(&why),
        }
    });
    dialog.present(&ui.window);
}

/// The setup script: the package's, or the checkout's beside a build of it.
fn setup_script() -> Option<PathBuf> {
    let mut places = vec![PathBuf::from("/usr/lib/messages/setup.sh")];
    if let Some(named) = std::env::var_os("MESSAGES_SETUP") {
        places.insert(0, PathBuf::from(named));
    }
    if let Ok(exe) = std::env::current_exe() {
        // app/target/<profile>/messages, in a checkout.
        places.extend(exe.ancestors().nth(4).map(|root| root.join("plugin/setup.sh")));
    }
    places.into_iter().find(|place| place.is_file())
}

/// Starts the setup in a terminal: Omarchy's floating one where there is one.
fn set_up() -> Result<(), String> {
    let script = setup_script().ok_or_else(|| {
        tr("The setup script is missing. Run `wacli auth`, `tgcli auth` or `sigcli auth` in a terminal.")
    })?;
    let script = script.to_string_lossy().to_string();
    let quoted = format!("'{}'", script.replace('\'', r"'\''"));
    let attempts: [(&str, Vec<String>); 2] = [
        (
            "omarchy-launch-floating-terminal-with-presentation",
            vec![format!("bash {quoted}")],
        ),
        ("xdg-terminal-exec", vec!["bash".into(), script.clone()]),
    ];
    for (program, args) in attempts {
        let started = Command::new(program)
            .args(&args)
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn();
        if let Ok(mut child) = started {
            // Reaped when it ends, without the window waiting for it.
            std::thread::spawn(move || {
                let _ = child.wait();
            });
            return Ok(());
        }
    }
    Err(omui::tr!(
        "No terminal could be started. Run this in one: bash {}",
        script
    ))
}

/// The archived chats the view leaves out, each with its way back.
pub fn archived(ui: &Rc<Ui>) {
    chat_list(
        ui,
        "Archived chats",
        "Archived on the messenger, on your phone too. A search finds them; Unarchive puts one back among the others.",
        &ui.inbox.borrow().archived(ui.view.get()),
        "Unarchive",
        // sigcli cannot take one out: that is done on the phone
        |chat| chat.messenger != Messenger::Signal,
        |ui, key, name, on_fail| ui.set_archived_with(key, name, false, Some(on_fail)),
    );
}

/// Lists the chats that were refused, each with the way back: refusing hides a chat everywhere else.
pub fn refused(ui: &Rc<Ui>) {
    chat_list(
        ui,
        "Refused chats",
        "These are hidden here and never count as unread; their messages are still saved. Let in makes one a chat like any other.",
        &ui.inbox.borrow().refused(),
        "Let in",
        |_| true,
        |ui, key, name, on_fail| ui.decided_with(key, name, "approve", Some(on_fail)),
    );
}

type ChatListAction = fn(&Rc<Ui>, &Key, &str, Box<dyn FnOnce()>);

/// A dialog that lists chats, each with a button that takes it out of the list where `offer` says it has one.
fn chat_list(
    ui: &Rc<Ui>,
    heading: &'static str,
    body: &'static str,
    chats: &[&Chat],
    button: &'static str,
    offer: fn(&Chat) -> bool,
    action: ChatListAction,
) {
    if ui.shell.dialog_open() {
        return;
    }
    let dialog = omui::Dialog::new(Some(""), Some(""));
    let group = omui::Group::new("", "");
    let button_label = omui::i18n::translate(button);
    let mut buttons = Vec::new();
    for chat in chats {
        let name = one_line(&chat.name);
        let row = omui::Row::new(
            &name,
            &format!("{} · {}", chat.messenger.name(), one_line(&chat.account)),
        );
        group.add(&row.widget);
        if !offer(chat) {
            continue;
        }
        let back = gtk::Button::builder()
            .label(&button_label)
            .valign(gtk::Align::Center)
            .build();
        buttons.push(back.downgrade());
        row.add_suffix(&back);
        let (weak, key, shown) = (Rc::downgrade(ui), chat.key(), row.widget.clone());
        back.connect_clicked(move |_| {
            if let Some(ui) = weak.upgrade() {
                shown.set_visible(false);
                let restore = shown.downgrade();
                action(
                    &ui,
                    &key,
                    &name,
                    Box::new(move || {
                        if let Some(row) = restore.upgrade() {
                            row.set_visible(true);
                        }
                    }),
                );
            }
        });
    }
    // The words are the callers' literals, which the catalog check reads there. One listener updates all buttons.
    dialog.bind(move |dialog| {
        dialog.set_heading(&omui::i18n::translate(heading));
        dialog.set_body(&omui::i18n::translate(body));
        let label = omui::i18n::translate(button);
        for back in &buttons {
            if let Some(back) = back.upgrade() {
                back.set_label(&label);
            }
        }
    });
    let (scroll, column) = omui::page(520);
    column.append(&group.widget);
    dialog.set_extra_child(Some(scroll.upcast_ref()));
    dialog.set_content_size(520, 360);
    dialog.add_response("close", "_Close");
    dialog.set_response_translated("close", "_Close");
    dialog.set_close_response("close");
    dialog.present(&ui.window);
}
