package dispatch

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/convo"
	"github.com/ubixsys/ubixshepherd/internal/crook"
	"github.com/ubixsys/ubixshepherd/internal/forge"
	"github.com/ubixsys/ubixshepherd/internal/git"
	"github.com/ubixsys/ubixshepherd/internal/redact"
	"github.com/ubixsys/ubixshepherd/internal/scope"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// ErrRefused is wrapped by errors that are the caller's to fix.
var ErrRefused = errors.New("refused")

// ErrHeld is wrapped by refusals that time lifts: the lane's run going, the machine's run
// limit, the daily budget. Shepherd tries such a run again later.
var ErrHeld = errors.New("held")

// ErrQueued is wrapped by a hold that Shepherd has written down and will carry out by
// itself: a start asked for while a restart drains the daemon. It is also ErrHeld.
var ErrQueued = errors.New("queued")

type refusal struct {
	msg  string
	held bool
	// queued: the start was kept for after the restart (see Runner.Drain).
	queued bool
	// rule is the Crook rule behind the refusal, "" for one Crook did not make.
	rule string
}

// ruleOf is the id of the Crook rule that made err, or "".
func ruleOf(err error) string {
	var r refusal
	if errors.As(err, &r) {
		return r.rule
	}
	return ""
}

func (r refusal) Error() string { return r.msg }
func (r refusal) Is(target error) bool {
	return target == ErrRefused || (r.held && target == ErrHeld) || (r.queued && target == ErrQueued)
}

func refuse(format string, a ...any) error { return refusal{msg: fmt.Sprintf(format, a...)} }

func held(format string, a ...any) error { return refusal{msg: fmt.Sprintf(format, a...), held: true} }

// noPush is where git sends the lane repo's pushes while an agent runs (see pushBlock):
// it cannot connect, so `git push` fails whatever flags the agent passes.
const noPush = "shepherd-run-blocks-push://"

// StartRequest asks for an agent to be started in a lane.
//
// By default a lane keeps its conversation: a run continues the lane's last session
// with the same agent. NewSession starts a fresh one; Continue names the run whose
// session to continue (and so the lane and agent).
type StartRequest struct {
	LaneID int64  `json:"lane_id,omitempty"`
	Agent  string `json:"agent,omitempty"`
	Model  string `json:"model,omitempty"`
	// Effort is how hard the model should think, in the agent's own words (see
	// config.ModelEntry). "" takes the repo's, then the model's, then the workspace's.
	Effort     string `json:"effort,omitempty"`
	Prompt     string `json:"prompt"`
	NewSession bool   `json:"new_session,omitempty"`
	Continue   int64  `json:"continue,omitempty"`
	// Auto marks a run Shepherd starts on its own (a fix, a routed request); the daily
	// budget holds these.
	Auto bool `json:"-"`
	// Escalate, with Continue, says the continued run's round did not close what it was
	// sent to close: when that run was cheaper than Claude on the repo's default model,
	// the start runs on Claude instead (see EscalationTarget).
	Escalate bool `json:"-"`
	// Force starts the run although the already-done check found the item's work on
	// the base branch (see LandedOnBase). A run Shepherd starts on its own never sets it.
	Force bool `json:"force,omitempty"`
	// StartedBy is the user the run is started for (store.Run.StartedBy). A start from
	// a request takes the request's user (ActingOf), whatever the body says; it is kept
	// here so a held start keeps it.
	StartedBy int64 `json:"started_by,omitempty"`
}

// Runner starts agents and watches them until they exit.
type Runner struct {
	// deliverMu makes answer delivery claim-once: see deliver.
	deliverMu sync.Mutex
	// delivered holds decisions whose continuation has started in this process, guarded
	// by deliverMu, so a failed write of the answer run cannot start a second one. It is
	// memory only: a daemon that dies between starting the continuation and recording its
	// run can start it again on the next start. Closing that window needs the run recorded
	// with the decision in the store.
	delivered map[int64]int64
	// OpenCode is what the OpenCode adapter reads from the machine; nil is a real one
	// (see openCodeHost). Tests set fakes here.
	OpenCode     *OpenCodeHost
	openCodeOnce sync.Once
	openCodeDef  *OpenCodeHost
	Store        store.Store
	// Config is the configuration until the first SetConfig; after that SetConfig's
	// wins. A daemon that reloads its configuration calls SetConfig, never assigns this.
	Config config.Config
	// Dir holds the run logs.
	Dir string
	// Standards is the directory of Shepherd's standards packs; "" means "standards"
	// next to Dir.
	Standards string
	// Exe is the shepherd binary that serves agents their worker tools; "" gives
	// agents none.
	Exe string
	// ForgeFor returns a repo's forge, for opening merge requests; tests replace it.
	ForgeFor func(remote string) (forge.Forge, error)
	// AskConversation answers a question from an adopted conversation; tests replace it.
	AskConversation func(ctx context.Context, c store.Conversation, question string) (convo.Answer, error)
	Log             *slog.Logger
	// Worker starts the agents; nil is LocalWorker, this machine.
	Worker Worker
	// ArtifactScan lists a lane's artifact candidates at a run's end; nil scans none.
	ArtifactScan ArtifactScan
	// ArtifactSnapshot copies a lane's known artifacts into Shepherd's home; the daemon
	// sets it to Fold.SnapshotKnown. A run's end calls it after recording versions, so
	// a version recorded then is copied then, not at the next sweep. Nil copies none.
	ArtifactSnapshot func(ctx context.Context, laneID int64)
	// Rescope widens an open lane's scope; the daemon sets it to Fold.Rescope, which
	// judges the overlap with other lanes. Nil turns auto-widening off.
	Rescope func(ctx context.Context, laneID int64, add, remove []string) (store.Lane, error)
	// widens caches each lane's auto-widen count (see widenCount).
	widenMu sync.Mutex
	widens  map[int64]int
	// widenStep serialises auto-widens, so two runs that end together cannot both read
	// the count under the cap and both widen.
	widenStep sync.Mutex
	// lookPath finds an agent's executable; tests replace it.
	lookPath func(string) (string, error)
	// SignIn is the agent's sign-in for a run of the tenant started for user (0 for
	// one Shepherd started on its own): what the agent's process gets, and the
	// variables it must not inherit (agentauth.Keeper.Env). Nil gives none.
	SignIn func(ctx context.Context, agent string, tenant, user int64) (set, unset []string, err error)

	mu    sync.Mutex
	procs map[int64]*proc
	// closing: Shutdown has begun. No run starts, and the runs it stops are recorded
	// as interrupted, with nothing set off by their end.
	closing bool
	// drain is set while a restart waits for the runs to end (see drain.go).
	drain *drainState
	// heldMu serialises the work of starting what was held.
	heldMu sync.Mutex
	// consumed holds the ids of held starts that began but whose row would not go.
	consumed map[int64]bool
	// outOf holds the agents out of quota, by name, until their limit lifts. It lives
	// with the daemon: a restart tries each agent again.
	outOf   map[string]outOfQuota
	wg      sync.WaitGroup
	routeMu sync.Mutex
	// said holds the ids of requests the person or the front desk routed: their runs
	// are not Shepherd's own, so the daily budget does not hold them.
	said  sync.Map
	cfg   atomic.Pointer[config.Config]
	creds atomic.Pointer[Credentials]
}

// QuotaPause is how long an agent out of quota is held when its CLI does not say when
// the limit resets.
const QuotaPause = 30 * time.Minute

// tailLines is how near the end of a failed run's output a usage limit in words must
// be to count: the CLI's last word, not something the agent was working on.
const tailLines = 20

type outOfQuota struct {
	Limit
	run int64
}

