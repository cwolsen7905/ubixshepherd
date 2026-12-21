package cli

import (
	"context"
	"fmt"
	"strings"
)

// runGroup is `shepherd group list | brief <group>`: the groups with what is going on in
// each, and a group's approved brief, read-only. They are where the state of a body of
// work is said in a few lines, before any repo's files are read.
func runGroup(ctx context.Context, env Env, args []string) error {
	sub := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	fs := flags("group "+sub, env)
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	switch sub {
	case "list":
		if len(pos) > 0 {
			return errUsage
		}
		l, err := c.Groups(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(env, l)
		}
		if len(l.Groups) == 0 {
			fmt.Fprintln(env.Stdout, "no groups")
			return nil
		}
		for _, g := range l.Groups {
			name := g.Name
			if g.Unassigned {
				name = "(in no group)"
			}
			fmt.Fprintf(env.Stdout, "%s: %s, %s open (%d running), %d waiting on the person\n", name,
				plural(len(g.Repos)+len(g.WorkerRepos), "repo", "repos"), plural(g.Lanes+len(g.WorkerLanes), "lane", "lanes"), g.Running, g.Waiting)
			if len(g.Repos) > 0 {
				fmt.Fprintf(env.Stdout, "  repos   %s\n", strings.Join(g.Repos, ", "))
			}
			for _, r := range g.WorkerRepos {
				fmt.Fprintf(env.Stdout, "  repo    %s on %s, as %s\n", r.Origin, r.Worker, r.Name)
			}
			for _, ln := range g.WorkerLanes {
				fmt.Fprintf(env.Stdout, "  lane    %s on %s (%s)\n", ln.Name, ln.Worker, ln.Origin)
			}
		}
		return nil
	case "brief":
		if len(pos) != 1 {
			return errUsage
		}
		b, err := c.GroupBrief(ctx, pos[0])
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(env, b)
		}
		if b.Approved == nil {
			fmt.Fprintf(env.Stdout, "group %s has no approved brief", b.Group)
		} else {
			fmt.Fprintf(env.Stdout, "group %s's brief, %s", b.Group, b.AgeText)
			if b.Stale {
				fmt.Fprint(env.Stdout, " (stale)")
			}
			fmt.Fprintf(env.Stdout, ":\n\n%s\n", strings.TrimSpace(b.Approved.Text))
		}
		if b.Pending != nil {
			fmt.Fprintf(env.Stdout, "\n\na draft waits for the person's approval (drafted by %s)\n", b.Pending.DraftedBy)
		} else if b.Approved == nil {
			fmt.Fprintln(env.Stdout)
		}
		if b.Warning != "" {
			fmt.Fprintf(env.Stdout, "note: %s\n", b.Warning)
		}
		return nil
	}
	return errUsage
}
