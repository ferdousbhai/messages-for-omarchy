// The shell scripts/bar-widget.sh runs the widget in: it says how the widget stands, whether it is lit or dimmed,
// and what its tooltip reads, each time any of them changes.
import QtQuick
import Quickshell

ShellRoot {
  Widget {
    id: widget
    readonly property var button: children[0]
    readonly property string shown: state_ + (button.active ? " lit" : "") + (button.dimmed ? " dim" : "") + " | " + button.tooltipText
    onShownChanged: console.log("standing: " + shown)
    Component.onCompleted: console.log("standing: " + shown)
  }
}
