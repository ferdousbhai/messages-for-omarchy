// Package tool is which of the two programs built from this module is
// running: gmsgcli, for Google Messages on an Android phone, or imsgcli, for
// iMessage. They differ in the phone they speak to and in what it can do;
// all else is the same code.
package tool

import "strings"

// Tool is one of the two.
type Tool struct {
	Name      string // the command
	Messenger string // the app it is for, and the folder its chats are in
	Source    string // what watch and the bar call it
	Account   string // what an account is called when nobody named it
}

// The two programs.
var (
	GoogleMessages = Tool{Name: "gmsgcli", Messenger: "Google Messages", Source: "google-messages", Account: "phone"}
	IMessage       = Tool{Name: "imsgcli", Messenger: "iMessage", Source: "imessage", Account: "iphone"}
)

// Current is the one that runs: set once, before anything else (app.Main).
var Current = GoogleMessages

// Env is the environment variable name of the running tool: GMSGCLI_DIR.
func Env(name string) string { return strings.ToUpper(Current.Name) + "_" + name }

// MetaDir is its bookkeeping folder in an account's folder.
func MetaDir() string { return "." + Current.Name }

// Text is s with the running tool's name for {tool}, its variables' prefix
// for {TOOL} and its app's name for {messenger}.
func Text(s string) string {
	return strings.NewReplacer("{tool}", Current.Name, "{TOOL}", strings.ToUpper(Current.Name), "{messenger}", Current.Messenger).Replace(s)
}
