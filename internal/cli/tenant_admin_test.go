package cli

import (
	"strings"
	"testing"
)

// shepherd tenant over the operator token: add, list, rename, and the refusals, worded
// for the person.
func TestTenantCommand(t *testing.T) {
	h := newHarness(t, "", false)
	if code := h.run("tenant", "add", "acme", "--name", "Acme Ltd"); code != 0 || !strings.Contains(h.out.String(), "Tenant acme (Acme Ltd) is added") || !strings.Contains(h.out.String(), "shepherd user role <user> acme owner") {
		t.Fatalf("add: %d %s %s", code, h.out, h.err)
	}
	if code := h.run("tenant", "add", "acme"); code != 1 || !strings.Contains(h.err.String(), "already a tenant acme") {
		t.Errorf("a slug clash: %d %s", code, h.err)
	}
	if code := h.run("tenant", "add", "Bad_Slug"); code != 1 || !strings.Contains(h.err.String(), "lowercase letters, digits and hyphens") {
		t.Errorf("a bad slug: %d %s", code, h.err)
	}
	if code := h.run("tenant", "rename", "acme", "--name", "Acme Group"); code != 0 || !strings.Contains(h.out.String(), "acme is now named Acme Group") {
		t.Errorf("rename: %d %s %s", code, h.out, h.err)
	}
	if code := h.run("tenant", "list"); code != 0 || !strings.Contains(h.out.String(), "default") || !strings.Contains(h.out.String(), "Acme Group") {
		t.Errorf("list: %d %s %s", code, h.out, h.err)
	}
	if code := h.run("tenant", "list", "--json"); code != 0 || !strings.Contains(h.out.String(), `"slug": "acme"`) {
		t.Errorf("list --json: %d %s %s", code, h.out, h.err)
	}
	if code := h.run("tenant", "remove", "default"); code != 1 || !strings.Contains(h.err.String(), "the default tenant is never removed") {
		t.Errorf("remove default: %d %s", code, h.err)
	}
	if code := h.run("tenant", "remove", "acme"); code != 0 || !strings.Contains(h.out.String(), "removed tenant acme, and 0 memberships") {
		t.Errorf("remove: %d %s %s", code, h.out, h.err)
	}
	for _, args := range [][]string{{"tenant"}, {"tenant", "rename", "acme"}, {"tenant", "add"}, {"tenant", "list", "--force"}, {"tenant", "remove", "x", "--owner", "y"}, {"tenant", "nope"}} {
		if code := h.run(args...); code == 0 {
			t.Errorf("%v: accepted", args)
		}
	}
}
