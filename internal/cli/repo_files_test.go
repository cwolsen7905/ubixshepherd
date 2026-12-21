package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/fold"
)

// shepherd repo files and repo cat, and their MCP tools, read a repo through the daemon:
// the base branch by default, a lane's HEAD with --lane.
func TestRepoFilesCLIAndMCP(t *testing.T) {
	h := newHarness(t, "", false)
	root, _ := laneWorkspace(t)
	if code := h.run("init", root, "--yes"); code != 0 {
		t.Fatalf("init: %s", h.err)
	}
	h.env.Cwd = root
	if code := h.run("repo", "files", "app"); code != 0 {
		t.Fatalf("repo files: %d %s", code, h.err)
	}
	if out := h.out.String(); !strings.Contains(out, "app/ at origin/main (") || !strings.Contains(out, "f  1 B") {
		t.Fatalf("repo files:\n%s", out)
	}
	h.out.Reset()
	if code := h.run("repo", "cat", "app", "f"); code != 0 || h.out.String() != "x" {
		t.Fatalf("repo cat: %d %q %s", code, h.out.String(), h.err)
	}

	if code := h.run("lane", "open", "feat/r", "--repo", "app", "--scope", "src/**"); code != 0 {
		t.Fatalf("open: %s", h.err)
	}
	wt := filepath.Join(root, "app-worktrees", "feat-r")
	os.MkdirAll(filepath.Join(wt, "src"), 0o755)
	os.WriteFile(filepath.Join(wt, "src", "a.go"), []byte("package a\n"), 0o644)
	os.WriteFile(filepath.Join(wt, "src", "b.bin"), []byte{0, 1, 2}, 0o644)
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "a"}} {
		cmd := exec.Command("git", append([]string{"-C", wt}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	h.out.Reset()
	if code := h.run("repo", "files", "app", "src", "--lane", "feat/r", "--json"); code != 0 {
		t.Fatalf("repo files --lane: %s", h.err)
	}
	var list fold.FileList
	if err := json.Unmarshal(h.out.Bytes(), &list); err != nil || list.Lane != "feat/r" || len(list.Entries) != 2 {
		t.Fatalf("--lane --json: %v %s", err, h.out.String())
	}
	h.out.Reset()
	if code := h.run("repo", "cat", "app", "src/a.go", "--lane", "feat/r"); code != 0 || h.out.String() != "package a\n" {
		t.Fatalf("repo cat --lane: %d %q %s", code, h.out.String(), h.err)
	}
	h.err.Reset()
	if code := h.run("repo", "cat", "app", "src/b.bin", "--lane", "feat/r"); code != 1 || !strings.Contains(h.err.String(), "binary (3 B)") {
		t.Fatalf("a binary file: %d %s", code, h.err)
	}
	h.err.Reset()
	if code := h.run("repo", "cat", "app", "../f"); code != 1 || !strings.Contains(h.err.String(), "leaves the repo") {
		t.Fatalf("a path out of the repo: %d %s", code, h.err)
	}
	if code := h.run("repo", "cat", "nope", "f"); code != 1 {
		t.Fatalf("an unknown repo: %d", code)
	}
	if code := h.run("repo", "cat", "app"); code != 2 {
		t.Fatalf("cat with no path: %d", code)
	}

	// A part of a file, and a search, through the CLI.
	h.out.Reset()
	h.err.Reset()
	if code := h.run("repo", "cat", "app", "src/a.go", "--lane", "feat/r", "--offset", "1", "--limit", "1"); code != 0 || h.out.String() != "package a\n" || !strings.Contains(h.err.String(), "[lines 1-1 of 1 of src/a.go") {
		t.Fatalf("repo cat --offset: %d %q %s", code, h.out.String(), h.err)
	}
	h.out.Reset()
	if code := h.run("repo", "search", "app", "PACKAGE", "src", "--lane", "feat/r", "--ignore-case"); code != 0 || !strings.Contains(h.out.String(), "src/a.go:1: package a") {
		t.Fatalf("repo search: %d %q %s", code, h.out.String(), h.err)
	}
	h.out.Reset()
	if code := h.run("repo", "search", "app", "nothing-like-this"); code != 0 || !strings.Contains(h.out.String(), "no line of app") {
		t.Fatalf("repo search, no match: %d %q %s", code, h.out.String(), h.err)
	}

	resps := mcpExchange(t, h.env,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"repo_files","arguments":{"repo":"app"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"repo_cat","arguments":{"repo":"app","path":"src/a.go","lane":"feat/r"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"repo_cat","arguments":{"repo":"app","path":"src/a.go","ref":"main@{1}"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"repo_search","arguments":{"repo":"app","pattern":"package","lane":"feat/r"}}}`,
	)
	if text, isErr := toolText(t, resps[3]); isErr || !strings.Contains(text, "src/a.go:1: package a") {
		t.Errorf("repo_search: %v %q", isErr, text)
	}
	if text, isErr := toolText(t, resps[0]); isErr || !strings.Contains(text, "origin/main") {
		t.Errorf("repo_files: %v %s", isErr, text)
	}
	if text, isErr := toolText(t, resps[1]); isErr || !strings.HasPrefix(text, "package a\n") || !strings.Contains(text, "[lines 1-1 of 1 of src/a.go at lane feat/r") {
		t.Errorf("repo_cat: %v %q", isErr, text)
	}
	if _, isErr := toolText(t, resps[2]); !isErr {
		t.Error("a ref with @{ accepted")
	}
}

func TestRepoReadsWorkRemotely(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{{[]string{"files", "app"}, true}, {[]string{"cat", "app", "f"}, true}, {[]string{"add", "x"}, false}, {nil, false}} {
		if got := remoteRead("repo", c.args); got != c.want {
			t.Errorf("repo %v: %v", c.args, got)
		}
	}
	if remoteRead("lane", []string{"files"}) {
		t.Error("lane files")
	}
}