// projectContext is what the repo's project adds to its agents' standing text: the
// approved brief (never a draft) with its age, and the declared caches. It is nil for a
// repo in no project, and for a project with neither.
func (r *Runner) projectContext(ctx context.Context, cfg config.Config, repo string) (*ProjectContext, error) {
	name, ok := cfg.ProjectOf(repo)
	if !ok {
		return nil, nil
	}
	p := cfg.Project(name)
	pc := &ProjectContext{Name: name, MaxAge: p.MaxAge()}
	b, err := r.Store.ApprovedBrief(ctx, name)
	switch {
	case err == nil:
		pc.Brief, pc.Age = b.Text, b.Age(time.Now().UTC())
	case !errors.Is(err, store.ErrNotFound):
		return nil, err
	}
	for _, c := range p.Caches {
		cr, recipe, _ := c.Recipe()
		pc.Caches = append(pc.Caches, Cache{Path: c.Path, Repo: cr, Recipe: recipe, Note: c.Note})
	}
	if strings.TrimSpace(pc.Brief) == "" && len(pc.Caches) == 0 {
		return nil, nil
	}
	return pc, nil
}

// Hold is an agent held out of quota: until its limit resets, and why.
type Hold struct {
	Agent  string
	Until  time.Time
	Reason string
}

// QuotaHolds reports the agents held for quota now, by agent name. It is a copy, safe
// to read while runs start and end, and omits a hold whose time has passed.
func (r *Runner) QuotaHolds() []Hold {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	var out []Hold
	for agent, q := range r.outOf {
		if !now.Before(q.Until) {
			continue
		}
		out = append(out, Hold{Agent: agent, Until: q.Until, Reason: q.Text})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Agent < out[j].Agent })
	return out
}

// quotaHeld says why an agent cannot start for now, or "". Call it with r.mu held.
func (r *Runner) quotaHeld(agent string) string {
	q, ok := r.outOf[agent]
	if !ok {
		return ""
	}
	if !time.Now().Before(q.Until) {
		delete(r.outOf, agent)
		return ""
	}
	return fmt.Sprintf("%s is out of quota (run %d: %s); Shepherd holds %s runs until %s", agent, q.run, q.Text, agent, q.Until.Format("Jan 2 15:04"))
}

// outOfQuota records an agent out of quota until its limit lifts, and routes again then,
// for the requests it held.
func (r *Runner) outOfQuota(agent string, run int64, l Limit) time.Time {
	if now := time.Now(); !l.Until.After(now) || l.Until.After(now.Add(8*24*time.Hour)) {
		l.Until = now.Add(QuotaPause)
	}
	r.mu.Lock()
	if r.outOf == nil {
		r.outOf = map[string]outOfQuota{}
	}
	r.outOf[agent] = outOfQuota{Limit: l, run: run}
	r.mu.Unlock()
	time.AfterFunc(time.Until(l.Until)+time.Second, func() {
		r.mu.Lock()
		closing := r.closing
		r.mu.Unlock()
		if !closing {
			r.Route(context.Background())
		}
	})
	return l.Until
}

// openCodeHost is the runner's OpenCode host: OpenCode, else one made on first use so
// the version probe's answers are remembered for the runner's life.
func (r *Runner) openCodeHost() *OpenCodeHost {
	if r.OpenCode != nil {
		return r.OpenCode
	}
	r.openCodeOnce.Do(func() { r.openCodeDef = &OpenCodeHost{} })
	return r.openCodeDef
}

// SetConfig replaces the configuration, safely while runs go. Each operation (a start,
// a ship, a gate) reads the configuration once, so a reload never splits one.
func (r *Runner) SetConfig(c config.Config) { r.cfg.Store(&c) }

// Conf is the configuration for one operation: the last SetConfig's, else Config.
func (r *Runner) Conf() config.Config {
	if c := r.cfg.Load(); c != nil {
		return *c
	}
	return r.Config
}

type proc struct {
	ps      Process
	stopped bool
	// restarting: a drained restart is stopping this run; it ends interrupted, with
	// the reason restart, and is continued after the restart.
	restarting bool
	// token is the run's worker token, hidden in its output; revoke ends it.
	token  string
	revoke func()
	// done is closed when the process has ended; lastOut is when it last printed
	// (UnixNano); idle, with idled set under Runner.mu, is the limit that stopped it.
	done    chan struct{}
	lastOut atomic.Int64
	idle    time.Duration
	idled   bool
	// usage reads the tokens the agent's output reports; nil if the CLI reports none.
	usage UsageReader
	// read is the adapter's ReadFor for this run, when it has one.
	read func(string) Output
}

// Recover marks runs a previous daemon left running as interrupted. Call it once at
// start, before any new run.
func (r *Runner) Recover(ctx context.Context) error { return r.recover(ctx, nil) }

// recover is Recover, recording the reason given for each run it marks (a restart's, for
// the runs a drain's shutdown cut off).
func (r *Runner) recover(ctx context.Context, reason func(runID int64) string) error {
	runs, err := r.Store.Runs(ctx, 0, store.RunRunning, 1000)
	if err != nil {
		return err
	}
	for _, run := range runs {
		now := time.Now().UTC()
		run.State, run.Ended, run.Error = store.RunInterrupted, &now, "the daemon stopped while this run was going"
		if reason != nil {
			run.Reason = reason(run.ID)
		}
		if err := r.Store.UpdateRun(ctx, run); err != nil {
			return err
		}
		r.diagnose(ctx, run, store.Diagnosis{Kind: store.DiagInterrupted, Log: run.Log, Evidence: tailFile(run.Log),
			Summary: "the daemon stopped, or crashed, while this run was going"})
	}
	return nil
}

// Start starts an agent in a lane and returns at once; the run is watched in the
// background and recorded when it exits.
//
// While a restart drains the daemon a start the person asked for is queued, not
// refused: the error wraps ErrQueued (and ErrHeld), and the run starts after the
// restart.
func (r *Runner) Start(ctx context.Context, req StartRequest) (store.Run, error) {
	return r.start(ctx, req, false)
}

