package tgexport

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The benchmarks run on one chat of 100,000 messages, made once. Syncing to
// disk is most of what a write costs, so where the chat lives matters: set
// TGCLI_BENCH_DIR to a folder on a real disk (the default temp folder is
// often memory).
const (
	benchMessages = 100_000
	benchFirstID  = 1_000_000
)

var bench struct {
	once sync.Once
	root string
	err  error
}

func benchMessage(id int64) *Message {
	m := &Message{
		ID:   id,
		Date: time.Unix(1700000000+id*30, 0),
		From: sam,
		Text: Plain(strings.Repeat("The tide turns at six and the boat leaves soon after. ", 1+int(id%4))),
	}
	switch {
	case id%2 == 0:
		m.From = ada
	case id%7 == 0:
		m.ReplyToMessageID = id - 3
	}
	if id%10 == 0 {
		m.Photo = &Photo{Path: fmt.Sprintf("photos/photo_%d@25-12-2024_00-11-00.jpg", id), FileSize: 48213, Width: 1280, Height: 960}
	}
	if id%20 == 0 {
		m.Reactions = []Reaction{{Type: "emoji", Count: 1, Emoji: "👍", Recent: []ReactionRecent{{From: *sam, Date: m.Date}}}}
	}
	return m
}

func benchChat(b *testing.B) (*Store, *Chat) {
	b.Helper()
	bench.once.Do(func() {
		dir := os.Getenv("TGCLI_BENCH_DIR")
		if dir == "" {
			dir = os.TempDir()
		}
		if bench.root, bench.err = os.MkdirTemp(dir, "tgexport-bench-"); bench.err != nil {
			return
		}
		s, err := Open(Options{Root: bench.root, Location: utc})
		if err != nil {
			bench.err = err
			return
		}
		c, _, err := s.EnsureChat(UserPeer(102), ChatPersonal, "Sam Lee", "")
		for id := int64(0); err == nil && id < benchMessages; id += 1000 {
			page := make([]*Message, 1000)
			for i := range page {
				page[i] = benchMessage(benchFirstID + id + int64(i))
			}
			err = put(c, page...)
		}
		bench.err = err
	})
	if bench.err != nil {
		b.Fatal(bench.err)
	}
	s, err := Open(Options{Root: bench.root, Location: utc})
	if err != nil {
		b.Fatal(err)
	}
	c, err := s.Chat(UserPeer(102))
	if err != nil {
		b.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(c.Dir(), ResultFile)); err == nil {
		b.ReportMetric(float64(fi.Size())/(1<<20), "MB-file")
	}
	return s, c
}

func TestMain(m *testing.M) {
	code := m.Run()
	if bench.root != "" {
		os.RemoveAll(bench.root)
	}
	os.Exit(code)
}

// Opening a chat whose index is on disk: the usual start.
func BenchmarkOpen(b *testing.B) {
	benchChat(b)
	for b.Loop() {
		s, err := Open(Options{Root: bench.root, Location: utc})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := s.Chat(UserPeer(102)); err != nil {
			b.Fatal(err)
		}
	}
}

// Opening it with the index lost: result.json is read through.
func BenchmarkOpenWithoutIndex(b *testing.B) {
	s, _ := benchChat(b)
	for b.Loop() {
		b.StopTimer()
		os.Remove(s.indexPath(UserPeer(102)))
		b.StartTimer()
		s, err := Open(Options{Root: bench.root, Location: utc, ReadOnly: true})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := s.Chat(UserPeer(102)); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	benchChat(b) // writes the index again
}

// Reading every message into a Message.
func BenchmarkReadAll(b *testing.B) {
	_, c := benchChat(b)
	for b.Loop() {
		n := 0
		for _, err := range c.Messages() {
			if err != nil {
				b.Fatal(err)
			}
			n++
		}
		if n < benchMessages {
			b.Fatal(n)
		}
	}
}

func BenchmarkReadOne(b *testing.B) {
	_, c := benchChat(b)
	id := int64(benchFirstID)
	for b.Loop() {
		if _, err := c.Message(id); err != nil {
			b.Fatal(err)
		}
		id = benchFirstID + (id-benchFirstID+7919)%(benchMessages/2)
	}
}

func BenchmarkAppendOne(b *testing.B) {
	_, c := benchChat(b)
	_, last, _ := c.Bounds()
	for b.Loop() {
		last++
		if err := put(c, benchMessage(last)); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReplaceMiddle(b *testing.B) {
	_, c := benchChat(b)
	m := benchMessage(benchFirstID + benchMessages/2)
	for b.Loop() {
		m.Text = Plain(m.PlainText() + "!")
		if err := put(c, m); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRemoveOne(b *testing.B) {
	_, c := benchChat(b)
	id := int64(benchFirstID + benchMessages/2)
	for b.Loop() {
		b.StopTimer()
		for id++; !c.Has(id); id++ {
		}
		b.StartTimer()
		if removed, err := c.Change(nil, []int64{id}); err != nil || len(removed) != 1 {
			b.Fatal(removed, err)
		}
	}
}

// A page of 100 messages older than everything on disk.
func BenchmarkInsertOlderPage(b *testing.B) {
	_, c := benchChat(b)
	first, _, _ := c.Bounds()
	for b.Loop() {
		page := make([]*Message, 100)
		for i := range page {
			first--
			page[i] = benchMessage(first)
		}
		if err := put(c, page...); err != nil {
			b.Fatal(err)
		}
	}
}
