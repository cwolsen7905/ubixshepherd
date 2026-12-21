package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/client"
	"github.com/ubixsys/ubixshepherd/internal/fold"
	"github.com/ubixsys/ubixshepherd/internal/scope"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// listFlag collects a repeatable flag; each value may also be comma-separated.
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error {
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			*l = append(*l, p)
		}
	}
	return nil
}

// textFlag collects a repeatable flag of free text: one value per flag, kept whole, so a
// comma belongs to the value rather than splitting it. Blank values are dropped.
type textFlag []string

func (l *textFlag) String() string { return strings.Join(*l, "; ") }
func (l *textFlag) Set(v string) error {
	if v = strings.TrimSpace(v); v != "" {
		*l = append(*l, v)
	}
	return nil
}

func runLane(ctx context.Context, env Env, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "open":
		return laneOpen(ctx, env, args[1:])
	case "list", "ls":
		return laneList(ctx, env, args[1:])
	case "close":
		return laneClose(ctx, env, args[1:])
	case "run":
		return laneRun(ctx, env, args[1:])
	case "scope":
		return laneScope(ctx, env, args[1:])
	case "widen":
		return laneWiden(ctx, env, args[1:])
	case "narrow":
		return laneNarrow(ctx, env, args[1:])
	case "review":
		return laneReview(ctx, env, args[1:])
	case "ship":
		return laneShip(ctx, env, args[1:])
	case "gate":
		return laneGate(ctx, env, args[1:])
	case "diff":
		return laneDiff(ctx, env, args[1:])
	}
	return errUsage
}

func runFold(ctx context.Context, env Env, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "import":
		return foldImport(ctx, env, args[1:])
	case "view":
		return foldView(ctx, env, args[1:])
	case "retire":
		return foldRetire(ctx, env, args[1:])
	case "gc":
	default:
		return errUsage
	}
	fs := flags("fold gc", env)
	asJSON := fs.Bool("json", false, "print JSON")
	if pos, err := parse(fs, args[1:]); err != nil {
		return err
	} else if len(pos) > 0 {
		return errUsage
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	here, err := locate(ctx, env, c, "")
	if err != nil {
		return err
	}
	stale, err := c.FoldGC(ctx, here.Workspace.ID)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(env, stale)
	}
	if len(stale) == 0 {
		fmt.Fprintln(env.Stdout, "No stale worktrees.")
		return nil
	}
	fmt.Fprintln(env.Stdout, "Stale worktrees (nothing removed; remote refs as of each repo's last fetch):")
	for _, s := range stale {
		label := s.Branch
		if s.Lane != "" {
			label = "lane " + s.Lane
		}
		fmt.Fprintf(env.Stdout, "  %s  %s\n      %s: %s\n", s.Repo, s.Path, orNone(label), s.Reason)
	}
	return nil
}

// here is where a command acts: always a workspace, and a repo when one was named or the
// command runs inside one.
type here struct {
	Workspace store.Workspace
	Repo      *store.Repo
	Lane      *store.Lane
	Repos     []store.Repo
}

// locate resolves the current directory, falling back to the only workspace when run
// from outside every workspace, and applies --repo.
func locate(ctx context.Context, env Env, c *client.Client, repoFlag string) (here, error) {
	res, err := c.Resolve(ctx, env.Cwd)
	if err != nil {
		return here{}, err
	}
	all, err := c.Workspaces(ctx)
	if err != nil {
		return here{}, err
	}
	var h here
	switch {
	case res.Workspace != nil:
		h.Workspace = *res.Workspace
	case len(all) == 1:
		h.Workspace = all[0].Workspace
	case len(all) == 0:
		return h, errors.New("no workspace yet; register one with: shepherd init ~/git")
	case env.Cwd == client.RemoteCwd && repoFlag != "":
		// No current directory to go by (a worker, a remote host): the one workspace
		// that manages a repo of that name.
		var in []string
		for _, w := range all {
			if slices.ContainsFunc(w.Repos, func(r store.Repo) bool { return r.Name == repoFlag }) {
				in = append(in, w.Name)
				h.Workspace = w.Workspace
			}
		}
		switch len(in) {
		case 0:
			return h, fmt.Errorf("no repo %q in any workspace", repoFlag)
		case 1:
		default:
			return h, fmt.Errorf("repo %q is in more than one workspace (%s): pass --workspace", repoFlag, strings.Join(in, ", "))
		}
	default:
		return h, errors.New("not inside a workspace; cd into one")
	}
	for _, w := range all {
		if w.ID == h.Workspace.ID {
			h.Repos = w.Repos
		}
	}
	if res.Workspace != nil && res.Workspace.ID == h.Workspace.ID {
		h.Repo, h.Lane = res.Repo, res.Lane
	}
	if repoFlag != "" {
		h.Repo, h.Lane = nil, nil
		for i := range h.Repos {
			if h.Repos[i].Name == repoFlag {
				h.Repo = &h.Repos[i]
			}
		}
		if h.Repo == nil {
			return h, fmt.Errorf("no repo %q in workspace %s", repoFlag, h.Workspace.Name)
		}
	}
	return h, nil
}

