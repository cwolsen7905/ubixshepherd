package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/dispatch"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// clearRunEnv blanks the variables a run Shepherd started carries, so a test that
// relies on the runtime file behaves the same inside and outside an agent run.
func clearRunEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{dispatch.EnvURL, dispatch.EnvToken, dispatch.EnvRun, "SHEPHERD_LANE", dispatch.EnvClient} {
		t.Setenv(name, "")
	}
}

// The hook passes git's remote argument through to the daemon, which lets a running
// agent push its own lane to origin only when the repo says autonomy.push: agent.
func TestHookPrePushRemote(t *testing.T) {
	clearRunEnv(t)
	h := newHarness(t, "", false)
	root, app := laneWorkspace(t)
	if code := h.run("init", root, "--yes"); code != 0 {
		t.Fatalf("init: %s", h.err)
	}
	h.env.Cwd = app
	if code := h.run("lane", "open", "feat/x", "--scope", "src/**"); code != 0 {
		t.Fatalf("lane open: %s", h.err)
	}
	wt := filepath.Join(root, "app-worktrees", "feat-x")
	os.MkdirAll(filepath.Join(wt, "src"), 0o755)
	os.WriteFile(filepath.Join(wt, "src", "a.go"), []byte("package a\n"), 0o644)
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", wt}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("add", ".")
	git("commit", "-q", "-m", "feat: a")
	head := git("rev-parse", "HEAD")
	url := git("remote", "get-url", "origin")

	ctx := context.Background()
	lane, err := h.srv.Store.Lane(ctx, 1)
	if err != nil || lane.Name != "feat/x" {
		t.Fatalf("lane: %+v %v", lane, err)
	}
	if _, err := h.srv.Store.CreateRun(ctx, store.Run{LaneID: lane.ID, Agent: "claude", Prompt: "x", State: store.RunRunning, Log: "l"}); err != nil {
		t.Fatal(err)
	}
	profile := func(push string) {
		cfg := config.Default()
		p := config.Profile{}
		p.Autonomy.Push = push
		if push == config.Shepherd {
			p.Gate = "true"
		}
		cfg.Repos = map[string]config.Profile{"app": p}
		h.srv.Fold.SetConfig(cfg)
	}
	push := func(args ...string) int {
		t.Helper()
		h.env.Cwd = wt
		h.env.Stdin = strings.NewReader("refs/heads/feat/x " + head + " refs/heads/feat/x " + strings.Repeat("0", 40) + "\n")
		return h.run(append([]string{"hook", "pre-push"}, args...)...)
	}

	profile(config.Agent)
	if code := push("origin", url); code != 0 {
		t.Errorf("agent push to origin under push: agent refused: %d %s", code, h.err)
	}
	if code := push(url, url); code != 0 {
		t.Errorf("agent push to origin's URL refused: %d %s", code, h.err)
	}
	if code := push("elsewhere", "https://example.com/x.git"); code == 0 || !strings.Contains(h.err.String(), "only to the repo's origin") {
		t.Errorf("agent push to another remote allowed: %d %s", code, h.err)
	}
	if code := push(); code == 0 {
		t.Errorf("an old hook, with no remote, was let through: %s", h.err)
	}
	for _, p := range []string{"", config.Human, config.Shepherd} {
		profile(p)
		if code := push("origin", url); code == 0 || !strings.Contains(h.err.String(), "never push") {
			t.Errorf("push: %q let the agent push: %d %s", p, code, h.err)
		}
	}
}

