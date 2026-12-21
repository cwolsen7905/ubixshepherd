package fold

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A part of a file: lines from an offset, at most a limit of them and a byte cap, with
// where they are in the file; a file past MaxFileText is read in parts.
func TestReadFileWindow(t *testing.T) {
	f := newFixture(t)
	app := f.repo.Path
	var b strings.Builder
	for i := 1; i <= 10; i++ {
		b.WriteString("line " + string(rune('0'+i%10)) + "\n")
	}
	os.WriteFile(filepath.Join(app, "ten.txt"), []byte(b.String()), 0o644)
	long := strings.Repeat("é", 100) + "\n"
	os.WriteFile(filepath.Join(app, "long.txt"), []byte(long), 0o644)
	os.WriteFile(filepath.Join(app, "big.txt"), []byte(strings.Repeat("abcdefghi\n", MaxFileText/10+100)), 0o644)
	os.WriteFile(filepath.Join(app, "empty.txt"), nil, 0o644)
	gitT(t, app, "add", ".")
	gitT(t, app, "commit", "-q", "-m", "w")
	gitT(t, app, "push", "-q", "origin", "HEAD:main")
	ctx := context.Background()
	src, err := FilesAt(ctx, f.repo, nil, "", "main")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadFileWindow(ctx, src, "ten.txt", FileWindow{Offset: 3, Limit: 2})
	if err != nil || got.Text != "line 3\nline 4\n" || got.From != 3 || got.To != 4 || got.Lines != 10 || !got.More {
		t.Fatalf("lines 3-4: %+v %v", got, err)
	}
	got, err = ReadFileWindow(ctx, src, "ten.txt", FileWindow{Offset: 9})
	if err != nil || got.Text != "line 9\nline 0\n" || got.To != 10 || got.More {
		t.Fatalf("to the end: %+v %v", got, err)
	}
	got, err = ReadFileWindow(ctx, src, "ten.txt", FileWindow{Max: 15})
	if err != nil || got.Text != "line 1\nline 2\n" || got.To != 2 || !got.More {
		t.Fatalf("by bytes: %+v %v", got, err)
	}
	got, err = ReadFileWindow(ctx, src, "long.txt", FileWindow{Max: 11})
	if err != nil || got.Text != strings.Repeat("é", 5) || !got.Cut || got.To != 1 {
		t.Fatalf("one long line, cut on a rune: %+v %v", got, err)
	}
	if _, err := ReadFileWindow(ctx, src, "ten.txt", FileWindow{Offset: 11}); !errors.Is(err, ErrRefused) {
		t.Fatalf("past the end: %v", err)
	}
	if got, err := ReadFileWindow(ctx, src, "empty.txt", FileWindow{}); err != nil || got.Lines != 0 || got.Text != "" {
		t.Fatalf("an empty file: %+v %v", got, err)
	}
	// A file over the whole read's cap is read in parts.
	if whole, _ := ReadFile(ctx, src, "big.txt"); !whole.TooLarge {
		t.Fatal("big.txt is not over the cap")
	}
	got, err = ReadFileWindow(ctx, src, "big.txt", FileWindow{Offset: MaxFileText / 10, Limit: 3})
	if err != nil || got.Text != strings.Repeat("abcdefghi\n", 3) || got.TooLarge || !got.More {
		t.Fatalf("a part of a big file: %+v %v", got.FileSource, err)
	}
}