func laneOpen(ctx context.Context, env Env, args []string) error {
	fs := flags("lane open", env)
	var scope listFlag
	fs.Var(&scope, "scope", "paths the lane's work stays inside, as globs relative to the repo (repeatable)")
	branch := fs.String("branch", "", "branch name (default: the lane name)")
	repo := fs.String("repo", "", "repo, by its name in the workspace (default: the one you are in)")
	item := fs.Int64("item", 0, "the next-up item (shepherd next) this lane is for")
	adopt := fs.Bool("adopt", false, "work on a branch that already exists on origin (such as an open merge request's) instead of cutting a new one; closing the lane keeps it")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 || *item < 0 {
		return errUsage
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	h, err := locate(ctx, env, c, *repo)
	if err != nil {
		return err
	}
	if h.Repo == nil {
		return errors.New("which repo? run this inside one, or pass --repo")
	}
	lane, err := c.OpenLaneForItem(ctx, fold.OpenRequest{RepoID: h.Repo.ID, Name: pos[0], Branch: *branch, Scope: scope, Adopt: *adopt, Origin: callerOrigin(env), ForItem: *item}, *item)
	if err != nil {
		return err
	}
	w := env.Stdout
	fmt.Fprintf(w, "opened lane %s (id %d) in %s\n", lane.Name, lane.ID, h.Repo.Name)
	fmt.Fprintf(w, "  branch    %s (from %s)\n", lane.Branch, lane.Base)
	fmt.Fprintf(w, "  worktree  %s\n", lane.Worktree)
	fmt.Fprintf(w, "  scope     %s\n", strings.Join(lane.Scope, ", "))
	fmt.Fprintf(w, "  opened by %s\n", lane.Origin.String())
	if len(lane.Shared) > 0 {
		fmt.Fprintf(w, "  shared    %s (held by this lane until it closes)\n", strings.Join(lane.Shared, ", "))
	}
	for _, n := range lane.Notes {
		fmt.Fprintf(w, "  note      %s\n", n)
	}
	fmt.Fprintf(w, "cd %s\n", shellQuote(lane.Worktree))
	return nil
}

// callerOrigin is what this process can say about who is opening a lane: the surface
// (cli, mcp, or desk when the front desk runs the MCP server), the run Shepherd started
// it in, the agent CLI it runs under, the calling process and the directory.
func callerOrigin(env Env) store.Origin {
	o := store.Origin{Via: env.Client, Dir: env.Cwd, PID: os.Getppid()}
	if o.Via == store.OriginMCP && os.Getenv("SHEPHERD_CLIENT") == store.OriginDesk {
		o.Via = store.OriginDesk
	}
	if id, err := strconv.ParseInt(os.Getenv("SHEPHERD_RUN"), 10, 64); err == nil && id > 0 {
		o.Run = id
	}
	// Claude Code marks the processes it starts, its tools and MCP servers alike.
	if os.Getenv("CLAUDECODE") == "1" {
		o.Agent = "claude"
	}
	return o
}

// openedBy is a lane's origin with the directory it was opened from.
func openedBy(o store.Origin) string {
	if o.Dir == "" {
		return o.String()
	}
	return o.String() + " from " + o.Dir
}

func laneList(ctx context.Context, env Env, args []string) error {
	fs := flags("lane list", env)
	all := fs.Bool("all", false, "every repo in the workspace, even from inside one")
	asJSON := fs.Bool("json", false, "print JSON")
	repo := fs.String("repo", "", "only this repo")
	if pos, err := parse(fs, args); err != nil {
		return err
	} else if len(pos) > 0 {
		return errUsage
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	h, err := locate(ctx, env, c, *repo)
	if err != nil {
		return err
	}
	var repoID int64
	if h.Repo != nil && !*all {
		repoID = h.Repo.ID
	}
	lanes, err := c.Lanes(ctx, h.Workspace.ID, repoID)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(env, lanes)
	}
	if len(lanes) == 0 {
		fmt.Fprintln(env.Stdout, "No open lanes. Open one with: shepherd lane open <name> --scope '<globs>'")
		return nil
	}
	w := env.Stdout
	fmt.Fprintf(w, "%-6s %-20s %-24s %-8s %-6s %-8s %s\n", "ID", "REPO", "LANE", "STATE", "AGE", "VIA", "SCOPE")
	for _, l := range lanes {
		mark := " "
		if h.Lane != nil && h.Lane.ID == l.ID {
			mark = "*"
		}
		fmt.Fprintf(w, "%-6d %-20s %-24s %-8s %-6s %-8s %s\n", l.ID, l.Repo, mark+l.Name, l.State, age(l.Created), l.Origin.Surface(), strings.Join(l.Scope, ", "))
		if by := openedBy(l.Origin); by != l.Origin.Surface() {
			fmt.Fprintf(w, "%-6s %-20s  opened by %s\n", "", "", by)
		}
	}
	return nil
}

func laneClose(ctx context.Context, env Env, args []string) error {
	fs := flags("lane close", env)
	force := fs.Bool("force", false, "close although neither git nor the forge shows the branch merged, discarding uncommitted changes")
	repo := fs.String("repo", "", "repo, by its name in the workspace")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return errUsage
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	h, err := locate(ctx, env, c, *repo)
	if err != nil {
		return err
	}
	target, err := pickLane(ctx, c, h, pos)
	if err != nil {
		return err
	}
	res, err := c.CloseLane(ctx, target.ID, *force)
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "closed lane %s; removed %s\n", res.Lane.Name, res.Lane.Worktree)
	if res.BranchDeleted {
		fmt.Fprintf(env.Stdout, "  deleted local branch %s (it is in %s)\n", res.Lane.Branch, res.Lane.Base)
	}
	for _, n := range res.Notes {
		fmt.Fprintf(env.Stdout, "  %s\n", n)
	}
	return nil
}

