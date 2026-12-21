package fold

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ubixsys/ubixshepherd/internal/git"
)

// A part of a file, and a search of a repo's files (docs/repo-files.md): so a reader that
// pays for every character it reads (the front desk) reads only the lines it needs, and
// finds them first.

// MaxFileScan is the largest file a windowed read or a search looks into. A window of a
// bigger file is answered too_large, as a whole read past MaxFileText is.
const MaxFileScan = 8 << 20

// FileWindow is the part of a file a read returns: lines from Offset (1-based; 0 is the
// first) for at most Limit lines (0 is no limit), and at most Max bytes of text (0, or
// more than MaxFileText, is MaxFileText). A window always holds at least one line, cut
// at Max when that line alone is longer.
type FileWindow struct {
	Offset, Limit, Max int
}

// ReadFileWindow reads the lines of file p at src the window names, with where they are:
// From and To (1-based, inclusive), the file's Lines, and More when lines follow.
func ReadFileWindow(ctx context.Context, src FileSource, p string, w FileWindow) (FileRead, error) {
	p, err := CleanFilePath(p)
	if err != nil {
		return FileRead{}, err
	}
	if p == "" {
		return FileRead{}, refuse("name a file: the repo's root is a directory")
	}
	if w.Offset < 0 || w.Limit < 0 || w.Max < 0 {
		return FileRead{}, refuse("offset, limit and max are counts: none is negative")
	}
	if w.Max == 0 || w.Max > MaxFileText {
		w.Max = MaxFileText
	}
	e, obj, err := entryAt(ctx, src, p)
	if err != nil {
		return FileRead{}, err
	}
	if e.Kind != FileText {
		return FileRead{}, refuse("%s is a %s, not a file Shepherd reads", p, kindWord(e.Kind))
	}
	out := FileRead{FileSource: src, Path: p, Size: e.Size, Executable: e.Executable}
	if e.Size > MaxFileScan {
		out.TooLarge = true
		return out, nil
	}
	b, over, err := git.Output(ctx, src.Dir, MaxFileScan, "cat-file", "blob", obj)
	switch {
	case err != nil:
		return FileRead{}, err
	case over:
		out.TooLarge = true
		return out, nil
	case bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b):
		out.Binary = true
		return out, nil
	}
	lines := strings.SplitAfter(string(b), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	out.Lines = len(lines)
	first := max(w.Offset, 1)
	if first > len(lines) {
		if len(lines) == 0 && first == 1 {
			return out, nil
		}
		return FileRead{}, refuse("%s has %d lines: line %d is past its end", p, len(lines), first)
	}
	var text strings.Builder
	i := first - 1
	for ; i < len(lines); i++ {
		if w.Limit > 0 && i-(first-1) >= w.Limit {
			break
		}
		l := lines[i]
		if text.Len()+len(l) > w.Max {
			if text.Len() == 0 {
				text.WriteString(cutRunes(l, w.Max))
				out.Cut = true
				i++
			}
			break
		}
		text.WriteString(l)
	}
	out.Text, out.From, out.To, out.More = text.String(), first, i, i < len(lines)
	return out, nil
}

// cutRunes is s cut to at most n bytes on a rune's boundary.
func cutRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Search limits.
const (
	// MaxSearchHits is the most matching lines a search returns; MaxSearchLine the most
	// bytes of one line it shows.
	MaxSearchHits = 200
	MaxSearchLine = 300
)

// maxSearchOut caps what git grep may write before the search stops reading it, and
// searchTimeout how long it may run: a regular expression can be slow however little it
// matches. Variables, so tests can make them small.
var (
	maxSearchOut  int64 = 1 << 20
	searchTimeout       = 10 * time.Second
)

// SearchQuery is a search of a repo's text files at one commit: Pattern, a fixed string
// unless Regex (an extended regular expression), under Path ("" the whole repo), at most
// Max lines (0, or more than MaxSearchHits, is MaxSearchHits).
type SearchQuery struct {
	Pattern    string
	Path       string
	Regex      bool
	IgnoreCase bool
	Max        int
}

// SearchHit is one matching line.
type SearchHit struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
	// Cut says Text was cut to MaxSearchLine bytes.
	Cut bool `json:"cut,omitempty"`
}

// FileSearch is a search's answer: the hits, in path and line order, and More when there
// were more than it returns.
type FileSearch struct {
	FileSource
	Pattern string      `json:"pattern"`
	Path    string      `json:"path,omitempty"`
	Hits    []SearchHit `json:"hits"`
	More    bool        `json:"more,omitempty"`
}

// SearchFiles finds the lines of the repo's text files at src that match q, by git grep
// at the commit: nothing is read from the disk's checkout, and binary files are skipped.
func SearchFiles(ctx context.Context, src FileSource, q SearchQuery) (FileSearch, error) {
	if strings.TrimSpace(q.Pattern) == "" {
		return FileSearch{}, refuse("search for something: the pattern is empty")
	}
	if strings.ContainsAny(q.Pattern, "\n\x00") {
		return FileSearch{}, refuse("a pattern is one line")
	}
	p, err := CleanFilePath(q.Path)
	if err != nil {
		return FileSearch{}, err
	}
	if q.Max <= 0 || q.Max > MaxSearchHits {
		q.Max = MaxSearchHits
	}
	args := []string{"grep", "-n", "-z", "-I", "--no-color"}
	if q.Regex {
		args = append(args, "-E")
	} else {
		args = append(args, "-F")
	}
	if q.IgnoreCase {
		args = append(args, "-i")
	}
	args = append(args, "-e", q.Pattern, src.Commit, "--")
	if p != "" {
		args = append(args, ":(literal)"+p)
	}
	searchCtx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	b, over, err := git.OutputExit(searchCtx, src.Dir, maxSearchOut, 1, args...)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(searchCtx.Err(), context.DeadlineExceeded) {
			return FileSearch{}, refuse("the search took over %s: narrow it with a path or a simpler pattern", searchTimeout)
		}
		return FileSearch{}, refuse("search failed: %v", err)
	}
	out := FileSearch{FileSource: src, Pattern: q.Pattern, Path: p, Hits: []SearchHit{}, More: over}
	if over {
		// The cap cut the output mid-line: the last line is not whole, so it is no hit.
		if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
			b = b[:i+1]
		} else {
			b = nil
		}
	}
	prefix := src.Commit + ":"
	for _, l := range strings.Split(string(b), "\n") {
		rest, ok := strings.CutPrefix(l, prefix)
		if !ok {
			continue
		}
		// With -z, the path and the line number each end with a NUL: a path may hold ':'.
		file, after, ok := strings.Cut(rest, "\x00")
		if !ok {
			continue
		}
		num, text, ok := strings.Cut(after, "\x00")
		n, err := strconv.Atoi(num)
		if !ok || err != nil {
			continue
		}
		if len(out.Hits) == q.Max {
			out.More = true
			break
		}
		h := SearchHit{Path: file, Line: n, Text: text}
		if len(text) > MaxSearchLine {
			h.Text, h.Cut = cutRunes(text, MaxSearchLine), true
		}
		out.Hits = append(out.Hits, h)
	}
	return out, nil
}