// start is Start; fromQueue says the start is one that was held, so a hold for the
// drain is only a hold and is not queued a second time.
func (r *Runner) start(ctx context.Context, req StartRequest, fromQueue bool) (store.Run, error) {
	if a, ok := ActingOf(ctx); ok {
		req.StartedBy = a.User
	}
	if req.Escalate && req.Continue != 0 {
		var why string
		if req, why = r.escalate(ctx, req); why != "" {
			r.Log.Info("follow-up not escalated", "run", req.Continue, "why", why)
		}
	}
	asked := req
	cfg := r.Conf()
	var parent store.Run
	// inherited is the model a continued run carries from its parent: unlike one asked
	// for, the policy falls back from it when it is no longer permitted.
	var inherited string
	if req.Continue != 0 {
		p, err := r.Store.Run(ctx, req.Continue)
		if err != nil {
			return store.Run{}, err
		}
		switch {
		case p.State == store.RunRunning:
			if req.Auto || fromQueue {
				return store.Run{}, refuse("run %d is still going; wait for it, or stop it first", p.ID)
			}
			// A follow-up to a run still going waits for it: ask for the lane's next
			// start with the same agent, which continues its latest session when the
			// run has ended (the running run is the lane's latest).
			// An agent asked for stays; only an empty one takes the running run's.
			req.Continue, req.LaneID = 0, p.LaneID
			if req.Agent == "" {
				req.Agent = p.Agent
			}
			asked = req
		case p.Session == "":
			return store.Run{}, refuse("run %d has no session to continue (it started before Shepherd kept sessions, or its agent never reported one)", p.ID)
		case req.Agent != "" && req.Agent != p.Agent:
			return store.Run{}, refuse("run %d was %s; a session continues with the same agent", p.ID, p.Agent)
		}
		parent, req.LaneID, req.Agent = p, p.LaneID, p.Agent
		if req.Model == "" {
			inherited = p.Model
		}
	}
	ad, err := adapterFor(req.Agent, r.openCodeHost())
	if err != nil {
		return store.Run{}, refuse("%v", err)
	}
	look := r.lookPath
	if look == nil {
		look = exec.LookPath
	}
	bin, err := look(ad.Bin)
	if err != nil {
		return store.Run{}, refuse("%s is not installed on this machine (%s not found on the daemon's PATH)", ad.Name, ad.Bin)
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return store.Run{}, refuse("a run needs a task")
	}
	lane, err := r.Store.Lane(ctx, req.LaneID)
	if err != nil {
		return store.Run{}, err
	}
	// Everything the start writes (its feed items, a held start) is the lane's tenant's.
	ctx = r.inLaneTenant(ctx, lane.ID)
	if lane.State != store.LaneOpen {
		return store.Run{}, refuse("lane %s is %s", lane.Name, lane.State)
	}
	if _, err := os.Stat(lane.Worktree); err != nil {
		return store.Run{}, refuse("lane %s's worktree is gone: %s", lane.Name, lane.Worktree)
	}
	repo, err := r.Store.Repo(ctx, lane.RepoID)
	if err != nil {
		return store.Run{}, err
	}
	if !req.Force && req.Continue == 0 && !fromQueue {
		if why := r.landedOnBase(ctx, lane, repo); why != "" {
			r.feed(ctx, store.FeedPlan, lane.ID, "run not started in lane %s: %s", lane.Name, why)
			return store.Run{}, refuse("%s; to start anyway, set force in the run request (the HTTP API; the CLI has no flag for it yet)", why)
		}
	}
	if prof := cfg.Profile(repo.Name); !prof.AgentAllowed(ad.Name) {
		return store.Run{}, refuse("repo %s allows only %s; %s is not on its agents list", repo.Name, strings.Join(prof.Agents, ", "), ad.Name)
	}
	// The model: the one asked for, else the continued run's, else the repo's
	// agent.model for this agent, else models.<agent>.default, else the agent's own
	// default. The policy refuses a model it does not permit, naming the rule. A run
	// Shepherd starts on its own (a fix, a follow) never fails on a model that is no
	// longer permitted: it falls back like an inherited one.
	pol := cfg.ModelPolicy(repo.Name, ad.Name)
	if req.Auto && req.Model != "" {
		inherited, req.Model = req.Model, ""
	}
	model, notes, err := pol.Resolve(req.Model, inherited)
	if err != nil {
		return store.Run{}, refuse("%v", err)
	}
	req.Model = model
	var note []string
	if notes != "" {
		note = append(note, notes)
	}
	effort, enote, err := pol.ResolveEffort(model, req.Effort)
	if err != nil {
		return store.Run{}, refuse("%v", err)
	}
	if enote != "" {
		note = append(note, enote)
	}
	if effort != "" {
		switch {
		case ad.Effort == EffortNone:
			effort = ""
			if req.Effort != "" {
				note = append(note, fmt.Sprintf("effort %s not applied: %s has no effort setting", req.Effort, ad.Name))
			}
		case ad.Effort == EffortCatalogued:
			if _, ok := pol.Entry(model); !ok {
				effort = ""
				if req.Effort != "" {
					note = append(note, fmt.Sprintf("effort %s not applied: %s takes it only for a model listed with efforts in models.%s.catalogue", req.Effort, ad.Name, ad.Name))
				}
			}
		}
	}
	for _, n := range note {
		r.Log.Info("run policy", "repo", repo.Name, "agent", ad.Name, "note", n)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.drain != nil {
		return store.Run{}, r.holdForRestart(ctx, asked, lane, fromQueue)
	}
	if r.closing {
		return store.Run{}, held("the daemon is stopping; start the run when it is back")
	}
	if why := r.quotaHeld(ad.Name); why != "" {
		return store.Run{}, held("%s", why)
	}
	if r.procs == nil {
		r.procs = map[int64]*proc{}
	}
	running, err := r.Store.Runs(ctx, 0, store.RunRunning, 1000)
	if err != nil {
		return store.Run{}, err
	}
	for _, other := range running {
		if other.LaneID == lane.ID {
			if req.Auto || fromQueue {
				return store.Run{}, held("run %d (%s) is already going in lane %s; one agent per lane", other.ID, other.Agent, lane.Name)
			}
			return store.Run{}, r.queueFollowUp(ctx, asked, lane, other.ID)
		}
	}
	// A start asked for while follow-ups wait in this lane goes behind them, so the
	// queue stays first in, first out.
	if !fromQueue {
		if n, err := r.queuedIn(ctx, lane.ID); err != nil {
			return store.Run{}, err
		} else if n > 0 {
			if req.Auto {
				return store.Run{}, held("follow-ups are queued in lane %s; they go first", lane.Name)
			}
			return store.Run{}, r.queueFollowUp(ctx, asked, lane, 0)
		}
	}
	// A model at its cap in daemon.model_limits holds the start: the person's queues
	// (first in, first out with the other queued starts), one Shepherd starts on its own
	// waits to be tried again.
	// A start from a person also queues while others wait for the model, even with a
	// slot free, so the oldest goes first.
	if limit, full := modelAtLimit(cfg, req.Model, running); limit > 0 {
		waiting := false
		if !full && !req.Auto && !fromQueue {
			if waiting, err = r.queuedOnModel(ctx, req.Model); err != nil {
				return store.Run{}, err
			}
		}
		if full || waiting {
			if req.Auto || fromQueue {
				return store.Run{}, held("model %s is at its limit of %d runs at once", req.Model, limit)
			}
			return store.Run{}, r.queueForModel(ctx, asked, lane, req.Model, limit)
		}
	}
	// The budget and the caps are Crook's limits. The budget is read only for a run
	// Shepherd starts on its own, and the repo's count only when it can matter.
	facts := crook.Facts{Runs: &crook.RunCounts{Running: len(running), Max: cfg.Daemon.MaxRuns, Repo: repo.Name}}
	actor := crook.ActorPerson
	if req.Auto {
		actor = crook.ActorDaemon
		facts.Budget, facts.BudgetDaily = r.budgetHold(ctx, cfg, "")
	}
	if max := cfg.Profile(repo.Name).MaxRuns; max > 0 && facts.Budget == "" {
		facts.Runs.RepoMax = max
		for _, other := range running {
			ol, err := r.Store.Lane(ctx, other.LaneID)
			if err != nil {
				return store.Run{}, err
			}
			if ol.RepoID == repo.ID {
				facts.Runs.InRepo++
			}
		}
	}
	startReq := crook.Request{Action: crook.ActionRunStart, Actor: actor, Facts: facts}
	v := crook.Decide(ctx, startReq)
	// A held start the queue retries is logged when it is first held, not on every retry.
	if !(fromQueue && v.Kind == crook.Hold) {
		crook.Record(ctx, startReq, v)
	}
	if !v.OK() {
		return store.Run{}, refusal{msg: v.Reason, held: true, rule: v.Rule}
	}

	// The lane's conversation: continue its last session with this agent unless asked
	// for a new one.
	if parent.ID == 0 && !req.NewSession {
		prev, err := r.Store.Runs(ctx, lane.ID, "", 50)
		if err != nil {
			return store.Run{}, err
		}
		for _, p := range prev {
			if p.Agent == ad.Name && p.Session != "" {
				parent = p
				break
			}
		}
	}
	session, resume := parent.Session, parent.ID != 0
	if !resume {
		if session, err = ad.NewSession(ctx, bin, lane.Worktree); err != nil {
			return store.Run{}, err
		}
	}

	startSHA, err := git.Run(ctx, lane.Worktree, "rev-parse", "HEAD")
	if err != nil {
		return store.Run{}, err
	}
	run, err := r.Store.CreateRun(ctx, store.Run{
		LaneID: lane.ID, Agent: ad.Name, Model: req.Model, Prompt: req.Prompt,
		Session: session, Parent: parent.ID, StartedBy: req.StartedBy,
		State: store.RunRunning, StartSHA: startSHA, Log: "pending",
	})
	if err != nil {
		return run, err
	}
	if err := os.MkdirAll(r.Dir, 0o700); err != nil {
		return run, r.fail(ctx, run, err)
	}
	run.Log = filepath.Join(r.Dir, fmt.Sprintf("%d.log", run.ID))
	logf, err := os.OpenFile(run.Log, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return run, r.fail(ctx, run, err)
	}

	prof := cfg.Profile(repo.Name)
	gate := prof.Gate
	may := powers(prof, repo.Remote)
	// A new session gets the full brief; a continuing one already has it.
	prompt := req.Prompt
	worker := ""
	if r.Exe != "" && ad.WorkerReady() {
		worker = r.Exe
	}
	if !resume {
		pc, err := r.projectContext(ctx, cfg, repo.Name)
		if err != nil {
			logf.Close()
			return run, r.fail(ctx, run, err)
		}
		// In a project the layers are the workspace's, the project's, then the repo's own;
		// otherwise the profile's brief is the repo's rules, as before.
		repoRules, workspace := prof.Brief, ""
		if pc != nil {
			workspace, repoRules = cfg.Defaults.Brief, cfg.Repos[repo.Name].Brief
		}
		// An adapter whose note differs by the run's model (NoteFor) contributes the
		// run's own note; "" keeps Note.
		adapterNote := ad.Note
		if ad.NoteFor != nil {
			if n := ad.NoteFor(Opts{Model: req.Model}); n != "" {
				adapterNote = n
			}
		}
		note := Standing(adapterNote, workspace, pc, repoRules)
		if sn := StillNeeded(r.itemOfLane(ctx, lane.ID), lane.Base); sn != "" {
			note = strings.TrimSpace(note + "\n" + sn)
		}
		// A lane Shepherd starts on its own (a follow) has no one to approve a plan.
		may.PlanFirst = !req.Auto && prof.Autonomy.PlanFirst != nil && *prof.Autonomy.PlanFirst
		prompt = Brief(req.Prompt, lane.Name, repo.Name, lane.Branch, lane.Base, lane.Worktree, lane.Scope, gate, may, worker != "", note, r.standardsDigest(ctx, prof, lane))
	}
	agentPushes := may.Push == config.Agent
	opts := Opts{Model: req.Model, Effort: effort, Gate: gate, Worktree: lane.Worktree,
		Session: session, Resume: resume, Worker: worker,
		Mode: prof.Agent.PermissionMode, Push: agentPushes, Merge: may.Merge,
		OpenCode: r.openCodeHost(), OpenCodeAllow: prof.Agent.OpenCode.Allow}
	if f, err := r.Store.LaneForge(ctx, lane.ID); err == nil && f.MRState != "merged" && f.MRState != "closed" {
		opts.MR = f.MR
	}
	if ad.Name == "opencode" {
		// The run's own brief counts only when a person started it: a run Shepherd starts
		// on its own (a routed request, a fix) carries text another agent wrote.
		texts := []string{prof.Brief}
		if !req.Auto {
			texts = append(texts, req.Prompt)
		}
		opts.ReadPaths = openCodeReadPaths(lane.Worktree, texts...)
	}
	// The prompt, then end of input: headless, and off the command line (see Adapter).
	launch := Launch{RunID: run.ID, Bin: bin, Args: ad.Args(opts), Dir: lane.Worktree, Stdin: prompt}
	creds, token, revoke, err := r.grant(ctx, run.ID, lane.Worktree)
	if err != nil {
		logf.Close()
		return run, r.fail(ctx, run, err)
	}
	// The agent's tools reach the daemon with the run's own token, never the operator's:
	// drop one inherited from whoever started the daemon. Drop the client name too: a
	// daemon started from the front desk's tools would otherwise pass "desk" on, and
	// the lanes an agent opened would be recorded as the desk's.
	launch.Unset = []string{EnvToken, EnvURL, EnvRun, EnvClient, "SHEPHERD_LANE"}
	launch.Env = append([]string{"GIT_TERMINAL_PROMPT=0", "SHEPHERD_LANE=" + lane.Name}, creds...)
	if ad.Env != nil {
		launch.Env = append(launch.Env, ad.Env(opts)...)
	}
	if !agentPushes {
		launch.Env = append(launch.Env, pushBlock(ctx, lane.Worktree)...)
	}
	// The agent's sign-in, when Shepherd keeps one for the run's user or its tenant: to
	// this process alone.
	if set, unset := r.signIn(ctx, ad.Name, lane.ID, req.StartedBy); len(set) > 0 {
		launch.Unset = append(launch.Unset, unset...)
		launch.Env = append(launch.Env, set...)
	}

	how := "new session"
	if resume {
		how = fmt.Sprintf("continues run %d", parent.ID)
	}
	fmt.Fprintf(logf, "# shepherd run %d: %s in lane %s (%s), %s, started %s\n# task: %s\n",
		run.ID, ad.Name, lane.Name, repo.Name, how, time.Now().Format(time.RFC3339), redact.String(firstLine(req.Prompt)))
	if req.Model != "" || effort != "" {
		fmt.Fprintf(logf, "# model: %s, effort: %s\n", orDefault(req.Model), orDefault(effort))
	}
	for _, n := range note {
		fmt.Fprintf(logf, "# policy: %s\n", n)
	}
	fmt.Fprintln(logf)
	ps, err := r.worker().Start(ctx, launch)
	if err != nil {
		revoke()
		logf.Close()
		return run, r.fail(ctx, run, err)
	}
	run.PID = ps.Pid()
	run.CostEstimated = ad.EstimatesCost != nil && ad.EstimatesCost(opts)
	if err := r.Store.UpdateRun(ctx, run); err != nil {
		r.Log.Error("record run pid", "run", run.ID, "err", err)
	}
	p := &proc{ps: ps, token: token, revoke: revoke, done: make(chan struct{})}
	p.lastOut.Store(time.Now().UnixNano())
	r.procs[run.ID] = p
	r.wg.Add(1)
	if ad.Idle != nil {
		p.idle = ad.Idle(opts)
	}
	if ad.Usage != nil {
		p.usage = ad.Usage(opts)
	}
	if ad.ReadFor != nil {
		p.read = ad.ReadFor(opts)
	}
	go r.watch(run, ad, lane, p, ps.Output(), logf)
	if p.idle > 0 {
		go r.idleWatch(run.ID, p)
	}
	r.Log.Info("run started", "run", run.ID, "agent", ad.Name, "lane", lane.Name, "pid", run.PID)
	verb := "started"
	if resume {
		verb = "continues"
	}
	r.feed(ctx, store.FeedRunStarted, run.ID, "run %d: %s %s in lane %s: %s", run.ID, ad.Name, verb, lane.Name, clip(req.Prompt, 120))
	return run, nil
}

// signIn is what an agent's process gets for its sign-in on a run in the lane started for
// user: none without a SignIn, or when it cannot be read (logged).
func (r *Runner) signIn(ctx context.Context, agent string, lane, user int64) (set, unset []string) {
	if r.SignIn == nil {
		return nil, nil
	}
	tenant, err := r.Store.TenantOf(ctx, "lanes", lane)
	if err == nil {
		set, unset, err = r.SignIn(ctx, agent, tenant, user)
	}
	if err != nil {
		r.Log.Warn("read the agent's sign-in", "agent", agent, "lane", lane, "err", redact.String(err.Error()))
		return nil, nil
	}
	return set, unset
}

// powers reads what a repo's profile lets its agents do. Arming a merge is a GitLab
// command, so it is given only on GitLab.
func powers(prof config.Profile, remote string) Powers {
	gitlab := false
	if f, err := forge.For(remote); err == nil {
		gitlab = f.Name() == "gitlab"
	}
	// A probe of what the repo lets agents do, run at every start: Decide, not Check.
	merge := crook.Decide(context.Background(), crook.Request{Action: crook.ActionMergeArm, Actor: crook.ActorWorker,
		Facts: crook.Facts{Merge: prof.Autonomy.Merge, GitLab: gitlab}})
	return Powers{Push: prof.Autonomy.Push, Merge: merge.OK(), GitLab: gitlab, Forbid: prof.Forbid}
}

// watch copies the agent's output to the log line by line, redacted, then records the
// outcome when the agent exits.
func (r *Runner) watch(run store.Run, ad Adapter, lane store.Lane, p *proc, out io.Reader, file *os.File) {
	defer r.wg.Done()
	// Everything the run writes from here (its gate notes while it runs, then its end's
	// feed items, spend and usage) is its lane's tenant's.
	ctx := r.inLaneTenant(context.Background(), lane.ID)
	logf := NewStampWriter(file, nil) // each line the run writes from here on starts with its time
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	var limit Limit
	lines, limitAt := 0, 0
	signedOut := false // the CLI said it is not signed in
	flagged := false   // the run showed a hook bypass, flagged once
	var ring []string  // the end of what the agent printed, to diagnose a bad end from
	for sc.Scan() {
		line := sc.Text()
		p.lastOut.Store(time.Now().UnixNano())
		lines++
		if ad.Limit != nil {
			if l, ok := ad.Limit(line); ok {
				limit, limitAt = l, lines
			}
		}
		if ad.SignedOut != nil && !signedOut && ad.SignedOut(line) {
			signedOut = true
		}
		// The latest id an agent reports wins, in case resuming ever moves a session.
		if id := ad.SessionIn(line); id != "" {
			run.Session = id
		}
		if p.usage != nil {
			p.usage.Feed(line)
		}
		out := Output{Show: line}
		if p.read != nil {
			out = p.read(line)
		} else if ad.Read != nil {
			out = ad.Read(line)
		}
		switch {
		case !ad.SessionCost:
			run.CostUSD += out.USD
			run.Credits += out.Credits
		case out.USD > 0 || out.Credits > 0:
			run.CostUSD, run.Credits = out.USD, out.Credits // the session's latest total
		}
		if out.Show != "" {
			if !flagged && BypassesHooks(out.Show) {
				flagged = true
				r.feed(ctx, store.FeedGate, run.ID, "run %d: %s tried to skip git hooks (%s). The push guard is not a boundary: check the lane's branch before approving.", run.ID, lane.Name, clip(strings.TrimSpace(scrub(out.Show, p.token)), 120))
			}
			shown := scrub(out.Show, p.token)
			fmt.Fprintln(logf, shown)
			if ring = append(ring, shown); len(ring) > ringLines {
				ring = ring[1:]
			}
		}
	}
	err := p.ps.Wait()
	close(p.done)
	// The agent is gone: so is what it could call the daemon with.
	p.revoke()

	now := time.Now().UTC()
	run.Ended = &now
	why := "" // set when Shepherd, not the agent's exit code, made the run fail
	noChange := false
	unfinished := ""
	procErr := ""
	code := p.ps.ExitCode()
	run.ExitCode = &code
	r.mu.Lock()
	stopped, closing, idled, restarting := p.stopped, r.closing, p.idled, p.restarting
	delete(r.procs, run.ID)
	r.mu.Unlock()
	switch {
	case restarting:
		// Stopped on purpose for a restart: the next start continues it.
		run.State, run.Reason, run.Error = store.RunInterrupted, store.ReasonRestart, "stopped for a restart of Shepherd"
	case stopped:
		run.State = store.RunStopped
	case idled:
		why = fmt.Sprintf("hung: printed nothing for %s, so Shepherd stopped it", p.idle)
		run.State, run.Error = store.RunFailed, why
	case err == nil && code == 0:
		run.State = store.RunSucceeded
	case closing:
		// Cut short by Shutdown: not the agent's failure.
		run.State, run.Error = store.RunInterrupted, "the daemon stopped while this run was going"
	default:
		run.State = store.RunFailed
		if err != nil {
			run.Error = redact.String(err.Error())
			procErr = run.Error
		}
	}
	// Out of quota: the CLI said so as the run failed, so the agent waits out its limit
	// instead of failing every run Shepherd starts in the meantime.
	var quotaUntil time.Time
	if run.State == store.RunFailed && limit.Text != "" && (limit.Sure || lines-limitAt < tailLines) {
		quotaUntil = r.outOfQuota(ad.Name, run.ID, limit)
		run.Error = redact.String("out of quota: " + limit.Text)
	}
	if end, err := git.Run(ctx, lane.Worktree, "rev-parse", "HEAD"); err == nil {
		run.EndSHA = end
		if n, err := git.Run(ctx, lane.Worktree, "rev-list", "--count", run.StartSHA+".."+end); err == nil {
			fmt.Sscan(n, &run.Commits)
		}
		if files, err := git.Run(ctx, lane.Worktree, "diff", "--name-only", "--no-renames", run.StartSHA, end); err == nil {
			for _, f := range strings.Split(files, "\n") {
				if f != "" && !scope.Any(lane.Scope, f) {
					run.Outside = append(run.Outside, f)
				}
			}
		}
	}
	// An exit 0 that did not finish is incomplete (RUN-019): continued once in its
	// session, and failed if the continuation ends the same way.
	var nudge string
	if run.State == store.RunSucceeded {
		if nudge = r.notFinished(ctx, run, lane, ad); nudge != "" {
			noChange = !r.hasChanges(ctx, lane)
			switch {
			case r.afterIncomplete(ctx, run):
				why = "ended twice without finishing"
				nudge = ""
			case run.Session == "":
				why = "ended without finishing, and its run has no session to continue"
				nudge = ""
			default:
				why = continuedNote
			}
			run.State, run.Error = store.RunFailed, why
			unfinished = why
		}
	}
	if ad.SessionCost {
		r.sessionCost(ctx, &run)
	}
	r.Spend(ctx, store.Spend{Source: run.Agent, Ref: run.ID, USD: run.CostUSD, Credits: run.Credits})
	use := r.recordUsage(ctx, run, p)
	fmt.Fprintln(logf)
	end := fmt.Sprintf("# shepherd: run %d %s (exit %d) with %d commit(s)", run.ID, run.State, code, run.Commits)
	if run.CostUSD > 0 {
		est := ""
		if run.CostEstimated {
			est = " (estimate)"
		}
		end += fmt.Sprintf(", $%.2f%s", run.CostUSD, est)
	}
	if run.Credits > 0 {
		end += fmt.Sprintf(", %.2f credits", run.Credits)
	}
	if len(run.Outside) > 0 {
		end += fmt.Sprintf("; outside the scope: %s", strings.Join(run.Outside, ", "))
	}
	logf.Note(end)
	if use.Measured() {
		logf.Note("# shepherd: usage: " + use.Line())
	}
	if why != "" {
		logf.Note("# shepherd: " + why)
	}
	logf.Flush()
	file.Close()
	if err := r.Store.UpdateRun(ctx, run); err != nil {
		r.Log.Error("record run outcome", "run", run.ID, "err", err)
	}
	var diag store.Diagnosis
	if d, ok := classifyEnd(endInfo{Run: run, Agent: ad.Name, Stopped: stopped, Idled: idled && !stopped, Closing: run.State == store.RunInterrupted,
		Idle: p.idle, Err: procErr, NoChange: noChange, Unfinished: unfinished, Limit: limit, QuotaUntil: quotaUntil, SignedOut: signedOut, Tail: strings.Join(ring, "\n")}); ok {
		diag = r.diagnose(ctx, run, d)
	}
	r.Log.Info("run ended", "run", run.ID, "state", run.State, "exit", code, "commits", run.Commits, "outside", len(run.Outside))
	ended := fmt.Sprintf("run %d: %s in lane %s %s, %d commit(s)", run.ID, run.Agent, lane.Name, run.State, run.Commits)
	if len(run.Outside) > 0 {
		ended += ", outside its scope: " + strings.Join(run.Outside, ", ")
	}
	if run.Commits > 0 {
		r.feed(ctx, store.FeedCommit, run.ID, "run %d: %d commit(s) in lane %s, latest: %s", run.ID, run.Commits, lane.Name, clip(latestSubject(ctx, lane.Worktree), 100))
	}
	r.recordRunArtifacts(ctx, run, lane)
	if r.ArtifactSnapshot != nil && lane.Worktree != "" {
		r.ArtifactSnapshot(ctx, lane.ID)
	}
	switch {
	case diag.Summary != "" && run.State != store.RunSucceeded:
		ended += ": " + diag.Summary
	case why != "":
		ended += ": " + why
	}
	r.feed(ctx, outcomeKind(run.State), run.ID, "%s", ended)
	if !quotaUntil.IsZero() {
		r.feed(ctx, store.FeedRunQuota, run.ID, "run %d: %s is out of quota (%s); Shepherd holds %s runs until %s",
			run.ID, run.Agent, clip(limit.Text, 160), run.Agent, quotaUntil.Format("Jan 2 15:04"))
	}
	if restarting {
		// The restart is under way: nothing is routed or pushed now, and the next start
		// continues this run.
		return
	}
	if closing {
		// The daemon is stopping: answers and requests wait for its next start, and a
		// push (after a gate run of up to GateTimeout) is the person's or the next run's.
		return
	}
	if nudge != "" {
		if r.continueIncomplete(ctx, run, nudge) {
			return
		}
	}
	if r.autoWidenOutside(ctx, run, lane) {
		return
	}
	r.deliverAnswers(ctx, run.ID)
	r.Route(ctx)
	r.ship(ctx, run, lane)
}

// recordUsage stores the tokens and context the run's output reported, with the run's
// own cost. A CLI that reports no tokens still leaves a record, so the run is counted.
func (r *Runner) recordUsage(ctx context.Context, run store.Run, p *proc) store.Usage {
	var u store.Usage
	if p.usage != nil {
		u = p.usage.Usage()
	}
	u.Day, u.Kind, u.RunID, u.Agent = Today(), store.UsageRun, run.ID, run.Agent
	if u.Model == "" {
		u.Model = run.Model
	}
	u.CostUSD, u.Credits, u.CostEstimated = run.CostUSD, run.Credits, run.CostEstimated
	if err := store.RowStore(ctx, r.Store, "runs", u.RunID).AddUsage(ctx, u); err != nil {
		r.Log.Error("record run usage", "run", run.ID, "err", err)
	}
	return u
}

// Answer records a person's answer to a decision and carries it back into the asking
// agent's session: at once if the agent has ended its turn, or when its run ends.
func (r *Runner) Answer(ctx context.Context, id int64, answer string) (store.Decision, error) {
	return r.AnswerThen(ctx, id, answer, nil)
}

// AnswerThen is Answer with a step that runs once the answer is recorded and before it is
// delivered, so what the answer changes (a widened scope) is in place when the agent acts.
func (r *Runner) AnswerThen(ctx context.Context, id int64, answer string, before func(store.Decision)) (store.Decision, error) {
	if strings.TrimSpace(answer) == "" {
		return store.Decision{}, refuse("an answer cannot be empty")
	}
	d, err := r.Store.AnswerDecision(ctx, id, answer)
	if errors.Is(err, store.ErrConflict) {
		return d, refuse("%v", err)
	}
	if err != nil {
		return d, err
	}
	if before != nil {
		before(d)
	}
	return r.deliver(ctx, d)
}

func (r *Runner) deliverAnswers(ctx context.Context, runID int64) {
	ended, err := r.Store.Run(ctx, runID)
	if err != nil {
		r.Log.Error("load ended run", "run", runID, "err", err)
		return
	}
	answered, err := r.Store.Decisions(ctx, store.DecisionAnswered)
	if err != nil {
		r.Log.Error("load answered decisions", "err", err)
		return
	}
	for _, d := range answered {
		if d.AnswerRun != 0 {
			continue
		}
		if d.RunID != runID {
			// An answer to a superseded run waits on the lane's latest run.
			if asker, err := r.Store.Run(ctx, d.RunID); err != nil || asker.LaneID != ended.LaneID {
				continue
			}
		}
		if _, err := r.deliver(ctx, d); err != nil {
			r.Log.Error("deliver answer", "decision", d.ID, "err", err)
		}
	}
}

// deliver carries the answer into the lane's conversation. The target is the asking
// run's session while that run is the lane's latest; once a later run has superseded
// it, the answer goes to the latest run's session instead, so the old conversation is
// not revived. It is held while that run is going, and only recorded (and said so in
// the feed) when the lane is closed or has no session to continue.
func (r *Runner) deliver(ctx context.Context, d store.Decision) (store.Decision, error) {
	// Answer and the end-of-run sweep can reach the same decision together. Deliveries
	// are serialized and the decision is re-read under the lock, so whichever comes
	// second sees the answer's run already recorded and does nothing.
	r.deliverMu.Lock()
	defer r.deliverMu.Unlock()
	if cur, err := r.Store.Decision(ctx, d.ID); err != nil {
		return d, err
	} else if cur.AnswerRun != 0 {
		return cur, nil
	}
	if run, ok := r.delivered[d.ID]; ok {
		// Started earlier, but recording it failed: retry the record, never the start.
		if err := r.Store.SetDecisionRun(ctx, d.ID, run); err != nil {
			return d, err
		}
		delete(r.delivered, d.ID)
		d.AnswerRun = run
		return d, nil
	}
	asker, err := r.Store.Run(ctx, d.RunID)
	if err != nil {
		return d, err
	}
	target := asker
	if latest, err := r.Store.Runs(ctx, asker.LaneID, "", 1); err != nil {
		return d, err
	} else if len(latest) > 0 {
		target = latest[0]
	}
	if target.State == store.RunRunning {
		r.Log.Info("answer held until the run ends", "decision", d.ID, "run", target.ID)
		return d, nil
	}
	lane, err := r.Store.Lane(ctx, asker.LaneID)
	if err != nil {
		return d, err
	}
	if lane.State != store.LaneOpen {
		r.Log.Info("answer recorded; the lane is not open", "decision", d.ID, "lane", lane.Name)
		r.feed(ctx, store.FeedDecisionAnswer, d.ID, "decision %d answered and recorded; lane %s is %s, so nothing was started", d.ID, lane.Name, lane.State)
		return d, nil
	}
	if target.Session == "" {
		r.Log.Info("answer recorded; no session to continue", "decision", d.ID, "run", target.ID)
		r.feed(ctx, store.FeedDecisionAnswer, d.ID, "decision %d answered and recorded; run %d has no session to continue, so nothing was started", d.ID, target.ID)
		return d, nil
	}
	prompt := fmt.Sprintf("The person answered your question (decision %d): %q\nAnswer: %s\nContinue the work with that.", d.ID, d.Question, d.Answer)
	where := fmt.Sprintf("the agent carries on as run %%d")
	if target.ID != asker.ID {
		prompt = fmt.Sprintf("Run %d asked a question (decision %d) that the person has now answered: %q\nAnswer: %s\nThat run has since been superseded, so this reaches you instead. Take the answer into account if it still applies to your work, and carry on.", asker.ID, d.ID, d.Question, d.Answer)
		where = fmt.Sprintf("run %d was superseded by run %d; the answer goes to run %d's session as run %%d", asker.ID, target.ID, target.ID)
	}
	next, err := r.Start(ctx, StartRequest{Continue: target.ID, Prompt: prompt})
	if err != nil {
		return d, fmt.Errorf("answer recorded, but continuing run %d failed: %w", target.ID, err)
	}
	if r.delivered == nil {
		r.delivered = map[int64]int64{}
	}
	r.delivered[d.ID] = next.ID
	if err := r.Store.SetDecisionRun(ctx, d.ID, next.ID); err != nil {
		// The run is going: say so, so the person does not answer again. The record is
		// retried the next time answers are delivered.
		r.Log.Error("record answer run", "decision", d.ID, "run", next.ID, "err", err)
		return d, fmt.Errorf("answer delivered as run %d, but recording it failed; it will be recorded on the next delivery, so do not answer again: %w", next.ID, err)
	}
	delete(r.delivered, d.ID)
	d.AnswerRun = next.ID
	r.Log.Info("answer delivered", "decision", d.ID, "run", next.ID, "asker", asker.ID, "target", target.ID)
	r.feed(ctx, store.FeedDecisionAnswer, d.ID, "decision %d answered; "+where, d.ID, next.ID)
	return d, nil
}

// Ask records a question an agent holds for a person.
func (r *Runner) Ask(ctx context.Context, d store.Decision) (store.Decision, error) {
	if strings.TrimSpace(d.Question) == "" {
		return d, refuse("a question cannot be empty")
	}
	if _, err := r.Store.Run(ctx, d.RunID); err != nil {
		return d, err
	}
	d, err := r.Store.CreateDecision(ctx, d)
	if err == nil {
		r.Log.Info("decision held for the person", "decision", d.ID, "run", d.RunID)
		text := fmt.Sprintf("decision %d from %s: %s", d.ID, r.who(ctx, d.RunID), d.Question)
		for i, o := range d.Options {
			text += fmt.Sprintf("  [%d] %s", i+1, o)
		}
		if d.Recommendation != "" {
			text += "  (recommends: " + clip(d.Recommendation, 120) + ")"
		}
		r.feed(ctx, store.FeedDecision, d.ID, "%s", text)
		r.autoWidenDecision(ctx, d)
	}
	return d, err
}

// EventReport is an agent's report; its status is progress, done or blocked.
const EventReport = "report"

var reportStatus = map[string]bool{"progress": true, "done": true, "blocked": true}

// Record stores something an agent told Shepherd.
func (r *Runner) Record(ctx context.Context, e store.Event) (store.Event, error) {
	switch {
	case e.Kind == EventReport && !reportStatus[e.Status]:
		return e, refuse("report status %q: want progress, done or blocked", e.Status)
	case e.Kind != EventReport:
		return e, refuse("event kind %q", e.Kind)
	case strings.TrimSpace(e.Text) == "":
		return e, refuse("say something")
	}
	if _, err := r.Store.Run(ctx, e.RunID); err != nil {
		return e, err
	}
	e.Text = redact.String(e.Text)
	e, err := r.Store.AddEvent(ctx, e)
	if err == nil {
		r.Log.Info("agent "+e.Kind, "run", e.RunID, "status", e.Status)
		r.feed(ctx, store.FeedReport, e.RunID, "%s reports %s: %s", r.who(ctx, e.RunID), e.Status, clip(e.Text, 200))
		r.claimedDone(ctx, e)
	}
	return e, err
}

// Stop asks a running agent to stop, and kills it if it has not after a grace period. It
// is the person's stop: the run ends stopped and is not continued after a restart, even
// if a drain had already marked it.
func (r *Runner) Stop(ctx context.Context, id int64) error {
	return r.stop(id, false)
}

// StopForRestart is the stop the front desk makes to hurry a drain along. While a drain is
// under way the run ends interrupted with the reason restart, so the next start
// continues it, as for the drain's own cut-off. A run the person already stopped stays
// theirs, and with no drain under way this is the person's stop.
func (r *Runner) StopForRestart(ctx context.Context, id int64) error {
	return r.stop(id, true)
}

func (r *Runner) stop(id int64, forRestart bool) error {
	r.mu.Lock()
	p, ok := r.procs[id]
	if ok {
		if forRestart && r.drain != nil {
			if !p.stopped {
				p.restarting = true
			}
		} else {
			p.stopped = true
			p.restarting = false
		}
	}
	r.mu.Unlock()
	if !ok {
		return refuse("run %d is not running", id)
	}
	r.terminateThenKill(id, p)
	return nil
}

// terminateThenKill asks the agent to end, and kills it if it has not after a grace period.
func (r *Runner) terminateThenKill(id int64, p *proc) {
	p.ps.Terminate()
	go func() {
		select {
		case <-p.done:
		case <-time.After(10 * time.Second):
			p.ps.Kill()
		}
	}()
}

// idleWatch stops a run that prints nothing for p.idle: it is hung, and would otherwise
// hold its lane for ever.
func (r *Runner) idleWatch(id int64, p *proc) {
	tick := min(max(p.idle/4, 10*time.Millisecond), 5*time.Second)
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-t.C:
			if time.Since(time.Unix(0, p.lastOut.Load())) < p.idle {
				continue
			}
			r.mu.Lock()
			already := p.stopped || r.closing
			p.idled = !already
			r.mu.Unlock()
			if !already {
				r.Log.Warn("run printed nothing; stopping it", "run", id, "idle", p.idle)
				r.terminateThenKill(id, p)
			}
			return
		}
	}
}

