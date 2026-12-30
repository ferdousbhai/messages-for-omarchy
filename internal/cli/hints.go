package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

// formatUsageError turns a subcmd parse/validation error into a structured
// out.Error with an exact, runnable recovery hint.
func formatUsageError(root *subcmd.Command, ue *subcmd.UsageError) error {
	return out.WithHint(out.Usage(ue), usageHint(root, ue))
}

func subPath(root, c *subcmd.Command) string {
	if c == nil || c == root {
		return ""
	}
	return strings.TrimPrefix(strings.TrimPrefix(c.CommandPath(), root.Name()), " ")
}

func findByPath(root *subcmd.Command, path string) *subcmd.Command {
	cur := root
	if path == "" {
		return cur
	}
	for part := range strings.FieldsSeq(path) {
		var next *subcmd.Command
		for _, sub := range cur.Commands() {
			if sub.Name() == part && sub.IsAvailableCommand() {
				next = sub
				break
			}
		}
		if next == nil {
			return nil
		}
		cur = next
	}
	return cur
}

// canonicalCmd returns an exact, copy-paste-ready command template for path.
func canonicalCmd(tool, path string) string {
	switch path {
	case "chats":
		return tool + ` chats`
	case "messages":
		return tool + ` messages --chat "<name>"`
	case "search":
		return tool + ` search <words>`
	case "doctor":
		return tool + ` doctor`
	case "auth":
		return tool + ` auth`
	case "auth logout":
		return tool + ` auth logout`
	case "sync":
		return tool + ` sync --follow`
	case "watch":
		return tool + ` watch`
	case "open":
		return tool + ` open "<account>/<chat id>"`
	case "send", "send text":
		return tool + ` send text --to "<name>" --message "..."`
	case "send file":
		return tool + ` send file --to "<name>" --file <path>`
	case "send draft":
		return tool + ` send draft <path.md> --dry-run`
	case "edit":
		return tool + ` edit --chat "<name>" --id <msg-id> --message "..."`
	case "react":
		return tool + ` react --chat "<name>" --id <msg-id> --emoji 👍`
	case "mark-read":
		return tool + ` mark-read --chat "<name>"`
	case "archive":
		return tool + ` archive --chat "<name>"`
	case "archive --undo":
		return tool + ` archive --chat "<name>" --undo`
	case "delete-chat":
		return tool + ` delete-chat --chat "<name>"`
	case "report-spam":
		return tool + ` report-spam --chat "<name>"`
	case "draft", "draft create":
		return tool + ` draft create --to "<name>" --message "..."`
	case "draft list":
		return tool + ` draft list`
	case "draft show":
		return tool + ` draft show <id>`
	case "draft edit":
		return tool + ` draft edit <id> --message "..."`
	case "draft send":
		return tool + ` draft send <id>`
	case "draft delete":
		return tool + ` draft delete <id>`
	case "screener":
		return tool + ` screener`
	case "screener approve":
		return tool + ` screener approve "<name>"`
	case "screener refuse":
		return tool + ` screener refuse "<name>"`
	case "screener block":
		return tool + ` screener block "<name>"`
	case "backfill":
		return tool + ` backfill --chat "<name>"`
	case "refetch":
		return tool + ` refetch`
	case "import":
		return tool + ` import "WhatsApp Chat - <name>.zip"`
	case "skill", "skill show":
		return tool + ` skill show`
	case "skill install":
		return tool + ` skill install`
	case "skill remove":
		return tool + ` skill remove`
	case "commands":
		return tool + ` commands --json`
	}
	if path == "" {
		return tool + ` --help`
	}
	return tool + " " + path + " --help"
}

