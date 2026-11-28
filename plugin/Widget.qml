// Messages in the bar: how every messenger's sync stands, for every linked
// account, lit when a chat has messages you haven't read on any device. Each
// tool of Messages for Omarchy (wacli for WhatsApp, tgcli for Telegram,
// sigcli for Signal) writes a line to a small file of its own in the session's runtime
// directory whenever that changes, and every half minute (internal/bar),
// and this watches the files: nothing here talks to a messenger, and nothing
// here polls. A line gone old means that sync is gone; a messenger with no
// line isn't shown.
//
// This widget is installed apart from the packages, so it reads a line from
// an older or newer tool too: a field it doesn't find counts as empty.
import QtQuick
import Quickshell
import Quickshell.Io
import qs.Commons as Commons
import qs.Ui

BarWidget {
  id: root
  moduleName: "ferdousbhai.messages"
  implicitWidth: button.implicitWidth
  implicitHeight: button.implicitHeight

  // A sync says the same again every 30 seconds; a line this old, in
  // seconds, was left by one that was killed.
  readonly property int oldAfter: 120
  readonly property string folder: Quickshell.env("XDG_RUNTIME_DIR") + "/messages"

  // One messenger: its line, { at, folder, accounts: [{ name, state, unread }] }
  // as its sync last wrote it to <folder>/<file>.json.
  component Messenger: Item {
    id: one
    required property string file
    required property string name
    required property string folder
    required property int oldAfter
    property var said: ({})
    property bool fresh: false
    readonly property var accounts: fresh && Array.isArray(said.accounts) ? said.accounts : []
    readonly property bool saving: accounts.length > 0
    // Chats with unread messages, over its accounts.
    readonly property int unread: {
      var n = 0
      for (let i = 0; i < accounts.length; i++) n += Number(accounts[i].unread) || 0
      return n
    }
    function count(state) {
      var n = 0
      for (let i = 0; i < accounts.length; i++) if (accounts[i].state === state) n++
      return n
    }
    function read(text) {
      try { one.said = JSON.parse(text) } catch (e) { one.said = {} }
      if (!one.said || typeof one.said !== "object") one.said = {}
      var left = Number(one.said.at) > 0 ? Number(one.said.at) + one.oldAfter - Date.now() / 1000 : 0
      one.fresh = left > 0
      // Nothing tells of a sync that was killed, so the line's own age has
      // to: one timer, set for the moment this line goes old, which a
      // living sync's next line sets again long before it runs out.
      if (one.fresh) {
        old.interval = Math.ceil(left * 1000)
        old.restart()
      } else {
        old.stop()
      }
    }
    function reload() { view.reload() }
    FileView {
      id: view
      path: one.folder + "/" + one.file + ".json"
      watchChanges: true
      printErrors: false
      onLoaded: one.read(view.text())
      onLoadFailed: one.read("")
      onFileChanged: reload()
    }
    // Runs out only when no line came in time. It reads the file once more
    // before believing that: should the watch itself have been lost (a sync
    // replaces the file with each line), a living sync's line is found and
    // waited on again.
    Timer {
      id: old
      onTriggered: view.reload()
    }
  }

  Messenger { id: whatsapp; file: "whatsapp"; name: "WhatsApp"; folder: root.folder; oldAfter: root.oldAfter }
  Messenger { id: signal; file: "signal"; name: "Signal"; folder: root.folder; oldAfter: root.oldAfter }
  Messenger { id: telegram; file: "telegram"; name: "Telegram"; folder: root.folder; oldAfter: root.oldAfter }
  readonly property var messengers: [whatsapp, signal, telegram]
  readonly property var saving: messengers.filter(function(m) { return m.saving })

  // A watch tells of its file changing and, through the folder, of the file
  // arriving, being replaced or removed, but only in a folder that is there
  // as the watch is set. A sync makes the folder with its first line, which
  // at login may be after the bar starts: so the folder is made here first,
  // once, and reading the files again sets the watches anew.
  Process {
    running: true
    command: ["mkdir", "-p", "-m", "700", root.folder]
    onExited: root.reloadAll()
  }
  function reloadAll() {
    for (let i = 0; i < messengers.length; i++) messengers[i].reload()
  }

  function total(what) {
    var n = 0
    for (let i = 0; i < saving.length; i++) n += what(saving[i])
    return n
  }
  // Chats with unread messages, over every messenger and account.
  readonly property int unread: total(function(m) { return m.unread })
  readonly property int accounts: total(function(m) { return m.accounts.length })
  // Accounts only a person can bring back: unlinked on the phone, or stopped
  // by the service.
  readonly property int unlinked: total(function(m) { return m.count("unlinked") })
  readonly property int ended: unlinked + total(function(m) { return m.count("stopped") })
  // stopped: nothing is saving. attention: an account needs you. unread,
  // connecting and saving are running syncs'.
  readonly property string state_: saving.length === 0 ? "stopped"
    : ended > 0 ? "attention"
    : unread > 0 ? "unread"
    : total(function(m) { return m.count("connected") }) < accounts ? "connecting"
    : "saving"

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

  // A messenger's one account speaks for itself; several are named.
  function said(m) {
    if (m.accounts.length === 1) return standing(m.accounts[0])
    var parts = []
    for (let i = 0; i < m.accounts.length; i++)
      parts.push(strings.t("account").arg(plain(m.accounts[i].name)).arg(standing(m.accounts[i])))
    return parts.join(strings.t("between accounts"))
  }

  // Every messenger that is saving, by name.
  readonly property string words: {
    if (saving.length === 0) return strings.t("not saving")
    var parts = []
    for (let i = 0; i < saving.length; i++) parts.push(strings.t("messenger").arg(saving[i].name).arg(said(saving[i])))
    return parts.join(strings.t("between messengers"))
  }

  // The folder a click opens: the first messenger's with unread chats, else
  // the first that is saving.
  readonly property string opens: {
    for (let i = 0; i < saving.length; i++) if (saving[i].unread > 0 && saving[i].said.folder) return saving[i].said.folder
    for (let i = 0; i < saving.length; i++) if (saving[i].said.folder) return saving[i].said.folder
    return ""
  }

  // For a shell: the argument whole, whatever is in it.
  function quoted(text) {
    return "'" + String(text).replace(/'/g, "'\\''") + "'"
  }

  WidgetButton {
    id: button
    anchors.fill: parent
    bar: root.bar
    text: "󰍡"
    // The bar's own active colour, as the Agents and Microphone widgets
    // turn: something here wants a look.
    active: root.state_ === "unread" || root.state_ === "attention"
    dimmed: root.state_ === "stopped" || root.state_ === "connecting"
    tooltipText: root.words
    onPressed: function(mouseButton) {
      if (!root.bar) return
      // With nothing saving, or an account to link again, a click sets
      // that right in a terminal, where the QR code shows; else it opens
      // the messenger's folder.
      if (root.state_ === "stopped" || root.unlinked > 0 || root.opens === "")
        root.bar.run("omarchy-launch-floating-terminal-with-presentation " + root.quoted("bash " + root.quoted(Qt.resolvedUrl("setup.sh").toString().replace(/^file:\/\//, ""))))
      else
        root.bar.run("xdg-open " + root.quoted(root.opens))
    }
  }
}