const (
	carryOnPrompt = "You stopped before finishing. Carry on, or say why there is nothing to do."
	commitPrompt  = "Commit your work (or explain why not), push, and stop."
	// continuedNote starts the error of a run that was continued because it ended
	// without finishing: its continuation tells that from any other parent.
	continuedNote = "ended without finishing; continued once"
)

// notFinished says what to tell a run that exited 0 without finishing, or "" if it did
// finish. It did not if it asked nothing and either left changes uncommitted or (for an
// agent that can end a turn without the work) changed nothing and
// reported nothing.
func (r *Runner) notFinished(ctx context.Context, run store.Run, lane store.Lane, ad Adapter) string {
	if r.asked(ctx, run) {
		return ""
	}
	if r.hasChanges(ctx, lane) {
		return commitPrompt
	}
	if run.Commits > 0 {
		return ""
	}
	if ad.NoChangeFails && r.changedNothing(ctx, run, lane) {
		return carryOnPrompt
	}
	return ""
}

// hasChanges says the lane has uncommitted work in its scope. Untracked files count (a
// new file is work), but only inside the scope, so build output elsewhere does not. The
// scope goes to git as pathspecs, so odd file names need no unquoting here. A
// git failure counts as changes: the run is not taken for finished on an unreadable tree.
func (r *Runner) hasChanges(ctx context.Context, lane store.Lane) bool {
	args := []string{"status", "--porcelain", "-uall"}
	if len(lane.Scope) > 0 {
		args = append(args, "--")
		for _, g := range lane.Scope {
			args = append(args, ":(glob)"+g)
		}
	}
	out, err := git.Run(ctx, lane.Worktree, args...)
	if err != nil {
		r.Log.Warn("read the lane's status", "lane", lane.Name, "err", err)
		return true
	}
	// Git has already limited the listing to the scope.
	return strings.TrimSpace(out) != ""
}

