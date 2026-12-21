package cli

import (
	"context"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/client"
	"github.com/ubixsys/ubixshepherd/internal/fold"
)

// repoFiles is `shepherd repo files <repo> [path]`: a directory of a managed repo, read
// from git at a ref (default the base branch as of the last fetch) or a lane's HEAD.
func repoFiles(ctx context.Context, env Env, args []string) error {
	fs := flags("repo files", env)
	ref := fs.String("ref", "", "a branch, tag or commit (default: the repo's base branch, or the lane's HEAD)")
	lane := fs.String("lane", "", "read this open lane's worktree at its HEAD")
	ws := fs.String("workspace", "", "the workspace the repo is in, when two have one by that name")
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 || len(pos) > 2 {
		return errUsage
	}
	q := api.FilesQuery{Ref: *ref, Lane: *lane}
	if len(pos) == 2 {
		q.Path = pos[1]
	}
	c, id, err := filesRepo(ctx, env, pos[0], *ws)
	if err != nil {
		return err
	}
	got, err := c.RepoFiles(ctx, id, q)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(env, got)
	}
	fmt.Fprintf(env.Stdout, "%s/%s at %s\n", pos[0], got.Path, sourceWords(got.FileSource))
	if len(got.Entries) == 0 {
		fmt.Fprintln(env.Stdout, "(empty)")
		return nil
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 4, 2, ' ', 0)
	for _, e := range got.Entries {
		name, size := e.Name, ""
		switch e.Kind {
		case fold.FileDir:
			name += "/"
		case fold.FileSymlink:
			name += "@"
		case fold.FileSubmodule:
			name += " (submodule)"
		}
		if e.Kind == fold.FileText {
			size = sizeWords(e.Size)
		}
		fmt.Fprintf(tw, "%s\t%s\n", name, size)
	}
	return tw.Flush()
}

// repoCat is `shepherd repo cat <repo> <path>`: one file's text, as committed.
func repoCat(ctx context.Context, env Env, args []string) error {
	fs := flags("repo cat", env)
	ref := fs.String("ref", "", "a branch, tag or commit (default: the repo's base branch, or the lane's HEAD)")
	lane := fs.String("lane", "", "read this open lane's worktree at its HEAD")
	ws := fs.String("workspace", "", "the workspace the repo is in, when two have one by that name")
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return errUsage
	}
	c, id, err := filesRepo(ctx, env, pos[0], *ws)
	if err != nil {
		return err
	}
	got, err := c.RepoFile(ctx, id, api.FilesQuery{Path: pos[1], Ref: *ref, Lane: *lane})
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(env, got)
	}
	switch {
	case got.TooLarge:
		return fmt.Errorf("%s is %s at %s, over the %s this shows", got.Path, sizeWords(got.Size), sourceWords(got.FileSource), sizeWords(fold.MaxFileText))
	case got.Binary:
		return fmt.Errorf("%s is binary (%s) at %s: not shown", got.Path, sizeWords(got.Size), sourceWords(got.FileSource))
	}
	_, err = fmt.Fprint(env.Stdout, got.Text)
	return err
}

// filesRepo dials the daemon and finds the managed repo named by name or path.
func filesRepo(ctx context.Context, env Env, ref, ws string) (*client.Client, int64, error) {
	c, err := dial(ctx, env)
	if err != nil {
		return nil, 0, err
	}
	all, err := c.Workspaces(ctx)
	if err != nil {
		return nil, 0, err
	}
	var hits []string
	var id int64
	for _, w := range all {
		if ws != "" && w.Name != ws {
			continue
		}
		for _, r := range w.Repos {
			if r.Name == ref || r.Path == ref {
				hits = append(hits, w.Name)
				id = r.ID
			}
		}
	}
	switch {
	case len(hits) == 0:
		return nil, 0, fmt.Errorf("no managed repo %q: see shepherd repo list", ref)
	case len(hits) > 1:
		return nil, 0, fmt.Errorf("%q is managed in more than one workspace (%s): pass --workspace", ref, strings.Join(hits, ", "))
	}
	return c, id, nil
}

// sourceWords says where a read looked: "origin/main (1a2b3c4)", or the lane's.
func sourceWords(s fold.FileSource) string {
	short := s.Commit
	if len(short) > 12 {
		short = short[:12]
	}
	if s.Lane != "" {
		return fmt.Sprintf("lane %s %s (%s)", s.Lane, s.Ref, short)
	}
	return fmt.Sprintf("%s (%s)", s.Ref, short)
}

func sizeWords(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// remoteRead says a subcommand of a command remoteOK leaves out is a plain read of the
// daemon, which works against a daemon on another machine: repo files and repo cat.
func remoteRead(cmd string, args []string) bool {
	return cmd == "repo" && len(args) > 0 && (args[0] == "files" || args[0] == "cat")
}

// filesFlags are the ref and lane flags of an MCP call to repo files or repo cat.
func filesFlags(a map[string]any) []string {
	var out []string
	if r := str(a, "ref"); r != "" {
		out = append(out, "--ref", r)
	}
	if l := str(a, "lane"); l != "" {
		out = append(out, "--lane", l)
	}
	return out
}
