package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/store"
)

func TestWriteQuestionShowsWhatItIsAbout(t *testing.T) {
	var b bytes.Buffer
	writeQuestion(&b, store.Question{ID: 3, State: "open", Turn: 2, Text: "Ship?", Repo: "app", LaneID: 4, NextID: 9})
	if got := b.String(); !strings.Contains(got, "app  lane 4  item 9  Ship?") {
		t.Errorf("linked: %q", got)
	}
	b.Reset()
	writeQuestion(&b, store.Question{ID: 3, State: "open", Turn: 2, Text: "Ship?"})
	if got := b.String(); got != "Q3  open  turn 2  Ship?\n" {
		t.Errorf("plain: %q", got)
	}
	b.Reset()
	writeQuestion(&b, store.Question{ID: 5, State: "answered", Text: "Close lane 841?", Options: []string{"close it", "keep it"}, Recommendation: "close it", Answer: "keep it"})
	want := "Q5  answered  turn 0  Close lane 841?\n      1. close it  (recommended)\n      2. keep it\n      Answer: keep it\n"
	if got := b.String(); got != want {
		t.Errorf("shaped:\n%q\nwant\n%q", got, want)
	}
}

func TestQuestionOpenToolPassesTheLinks(t *testing.T) {
	var open mcpTool
	for _, tl := range mcpTools() {
		if tl.Name == "question_open" {
			open = tl
		}
	}
	if open.Name == "" {
		t.Fatal("no question_open tool")
	}
	args, err := open.args(map[string]any{"text": "Ship?", "lane": float64(4), "item": float64(9)})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(args, " "); got != "question open Ship? --lane 4 --item 9" {
		t.Errorf("linked: %q", got)
	}
	args, _ = open.args(map[string]any{"text": "Ship?"})
	if got := strings.Join(args, " "); got != "question open Ship?" {
		t.Errorf("plain: %q", got)
	}
	args, err = open.args(map[string]any{"text": "Close lane 841?", "options": []any{"close it", "keep it"}, "recommendation": "close it"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(args, "|"); got != "question|open|Close lane 841?|--option|close it|--option|keep it|--recommendation|close it" {
		t.Errorf("shaped: %q", got)
	}
}