// asked says the run put a question or a request to the person or another lane.
func (r *Runner) asked(ctx context.Context, run store.Run) bool {
	ds, err := r.Store.Decisions(ctx, "")
	if err != nil {
		return true
	}
	for _, d := range ds {
		if d.RunID == run.ID {
			return true
		}
	}
	rs, err := r.Store.Requests(ctx)
	if err != nil {
		return true
	}
	for _, q := range rs {
		if q.FromRun == run.ID {
			return true
		}
	}
	return false
}

// afterIncomplete says the run is the continuation of one that ended without finishing.
func (r *Runner) afterIncomplete(ctx context.Context, run store.Run) bool {
	if run.Parent == 0 {
		return false
	}
	p, err := r.Store.Run(ctx, run.Parent)
	return err == nil && strings.HasPrefix(p.Error, continuedNote)
}

// continueIncomplete starts the one continuation of an incomplete run, and reports
// whether it did. When it cannot, the run says so and stays failed.
func (r *Runner) continueIncomplete(ctx context.Context, run store.Run, nudge string) bool {
	next, err := r.Start(ctx, StartRequest{Continue: run.ID, Prompt: nudge, Auto: true})
	if err != nil {
		run.Error = redact.String(fmt.Sprintf("ended without finishing, and could not be continued: %v", err))
		if uerr := r.Store.UpdateRun(ctx, run); uerr != nil {
			r.Log.Error("record run outcome", "run", run.ID, "err", uerr)
		}
		r.feed(ctx, store.FeedRunFailed, run.ID, "run %d: %s", run.ID, run.Error)
		return false
	}
	r.feed(ctx, store.FeedRunStarted, next.ID, "run %d ended without finishing; continued once as run %d", run.ID, next.ID)
	return true
}

