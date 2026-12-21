package fold

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// historyFixture is the fixture with a few commits on the local main after init:
// src/a.go, then src/deep/b.go, then docs/x.md, then src/a.go again.
func historyFixture(t *testing.T) (*fixture, FileSource) {
	t.Helper()
	f := newFixture(t)
	app := f.repo.Path
	f.commit(app, "src/a.go")
	f.commit(app, "src/deep/b.go")
	f.commit(app, "docs/x.md")
	writeT(t, app, "src/a.go", "changed\n")
	gitT(t, app, "commit", "-q", "-am", "change a.go")
	src, err := FilesAt(context.Background(), f.repo, nil, "main", "main")
	if err != nil {
		t.Fatal(err)
	}
	return f, src
}

func writeT(t *testing.T, dir, file, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func subjects(cs []CommitInfo) string {
	var s []string
	for _, c := range cs {
		s = append(s, c.Subject)
	}
	return strings.Join(s, ", ")
}

func TestFileLog(t *testing.T) {
	_, src := historyFixture(t)
	ctx := context.Background()
	all, err := FileLog(ctx, src, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := subjects(all.Commits); got != "change a.go, add docs/x.md, add src/deep/b.go, add src/a.go, init" || all.More {
		t.Fatalf("the whole repo: %s (more %v)", got, all.More)
	}
	c := all.Commits[0]
	if c.Commit != src.Commit || c.Author != "t" || c.Date.IsZero() {
		t.Fatalf("a commit: %+v", c)
	}
	a, err := FileLog(ctx, src, "src/a.go", 0)
	if err != nil || subjects(a.Commits) != "change a.go, add src/a.go" || a.Path != "src/a.go" {
		t.Fatalf("a file: %+v %v", a, err)
	}
	dir, err := FileLog(ctx, src, "src/", 1)
	if err != nil || subjects(dir.Commits) != "change a.go" || !dir.More {
		t.Fatalf("a directory, one commit: %+v %v", dir, err)
	}
	if _, err := FileLog(ctx, src, "nope.go", 0); !errors.Is(err, ErrNoFile) {
		t.Fatalf("a path not there: %v", err)
	}
	if _, err := FileLog(ctx, src, "../x", 0); !errors.Is(err, ErrRefused) {
		t.Fatalf("a path out of the repo: %v", err)
	}
	// The cap cuts a record: what is whole is kept, and More says there is more.
	old := historyOut
	historyOut = 120
	t.Cleanup(func() { historyOut = old })
	cut, err := FileLog(ctx, src, "", 0)
	if err != nil || len(cut.Commits) == 0 || len(cut.Commits) >= 5 || !cut.More {
		t.Fatalf("over the cap: %+v %v", cut, err)
	}
}

func TestLastCommits(t *testing.T) {
	_, src := historyFixture(t)
	ctx := context.Background()
	root, err := LastCommits(ctx, src, "")
	if err != nil || root.Partial {
		t.Fatalf("root: %+v %v", root, err)
	}
	want := map[string]string{"README.md": "init", "docs": "add docs/x.md", "src": "change a.go"}
	if len(root.Entries) != len(want) {
		t.Fatalf("root: %+v", root.Entries)
	}
	for name, subject := range want {
		if root.Entries[name].Subject != subject {
			t.Errorf("%s: %+v, want %q", name, root.Entries[name], subject)
		}
	}
	sub, err := LastCommits(ctx, src, "src")
	if err != nil || sub.Path != "src" || sub.Entries["a.go"].Subject != "change a.go" || sub.Entries["deep"].Subject != "add src/deep/b.go" || len(sub.Entries) != 2 {
		t.Fatalf("src: %+v %v", sub, err)
	}
	// A whole answer is kept for the next read of that commit and path.
	lastCommitsCache.Lock()
	_, kept := lastCommitsCache.byKey[src.Dir+"\x00"+src.Commit+"\x00src"]
	lastCommitsCache.Unlock()
	if !kept {
		t.Fatal("a whole answer was not cached")
	}
	if _, err := LastCommits(ctx, src, "src/a.go"); !errors.Is(err, ErrRefused) {
		t.Fatalf("a file: %v", err)
	}

	// A walk that stops early says so, and is not cached.
	old := lastCommitsScan
	lastCommitsScan = 1
	t.Cleanup(func() { lastCommitsScan = old })
	part, err := LastCommits(ctx, src, "docs")
	if err != nil {
		t.Fatal(err)
	}
	if part.Entries["x.md"].Subject != "add docs/x.md" || part.Partial {
		t.Fatalf("docs in one commit: %+v", part)
	}
	part, err = LastCommits(ctx, FileSource{Dir: src.Dir, Ref: "main~1", Commit: gitT(t, src.Dir, "rev-parse", "main~1")}, "")
	if err != nil || !part.Partial || part.Entries["docs"].Subject != "add docs/x.md" || len(part.Entries) != 1 {
		t.Fatalf("root in one commit: %+v %v", part, err)
	}
}

func TestListRefs(t *testing.T) {
	f, src := historyFixture(t)
	app := f.repo.Path
	gitT(t, app, "branch", "feat/x")
	gitT(t, app, "tag", "v1.0.0", "main~2")
	gitT(t, app, "tag", "-a", "-m", "annotated", "v1.1.0", "main~1")
	refs, err := ListRefs(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	names := func(rs []RefInfo) string {
		var s []string
		for _, r := range rs {
			s = append(s, r.Kind+":"+r.Name)
		}
		return strings.Join(s, " ")
	}
	if got := names(refs.Remote); got != "remote:origin/main" {
		t.Fatalf("remote: %s", got)
	}
	if got := names(refs.Branches); !strings.Contains(got, "branch:main") || !strings.Contains(got, "branch:feat/x") {
		t.Fatalf("branches: %s", got)
	}
	if got := names(refs.Tags); !strings.Contains(got, "tag:v1.0.0") || !strings.Contains(got, "tag:v1.1.0") {
		t.Fatalf("tags: %s", got)
	}
	for _, r := range refs.Tags {
		// An annotated tag names the commit it points at, not the tag object.
		if r.Name == "v1.1.0" && r.Commit != gitT(t, app, "rev-parse", "main~1") {
			t.Fatalf("annotated tag: %+v", r)
		}
	}
	if refs.Ref != "main" || refs.Commit != src.Commit || len(refs.More) != 0 {
		t.Fatalf("the read's own ref: %+v", refs.FileSource)
	}
}

func TestListRefsMoreWithFilteredRemoteHead(t *testing.T) {
	f, src := historyFixture(t)
	app := f.repo.Path
	gitT(t, app, "push", "-q", "origin", "HEAD:main")
	old := gitT(t, app, "rev-parse", "main~1")
	for i := 0; i < MaxRefs; i++ {
		gitT(t, f.origin, "update-ref", fmt.Sprintf("refs/heads/stale/%03d", i), old)
	}
	gitT(t, app, "fetch", "-q", "origin")

	refs, err := ListRefs(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs.Remote) != MaxRefs {
		t.Fatalf("remote refs = %d, want %d", len(refs.Remote), MaxRefs)
	}
	for _, kind := range refs.More {
		if kind == RefRemote {
			return
		}
	}
	t.Fatalf("remote refs were capped without a more marker: %+v", refs.More)
}
