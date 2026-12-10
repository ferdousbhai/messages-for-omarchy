// The shell scripts/bar-widget.sh runs the widget in. It says how the widget stands, whether it is lit or dimmed,
// and what its tooltip reads, each time any of them changes ("standing: …"); every text the card holds, in the
// order it is read, each time that changes ("card: …"); and each command the widget hands the bar to run
// ("ran: …"). A text the card would read as markup is said as RICH(…), which the script takes for a failure.
//
// The script speaks to it through a file, messages-test in the runtime directory: "look" has the widget look again
// for the installed tools, as opening the card does, and "click <text>" clicks the button or the row that reads so.
import QtQuick
import Quickshell
import Quickshell.Io
import "plugin"

ShellRoot {
  id: shell

  // What the widget uses of the bar. Only beside the stand-ins: the shell's own WidgetButton asks a bar for more.
  QtObject {
    id: bar
    function run(command) { console.log("ran: " + command) }
  }

  Widget {
    id: widget
    bar: Quickshell.env("MESSAGES_TEST_BAR") === "1" ? bar : null
    oldAfter: Number(Quickshell.env("MESSAGES_TEST_OLD_AFTER")) || 120
    // its button, after the messengers it watches
    readonly property var button: {
      for (let i = 0; i < children.length; i++) if (children[i].tooltipText !== undefined) return children[i]
      return null
    }
    // The number beside the icon is said too: the button's text without its glyph.
    readonly property string shown_: state_ + (count !== "" ? " " + button.text.replace(/^[^0-9]*/, "") : "") + (button.active ? " lit" : "") + (button.dimmed ? " dim" : "") + " | " + button.tooltipText
    onShown_Changed: console.log("standing: " + shown_)
    Component.onCompleted: console.log("standing: " + shown_)
  }

  // An icon is a glyph of the icon font, and says nothing here.
  function glyphs(text) { return /^[-\u{F0000}-\u{10FFFF}\s]+$/u.test(text) }

  // Every text under item that is shown, as it reads.
  function texts(item, out) {
    for (let i = 0; i < item.children.length; i++) {
      var child = item.children[i]
      if (!child.visible) continue
      if (child instanceof Text && child.text !== "" && !shell.glyphs(child.text))
        out.push(child.textFormat === Text.PlainText ? child.text : "RICH(" + child.text + ")")
      shell.texts(child, out)
    }
    return out
  }

  // The first shown thing under item that reads label and can be clicked: a button, or a row with a mouse area
  // beside its text.
  function click(item, label) {
    for (let i = 0; i < item.children.length; i++) {
      var child = item.children[i]
      if (!child.visible) continue
      if (child.text === label) {
        if (typeof child.clicked === "function") { child.clicked(); return true }
        // a row: the mouse area is beside its text, or beside what its lines are laid out in
        for (let around = item, up = 0; around && up < 4; around = around.parent, up++) {
          for (let j = 0; j < around.children.length; j++)
            if (around.children[j] instanceof MouseArea) { around.children[j].clicked(null); return true }
        }
      }
      if (shell.click(child, label)) return true
    }
    return false
  }

  property string card: ""
  onCardChanged: console.log("card: " + card)
  // Here, not in the widget, which has no timer that repeats.
  Timer {
    interval: 100
    repeat: true
    running: true
    onTriggered: shell.card = shell.texts(widget.panel, []).join(" | ")
  }

  FileView {
    id: asked
    path: Quickshell.env("XDG_RUNTIME_DIR") + "/messages-test"
    watchChanges: true
    printErrors: false
    onFileChanged: reload()
    onLoaded: {
      var what = asked.text().trim()
      if (what === "look") widget.look()
      else if (what.indexOf("click ") === 0 && !shell.click(widget.panel, what.slice(6))) console.log("ran: nothing reads " + what.slice(6))
    }
  }
}
