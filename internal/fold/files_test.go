package fold

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/store"
)

// filesFixture is the fixture with a richer main on origin: a directory, an executable,
// a binary file, a file over the cap, and two symlinks (one inside the repo, one out of
// it), all pushed.
func filesFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	app := f.repo.Path
	write := func(p string, b []byte, mode os.FileMode) {
		os.MkdirAll(filepath.Dir(filepath.Join(app, p)), 0o755)
		if err := os.WriteFile(filepath.Join(app, p), b, mode); err != nil {
			t.Fatal(err)
		}
	}
	write("src/main.go", []byte("package main\n\n// tabs\tand spaces  \n"), 0o644)
	write("src/deep/x.txt", []byte("x\n"), 0o644)
	write("run.sh", []byte("#!/bin/sh\n"), 0o755)
	write("logo.bin", []byte{0x89, 'P', 'N', 'G', 0, 1, 2}, 0o644)
	write("big.txt", []byte(strings.Repeat("a", MaxFileText+1)), 0o644)
	gitT(t, app, "add", ".")
	gitT(t, app, "update-index", "--chmod=+x", "run.sh")
	// Symlinks go in through the index, so the test needs no symlink support on disk.
	for name, target := range map[string]string{"inside": "src/main.go", "outside": "/etc/passwd", "up": "../../.."} {
		cmd := exec.Command("git", "-C", app, "hash-object", "-w", "--stdin")
		cmd.Stdin = strings.NewReader(target)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		gitT(t, app, "update-index", "--add", "--cacheinfo", "120000,"+strings.TrimSpace(string(out))+","+name)
	}
	gitT(t, app, "commit", "-q", "-m", "files")
	gitT(t, app, "push", "-q", "origin", "HEAD:main")
	return f
}

