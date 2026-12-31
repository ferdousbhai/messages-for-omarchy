// Command imsgcli keeps the messages of your iPhone, iMessage among them,
// as chat folders, and sends from them.
package main

import (
	"github.com/ferdousbhai/messages-for-omarchy/texts/cmd/imsgcli/skill"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/app"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/tool"
)

// version is released together with the other tools'.
const version = "0.42.0"

func main() { app.Main(tool.IMessage, version, skill.Skill) }
