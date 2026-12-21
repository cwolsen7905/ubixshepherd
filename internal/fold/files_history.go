package fold

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/git"
)

// A repo's history as its file reads show it (docs/repo-files.md): the commits that
// touched a path, the last commit of each entry of a directory, and the branches and
// tags a read can name. All read git's objects at one commit, like the other reads, and
// none changes anything.

// CommitInfo is one commit as a read shows it.
type CommitInfo struct {
	Commit  string    `json:"commit"`
	Author  string    `json:"author"`
	Date    time.Time `json:"date"`
	Subject string    `json:"subject"`
}

// History limits: a history read returns at most MaxHistory commits, DefaultHistory
// when none is asked for.
const (
	MaxHistory     = 100
	DefaultHistory = 20
)

// historyOut caps what one history read takes from git, and historyTimeout how long a
// history or last-commits read may run. Variables, so tests can make them small.
var (
	historyOut     int64 = 1 << 20
	historyTimeout       = 10 * time.Second
)

// FileHistory is the commits that touched a path, newest first, from the source's
// commit; More says older ones follow.
type FileHistory struct {
	FileSource
	Path    string       `json:"path"`
	Commits []CommitInfo `json:"commits"`
	More    bool         `json:"more,omitempty"`
}

// logFormat is one commit per record: \x1e, then its id, author, date and subject by \x1f.
const logFormat = "--format=%x1e%H%x1f%an%x1f%aI%x1f%s"

// parseCommit reads one record of logFormat (without its \x1e).
func parseCommit(rec string) (CommitInfo, bool) {
	p := strings.SplitN(rec, "\x1f", 4)
	if len(p) != 4 || len(p[0]) < 40 {
		return CommitInfo{}, false
	}
	c := CommitInfo{Commit: p[0], Author: p[1], Subject: strings.TrimRight(p[3], "\n")}
	c.Date, _ = time.Parse(time.RFC3339, p[2])
	return c, true
}

// historyArgs is git log at src's commit, read-only, following no rename (a path names
// what is at it now).
func historyArgs(src FileSource, extra ...string) []string {
	args := []string{"--no-optional-locks", "-c", "core.quotepath=off", "log", "--no-color", "--no-show-signature", logFormat}
	return append(append(args, extra...), src.Commit)
}

// pathspec is the literal pathspec of a repo path, none for the root.
func pathspec(p string) []string {
	if p == "" {
		return []string{"--"}
	}
	return []string{"--", ":(literal)" + p}
}

// FileLog lists the commits that touched p ("" the whole repo) at src, newest first: at
// most max (0 is DefaultHistory, at most MaxHistory).
func FileLog(ctx context.Context, src FileSource, p string, max int) (FileHistory, error) {
	p, err := CleanFilePath(p)
	if err != nil {
		return FileHistory{}, err
	}
	if p != "" {
		if _, _, err := entryAt(ctx, src, p); err != nil {
			return FileHistory{}, err
		}
	}
	if max <= 0 {
		max = DefaultHistory
	}
	max = min(max, MaxHistory)
	ctx, cancel := context.WithTimeout(ctx, historyTimeout)
	defer cancel()
	args := append(historyArgs(src, "-n", strconv.Itoa(max+1)), pathspec(p)...)
	b, over, err := git.Output(ctx, src.Dir, historyOut, args...)
	if err != nil {
		if ctx.Err() != nil {
			return FileHistory{}, refuse("the history took over %s to read", historyTimeout)
		}
		return FileHistory{}, err
	}
	out := FileHistory{FileSource: src, Path: p, Commits: []CommitInfo{}}
	recs := strings.Split(string(b), "\x1e")
	if over && len(recs) > 0 {
		// The cap cut the last record: it is not whole.
		recs, out.More = recs[:len(recs)-1], true
	}
	for _, rec := range recs {
		if c, ok := parseCommit(rec); ok {
			out.Commits = append(out.Commits, c)
		}
	}
	if len(out.Commits) > max {
		out.Commits, out.More = out.Commits[:max], true
	}
	return out, nil
}