func TestFilesListAndReadAtTheBaseBranch(t *testing.T) {
	f := filesFixture(t)
	ctx := context.Background()
	// A commit only on the local checkout is not on origin/main, which is the default.
	f.commit(f.repo.Path, "local-only.txt")
	src, err := FilesAt(ctx, f.repo, nil, "", "main")
	if err != nil {
		t.Fatal(err)
	}
	if src.Ref != "origin/main" || len(src.Commit) < 40 {
		t.Fatalf("source: %+v", src)
	}
	root, err := ListFiles(ctx, src, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range root.Entries {
		got = append(got, e.Kind+":"+e.Name)
	}
	want := "dir:src file:README.md file:big.txt symlink:inside file:logo.bin symlink:outside file:run.sh symlink:up"
	if strings.Join(got, " ") != want {
		t.Fatalf("root:\n got %s\nwant %s", strings.Join(got, " "), want)
	}
	for _, e := range root.Entries {
		if e.Name == "run.sh" && !e.Executable || e.Name == "README.md" && (e.Size != 3 || e.Executable) {
			t.Fatalf("entry: %+v", e)
		}
	}
	sub, err := ListFiles(ctx, src, "src/")
	if err != nil || sub.Path != "src" || len(sub.Entries) != 2 || sub.Entries[0].Path != "src/deep" || sub.Entries[1].Path != "src/main.go" {
		t.Fatalf("src: %+v %v", sub, err)
	}

	txt, err := ReadFile(ctx, src, "./src/main.go")
	if err != nil || txt.Text != "package main\n\n// tabs\tand spaces  \n" || txt.Path != "src/main.go" || txt.Binary || txt.TooLarge {
		t.Fatalf("text: %+v %v", txt, err)
	}
	bin, err := ReadFile(ctx, src, "logo.bin")
	if err != nil || !bin.Binary || bin.Text != "" || bin.Size != 7 {
		t.Fatalf("binary: %+v %v", bin, err)
	}
	big, err := ReadFile(ctx, src, "big.txt")
	if err != nil || !big.TooLarge || big.Text != "" || big.Size != MaxFileText+1 {
		t.Fatalf("too large: %+v %v", big.FileSource, err)
	}
	if _, err := ReadFile(ctx, src, "local-only.txt"); !errors.Is(err, ErrNoFile) {
		t.Fatalf("a file not on origin/main: %v", err)
	}
	// The local branch is read when asked for.
	if src, err := FilesAt(ctx, f.repo, nil, "main", "main"); err != nil {
		t.Fatal(err)
	} else if r, err := ReadFile(ctx, src, "local-only.txt"); err != nil || r.Text != "local-only.txt\n" {
		t.Fatalf("the local main: %+v %v", r, err)
	}
}

func TestFilesNeverFollowOrLeave(t *testing.T) {
	f := filesFixture(t)
	ctx := context.Background()
	src, err := FilesAt(ctx, f.repo, nil, "", "main")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"inside", "outside", "up"} {
		if _, err := ReadFile(ctx, src, p); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "symlink") {
			t.Errorf("read symlink %s: %v", p, err)
		}
		if _, err := ListFiles(ctx, src, p); !errors.Is(err, ErrRefused) {
			t.Errorf("list symlink %s: %v", p, err)
		}
		// Nothing below a symlink is found: git's lookup does not follow it.
		if _, err := ReadFile(ctx, src, p+"/passwd"); !errors.Is(err, ErrNoFile) {
			t.Errorf("below symlink %s: %v", p, err)
		}
	}
	for _, p := range []string{"../x", "src/../../x", "/etc/passwd", `src\main.go`, "C:/x", "a\x00b", ".."} {
		if _, err := ReadFile(ctx, src, p); !errors.Is(err, ErrRefused) {
			t.Errorf("read %q: %v", p, err)
		}
		if _, err := ListFiles(ctx, src, p); !errors.Is(err, ErrRefused) {
			t.Errorf("list %q: %v", p, err)
		}
	}
	if _, err := ReadFile(ctx, src, "src"); !errors.Is(err, ErrRefused) {
		t.Errorf("read a directory: %v", err)
	}
	if _, err := ListFiles(ctx, src, "README.md"); !errors.Is(err, ErrRefused) {
		t.Errorf("list a file: %v", err)
	}
	if _, err := ReadFile(ctx, src, "nope.txt"); !errors.Is(err, ErrNoFile) {
		t.Errorf("a missing file: %v", err)
	}
	for _, ref := range []string{"--output=/tmp/x", "main..dev", "main@{1}", "HEAD~1", "HEAD^", "a b", "main:README.md", "x.lock", "a//b"} {
		if _, err := FilesAt(ctx, f.repo, nil, ref, "main"); !errors.Is(err, ErrRefused) {
			t.Errorf("ref %q: %v", ref, err)
		}
	}
	if _, err := FilesAt(ctx, f.repo, nil, "no-such-branch", "main"); !errors.Is(err, ErrNoFile) {
		t.Errorf("an unknown ref: %v", err)
	}
	if _, err := FilesAt(ctx, f.repo, nil, "", "trunk"); !errors.Is(err, ErrRefused) {
		t.Errorf("a base branch that is not there: %v", err)
	}
}

func TestFilesOfALaneAreItsHead(t *testing.T) {
	f := filesFixture(t)
	ctx := context.Background()
	l := f.open("feat")
	f.commit(l.Worktree, "src/new.go")
	// Uncommitted work is not read: the lane's HEAD is.
	os.WriteFile(filepath.Join(l.Worktree, "src", "dirty.go"), []byte("x"), 0o644)
	src, err := FilesAt(ctx, f.repo, &l, "", "main")
	if err != nil || src.Lane != "feat" || src.Ref != "HEAD" {
		t.Fatalf("lane source: %+v %v", src, err)
	}
	if r, err := ReadFile(ctx, src, "src/new.go"); err != nil || r.Text != "src/new.go\n" {
		t.Fatalf("lane file: %+v %v", r, err)
	}
	if _, err := ReadFile(ctx, src, "src/dirty.go"); !errors.Is(err, ErrNoFile) {
		t.Fatalf("an uncommitted file: %v", err)
	}
	other := l
	other.RepoID = f.repo.ID + 1
	if _, err := FilesAt(ctx, f.repo, &other, "", "main"); !errors.Is(err, ErrNoFile) {
		t.Fatalf("another repo's lane: %v", err)
	}
	closed := l
	closed.State = store.LaneClosed
	if _, err := FilesAt(ctx, f.repo, &closed, "", "main"); !errors.Is(err, ErrRefused) {
		t.Fatalf("a closed lane: %v", err)
	}
}