// A search finds lines at the commit, with paths and line numbers, as a fixed string or a
// regular expression, under a path, capped; a path holding a colon is read whole.
func TestSearchFiles(t *testing.T) {
	f := newFixture(t)
	app := f.repo.Path
	os.MkdirAll(filepath.Join(app, "docs"), 0o755)
	os.WriteFile(filepath.Join(app, "docs", "status.md"), []byte("# Status\n\nDone: the parser.\nNext: a.b(c)\n"), 0o644)
	os.WriteFile(filepath.Join(app, "notes:1.txt"), []byte("Next: colon\n"), 0o644)
	os.WriteFile(filepath.Join(app, "bin.dat"), []byte("Next\x00binary"), 0o644)
	os.WriteFile(filepath.Join(app, "many.txt"), []byte(strings.Repeat("hit\n", MaxSearchHits+5)), 0o644)
	gitT(t, app, "add", ".")
	gitT(t, app, "commit", "-q", "-m", "s")
	gitT(t, app, "push", "-q", "origin", "HEAD:main")
	// Only on disk: never searched.
	os.WriteFile(filepath.Join(app, "docs", "draft.md"), []byte("Next: unsaved\n"), 0o644)
	ctx := context.Background()
	src, err := FilesAt(ctx, f.repo, nil, "", "main")
	if err != nil {
		t.Fatal(err)
	}
	got, err := SearchFiles(ctx, src, SearchQuery{Pattern: "Next:"})
	if err != nil || len(got.Hits) != 2 || got.Hits[0] != (SearchHit{Path: "docs/status.md", Line: 4, Text: "Next: a.b(c)"}) || got.Hits[1].Path != "notes:1.txt" || got.More {
		t.Fatalf("a fixed string: %+v %v", got.Hits, err)
	}
	if got, err := SearchFiles(ctx, src, SearchQuery{Pattern: "a.b(c)", Path: "docs"}); err != nil || len(got.Hits) != 1 {
		t.Fatalf("a fixed string is not a pattern: %+v %v", got.Hits, err)
	}
	if got, err := SearchFiles(ctx, src, SearchQuery{Pattern: "^done", Regex: true, IgnoreCase: true}); err != nil || len(got.Hits) != 1 || got.Hits[0].Line != 3 {
		t.Fatalf("a regular expression, any case: %+v %v", got.Hits, err)
	}
	if got, err := SearchFiles(ctx, src, SearchQuery{Pattern: "nowhere at all"}); err != nil || len(got.Hits) != 0 {
		t.Fatalf("no match: %+v %v", got, err)
	}
	if got, err := SearchFiles(ctx, src, SearchQuery{Pattern: "hit"}); err != nil || len(got.Hits) != MaxSearchHits || !got.More {
		t.Fatalf("capped: %d %v %v", len(got.Hits), got.More, err)
	}
	if got, err := SearchFiles(ctx, src, SearchQuery{Pattern: "hit", Max: 3}); err != nil || len(got.Hits) != 3 || !got.More {
		t.Fatalf("max: %d %v", len(got.Hits), err)
	}
	for _, q := range []SearchQuery{{Pattern: " "}, {Pattern: "a\nb"}, {Pattern: "x", Path: "../etc"}} {
		if _, err := SearchFiles(ctx, src, q); !errors.Is(err, ErrRefused) {
			t.Errorf("%+v: %v", q, err)
		}
	}
	if got, err := SearchFiles(ctx, src, SearchQuery{Pattern: "--help"}); err != nil || len(got.Hits) != 0 {
		t.Fatalf("a pattern like an option: %+v %v", got, err)
	}
}

// A search cut off by the output cap returns only whole lines, and says more match; one
// that runs too long is refused with why.
func TestSearchFilesCapAndTimeout(t *testing.T) {
	f := newFixture(t)
	app := f.repo.Path
	os.WriteFile(filepath.Join(app, "many.txt"), []byte(strings.Repeat("hit hit hit hit hit\n", 50)), 0o644)
	gitT(t, app, "add", ".")
	gitT(t, app, "commit", "-q", "-m", "s")
	gitT(t, app, "push", "-q", "origin", "HEAD:main")
	ctx := context.Background()
	src, err := FilesAt(ctx, f.repo, nil, "", "main")
	if err != nil {
		t.Fatal(err)
	}
	oldOut, oldTime := maxSearchOut, searchTimeout
	t.Cleanup(func() { maxSearchOut, searchTimeout = oldOut, oldTime })
	// Each line of output is the commit, the path, the number and the text: cut inside the
	// fourth line's text.
	line := int64(len(src.Commit) + len(":many.txt") + 2 + len("1") + len("hit hit hit hit hit") + 1)
	maxSearchOut = 3*line + 10
	got, err := SearchFiles(ctx, src, SearchQuery{Pattern: "hit"})
	if err != nil || !got.More || len(got.Hits) != 3 {
		t.Fatalf("a capped search: %d hits, more %v, %v", len(got.Hits), got.More, err)
	}
	for _, h := range got.Hits {
		if h.Text != "hit hit hit hit hit" {
			t.Fatalf("a partial line was returned as a hit: %+v", h)
		}
	}
	maxSearchOut, searchTimeout = oldOut, time.Nanosecond
	if _, err := SearchFiles(ctx, src, SearchQuery{Pattern: "hit"}); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "took over") {
		t.Fatalf("a search past its time: %v", err)
	}
}