// changedNothing says a run left its lane as it found it: HEAD where it was, a clean
// worktree, and nothing the run asked or reported through Shepherd's tools.
func (r *Runner) changedNothing(ctx context.Context, run store.Run, lane store.Lane) bool {
	if run.EndSHA == "" || run.EndSHA != run.StartSHA {
		return false
	}
	if r.hasChanges(ctx, lane) {
		return false
	}
	if ev, err := r.Store.Events(ctx, run.ID); err != nil || len(ev) > 0 {
		return false
	}
	return !r.asked(ctx, run)
}

// Active is how many agents are running now: what a restart would interrupt.
func (r *Runner) Active() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.procs)
}

// Shutdown stops every running agent and waits for their outcomes to be recorded, up
// to the context's deadline. Runs cut short this way are recorded as interrupted. No
// run's end sets anything off once it has begun (no answer delivered, no request
// routed, no push), and no run starts.
func (r *Runner) Shutdown(ctx context.Context) {
	r.mu.Lock()
	r.closing = true
	// A shutdown that comes while a restart drains the daemon, before it says drained, is
	// the restart's: the runs it cuts off are continued after it.
	restart := r.drain != nil
	theirs := map[int64]bool{} // runs the restart cut off, by id
	for id, p := range r.procs {
		if restart && !p.stopped {
			p.restarting = true
			theirs[id] = true
		}
		p.ps.Terminate()
	}
	r.mu.Unlock()
	done := make(chan struct{})
	go func() { r.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		r.mu.Lock()
		for _, p := range r.procs {
			p.ps.Kill()
		}
		r.mu.Unlock()
	}
	if restart {
		// Only the drain's own cut-offs are the restart's: a run the person stopped stays
		// theirs even when it outlives the deadline.
		r.recover(context.Background(), func(id int64) string {
			if theirs[id] {
				return store.ReasonRestart
			}
			return ""
		})
		return
	}
	r.Recover(context.Background())
}