var commandAliases = map[string]map[string]string{
	"": {
		"list":          "chats",
		"ls":            "chats",
		"threads":       "chats",
		"conversations": "chats",
		"inbox":         "chats",
		"contacts":      "chats",
		"dialogs":       "chats",
		"peers":         "chats",
		"rooms":         "chats",
		"read":          "messages",
		"show":          "messages",
		"history":       "messages",
		"get":           "messages",
		"view":          "messages",
		"cat":           "messages",
		"log":           "messages",
		"logs":          "messages",
		"thread":        "messages",
		"chat":          "messages",
		"msgs":          "messages",
		"msg":           "messages",
		"find":          "search",
		"grep":          "search",
		"query":         "search",
		"filter":        "search",
		"lookup":        "search",
		"status":        "doctor",
		"health":        "doctor",
		"check":         "doctor",
		"info":          "doctor",
		"ping":          "doctor",
		"diag":          "doctor",
		"diagnose":      "doctor",
		"verify":        "doctor",
		"login":         "auth",
		"link":          "auth",
		"pair":          "auth",
		"connect":       "auth",
		"setup":         "auth",
		"signin":        "auth",
		"sign-in":       "auth",
		"logout":        "auth logout",
		"unlink":        "auth logout",
		"disconnect":    "auth logout",
		"signout":       "auth logout",
		"sign-out":      "auth logout",
		"drafts":        "draft list",
		"compose":       "draft create",
		"write":         "draft create",
		"reply":         "send text",
		"stream":        "watch",
		"tail":          "watch",
		"listen":        "watch",
		"follow":        "watch",
		"events":        "watch",
		"mark":          "mark-read",
		"seen":          "mark-read",
		"unread":        "chats",
		"block":         "screener block",
		"screen":        "screener",
		"waiting":       "screener",
		"requests":      "screener",
		"approve":       "screener approve",
		"refuse":        "screener refuse",
		"reaction":      "react",
		"emoji":         "react",
		"edit":          "edit",
		"update":        "edit",
		"modify":        "edit",
		"archive":       "archive",
		"unarchive":     "archive --undo",
		"backfill":      "backfill",
		"refetch":       "refetch",
		"import":        "import",
	},
	"draft": {
		"add":     "draft create",
		"new":     "draft create",
		"write":   "draft create",
		"compose": "draft create",
		"make":    "draft create",
		"set":     "draft create",
		"save":    "draft create",
		"ls":      "draft list",
		"all":     "draft list",
		"read":    "draft show",
		"get":     "draft show",
		"view":    "draft show",
		"cat":     "draft show",
		"inspect": "draft show",
		"update":  "draft edit",
		"modify":  "draft edit",
		"change":  "draft edit",
		"rm":      "draft delete",
		"remove":  "draft delete",
		"del":     "draft delete",
		"drop":    "draft delete",
		"discard": "draft delete",
		"clear":   "draft delete",
	},
	"send": {
		"msg":        "send text",
		"message":    "send text",
		"chat":       "send text",
		"say":        "send text",
		"reply":      "send text",
		"attach":     "send file",
		"attachment": "send file",
		"photo":      "send file",
		"image":      "send file",
		"media":      "send file",
		"doc":        "send file",
		"document":   "send file",
		"upload":     "send file",
		"md":         "send draft",
		"markdown":   "send draft",
	},
	"auth": {
		"login":      "auth",
		"link":       "auth",
		"pair":       "auth",
		"unlink":     "auth logout",
		"disconnect": "auth logout",
		"signout":    "auth logout",
		"sign-out":   "auth logout",
	},
	"chats": {
		"list": "chats",
		"ls":   "chats",
	},
	"screener": {
		"list":    "screener",
		"ls":      "screener",
		"show":    "screener",
		"waiting": "screener",
		"allow":   "screener approve",
		"accept":  "screener approve",
		"let-in":  "screener approve",
		"yes":     "screener approve",
		"deny":    "screener refuse",
		"reject":  "screener refuse",
		"hide":    "screener refuse",
		"ignore":  "screener refuse",
		"no":      "screener refuse",
		"ban":     "screener block",
		"spam":    "screener block",
	},
	"skill": {
		"add":       "skill install",
		"setup":     "skill install",
		"update":    "skill install",
		"refresh":   "skill install",
		"rm":        "skill remove",
		"delete":    "skill remove",
		"uninstall": "skill remove",
		"print":     "skill show",
		"cat":       "skill show",
		"read":      "skill show",
		"view":      "skill show",
	},
}

