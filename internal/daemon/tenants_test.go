package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// tenantRig is the leak suite's daemon (tenants default, other and spare; alice a member
// of default, bob of other, victor a viewer in default) with an owner and an admin of
// default, and an owner of other.
func tenantRig(t *testing.T) *leakRig {
	t.Helper()
	rig := leakDaemon(t, func(store.Store) {})
	for _, u := range []struct {
		name, tenant string
		role         auth.Role
	}{{"dora", "default", auth.RoleOwner}, {"ada", "default", auth.RoleAdmin}, {"olga", "other", auth.RoleOwner}} {
		rig.addUser(t, u.name, u.tenant, u.role)
	}
	return rig
}

// addUser adds a user with a role in a tenant, and a browser session for them.
func (rig *leakRig) addUser(t *testing.T, name, tenant string, role auth.Role) {
	t.Helper()
	u, err := rig.s.users().AddUser(context.Background(), name, tenant, role, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	val, ws, err := rig.s.web.startFor(rig.s.listenPort(), true, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	rig.cookies[name] = &http.Cookie{Name: "shepherd_" + rig.s.listenPort(), Value: val}
	rig.csrf[name] = ws.csrf
}

// as calls a route as a user, naming a tenant when one is given; "operator" is the
// operator token, in the tenant named or in default.
func (rig *leakRig) as(t *testing.T, user, tenant, method, path string, body any) (int, string) {
	t.Helper()
	hdr := map[string]string{}
	if tenant != "" {
		hdr[api.TenantHeader] = tenant
	}
	if user != "operator" {
		return rig.call(t, user, method, path, body, hdr)
	}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	}
	req, _ := http.NewRequest(method, rig.base+path, rd)
	req.Header.Set("Authorization", "Bearer "+rig.s.Token)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := rig.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

// slugs lists the tenants a caller sees.
func (rig *leakRig) slugs(t *testing.T, user, tenant string) string {
	t.Helper()
	code, out := rig.as(t, user, tenant, http.MethodGet, api.PathTenants, nil)
	if code != http.StatusOK {
		t.Fatalf("list as %s: %d %s", user, code, out)
	}
	var l api.TenantList
	if err := json.Unmarshal([]byte(out), &l); err != nil {
		t.Fatal(err)
	}
	var s []string
	for _, x := range l.Tenants {
		s = append(s, x.Slug+":"+x.Role)
	}
	return strings.Join(s, " ")
}

// Only an owner of the default tenant, acting in it, or the operator token in it, makes,
// renames or removes a tenant: a member, an admin, a viewer and another tenant's owner are
// refused, and so is the operator naming another tenant.
func TestTenantAdminIsTheDefaultOwners(t *testing.T) {
	rig := tenantRig(t)
	for _, c := range []struct{ user, tenant, why string }{
		{"alice", "", "a member of default"},
		{"ada", "", "an admin of default"},
		{"victor", "", "a viewer in default"},
		{"olga", "", "the owner of another tenant"},
		{"bob", "", "a member of another tenant"},
		{"operator", "other", "the operator acting in another tenant"},
	} {
		for _, r := range []struct {
			path string
			body any
		}{
			{api.PathTenants, api.TenantAdd{Slug: "nope"}},
			{api.PathTenants + "/other/rename", api.TenantRename{Name: "Taken"}},
			{api.PathTenants + "/spare/remove", api.TenantRemove{Force: true}},
		} {
			if code, out := rig.as(t, c.user, c.tenant, http.MethodPost, r.path, r.body); code != http.StatusForbidden {
				t.Errorf("%s (%s) POST %s: %d %s, want 403", c.user, c.why, r.path, code, out)
			}
		}
	}
	if got := rig.slugs(t, "operator", ""); got != "default: other: spare:" {
		t.Fatalf("a refused call changed the tenants: %s", got)
	}
	if code, out := rig.as(t, "dora", "", http.MethodPost, api.PathTenants, api.TenantAdd{Slug: "acme", Name: "Acme Ltd"}); code != http.StatusOK {
		t.Fatalf("the owner of default adds a tenant: %d %s", code, out)
	}
	if code, out := rig.as(t, "operator", "", http.MethodPost, api.PathTenants, api.TenantAdd{Slug: "beta"}); code != http.StatusOK || !strings.Contains(out, `"name":"beta"`) {
		t.Fatalf("the operator adds a tenant named for its slug: %d %s", code, out)
	}
	if code, out := rig.as(t, "dora", "", http.MethodPost, api.PathTenants+"/acme/rename", api.TenantRename{Name: "Acme Group"}); code != http.StatusOK || !strings.Contains(out, "Acme Group") {
		t.Fatalf("rename: %d %s", code, out)
	}
	if code, out := rig.as(t, "dora", "", http.MethodPost, api.PathTenants+"/beta/remove", nil); code != http.StatusOK {
		t.Fatalf("remove an empty tenant: %d %s", code, out)
	}
	if got := rig.slugs(t, "operator", ""); got != "default: other: spare: acme:" {
		t.Fatalf("tenants after add, rename and remove: %s", got)
	}
}

// Each caller lists only the tenants they are a member of, with their role there; a
// member of one tenant, even its owner, can neither see nor change another.
func TestTenantListIsTheCallersOwn(t *testing.T) {
	rig := tenantRig(t)
	for user, want := range map[string]string{"alice": "default:member", "bob": "other:member", "olga": "other:owner", "dora": "default:owner"} {
		if got := rig.slugs(t, user, ""); got != want {
			t.Errorf("%s lists %q, want %q", user, got, want)
		}
	}
	// --owner makes the user the new tenant's owner, and they act in it.
	if code, out := rig.as(t, "dora", "", http.MethodPost, api.PathTenants, api.TenantAdd{Slug: "acme", Owner: "olga"}); code != http.StatusOK {
		t.Fatalf("add with an owner: %d %s", code, out)
	}
	if got := rig.slugs(t, "olga", "acme"); got != "other:owner acme:owner" {
		t.Errorf("olga lists %q after she is made acme's owner", got)
	}
	// In two tenants and not in default, she still lists them without naming one: the
	// list is how she finds out which to name.
	if got := rig.slugs(t, "olga", ""); got != "other:owner acme:owner" {
		t.Errorf("olga, naming no tenant, lists %q", got)
	}
	if code, out := rig.as(t, "olga", "acme", http.MethodGet, api.PathWorkspaces, nil); code != http.StatusOK {
		t.Errorf("acme's owner reads its workspaces: %d %s", code, out)
	}
	if code, _ := rig.as(t, "bob", "acme", http.MethodGet, api.PathWorkspaces, nil); code != http.StatusForbidden {
		t.Errorf("bob, not in acme, reads its workspaces: %d, want 403", code)
	}
	// acme's owner cannot rename, remove or add beside it.
	for _, r := range []struct{ path, body string }{
		{api.PathTenants + "/acme/rename", `{"name":"Mine"}`},
		{api.PathTenants + "/other/rename", `{"name":"Mine"}`},
		{api.PathTenants + "/default/remove", `{}`},
		{api.PathTenants + "/acme/remove", `{"force":true}`},
		{api.PathTenants, `{"slug":"more"}`},
	} {
		if code, out := rig.as(t, "olga", "acme", http.MethodPost, r.path, json.RawMessage(r.body)); code != http.StatusForbidden {
			t.Errorf("acme's owner POST %s: %d %s, want 403", r.path, code, out)
		}
	}
	// A membership in the new tenant is `shepherd user role` (a hosted daemon's route,
	// over the directory's SetRole), which takes its slug.
	alice, err := rig.s.users().UserByAlias(context.Background(), auth.AliasLocal, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.s.users().SetRole(context.Background(), alice.ID, "acme", auth.RoleViewer); err != nil {
		t.Fatalf("give alice a role in acme: %v", err)
	}
	if got := rig.slugs(t, "alice", ""); got != "default:member acme:viewer" {
		t.Errorf("alice lists %q after she is given a role in acme", got)
	}
	if code, _ := rig.as(t, "alice", "acme", http.MethodPost, api.PathLanes, map[string]any{}); code != http.StatusForbidden {
		t.Errorf("a viewer in acme opens a lane there: %d, want 403", code)
	}
}

// A slug is checked and unique; the default tenant is never removed; a tenant with
// members needs force; one with work in it is refused whatever force says.
func TestTenantAddAndRemoveRefusals(t *testing.T) {
	rig := tenantRig(t)
	post := func(path string, body any) (int, string) {
		return rig.as(t, "dora", "", http.MethodPost, path, body)
	}
	for _, slug := range []string{"", "Acme", "acme!", "-acme", "acme-", "ac me", strings.Repeat("a", 33)} {
		if code, out := post(api.PathTenants, api.TenantAdd{Slug: slug}); code != http.StatusBadRequest {
			t.Errorf("slug %q: %d %s, want 400", slug, code, out)
		}
	}
	if code, out := post(api.PathTenants, api.TenantAdd{Slug: "a-1", Name: strings.Repeat("n", 101)}); code != http.StatusBadRequest {
		t.Errorf("a long name: %d %s, want 400", code, out)
	}
	for _, slug := range []string{"default", "other"} {
		if code, out := post(api.PathTenants, api.TenantAdd{Slug: slug}); code != http.StatusConflict || !strings.Contains(out, "already a tenant") {
			t.Errorf("slug clash %s: %d %s, want 409", slug, code, out)
		}
	}
	if code, out := post(api.PathTenants, api.TenantAdd{Slug: "acme", Owner: "nobody"}); code != http.StatusNotFound {
		t.Errorf("an owner who does not exist: %d %s, want 404", code, out)
	}
	if got := rig.slugs(t, "operator", ""); got != "default: other: spare:" {
		t.Fatalf("a refused add made a tenant: %s", got)
	}
	for _, user := range []string{"dora", "operator"} {
		if code, out := rig.as(t, user, "", http.MethodPost, api.PathTenants+"/default/remove", api.TenantRemove{Force: true}); code != http.StatusConflict || !strings.Contains(out, "the default tenant is never removed") {
			t.Errorf("%s removes default: %d %s, want 409", user, code, out)
		}
	}
	if code, out := post(api.PathTenants+"/default/rename", api.TenantRename{Name: "Home"}); code != http.StatusOK {
		t.Errorf("rename default: %d %s", code, out)
	}
	if code, out := post(api.PathTenants+"/nope/remove", nil); code != http.StatusNotFound {
		t.Errorf("remove a tenant that does not exist: %d %s, want 404", code, out)
	}

	// other has members (bob, olga): refused without force.
	code, out := post(api.PathTenants+"/other/remove", nil)
	if code != http.StatusConflict || !strings.Contains(out, "memberships (2)") || !strings.Contains(out, "--force") {
		t.Errorf("remove a tenant with members: %d %s, want 409 naming them", code, out)
	}
	// spare gets a workspace: refused even with force, and nothing goes.
	if _, err := rig.s.Store.ForTenant(spareTenant).SaveWorkspace(context.Background(), store.Workspace{Name: "spare-ws", Path: "/spare-ws"}, nil); err != nil {
		t.Fatal(err)
	}
	code, out = post(api.PathTenants+"/spare/remove", api.TenantRemove{Force: true})
	if code != http.StatusConflict || !strings.Contains(out, "workspaces (1)") || !strings.Contains(out, "with work in it is never removed") {
		t.Errorf("remove a tenant with work: %d %s, want 409 naming it", code, out)
	}
	if got := rig.slugs(t, "operator", ""); got != "default: other: spare:" {
		t.Fatalf("a refused remove took a tenant away: %s", got)
	}
	// With force, other goes with its memberships, and its users are in no tenant.
	code, out = post(api.PathTenants+"/other/remove", api.TenantRemove{Force: true})
	if code != http.StatusOK || !strings.Contains(out, `"memberships":2`) {
		t.Fatalf("force remove: %d %s", code, out)
	}
	if code, out := rig.as(t, "bob", "", http.MethodGet, api.PathWorkspaces, nil); code == http.StatusOK {
		t.Errorf("bob still acts after his only tenant went: %d %s", code, out)
	}
	if got := rig.slugs(t, "operator", ""); got != "default: spare:" {
		t.Fatalf("tenants after the removal: %s", got)
	}
}

// On a hosted daemon the owner of default makes a tenant with a device token over the
// public listener, the user role route gives a membership in it, and the new tenant's
// members act in it with the tenant header; a member of default is refused the same add.
func TestHostedTenantAdd(t *testing.T) {
	r := newHRig(t)
	r.setAccount()
	alice := r.addAlice()
	code, err := auth.TOTPCodeAt(alice.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, ownerTok := r.loginAs("owner", ownPW, r.setup.RecoveryCodes[0], true)
	_, aliceTok := r.loginAs("alice", alicePW, code, true)
	bearer := func(tok, tenant string) map[string]string {
		h := map[string]string{"Authorization": "Bearer " + tok}
		if tenant != "" {
			h[api.TenantHeader] = tenant
		}
		return h
	}
	if resp, b := r.req("POST", api.PathTenants, bearer(aliceTok, ""), api.TenantAdd{Slug: "acme"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a member of default adds a tenant: %d %s", resp.StatusCode, b)
	}
	if resp, b := r.req("POST", api.PathTenants, bearer(ownerTok, ""), api.TenantAdd{Slug: "acme", Name: "Acme", Owner: "owner"}); resp.StatusCode != 200 {
		t.Fatalf("the owner adds a tenant: %d %s", resp.StatusCode, b)
	}
	var u api.User
	if code := call(t, r.loop, r.s.Token, "POST", api.PathUsers+"/alice/role", api.UserRole{Tenant: "acme", Role: "member"}, &u); code != 200 || len(u.Memberships) != 2 {
		t.Fatalf("alice a member of acme: %d %+v", code, u)
	}
	resp, b := r.req("GET", api.PathTenants, bearer(aliceTok, "acme"), nil)
	var l api.TenantList
	json.Unmarshal(b, &l)
	if resp.StatusCode != 200 || len(l.Tenants) != 2 || l.Tenants[1].Slug != "acme" || l.Tenants[1].Role != "member" {
		t.Fatalf("alice's tenants: %d %s", resp.StatusCode, b)
	}
	if resp, b := r.req("GET", api.PathWorkspaces, bearer(aliceTok, "acme"), nil); resp.StatusCode != 200 {
		t.Fatalf("alice reads acme: %d %s", resp.StatusCode, b)
	}
	// The owner acting in acme, not default, is refused: the route is the deployment's.
	if resp, b := r.req("POST", api.PathTenants+"/acme/rename", bearer(ownerTok, "acme"), api.TenantRename{Name: "Mine"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("the owner acting in acme renames it: %d %s", resp.StatusCode, b)
	}
}