// feed adds a line to the person's thread. A feed that cannot be written is logged, never
// a reason to fail the work it describes.
func (r *Runner) feed(ctx context.Context, kind string, ref int64, format string, a ...any) {
	// Work for a request, or for a row (a run's end), is told in its tenant.
	if err := r.db(ctx).AddFeed(ctx, kind, redact.String(fmt.Sprintf(format, a...)), ref); err != nil {
		r.Log.Error("write feed", "kind", kind, "err", err)
	}
}

// who names a run's agent and lane: "claude in lane feat/login".
func (r *Runner) who(ctx context.Context, runID int64) string {
	run, err := r.Store.Run(ctx, runID)
	if err != nil {
		return fmt.Sprintf("run %d", runID)
	}
	lane, err := r.Store.Lane(ctx, run.LaneID)
	if err != nil {
		return run.Agent
	}
	return run.Agent + " in lane " + lane.Name
}

// clip shortens text to one line of at most n bytes.
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n-3] + "..."
	}
	return s
}

func (r *Runner) fail(ctx context.Context, run store.Run, err error) error {
	now := time.Now().UTC()
	run.State, run.Ended, run.Error = store.RunFailed, &now, redact.String(err.Error())
	r.Store.UpdateRun(ctx, run)
	d := r.diagnose(ctx, run, store.Diagnosis{Kind: store.DiagStartFailed, Summary: "could not start: " + clip(run.Error, 200), Evidence: run.Error})
	r.feed(ctx, store.FeedRunFailed, run.ID, "run %d: %s %s", run.ID, run.Agent, d.Summary)
	return err
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i] + " ..."
	}
	return s
}