// DirCommits is the last commit that touched each entry of a directory, by the entry's
// name, from the source's commit. Partial says the walk stopped (at lastCommitsScan
// commits or historyTimeout) before every entry was found: an entry not in Entries is
// older than that, or a submodule's history git does not show here.
type DirCommits struct {
	FileSource
	Path    string                `json:"path"`
	Entries map[string]CommitInfo `json:"entries"`
	Partial bool                  `json:"partial,omitempty"`
}

// lastCommitsScan is the most commits one last-commits read walks.
var lastCommitsScan = 5000

// lastCommitsCache keeps answers by repo directory, commit and path: a commit's history
// never changes, so a whole answer is good for as long as it is kept, and a partial one
// for partialKeep, so a directory too deep to walk is not walked again on every read. It
// holds at most lastCommitsKeep answers, dropping the oldest first. flight is the walks
// under way, by the same key: a read of a key being walked waits for that walk.
var lastCommitsCache = struct {
	sync.Mutex
	order  []string
	byKey  map[string]lastKept
	flight map[string]*lastFlight
}{byKey: map[string]lastKept{}, flight: map[string]*lastFlight{}}

type lastKept struct {
	d DirCommits
	// until is when a partial answer stops being served; zero for a whole one.
	until time.Time
}

type lastFlight struct {
	done chan struct{}
	d    DirCommits
	err  error
}

const (
	lastCommitsKeep = 256
	partialKeep     = time.Minute
)

// lastCommitsWalks bounds the walks that run at once, across every repo: a read past it
// waits for one to end.
var lastCommitsWalks = make(chan struct{}, 2)

// LastCommits finds the last commit that touched each entry of the directory p ("" the
// root) at src, in one walk of the history that stops when every entry is found. At most
// two walks run at once, one a key; answers are cached (lastCommitsCache).
func LastCommits(ctx context.Context, src FileSource, p string) (DirCommits, error) {
	list, err := ListFiles(ctx, src, p)
	if err != nil {
		return DirCommits{}, err
	}
	key := src.Dir + "\x00" + src.Commit + "\x00" + list.Path
	c := &lastCommitsCache
	c.Lock()
	if hit, ok := c.byKey[key]; ok && (hit.until.IsZero() || time.Now().Before(hit.until)) {
		c.Unlock()
		hit.d.FileSource = src
		return hit.d, nil
	}
	if f := c.flight[key]; f != nil {
		c.Unlock()
		select {
		case <-f.done:
		case <-ctx.Done():
			return DirCommits{}, ctx.Err()
		}
		if f.err != nil {
			return DirCommits{}, f.err
		}
		d := f.d
		d.FileSource = src
		return d, nil
	}
	f := &lastFlight{done: make(chan struct{})}
	c.flight[key] = f
	c.Unlock()
	defer func() {
		c.Lock()
		delete(c.flight, key)
		if f.err == nil {
			kept := lastKept{d: f.d}
			if f.d.Partial {
				kept.until = time.Now().Add(partialKeep)
			}
			if _, ok := c.byKey[key]; !ok {
				c.order = append(c.order, key)
				if len(c.order) > lastCommitsKeep {
					delete(c.byKey, c.order[0])
					c.order = c.order[1:]
				}
			}
			c.byKey[key] = kept
		}
		c.Unlock()
		close(f.done)
	}()
	slotCtx, cancelSlot := context.WithTimeout(context.WithoutCancel(ctx), historyTimeout)
	defer cancelSlot()
	select {
	case lastCommitsWalks <- struct{}{}:
	case <-slotCtx.Done():
		f.err = slotCtx.Err()
		return DirCommits{}, f.err
	}
	// The walk is for every read waiting on it, so one reader going away does not end it:
	// historyTimeout does.
	f.d, f.err = walkLastCommits(context.WithoutCancel(ctx), src, list)
	<-lastCommitsWalks
	return f.d, f.err
}

