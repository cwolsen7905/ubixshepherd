// Package fold keeps the flock's work apart: lanes, each a branch and a worktree with a
// declared scope. The daemon runs it; clients reach it through the API.
package fold

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/forge"
	"github.com/ubixsys/ubixshepherd/internal/git"
	"github.com/ubixsys/ubixshepherd/internal/paths"
	"github.com/ubixsys/ubixshepherd/internal/redact"
	"github.com/ubixsys/ubixshepherd/internal/scope"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// ErrRefused is wrapped by errors that are the caller's to fix (a dirty worktree, an
// unmerged branch, a name in use), as opposed to failures.
var ErrRefused = errors.New("refused")

// refusal reads as its reason alone and matches ErrRefused.
type refusal struct{ msg string }

func (r refusal) Error() string        { return r.msg }
func (r refusal) Is(target error) bool { return target == ErrRefused }

func refuse(format string, a ...any) error {
	return refusal{fmt.Sprintf(format, a...)}
}

// Fold opens and closes lanes.
type Fold struct {
	Store store.Store
	// Config is the configuration until the first SetConfig; after that SetConfig's
	// wins. A daemon that reloads its configuration calls SetConfig, never assigns this.
	Config config.Config
	// Exe is the shepherd binary the pre-push hook runs; empty skips installing it.
	Exe string
	// ForgeFor, when set, lets import ask the forge whether a branch's merge request has
	// merged (git alone cannot tell after a squash merge or a history rewrite).
	ForgeFor func(remote string) (forge.Forge, error)
	// ArtifactDir is where artifact snapshots are kept (~/.shepherd/artifacts); empty
	// takes none, and a close then keeps nothing of a lane's artifacts.
	ArtifactDir string

	cfg   atomic.Pointer[config.Config]
	mu    sync.Mutex
	repos map[int64]*sync.Mutex
}

// SetConfig replaces the configuration, safely while lanes are opened, closed and
// checked. Each operation reads the configuration once, so a reload never splits one.
func (f *Fold) SetConfig(c config.Config) { f.cfg.Store(&c) }

// Conf is the configuration for one operation: the last SetConfig's, else Config.
func (f *Fold) Conf() config.Config {
	if c := f.cfg.Load(); c != nil {
		return *c
	}
	return f.Config
}

// repoLock serialises git work on one repo; different repos proceed in parallel.
func (f *Fold) repoLock(id int64) *sync.Mutex {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.repos == nil {
		f.repos = map[int64]*sync.Mutex{}
	}
	if f.repos[id] == nil {
		f.repos[id] = &sync.Mutex{}
	}
	return f.repos[id]
}

// OpenRequest asks for a lane.
type OpenRequest struct {
	RepoID int64  `json:"repo_id"`
	Name   string `json:"name"`
	// Branch defaults to Name.
	Branch string   `json:"branch,omitempty"`
	Scope  []string `json:"scope"`
	// Adopt takes over a branch that already exists on origin (typically an open merge
	// request's) instead of cutting a new one from the base. The lane never deletes it.
	Adopt bool `json:"adopt,omitempty"`
	// Origin is who asks, and from where; the lane keeps it.
	Origin store.Origin `json:"origin"`
	// ForItem is the next-up item the lane is opened for, so the warning about approved
	// items a scope would block leaves it out. Clients set it when they open with an item.
	ForItem int64 `json:"for_item,omitempty"`
	// Docs are the docs pages the lane's brief names: exact repo-relative files the lane
	// may change beside its scope while no other open lane's scope covers them.
	Docs []string `json:"docs,omitempty"`
}

