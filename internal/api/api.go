// Package api holds the HTTP API's request and response types, shared by the daemon and
// its clients. Every client goes through this API, the CLI on the same machine included.
package api

import (
	"fmt"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/fold"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// ClientHeader names the kind of client making a request (cli, mcp, hook), for logs.
const ClientHeader = "X-Shepherd-Client"

// TenantHeader names, by slug, the tenant a request acts in. A user who is a member of one
// tenant need not send it; one in several sends it to choose (the default tenant when they
// are a member of it and send none). The operator token acts in the default tenant without
// it. The CLI sends it for --tenant.
const TenantHeader = "X-Shepherd-Tenant"

// Routes.
const (
	PathStatus     = "/v1/status"
	PathWorkspaces = "/v1/workspaces"
	PathRepos      = "/v1/repos"
	PathResolve    = "/v1/resolve"
	PathShutdown   = "/v1/shutdown"
	PathDrain      = "/v1/drain"
	PathLanes      = "/v1/lanes"
	PathFoldGC     = "/v1/fold/gc"
	PathPrePush    = "/v1/hook/pre-push"
	PathRuns       = "/v1/runs"
)

// Fold import, view, review and retire routes (POST).
const (
	PathFoldImport = "/v1/fold/import"
	PathFoldView   = "/v1/fold/view"
	PathFoldReview = "/v1/fold/review"
	PathFoldRetire = "/v1/fold/retire"
)

// FoldRetire is the body of POST /v1/fold/retire.
type FoldRetire struct {
	RepoID   int64  `json:"repo_id"`
	Worktree string `json:"worktree"`
}

// FoldImport is the body of POST /v1/fold/import.
type FoldImport struct {
	RepoID int64  `json:"repo_id"`
	File   string `json:"file,omitempty"`
	Apply  bool   `json:"apply"`
	// Adopt names branches whose worktrees become lanes though no row claims them.
	Adopt []string `json:"adopt,omitempty"`
}

// FoldView is the body of POST /v1/fold/view, and its answer.
type FoldView struct {
	RepoID int64  `json:"repo_id"`
	Write  bool   `json:"write"`
	View   string `json:"view,omitempty"`
	File   string `json:"file,omitempty"`
}

// Conversation routes.
const (
	PathSessions       = "/v1/sessions"
	PathSessionsImport = "/v1/sessions/import"
)

// PathSessionAsk is POST /v1/sessions/{id}/ask.
func PathSessionAsk(id string) string { return PathSessions + "/" + id + "/ask" }

// SessionImport is the body of POST /v1/sessions/import; RepoID 0 means every repo.
type SessionImport struct {
	RepoID int64 `json:"repo_id,omitempty"`
}

// SessionView is an adopted conversation with its repo's name and whether it looks open.
type SessionView struct {
	store.Conversation
	Repo  string `json:"repo,omitempty"`
	InUse bool   `json:"in_use"`
}

// Ask is the body of POST /v1/sessions/{id}/ask.
type Ask struct {
	Question string `json:"question"`
}

// Tag reservation routes.
const (
	PathTags        = "/v1/tags"
	PathTagsReserve = "/v1/tags/reserve"
	PathTagsRelease = "/v1/tags/release"
)

// Reserve is the body of POST /v1/tags/reserve.
type Reserve struct {
	RepoID int64  `json:"repo_id"`
	LaneID int64  `json:"lane_id,omitempty"`
	Bump   string `json:"bump"`
}

// ReleaseTag is the body of POST /v1/tags/release.
type ReleaseTag struct {
	RepoID int64  `json:"repo_id"`
	Tag    string `json:"tag"`
}

// ReservationView is a reservation with its lane's name.
type ReservationView struct {
	store.Reservation
	Lane string `json:"lane,omitempty"`
}

// PathSpend is GET (today's spend) and POST (record a front desk turn's cost).
const PathSpend = "/v1/spend"

// SpendToday answers GET /v1/spend.
type SpendToday struct {
	Day string `json:"day"`
	// USD is today's total in dollars, Copilot's credits priced at CreditUSD.
	USD       float64                `json:"usd"`
	Budget    float64                `json:"budget"`
	CreditUSD float64                `json:"credit_usd"`
	BySource  map[string]store.Spend `json:"by_source"`
}

// PathUsage is GET /v1/usage?from=DAY&to=DAY (local days, "2006-01-02", inclusive; both
// default to today): the tokens and context sizes of the range's runs and desk turns, as
// store.UsageStats.
const PathUsage = "/v1/usage"

// PathFeed is GET /v1/feed?after=N (or after=latest for the newest id only).
const PathFeed = "/v1/feed"

// PathSettings holds client settings: GET and PUT /v1/settings/{key}.
const PathSettings = "/v1/settings"

// Feed answers GET /v1/feed: items after the given id, and the id to ask after next.
//
// Events is parallel to Items (same length, same order): Events[i] is the event of
// Items[i], one of the Event* values, mapped by EventKind from the item's kind. Draw
// glyphs and colours from the event; Items[i].Kind is the store's raw kind and may grow.
// Use Event(i) rather than indexing Events, so an older daemon's answer still works.
type Feed struct {
	Items  []store.FeedItem `json:"items"`
	Events []string         `json:"events"`
	Last   int64            `json:"last"`
}

// Event returns the event of item i, mapping its kind when the daemon sent no events.
func (f Feed) Event(i int) string {
	if i < len(f.Events) && f.Events[i] != "" {
		return f.Events[i]
	}
	return EventKind(f.Items[i].Kind)
}

// Setting is a setting's value. Configured, on a read, is what config.yaml says for a
// setting that overrides it (desk.model), used when Value is empty.
type Setting struct {
	Value      string `json:"value"`
	Configured string `json:"configured,omitempty"`
}

// PathRequests lists requests between lanes (GET).
const PathRequests = "/v1/requests"

func PathRunRequests(id int64) string  { return fmt.Sprintf("%s/%d/requests", PathRuns, id) }
func PathRequestRoute(id int64) string { return fmt.Sprintf("%s/%d/route", PathRequests, id) }
func PathRequestClose(id int64) string { return fmt.Sprintf("%s/%d/close", PathRequests, id) }

// CloseRequest is the body of POST /v1/requests/{id}/close.
type CloseRequest struct {
	Why string `json:"why,omitempty"`
}

// Route is the body of POST /v1/requests/{id}/route.
type Route struct {
	Lane  string `json:"lane"`
	Agent string `json:"agent,omitempty"`
}

// RequestView is a request with where it came from.
type RequestView struct {
	store.Request
	FromAgent string `json:"from_agent"`
	FromLane  string `json:"from_lane"`
	Repo      string `json:"repo"`
}

// PathDecisions lists decisions (GET).
const PathDecisions = "/v1/decisions"

func PathDecisionAnswer(id int64) string { return fmt.Sprintf("%s/%d/answer", PathDecisions, id) }
func PathRunEvents(id int64) string      { return fmt.Sprintf("%s/%d/events", PathRuns, id) }
func PathRunDecisions(id int64) string   { return fmt.Sprintf("%s/%d/decisions", PathRuns, id) }

// StopRun is the optional body of POST /v1/runs/{id}/stop. ForRestart marks a stop the
// front desk makes to hurry a restart's drain: the run is continued after the restart. It
// is off by default, so a person's stop (no body) is never continued.
type StopRun struct {
	ForRestart bool `json:"for_restart,omitempty"`
}

// Answer is the body of POST /v1/decisions/{id}/answer.
type Answer struct {
	Answer string `json:"answer"`
}

// DecisionView is a decision with where it came from.
type DecisionView struct {
	store.Decision
	Agent string `json:"agent"`
	Lane  string `json:"lane"`
	Repo  string `json:"repo"`
	// Artifacts are the files the agent linked to the question.
	Artifacts []store.Artifact `json:"artifacts,omitempty"`
}

// RunEvents answers GET /v1/runs/{id}/events.
type RunEvents struct {
	Events    []store.Event    `json:"events"`
	Decisions []store.Decision `json:"decisions"`
}

func PathRun(id int64) string     { return fmt.Sprintf("%s/%d", PathRuns, id) }
func PathRunLog(id int64) string  { return fmt.Sprintf("%s/%d/log", PathRuns, id) }
func PathRunStop(id int64) string { return fmt.Sprintf("%s/%d/stop", PathRuns, id) }

// PathRunDismiss is POST /v1/runs/{id}/dismiss: clear a failed, stopped or interrupted
// run from the board's attention group, keeping the run and its log. It answers the
// run's view, and a repeat keeps the first time. PathRunUndismiss is the reverse. A run
// that is running or succeeded answers 409.
func PathRunDismiss(id int64) string   { return fmt.Sprintf("%s/%d/dismiss", PathRuns, id) }
func PathRunUndismiss(id int64) string { return fmt.Sprintf("%s/%d/undismiss", PathRuns, id) }

// PathRunDiagnoses is GET /v1/runs/{id}/diagnoses: why the run, or the push of its work,
// went wrong, newest first, with each one's evidence and suggested fixes.
func PathRunDiagnoses(id int64) string { return fmt.Sprintf("%s/%d/diagnoses", PathRuns, id) }

// PathRunFix is POST /v1/runs/{id}/fix: take one of the run's suggested fixes.
func PathRunFix(id int64) string { return fmt.Sprintf("%s/%d/fix", PathRuns, id) }

// RunFix is the body of POST /v1/runs/{id}/fix. Action is a fix id from the run's
// diagnoses. Overrides replace the fix's arguments (the agent and model of a retry on
// another agent, an edited prompt) and are the person's alone: the front desk takes a
// fix as suggested.
type RunFix struct {
	Action    string            `json:"action"`
	Overrides map[string]string `json:"overrides,omitempty"`
}

// Diagnosis is a stored diagnosis as run and lane views carry it. Lists leave the
// evidence out to stay small (EvidenceOmitted says there is some); a single run's view
// and GET /v1/runs/{id}/diagnoses carry it.
type Diagnosis struct {
	store.Diagnosis
	EvidenceOmitted bool `json:"evidence_omitted,omitempty"`
}

// RunView is a run with its lane's and repo's names.
type RunView struct {
	store.Run
	Lane     string `json:"lane"`
	Repo     string `json:"repo"`
	Worktree string `json:"worktree"`
	// Held is set, with the run left empty, when the start was not made but kept to go
	// after a restart (the answer is 202): it says why.
	Held string `json:"held,omitempty"`
	// Usage is what the run's tokens and context came to, once it has ended and its
	// agent reported any; nil on a run still going and on runs from before it was kept.
	// Only a single run's view (GET /v1/runs/{id}) carries it.
	Usage *store.Usage `json:"usage,omitempty"`
	// Diagnosis is the run's newest diagnosis, when it has one; Progress what a run that
	// is still going is doing now.
	Diagnosis *Diagnosis `json:"diagnosis,omitempty"`
	Progress  *Progress  `json:"progress,omitempty"`
}

// Progress is a one-line account of what a running run is doing now, worked out from
// the tail of its log, its commits so far and how long it has run. Line is the whole
// phrase ("running make check (3 commits, 12m)"); Step is the part from the log, absent
// when the log shows nothing yet.
type Progress struct {
	Line    string `json:"line"`
	Step    string `json:"step,omitempty"`
	Commits int    `json:"commits"`
	Elapsed int64  `json:"elapsed_seconds"`
}

// RunLog answers GET /v1/runs/{id}/log?offset=N: the next piece of the log.
type RunLog struct {
	Data   string `json:"data"`
	Offset int64  `json:"offset"`
	// Done: the run has ended and Data reaches the end of its log.
	Done bool `json:"done"`
}

// PathRepoHook is POST /v1/repos/{id}/hook.
func PathRepoHook(id int64) string { return fmt.Sprintf("/v1/repos/%d/hook", id) }

// PathLaneClose is POST /v1/lanes/{id}/close.
func PathLaneClose(id int64) string { return fmt.Sprintf("%s/%d/close", PathLanes, id) }

// Runtime is what a running daemon writes to its runtime file so clients can find it.
type Runtime struct {
	Addr    string    `json:"addr"`
	PID     int       `json:"pid"`
	Token   string    `json:"token"`
	Version string    `json:"version"`
	Started time.Time `json:"started"`
}

// Status answers GET /v1/status.
type Status struct {
	Version string `json:"version"`
	// DaemonID is this daemon's id, written to its Shepherd home on first start.
	DaemonID   string             `json:"daemon_id,omitempty"`
	PID        int                `json:"pid"`
	Started    time.Time          `json:"started"`
	Store      string             `json:"store"`
	Config     string             `json:"config"`
	Workspaces []WorkspaceSummary `json:"workspaces"`
	// Detail is set only when asked for with StatusDetailQuery, and not for an agent's
	// token: every command probes status first, and most need none of it.
	Detail *StatusDetail `json:"detail,omitempty"`
	// Draining is set while a restart waits for the agents to finish; absent otherwise.
	Draining *Draining `json:"draining,omitempty"`
}

// Draining is a restart's wait: new starts are held, and the agents going have until
// Until to finish.
type Draining struct {
	// Runs are the agents still going.
	Runs  int       `json:"runs"`
	Until time.Time `json:"until"`
	// Drained: nothing is going, and the daemon can be stopped.
	Drained bool `json:"drained"`
}

// Text is the drain in a few words: "draining (2 runs, 4m left)".
func (d Draining) Text(now time.Time) string {
	if d.Drained {
		return "drained (restarting)"
	}
	left := max(d.Until.Sub(now), 0).Round(time.Second)
	in := left.String()
	if left >= time.Minute {
		in = fmt.Sprintf("%dm", int(left.Round(time.Minute)/time.Minute))
	}
	runs := fmt.Sprintf("%d runs", d.Runs)
	if d.Runs == 1 {
		runs = "1 run"
	}
	return fmt.Sprintf("draining (%s, %s left)", runs, in)
}

// DrainRequest is the body of POST /v1/drain: start draining for a restart, giving the
// agents going this many seconds to finish before they are stopped.
type DrainRequest struct {
	TimeoutSeconds int `json:"timeout_seconds"`
}

// StatusDetailQuery is the query that asks GET /v1/status for Status.Detail.
const StatusDetailQuery = "detail=1"

// StatusDetail is what the web UI's daemon popover shows. It is read-only and holds no
// token, environment or path beyond the config's.
type StatusDetail struct {
	// Commit and BuiltAt are from the build's VCS stamp; empty when it has none (go
	// install ...@version, or a build outside a checkout).
	Commit  string `json:"commit,omitempty"`
	BuiltAt string `json:"built_at,omitempty"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Host    string `json:"host,omitempty"`
	// Now is the daemon's clock, so a browser can show uptime without trusting its own.
	Now time.Time `json:"now"`
	// ConfigLoaded is when the config in force was read: at start or by the last
	// reload that took.
	ConfigLoaded time.Time `json:"config_loaded"`
	// ReloadError is why the last reload was refused, on one line; empty when the
	// last reload took (or there was none). ReloadFailedAt says when.
	ReloadError    string    `json:"reload_error,omitempty"`
	ReloadFailedAt time.Time `json:"reload_failed_at,omitzero"`
	// Running is agents running now, OpenLanes lanes in the open state, Decisions the
	// ones waiting on the person.
	Running   int `json:"running"`
	OpenLanes int `json:"open_lanes"`
	Decisions int `json:"decisions"`
	// QuotaHolds is the agents held for quota. Absent, not empty, when this daemon
	// does not report them.
	QuotaHolds *[]QuotaHold `json:"quota_holds,omitempty"`
	// SpendUSD is today's spend; BudgetUSD the daily budget, 0 for none.
	SpendUSD  float64 `json:"spend_usd"`
	BudgetUSD float64 `json:"budget_usd,omitempty"`
	// Forge is the forge watcher; absent when this daemon does not report it.
	Forge *ForgeWatch `json:"forge,omitempty"`
}

// QuotaHold is an agent held until its limit resets.
type QuotaHold struct {
	Agent string    `json:"agent"`
	Until time.Time `json:"until"`
}

// ForgeWatch is how the forge watcher last went: when it last polled without error, and
// the last error, on one line, if its latest poll failed.
type ForgeWatch struct {
	LastPoll time.Time `json:"last_poll,omitzero"`
	Error    string    `json:"error,omitempty"`
	// Off is set when the watcher is not running (daemon.poll is off); then there is no
	// last poll or interval to report.
	Off bool `json:"off,omitempty"`
	// PollSeconds is how often the watcher polls, from the config the daemon started
	// with (a changed interval takes a restart). Forges names the forges the repos'
	// remotes point at, across every workspace, sorted: "gitlab". It goes by remote host
	// (any host but github.com is taken as GitLab), not by whether the watcher is signed
	// in there.
	PollSeconds int      `json:"poll_seconds,omitempty"`
	Forges      []string `json:"forges,omitempty"`
}

// WorkspaceSummary is one workspace in Status.
type WorkspaceSummary struct {
	store.Workspace
	Repos int `json:"repos"`
	Lanes int `json:"lanes"`
}

// SaveWorkspace is the body of POST /v1/workspaces.
type SaveWorkspace struct {
	Name  string       `json:"name"`
	Path  string       `json:"path"`
	Repos []store.Repo `json:"repos"`
}

// RenameWorkspace is the body of POST /v1/workspaces/{id}/rename.
type RenameWorkspace struct {
	Name string `json:"name"`
}

// PathWorkspaceRename is the route that renames the workspace with the given id.
func PathWorkspaceRename(id int64) string {
	return fmt.Sprintf("%s/%d/rename", PathWorkspaces, id)
}

// WorkspaceDetail answers POST and GET on workspaces.
type WorkspaceDetail struct {
	store.Workspace
	Repos []store.Repo `json:"repos"`
}

// Repo states, as RepoView.State says them.
const (
	// RepoManaged: in the store, and its directory is there.
	RepoManaged = "managed"
	// RepoMissing: managed, but its directory is gone.
	RepoMissing = "missing"
	// RepoFound: a git repo on disk under a workspace root that is not managed.
	RepoFound = "found"
	// RepoProfileOnly: named in config.yaml's repos, not managed.
	RepoProfileOnly = "profile only"
	// RepoGroupOnly: named by a group's repos, with no profile, not managed.
	RepoGroupOnly = "group only"
)

// RepoView is one repo as GET /v1/repos shows it: managed or not, with what the config
// and the disk say about it. A name only the config knows has just its Name, and no ID
// or Path.
type RepoView struct {
	store.Repo
	Workspace string `json:"workspace,omitempty"`
	State     string `json:"state"`
	// OpenLanes counts a managed repo's lanes that are not closed.
	OpenLanes int `json:"open_lanes"`
	// Profile says config.yaml has a profile for the repo's name.
	Profile bool `json:"profile"`
	// Reason is why the scan did not suggest a repo found on disk.
	Reason string `json:"reason,omitempty"`
}

// RepoList answers GET /v1/repos.
type RepoList struct {
	Repos []RepoView `json:"repos"`
}

// AddRepos is the body of POST /v1/repos: repos to manage, each an absolute path or a
// name in the workspace. Workspace, by name, narrows where a name is looked up.
type AddRepos struct {
	Workspace string   `json:"workspace,omitempty"`
	Repos     []string `json:"repos"`
}

// Outcomes of adding a repo.
const (
	RepoAdded     = "added"
	RepoRestored  = "restored"
	RepoAlreadyOn = "already managed"
)

// AddedRepo is what became of one repo named in AddRepos.
type AddedRepo struct {
	store.Repo
	Workspace string `json:"workspace"`
	Outcome   string `json:"outcome"`
	// Profile says config.yaml has a profile for it; without one, defaults apply.
	Profile bool `json:"profile"`
	// Reason is why a repo that is not a clean first-time candidate was added anyway.
	Reason string `json:"reason,omitempty"`
}

// AddedRepos answers POST /v1/repos.
type AddedRepos struct {
	Repos []AddedRepo `json:"repos"`
}

// UnmanageRepo is the body of POST /v1/repos/{id}/unmanage.
type UnmanageRepo struct {
	Why string `json:"why,omitempty"`
}

// Resolution answers GET /v1/resolve?path=..., saying what a directory belongs to.
// Fields are empty from the bottom up: a path in a workspace but no repo has only
// Workspace set.
type Resolution struct {
	Path      string           `json:"path"`
	Workspace *store.Workspace `json:"workspace,omitempty"`
	Repo      *store.Repo      `json:"repo,omitempty"`
	Lane      *store.Lane      `json:"lane,omitempty"`
	// Profile is the repo's effective profile when Repo is set.
	Profile *config.Profile `json:"profile,omitempty"`
}

// LaneView is a lane with its repo's name, as lists show it, and what the forge last
// said about its branch.
//
// The forge fields are Shepherd's last known state, refreshed by the watcher; a forge
// that cannot be reached leaves them as they were. They are absent (not guessed) for a
// lane with no merge request, and pipeline fields are absent without a pipeline.
// MRState is one of the MRState* values, PipelineStatus one of the Pipeline* values.
// A badge such as "!34 · pipeline failed" reads mr and pipeline_status.
type LaneView struct {
	store.Lane
	Repo           string `json:"repo"`
	MR             int    `json:"mr,omitempty"`
	MRState        string `json:"mr_state,omitempty"`
	MRURL          string `json:"mr_url,omitempty"`
	Pipeline       int64  `json:"pipeline,omitempty"`
	PipelineStatus string `json:"pipeline_status,omitempty"`
	// Approved is whether the open merge request has an approval (as the approval
	// route's approved); RequireApproval is the status of the head pipeline's
	// require-approval job (pending, manual, blocked, running, failed, success...),
	// empty when the pipeline has none. Both are as of the last forge poll, and absent
	// until the poll records them.
	Approved        bool   `json:"approved,omitempty"`
	RequireApproval string `json:"require_approval,omitempty"`
	// LastActivity is the latest of the lane's run start or end, commit beyond its base,
	// decision asked or answered, request made or updated, merge request update and
	// pipeline start or finish, with the lane's creation as the floor; LastActivityBy
	// names which (Activity*). The forge's times are as of the last poll.
	LastActivity   *time.Time `json:"last_activity,omitempty"`
	LastActivityBy string     `json:"last_activity_by,omitempty"`
	// MRCreated and MRUpdated are the forge's times for the merge request (an update
	// includes comments and pushes); PipelineStarted and PipelineFinished the head
	// pipeline's, the latter unset while it runs. Each is unset when not known.
	MRCreated        *time.Time `json:"mr_created,omitempty"`
	MRUpdated        *time.Time `json:"mr_updated,omitempty"`
	PipelineStarted  *time.Time `json:"pipeline_started,omitempty"`
	PipelineFinished *time.Time `json:"pipeline_finished,omitempty"`
	// Diagnosis is the newest diagnosis of the lane's latest run; it is not set for a
	// lane that has run nothing. Progress is what that run is doing now while it goes.
	Diagnosis *Diagnosis `json:"diagnosis,omitempty"`
	Progress  *Progress  `json:"progress,omitempty"`
	// Gate is whether Shepherd's own gate run covers the lane's branch head: passed,
	// failed, stale (the newest record is for an earlier commit) or not_run.
	Gate *store.GateBadge `json:"gate,omitempty"`
	// Excluded are the approved check files the lane's scope reaches but the lane may
	// not change; absent when there are none. Set for open lanes in the lane list.
	Excluded []string `json:"excluded,omitempty"`
}

// Where a lane's last activity came from (LaneView.LastActivityBy): the store's three
// (store.Activity*), then the two a git or forge read gives, then the lane's creation.
const (
	ActivityCommit   = "commit"
	ActivityMR       = "mr"
	ActivityPipeline = "pipeline"
	ActivityCreated  = "created"
)

// PathLaneShip is POST /v1/lanes/{id}/ship: push the lane's committed work and open or
// update its merge request, after Shepherd's own checks.
func PathLaneShip(id int64) string { return fmt.Sprintf("%s/%d/ship", PathLanes, id) }

// PathLaneGate is POST /v1/lanes/{id}/gate: run the repo's gate on the lane's head and
// record the result, so the pre-push hook can let an agent's push of that commit go.
func PathLaneGate(id int64) string { return fmt.Sprintf("%s/%d/gate", PathLanes, id) }

// PathLaneScope is POST /v1/lanes/{id}/scope.
func PathLaneScope(id int64) string { return fmt.Sprintf("%s/%d/scope", PathLanes, id) }

// Rescope is the body of POST /v1/lanes/{id}/scope.
type Rescope struct {
	Add    []string `json:"add,omitempty"`
	Remove []string `json:"remove,omitempty"`
}

// PathLaneWiden is the desk's way to add globs to an open lane's scope.
func PathLaneWiden(id int64) string { return fmt.Sprintf("%s/%d/widen", PathLanes, id) }

// WidenLane is the body of POST /v1/lanes/{id}/widen: globs to add, and the answered
// decision (one of the lane's own runs) in which the person approved them.
type WidenLane struct {
	Add      []string `json:"add"`
	Decision int64    `json:"decision"`
}

// PathLaneNarrow is the desk's way to shrink an open lane's own scope.
func PathLaneNarrow(id int64) string { return fmt.Sprintf("%s/%d/narrow", PathLanes, id) }

// NarrowLane is the body of POST /v1/lanes/{id}/narrow: globs of the scope to drop, and
// globs inside the scope as it was to hold in their place. It never takes new ground.
type NarrowLane struct {
	Drop []string `json:"drop,omitempty"`
	To   []string `json:"to,omitempty"`
}

// CloseLane is the body of POST /v1/lanes/{id}/close.
type CloseLane struct {
	Force bool `json:"force"`
}

// PrePush is the body of POST /v1/hook/pre-push.
type PrePush struct {
	// Path is the worktree git ran the hook in.
	Path string `json:"path"`
	// Remote is the hook's first argument: the remote's name, or its URL when the push
	// names none. An older hook leaves it out, and a push from a running agent's lane is
	// then refused.
	Remote string         `json:"remote,omitempty"`
	Refs   []fold.PushRef `json:"refs"`
}

// RepoHook is the body of POST /v1/repos/{id}/hook: install, uninstall or status.
type RepoHook struct {
	Action string `json:"action"`
}

// Error is the body of every non-2xx response.
type Error struct {
	Error string `json:"error"`
}
