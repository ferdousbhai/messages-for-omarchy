// The shell scripts/preview.sh draws the widget in: a strip of bar with the widget at its right and, under it, the
// card as a click drops it, on the Omarchy shell's own components and theme. It waits for the made-up lines to be
// read, saves the picture and quits.
import QtQuick
import Quickshell
import qs.Commons
import qs.Commons as Commons
import "plugin"

ShellRoot {
  id: shell
  property int step: 0

  FloatingWindow {
    implicitWidth: frame.width
    implicitHeight: 900
    color: Commons.Color.background

    Rectangle {
      id: frame
      width: sheet.width + 48
      height: strip.height + sheet.height + 40
      color: Commons.Color.background

      Rectangle {
        id: strip
        width: frame.width
        height: Style.bar.sizeHorizontal + 8
        color: (Commons.Color.bar && Commons.Color.bar.background) ? Commons.Color.bar.background : "#16161e"
        Widget {
          id: widget
          height: Style.bar.sizeHorizontal
          anchors.verticalCenter: strip.verticalCenter
          anchors.right: strip.right
          anchors.rightMargin: 40
        }
      }
      Rectangle {
        id: sheet
        x: 24
        y: strip.height + 16
        width: Style.space(340) + 32
        height: card.implicitHeight + 32
        radius: Style.cornerRadius
        color: Commons.Color.popups.background
        border.color: Commons.Color.popups.border
        border.width: 1
        Card {
          id: card
          x: 16
          y: 16
          width: sheet.width - 32
          widget: widget
          words: strings
        }
      }
    }
  }
  Commons.Translations { id: strings; directory: Qt.resolvedUrl("plugin/i18n") }

  Timer {
    interval: 500
    repeat: true
    running: true
    onTriggered: {
      // Every line read, and a moment more for the card to lay itself out.
      if (widget.saving.length < 3 && shell.step < 20) { shell.step++; return }
      if (shell.step < 100) { shell.step = 100; return }
      running = false
      frame.grabToImage(function(result) {
        console.log(result.saveToFile(Quickshell.env("MESSAGES_PREVIEW_OUT")) ? "PREVIEW_SAVED" : "PREVIEW_FAILED")
        Qt.quit()
      })
    }
  }
}
