package cli

import "testing"

func TestSpamTextSaysWhatWasDone(t *testing.T) {
	say := SpamText("WhatsApp")
	for _, tc := range []struct {
		res  map[string]any
		want string
	}{
		{map[string]any{"chat": "Dana", "reported": true, "blocked": true, "deleted": true}, "Reported, blocked and deleted Dana"},
		{map[string]any{"chat": "Dana", "reported": false, "blocked": true, "deleted": true}, "Blocked and deleted Dana; WhatsApp was not told it was spam"},
		{map[string]any{"chat": "Club", "reported": true, "left": true, "deleted": true}, "Reported, left and deleted Club"},
		{map[string]any{"chat": "Club", "left": true, "deleted": true}, "Left and deleted Club; WhatsApp was not told it was spam"},
		{map[string]any{"chat": "Dana\x1b[2J", "deleted": true}, "Deleted Dana; WhatsApp was not told it was spam"},
	} {
		if got := say(tc.res); got != tc.want {
			t.Errorf("SpamText(%v) = %q, want %q", tc.res, got, tc.want)
		}
	}
}
