package fold

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

func TestOverlappingScopeRefused(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.fold.Open(ctx, OpenRequest{RepoID: f.repo.ID, Name: "a", Scope: []string{"src/**", "README.md"}}); err != nil {
		t.Fatal(err)
	}
	_, err := f.fold.Open(ctx, OpenRequest{RepoID: f.repo.ID, Name: "b", Scope: []string{"README.md"}})
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "lane a") || !strings.Contains(err.Error(), "README.md") {
		t.Fatalf("overlap: %v", err)
	}
	// New paths: a glob below another lane's glob, before any file exists there.
	_, err = f.fold.Open(ctx, OpenRequest{RepoID: f.repo.ID, Name: "c", Scope: []string{"src/auth/**"}})
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("nested new path: %v", err)
	}
	// Disjoint is fine.
	if _, err := f.fold.Open(ctx, OpenRequest{RepoID: f.repo.ID, Name: "d", Scope: []string{"docs/**"}}); err != nil {
		t.Fatalf("disjoint: %v", err)
	}
}

func TestSharedPathsReported(t *testing.T) {
	f := newFixture(t)
	f.fold.Config, _ = config.Parse([]byte("repos:\n  app:\n    shared_paths: [README.md, .gitlab-ci.yml]\n"))
	o, err := f.fold.Open(context.Background(), OpenRequest{RepoID: f.repo.ID, Name: "s", Scope: []string{"README.md", "src/**"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Shared) != 1 || o.Shared[0] != "README.md" {
		t.Errorf("shared = %v", o.Shared)
	}
}

func pushRef(t *testing.T, dir, branch string) PushRef {
	t.Helper()
	sha := gitT(t, dir, "rev-parse", "HEAD")
	return PushRef{LocalRef: "refs/heads/" + branch, LocalSHA: sha, RemoteRef: "refs/heads/" + branch, RemoteSHA: strings.Repeat("0", 40)}
}

func TestCheckPush(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	l := f.open("work") // scope src/**
	f.commit(l.Worktree, "src/ok.go")

	v, err := f.fold.CheckPush(ctx, &l, &f.repo, l.Worktree, []PushRef{pushRef(t, l.Worktree, "work")})
	if err != nil || !v.OK {
		t.Fatalf("in-scope push: %+v %v", v, err)
	}

	f.commit(l.Worktree, "docs/stray.md")
	v, _ = f.fold.CheckPush(ctx, &l, &f.repo, l.Worktree, []PushRef{pushRef(t, l.Worktree, "work")})
	if v.OK || len(v.Problems) != 1 || !strings.Contains(v.Problems[0], "docs/stray.md") || strings.Contains(v.Problems[0], "src/ok.go") {
		t.Errorf("out-of-scope push: %+v", v)
	}

	other := pushRef(t, l.Worktree, "work")
	other.RemoteRef = "refs/heads/main"
	v, _ = f.fold.CheckPush(ctx, &l, &f.repo, l.Worktree, []PushRef{other})
	if v.OK || !strings.Contains(v.Problems[0], "pushes only its branch") {
		t.Errorf("push to main: %+v", v)
	}

	tag := pushRef(t, l.Worktree, "work")
	tag.RemoteRef = "refs/tags/v1.0.0"
	v, _ = f.fold.CheckPush(ctx, &l, &f.repo, l.Worktree, []PushRef{tag})
	if !v.OK || len(v.Problems) != 0 {
		t.Errorf("tag push in a repo whose tags are free: %+v", v)
	}

	// Not a lane: Shepherd stays out of the way.
	v, _ = f.fold.CheckPush(ctx, nil, nil, f.repo.Path, nil)
	if !v.OK || v.Lane != "" {
		t.Errorf("non-lane push: %+v", v)
	}
}

func TestCheckPushCountsOnlyNewCommits(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	l := f.open("inc")
	f.commit(l.Worktree, "src/a.go")
	gitT(t, l.Worktree, "push", "-q", "origin", "HEAD:inc")
	remote := gitT(t, l.Worktree, "rev-parse", "HEAD")
	f.commit(l.Worktree, "src/b.go")
	r := pushRef(t, l.Worktree, "inc")
	r.RemoteSHA = remote
	v, err := f.fold.CheckPush(ctx, &l, &f.repo, l.Worktree, []PushRef{r})
	if err != nil || !v.OK {
		t.Errorf("incremental push: %+v %v", v, err)
	}
}

func TestParsePushRefs(t *testing.T) {
	refs, err := ParsePushRefs("refs/heads/a 1111 refs/heads/a 0000\n\nrefs/heads/b 2222 refs/heads/b 3333\n")
	if err != nil || len(refs) != 2 || refs[1].RemoteSHA != "3333" {
		t.Errorf("refs = %+v, %v", refs, err)
	}
	if _, err := ParsePushRefs("bad line"); err == nil {
		t.Error("bad input accepted")
	}
}

func TestHookInstallStates(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	repo := f.repo.Path

	st, err := InstallHook(ctx, repo, "/usr/local/bin/shepherd")
	if err != nil || !st.Ours || st.Tracked {
		t.Fatalf("install: %+v %v", st, err)
	}
	if b, _ := os.ReadFile(st.Path); !strings.Contains(string(b), "hook pre-push") {
		t.Errorf("hook body:\n%s", b)
	}
	if st, _ = UninstallHook(ctx, repo); st.Ours {
		t.Error("still installed after uninstall")
	}

	// Someone else's hook is never replaced.
	os.WriteFile(st.Path, []byte("#!/bin/sh\necho mine\n"), 0o755)
	if _, err := InstallHook(ctx, repo, "x"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), HookLine) {
		t.Errorf("foreign hook: %v", err)
	}
	if st, _ = UninstallHook(ctx, repo); !st.Foreign {
		t.Error("uninstall touched a foreign hook")
	}
	os.Remove(st.Path)

	// core.hooksPath into the work tree: reported as tracked, and lane open does not write there.
	gitT(t, repo, "config", "core.hooksPath", ".githooks")
	f.fold.Exe = "/usr/local/bin/shepherd"
	o, err := f.fold.Open(ctx, OpenRequest{RepoID: f.repo.ID, Name: "h", Scope: []string{"x/**"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".githooks", "pre-push")); err == nil {
		t.Error("lane open wrote into a tracked hooks directory")
	}
	if len(o.Notes) != 1 || !strings.Contains(o.Notes[0], "outside .git") {
		t.Errorf("notes = %v", o.Notes)
	}

	// Default hooks dir: lane open installs it.
	gitT(t, repo, "config", "--unset", "core.hooksPath")
	o, err = f.fold.Open(ctx, OpenRequest{RepoID: f.repo.ID, Name: "h2", Scope: []string{"y/**"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Notes) != 1 || !strings.Contains(o.Notes[0], "installed the pre-push hook") {
		t.Errorf("notes = %v", o.Notes)
	}
}

func TestLaneSetup(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	os.WriteFile(filepath.Join(f.repo.Path, ".env"), []byte("SECRET=1\n"), 0o600)
	f.fold.Config, _ = config.Parse([]byte("repos:\n  app:\n    setup: cp \"$SHEPHERD_REPO/.env\" .env\n"))
	o, err := f.fold.Open(ctx, OpenRequest{RepoID: f.repo.ID, Name: "with-setup", Scope: []string{"src/**"}})
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(o.Worktree, ".env")); err != nil || string(b) != "SECRET=1\n" {
		t.Errorf(".env not set up: %q %v", b, err)
	}
	if len(o.Notes) == 0 || !strings.Contains(o.Notes[0], "setup done") {
		t.Errorf("notes = %v", o.Notes)
	}
	f.fold.Config, _ = config.Parse([]byte("repos:\n  app:\n    setup: echo nope; exit 3\n"))
	o, err = f.fold.Open(ctx, OpenRequest{RepoID: f.repo.ID, Name: "bad-setup", Scope: []string{"docs/**"}})
	if err != nil || o.State != "open" || !strings.Contains(o.Notes[0], "setup failed") || !strings.Contains(o.Notes[0], "nope") {
		t.Errorf("failed setup: %+v %v", o, err)
	}
}

func TestRescope(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.open("a") // src/**
	b, _ := f.fold.Open(ctx, OpenRequest{RepoID: f.repo.ID, Name: "b", Scope: []string{"docs/**"}})
	l, err := f.fold.Rescope(ctx, a.ID, []string{"Makefile", "bin/**"}, nil)
	if err != nil || strings.Join(l.Scope, " ") != "src/** Makefile bin/**" {
		t.Fatalf("add: %+v %v", l.Scope, err)
	}
	if _, err := f.fold.Rescope(ctx, a.ID, []string{"docs/a.md"}, nil); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "lane b") {
		t.Errorf("overlapping add: %v", err)
	}
	if l, _ := f.fold.Rescope(ctx, a.ID, nil, []string{"bin/**"}); strings.Join(l.Scope, " ") != "src/** Makefile" {
		t.Errorf("remove: %v", l.Scope)
	}
	if _, err := f.fold.Rescope(ctx, b.ID, nil, []string{"docs/**"}); !errors.Is(err, ErrRefused) {
		t.Errorf("removing the last glob: %v", err)
	}
}

func TestHookChainedInATrackedHooksDir(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// The repo's own tracked hook already calls Shepherd's check (as a project might).
	hooks := filepath.Join(f.repo.Path, ".githooks")
	os.MkdirAll(hooks, 0o755)
	os.WriteFile(filepath.Join(hooks, "pre-push"), []byte("#!/bin/sh\nshepherd hook pre-push \"$@\" || exit 1\n"), 0o755)
	gitT(t, f.repo.Path, "add", ".githooks")
	gitT(t, f.repo.Path, "commit", "-q", "-m", "hooks")
	gitT(t, f.repo.Path, "push", "-q", "origin", "HEAD:main")
	gitT(t, f.repo.Path, "config", "core.hooksPath", ".githooks")
	f.fold.Exe = "/usr/local/bin/shepherd"
	o, err := f.fold.Open(ctx, OpenRequest{RepoID: f.repo.ID, Name: "chained", Scope: []string{"x/**"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range o.Notes {
		if strings.Contains(n, "not enforced") {
			t.Errorf("a chained hook was reported as not enforcing: %s", n)
		}
	}
}

// rebasedLane opens a lane with one pushed in-scope commit, lands two commits on main
// from another clone, then rebases the lane onto them. It returns the lane and the ref a
// force push of the rebased branch would hand the hook: RemoteSHA is the old remote tip.
// With stale, the local origin/main is put back to where it was before the rebase.
func rebasedLane(t *testing.T, f *fixture, stale bool) (store.Lane, PushRef) {
	t.Helper()
	l := f.open("reb")
	f.commit(l.Worktree, "src/a.go")
	gitT(t, l.Worktree, "push", "-q", "origin", "HEAD:reb")
	old := gitT(t, l.Worktree, "rev-parse", "HEAD")
	was := gitT(t, l.Worktree, "rev-parse", "origin/main")

	seed := filepath.Join(filepath.Dir(f.origin), "seed")
	f.commit(seed, "docs/dev1.md")
	f.commit(seed, "ci/dev2.yml")
	gitT(t, seed, "push", "-q", "origin", "HEAD:main")

	gitT(t, l.Worktree, "fetch", "-q", "origin")
	gitT(t, l.Worktree, "rebase", "-q", "origin/main")
	if stale {
		gitT(t, l.Worktree, "update-ref", "refs/remotes/origin/main", was)
	}
	r := pushRef(t, l.Worktree, "reb")
	r.RemoteSHA = old
	return l, r
}

func TestCheckPushAfterRebaseJudgesOnlyTheLanesChanges(t *testing.T) {
	for _, stale := range []bool{false, true} {
		f := newFixture(t)
		ctx := context.Background()
		l, r := rebasedLane(t, f, stale)
		v, err := f.fold.CheckPush(ctx, &l, &f.repo, l.Worktree, []PushRef{r})
		if err != nil || !v.OK {
			t.Errorf("force push after rebase (stale origin/main=%v): %+v %v", stale, v, err)
		}
	}
}

func TestCheckPushAfterRebaseStillRefusesStrayChanges(t *testing.T) {
	for _, stale := range []bool{false, true} {
		f := newFixture(t)
		ctx := context.Background()
		l, r := rebasedLane(t, f, stale)
		f.commit(l.Worktree, "docs/stray.md")
		r.LocalSHA = gitT(t, l.Worktree, "rev-parse", "HEAD")
		v, _ := f.fold.CheckPush(ctx, &l, &f.repo, l.Worktree, []PushRef{r})
		if v.OK || len(v.Problems) != 1 || !strings.Contains(v.Problems[0], "docs/stray.md") ||
			strings.Contains(v.Problems[0], "dev1.md") || strings.Contains(v.Problems[0], "dev2.yml") {
			t.Errorf("stray change after rebase (stale=%v): %+v", stale, v)
		}
	}
}

func TestCheckPushFirstPushAfterRebaseAndFastForward(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	l, r := rebasedLane(t, f, true)
	r.RemoteSHA = strings.Repeat("0", 40) // a first push of the rebased branch
	if v, err := f.fold.CheckPush(ctx, &l, &f.repo, l.Worktree, []PushRef{r}); err != nil || !v.OK {
		t.Errorf("first push: %+v %v", v, err)
	}
	f.commit(l.Worktree, "docs/x.md")
	gitT(t, l.Worktree, "push", "-q", "-f", "origin", "HEAD~1:reb")
	r.RemoteSHA = gitT(t, l.Worktree, "rev-parse", "HEAD~1")
	r.LocalSHA = gitT(t, l.Worktree, "rev-parse", "HEAD")
	if v, _ := f.fold.CheckPush(ctx, &l, &f.repo, l.Worktree, []PushRef{r}); v.OK || !strings.Contains(v.Problems[0], "docs/x.md") {
		t.Errorf("fast-forward with a stray file: %+v", v)
	}
}

// A widening applies every approved glob in one step, and the very next push check, which
// reads the lane afresh as the daemon does, judges against the new scope. The push then
// goes to the bare origin.
func TestWidenReachesPushCheckAtOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	l := f.open("work") // src/**
	f.commit(l.Worktree, "src/ok.go")
	f.commit(l.Worktree, "docs/guide.md")
	f.commit(l.Worktree, "tools/run.sh")
	check := func() Verdict {
		t.Helper()
		cur, err := f.fold.Store.Lane(ctx, l.ID)
		if err != nil {
			t.Fatal(err)
		}
		v, err := f.fold.CheckPush(ctx, &cur, &f.repo, cur.Worktree, []PushRef{pushRef(t, cur.Worktree, "work")})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := check(); v.OK || !strings.Contains(v.Problems[0], "docs/guide.md") || !strings.Contains(v.Problems[0], "tools/run.sh") {
		t.Fatalf("before the widening: %+v", v)
	}
	got, err := f.fold.Rescope(ctx, l.ID, []string{"docs/**", "tools/**"}, nil)
	if err != nil || strings.Join(got.Scope, " ") != "src/** docs/** tools/**" {
		t.Fatalf("widen: %v %v", got.Scope, err)
	}
	if v := check(); !v.OK {
		t.Fatalf("after the widening, every approved glob applies: %+v", v)
	}
	gitT(t, l.Worktree, "push", "origin", "work")
	if gitT(t, f.repo.Path, "ls-remote", "origin", "refs/heads/work") == "" {
		t.Error("the widened push did not reach origin")
	}
}

// A widening with one glob another lane holds applies none of them.
func TestWidenRefusedAppliesNone(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.open("a")
	if _, err := f.fold.Open(ctx, OpenRequest{RepoID: f.repo.ID, Name: "b", Scope: []string{"docs/**"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.fold.Rescope(ctx, a.ID, []string{"tools/**", "docs/a.md"}, nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("overlap: %v", err)
	}
	cur, _ := f.fold.Store.Lane(ctx, a.ID)
	if strings.Join(cur.Scope, " ") != "src/**" {
		t.Errorf("scope after a refused widening: %v", cur.Scope)
	}
}

// Widenings that arrive together each keep their globs: none is written over by another
// that read the old scope.
func TestConcurrentWidensKeepEveryGlob(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	l := f.open("work")
	globs := []string{"docs/**", "tools/**", "bin/**", "ci/**", "web/**", "cmd/**"}
	var wg sync.WaitGroup
	for _, g := range globs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.fold.Rescope(ctx, l.ID, []string{g}, nil); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	cur, _ := f.fold.Store.Lane(ctx, l.ID)
	if len(cur.Scope) != 1+len(globs) {
		t.Errorf("scope after concurrent widens: %v", cur.Scope)
	}
}

// A widening refused by a lane whose work has landed says so and names the lane to close:
// its branch has commits of its own and all are in origin's base, or its merge request is
// recorded as merged. A lane with no commits of its own is not called merged.
func TestWidenRefusedNamesALandedLane(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.open("a") // src/**
	b, err := f.fold.Open(ctx, OpenRequest{RepoID: f.repo.ID, Name: "b", Scope: []string{"docs/**"}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.fold.Rescope(ctx, a.ID, []string{"docs/a.md"}, nil)
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "lane b") || strings.Contains(err.Error(), "merged") || strings.Contains(err.Error(), "close lane") {
		t.Fatalf("a lane with no work of its own: %v", err)
	}
	// Only fast-forwarded to its base, which moved on from another clone: its tip is in
	// origin/main and its reflog moved, but none of its own commits are there.
	other := filepath.Join(t.TempDir(), "other")
	gitT(t, f.repo.Path, "clone", "-q", f.origin, other)
	os.MkdirAll(filepath.Join(other, "lib"), 0o755)
	os.WriteFile(filepath.Join(other, "lib", "x.go"), []byte("package lib\n"), 0o644)
	gitT(t, other, "add", ".")
	gitT(t, other, "commit", "-q", "-m", "lib: x")
	gitT(t, other, "push", "-q", "origin", "HEAD:main")
	gitT(t, b.Worktree, "fetch", "-q", "origin")
	gitT(t, b.Worktree, "merge", "-q", "--ff-only", "origin/main")
	_, err = f.fold.Rescope(ctx, a.ID, []string{"docs/a.md"}, nil)
	if !errors.Is(err, ErrRefused) || strings.Contains(err.Error(), "merged") || strings.Contains(err.Error(), "close lane") {
		t.Fatalf("a lane only fast-forwarded to its base: %v", err)
	}
	os.MkdirAll(filepath.Join(b.Worktree, "docs"), 0o755)
	os.WriteFile(filepath.Join(b.Worktree, "docs", "b.md"), []byte("b\n"), 0o644)
	gitT(t, b.Worktree, "add", ".")
	gitT(t, b.Worktree, "commit", "-q", "-m", "docs: b")
	_, err = f.fold.Rescope(ctx, a.ID, []string{"docs/a.md"}, nil)
	if !errors.Is(err, ErrRefused) || strings.Contains(err.Error(), "merged") {
		t.Fatalf("a lane whose work has not landed: %v", err)
	}
	gitT(t, b.Worktree, "push", "-q", "origin", "HEAD:main")
	gitT(t, f.repo.Path, "fetch", "-q", "origin")
	_, err = f.fold.Rescope(ctx, a.ID, []string{"docs/a.md"}, nil)
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "lane b's own commits are already merged into origin/main") || !strings.Contains(err.Error(), "close lane b") {
		t.Fatalf("a lane whose branch is merged: %v", err)
	}

	// A squash merge leaves the branch out of main; the merge request recorded as merged
	// says it instead.
	c, err := f.fold.Open(ctx, OpenRequest{RepoID: f.repo.ID, Name: "c", Scope: []string{"tools/**"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.fold.Store.PutLaneForge(ctx, store.LaneForge{LaneID: c.ID, MR: 7, MRState: "merged"}); err != nil {
		t.Fatal(err)
	}
	_, err = f.fold.Rescope(ctx, a.ID, []string{"tools/x.sh"}, nil)
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "lane c's merge request is merged") || !strings.Contains(err.Error(), "close lane c") {
		t.Fatalf("a lane whose merge request is merged: %v", err)
	}
}

// A narrowing is judged against the scope as it is when it runs, under the repo's lock: a
// glob dropped since the caller read the scope is no ground to narrow into.
func TestNarrowJudgesTheCurrentScope(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, err := f.fold.Open(ctx, OpenRequest{RepoID: f.repo.ID, Name: "a", Scope: []string{"src/**", "docs/**"}})
	if err != nil {
		t.Fatal(err)
	}
	// Another rescope drops docs/** after a caller read the old scope.
	if _, err := f.fold.Rescope(ctx, a.ID, nil, []string{"docs/**"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.fold.Narrow(ctx, a.ID, []string{"src/**"}, []string{"docs/x/**"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("a narrowing into a dropped glob: %v", err)
	}
	if l, _ := f.fold.Store.Lane(ctx, a.ID); strings.Join(l.Scope, ",") != "src/**" {
		t.Fatalf("a refused narrowing changed the scope: %v", l.Scope)
	}
	l, changed, err := f.fold.Narrow(ctx, a.ID, []string{"src/**"}, []string{"src/a/**"})
	if err != nil || !changed || strings.Join(l.Scope, ",") != "src/a/**" {
		t.Fatalf("narrow: %+v %v %v", l.Scope, changed, err)
	}
	if _, changed, err := f.fold.Narrow(ctx, a.ID, nil, []string{"src/a/**"}); err != nil || changed {
		t.Fatalf("a narrowing to the same scope: %v %v", changed, err)
	}
}