var flagSynonyms = map[string][]string{
	"search":       {"query"},
	"filter":       {"query"},
	"name":         {"query", "chat", "to"},
	"q":            {"query", "quiet"},
	"to":           {"chat"},
	"thread":       {"chat", "to"},
	"conversation": {"chat", "to"},
	"room":         {"chat", "to"},
	"chat":         {"to"},
	"recipient":    {"to", "chat"},
	"target":       {"to", "chat"},
	"user":         {"to", "from", "chat"},
	"text":         {"message", "caption"},
	"body":         {"message", "caption"},
	"msg":          {"message"},
	"m":            {"message"},
	"max":          {"limit"},
	"num":          {"limit"},
	"top":          {"limit"},
	"n":            {"limit"},
	"l":            {"limit"},
	"after":        {"since"},
	"from-date":    {"since"},
	"start":        {"since"},
	"until":        {"before"},
	"to-date":      {"before"},
	"end":          {"before"},
	"sender":       {"from"},
	"author":       {"from"},
	"by":           {"from"},
	"phrase":       {"exact"},
	"exclude":      {"none"},
	"not":          {"none"},
	"path":         {"file"},
	"attachment":   {"file"},
	"attach":       {"file"},
	"media":        {"file"},
	"reply":        {"reply-to"},
	"quote":        {"reply-to"},
	"format":       {"json"},
	"output":       {"json"},
	"archive":      {"dir"},
}

func aliasHint(root *subcmd.Command, path, tok, raw string) (string, bool) {
	aliases, ok := commandAliases[path]
	if !ok {
		return "", false
	}
	target, ok := aliases[tok]
	if !ok {
		return "", false
	}
	cmdPath, _, _ := strings.Cut(target, " --")
	tool := root.Name()
	if findByPath(root, cmdPath) != nil {
		return "Try: " + canonicalCmd(tool, target), true
	}
	return fmt.Sprintf("%s does not support %q; Try: %s commands", tool, raw, tool), true
}

// final are the commands no hint leads to unless their own name was typed: they
// delete the chat everywhere, and "rm" or "leave" may have meant less.
var final = []string{"delete-chat", "report-spam"}

// unknownCommandHint is for raw where a subcommand of cmd was expected.
func unknownCommandHint(root, cmd *subcmd.Command, path, raw string) string {
	tool := root.Name()
	tok := strings.ToLower(strings.TrimSpace(raw))
	if hint, ok := aliasHint(root, path, tok, raw); ok {
		return hint
	}
	var names []string
	for _, sub := range cmd.Commands() {
		if Listed(sub) && !slices.Contains(final, sub.Name()) {
			names = append(names, sub.Name())
		}
	}
	if best := closestName(tok, names); best != "" {
		target := best
		if path != "" {
			target = path + " " + best
		}
		return "Try: " + canonicalCmd(tool, target)
	}
	if cmd == root {
		return fmt.Sprintf("Try: %s --help (or %s commands --json)", tool, tool)
	}
	if len(names) > 0 {
		return fmt.Sprintf("available: %s; Try: %s --help", strings.Join(names, ", "), cmd.CommandPath())
	}
	return fmt.Sprintf("Try: %s --help", cmd.CommandPath())
}

// changes are the commands a flag alone never leads to: a hint is run as it
// stands, and these change the chat, or delete it, everywhere.
var changes = []string{"archive", "delete-chat", "edit", "mark-read", "react", "report-spam"}