// walkLastCommits is LastCommits' walk of the history of the directory list.
func walkLastCommits(ctx context.Context, src FileSource, list FileList) (DirCommits, error) {
	p := list.Path
	out := DirCommits{FileSource: src, Path: p, Entries: map[string]CommitInfo{}}
	want := map[string]bool{}
	for _, e := range list.Entries {
		want[e.Name] = true
	}
	prefix := ""
	if p != "" {
		prefix = p + "/"
	}
	ctx, cancel := context.WithTimeout(ctx, historyTimeout)
	defer cancel()
	var cur CommitInfo
	seen := 0
	args := append(historyArgs(src, "--name-only", "-n", strconv.Itoa(lastCommitsScan)), pathspec(p)...)
	_, err := git.Lines(ctx, src.Dir, func(line string) bool {
		if rec, ok := strings.CutPrefix(line, "\x1e"); ok {
			cur, _ = parseCommit(rec)
			seen++
			return true
		}
		name, ok := strings.CutPrefix(line, prefix)
		if !ok || name == "" || cur.Commit == "" {
			return true
		}
		name, _, _ = strings.Cut(name, "/")
		if want[name] {
			if _, done := out.Entries[name]; !done {
				out.Entries[name] = cur
			}
		}
		return len(out.Entries) < len(want)
	}, args...)
	switch {
	case errors.Is(err, context.DeadlineExceeded) || err != nil && ctx.Err() != nil:
		out.Partial = true
	case err != nil:
		return DirCommits{}, err
	case len(out.Entries) < len(want) && seen >= lastCommitsScan:
		out.Partial = true
	}
	return out, nil
}

// Ref kinds, as RefInfo.Kind says them.
const (
	RefRemote = "remote" // a branch on origin, as of the last fetch
	RefBranch = "branch" // a local branch: a lane's, or one made by hand
	RefTag    = "tag"
)

// RefInfo is a branch or tag a read can name: Name is what to pass as ref.
type RefInfo struct {
	Name   string    `json:"name"`
	Kind   string    `json:"kind"`
	Commit string    `json:"commit"`
	Date   time.Time `json:"date,omitzero"`
}

// MaxRefs is the most refs of each kind a refs read returns, the newest first.
const MaxRefs = 200

// RefList is the branches on origin, the local branches and the tags of a repo, each
// the most recently committed first, and the ref a read names by default. More names a
// kind that had more than MaxRefs.
type RefList struct {
	FileSource
	Remote   []RefInfo `json:"remote"`
	Branches []RefInfo `json:"branches"`
	Tags     []RefInfo `json:"tags"`
	More     []string  `json:"more,omitempty"`
}

// ListRefs lists the refs of the repo src reads: the same in every worktree of it.
// src.Ref and src.Commit are the read's own, so a page shows where it is among them.
func ListRefs(ctx context.Context, src FileSource) (RefList, error) {
	out := RefList{FileSource: src, Remote: []RefInfo{}, Branches: []RefInfo{}, Tags: []RefInfo{}}
	for _, k := range []struct {
		kind, ns, strip string
		into            *[]RefInfo
	}{
		{RefRemote, "refs/remotes/origin", "refs/remotes/", &out.Remote},
		{RefBranch, "refs/heads", "refs/heads/", &out.Branches},
		{RefTag, "refs/tags", "refs/tags/", &out.Tags},
	} {
		// A tag's commit is the one it points at, through an annotated tag's object.
		raw, err := git.Run(ctx, src.Dir, "--no-optional-locks", "for-each-ref", "--sort=-creatordate", "--count="+strconv.Itoa(MaxRefs+1),
			"--format=%(refname)%1f%(if)%(*objectname)%(then)%(*objectname)%(else)%(objectname)%(end)%1f%(creatordate:iso-strict)", k.ns)
		if err != nil {
			return RefList{}, fmt.Errorf("listing %s: %w", k.ns, err)
		}
		lines := []string{}
		if raw != "" {
			lines = strings.Split(raw, "\n")
		}
		more := len(lines) > MaxRefs
		for _, line := range lines {
			p := strings.Split(line, "\x1f")
			if len(p) != 3 || p[0] == "refs/remotes/origin/HEAD" {
				continue
			}
			r := RefInfo{Name: strings.TrimPrefix(p[0], k.strip), Kind: k.kind, Commit: p[1]}
			r.Date, _ = time.Parse(time.RFC3339, p[2])
			if CheckFileRef(r.Name) != nil {
				continue // a name a read would refuse is no choice
			}
			*k.into = append(*k.into, r)
		}
		if len(*k.into) > MaxRefs {
			*k.into = (*k.into)[:MaxRefs]
			more = true
		}
		if more {
			out.More = append(out.More, k.kind)
		}
	}
	return out, nil
}
