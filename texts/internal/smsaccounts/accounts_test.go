package smsaccounts

import "testing"

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		" Galaxy S25 ": "Galaxy S25", "": "", ".hidden": "", "a/b": "", "Pending": "", "two\nlines": "",
	} {
		if got := CleanName(in); got != want {
			t.Errorf("CleanName(%q) = %q, want %q", in, got, want)
		}
	}
}