func usageHint(root *subcmd.Command, ue *subcmd.UsageError) string {
	tool := root.Name()
	cmd := ue.Command
	if cmd == nil {
		cmd = root
	}
	path := subPath(root, cmd)

	switch ue.Kind {
	case subcmd.UsageUnknownCommand:
		return unknownCommandHint(root, cmd, path, ue.Token)

	case subcmd.UsageMissingSubcmd:
		switch path {
		case "send":
			return fmt.Sprintf("Try: %s send text --to \"<name>\" --message \"...\" (or %s send file --to \"<name>\" --file <path>)", tool, tool)
		case "draft":
			return fmt.Sprintf("Try: %s draft list (or %s draft create --to \"<name>\" --message \"...\")", tool, tool)
		case "skill":
			return fmt.Sprintf("Try: %s skill show (or %s skill install)", tool, tool)
		case "completion":
			return fmt.Sprintf("Try: %s completion bash", tool)
		default:
			return fmt.Sprintf("Try: %s --help", cmd.CommandPath())
		}

	case subcmd.UsageUnknownFlag:
		return unknownFlagHint(root, cmd, path, ue)

	case subcmd.UsageArgs:
		if ue.Token != "" {
			tok := strings.ToLower(strings.TrimSpace(ue.Token))
			if hint, ok := aliasHint(root, path, tok, ue.Token); ok {
				return hint
			}
			switch path {
			case "messages":
				return fmt.Sprintf("Try: %s messages --chat %s", tool, out.Quote(ue.Token))
			case "chats":
				return fmt.Sprintf("Try: %s chats --query %s", tool, out.Quote(ue.Token))
			case "mark-read", "archive", "delete-chat", "report-spam":
				return fmt.Sprintf("Try: %s %s --chat %s", tool, path, out.Quote(ue.Token))
			}
		}
		return "Try: " + fallbackCmd(tool, cmd, path)

	case subcmd.UsageMissingFlag, subcmd.UsageFlagValue:
		return "Try: " + fallbackCmd(tool, cmd, path)
	}
	return fmt.Sprintf("Try: %s --help", cmd.CommandPath())
}

func unknownFlagHint(root, cmd *subcmd.Command, path string, ue *subcmd.UsageError) string {
	tool := root.Name()
	bare := strings.TrimLeft(ue.Token, "-")

	// If flags were passed to a non-runnable command group (e.g. `wacli send --to ...`),
	// steer directly to the subcommand that owns those flags — unless a removed/aliased
	// command token came first (e.g. `wacli unarchive --chat Maya` or `wacli logout --account A`).
	if !cmd.Runnable() && cmd.HasAvailableSubCommands() {
		if len(ue.Pos) > 0 {
			if cmd == root {
				return unknownCommandHint(root, cmd, path, ue.Pos[0])
			}
			tok := strings.ToLower(strings.TrimSpace(ue.Pos[0]))
			if hint, ok := aliasHint(root, path, tok, ue.Pos[0]); ok {
				return hint
			}
		}
		hasFlag := func(name string) bool {
			return bare == name || slices.ContainsFunc(ue.Args, func(a string) bool {
				return a == "--"+name || strings.HasPrefix(a, "--"+name+"=")
			})
		}
		switch path {
		case "send":
			switch {
			case hasFlag("file") || hasFlag("caption"):
				return "Try: " + canonicalCmd(tool, "send file")
			case hasFlag("dry-run") || hasFlag("keep"):
				return "Try: " + canonicalCmd(tool, "send draft")
			case hasFlag("to") || hasFlag("message") || hasFlag("reply-to") || hasFlag("message-escapes"):
				return "Try: " + canonicalCmd(tool, "send text")
			}
		case "draft":
			switch {
			case hasFlag("rev"):
				return fmt.Sprintf("Try: %s draft edit <id> --rev <rev> --message \"...\"", tool)
			case hasFlag("to") || hasFlag("message") || hasFlag("file") || hasFlag("caption") || hasFlag("reply-to"):
				return "Try: " + canonicalCmd(tool, "draft create")
			}
		}
		for _, sub := range cmd.Commands() {
			if !Listed(sub) || slices.Contains(changes, sub.Name()) {
				continue
			}
			if hasVisibleFlag(sub, bare) {
				return "Try: " + canonicalCmd(tool, subPath(root, sub))
			}
		}
	}

	localNames, allNames := visibleFlagNames(cmd)
	allSet := make(map[string]bool, len(allNames))
	for _, n := range allNames {
		allSet[n] = true
	}
	if cands, ok := flagSynonyms[strings.ToLower(bare)]; ok {
		for _, c := range cands {
			if allSet[c] {
				return fmt.Sprintf("did you mean --%s? Try: %s --help", c, cmd.CommandPath())
			}
		}
	}
	if best := closestName(strings.ToLower(bare), allNames); best != "" {
		return fmt.Sprintf("did you mean --%s? Try: %s --help", best, cmd.CommandPath())
	}
	if len(localNames) > 0 {
		formatted := make([]string, len(localNames))
		for i, n := range localNames {
			formatted[i] = "--" + n
		}
		return fmt.Sprintf("valid flags for %s: %s; Try: %s --help", cmd.CommandPath(), strings.Join(formatted, ", "), cmd.CommandPath())
	}
	return fmt.Sprintf("Try: %s --help", cmd.CommandPath())
}

