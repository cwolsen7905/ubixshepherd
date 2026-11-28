package daemon

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
)

// deploymentWritesNotTheOwners are the deployment routes that are not GETs and still take
// less than an owner of the default tenant, each with why.
var deploymentWritesNotTheOwners = map[string]string{
	"POST " + api.PathConfigPreview:   "a preview shows the diff a save would make and writes nothing",
	"POST " + api.PathDeskTurn:        "the front desk is the default tenant's, and its members talk to it",
	"POST " + api.PathDeskInterrupt:   "stops the default tenant's own desk turn",
	"POST " + api.PathDeskNew:         "starts a new desk conversation in the default tenant",
	"POST " + api.PathDeskAttachments: "a file for a desk turn",
	"POST " + api.PathKeepGoing:       "keep-going mode carries on approved work in the default tenant, within its limits",
}

// deploymentWrites are the deployment routes that change the deployment, from the role
// table, so a new one is covered without editing a test.
func deploymentWrites() []string {
	var out []string
	for p, rule := range routeRules {
		if rule.deployment && !strings.HasPrefix(p, "GET ") && deploymentWritesNotTheOwners[p] == "" {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// Every deployment route that changes the deployment (its config, binary, cluster,
// sign-in, users and tenants) needs an owner of the default tenant: an admin of default
// changes their tenant, not what every tenant shares.
func TestDeploymentWritesAreTheOwners(t *testing.T) {
	writes := deploymentWrites()
	if len(writes) < 20 {
		t.Fatalf("only %d deployment writes in the role table", len(writes))
	}
	for _, p := range writes {
		if routeRules[p].min != auth.RoleOwner {
			t.Errorf("%s takes %s, want owner", p, routeRules[p].min)
		}
	}
	for p := range deploymentWritesNotTheOwners {
		if _, ok := routeRules[p]; !ok {
			t.Errorf("deploymentWritesNotTheOwners names %s, which has no rule", p)
		}
	}

	rig := tenantRig(t) // ada is an admin of default, dora its owner, both with sessions that may save settings
	for _, p := range writes {
		method, path, body := target(p, tenantWorld{})
		if code, out := rig.send(t, "ada", p, method, path, body); code != http.StatusForbidden {
			t.Errorf("%s as an admin of default: %d %.200s, want 403", p, code, out)
		}
	}
	// The owner is not held back by the role rule (other refusals, such as a route that
	// is the operator token's only, still apply). The upgrade is left out: it is real.
	for _, p := range writes {
		if p == "POST "+api.PathUpdateUpgrade {
			continue
		}
		method, path, body := target(p, tenantWorld{})
		if _, out := rig.send(t, "dora", p, method, path, body); strings.Contains(out, "your role in tenant") {
			t.Errorf("%s as the owner of default: %.200s", p, out)
		}
	}
}

// A public login's browser session may save the daemon's config only for an owner of the
// default tenant; an admin of default may read it, and is refused the save.
func TestPublicLoginSettingsAreTheOwners(t *testing.T) {
	r := newHRig(t)
	r.setAccount()
	alice := r.addAlice()
	if code := call(t, r.loop, r.s.Token, "POST", api.PathUsers+"/alice/role", api.UserRole{Tenant: "default", Role: "admin"}, nil); code != 200 {
		t.Fatalf("alice admin: %d", code)
	}
	code, err := auth.TOTPCodeAt(alice.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	allow := func(s session) bool {
		t.Helper()
		resp, b := r.req("GET", api.PathWebSession, s.h(), nil)
		var ws api.WebSession
		if resp.StatusCode != 200 || json.Unmarshal(b, &ws) != nil {
			t.Fatalf("session: %d %s", resp.StatusCode, b)
		}
		return ws.AllowSettings
	}
	owner, _ := r.loginAs("owner", ownPW, r.totp(), false)
	admin, _ := r.loginAs("alice", alicePW, code, false)
	if !allow(owner) {
		t.Error("the owner of default's login may not save settings")
	}
	if allow(admin) {
		t.Error("an admin of default's login may save settings")
	}
	h := admin.h()
	h[api.CSRFHeader] = admin.csrf
	if resp, b := r.req("PUT", api.PathConfig, h, api.ConfigChange{}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("an admin of default saves the config: %d %s", resp.StatusCode, b)
	}
}

// Saving the config: the operator token, a browser session that may save and is no
// tenant's user (the loopback owner before accounts) or an owner, and nobody else.
func TestCanWriteConfig(t *testing.T) {
	allowed := &webSession{allowSettings: true}
	for _, c := range []struct {
		p    principal
		want bool
	}{
		{principal{Role: RoleOperator}, true},
		{principal{Role: RoleWeb, web: allowed}, true},
		{principal{Role: RoleWeb, web: &webSession{}}, false},
		{principal{Role: RoleWeb, web: allowed, role: auth.RoleOwner}, true},
		{principal{Role: RoleWeb, web: allowed, role: auth.RoleAdmin}, false},
		{principal{Role: RoleWeb, web: allowed, role: auth.RoleMember}, false},
		{principal{Role: RoleDesk}, false},
	} {
		if got, why := canWriteConfig(c.p); got != c.want {
			t.Errorf("%s/%s allow=%v: %v (%s), want %v", c.p.Role, c.p.role, c.p.web != nil && c.p.web.allowSettings, got, why, c.want)
		}
	}
}