// A push by an agent Shepherd started is checked with the run's SHEPHERD_URL and
// SHEPHERD_TOKEN, with no runtime file to read; only when both are unset does the hook
// fall back to the runtime file.
func TestHookPrePushPrefersTheRunsToken(t *testing.T) {
	clearRunEnv(t)
	h := newHarness(t, "", false)
	root, app := laneWorkspace(t)
	if code := h.run("init", root, "--yes"); code != 0 {
		t.Fatalf("init: %s", h.err)
	}
	h.env.Cwd = app
	if code := h.run("lane", "open", "feat/x", "--scope", "src/**"); code != 0 {
		t.Fatalf("lane open: %s", h.err)
	}
	wt := filepath.Join(root, "app-worktrees", "feat-x")
	out, err := exec.Command("git", "-C", wt, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(string(out))
	push := func() int {
		t.Helper()
		h.env.Cwd = wt
		h.env.Stdin = strings.NewReader("refs/heads/feat/x " + head + " refs/heads/feat/x " + strings.Repeat("0", 40) + "\n")
		return h.run("hook", "pre-push", "origin", "git@example.com:t/app.git")
	}
	rtPath := h.env.Layout.Runtime()
	b, err := os.ReadFile(rtPath)
	if err != nil {
		t.Fatal(err)
	}
	var rt api.Runtime
	if err := json.Unmarshal(b, &rt); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	lane, err := h.srv.Store.Lane(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	// A run that has ended: a running one's lane is refused the push.
	run, err := h.srv.Store.CreateRun(ctx, store.Run{LaneID: lane.ID, Agent: "claude", State: store.RunSucceeded})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := h.srv.MintWorker(run.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Without a runtime file only the environment can reach the daemon.
	if err := os.Remove(rtPath); err != nil {
		t.Fatal(err)
	}
	if code := push(); code == 0 || !strings.Contains(h.err.String(), "cannot check this push") {
		t.Fatalf("no env, no runtime file: %d %s", code, h.err)
	}
	t.Setenv(dispatch.EnvURL, "http://"+rt.Addr)
	t.Setenv(dispatch.EnvToken, tok)
	if code := push(); code != 0 {
		t.Errorf("the run's token was not used: %d %s", code, h.err)
	}

	// A wrong token in the environment is refused: it does not fall back to the
	// operator's token in the runtime file.
	os.WriteFile(rtPath, b, 0o600)
	t.Setenv(dispatch.EnvToken, "revoked")
	if code := push(); code == 0 || !strings.Contains(h.err.String(), "cannot check this push") {
		t.Errorf("a bad run token fell back to the runtime file: %d %s", code, h.err)
	}
	// One of the two set is a mistake, not a reason to fall back.
	t.Setenv(dispatch.EnvToken, "")
	if code := push(); code == 0 || !strings.Contains(h.err.String(), "must be set together") {
		t.Errorf("URL without a token: %d %s", code, h.err)
	}
	// Both unset: the runtime file, as for the person's own push.
	t.Setenv(dispatch.EnvURL, "")
	if code := push(); code != 0 {
		t.Errorf("runtime file fallback: %d %s", code, h.err)
	}
}

// The hook offers the --no-verify bypass to the person, never to an agent's run.
func TestCheckErrWithholdsTheBypassFromAgents(t *testing.T) {
	clearRunEnv(t)
	err := errors.New("daemon down")
	if got := checkErr(err).Error(); !strings.Contains(got, "git push --no-verify") {
		t.Errorf("the person is not told the bypass: %s", got)
	}
	t.Setenv(dispatch.EnvRun, "7")
	if got := checkErr(err).Error(); strings.Contains(got, "--no-verify") || !strings.Contains(got, "daemon down") {
		t.Errorf("an agent is offered the bypass: %s", got)
	}
}

// A commit in an agent's run gets the attribution trailers once; one made by hand gets none.
func TestHookPrepareCommitMsg(t *testing.T) {
	clearRunEnv(t)
	h := newHarness(t, "", false)
	msg := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
	read := func() string { b, _ := os.ReadFile(msg); return string(b) }
	os.WriteFile(msg, []byte("feat: a\n"), 0o644)
	if code := h.run("hook", "prepare-commit-msg", msg); code != 0 || read() != "feat: a\n" {
		t.Errorf("by hand: %d %q", code, read())
	}
	t.Setenv(dispatch.EnvRun, "42")
	for i := 0; i < 2; i++ {
		if code := h.run("hook", "prepare-commit-msg", msg); code != 0 {
			t.Fatalf("in a run: %d %s", code, h.err)
		}
	}
	if got := read(); strings.Count(got, "Shepherd-Run: 42") != 1 || strings.Contains(got, "Co-Authored-By:") {
		t.Errorf("message = %q", got)
	}
}

// With the run's daemon URL and token, the hook asks the daemon which agent and model the
// run is, and adds Co-Authored-By and Shepherd-Model once; a daemon that does not answer in
// time leaves only Shepherd-Run, and the commit goes ahead.
func TestHookPrepareCommitMsgAsksTheDaemon(t *testing.T) {
	clearRunEnv(t)
	h := newHarness(t, "", false)
	msg := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
	read := func() string { b, _ := os.ReadFile(msg); return string(b) }
	release := make(chan struct{})
	slow := false
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if slow {
			<-release
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": 42, "agent": "claude", "model": "opus"})
	}))
	defer daemon.Close()
	defer close(release)
	t.Setenv(dispatch.EnvRun, "42")
	t.Setenv(dispatch.EnvURL, daemon.URL)
	t.Setenv(dispatch.EnvToken, "tok")

	os.WriteFile(msg, []byte("feat: a\n"), 0o644)
	for i := 0; i < 2; i++ {
		if code := h.run("hook", "prepare-commit-msg", msg); code != 0 {
			t.Fatalf("with the daemon: %d %s", code, h.err)
		}
	}
	got := read()
	if strings.Count(got, "Shepherd-Run: 42") != 1 || strings.Count(got, "Shepherd-Model: opus") != 1 || strings.Count(got, "Co-Authored-By:") != 1 {
		t.Errorf("with the daemon: %q", got)
	}

	slow = true
	defer func(old time.Duration) { hookLookupTimeout = old }(hookLookupTimeout)
	hookLookupTimeout = 100 * time.Millisecond
	os.WriteFile(msg, []byte("feat: b\n"), 0o644)
	start := time.Now()
	if code := h.run("hook", "prepare-commit-msg", msg); code != 0 {
		t.Fatalf("slow daemon: %d %s", code, h.err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("a slow daemon held the commit for %s", took)
	}
	if got := read(); strings.Count(got, "Shepherd-Run: 42") != 1 || strings.Contains(got, "Co-Authored-By:") || strings.Contains(got, "Shepherd-Model:") {
		t.Errorf("slow daemon: %q", got)
	}
}