func hasVisibleFlag(cmd *subcmd.Command, name string) bool {
	found := false
	cmd.LocalFlags().VisitAll(func(f *subcmd.Flag) {
		if !f.Hidden && f.Name == name {
			found = true
		}
	})
	return found
}

func visibleFlagNames(cmd *subcmd.Command) (local, all []string) {
	seen := map[string]bool{}
	cmd.LocalFlags().VisitAll(func(f *subcmd.Flag) {
		if !f.Hidden && f.Name != "help" && f.Name != "version" {
			local = append(local, f.Name)
			all = append(all, f.Name)
			seen[f.Name] = true
		}
	})
	cmd.InheritedFlags().VisitAll(func(f *subcmd.Flag) {
		if !f.Hidden && f.Name != "help" && f.Name != "version" && !seen[f.Name] {
			all = append(all, f.Name)
			seen[f.Name] = true
		}
	})
	return local, all
}

func fallbackCmd(tool string, cmd *subcmd.Command, path string) string {
	if c := canonicalCmd(tool, path); !strings.HasSuffix(c, " --help") {
		return c
	}
	if cmd != nil && cmd.Example != "" {
		first, _, _ := strings.Cut(strings.TrimSpace(cmd.Example), "\n")
		if first = strings.TrimSpace(first); first != "" {
			return first
		}
	}
	if cmd != nil {
		return cmd.CommandPath() + " --help"
	}
	return tool + " --help"
}

func closestName(input string, candidates []string) string {
	if input == "" || len(candidates) == 0 {
		return ""
	}
	maxDist := 2
	if len(input) <= 2 {
		maxDist = 1
	}
	best, bestDist := "", maxDist+1
	for _, cand := range candidates {
		d := editDistance(input, cand)
		if d < bestDist {
			best, bestDist = cand, d
		}
	}
	if bestDist <= maxDist {
		return best
	}
	// Prefix match for longer partial names (e.g. "mess" -> "messages").
	if len(input) >= 3 {
		var prefix []string
		for _, cand := range candidates {
			if strings.HasPrefix(cand, input) {
				prefix = append(prefix, cand)
			}
		}
		if len(prefix) == 1 {
			return prefix[0]
		}
	}
	return ""
}

func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 {
		return len(rb)
	}
	if len(rb) == 0 {
		return len(ra)
	}
	prev := make([]int, len(rb)+1)
	curr := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		curr[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 0
			if ra[i-1] != rb[j-1] {
				cost = 1
			}
			curr[j] = min(prev[j]+1, curr[j-1]+1, prev[j-1]+cost)
		}
		prev, curr = curr, prev
	}
	return prev[len(rb)]
}
