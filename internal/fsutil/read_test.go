package fsutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadJSONNeverTakesABrokenFileForAnEmptyOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	v := map[string]int{}
	if err := ReadJSON(path, &v); err != nil {
		t.Fatalf("no file: %v", err)
	}
	os.WriteFile(path, []byte(`{"a":1`), 0o600)
	if err := ReadJSON(path, &v); err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("cut short: %v", err)
	}
	os.Remove(path)
	os.Mkdir(path, 0o700) // there, and can't be read
	if err := ReadJSON(path, &v); err == nil {
		t.Error("unreadable: no error")
	}
}

func TestLogLineCutShortDoesNotSpoilTheNext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	if lines, err := ReadLog(path); len(lines) != 0 || err != nil {
		t.Fatalf("no file: %q, %v", lines, err)
	}
	os.WriteFile(path, []byte("one\ntw"), 0o600)
	if lines, err := ReadLog(path); err != nil || len(lines) != 1 {
		t.Fatalf("cut short: %q, %v", lines, err)
	}
	if err := AppendLog(path, []byte("three\n")); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "one\nthree\n" {
		t.Errorf("log = %q", data)
	}
}