// ReadLog returns the run log from offset, at most max bytes, and the offset to read
// from next.
func ReadLog(path string, offset int64, max int) ([]byte, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, offset, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, offset, err
	}
	buf := make([]byte, max)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, offset, err
	}
	return buf[:n], offset + int64(n), nil
}

// withoutEnv is env without the named variables.
func withoutEnv(env []string, names ...string) []string {
	out := env[:0:0]
	for _, kv := range env {
		keep := true
		for _, n := range names {
			if strings.HasPrefix(kv, n+"=") {
				keep = false
			}
		}
		if keep {
			out = append(out, kv)
		}
	}
	return out
}

// SetLookPath replaces how a runner finds agent executables (for tests in other packages).
func SetLookPath(r *Runner, f func(string) (string, error)) { r.lookPath = f }

// Wait blocks until every run the runner is watching has ended and its outcome, and any
// follow-up it set off, has been recorded.
func (r *Runner) Wait() { r.wg.Wait() }

// outcomeKind is the feed kind of a run that ended in state.
func outcomeKind(state string) string {
	switch state {
	case store.RunSucceeded:
		return store.FeedRunPassed
	case store.RunFailed:
		return store.FeedRunFailed
	case store.RunStopped, store.RunInterrupted:
		return store.FeedRunInterrupted
	}
	return store.FeedRunEnded
}

// latestSubject is the subject line of the lane's newest commit, or "".
func latestSubject(ctx context.Context, dir string) string {
	s, err := git.Run(ctx, dir, "log", "-1", "--format=%s")
	if err != nil {
		return ""
	}
	return s
}

func orDefault(s string) string {
	if s == "" {
		return "the agent's default"
	}
	return s
}
