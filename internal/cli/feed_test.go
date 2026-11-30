package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

func TestFeedShowsTheNewestItems(t *testing.T) {
	h := newHarness(t, "", false)
	if code := h.run("feed"); code != 0 || !strings.Contains(h.out.String(), "the feed is empty") {
		t.Fatalf("empty feed: %d %q %q", code, h.out, h.err)
	}
	ctx := context.Background()
	for i := 1; i <= 5; i++ {
		if err := h.srv.Store.AddFeed(ctx, store.FeedCommit, fmt.Sprintf("commit %d\nsecond line", i), 0); err != nil {
			t.Fatal(err)
		}
	}
	if code := h.run("feed", "--limit", "3"); code != 0 {
		t.Fatalf("feed: %d %q", code, h.err)
	}
	lines := strings.Split(strings.TrimSpace(h.out.String()), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], "commit 3 second line") || !strings.Contains(lines[2], "commit 5") {
		t.Errorf("want the newest three, oldest first, one line each: %q", h.out)
	}
	if !strings.Contains(lines[0], api.EventKind(store.FeedCommit)) {
		t.Errorf("the line does not name its event: %q", lines[0])
	}
	if code := h.run("feed", "--limit", "2", "--json"); code != 0 {
		t.Fatalf("feed --json: %d %q", code, h.err)
	}
	var e api.FeedEvent
	if err := json.Unmarshal([]byte(strings.SplitN(h.out.String(), "\n", 2)[0]), &e); err != nil || e.Text != "commit 4\nsecond line" || e.Event == "" {
		t.Errorf("json line: %+v %v (%q)", e, err, h.out)
	}
	if code := h.run("feed", "--limit", "0"); code != 0 || strings.Contains(h.out.String(), "empty") {
		t.Errorf("--limit 0 on a feed with items: %d %q", code, h.out)
	}
	if code := h.run("feed", "--limit", "-1"); code == 0 {
		t.Error("a negative limit was taken")
	}
}

// Feed text is printed on one line with no control character left to drive the
// terminal; --json keeps the text as it is, escaped by JSON.
func TestFeedStripsControlCharacters(t *testing.T) {
	h := newHarness(t, "", false)
	raw := "red \x1b[31mtext\x1b[0m\rover\tab\nnext \x07bell \u009bcsi \x7fdel"
	if err := h.srv.Store.AddFeed(context.Background(), store.FeedCommit, raw, 0); err != nil {
		t.Fatal(err)
	}
	if code := h.run("feed"); code != 0 {
		t.Fatalf("feed: %d %q", code, h.err)
	}
	out := strings.TrimSuffix(h.out.String(), "\n")
	for _, c := range out {
		if c < 0x20 || c == 0x7f || (c >= 0x80 && c <= 0x9f) {
			t.Fatalf("control character %U printed: %q", c, out)
		}
	}
	if !strings.Contains(out, "red \uFFFD[31mtext\uFFFD[0m\uFFFDover ab next \uFFFDbell \uFFFDcsi \uFFFDdel") {
		t.Errorf("text = %q", out)
	}
	if code := h.run("feed", "--json"); code != 0 {
		t.Fatalf("feed --json: %d %q", code, h.err)
	}
	var e api.FeedEvent
	if err := json.Unmarshal(h.out.Bytes(), &e); err != nil || e.Text != raw {
		t.Errorf("json keeps the text: %q %v", e.Text, err)
	}
}

// --follow prints what came before, then each new item, until the context ends.
func TestFeedFollowPrintsNewItems(t *testing.T) {
	h := newHarness(t, "", false)
	bg := context.Background()
	if err := h.srv.Store.AddFeed(bg, store.FeedCommit, "before", 0); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(bg, 10*time.Second)
	defer cancel()
	go func() {
		time.Sleep(300 * time.Millisecond)
		h.srv.Store.AddFeed(bg, store.FeedCommit, "after", 0)
	}()
	out := &lockedBuffer{}
	env := h.env
	env.Stdout = out
	done := make(chan int, 1)
	go func() { done <- Run(ctx, env, []string{"feed", "--follow"}) }()
	for !strings.Contains(out.String(), "after") {
		select {
		case code := <-done:
			t.Fatalf("follow ended early: %d %q", code, out)
		case <-ctx.Done():
			t.Fatalf("no new item printed: %q", out)
		case <-time.After(50 * time.Millisecond):
		}
	}
	cancel()
	if code := <-done; code != 0 {
		t.Errorf("a follow ended by the context: %d", code)
	}
	if !strings.Contains(out.String(), "before") {
		t.Errorf("follow did not show the newest items first: %q", out)
	}
}

// lockedBuffer is a bytes.Buffer safe to write from one goroutine and read from another.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
