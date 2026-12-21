package groupbrief

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/git"
)

func TestMain(m *testing.M) {
	git.ClearEnvConfig()
	os.Exit(m.Run())
}

func sh(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// docsRepo is a clone of a bare origin whose default branch is main.
func docsRepo(t *testing.T) (clone string) {
	t.Helper()
	root := t.TempDir()
	bare, clone := filepath.Join(root, "o.git"), filepath.Join(root, "c")
	if out, err := exec.Command("git", "init", "--bare", bare).CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	sh(t, bare, "symbolic-ref", "HEAD", "refs/heads/main")
	if out, err := exec.Command("git", "clone", bare, clone).CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	sh(t, clone, "checkout", "-b", "main")
	return clone
}

func commitBrief(t *testing.T, clone, text string) {
	t.Helper()
	f := filepath.Join(clone, "groups", "p", "brief.md")
	os.MkdirAll(filepath.Dir(f), 0o755)
	os.WriteFile(f, []byte(text), 0o644)
	sh(t, clone, "add", ".")
	sh(t, clone, "commit", "-m", "brief")
	sh(t, clone, "push", "-u", "origin", "main")
}

var src = config.BriefSource{Repo: "docs"}

func TestReadApprovedTip(t *testing.T) {
	clone := docsRepo(t)
	commitBrief(t, clone, "Ship the thing.\n")
	r := &Reader{}
	b, err := r.ForGroup(context.Background(), "p", src, clone)
	if err != nil || b.Text != "Ship the thing." || b.Commit == "" || time.Since(b.Approved) > time.Minute {
		t.Fatalf("got %+v, %v", b, err)
	}
}

func TestMissing(t *testing.T) {
	ctx := context.Background()
	clone := docsRepo(t)
	r := &Reader{}
	// No commits at all, then a repo without the file, then no repo.
	if _, err := r.ForGroup(ctx, "p", src, clone); !errors.Is(err, ErrMissing) {
		t.Errorf("empty repo: %v", err)
	}
	commitBrief(t, clone, "x")
	if _, err := r.ForGroup(ctx, "other", src, clone); !errors.Is(err, ErrMissing) {
		t.Errorf("no file: %v", err)
	}
	if _, err := r.ForGroup(ctx, "p", src, filepath.Join(t.TempDir(), "none")); !errors.Is(err, ErrMissing) {
		t.Errorf("no repo: %v", err)
	}
	if _, err := r.Read(ctx, clone, "nope", "groups/p/brief.md"); !errors.Is(err, ErrMissing) {
		t.Errorf("no ref: %v", err)
	}
}

func TestUnmergedEditIsNotApproved(t *testing.T) {
	ctx := context.Background()
	clone := docsRepo(t)
	commitBrief(t, clone, "approved")
	// An edit on a side branch, and an uncommitted one on main, are both ignored.
	sh(t, clone, "checkout", "-b", "edit")
	commitBrief(t, clone, "proposed")
	sh(t, clone, "checkout", "main")
	os.WriteFile(filepath.Join(clone, "groups", "p", "brief.md"), []byte("scribble"), 0o644)
	b, err := (&Reader{}).ForGroup(ctx, "p", src, clone)
	if err != nil || b.Text != "approved" {
		t.Fatalf("got %+v, %v", b, err)
	}
}

func TestCacheRefresh(t *testing.T) {
	ctx := context.Background()
	clone := docsRepo(t)
	commitBrief(t, clone, "one")
	now := time.Now()
	r := &Reader{TTL: time.Minute, Now: func() time.Time { return now }}
	get := func() string {
		b, err := r.ForGroup(ctx, "p", src, clone)
		if err != nil {
			t.Fatal(err)
		}
		return b.Text
	}
	if get() != "one" {
		t.Fatal("first read")
	}
	commitBrief(t, clone, "two")
	if get() != "one" {
		t.Error("within the TTL the cached read is reused")
	}
	now = now.Add(2 * time.Minute)
	if get() != "two" {
		t.Error("after the TTL the file is read again")
	}
}

func TestUnpushedLocalBranchIsNotApproved(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	local := filepath.Join(root, "local")
	if out, err := exec.Command("git", "init", local).CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	sh(t, local, "checkout", "-b", "main")
	commitBriefLocal(t, local, "never pushed")
	if _, err := (&Reader{}).ForGroup(ctx, "p", src, local); !errors.Is(err, ErrMissing) {
		t.Fatalf("a repo with no remote branch read its local main: %v", err)
	}
}

func commitBriefLocal(t *testing.T, dir, text string) {
	t.Helper()
	f := filepath.Join(dir, "groups", "p", "brief.md")
	os.MkdirAll(filepath.Dir(f), 0o755)
	os.WriteFile(f, []byte(text), 0o644)
	sh(t, dir, "add", ".")
	sh(t, dir, "commit", "-m", "brief")
}

func TestUnpushedCommitOnMainIsNotApproved(t *testing.T) {
	clone := docsRepo(t)
	commitBrief(t, clone, "approved")
	commitBriefLocal(t, clone, "unpushed")
	b, err := (&Reader{}).ForGroup(context.Background(), "p", src, clone)
	if err != nil || b.Text != "approved" {
		t.Fatalf("got %+v, %v", b, err)
	}
}

func TestExplicitRefIsTheRemoteBranch(t *testing.T) {
	ctx := context.Background()
	clone := docsRepo(t)
	commitBrief(t, clone, "approved")
	commitBriefLocal(t, clone, "unpushed")
	// A local feature branch with no remote twin is not readable by name.
	sh(t, clone, "checkout", "-b", "draft")
	commitBriefLocal(t, clone, "draft only")
	sh(t, clone, "checkout", "main")
	for _, ref := range []string{"main", "origin/main", "refs/remotes/origin/main"} {
		b, err := (&Reader{}).Read(ctx, clone, ref, "groups/p/brief.md")
		if err != nil || b.Text != "approved" || b.Ref != "origin/main" {
			t.Errorf("ref %q: %+v, %v", ref, b, err)
		}
	}
	if _, err := (&Reader{}).Read(ctx, clone, "draft", "groups/p/brief.md"); !errors.Is(err, ErrMissing) {
		t.Errorf("an unpushed local branch was read: %v", err)
	}
}

func TestPlainDirectoryInsideARepoIsNotTheRepo(t *testing.T) {
	clone := docsRepo(t)
	commitBrief(t, clone, "outer")
	inner := filepath.Join(clone, "not-a-repo")
	os.MkdirAll(inner, 0o755)
	if _, err := (&Reader{}).ForGroup(context.Background(), "p", src, inner); !errors.Is(err, ErrMissing) {
		t.Fatalf("read the enclosing repo's brief: %v", err)
	}
}

// A brief at the old default path, projects/{name}/brief.md, is read while the new one
// has none and the source sets no path; the new path wins once it has a file.
func TestLegacyDefaultPath(t *testing.T) {
	ctx := context.Background()
	clone := docsRepo(t)
	put := func(dir, text string) {
		f := filepath.Join(clone, dir, "p", "brief.md")
		os.MkdirAll(filepath.Dir(f), 0o755)
		os.WriteFile(f, []byte(text), 0o644)
		sh(t, clone, "add", ".")
		sh(t, clone, "commit", "-m", "brief")
		sh(t, clone, "push", "-u", "origin", "main")
	}
	put("projects", "Old place.\n")
	if b, err := (&Reader{}).ForGroup(ctx, "p", src, clone); err != nil || b.Text != "Old place." {
		t.Fatalf("legacy path: %+v, %v", b, err)
	}
	if _, err := (&Reader{}).ForGroup(ctx, "p", config.BriefSource{Repo: "docs", Path: "groups/{name}/brief.md"}, clone); !errors.Is(err, ErrMissing) {
		t.Errorf("an explicit path fell back: %v", err)
	}
	put("groups", "New place.\n")
	if b, err := (&Reader{}).ForGroup(ctx, "p", src, clone); err != nil || b.Text != "New place." {
		t.Fatalf("new path: %+v, %v", b, err)
	}
}
