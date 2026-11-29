package daemon

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/login"
)

// On the public listener the session answer names its user, for the page's "Signed in
// as" line, and a browser's own sign-out ends that session only: the user's other
// sessions and device tokens keep working, and another user can sign in after it.
func TestHostedSessionNamesItsUserAndSignsOutAlone(t *testing.T) {
	r := newHRig(t)
	r.setAccount()
	alice := r.addAlice()
	aliceCode := func() string {
		c, err := auth.TOTPCodeAt(alice.Secret, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	who := func(s session) (int, api.WebSession) {
		t.Helper()
		resp, b := r.req("GET", api.PathWebSession, s.h(), nil)
		var ws api.WebSession
		if resp.StatusCode == http.StatusOK {
			if err := json.Unmarshal(b, &ws); err != nil {
				t.Fatalf("session: %s", b)
			}
		}
		return resp.StatusCode, ws
	}

	owner, _ := r.loginAs("", ownPW, r.totp(), false)
	other, _ := r.loginAs("owner", ownPW, r.setup.RecoveryCodes[0], false)
	_, tok := r.loginAs("owner", ownPW, r.setup.RecoveryCodes[1], true)
	if code, ws := who(owner); code != 200 || ws.User != auth.AccountName || ws.CSRF == "" {
		t.Fatalf("owner's session: %d %+v", code, ws)
	}

	h := owner.h()
	h[api.CSRFHeader] = owner.csrf
	resp, b := r.req("POST", api.PathWebSignout, h, struct{}{})
	var out api.WebSignedOut
	if resp.StatusCode != 200 || json.Unmarshal(b, &out) != nil || out.Ended != 1 {
		t.Fatalf("sign out: %d %s", resp.StatusCode, b)
	}
	cleared := false
	for _, c := range resp.Cookies() {
		if c.Name == login.CookieName && c.Value == "" && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Errorf("sign out kept the cookie: %v", resp.Cookies())
	}
	if code, _ := who(owner); code != 401 {
		t.Errorf("the signed-out session: %d", code)
	}
	if code, ws := who(other); code != 200 || ws.User != auth.AccountName {
		t.Errorf("the owner's other session: %d %+v", code, ws)
	}
	if resp, _ := r.req("GET", api.PathStatus, map[string]string{"Authorization": "Bearer " + tok}, nil); resp.StatusCode != 200 {
		t.Errorf("the owner's device token after a sign-out: %d", resp.StatusCode)
	}

	// The same browser signs in as someone else.
	next, _ := r.loginAs("alice", alicePW, aliceCode(), false)
	if code, ws := who(next); code != 200 || ws.User != "alice" {
		t.Errorf("alice's session: %d %+v", code, ws)
	}
}

// A loopback session, which a sign-in link started, names no user.
func TestLoopbackSessionNamesNoUser(t *testing.T) {
	s, base, _ := webDaemon(t)
	b := newBrowser(t, base)
	signIn(t, s, b)
	b.origin = ""
	resp, body := b.do("GET", api.PathWebSession, nil)
	var ws api.WebSession
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &ws) != nil || ws.User != "" {
		t.Errorf("loopback session: %d %s", resp.StatusCode, body)
	}
}
