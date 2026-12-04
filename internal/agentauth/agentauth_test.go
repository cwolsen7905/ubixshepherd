package agentauth

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/redact"
)

const (
	apiKey = "sk-ant-api03-testtesttesttesttesttest-AAAA"
	oauth  = "sk-ant-oat01-testtesttesttesttesttest-BBBB"
)

// The kind is told from the value's prefix, and anything else is refused with a reason.
func TestValueKinds(t *testing.T) {
	a, _ := For("claude")
	for _, c := range []struct{ in, kind string }{
		{apiKey, KindAPIKey},
		{"  " + oauth + "\n", KindOAuthToken},
	} {
		v, kind, err := a.Value(c.in)
		if err != nil || kind != c.kind || v != strings.TrimSpace(c.in) {
			t.Errorf("Value(%q) = %q, %q, %v", c.in, v, kind, err)
		}
	}
	for _, bad := range []string{"", "   ", "sk-ant-api03 with spaces inside it", "short", "ghp_" + strings.Repeat("x", 36), "sk-ant-admin01-" + strings.Repeat("x", 30)} {
		if _, _, err := a.Value(bad); err == nil {
			t.Errorf("Value(%q) took it", bad)
		}
	}
}

// What Claude Code prints when it is not signed in is read as such, and its own work
// that merely mentions logging in is not.
func TestClaudeSignedOut(t *testing.T) {
	a, _ := For("claude")
	yes := []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Not logged in · Please run /login"}]},"error":"authentication_failed"}`,
		`{"type":"result","subtype":"success","is_error":true,"result":"Not logged in · Please run /login"}`,
		`{"type":"result","is_error":true,"result":"Invalid API key · Please run /login"}`,
		`Invalid API key · Please run /login`,
	}
	no := []string{
		`{"type":"result","is_error":false,"result":"Fixed the bug where the page said Not logged in"}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"Please run /login"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Not logged in is the error"}]}}`,
		`all good`, ``,
	}
	for _, l := range yes {
		if !a.SignedOut(l) {
			t.Errorf("not read as signed out: %s", l)
		}
	}
	for _, l := range no {
		if a.SignedOut(l) {
			t.Errorf("read as signed out: %s", l)
		}
	}
}

// A user's sign-in wins over the tenant's, the tenant's is used for work of nobody, and
// another tenant's work never gets either. Files are private, and Remove forgets one
// scope only.
func TestKeeperScopes(t *testing.T) {
	k := &Keeper{Dir: filepath.Join(t.TempDir(), "signins")}
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	if _, err := k.Put("claude", apiKey, 1, 0, now); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Put("claude", oauth, 1, 7, now); err != nil {
		t.Fatal(err)
	}
	env := func(tenant, user int64) []string {
		t.Helper()
		set, unset, err := k.Env("claude", tenant, user)
		if err != nil {
			t.Fatal(err)
		}
		if len(set) > 0 && !slices.Contains(unset, "ANTHROPIC_API_KEY") {
			t.Fatalf("unset = %v", unset)
		}
		return set
	}
	if got := env(1, 7); !slices.Equal(got, []string{"CLAUDE_CODE_OAUTH_TOKEN=" + oauth}) {
		t.Errorf("user 7: %v", got)
	}
	if got := env(1, 8); !slices.Equal(got, []string{"ANTHROPIC_API_KEY=" + apiKey}) {
		t.Errorf("user 8 falls back to the tenant's: %v", got)
	}
	if got := env(1, 0); !slices.Equal(got, []string{"ANTHROPIC_API_KEY=" + apiKey}) {
		t.Errorf("Shepherd's own work: %v", got)
	}
	if got := env(2, 7); got != nil {
		t.Errorf("another tenant got %v", got)
	}
	if got := env(2, 0); got != nil {
		t.Errorf("another tenant got %v", got)
	}
	info, err := k.Info("claude", 1, 7)
	if err != nil || info == nil || info.Kind != KindOAuthToken || !info.Set.Equal(now) {
		t.Fatalf("Info = %+v, %v", info, err)
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{filepath.Join(k.Dir, "t1", "claude.json"), filepath.Join(k.Dir, "t1", "u7", "claude.json")} {
			fi, err := os.Stat(p)
			if err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("%s: %v %v", p, fi.Mode(), err)
			}
		}
		if fi, _ := os.Stat(filepath.Join(k.Dir, "t1")); fi.Mode().Perm() != 0o700 {
			t.Errorf("dir mode %v", fi.Mode())
		}
	}
	if got := redact.String("x " + oauth); strings.Contains(got, oauth) {
		t.Errorf("the value is not redacted: %q", got)
	}
	if had, err := k.Remove("claude", 1, 7); !had || err != nil {
		t.Fatalf("Remove = %v, %v", had, err)
	}
	if got := env(1, 7); !slices.Equal(got, []string{"ANTHROPIC_API_KEY=" + apiKey}) {
		t.Errorf("after the user's removal: %v", got)
	}
	if had, _ := k.Remove("claude", 1, 7); had {
		t.Error("removed twice")
	}
	if _, err := k.Put("nope", apiKey, 1, 0, now); err == nil {
		t.Error("an unknown agent was taken")
	}
	if _, err := k.Put("claude", apiKey, 0, 0, now); err == nil {
		t.Error("no tenant was taken")
	}
}

func TestSignInText(t *testing.T) {
	if got := SignInText("claude", "pod-0"); !strings.HasPrefix(got, "Claude isn't signed in on pod-0.") {
		t.Errorf("SignInText = %q", got)
	}
}
