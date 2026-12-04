package dispatch

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/store"
)

// A run whose Claude is not signed in is diagnosed as such, in plain words, with signing
// in as the person's fix; the sign-in Shepherd keeps for the run's tenant and user
// reaches that process alone, and the daemon's own credential variables do not.
func TestSignedOutRun(t *testing.T) {
	f := newFixture(t, "quick")
	machine = func() string { return "pod-0" }
	t.Cleanup(func() { machine = defaultMachine })
	t.Setenv("ANTHROPIC_API_KEY", "daemon-own-key-0000000")
	dump := filepath.Join(t.TempDir(), "env.txt")
	t.Setenv("ENVDUMP", dump)
	agent := filepath.Join(t.TempDir(), "signed-out")
	os.WriteFile(agent, []byte(`#!/bin/sh
cat >/dev/null
env > "$ENVDUMP"
echo '{"type":"assistant","message":{"model":"<synthetic>","content":[{"type":"text","text":"Not logged in · Please run /login"}]},"error":"authentication_failed"}'
echo '{"type":"result","subtype":"success","is_error":true,"result":"Not logged in · Please run /login"}'
exit 1
`), 0o755)
	f.runner.lookPath = func(string) (string, error) { return agent, nil }
	var asked []int64
	f.runner.SignIn = func(_ context.Context, name string, tenant, user int64) ([]string, []string, error) {
		if name != "claude" {
			t.Errorf("asked for %s", name)
		}
		asked = append(asked, tenant, user)
		return []string{"CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-kept"}, []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"}, nil
	}
	run, err := f.runner.Start(context.Background(), StartRequest{LaneID: f.lane.ID, Agent: "claude", Prompt: "x", StartedBy: 7})
	if err != nil {
		t.Fatal(err)
	}
	run = f.wait(t, run.ID)
	if run.State != store.RunFailed {
		t.Fatalf("state = %s", run.State)
	}
	if len(asked) != 2 || asked[0] != store.DefaultTenantID || asked[1] != 7 {
		t.Errorf("SignIn asked for %v", asked)
	}
	b, _ := os.ReadFile(dump)
	if !strings.Contains(string(b), "CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-kept\n") || strings.Contains(string(b), "daemon-own-key") {
		t.Errorf("the agent's environment:\n%s", b)
	}
	ds, err := f.runner.Store.Diagnoses(context.Background(), run.ID)
	if err != nil || len(ds) == 0 {
		t.Fatalf("diagnoses = %v, %v", ds, err)
	}
	d := ds[0]
	if d.Kind != store.DiagNotSignedIn || !strings.HasPrefix(d.Summary, "Claude isn't signed in on pod-0.") {
		t.Errorf("diagnosis = %s %q", d.Kind, d.Summary)
	}
	var sign *store.Fix
	for i := range d.Fixes {
		if d.Fixes[i].Op == store.FixSignIn {
			sign = &d.Fixes[i]
		}
	}
	if sign == nil || !sign.NeedsPerson || sign.Args["agent"] != "claude" || sign.Label != "Sign Claude in" {
		t.Errorf("fixes = %+v", d.Fixes)
	}
}

// A run that fails for another reason while its output mentions logging in is not taken
// for a missing sign-in.
// The agent's own work (a tool's output, its reply) says "Not logged in" and
// "Please run /login" here, and the run fails for another reason.
func TestLoginWordsInWorkAreNotSignedOut(t *testing.T) {
	f := newFixture(t, "quick")
	agent := filepath.Join(t.TempDir(), "login-words")
	os.WriteFile(agent, []byte(`#!/bin/sh
cat >/dev/null
echo '{"type":"user","message":{"content":[{"type":"tool_result","content":"Error: Not logged in · Please run /login"}]}}'
echo '{"type":"assistant","message":{"content":[{"type":"text","text":"The page says Not logged in; please run /login is its hint."}]}}'
echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"the build failed"}'
exit 1
`), 0o755)
	f.runner.lookPath = func(string) (string, error) { return agent, nil }
	run, err := f.runner.Start(context.Background(), StartRequest{LaneID: f.lane.ID, Agent: "claude", Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	run = f.wait(t, run.ID)
	if run.State != store.RunFailed {
		t.Fatalf("state = %s", run.State)
	}
	ds, err := f.runner.Store.Diagnoses(context.Background(), run.ID)
	if err != nil || len(ds) == 0 {
		t.Fatalf("diagnoses = %v, %v", ds, err)
	}
	if ds[0].Kind == store.DiagNotSignedIn {
		t.Errorf("login words in the agent's work were taken for a missing sign-in: %q", ds[0].Summary)
	}
}
