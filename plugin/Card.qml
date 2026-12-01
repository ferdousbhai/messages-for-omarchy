// What drops from the bar on a click on Messages: a line that sums it up,
// the chats with unread messages, newest first whatever their messenger,
// each as who it is and the start of its newest message, how many more there
// are, and the buttons that open the Messages app or its Screener.
// Everything it shows it is handed by the widget (Widget.qml), which also
// runs what its buttons ask for.
//
// It has nothing that marks a chat read, answers one or decides one in the
// Screener: that is the app, where a click on a chat opens that chat. Of a
// chat that waits in the Screener it shows nothing but the count.
//
// The names and the messages are other people's to choose. Every text here is Plain, which
// never reads its words as markup, and what is handed to one of the shell's
// own components is the widget's own words (scripts/bar-widget.sh checks
// each text the card ends up holding).
pragma ComponentBehavior: Bound
import QtQuick
import qs.Commons
import qs.Commons as Commons
import qs.Ui

Column {
  id: card

  // The widget: how the messengers stand, its words, and what its buttons run.
  required property var widget
  required property var words

  readonly property color ink: Commons.Color.popups.text
  readonly property real faint: 0.6

  spacing: Style.space(12)

  component Plain: Text {
    textFormat: Text.PlainText
    color: card.ink
    font.family: Style.font.family
    font.pixelSize: Style.font.body
    elide: Text.ElideRight
    maximumLineCount: 1
  }

  PanelHero {
    width: parent.width
    title: card.words.t("card.title")
    meta: card.widget.summary
    foreground: card.ink
    iconOpacity: card.widget.state_ === "stopped" || card.widget.state_ === "connecting" ? 0.5 : 1
    iconComponent: Component {
      Plain {
        text: "󰍡"
        font.pixelSize: Style.font.display
        // The bar's own sign that something wants a look.
        color: card.widget.state_ === "unread" || card.widget.state_ === "attention" || card.widget.waiting > 0
          ? Commons.Color.urgent : card.ink
      }
    }
  }

  Column {
    visible: card.widget.threads.length > 0
    width: parent.width
    spacing: Style.space(2)

    PanelSeparator { foreground: card.ink }
    Item { width: 1; height: Style.space(6) }

    // The unread chats, the one written to last first. A click opens the
    // app, where reading one is what marks it read.
    Repeater {
      model: card.widget.threads

      delegate: Rectangle {
        id: thread
        required property var modelData

        width: card.width
        height: lines.implicitHeight + Style.space(10)
        radius: Style.cornerRadius
        color: threadMouse.containsMouse ? Style.hoverFill : "transparent"

        Column {
          id: lines
          anchors.left: parent.left
          anchors.right: parent.right
          anchors.leftMargin: Style.spacing.controlPaddingX
          anchors.rightMargin: Style.spacing.controlPaddingX
          anchors.verticalCenter: parent.verticalCenter
          spacing: Style.space(1)

          // Who it is, and at the end of the line where: its messenger.
          Item {
            width: parent.width
            implicitHeight: Math.max(who.implicitHeight, place.implicitHeight)

            // The name has the room first; where it is takes what is left, a third of the line at least.
            Plain {
              id: who
              anchors.left: parent.left
              width: Math.min(implicitWidth, parent.width - Math.min(place.implicitWidth, parent.width / 3) - Style.space(8))
              text: thread.modelData.name
              font.bold: true
            }
            Plain {
              id: place
              anchors.left: who.right
              anchors.leftMargin: Style.space(8)
              anchors.right: parent.right
              anchors.baseline: who.baseline
              horizontalAlignment: Text.AlignRight
              text: thread.modelData.where
              font.pixelSize: Style.font.bodySmall
              opacity: card.faint
            }
          }
          // The start of its newest message; a tool from before 0.30.0 says none.
          Plain {
            visible: thread.modelData.said !== ""
            width: parent.width
            text: thread.modelData.said
            opacity: 0.8
          }
        }
        MouseArea {
          id: threadMouse
          anchors.fill: parent
          hoverEnabled: true
          cursorShape: Qt.PointingHandCursor
          onClicked: card.widget.openChat(thread.modelData)
        }
      }
    }
    Plain {
      visible: card.widget.more > 0
      width: parent.width
      topPadding: Style.space(4)
      leftPadding: Style.spacing.controlPaddingX
      text: card.words.t("card.more").arg(card.widget.more)
      font.pixelSize: Style.font.bodySmall
      opacity: card.faint
    }
  }

  // An account that stopped: where the reason is.
  Repeater {
    model: card.widget.halted

    delegate: Plain {
      required property var modelData
      width: card.width
      text: card.words.t("card.stopped").arg(modelData.name).arg(modelData.tool)
      font.pixelSize: Style.font.bodySmall
      opacity: card.faint
      wrapMode: Text.WordWrap
      maximumLineCount: 2
    }
  }

  // The chats open in the Messages app, which is a package of its own.
  Plain {
    visible: !card.widget.app && card.widget.shown.length > 0
    width: parent.width
    text: card.words.t("card.missing")
    font.pixelSize: Style.font.bodySmall
    opacity: card.faint
    wrapMode: Text.WordWrap
    maximumLineCount: 2
  }

  Flow {
    visible: card.widget.app || card.widget.wantsSetup
    width: parent.width
    spacing: Style.space(6)

    Button {
      visible: card.widget.app
      text: card.words.t("card.app")
      bordered: true
      foreground: card.ink
      onClicked: card.widget.openMessages()
    }
    Button {
      visible: card.widget.app && card.widget.waiting > 0
      text: card.words.t("card.screener")
      bordered: true
      foreground: card.ink
      onClicked: card.widget.openScreener()
    }
    // An account to link, a messenger to turn on, or nothing installed yet.
    Button {
      visible: card.widget.wantsSetup
      text: card.words.t("card.setup")
      bordered: true
      foreground: card.ink
      onClicked: card.widget.setUp()
    }
  }
}