// pickLane is the lane a command names, or the one whose worktree it runs in.
func pickLane(ctx context.Context, c *client.Client, h here, pos []string) (*api.LaneView, error) {
	if len(pos) == 0 {
		if h.Lane == nil {
			return nil, errors.New("which lane? run this inside its worktree, or name it")
		}
		return &api.LaneView{Lane: *h.Lane}, nil
	}
	var repoID int64
	if h.Repo != nil {
		repoID = h.Repo.ID
	}
	lanes, err := c.Lanes(ctx, h.Workspace.ID, repoID)
	if err != nil {
		return nil, err
	}
	var target *api.LaneView
	for i := range lanes {
		if lanes[i].Name == pos[0] {
			if target != nil {
				return nil, fmt.Errorf("lane %s is open in %s and %s; pass --repo", pos[0], target.Repo, lanes[i].Repo)
			}
			target = &lanes[i]
		}
	}
	if target == nil {
		return nil, fmt.Errorf("no open lane %s", pos[0])
	}
	return target, nil
}

// laneShip pushes a lane's committed work through Shepherd: the scope and commit rules,
// the repo's gate run by Shepherd, the push, the merge request. Never a merge.
func laneShip(ctx context.Context, env Env, args []string) error {
	fs := flags("lane ship", env)
	repo := fs.String("repo", "", "repo, by its name in the workspace")
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return errUsage
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	h, err := locate(ctx, env, c, *repo)
	if err != nil {
		return err
	}
	target, err := pickLane(ctx, c, h, pos)
	if err != nil {
		return err
	}
	if !*asJSON {
		fmt.Fprintf(env.Stderr, "shipping lane %s: checking its commits and running the repo's gate first...\n", target.Name)
	}
	res, err := c.ShipLane(ctx, target.ID)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(env, res)
	}
	fmt.Fprintln(env.Stdout, res.Message)
	if !res.Pushed {
		return errSilent
	}
	return nil
}

