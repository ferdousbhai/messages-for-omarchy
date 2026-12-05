//! `messages <command>` as a program: the built binary against `dev/fake-tool`'s made-up chats, with no display to
//! open a window on and a home of its own.

use std::path::{Path, PathBuf};
use std::process::{Command, Output};

/// A folder with the three stand-in tools, a state folder for them and an empty home.
fn world(name: &str) -> PathBuf {
    let root = std::env::temp_dir().join(format!("messages-cli-{name}-{}", std::process::id()));
    let _ = std::fs::remove_dir_all(&root);
    for dir in ["bin", "state", "home/.claude"] {
        std::fs::create_dir_all(root.join(dir)).unwrap();
    }
    let fake = Path::new(env!("CARGO_MANIFEST_DIR")).join("dev/fake-tool");
    for tool in ["wacli", "tgcli", "sigcli"] {
        std::os::unix::fs::symlink(&fake, root.join("bin").join(tool)).unwrap();
    }
    root
}

fn messages(root: &Path, args: &[&str]) -> Output {
    Command::new(env!("CARGO_BIN_EXE_messages"))
        .args(args)
        .env_clear()
        .env("GHOST_SOURCES", root.join("sources"))
        .env("PATH", "/usr/bin:/bin")
        .env("HOME", root.join("home"))
        .env("MESSAGES_TOOLS_DIR", root.join("bin"))
        .env("MESSAGES_FAKE_STATE", root.join("state"))
        .output()
        .unwrap()
}

fn text(bytes: &[u8]) -> String {
    String::from_utf8_lossy(bytes).into_owned()
}

#[test]
fn lists_are_merged_and_a_chats_command_is_its_tools() {
    let root = world("lists");
    let chats = messages(&root, &["chats", "--unread"]);
    assert!(chats.status.success(), "{}", text(&chats.stderr));
    let answer: serde_json::Value = serde_json::from_slice(&chats.stdout).unwrap();
    let from: Vec<&str> = answer["data"]
        .as_array()
        .unwrap()
        .iter()
        .map(|row| row["messenger"].as_str().unwrap())
        .collect();
    assert_eq!(from, ["whatsapp", "whatsapp", "telegram", "signal"]);
    assert_eq!(text(&messages(&root, &["screener", "--count"]).stdout), "2\n");
    assert_eq!(
        text(&messages(&root, &["search", "hike", "--ids-only"]).stdout),
        "3-1\n3-0\n"
    );
    let doctor = text(&messages(&root, &["doctor", "--styled"]).stdout);
    assert!(
        doctor.contains("WhatsApp: sync running\n  Home: connected\n") && doctor.contains("Home: not linked"),
        "{doctor}"
    );

    // What was shown is said for Ghost, a line a row and no more, each under the tool whose `open` takes its id.
    std::fs::remove_file(root.join("sources")).unwrap();
    messages(&root, &["chats", "--limit", "2"]);
    messages(&root, &["search", "hike", "--limit", "1"]);
    messages(&root, &["screener"]);
    messages(&root, &["read", "--chat", "nobody"]);
    let said = std::fs::read_to_string(root.join("sources")).unwrap();
    let said: Vec<serde_json::Value> = said.lines().map(|line| serde_json::from_str(line).unwrap()).collect();
    let ids: Vec<(&str, &str)> = said
        .iter()
        .map(|line| (line["app"].as_str().unwrap(), line["id"].as_str().unwrap()))
        .collect();
    assert_eq!(
        ids,
        [
            ("wacli", "Home/14155550100@s.whatsapp.net"),
            ("wacli", "Home/6281111111111@s.whatsapp.net"),
            ("sigcli", "Home/3#3-1"),
            ("wacli", "Home/6281111111111@s.whatsapp.net"),
            ("tgcli", "Home/chat9"),
        ]
    );
    assert_eq!(said[0]["text"], "at one");
    assert!(said[0].get("from").is_none() && said[0]["at"].as_i64().unwrap() > 0 && said[0]["how"] == "listed");
    assert_eq!(said[2]["title"], "Kim Park");
    assert!(said[3].get("text").is_none() && said[3].get("at").is_none());

    // What the tool prints is what is printed, and how it exits is how this does.
    let read = messages(&root, &["read", "--chat", "Kim Park", "--limit", "1"]);
    let answer: serde_json::Value = serde_json::from_slice(&read.stdout).unwrap();
    assert_eq!(answer["data"][0]["text"], "Photos from the hike are up");
    let missing = messages(&root, &["read", "--chat", "3", "--messenger", "telegram"]);
    assert_eq!(missing.status.code(), Some(1));
    assert!(
        text(&missing.stderr).contains("no saved chat is"),
        "{}",
        text(&missing.stderr)
    );

    // A draft is written, found among every messenger's and sent by its id; each went to the chat's own tool.
    assert!(
        messages(
            &root,
            &["draft", "create", "--to", "Sam Rivera", "--message", "On my way"]
        )
        .status
        .success()
    );
    assert_eq!(
        text(&messages(&root, &["draft", "list", "--ids-only"]).stdout),
        "Home/user7\n"
    );
    assert!(messages(&root, &["draft", "send", "Home/user7"]).status.success());
    assert!(messages(&root, &["mark-read", "--chat", "Dana Lee"]).status.success());
    assert!(messages(&root, &["open", "Home/3"]).status.success());
    assert_eq!(
        std::fs::read_to_string(root.join("state/log")).unwrap(),
        "tgcli draft create Home/user7 \"On my way\"\ntgcli draft send Home/user7 \"On my way\" \n\
         wacli mark-read 14155550100@s.whatsapp.net\nsigcli open Home/3\n"
    );
    std::fs::remove_dir_all(&root).unwrap();
}

