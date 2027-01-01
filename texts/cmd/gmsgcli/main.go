// Command gmsgcli keeps the messages of Google Messages on your Android phones
// as chat folders, and sends from them.
package main

import (
	"github.com/ferdousbhai/messages-for-omarchy/texts/cmd/gmsgcli/skill"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/app"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/tool"
)

// version is released together with the other tools'.
const version = "0.42.1"

func main() { app.Main(tool.GoogleMessages, version, skill.Skill) }