func age(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// shellQuote quotes a path for pasting into a POSIX shell when it needs it.
func shellQuote(s string) string {
	if !strings.ContainsAny(s, " '\"$`\\") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func foldImport(ctx context.Context, env Env, args []string) error {
	fs := flags("fold import", env)
	repo := fs.String("repo", "", "repo, by its name in the workspace (default: the one you are in)")
	file := fs.String("file", "", "the coordination file (default: AGENTS-COORD.md in the repo)")
	apply := fs.Bool("apply", false, "import, rather than show what would be imported")
	var adopt listFlag
	fs.Var(&adopt, "adopt", "a branch whose worktree becomes a lane though no row claims it (repeatable)")
	if pos, err := parse(fs, args); err != nil {
		return err
	} else if len(pos) > 0 {
		return errUsage
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	h, err := locate(ctx, env, c, *repo)
	if err != nil {
		return err
	}
	if h.Repo == nil {
		return errors.New("which repo? run this inside one, or pass --repo")
	}
	plan, err := c.FoldImport(ctx, api.FoldImport{RepoID: h.Repo.ID, File: *file, Apply: *apply, Adopt: adopt})
	if err != nil {
		return err
	}
	w := env.Stdout
	var imp, skip []fold.ImportItem
	for _, it := range plan.Items {
		if it.Action == "import" {
			imp = append(imp, it)
		} else {
			skip = append(skip, it)
		}
	}
	verb := "Would import"
	if plan.Applied {
		verb = "Imported"
	}
	fmt.Fprintf(w, "%s %d lane(s) into %s:\n", verb, len(imp), h.Repo.Name)
	for _, it := range imp {
		fmt.Fprintf(w, "  %-34s %s\n      scope %s\n", it.Lane, it.Agent, strings.Join(it.Scope, ", "))
		if it.Why != "" {
			fmt.Fprintf(w, "      note: %s\n", it.Why)
		}
	}
	if len(skip) > 0 {
		fmt.Fprintf(w, "\nSkipped %d worktree(s):\n", len(skip))
		for _, it := range skip {
			fmt.Fprintf(w, "  %-34s %s\n", orNone(it.Branch), it.Why)
		}
	}
	if len(plan.Unclaimed) > 0 {
		fmt.Fprintf(w, "\nRows with no worktree (claims with nothing in flight): %s\n", strings.Join(plan.Unclaimed, "; "))
	}
	if len(plan.Overlaps) > 0 {
		fmt.Fprintf(w, "\nOverlapping scopes among these lanes (the honour system allowed them; Shepherd will refuse new ones):\n")
		for _, o := range plan.Overlaps {
			fmt.Fprintf(w, "  %s\n", o)
		}
	}
	if !plan.Applied {
		fmt.Fprintln(w, "\nNothing changed. Run again with --apply to import.")
	}
	return nil
}

func foldView(ctx context.Context, env Env, args []string) error {
	fs := flags("fold view", env)
	repo := fs.String("repo", "", "repo, by its name in the workspace (default: the one you are in)")
	write := fs.Bool("write", false, "write it into the repo's coord_file, between its markers")
	if pos, err := parse(fs, args); err != nil {
		return err
	} else if len(pos) > 0 {
		return errUsage
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	h, err := locate(ctx, env, c, *repo)
	if err != nil {
		return err
	}
	if h.Repo == nil {
		return errors.New("which repo? run this inside one, or pass --repo")
	}
	v, err := c.FoldView(ctx, api.FoldView{RepoID: h.Repo.ID, Write: *write})
	if err != nil {
		return err
	}
	if v.Write {
		fmt.Fprintf(env.Stdout, "wrote the view into %s\n", v.File)
		return nil
	}
	fmt.Fprintln(env.Stdout, v.View)
	return nil
}

// laneScope widens or narrows a lane's scope: shepherd lane scope [lane] --add G --remove G.
func laneScope(ctx context.Context, env Env, args []string) error {
	fs := flags("lane scope", env)
	var add, remove listFlag
	fs.Var(&add, "add", "glob to add (repeatable); refused if another lane holds it")
	fs.Var(&remove, "remove", "glob to remove (repeatable)")
	repo := fs.String("repo", "", "repo, by its name in the workspace")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 || (len(add) == 0 && len(remove) == 0) {
		return errUsage
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	h, err := locate(ctx, env, c, *repo)
	if err != nil {
		return err
	}
	var id int64
	if len(pos) == 1 {
		l, err := findLane(ctx, c, h, pos[0])
		if err != nil {
			return err
		}
		id = l.ID
	} else if h.Lane != nil {
		id = h.Lane.ID
	} else {
		return errors.New("which lane? run this inside its worktree, or name it")
	}
	lane, err := c.RescopeLane(ctx, id, add, remove)
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "lane %s scope: %s\n", lane.Name, strings.Join(lane.Scope, ", "))
	return nil
}

// laneNarrow shrinks a lane's own scope: shepherd lane narrow [lane] --drop G --to G.
// --drop removes a glob the scope holds; --to adds a glob that lies inside the scope as
// it was, so a broad glob can be replaced by a subset. It never takes new ground (that
// is `lane widen`, on a decision), and the paths it frees are open to other lanes at once.
func laneNarrow(ctx context.Context, env Env, args []string) error {
	fs := flags("lane narrow", env)
	var drop, to listFlag
	fs.Var(&drop, "drop", "glob of the lane's scope to drop (repeatable)")
	fs.Var(&to, "to", "glob inside the current scope to keep in place of what is dropped (repeatable)")
	repo := fs.String("repo", "", "repo, by its name in the workspace (default: the one you are in)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 || (len(drop) == 0 && len(to) == 0) {
		return errUsage
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	h, err := locate(ctx, env, c, *repo)
	if err != nil {
		return err
	}
	var lane api.LaneView
	if len(pos) == 1 {
		if lane, err = findLane(ctx, c, h, pos[0]); err != nil {
			return err
		}
	} else if h.Lane != nil {
		if lane, err = findLane(ctx, c, h, h.Lane.Name); err != nil {
			return err
		}
	} else {
		return errors.New("which lane? run this inside its worktree, or name it")
	}
	next, err := scope.Narrow(lane.Scope, drop, to)
	if err != nil {
		return fmt.Errorf("lane %s: %w", lane.Name, err)
	}
	// The daemon applies add then remove; send exactly the difference.
	in := func(list []string, g string) bool {
		for _, x := range list {
			if x == g {
				return true
			}
		}
		return false
	}
	var add, remove []string
	for _, g := range next {
		if !in(lane.Scope, g) {
			add = append(add, g)
		}
	}
	for _, g := range lane.Scope {
		if !in(next, g) {
			remove = append(remove, g)
		}
	}
	if len(add) == 0 && len(remove) == 0 {
		fmt.Fprintf(env.Stdout, "lane %s scope unchanged: %s\n", lane.Name, strings.Join(lane.Scope, ", "))
		return nil
	}
	updated, err := c.RescopeLane(ctx, lane.ID, add, remove)
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "lane %s scope narrowed: %s\n", updated.Name, strings.Join(updated.Scope, ", "))
	return nil
}

// laneWiden adds globs to a lane's scope on the strength of an answered decision:
// shepherd lane widen <lane> --decision N --add G. It is the desk's tool; the daemon
// refuses it from the desk outside a turn the person started.
func laneWiden(ctx context.Context, env Env, args []string) error {
	fs := flags("lane widen", env)
	var add listFlag
	fs.Var(&add, "add", "glob to add (repeatable); refused if another lane holds it")
	decision := fs.Int64("decision", 0, "the answered decision, from this lane's runs, in which the person approved the globs")
	repo := fs.String("repo", "", "repo, by its name in the workspace (default: the one you are in)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 || len(add) == 0 || *decision <= 0 {
		return errUsage
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	h, err := locate(ctx, env, c, *repo)
	if err != nil {
		return err
	}
	var id int64
	if len(pos) == 1 {
		l, err := findLane(ctx, c, h, pos[0])
		if err != nil {
			return err
		}
		id = l.ID
	} else if h.Lane != nil {
		id = h.Lane.ID
	} else {
		return errors.New("which lane? run this inside its worktree, or name it")
	}
	lane, err := c.WidenLane(ctx, id, add, *decision)
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "lane %s scope: %s\n", lane.Name, strings.Join(lane.Scope, ", "))
	return nil
}

// laneReview judges each of a repo's worktrees: finished, live, or unclear.
func laneReview(ctx context.Context, env Env, args []string) error {
	fs := flags("lane review", env)
	repo := fs.String("repo", "", "repo, by its name in the workspace (default: the one you are in)")
	asJSON := fs.Bool("json", false, "print JSON")
	only := fs.String("only", "", "show only one verdict: finished, live or unclear")
	if pos, err := parse(fs, args); err != nil {
		return err
	} else if len(pos) > 0 {
		return errUsage
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	h, err := locate(ctx, env, c, *repo)
	if err != nil {
		return err
	}
	if h.Repo == nil {
		return errors.New("which repo? run this inside one, or pass --repo")
	}
	reviews, err := c.FoldReview(ctx, h.Repo.ID)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(env, reviews)
	}
	count := map[string]int{}
	for _, r := range reviews {
		count[r.Verdict]++
	}
	w := env.Stdout
	fmt.Fprintf(w, "%s: %d worktree(s): %d finished, %d live, %d unclear (nothing changed)\n",
		h.Repo.Name, len(reviews), count[fold.Finished], count[fold.Live], count[fold.Unclear])
	for _, verdict := range []string{fold.Unclear, fold.Live, fold.Finished} {
		if *only != "" && *only != verdict {
			continue
		}
		var group []fold.Review
		for _, r := range reviews {
			if r.Verdict == verdict {
				group = append(group, r)
			}
		}
		if len(group) == 0 {
			continue
		}
		fmt.Fprintf(w, "\n%s (%d)\n", strings.ToUpper(verdict), len(group))
		for _, r := range group {
			name := orNone(r.Branch)
			if r.Lane != "" {
				name += "  [lane]"
			}
			fmt.Fprintf(w, "  %-44s %s\n      %s\n", name, filepath.Base(r.Worktree), r.Why)
			if verdict != fold.Finished {
				fmt.Fprintf(w, "      evidence: %s\n", strings.Join(r.Evidence, "; "))
				for _, u := range r.Unlanded {
					fmt.Fprintf(w, "        %s\n", u)
				}
			}
		}
	}
	if count[fold.Finished] > 0 {
		fmt.Fprintln(w, "\nRetire a finished worktree (its branch is kept): shepherd fold retire <worktree> [--repo R]")
	}
	return nil
}

// foldRetire removes finished worktrees that are not lanes, keeping their branches.
func foldRetire(ctx context.Context, env Env, args []string) error {
	fs := flags("fold retire", env)
	repo := fs.String("repo", "", "repo, by its name in the workspace (default: the one you are in)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return errUsage
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	h, err := locate(ctx, env, c, *repo)
	if err != nil {
		return err
	}
	if h.Repo == nil {
		return errors.New("which repo? run this inside one, or pass --repo")
	}
	failed := false
	for _, wt := range pos {
		if !filepath.IsAbs(wt) {
			if _, err := os.Stat(wt); err != nil {
				wt = filepath.Join(h.Repo.Path+"-worktrees", wt)
			} else {
				wt = filepath.Join(env.Cwd, wt)
			}
		}
		r, err := c.FoldRetire(ctx, h.Repo.ID, wt)
		if err != nil {
			fmt.Fprintf(env.Stderr, "  kept %s: %v\n", filepath.Base(wt), err)
			failed = true
			continue
		}
		fmt.Fprintf(env.Stdout, "  retired %s (%s); branch kept\n", filepath.Base(r.Worktree), r.Branch)
	}
	if failed {
		return errSilent
	}
	return nil
}
