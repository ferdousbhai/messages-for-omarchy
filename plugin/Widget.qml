// Messages in the bar: how every messenger's sync stands, for every linked
// account, lit when a chat has messages you haven't read on any device. Each
// tool of Messages for Omarchy (wacli for WhatsApp, tgcli for Telegram,
// sigcli for Signal) writes a line to a small file of its own in the session's runtime
// directory whenever that changes, and every half minute (internal/bar),
// and this watches the files: nothing here talks to a messenger, and nothing
// here polls. A line gone old means that sync is gone; a messenger with no
// line isn't shown.
//
// A click drops a card from the bar (Card.qml): each messenger's accounts,
// the names of the chats with unread messages, and what can be done about
// them. It shows names and counts only, never a word of a message, and
// nothing in it marks a chat read.
//
// This widget is installed apart from the packages, so it reads a line from
// an older or newer tool too: a field it doesn't find counts as empty.
import QtQuick
import Quickshell
import Quickshell.Io
import qs.Commons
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
  // Where the lines are; a preview of the widget points it elsewhere.
  property string folder: Quickshell.env("XDG_RUNTIME_DIR") + "/messages"
  // What the card shows of one account at most. The names are other
  // people's, and the line is only a file: neither is trusted to be short.
  readonly property int chatsNamed: 8
  readonly property int nameLength: 120
  readonly property int accountsShown: 12

  // One messenger: its line, { at, folder, accounts: [{ name, state, unread,
  // chats: [{ name }] }] } as its sync last wrote it to <folder>/<file>.json.
  component Messenger: Item {
    id: one
    required property string file
    required property string name
    // The program that saves it, and whether that is installed.
    required property string tool
    required property var installed
    required property string folder
    required property int oldAfter
    required property int chatsNamed
    required property int nameLength
    required property int accountsShown
    property var said: ({})
    property bool fresh: false
    readonly property var accounts: fresh && Array.isArray(said.accounts) ? said.accounts.slice(0, accountsShown) : []
    readonly property bool saving: accounts.length > 0
    // In the card: saving, or there to be turned on.
    readonly property bool shown: saving || installed.indexOf(tool) >= 0
    // Its accounts for the card: { name, state, unread, chats: [name], more },
    // where chats are the first unread ones by name and more is how many
    // unread chats go unnamed after them. A tool from before 0.29.0 names
    // none, and then the count alone is shown.
    readonly property var rows: {
      var out = []
      for (let i = 0; i < accounts.length; i++) {
        const account = accounts[i] && typeof accounts[i] === "object" ? accounts[i] : {}
        const unread = Math.max(0, Math.floor(Number(account.unread) || 0))
        const chats = []
        const named = Array.isArray(account.chats) ? account.chats : []
        for (let j = 0; j < named.length && chats.length < chatsNamed; j++) {
          const name = named[j] && typeof named[j].name === "string" ? named[j].name.slice(0, nameLength) : ""
          if (name !== "") chats.push(name)
        }
        out.push({
          name: String(account.name === undefined ? "" : account.name).slice(0, nameLength),
          state: String(account.state || ""),
          unread: unread,
          chats: chats,
          more: chats.length > 0 ? Math.max(0, unread - chats.length) : 0
        })
      }
      return out
    }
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

  Messenger {
    id: whatsapp
    file: "whatsapp"; name: "WhatsApp"; tool: "wacli"; installed: root.installed; folder: root.folder
    oldAfter: root.oldAfter; chatsNamed: root.chatsNamed; nameLength: root.nameLength; accountsShown: root.accountsShown
  }
  Messenger {
    id: signal
    file: "signal"; name: "Signal"; tool: "sigcli"; installed: root.installed; folder: root.folder
    oldAfter: root.oldAfter; chatsNamed: root.chatsNamed; nameLength: root.nameLength; accountsShown: root.accountsShown
  }
  Messenger {
    id: telegram
    file: "telegram"; name: "Telegram"; tool: "tgcli"; installed: root.installed; folder: root.folder
    oldAfter: root.oldAfter; chatsNamed: root.chatsNamed; nameLength: root.nameLength; accountsShown: root.accountsShown
  }
  readonly property var messengers: [whatsapp, signal, telegram]
  readonly property var saving: messengers.filter(function(m) { return m.saving })
  // The card's sections: those, and the ones installed with no sync running.
  readonly property var shown: messengers.filter(function(m) { return m.shown })

  // A watch tells of its file changing and, through the folder, of the file
  // arriving, being replaced or removed, but only in a folder that is there
  // as the watch is set. A sync makes the folder with its first line, which
  // at login may be after the bar starts: so the folder is made here first,
  // and reading the files again sets the watches anew.
  //
  // The same run says which of the tools are installed, a name to a line,
  // for the card to offer turning on a messenger that isn't saving. It runs
  // as the widget starts and each time the card opens, never on a timer.
  property var installed: []
  property var lookup: ["sh", "-c", 'mkdir -p -m 700 "$1"; for tool in wacli tgcli sigcli; do command -v "$tool" >/dev/null 2>&1 && echo "$tool"; done; true', "sh", root.folder]
  function look() { looking.running = true }
  Process {
    id: looking
    running: true
    command: root.lookup
    stdout: StdioCollector {
      onStreamFinished: root.installed = String(text).split("\n").filter(function(tool) { return tool !== "" }).slice(0, 8)
    }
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

  // The card, open or not; the shell closes it by close() on a click
  // anywhere else.
  property bool popupOpen: false
  function close() { popupOpen = false }
  onPopupOpenChanged: if (popupOpen) look()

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

  // The card's one line under its title: what wants a person first, then
  // the unread chats, then how the saving goes.
  readonly property string summary: {
    if (shown.length === 0) return strings.t("summary.none")
    var parts = []
    var linking = saving.filter(function(m) { return m.count("unlinked") > 0 })
    if (linking.length === 1) parts.push(strings.t("summary.link").arg(linking[0].name))
    else if (unlinked > 0) parts.push(strings.tn("summary.links", unlinked).arg(unlinked))
    var halted = saving.filter(function(m) { return m.count("stopped") > 0 })
    if (halted.length === 1) parts.push(strings.t("summary.stopped").arg(halted[0].name))
    else if (halted.length > 1) parts.push(strings.tn("summary.stops", ended - unlinked).arg(ended - unlinked))
    if (unread > 0) parts.push(strings.tn("summary.unread", unread).arg(unread))
    var off = shown.filter(function(m) { return !m.saving })
    if (saving.length === 0) parts.push(strings.t("summary.nothing"))
    else if (off.length === 1) parts.push(strings.t("summary.off").arg(off[0].name))
    else if (off.length > 1) parts.push(strings.tn("summary.offs", off.length).arg(off.length))
    else if (state_ === "connecting") parts.push(strings.t("summary.connecting"))
    else if (ended === 0) parts.push(strings.t("summary.saving"))
    return parts.join(strings.t("between messengers"))
  }

  // An account's standing in the card, in a word or two.
  function brief(row) {
    if (row.state === "connected" && row.unread > 0) return strings.t("unread").arg(row.unread)
    return strings.t("card.state." + row.state, row.state)
  }

  // For a shell: the argument whole, whatever is in it.
  function quoted(text) {
    return "'" + String(text).replace(/'/g, "'\\''") + "'"
  }

  // What the card's buttons run. No name of a chat or an account is ever
  // part of a command: a messenger goes by its own fixed word, and its
  // folder, as its sync wrote it, whole and quoted.
  readonly property string here: decodeURIComponent(Qt.resolvedUrl(".").toString().replace(/^file:\/\//, "").replace(/\/+$/, ""))
  function run(command) {
    popupOpen = false
    if (root.bar) root.bar.run(command)
  }
  // The messenger's own app, as Omarchy starts it (open.sh); an unread chat
  // is read there, which is what marks it read.
  function openApp(m) {
    run("bash " + quoted(here + "/open.sh") + " " + m.file + " " + quoted(m.said.folder || ""))
  }
  function openFolder(m) {
    if (m.said.folder) run("xdg-open " + quoted(m.said.folder))
  }
  // Linking an account and turning the saving on, in a terminal, where the
  // QR code shows (setup.sh).
  function setUp() {
    run("omarchy-launch-floating-terminal-with-presentation " + quoted("bash " + quoted(here + "/setup.sh")))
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
      if (mouseButton === Qt.LeftButton) root.popupOpen = !root.popupOpen
    }
  }

  // The card's content, for whoever looks at it without the popup around it.
  property alias panel: card

  PopupCard {
    id: popup
    anchorItem: root
    bar: root.bar
    owner: root
    open: root.popupOpen
    contentWidth: popup.fittedContentWidth(Style.space(340))
    contentHeight: popup.fittedContentHeight(card.implicitHeight)

    // On a screen too short for everything, the card scrolls.
    Flickable {
      anchors.fill: parent
      contentWidth: width
      contentHeight: card.implicitHeight
      clip: true
      boundsBehavior: Flickable.StopAtBounds
      flickableDirection: Flickable.VerticalFlick
      interactive: contentHeight > height

      Card {
        id: card
        width: parent.width
        widget: root
        words: strings
      }
    }
  }
}
