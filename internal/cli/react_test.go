package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

func TestEmojiTakesOneEmojiAndRefusesWords(t *testing.T) {
	kissCouple := "\U0001f469\U0001f3fd\u200d\u2764\ufe0f\u200d\U0001f48b\u200d\U0001f468\U0001f3fe" // 35 UTF-8 bytes
	for in, want := range map[string]string{
		"👍": "👍", " ❤️ ": "❤️", "👍🏽": "👍🏽", "👨‍👩‍👧": "👨‍👩‍👧", "🇩🇪": "🇩🇪", "1️⃣": "1️⃣", "1⃣": "1⃣", "#️⃣": "#️⃣", "*️⃣": "*️⃣",
		"🏴\U000e0067\U000e0062\U000e0073\U000e0063\U000e0074\U000e007f": "🏴\U000e0067\U000e0062\U000e0073\U000e0063\U000e0074\U000e007f",
		"❤": "❤", "❤‍🔥": "❤‍🔥", "🙂‍↔️": "🙂‍↔️", "‼️": "‼️",
		kissCouple: kissCouple,
	} {
		if got, err := Emoji(in); err != nil || got != want {
			t.Errorf("Emoji(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "  ", "ok", "a👍", "👍 👍", "👍👍", "🇩🇪🇫🇷", "🇩", "1️⃣2️⃣", "123", "#",
		"👍\x1b[2J", "👍\u200d", "\u200d👍", "👍\u200d\u200d👍", "🏽", "\ufe0f",
		"🏴\U000e0067", "👍^", "\xff", strings.Repeat("👍", 9),
	} {
		if _, err := Emoji(in); out.Describe(err).Code != "usage" {
			t.Errorf("Emoji(%q) = %v, want a usage error", in, err)
		}
	}
}

func TestReactCommandRunsOnceWithTheEmojiOrNone(t *testing.T) {
	for _, tc := range []struct {
		args      []string
		asJSON    bool
		emoji     string
		want, err string
	}{
		{args: []string{"--emoji", " 👍 "}, emoji: "👍", want: "Reacted 👍 to 42 in user7\n"},
		{args: []string{"--remove"}, emoji: "", want: "Took back your reaction to 42 in user7\n"},
		{args: []string{"--emoji", "👍"}, asJSON: true, emoji: "👍", want: `"summary":"reacted 👍 to 42 in user7"`},
		{args: []string{"--remove", "--emoji", "👍"}, err: "don't go together"},
		{args: nil, err: "no emoji"},
		{args: []string{"--emoji", "yes"}, err: "not an emoji"},
	} {
		var buf bytes.Buffer
		var runs []string
		mode := out.Mode{}
		cmd := ReactCommand{
			Run: func(chat, id, emoji string) (any, error) {
				runs = append(runs, chat+" "+id+" "+emoji)
				return map[string]any{"chat": "user7", "id": "42", "emoji": emoji}, nil
			},
			JSON: &tc.asJSON, Mode: &mode, Out: &buf,
		}.Cobra()
		cmd.SetArgs(append([]string{"--chat", "Dana", "--id", "42"}, tc.args...))
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		err := cmd.Execute()
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) || len(runs) != 0 {
				t.Errorf("%v: err %v, ran %v; want %q and no run", tc.args, err, runs, tc.err)
			}
			continue
		}
		if err != nil || len(runs) != 1 || runs[0] != "Dana 42 "+tc.emoji {
			t.Errorf("%v: err %v, ran %q", tc.args, err, runs)
		}
		if !strings.Contains(buf.String(), tc.want) {
			t.Errorf("%v: printed %q, want %q", tc.args, buf.String(), tc.want)
		}
	}
}