// A lane name is a branch-like slug with at most one slash: fix-login, feat/m2-leases.
var laneName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*(/[a-z0-9][a-z0-9._-]*)?$`)

// Opened is a new lane, with the shared paths its scope takes and anything worth
// telling the person who opened it.
type Opened struct {
	store.Lane
	Shared []string `json:"shared,omitempty"`
	Notes  []string `json:"notes,omitempty"`
}

// Open creates the lane's branch from a fresh copy of the repo's base branch, its
// worktree, and its record, or nothing at all. A scope that overlaps an open lane's is
// refused, naming the lane and the paths.
func (f *Fold) Open(ctx context.Context, req OpenRequest) (Opened, error) {
	if !laneName.MatchString(req.Name) {
		return Opened{}, refuse("lane name %q: use lowercase letters, digits, '.', '_' and '-', with at most one '/' (fix-login, feat/m2-leases)", req.Name)
	}
	if req.Branch == "" {
		req.Branch = req.Name
	}
	if err := checkScope(req.Scope); err != nil {
		return Opened{}, err
	}
	docs, err := checkDocs(req.Docs)
	if err != nil {
		return Opened{}, err
	}
	repo, err := f.Store.Repo(ctx, req.RepoID)
	if err != nil {
		return Opened{}, fmt.Errorf("repo %d: %w", req.RepoID, err)
	}
	lock := f.repoLock(repo.ID)
	lock.Lock()
	defer lock.Unlock()

	if !git.Ok(ctx, repo.Path, "check-ref-format", "--branch", req.Branch) {
		return Opened{}, refuse("%q is not a valid branch name", req.Branch)
	}
	prof := f.Conf().Profile(repo.Name)
	wt := f.worktreePath(repo, prof, req.Name)
	if _, err := os.Stat(wt); err == nil {
		return Opened{}, refuse("%s already exists", wt)
	}

	start, err := freshBase(ctx, repo.Path, prof.BaseBranch)
	if err != nil {
		return Opened{}, err
	}
	localExists := git.RefExists(ctx, repo.Path, "refs/heads/"+req.Branch)
	if req.Adopt {
		if !git.RefExists(ctx, repo.Path, "refs/remotes/origin/"+req.Branch) {
			return Opened{}, refuse("cannot adopt %s: origin has no such branch in %s", req.Branch, repo.Name)
		}
		if req.Branch == prof.BaseBranch {
			return Opened{}, refuse("cannot adopt %s: it is the base branch", req.Branch)
		}
		if localExists {
			a, _ := git.Run(ctx, repo.Path, "rev-parse", "refs/heads/"+req.Branch)
			b, _ := git.Run(ctx, repo.Path, "rev-parse", "refs/remotes/origin/"+req.Branch)
			if strings.TrimSpace(a) != strings.TrimSpace(b) {
				return Opened{}, refuse("local branch %s in %s differs from origin/%s: update or delete it first", req.Branch, repo.Name, req.Branch)
			}
		}
		start = "origin/" + req.Branch
	} else {
		if localExists {
			return Opened{}, refuse("branch %s already exists in %s (to work on it, open the lane with --adopt)", req.Branch, repo.Name)
		}
		if git.RefExists(ctx, repo.Path, "refs/remotes/origin/"+req.Branch) {
			return Opened{}, refuse("branch %s already exists on origin (to work on it, open the lane with --adopt)", req.Branch)
		}
	}

	// Scopes are leases: no two open lanes may claim the same path. Judged against the
	// files at the lane's starting point, plus globs for paths not created yet.
	files, err := listFiles(ctx, repo.Path, start)
	if err != nil {
		return Opened{}, err
	}
	others, err := f.Store.Lanes(ctx, repo.ID)
	if err != nil {
		return Opened{}, err
	}
	// Approved check files are nobody's to change: they are left out of the overlap
	// test, and reported as excluded from this lane's reach.
	protected, err := f.Protected(ctx, repo.ID)
	if err != nil {
		return Opened{}, err
	}
	excluded, err := judgeScope(req.Scope, files, protected)
	if err != nil {
		return Opened{}, err
	}
	for _, o := range others {
		if req.Adopt && o.Branch == req.Branch {
			return Opened{}, refuse("lane %s already holds branch %s", o.Name, req.Branch)
		}
		if both := scope.OverlapWithout(req.Scope, o.Scope, files, CheckPaths(protected)); len(both) > 0 {
			return Opened{}, refuse("scope overlaps lane %s (scope %s) on %s. Narrow the scope, or wait for %s to close",
				o.Name, strings.Join(o.Scope, ", "), firstN(both, 5), o.Name)
		}
	}
	out := Opened{Shared: sharedTouched(prof.SharedPaths, req.Scope, files)}
	if note := excludedNote(excluded); note != "" {
		out.Notes = append(out.Notes, note)
	}
	out.Notes = append(out.Notes, f.itemScopeWarnings(ctx, repo, start, req.Name, req.ForItem, req.Scope, files, CheckPaths(protected))...)

	// Record first, so a concurrent open of the same name loses at the store.
	lane, err := f.Store.CreateLane(ctx, store.Lane{
		RepoID: repo.ID, Name: req.Name, Branch: req.Branch, Base: prof.BaseBranch,
		Worktree: wt, Scope: req.Scope, State: store.LaneOpening, Origin: req.Origin,
	})
	if errors.Is(err, store.ErrConflict) {
		return Opened{}, refuse("%v", err)
	}
	if err != nil {
		return Opened{}, err
	}
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		f.Store.DeleteLane(ctx, lane.ID)
		return Opened{}, err
	}
	var addErr error
	switch {
	case req.Adopt && localExists:
		_, addErr = git.Run(ctx, repo.Path, "worktree", "add", "--quiet", wt, req.Branch)
		if addErr == nil {
			// The local copy may have been made without tracking.
			_, addErr = git.Run(ctx, repo.Path, "branch", "--set-upstream-to=origin/"+req.Branch, req.Branch)
			if addErr != nil {
				git.Run(ctx, repo.Path, "worktree", "remove", "--force", wt)
			}
		}
	case req.Adopt:
		_, addErr = git.Run(ctx, repo.Path, "worktree", "add", "--quiet", "--track", "-b", req.Branch, wt, start)
	default:
		_, addErr = git.Run(ctx, repo.Path, "worktree", "add", "--quiet", "--no-track", "-b", req.Branch, wt, start)
	}
	if addErr != nil {
		f.Store.DeleteLane(ctx, lane.ID)
		return Opened{}, addErr
	}
	if !req.Adopt {
		// A marker left by a lane that never closed cleanly must not make this branch
		// look adopted.
		git.Run(ctx, repo.Path, "config", "--unset", adoptedKey(req.Branch))
	} else {
		if _, err := git.Run(ctx, repo.Path, "config", adoptedKey(req.Branch), "true"); err != nil {
			git.Run(ctx, repo.Path, "config", "--unset", adoptedKey(req.Branch))
			git.Run(ctx, repo.Path, "worktree", "remove", "--force", wt)
			f.Store.DeleteLane(ctx, lane.ID)
			return Opened{}, err
		}
		out.Notes = append(out.Notes, fmt.Sprintf("adopted %s from origin: closing this lane keeps the branch", req.Branch))
	}
	if err := saveDocs(ctx, repo.Path, req.Branch, docs); err != nil {
		if req.Adopt {
			git.Run(ctx, repo.Path, "config", "--unset", adoptedKey(req.Branch))
		}
		git.Run(ctx, repo.Path, "worktree", "remove", "--force", wt)
		f.Store.DeleteLane(ctx, lane.ID)
		return Opened{}, err
	}
	if err := f.Store.SetLaneState(ctx, lane.ID, store.LaneOpen); err != nil {
		if req.Adopt {
			git.Run(ctx, repo.Path, "config", "--unset", adoptedKey(req.Branch))
		}
		clearDocs(ctx, repo.Path, req.Branch)
		return Opened{}, err
	}
	if note := f.setup(ctx, repo, prof.Setup, wt); note != "" {
		out.Notes = append(out.Notes, note)
	}
	if note := f.ensureHook(ctx, repo.Path, wt); note != "" {
		out.Notes = append(out.Notes, note)
	}
	// Silent here: adding the repo announced it, and a note would repeat on every open.
	f.ensureExclude(ctx, repo, false)
	out.Lane, err = f.Store.Lane(ctx, lane.ID)
	return out, err
}

// adoptedKey is the repo config key marking a branch the lane adopted rather than
// created. Closing such a lane never deletes the branch.
func adoptedKey(branch string) string { return "branch." + branch + ".shepherdadopted" }

func adopted(ctx context.Context, repo, branch string) bool {
	out, err := git.Run(ctx, repo, "config", "--get", adoptedKey(branch))
	return err == nil && strings.TrimSpace(out) == "true"
}

// SetupTimeout bounds a lane's setup command.
const SetupTimeout = 15 * time.Minute

// setup runs the repo's setup command in a new worktree. A failure is a note on the
// open, not a failed open: the lane exists, and the person can finish the setup.
func (f *Fold) setup(ctx context.Context, repo store.Repo, cmdline, dir string) string {
	if strings.TrimSpace(cmdline) == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, SetupTimeout)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", cmdline)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", cmdline)
	}
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "SHEPHERD_REPO="+repo.Path, "SHEPHERD_WORKTREE="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		lines := strings.Split(strings.TrimSpace(redact.String(string(out))), "\n")
		if len(lines) > 5 {
			lines = lines[len(lines)-5:]
		}
		return fmt.Sprintf("setup failed (%v); finish it by hand in the worktree:\n    %s", err, strings.Join(lines, "\n    "))
	}
	return "setup done: " + cmdline
}

// worktreePath is <workspace>/<repo>-worktrees/<lane>, or under the profile's root.
// A slash in the lane name becomes a dash, so each lane is one directory.
func (f *Fold) worktreePath(repo store.Repo, prof config.Profile, name string) string {
	root := prof.WorktreeRoot
	switch {
	case root == "":
		root = repo.Path + "-worktrees"
	case !filepath.IsAbs(root):
		root = filepath.Join(filepath.Dir(repo.Path), root)
	}
	return filepath.Join(root, strings.ReplaceAll(name, "/", "-"))
}

// freshBase fetches origin and returns origin/<base>, so a lane starts from what the
// remote has now, not from a stale local branch. Without an origin it uses local <base>.
func freshBase(ctx context.Context, repo, base string) (string, error) {
	if !git.HasRemote(ctx, repo, "origin") {
		if !git.RefExists(ctx, repo, "refs/heads/"+base) {
			return "", refuse("no origin remote and no local branch %s", base)
		}
		return base, nil
	}
	if _, err := git.Run(ctx, repo, "fetch", "--quiet", "origin"); err != nil {
		return "", err
	}
	if !git.RefExists(ctx, repo, "refs/remotes/origin/"+base) {
		return "", refuse("origin has no branch %s (set base_branch in this repo's profile)", base)
	}
	return "origin/" + base, nil
}

// checkScope accepts globs relative to the repo: "internal/lease/**", "README.md".
func checkScope(scope []string) error {
	if len(scope) == 0 {
		return refuse("a lane needs a scope: the paths its work stays inside (--scope 'internal/lease/**')")
	}
	for _, g := range scope {
		clean := path.Clean(g)
		switch {
		case strings.TrimSpace(g) == "":
			return refuse("empty scope glob")
		case path.IsAbs(g) || filepath.IsAbs(g):
			return refuse("scope %q: globs are relative to the repo", g)
		case clean == ".." || strings.HasPrefix(clean, "../"):
			return refuse("scope %q leaves the repo", g)
		}
		if _, err := path.Match(strings.ReplaceAll(g, "**", "*"), ""); err != nil {
			return refuse("scope %q: %v", g, err)
		}
	}
	return nil
}

// Rescope adds globs to a lane's scope and removes others. An addition that overlaps
// another open lane's scope is refused, as at lane open; so is one that reaches only
// approved check files.
func (f *Fold) Rescope(ctx context.Context, laneID int64, add, remove []string) (store.Lane, error) {
	lane, _, err := f.RescopeExcluding(ctx, laneID, add, remove)
	return lane, err
}

// Narrow shrinks an open lane's own scope (scope.Narrow: drop globs it holds, hold globs
// inside the scope as it was in their place) and returns the lane and whether the scope
// changed. The narrowing is judged against the scope read under the repo's lock, so a
// rescope that finished meanwhile cannot let a narrowing take ground the lane no longer
// holds. It never takes new ground, so no other lane is consulted.
func (f *Fold) Narrow(ctx context.Context, laneID int64, drop, to []string) (store.Lane, bool, error) {
	lane, err := f.Store.Lane(ctx, laneID)
	if err != nil {
		return lane, false, err
	}
	lock := f.repoLock(lane.RepoID)
	lock.Lock()
	defer lock.Unlock()
	if lane, err = f.Store.Lane(ctx, laneID); err != nil {
		return lane, false, err
	}
	if lane.State != store.LaneOpen {
		return lane, false, refuse("lane %s is %s", lane.Name, lane.State)
	}
	next, err := scope.Narrow(lane.Scope, drop, to)
	if err != nil {
		return lane, false, refuse("lane %s: %v", lane.Name, err)
	}
	if slices.Equal(next, lane.Scope) {
		return lane, false, nil
	}
	if err := f.Store.SetLaneScope(ctx, lane.ID, next); err != nil {
		return lane, false, err
	}
	lane, err = f.Store.Lane(ctx, lane.ID)
	return lane, true, err
}

// RescopeExcluding is Rescope that also returns the approved check files the lane's new
// scope reaches but may not change.
func (f *Fold) RescopeExcluding(ctx context.Context, laneID int64, add, remove []string) (store.Lane, []string, error) {
	lane, err := f.Store.Lane(ctx, laneID)
	if err != nil {
		return lane, nil, err
	}
	if lane.State != store.LaneOpen {
		return lane, nil, refuse("lane %s is %s", lane.Name, lane.State)
	}
	if len(add) > 0 {
		if err := checkScope(add); err != nil {
			return lane, nil, err
		}
	}
	lock := f.repoLock(lane.RepoID)
	lock.Lock()
	defer lock.Unlock()
	// The scope is read-modified-written, so read the lane again under the lock: a widening
	// that finished while this one waited must not be written over with the old scope.
	if lane, err = f.Store.Lane(ctx, laneID); err != nil {
		return lane, nil, err
	}
	if lane.State != store.LaneOpen {
		return lane, nil, refuse("lane %s is %s", lane.Name, lane.State)
	}
	repo, err := f.Store.Repo(ctx, lane.RepoID)
	if err != nil {
		return lane, nil, err
	}
	protected, err := f.Protected(ctx, repo.ID)
	if err != nil {
		return lane, nil, err
	}
	if len(add) > 0 {
		// A repo whose directory is gone has no files to judge by; the globs still are.
		// Any other failure to list is an error, never an empty listing.
		var files []string
		if exists(repo.Path) {
			if files, err = listFiles(ctx, repo.Path, "HEAD"); err != nil {
				return lane, nil, err
			}
		}
		if _, err := judgeScope(add, files, protected); err != nil {
			return lane, nil, err
		}
		others, err := f.Store.Lanes(ctx, repo.ID)
		if err != nil {
			return lane, nil, err
		}
		for _, o := range others {
			if o.ID == lane.ID {
				continue
			}
			if both := scope.OverlapWithout(add, o.Scope, files, CheckPaths(protected)); len(both) > 0 {
				return lane, nil, refuse("adding %s overlaps lane %s (scope %s) on %s%s", strings.Join(add, ", "), o.Name, strings.Join(o.Scope, ", "), firstN(both, 5), f.landedHint(ctx, repo.Path, o))
			}
		}
	}
	drop := map[string]bool{}
	for _, r := range remove {
		drop[r] = true
	}
	var next []string
	seen := map[string]bool{}
	for _, g := range append(append([]string{}, lane.Scope...), add...) {
		if !drop[g] && !seen[g] {
			seen[g] = true
			next = append(next, g)
		}
	}
	if len(next) == 0 {
		return lane, nil, refuse("a lane needs a scope; that would leave lane %s with none", lane.Name)
	}
	if err := f.Store.SetLaneScope(ctx, lane.ID, next); err != nil {
		return lane, nil, err
	}
	lane, err = f.Store.Lane(ctx, lane.ID)
	return lane, ExcludedFrom(lane.Scope, protected), err
}

// CloseResult says what closing did.
type CloseResult struct {
	Lane          store.Lane `json:"lane"`
	BranchDeleted bool       `json:"branch_deleted"`
	Notes         []string   `json:"notes,omitempty"`
}

// isCheckout reports whether dir holds a working tree git can read. A lane's worktree
// folder can be gone, or exist with no checkout in it (a folder someone replaced, even
// inside another repo), or hold a .git file whose gitdir the main repo no longer has.
// The .git entry rules out a plain folder inside a parent repo, and a .git file naming
// a gitdir that is missing or unreadable is no checkout. Past that, a git failure is
// not "no checkout": it is returned, so a lock or an ownership check does not pass for
// a folder with nothing to remove.
func isCheckout(ctx context.Context, dir string) (bool, error) {
	entry := filepath.Join(dir, ".git")
	info, err := os.Stat(entry)
	if err != nil {
		return false, nil
	}
	if !info.IsDir() {
		data, err := os.ReadFile(entry)
		if err != nil {
			return false, nil
		}
		gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
		if !ok {
			return false, nil
		}
		gitdir = strings.TrimSpace(gitdir)
		if !filepath.IsAbs(gitdir) {
			gitdir = filepath.Join(dir, gitdir)
		}
		if _, err := os.Stat(gitdir); err != nil {
			return false, nil
		}
	}
	out, err := git.Run(ctx, dir, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return false, fmt.Errorf("check %s for a git checkout: %w", dir, err)
	}
	return out == "true", nil
}

// Close removes a lane's worktree and closes it. Without force it refuses a worktree
// with uncommitted changes, and a branch git cannot see merged into origin/<base>. A
// squash merge looks unmerged to git; proving merges from the forge comes later. A
// worktree folder that is gone, or that holds no checkout git can read, does not stop
// the close: the gone folder is pruned from git's record, and the other is left in
// place and named in the result.
func (f *Fold) Close(ctx context.Context, laneID int64, force bool) (CloseResult, error) {
	lane, err := f.Store.Lane(ctx, laneID)
	if err != nil {
		return CloseResult{}, err
	}
	if lane.State == store.LaneClosed {
		return CloseResult{}, refuse("lane %s is already closed", lane.Name)
	}
	if running, err := f.Store.Runs(ctx, lane.ID, store.RunRunning, 1); err == nil && len(running) > 0 {
		return CloseResult{}, refuse("agent run %d is going in lane %s; stop it first (shepherd run stop %d)", running[0].ID, lane.Name, running[0].ID)
	}
	repo, err := f.Store.Repo(ctx, lane.RepoID)
	if err != nil {
		return CloseResult{}, err
	}
	lock := f.repoLock(repo.ID)
	lock.Lock()
	defer lock.Unlock()

	res := CloseResult{}
	_, statErr := os.Stat(lane.Worktree)
	present := statErr == nil
	// Snapshot first: whatever the close does next, the artifacts are copied out.
	if present {
		if err := f.SnapshotLane(ctx, lane.ID); err != nil {
			res.Notes = append(res.Notes, "artifact snapshot: "+err.Error())
		}
	}
	letGo := false
	checkout := false
	if present {
		if checkout, err = isCheckout(ctx, lane.Worktree); err != nil {
			return res, err
		}
	}
	if checkout {
		dirty, err := git.Dirty(ctx, lane.Worktree)
		if err != nil {
			return res, err
		}
		if dirty != "" && !force {
			ignorable, blocking, err := f.closeDirt(ctx, lane)
			if err != nil {
				return res, err
			}
			if len(blocking) > 0 {
				return res, refuse("%s has uncommitted changes:\n%s\ncommit or discard them, or close with --force (which discards them)", lane.Worktree,
					f.blockingWords(ctx, lane, blocking))
			}
			letGo = len(ignorable) > 0
		}
	}

	merged, where := f.merged(ctx, repo.Path, lane)
	if !merged {
		// A squash merge looks unmerged to git: the forge's word counts.
		if ok, why := f.forgeMerged(ctx, repo, lane); ok {
			merged, where = true, "the forge's merged request"
			res.Notes = append(res.Notes, "merged, per the forge")
			if why != "" {
				res.Notes = append(res.Notes, why)
			}
		}
	}
	if !merged && !force {
		return res, refuse("branch %s is not in %s as far as git can tell. A squash merge looks like this too: once the MR is merged, close with --force (the branch is kept)", lane.Branch, where)
	}

	plan := f.planArtifacts(ctx, lane, repo.Path)
	switch {
	case checkout:
		if err := removeWorktree(ctx, repo.Path, lane.Worktree, force || letGo); err != nil {
			return res, err
		}
	case present:
		// The folder holds no checkout git can read, so git has nothing to remove and
		// the folder is not the lane's to delete; prune git's stale record of it.
		res.Notes = append(res.Notes, fmt.Sprintf("worktree %s is not a git checkout; left it in place", lane.Worktree))
		git.Run(ctx, repo.Path, "worktree", "prune")
	default:
		res.Notes = append(res.Notes, "worktree was already gone; pruned git's record of it")
		git.Run(ctx, repo.Path, "worktree", "prune")
	}

	clearDocs(ctx, repo.Path, lane.Branch)
	if adopted(ctx, repo.Path, lane.Branch) {
		res.Notes = append(res.Notes, fmt.Sprintf("kept branch %s: this lane adopted it", lane.Branch))
		git.Run(ctx, repo.Path, "config", "--unset", adoptedKey(lane.Branch))
	} else if git.RefExists(ctx, repo.Path, "refs/heads/"+lane.Branch) {
		if merged {
			// Merged into origin/<base> is checked above; -d would check against HEAD.
			if _, err := git.Run(ctx, repo.Path, "branch", "-D", lane.Branch); err != nil {
				return res, err
			}
			res.BranchDeleted = true
		} else {
			res.Notes = append(res.Notes, fmt.Sprintf("kept branch %s: git cannot see it merged", lane.Branch))
		}
	}
	if err := f.Store.SetLaneState(ctx, lane.ID, store.LaneClosed); err != nil {
		return res, err
	}
	f.settleArtifacts(ctx, plan)
	res.Lane, err = f.Store.Lane(ctx, lane.ID)
	return res, err
}

// CloseMerged closes a lane whose merge the forge has proven (proof is the merge or
// squash commit), so a squash merge needs no --force. It still refuses a worktree with
// uncommitted changes, and a lane with an agent running: those are someone's work. As
// with Close, a worktree folder that is gone, or that holds no checkout git can read,
// does not stop the close.
//
// head is the merged request's head commit: the lane's branch must hold nothing beyond
// it, or there is work the merge does not cover and the lane stays open.
func (f *Fold) CloseMerged(ctx context.Context, laneID int64, proof, head string) (CloseResult, error) {
	lane, err := f.Store.Lane(ctx, laneID)
	if err != nil {
		return CloseResult{}, err
	}
	if lane.State == store.LaneClosed {
		return CloseResult{}, refuse("lane %s is already closed", lane.Name)
	}
	if running, err := f.Store.Runs(ctx, lane.ID, store.RunRunning, 1); err == nil && len(running) > 0 {
		return CloseResult{}, refuse("agent run %d is going in lane %s", running[0].ID, lane.Name)
	}
	repo, err := f.Store.Repo(ctx, lane.RepoID)
	if err != nil {
		return CloseResult{}, err
	}
	lock := f.repoLock(repo.ID)
	lock.Lock()
	defer lock.Unlock()

	res := CloseResult{}
	if git.RefExists(ctx, repo.Path, "refs/heads/"+lane.Branch) {
		if head == "" {
			return res, refuse("the forge gave no head commit for the merged request, so Shepherd cannot tell whether branch %s holds more", lane.Branch)
		}
		if !git.Ok(ctx, repo.Path, "cat-file", "-e", head+"^{commit}") {
			git.Run(ctx, repo.Path, "fetch", "--quiet", "origin")
		}
		if !git.Ok(ctx, repo.Path, "merge-base", "--is-ancestor", "refs/heads/"+lane.Branch, head) {
			return res, refuse("branch %s has commits beyond its merged request (head %s): work the merge does not cover", lane.Branch, shortSHA(head))
		}
	}
	present := false
	if _, err := os.Stat(lane.Worktree); err == nil {
		present = true
		if err := f.SnapshotLane(ctx, lane.ID); err != nil {
			res.Notes = append(res.Notes, "artifact snapshot: "+err.Error())
		}
	}
	// Plan after the snapshot, as Close does: a snapshot file written now, or an
	// artifact row recordUnseen just added, belongs to the close that is happening.
	plan := f.planArtifacts(ctx, lane, repo.Path)
	checkout := false
	if present {
		if checkout, err = isCheckout(ctx, lane.Worktree); err != nil {
			return res, err
		}
	}
	if checkout {
		dirty, err := git.Dirty(ctx, lane.Worktree)
		if err != nil {
			return res, err
		}
		letGo := false
		if dirty != "" {
			ignorable, blocking, err := f.closeDirt(ctx, lane)
			if err != nil {
				return res, err
			}
			if len(blocking) > 0 {
				return res, refuse("lane %s merged, but %s has uncommitted changes:\n%s", lane.Name, lane.Worktree, f.blockingWords(ctx, lane, blocking))
			}
			letGo = len(ignorable) > 0
		}
		if err := removeWorktree(ctx, repo.Path, lane.Worktree, letGo); err != nil {
			return res, err
		}
	} else {
		if present {
			// The folder holds no checkout git can read, so git has nothing to remove
			// and the folder is not the lane's to delete; prune git's stale record.
			res.Notes = append(res.Notes, fmt.Sprintf("worktree %s is not a git checkout; left it in place", lane.Worktree))
		} else {
			res.Notes = append(res.Notes, "worktree was already gone; pruned git's record of it")
		}
		git.Run(ctx, repo.Path, "worktree", "prune")
	}
	clearDocs(ctx, repo.Path, lane.Branch)
	if adopted(ctx, repo.Path, lane.Branch) {
		res.Notes = append(res.Notes, fmt.Sprintf("kept branch %s: this lane adopted it", lane.Branch))
		git.Run(ctx, repo.Path, "config", "--unset", adoptedKey(lane.Branch))
	} else if git.RefExists(ctx, repo.Path, "refs/heads/"+lane.Branch) {
		if _, err := git.Run(ctx, repo.Path, "branch", "-D", lane.Branch); err != nil {
			return res, err
		}
		res.BranchDeleted = true
	}
	res.Notes = append(res.Notes, "merged at "+shortSHA(proof)+", per the forge")
	if err := f.Store.SetLaneState(ctx, lane.ID, store.LaneClosed); err != nil {
		return res, err
	}
	f.settleArtifacts(ctx, plan)
	res.Lane, err = f.Store.Lane(ctx, lane.ID)
	return res, err
}

func shortSHA(s string) string {
	if len(s) > 9 {
		return s[:9]
	}
	return s
}

// MergeCovers is the one proof that a forge's merged request finished a lane, shared by
// lane close and the watcher so they cannot disagree. The request must be merged with a
// merge commit and a head, created after the lane opened (a branch name can be reused),
// and the lane's local branch, if it still exists, must hold nothing beyond the request's
// head. fetch is called, at most once and only when the head is not here yet, to get it;
// the caller decides how often and how long that may take.
func MergeCovers(ctx context.Context, repoPath string, lane store.Lane, mr *forge.MR, fetch func(context.Context)) bool {
	if mr == nil || !strings.EqualFold(mr.State, "merged") || mr.MergeSHA == "" || mr.SHA == "" {
		return false
	}
	if mr.Created.IsZero() || mr.Created.Before(lane.Created) {
		return false
	}
	if !git.RefExists(ctx, repoPath, "refs/heads/"+lane.Branch) {
		return true
	}
	if !git.Ok(ctx, repoPath, "cat-file", "-e", mr.SHA+"^{commit}") && fetch != nil {
		fetch(ctx)
	}
	return git.Ok(ctx, repoPath, "merge-base", "--is-ancestor", "refs/heads/"+lane.Branch, mr.SHA)
}

// forgeMerged reports whether the forge has merged a request for the lane's branch that
// covers it: created after the lane opened (a branch name can be reused), and the branch
// holds nothing beyond the request's head. It records the merge on the lane, so the
// lane's next-up item is settled as done. Without a forge it is false.
func (f *Fold) forgeMerged(ctx context.Context, repo store.Repo, lane store.Lane) (bool, string) {
	if f.ForgeFor == nil {
		return false, ""
	}
	fg, err := f.ForgeFor(repo.Remote)
	if err != nil || fg == nil {
		return false, ""
	}
	mr, err := fg.MRForBranch(ctx, lane.Branch)
	if err != nil || !MergeCovers(ctx, repo.Path, lane, mr, func(ctx context.Context) {
		git.Run(ctx, repo.Path, "fetch", "--quiet", "origin")
	}) {
		return false, ""
	}
	// The merge is recorded even for a lane the watcher never saw (no row yet), so its
	// next-up item settles as done; a failure to record is not hidden.
	lf, err := f.Store.LaneForge(ctx, lane.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return true, "could not record the merge on the lane: " + err.Error()
	}
	lf.LaneID = lane.ID
	lf.MR, lf.MRState, lf.MRURL, lf.MergeSHA = mr.IID, mr.State, mr.URL, mr.MergeSHA
	lf.MRCreated, lf.MRUpdated = mr.Created.UTC(), mr.Updated.UTC()
	if err := f.Store.PutLaneForge(ctx, lf); err != nil {
		return true, "could not record the merge on the lane: " + err.Error()
	}
	return true, ""
}

// landedHint says, for a refusal naming lane o, that o may be finished: its merge request
// is recorded as merged, or a commit made on its branch is in its base as last fetched and
// so is the branch's tip. It fetches nothing and is "" when neither is known, so a refusal
// stays quick and says only what Shepherd can tell.
func (f *Fold) landedHint(ctx context.Context, repoPath string, o store.Lane) string {
	const next = "; it may be finished: check, then close lane %s (lane close, or lane_close) and try again"
	if lf, err := f.Store.LaneForge(ctx, o.ID); err == nil && strings.EqualFold(lf.MRState, "merged") {
		return fmt.Sprintf("; lane %s's merge request is merged"+next, o.Name, o.Name)
	}
	if !exists(repoPath) || !git.RefExists(ctx, repoPath, "refs/heads/"+o.Branch) {
		return ""
	}
	target := o.Base
	if git.RefExists(ctx, repoPath, "refs/remotes/origin/"+o.Base) {
		target = "origin/" + o.Base
	} else if !git.RefExists(ctx, repoPath, "refs/heads/"+o.Base) {
		return ""
	}
	if !git.Ok(ctx, repoPath, "merge-base", "--is-ancestor", "refs/heads/"+o.Branch, target) {
		return ""
	}
	// The branch's own work is the commits made on it, which its reflog records as
	// "commit..." entries. A tip in the base is not enough: a branch cut and never
	// committed to, or only fast-forwarded to its base (a pull, a merge of origin), is in
	// it too. One of its own commits must have reached the base. With no reflog (turned
	// off, or expired) nothing is said.
	log, err := git.Run(ctx, repoPath, "reflog", "show", "--format=%H %gs", "refs/heads/"+o.Branch)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(log, "\n") {
		sha, subject, _ := strings.Cut(strings.TrimSpace(line), " ")
		if sha == "" || !strings.HasPrefix(subject, "commit") {
			continue
		}
		if git.Ok(ctx, repoPath, "merge-base", "--is-ancestor", sha, target) {
			return fmt.Sprintf("; lane %s's own commits are already merged into %s"+next, o.Name, target, o.Name)
		}
	}
	return ""
}

// merged reports whether the lane's branch is contained in its base, fetching origin
// first when there is one. A branch that no longer exists counts as merged only if the
// worktree has nothing on it either, which Close has already checked.
func (f *Fold) merged(ctx context.Context, repo string, lane store.Lane) (bool, string) {
	base := lane.Base
	target := base
	if git.HasRemote(ctx, repo, "origin") {
		git.Run(ctx, repo, "fetch", "--quiet", "origin")
		target = "origin/" + base
	}
	if !git.RefExists(ctx, repo, "refs/heads/"+lane.Branch) {
		return true, target
	}
	return git.Ok(ctx, repo, "merge-base", "--is-ancestor", "refs/heads/"+lane.Branch, target), target
}

// Stale is a worktree that looks finished, or a lane whose worktree is gone.
type Stale struct {
	Repo   string `json:"repo"`
	Path   string `json:"path"`
	Branch string `json:"branch,omitempty"`
	Lane   string `json:"lane,omitempty"`
	Reason string `json:"reason"`
}

// GC lists stale worktrees in a workspace's repos. It changes nothing, and it uses the
// remote refs as of each repo's last fetch.
func (f *Fold) GC(ctx context.Context, workspaceID int64) ([]Stale, error) {
	repos, err := f.Store.Repos(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	var out []Stale
	for _, repo := range repos {
		lanes, err := f.Store.Lanes(ctx, repo.ID)
		if err != nil {
			return nil, err
		}
		laneAt := map[string]store.Lane{}
		for _, l := range lanes {
			laneAt[l.Worktree] = l
			if _, err := os.Stat(l.Worktree); err != nil {
				out = append(out, Stale{Repo: repo.Name, Path: l.Worktree, Branch: l.Branch, Lane: l.Name,
					Reason: "lane is open but its worktree is gone; close it with shepherd lane close --force"})
			}
		}
		wts, err := git.Worktrees(ctx, repo.Path)
		if err != nil {
			out = append(out, Stale{Repo: repo.Name, Path: repo.Path, Reason: err.Error()})
			continue
		}
		base := f.Conf().Profile(repo.Name).BaseBranch
		target := base
		if git.RefExists(ctx, repo.Path, "refs/remotes/origin/"+base) {
			target = "origin/" + base
		}
		for _, wt := range wts[1:] {
			if wt.Bare {
				continue
			}
			canon, _ := paths.Canonical(wt.Path)
			if _, ok := laneAt[canon]; ok {
				continue
			}
			s := Stale{Repo: repo.Name, Path: wt.Path, Branch: wt.Branch}
			switch {
			case !exists(wt.Path):
				s.Reason = "missing on disk (git worktree prune clears it)"
			case wt.Branch == "":
				s.Reason = "detached HEAD, no branch"
			case !git.RefExists(ctx, repo.Path, "refs/heads/"+wt.Branch):
				s.Reason = "its branch is gone"
			case wt.Branch != base && git.Ok(ctx, repo.Path, "merge-base", "--is-ancestor", "refs/heads/"+wt.Branch, target):
				s.Reason = "branch is contained in " + target + " (merged, or no new commits)"
			default:
				continue
			}
			out = append(out, s)
		}
	}
	return out, nil
}

// listFiles lists the files at a commit, repo-relative with "/" separators.
func listFiles(ctx context.Context, repo, rev string) ([]string, error) {
	out, err := git.Run(ctx, repo, "ls-tree", "-r", "-z", "--name-only", rev)
	if err != nil {
		return nil, err
	}
	return splitNUL(out), nil
}

// splitNUL splits git's -z output into names, which are then exact: without -z git
// quotes a name with unusual characters and it no longer matches a stored path or glob.
func splitNUL(out string) []string {
	var names []string
	for _, n := range strings.Split(out, "\x00") {
		if n != "" {
			names = append(names, n)
		}
	}
	return names
}

// sharedTouched returns the shared-path globs a scope claims any file of (or would, for
// a literal shared path not created yet).
func sharedTouched(shared, sc, files []string) []string {
	var out []string
	for _, sp := range shared {
		if len(scope.Overlap([]string{sp}, sc, files)) > 0 {
			out = append(out, sp)
		}
	}
	return out
}

func firstN(s []string, n int) string {
	if len(s) > n {
		return strings.Join(s[:n], ", ") + fmt.Sprintf(" and %d more", len(s)-n)
	}
	return strings.Join(s, ", ")
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func firstLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = append(lines[:n], fmt.Sprintf("... and %d more", len(lines)-n))
	}
	return strings.Join(lines, "\n")
}