#[test]
fn a_watch_with_no_sync_anywhere_says_so_of_each() {
    let root = world("watch");
    let late: String = ["wacli", "tgcli", "sigcli"]
        .iter()
        .map(|tool| format!("{{\"tool\":\"{tool}\",\"sync_from\":3600,\"bar\":false}}\n"))
        .collect();
    std::fs::write(root.join("state/script"), late).unwrap();
    let watch = messages(&root, &["watch"]);
    assert_eq!(watch.status.code(), Some(7));
    let said = text(&watch.stderr);
    for tool in ["wacli", "tgcli", "sigcli"] {
        assert!(
            said.contains(&format!("{tool}: Error: no `{tool} sync --follow` is running")),
            "{said}"
        );
    }
    std::fs::remove_dir_all(&root).unwrap();
}

#[test]
fn the_skill_is_installed_once_and_only_its_own_is_removed() {
    let root = world("skill");
    let home = root.join("home");
    let installed = messages(&root, &["skill", "install"]);
    assert!(installed.status.success(), "{}", text(&installed.stderr));
    let skill = std::fs::read_to_string(home.join(".agents/skills/messages/SKILL.md")).unwrap();
    assert!(skill.starts_with("---\nname: messages\n"));
    assert_eq!(skill, text(&messages(&root, &["skill", "show"]).stdout));
    // Claude Code reads it through a link.
    assert_eq!(
        std::fs::read_to_string(home.join(".claude/skills/messages/SKILL.md")).unwrap(),
        skill
    );
    assert!(messages(&root, &["skill", "install"]).status.success());
    // One an older build installed is brought up to this build's by the next command, whatever it is.
    let (file, marker) = (
        home.join(".agents/skills/messages/SKILL.md"),
        home.join(".agents/skills/messages/.managed-by-messages"),
    );
    std::fs::write(&file, "an older build's").unwrap();
    std::fs::write(&marker, "revision 0\n").unwrap();
    messages(&root, &["help"]);
    assert_eq!(std::fs::read_to_string(&file).unwrap(), skill);
    assert_ne!(std::fs::read_to_string(&marker).unwrap(), "revision 0\n");
    assert!(messages(&root, &["skill", "remove"]).status.success());
    assert!(
        !home.join(".agents/skills/messages").exists()
            && home.join(".claude/skills/messages").symlink_metadata().is_err()
    );

    // A skill of that name somebody wrote is left alone, and kept aside when it is replaced on purpose.
    std::fs::create_dir_all(home.join(".agents/skills/messages")).unwrap();
    std::fs::write(home.join(".agents/skills/messages/SKILL.md"), "mine").unwrap();
    assert_eq!(messages(&root, &["skill", "install"]).status.code(), Some(1));
    assert_eq!(messages(&root, &["skill", "remove"]).status.code(), Some(1));
    assert_eq!(
        std::fs::read_to_string(home.join(".agents/skills/messages/SKILL.md")).unwrap(),
        "mine"
    );
    let forced = text(&messages(&root, &["skill", "install", "--force"]).stdout);
    assert!(forced.contains("kept the previous skill as"), "{forced}");
    std::fs::remove_dir_all(&root).unwrap();
}
