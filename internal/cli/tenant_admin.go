package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/ubixsys/ubixshepherd/internal/api"
)

// runTenant lists, makes, renames and removes the deployment's tenants (docs/hosted.md,
// "Tenants and roles"). Listing shows the caller's own tenants; the rest is for the
// operator token or an owner of the default tenant, so it works over --host for them too.
// Who is in a tenant is `shepherd user role`.
func runTenant(ctx context.Context, env Env, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	sub, rest := args[0], args[1:]
	fs := flags("tenant "+sub, env)
	name := fs.String("name", "", "the tenant's name, for people (default: the slug)")
	owner := fs.String("owner", "", "add only: a user made the new tenant's owner")
	force := fs.Bool("force", false, "remove only: take the tenant's memberships away with it")
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parse(fs, rest)
	if err != nil {
		return err
	}
	want := map[string]int{"add": 1, "list": 0, "rename": 1, "remove": 1}
	n, ok := want[sub]
	if !ok || len(pos) != n {
		return errUsage
	}
	if (*owner != "" && sub != "add") || (*force && sub != "remove") || (*name != "" && sub != "add" && sub != "rename") {
		return errUsage
	}
	if sub == "rename" && *name == "" {
		return errors.New("tenant rename needs --name")
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	w := env.Stdout
	switch sub {
	case "list":
		out, err := c.Tenants(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(env, out)
		}
		for _, t := range out.Tenants {
			line := fmt.Sprintf("%-20s %s", t.Slug, t.Name)
			if t.Role != "" {
				line += "  (" + t.Role + ")"
			}
			fmt.Fprintln(w, line)
		}
		return nil
	case "add":
		t, err := c.AddTenant(ctx, api.TenantAdd{Slug: pos[0], Name: *name, Owner: *owner})
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(env, t)
		}
		fmt.Fprintf(w, "Tenant %s (%s) is added.\n", t.Slug, t.Name)
		if *owner != "" {
			fmt.Fprintf(w, "%s is its owner.\n", *owner)
		} else {
			fmt.Fprintf(w, "It has no members yet: shepherd user role <user> %s owner\n", t.Slug)
		}
		return nil
	case "rename":
		t, err := c.RenameTenant(ctx, pos[0], *name)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(env, t)
		}
		fmt.Fprintf(w, "Tenant %s is now named %s.\n", t.Slug, t.Name)
		return nil
	default: // remove
		out, err := c.RemoveTenant(ctx, pos[0], *force)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(env, out)
		}
		fmt.Fprintf(w, "removed tenant %s, and %s\n", pos[0], plural(out.Memberships, "membership", "memberships"))
		return nil
	}
}
