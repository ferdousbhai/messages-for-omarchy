// What drops from the bar on a click on Messages: a line that sums it up,
// then each messenger with its accounts, the names of the chats with unread
// messages, and what can be done. Everything it shows it is handed by the
// widget (Widget.qml), which also runs what its buttons ask for.
//
// It shows who wrote and how many chats wait, never what was written, and
// has nothing that marks a chat read or answers one: that is the messenger's
// own app, which a click on a chat opens.
//
// The names are other people's to choose. Every text here is Plain, which
// never reads its words as markup, and what is handed to one of the shell's
// own components goes to a property those show as plain text too
// (scripts/bar-widget.sh checks each text the card ends up holding).
pragma ComponentBehavior: Bound
import QtQuick
import qs.Commons
import qs.Commons as Commons
import qs.Ui

Column {
  id: card

  // The widget: its messengers and words, and openApp, openFolder, setUp.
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
        color: card.widget.state_ === "unread" || card.widget.state_ === "attention" ? Commons.Color.urgent : card.ink
      }
    }
  }

  Repeater {
    model: card.widget.shown

    delegate: Column {
      id: section
      required property var modelData
      readonly property var messenger: modelData

      width: card.width
      spacing: Style.space(6)

      PanelSeparator { foreground: card.ink }
      Item { width: 1; height: Style.space(2) }
      PanelSectionHeader {
        width: parent.width
        text: section.messenger.name
        foreground: card.ink
        elide: Text.ElideRight
      }

      Repeater {
        model: section.messenger.rows

        delegate: Column {
          id: account
          required property var modelData
          readonly property var row: modelData
          readonly property bool wantsYou: row.state === "unlinked" || row.state === "stopped"

          width: section.width
          spacing: Style.space(2)

          Item {
            width: parent.width
            implicitHeight: Math.max(accountName.implicitHeight, standing.implicitHeight)

            Plain {
              id: accountName
              anchors.left: parent.left
              anchors.right: standing.left
              anchors.rightMargin: Style.space(12)
              anchors.verticalCenter: parent.verticalCenter
              text: account.row.name
            }
            Plain {
              id: standing
              anchors.right: parent.right
              anchors.verticalCenter: parent.verticalCenter
              width: Math.min(implicitWidth, parent.width / 2)
              text: card.widget.brief(account.row)
              color: account.wantsYou ? Commons.Color.urgent : card.ink
              opacity: account.wantsYou || account.row.unread > 0 ? 1 : card.faint
            }
          }

          // The chats with unread messages, by name. A click opens the
          // messenger's app, where reading them is what marks them read.
          Repeater {
            model: account.row.chats

            delegate: Rectangle {
              id: chat
              required property string modelData

              width: account.width
              height: Style.spacing.popupRowHeight
              radius: Style.cornerRadius
              color: chatMouse.containsMouse ? Style.hoverFill : "transparent"

              Plain {
                anchors.left: parent.left
                anchors.right: parent.right
                anchors.leftMargin: Style.spacing.controlPaddingX
                anchors.rightMargin: Style.spacing.controlPaddingX
                anchors.verticalCenter: parent.verticalCenter
                text: chat.modelData
              }
              MouseArea {
                id: chatMouse
                anchors.fill: parent
                hoverEnabled: true
                cursorShape: Qt.PointingHandCursor
                onClicked: card.widget.openApp(section.messenger)
              }
            }
          }
          Plain {
            visible: account.row.more > 0
            width: parent.width
            leftPadding: Style.spacing.controlPaddingX
            text: card.words.t("card.more").arg(account.row.more)
            font.pixelSize: Style.font.bodySmall
            opacity: card.faint
          }
          Plain {
            visible: account.row.state === "stopped"
            width: parent.width
            text: card.words.t("card.stopped").arg(section.messenger.tool)
            font.pixelSize: Style.font.bodySmall
            opacity: card.faint
            wrapMode: Text.WordWrap
            maximumLineCount: 2
          }
        }
      }

      Plain {
        visible: !section.messenger.saving
        width: parent.width
        text: card.words.t("card.off")
        opacity: card.faint
      }

      Item { width: 1; height: Style.space(2) }
      Flow {
        width: parent.width
        spacing: Style.space(6)

        Button {
          text: card.words.t("card.open").arg(section.messenger.name)
          bordered: true
          foreground: card.ink
          onClicked: card.widget.openApp(section.messenger)
        }
        Button {
          visible: section.messenger.saving && !!section.messenger.said.folder
          text: card.words.t("card.folder")
          bordered: true
          foreground: card.ink
          onClicked: card.widget.openFolder(section.messenger)
        }
        Button {
          visible: section.messenger.count("unlinked") > 0
          text: card.words.t("card.link")
          bordered: true
          foreground: card.ink
          onClicked: card.widget.setUp()
        }
        Button {
          visible: !section.messenger.saving
          text: card.words.t("card.on")
          bordered: true
          foreground: card.ink
          onClicked: card.widget.setUp()
        }
      }
    }
  }

  // No tool is installed: the setup says where to get one.
  Button {
    visible: card.widget.shown.length === 0
    text: card.words.t("card.setup")
    bordered: true
    foreground: card.ink
    onClicked: card.widget.setUp()
  }
}
