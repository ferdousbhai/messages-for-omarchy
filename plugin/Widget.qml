// Messages in the bar: how many chats hold messages you haven't read on any
// device, over every messenger and account, lit when there are some, when
// someone waits in the Screener, or when an account needs you. Each
// tool of Messages for Omarchy (wacli for WhatsApp, tgcli for Telegram,
// sigcli for Signal, gmsgcli for Google Messages, imsgcli for iMessage) writes a line to a small file
// of its own in the session's runtime
// directory whenever that changes, and every half minute (internal/bar),
// and this watches the files: nothing here talks to a messenger, and nothing
// here polls. A line gone old means that sync is gone; a messenger with no
// line isn't shown.
//
// A click drops a card from the bar (Card.qml): the chats with unread
// messages, newest first whatever their messenger, each as who it is and the
// start of its newest message, and the buttons that open the Messages app or
// its Screener. A click on a chat opens that chat in the app. Nothing in it
// marks a chat read or decides one. Where no tool or no app is installed, it
// says so, and its button opens the install page in the browser; nothing is
// installed from here.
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

  // Where the lines are.
  property string folder: Quickshell.env("XDG_RUNTIME_DIR") !== "" ? Quickshell.env("XDG_RUNTIME_DIR") + "/messages" : ""
  // A sync says the same again every 30 seconds; a line this old, in
  // seconds, was left by one that was killed.
  property int oldAfter: 120
  // What the card names at most.
  readonly property int chatsShown: 6

  // One messenger: its line, { at, folder, accounts: [{ name, state, unread,
  // chats: [{ name, at, id, from, kind, text }], waiting }] } as its sync
  // last wrote it to <folder>/<file>.json.
  component Messenger: Item {
    id: one
    required property string file
    required property string name
    // The program that saves it, and whether that is installed.
    required property string tool
    required property var installed
    required property string folder
    // A sync says the same again every 30 seconds; a line this old, in
    // seconds, was left by one that was killed.
    property int oldAfter: 120
    // What is read of one account. The names and the messages are other
    // people's, and the line is only a file: neither is trusted to be short.
    readonly property int chatsNamed: 20
    readonly property int textLength: 160
    readonly property int idLength: 256
    readonly property int nameLength: 120
    // An account's folder is handed to open.sh whole, and no folder's name is
    // longer than this.
    readonly property int folderLength: 255
    // More unread chats than any account has: a number past it is no count.
    readonly property int unreadMost: 999999
    readonly property int accountsShown: 12
    property var said: ({})
    property string lastPayload: ""
    property bool fresh: false
    // The last line's time, and when a line with that time was first read.
    property real lastAt: 0
    property real firstRead: 0
    readonly property var accounts: fresh && Array.isArray(said.accounts) ? said.accounts.slice(0, accountsShown) : []
    readonly property bool saving: rows.length > 0
    // In the card: saving, or there to be turned on.
    readonly property bool shown: saving || installed.indexOf(tool) >= 0
    // Its accounts: { name, state, unread, chats: [{ name, at, id, from, kind,
    // text }], waiting }, where chats are the unread ones the line names
    // (at: when each was last written to, in unix seconds; id: the chat, for
    // opening it; from, kind and text: its newest message) and waiting is
    // how many chats wait in the Screener. A tool from before 0.29.0 names
    // none, and one from before 0.30.0 gives a name and nothing else: what
    // is missing is 0 or "". Everything below is worked out from these, never
    // from the line itself: an account that is no object is passed over, and
    // a count is a whole number from 0 to unreadMost.
    readonly property var rows: {
      var out = []
      const count = function(value) {
        const n = Math.floor(Number(value))
        return n > 0 ? Math.min(n, one.unreadMost) : 0
      }
      const text = function(value, most) { return typeof value === "string" ? value.slice(0, most) : "" }
      const cleanArg = function(value, most) {
        if (typeof value !== "string" || value.length > most || /[\x00-\x1f\x7f]/.test(value)) return ""
        return value
      }
      for (let i = 0; i < accounts.length; i++) {
        const account = accounts[i]
        if (!account || typeof account !== "object") continue
        const unread = count(account.unread)
        const chats = []
        const named = Array.isArray(account.chats) ? account.chats : []
        for (let j = 0; j < named.length && chats.length < chatsNamed; j++) {
          const name = named[j] && typeof named[j].name === "string" ? named[j].name.slice(0, nameLength) : ""
          if (name === "") continue
          chats.push({
            name: name,
            at: Math.max(0, Math.floor(Number(named[j].at) || 0)),
            id: cleanArg(named[j].id, idLength),
            from: text(named[j].from, nameLength),
            kind: text(named[j].kind, 16),
            text: text(named[j].text, textLength)
          })
        }
        const folder = String(account.name === undefined ? "" : account.name)
        out.push({
          // name is for showing; folder is what open.sh is handed, whole, or
          // "" where no folder could be so long or holds control characters.
          name: folder.slice(0, nameLength),
          folder: cleanArg(folder, folderLength),
          state: typeof account.state === "string" ? account.state.slice(0, 32) : "",
          unread: unread,
          chats: chats,
          waiting: count(account.waiting)
        })
      }
      return out
    }
    // Chats with unread messages, over its accounts (excluding stopped/unlinked ones).
    readonly property int unread: {
      var n = 0
      for (let i = 0; i < rows.length; i++)
        if (rows[i].state !== "unlinked" && rows[i].state !== "stopped") n += rows[i].unread
      return n
    }
    // Chats waiting in the Screener, over its accounts.
    readonly property int waiting: {
      var n = 0
      for (let i = 0; i < rows.length; i++) n += rows[i].waiting
      return n
    }
    function count(state) {
      var n = 0
      for (let i = 0; i < rows.length; i++) if (rows[i].state === state) n++
      return n
    }
    function read(text) {
      var parsed = {}
      try { parsed = JSON.parse(text) } catch (e) { parsed = {} }
      if (!parsed || typeof parsed !== "object") parsed = {}
      // A line goes old oldAfter seconds after its own time, or after it was
      // first read, whichever comes first: a line that says it was written
      // in the future is believed no longer than a line written now.
      const at = Number(parsed.at)
      const now = Date.now() / 1000
      if (at !== one.lastAt) {
        one.lastAt = at
        one.firstRead = now
      }
      var left = at > 0 ? Math.min(at, one.firstRead) + one.oldAfter - now : 0
      // Skip reassigning `said` on 30-second heartbeats whose content (other
      // than `at`) is identical, so QML bindings and card delegates stay put.
      const payload = JSON.stringify({ folder: parsed.folder, accounts: parsed.accounts })
      if (payload !== one.lastPayload) {
        one.lastPayload = payload
        one.said = parsed
      }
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
      path: one.folder !== "" ? one.folder + "/" + one.file + ".json" : ""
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
    file: "whatsapp"; name: "WhatsApp"; tool: "wacli"; installed: root.installed; folder: root.folder; oldAfter: root.oldAfter
  }
  Messenger {
    id: signal
    file: "signal"; name: "Signal"; tool: "sigcli"; installed: root.installed; folder: root.folder; oldAfter: root.oldAfter
  }
  Messenger {
    id: telegram
    file: "telegram"; name: "Telegram"; tool: "tgcli"; installed: root.installed; folder: root.folder; oldAfter: root.oldAfter
  }
  Messenger {
    id: googleMessages
    file: "google-messages"; name: "Google Messages"; tool: "gmsgcli"; installed: root.installed; folder: root.folder; oldAfter: root.oldAfter
  }
  Messenger {
    id: imessage
    file: "imessage"; name: "iMessage"; tool: "imsgcli"; installed: root.installed; folder: root.folder; oldAfter: root.oldAfter
  }
  readonly property var messengers: [whatsapp, signal, telegram, googleMessages, imessage]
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
  // for the card to offer setting up a messenger that isn't saving, and
  // whether the Messages app is (the `messages` package), which is what the
  // card opens where it is. It runs as the widget starts and each time the
  // card opens, never on a timer.
  property var installed: []
  readonly property bool app: installed.indexOf("messages") >= 0
  property var lookup: ["sh", "-c", '[ -n "$1" ] && mkdir -p -m 700 "$1"; for tool in wacli tgcli sigcli gmsgcli imsgcli messages; do command -v "$tool" >/dev/null 2>&1 && echo "$tool"; done; true', "sh", root.folder]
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
  // Chats waiting in the Screener for a yes or a no.
  readonly property int waiting: total(function(m) { return m.waiting })
  // The bar's number: the unread chats, and no more digits than a bar has
  // room for.
  readonly property string count: unread <= 0 ? "" : unread > 99 ? "99+" : String(unread)
  // The unread chats the lines name, every messenger's in one list, the one
  // written to last first: { name, said, messenger, account, id }. said is
  // who wrote its newest message, where that is not the chat's own name,
  // and the start of it. A chat whose tool gives no time
  // comes after the ones that have one, in its line's order.
  readonly property var named: {
    var all = []
    for (let i = 0; i < saving.length; i++) {
      const m = saving[i]
      for (let j = 0; j < m.rows.length; j++) {
        const row = m.rows[j]
        if (row.state !== "connected" && row.state !== "connecting") continue
        for (let k = 0; k < row.chats.length; k++) {
          const chat = row.chats[k]
          // A file with no words of its own is said to be one.
          const what = chat.text !== "" ? chat.text : chat.kind === "media" ? strings.t("card.attachment") : ""
          const said = what === "" ? ""
            : chat.from !== "" && chat.from !== chat.name ? fill(strings.t("card.from"), [chat.from, what]) : what
          all.push({ name: chat.name, at: chat.at, said: said, messenger: m.file, account: row.folder,
                     id: chat.id, place: all.length })
        }
      }
    }
    // Chats of one moment, or with none, stay as the lines had them.
    all.sort(function(a, b) { return b.at - a.at || a.place - b.place })
    return all
  }
  readonly property var threads: named.slice(0, chatsShown)
  // How many unread chats the card does not name; none where no tool names
  // any, and the count alone is shown.
  readonly property int more: threads.length > 0 ? Math.max(0, unread - threads.length) : 0
  // What the card says of the accounts that stopped: where the reason is.
  readonly property var halted: saving.filter(function(m) { return m.count("stopped") > 0 })
  // Whether there is something the setup would do: an account to link or a
  // messenger to turn on.
  readonly property bool wantsSetup: unlinked > 0 || off.length > 0
  // Whether some of Messages is still to be installed: every tool (none is
  // installed and nothing saves), or the app the chats open in.
  readonly property bool missing: shown.length === 0 || !app
  // The messengers that are installed and save nothing.
  readonly property var off: shown.filter(function(m) { return !m.saving })
  readonly property int accounts: total(function(m) { return m.rows.length })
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

  // A template's %1 to %9 filled in one pass. `.arg()` fills the lowest %n
  // left, so a "%1" in a name filled in first would take the next value:
  // every template that is handed other people's text is filled here.
  function fill(template, args) {
    return String(template).replace(/%(\d)/g, function(m, n) {
      return args[n - 1] === undefined ? m : String(args[n - 1])
    })
  }

  // The card, open or not; the shell closes it by close() on a click
  // anywhere else.
  property bool popupOpen: false
  function close() { popupOpen = false }
  onPopupOpenChanged: if (popupOpen) look()

  // What one account has to say: its unread chats while it is connected,
  // else how it stands.
  function standing(row) {
    if (row.state === "connected") return row.unread > 0 ? strings.t("unread").arg(row.unread) : strings.t("state.connected")
    return strings.t("state." + row.state, plain(row.state))
  }

  // A messenger's one account speaks for itself; several are named.
  function said(m) {
    if (m.rows.length === 1) return standing(m.rows[0])
    var parts = []
    for (let i = 0; i < m.rows.length; i++)
      parts.push(fill(strings.t("account"), [plain(m.rows[i].name), standing(m.rows[i])]))
    return parts.join(strings.t("between accounts"))
  }

  // Every messenger that is saving, by name; with no tool, that Messages isn't
  // installed.
  readonly property string words: {
    if (shown.length === 0) return strings.t("not installed")
    if (saving.length === 0) return strings.t("not saving")
    var parts = []
    for (let i = 0; i < saving.length; i++) parts.push(fill(strings.t("messenger"), [saving[i].name, said(saving[i])]))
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
    if (halted.length === 1) parts.push(strings.t("summary.stopped").arg(halted[0].name))
    else if (halted.length > 1) parts.push(strings.tn("summary.stops", ended - unlinked).arg(ended - unlinked))
    if (unread > 0) parts.push(strings.tn("summary.unread", unread).arg(unread))
    if (waiting > 0) parts.push(strings.tn("summary.waiting", waiting).arg(waiting))
    if (saving.length === 0) parts.push(strings.t("summary.nothing"))
    else if (off.length === 1) parts.push(strings.t("summary.off").arg(off[0].name))
    else if (off.length > 1) parts.push(strings.tn("summary.offs", off.length).arg(off.length))
    else if (state_ === "connecting") parts.push(strings.t("summary.connecting"))
    // That all is well is only worth saying when there is nothing else to say.
    else if (ended === 0 && parts.length === 0) parts.push(strings.t("summary.saving"))
    return parts.join(strings.t("between messengers"))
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
  // The Messages app, or its Screener (open.sh): an unread chat is read
  // there, which is what marks it read.
  function openMessages() { run("bash " + quoted(here + "/open.sh")) }
  function openScreener() { run("bash " + quoted(here + "/open.sh") + " screener") }
  // A click on a chat opens that chat: its messenger by its own fixed word,
  // and its account's folder and its ID as its sync wrote them, each whole
  // and quoted. A tool from before 0.30.0 gives no ID, and the app opens as
  // it was; so it does for an ID or a folder longer than any can be.
  function openChat(thread) {
    if (thread.id === "" || thread.account === "") openMessages()
    else run("bash " + quoted(here + "/open.sh") + " chat " + thread.messenger + " " + quoted(thread.account) + " " + quoted(thread.id))
  }
  // Linking an account and turning the saving on, in a terminal, where the
  // QR code shows (setup.sh).
  function setUp() {
    run("omarchy-launch-floating-terminal-with-presentation " + quoted("bash " + quoted(here + "/setup.sh")))
  }
  // The README's install section, in the browser. A fixed address: nothing of
  // a line, a setting or the environment goes in it, and nothing is installed
  // from here.
  function openInstall() {
    popupOpen = false
    Quickshell.execDetached(["xdg-open", "https://github.com/ferdousbhai/messages-for-omarchy#install"])
  }

  WidgetButton {
    id: button
    anchors.fill: parent
    bar: root.bar
    // The unread chats, counted beside the icon.
    text: root.count === "" ? "󰍡" : strings.t("bar.count").arg("󰍡").arg(root.count)
    // The bar's own active colour, as the Agents and Microphone widgets
    // turn: something here wants a look.
    active: root.state_ === "unread" || root.state_ === "attention" || root.waiting > 0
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
