// WhatsApp in the bar: how wacli's sync stands for every linked account, lit
// when a chat has messages you haven't read on any device. `wacli sync
// --follow` writes a line to a small file in the session's runtime directory
// whenever that changes, and every half minute (cmd/wacli/bar.go), and this
// watches the file: nothing here talks to WhatsApp, and nothing here polls.
// A line gone old means the sync is gone.
//
// This widget is installed apart from the wacli package, so it reads a line
// from an older or newer wacli too: a field it doesn't find counts as empty.
import QtQuick
import Quickshell
import Quickshell.Io
import qs.Commons as Commons
import qs.Ui

BarWidget {
  id: root
  moduleName: "ferdousbhai.wacli"
  implicitWidth: button.implicitWidth
  implicitHeight: button.implicitHeight

  // The sync says the same again every 30 seconds; a line this old, in
  // seconds, was left by one that was killed.
  readonly property int oldAfter: 120
  readonly property string folder: Quickshell.env("XDG_RUNTIME_DIR") + "/wacli"

  // { at, folder, accounts: [{ name, state, unread }] } as the sync last wrote it
  property var said: ({})
  property bool fresh: false
  readonly property var accounts: fresh && Array.isArray(said.accounts) ? said.accounts : []

  // Chats with unread messages, over every account.
  readonly property int unread: {
    var n = 0
    for (let i = 0; i < accounts.length; i++) n += Number(accounts[i].unread) || 0
    return n
  }
  // Accounts only a person can bring back: unlinked on the phone, or stopped
  // by WhatsApp.
  readonly property int ended: count("unlinked") + count("stopped")
  // stopped: no sync, or no account in it. attention: an account needs you.
  // unread, connecting and saving are a running sync's.
  readonly property string state_: accounts.length === 0 ? "stopped"
    : ended > 0 ? "attention"
    : unread > 0 ? "unread"
    : count("connected") < accounts.length ? "connecting"
    : "saving"

  function count(state) {
    var n = 0
    for (let i = 0; i < accounts.length; i++) if (accounts[i].state === state) n++
    return n
  }

  function read(text) {
    try { root.said = JSON.parse(text) } catch (e) { root.said = {} }
    if (!root.said || typeof root.said !== "object") root.said = {}
    var left = Number(root.said.at) > 0 ? Number(root.said.at) + root.oldAfter - Date.now() / 1000 : 0
    root.fresh = left > 0
    // Nothing tells of a sync that was killed, so the line's own age has
    // to: one timer, set for the moment this line goes old, which a living
    // sync's next line sets again long before it runs out.
    if (root.fresh) {
      old.interval = Math.ceil(left * 1000)
      old.restart()
    } else {
      old.stop()
    }
  }

  // The watch tells of the file changing and, through its folder, of the
  // file arriving, being replaced or removed, but only in a folder that is
  // there as the watch is set. The sync makes the folder with its first
  // line, which at login may be after the bar starts: so the folder is made
  // here first, once, and reading the file again sets the watch anew.
  Process {
    running: true
    command: ["mkdir", "-p", "-m", "700", root.folder]
    onExited: file.reload()
  }
  FileView {
    id: file
    path: root.folder + "/bar.json"
    watchChanges: true
    printErrors: false
    onLoaded: root.read(file.text())
    onLoadFailed: root.read("")
    onFileChanged: reload()
  }
  // Runs out only when no line came in time. It reads the file once more
  // before believing that: should the watch itself have been lost (the sync
  // replaces the file with each line), a living sync's line is found and
  // waited on again.
  Timer {
    id: old
    onTriggered: file.reload()
  }

  // The widget's words, in the language picked in Omarchy and followed as it
  // changes (i18n/en.json and its translations).
  Commons.Translations { id: strings; directory: Qt.resolvedUrl("i18n") }

  // The bar's tooltip may read its text as markup, and an account's name is
  // its folder's, which anyone can rename: angle brackets are shown as
  // look-alikes, never as a tag.
  function plain(text) {
    return String(text).replace(/</g, "‹").replace(/>/g, "›")
  }

  // What one account has to say: its unread chats while it is connected,
  // else how it stands.
  function standing(account) {
    var n = Number(account.unread) || 0
    if (account.state === "connected") return n > 0 ? strings.t("unread").arg(n) : strings.t("state.connected")
    return strings.t("state." + account.state, String(account.state || ""))
  }

  // One account speaks for itself; several are named.
  readonly property string words: {
    if (accounts.length === 0) return strings.t("state.not running")
    if (accounts.length === 1) return standing(accounts[0])
    var parts = []
    for (let i = 0; i < accounts.length; i++)
      parts.push(strings.t("account").arg(plain(accounts[i].name)).arg(standing(accounts[i])))
    return parts.join(strings.t("between"))
  }

  // For a shell: the argument whole, whatever is in it.
  function quoted(text) {
    return "'" + String(text).replace(/'/g, "'\\''") + "'"
  }

  WidgetButton {
    id: button
    anchors.fill: parent
    bar: root.bar
    text: "󰖣"
    // The bar's own active colour, as the Agents and Microphone widgets
    // turn: something here wants a look.
    active: root.state_ === "unread" || root.state_ === "attention"
    dimmed: root.state_ === "stopped" || root.state_ === "connecting"
    tooltipText: strings.t("tooltip").arg(root.words)
    onPressed: function(mouseButton) {
      if (!root.bar) return
      // With nothing saving, or an account to link again, a click sets
      // that right in a terminal, where the QR code shows; else it opens
      // the WhatsApp folder.
      if (root.state_ === "stopped" || root.count("unlinked") > 0 || !root.said.folder)
        root.bar.run("omarchy-launch-floating-terminal-with-presentation " + root.quoted("bash " + root.quoted(Qt.resolvedUrl("setup.sh").toString().replace(/^file:\/\//, ""))))
      else
        root.bar.run("xdg-open " + root.quoted(root.said.folder))
    }
  }
}
