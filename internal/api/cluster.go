package api

import (
	"encoding/json"
	"time"
)

// The cluster's routes (docs/cluster.md): a controller, and workers that link to it.
const (
	PathCluster = "/v1/cluster"
	// PathClusterLink is the worker's long-lived connection to the controller, a
	// WebSocket, opened with a link credential.
	PathClusterLink = "/v1/cluster/link"
	// PathClusterEnrol trades an enrolment code for a link credential. It takes no token:
	// the code is the proof.
	PathClusterEnrol = "/v1/cluster/enrol"
	// PathClusterWorkers adds a worker (POST); a worker's own routes sit beneath it:
	// /{name}/revoke, /{name}/remove, /{name}/confirm.
	PathClusterWorkers = "/v1/cluster/workers"
	// PathClusterMembersOld is the old name of PathClusterWorkers, still served, with the
	// same routes beneath it, for one release.
	PathClusterMembersOld = "/v1/cluster/members"
	// PathClusterJoin asks this daemon to enrol with a controller (POST).
	PathClusterJoin = "/v1/cluster/join"
	// WorkerReadSuffix follows a worker's name under PathClusterWorkers for a read through
	// its link: GET /v1/cluster/workers/{name}/read/lanes?... is the worker's own
	// GET /v1/lanes?..., answered as a WorkerRead.
	WorkerReadSuffix = "/read/"
	// WorkerActSuffix is the same for an action: POST /v1/cluster/workers/{name}/act/runs
	// is the worker's own POST /v1/runs, done as the person who asked.
	WorkerActSuffix = "/act/"
	// PathClusterRoute answers which worker serves a repo (GET,
	// ?origin=&agent=&worker=&lane=&strict=); for=read adds the fetch time and every
	// online holder (docs/repo-files.md#which-worker).
	PathClusterRoute = "/v1/cluster/route"
)

// IdempotencyHeader names an action through a worker's link: a repeated action with the
// same key is done once, and answered with the first answer.
const IdempotencyHeader = "Idempotency-Key"

// MaxCallBody is the largest request body an action carries down the link, and
// MaxLinkProfiles the most its profiles (LinkFrame.Profiles) come to, so a call frame
// always fits the worker's LinkReadLimit.
const (
	MaxCallBody     = 48 << 10
	MaxLinkProfiles = 12 << 10
)

// LinkProfiles are a tenant's repo profiles as a controller sends them with an action:
// its defaults, and the profile of each repo of the worker's that the tenant names, each
// with its defaults filled in. Version is the tenant's settings version.
type LinkProfiles struct {
	Tenant   string                 `json:"tenant"`
	Version  int64                  `json:"version"`
	Defaults LinkProfile            `json:"defaults"`
	Repos    map[string]LinkProfile `json:"repos,omitempty"`
}

// LinkProfile is the part of a repo profile a controller sends: what agents may do
// unasked and how they run. The worker keeps everything else of the profile (its gate and
// setup commands, branches, paths and brief) from its own config.
type LinkProfile struct {
	Push           string            `json:"push,omitempty"`
	Merge          string            `json:"merge,omitempty"`
	Tag            string            `json:"tag,omitempty"`
	Deploy         string            `json:"deploy,omitempty"`
	PlanFirst      bool              `json:"plan_first"`
	MergeBots      []string          `json:"merge_bots,omitempty"`
	PermissionMode string            `json:"permission_mode,omitempty"`
	Model          map[string]string `json:"model,omitempty"`
	Effort         map[string]string `json:"effort,omitempty"`
	Agents         []string          `json:"agents,omitempty"`
	MaxRuns        int               `json:"max_runs,omitempty"`
	Forbid         []string          `json:"forbid,omitempty"`
}

// ClusterAPILevel is what this build tells a controller or worker about the link's own
// wire: it moves when a frame changes in a way an older peer cannot read.
const ClusterAPILevel = 1

// DaemonIDHeader carries a worker's daemon id on the request that opens its link, so the
// controller can refuse a changed id before it upgrades.
const DaemonIDHeader = "X-Shepherd-Daemon-Id"

// Roles in a Cluster answer.
const (
	RoleController = "controller"
	RoleWorker     = "worker"
	RoleAlone      = "alone"
)

// Link states on a worker.
const (
	LinkNotJoined  = "not joined"
	LinkConnecting = "connecting"
	LinkConnected  = "connected"
	LinkRefused    = "refused"
	LinkWaiting    = "waiting to retry"
)

// Cluster is GET /v1/cluster: what this daemon is in a cluster. A controller lists its
// workers; a worker says how its link to the controller is.
type Cluster struct {
	Role     string `json:"role"`
	DaemonID string `json:"daemon_id"`
	// Workers are a controller's workers, by name.
	Workers []ClusterWorker `json:"workers,omitempty"`
	// Link is a worker's link to its controller; nil on a controller or a daemon on its
	// own.
	Link *ClusterLink `json:"link,omitempty"`
}

// ClusterWorker is one worker as a controller sees it.
type ClusterWorker struct {
	Name     string `json:"name"`
	DaemonID string `json:"daemon_id,omitempty"`
	// Enrolled says the worker holds a credential; one that does not is waiting for its
	// code to be used (CodeExpires) or has been revoked.
	Enrolled bool `json:"enrolled"`
	Online   bool `json:"online"`
	// Since is when the worker came online, or, offline, when it was last seen; zero if
	// it never linked.
	Since        time.Time `json:"since,omitempty"`
	Version      string    `json:"version,omitempty"`
	APILevel     int       `json:"api_level,omitempty"`
	Capabilities []string  `json:"capabilities,omitempty"`
	// RunsGoing and Waiting are the worker's last report; zero while it is offline.
	RunsGoing int `json:"runs_going"`
	Waiting   int `json:"waiting"`
	// Tenant is the slug of the tenant the worker's credential belongs to.
	Tenant string `json:"tenant,omitempty"`
	// Lanes are the worker's open lanes the controller knows of, from its waiting frames
	// and the lanes opened through it: which lanes live on this worker. They stay while
	// it is offline.
	Lanes []LinkLane `json:"lanes,omitempty"`
	// WaitingTruncated and LanesTruncated are how many of its waiting items and lanes the
	// worker's last waiting frame left out to fit.
	WaitingTruncated int `json:"waiting_truncated,omitempty"`
	LanesTruncated   int `json:"lanes_truncated,omitempty"`
	// Owner is the user whose own worker this is, by name: the user who added it, or the
	// one named when it was added. A new lane in a repo goes to its owner's worker first.
	Owner string `json:"owner,omitempty"`
	// Repos and Agents are what the worker reported over its link: its repos by origin
	// and the agent CLIs it has. They are live, kept with the link and empty while it is
	// offline, and empty for a worker without the CapRepos capability, which predates the
	// report.
	Repos  []LinkRepo `json:"repos,omitempty"`
	Agents []string   `json:"agents,omitempty"`
	// ReposTruncated is how many more repos the worker has than its report could carry.
	ReposTruncated int `json:"repos_truncated,omitempty"`
	// PendingID is a daemon id the worker presented that differs from the one it enrolled
	// with: the link is refused until the person confirms it.
	PendingID   string    `json:"pending_id,omitempty"`
	CodeExpires time.Time `json:"code_expires,omitempty"`
	// History is the worker's recent links and drops, newest first, as the controller saw
	// them since it started: at most MaxLinkHistory, kept in memory only.
	History []LinkEvent `json:"history,omitempty"`
}

// MaxLinkHistory is how many link events the controller keeps per worker.
const MaxLinkHistory = 20

// LinkEvent is a worker's link coming up or going down, at the controller.
type LinkEvent struct {
	At time.Time `json:"at"`
	// Kind is LinkUp or LinkDown.
	Kind string `json:"kind"`
	// Version is the worker's version, on a link coming up.
	Version string `json:"version,omitempty"`
	// Why is why a link went down, in the controller's words.
	Why string `json:"why,omitempty"`
}

// The kinds of a LinkEvent.
const (
	LinkUp   = "linked"
	LinkDown = "dropped"
)

// ClusterLink is a worker's link to its controller.
type ClusterLink struct {
	Controller string `json:"controller,omitempty"`
	State      string `json:"state"`
	// Since is when the state began.
	Since time.Time `json:"since,omitempty"`
	// Error is why the last try failed, or the controller refused.
	Error string `json:"error,omitempty"`
	// NextTry is when the worker will dial again, while it waits to.
	NextTry           time.Time `json:"next_try,omitempty"`
	ControllerID      string    `json:"controller_daemon_id,omitempty"`
	ControllerAPI     int       `json:"controller_api_level,omitempty"`
	ControllerVersion string    `json:"controller_version,omitempty"`
	// Tenant is the tenant the controller puts this worker in, from its hello; empty
	// for a controller from before tenants were named on the link.
	Tenant string `json:"tenant,omitempty"`
}

// WorkerAdd is POST /v1/cluster/workers.
type WorkerAdd struct {
	Name string `json:"name"`
	// Owner names the user whose worker it is; empty is the user adding it.
	Owner string `json:"owner,omitempty"`
}

// WorkerCode is the one-time enrolment code a controller shows once.
type WorkerCode struct {
	Name    string    `json:"name"`
	Code    string    `json:"code"`
	Expires time.Time `json:"expires"`
}

// ClusterEnrol is POST /v1/cluster/enrol, from the worker's daemon to the controller.
type ClusterEnrol struct {
	Code     string `json:"code"`
	DaemonID string `json:"daemon_id"`
}

// ClusterEnrolled is the controller's answer: the worker's name and its link credential,
// shown once. It crosses between daemons that may run different versions, so the
// controller's id goes under both its name and its old one, hub_daemon_id, and a worker
// reads either (ID).
type ClusterEnrolled struct {
	Name         string `json:"name"`
	Credential   string `json:"credential"`
	ControllerID string `json:"controller_daemon_id,omitempty"`
	// HubID is ControllerID under its old name, for a worker from before the rename.
	HubID string `json:"hub_daemon_id,omitempty"`
}

// NewClusterEnrolled is the answer a controller sends, with its id under both names.
func NewClusterEnrolled(name, credential, controllerID string) ClusterEnrolled {
	return ClusterEnrolled{Name: name, Credential: credential, ControllerID: controllerID, HubID: controllerID}
}

// ID is the controller's daemon id, from whichever name the controller sent it under.
func (e ClusterEnrolled) ID() string {
	if e.ControllerID != "" {
		return e.ControllerID
	}
	return e.HubID
}

// ClusterJoin is POST /v1/cluster/join, to the worker's own daemon.
type ClusterJoin struct {
	URL  string `json:"url"`
	Code string `json:"code"`
}

// ClusterJoined says which worker this daemon now is.
type ClusterJoined struct {
	Name       string `json:"name"`
	Controller string `json:"controller"`
}

// LinkFrame is one message on the link, a JSON text message. The worker opens with a
// hello and the controller answers with its own; once the worker accepts that hello it
// sends its report in a repos frame and a status, then a status at each ping and a repos
// frame whenever its repos or agents change. A controller sends a worker that names
// CapRead call frames, each answered by a reply. No frame names a role, so a worker and a
// controller from either side of the hub and member rename read each other's frames.
//
// Each side ignores a frame type and a field it does not know, so a newer peer adds both
// without moving ClusterAPILevel: an older controller drops a repos frame and the
// fields below, and an older worker sends neither and says so by not naming CapRepos. An
// older worker names no CapRead, so it is never sent a call it would leave unanswered.
type LinkFrame struct {
	Type         string   `json:"type"`
	DaemonID     string   `json:"daemon_id,omitempty"`
	Version      string   `json:"version,omitempty"`
	APILevel     int      `json:"api_level,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	RunsGoing    int      `json:"runs_going,omitempty"`
	Waiting      int      `json:"waiting,omitempty"`
	// Tenant, on the controller's hello, is the slug of the tenant the worker's
	// credential belongs to.
	Tenant string `json:"tenant,omitempty"`
	// Repos and Agents, on a worker's repos frame, are its whole report: each frame
	// replaces the last one, and one with neither says it has none. ReposTruncated is how
	// many repos were left out to keep the frame under the link's read limit
	// (MaxReportRepos, MaxReportBytes).
	Repos          []LinkRepo `json:"repos,omitempty"`
	Agents         []string   `json:"agents,omitempty"`
	ReposTruncated int        `json:"repos_truncated,omitempty"`
	// A call (FrameCall, controller to worker) asks the worker to serve one request of its
	// own API: CallID matches its reply, DeadlineMS is how long the controller waits from
	// sending it (a duration, so the two clocks need not agree), Key is its idempotency
	// key, and Method and Path (with any query) are the request. A reply (FrameReply)
	// carries the CallID, the answer's Status and its JSON Body. Many calls share the link
	// at once, matched by CallID.
	CallID     string          `json:"call_id,omitempty"`
	DeadlineMS int64           `json:"deadline_ms,omitempty"`
	Key        string          `json:"idempotency_key,omitempty"`
	Method     string          `json:"method,omitempty"`
	Path       string          `json:"path,omitempty"`
	Status     int             `json:"status,omitempty"`
	Body       json.RawMessage `json:"body,omitempty"`
	// An action (a call the worker allows under CapAct) also carries who asked: User is
	// the person's name at the controller ("" for the operator), Role their role in the
	// tenant there ("" for the operator), and Actor "person" when a person asked and
	// "desk" when the controller's desk did on its own. Body is then the request's body.
	User  string `json:"user,omitempty"`
	Role  string `json:"role,omitempty"`
	Actor string `json:"actor,omitempty"`
	// Profiles, on an action, are the tenant's repo profiles at the controller, from the
	// tenant's settings in its store, for the repos the worker reports. The worker runs on
	// them capped by its own config (docs/tenant-settings.md). Absent when the tenant keeps
	// no settings: the worker then runs on its own config alone.
	Profiles *LinkProfiles `json:"profiles,omitempty"`
	// FeedEpoch, on a worker's hello and its events frames, names the run of feed ids its
	// store gives: a new store, or one whose ids went back, has a new epoch. FeedAfter, on
	// a controller's hello that names CapEvents, is the last of the worker's feed ids it
	// has filed from that daemon id and epoch: the worker sends what came after, all of
	// it when that is 0, and from now when it is -1 (nothing was ever filed from it).
	FeedEpoch string `json:"feed_epoch,omitempty"`
	FeedAfter int64  `json:"feed_after,omitempty"`
	// Feed, on an events frame, is feed items of the worker's, oldest first, by the
	// worker's own ids.
	Feed []LinkFeedItem `json:"feed,omitempty"`
	// WaitingItems and Lanes, on a waiting frame, are the worker's open decisions and requests
	// that wait on the person (its own Waiting on you items, by its own ids) and its open
	// lanes: the whole of each, replacing the last frame's.
	WaitingItems []WaitingItem `json:"waiting_items,omitempty"`
	Lanes        []LinkLane    `json:"lanes,omitempty"`
	// WaitingTruncated and LanesTruncated count the items and lanes left out to keep the
	// waiting frame within MaxEventFrame.
	WaitingTruncated int `json:"waiting_truncated,omitempty"`
	LanesTruncated   int `json:"lanes_truncated,omitempty"`
}

// LinkFeedItem is one of a worker's feed items, by the worker's own id.
type LinkFeedItem struct {
	ID      int64     `json:"id"`
	Kind    string    `json:"kind"`
	Text    string    `json:"text"`
	Created time.Time `json:"created"`
}

// LinkLane is one of a worker's open lanes: its id there, its name and its repo's
// normalised origin.
type LinkLane struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Origin string `json:"origin,omitempty"`
}

// A worker's events are capped so a frame always fits either side's read limit: every
// events and waiting frame is at most MaxEventFrame bytes as JSON, well under
// LinkReadLimit, the smaller of the two. Within it, at most MaxEventItems feed items and
// MaxWaitingItems items and MaxLinkLanes lanes, each text at most MaxEventText bytes and
// each lane's name and origin at most MaxLaneText. What does not fit waits for the next
// events frame, or is counted in a waiting frame's truncated counts.
const (
	MaxEventFrame   = 48 << 10
	MaxEventItems   = 50
	MaxEventText    = 600
	MaxWaitingItems = 100
	MaxLinkLanes    = 300
	MaxLaneText     = 200
)

// LinkReadLimit is the largest frame either side reads; a bigger one closes the link. A
// controller reads a worker's frames up to LinkReplyLimit, so a reply can carry an answer
// of up to MaxReplyBody; a worker never sends a bigger one.
const (
	LinkReadLimit  = 64 << 10
	MaxReplyBody   = 1 << 20
	LinkReplyLimit = MaxReplyBody + LinkReadLimit
)

// A worker's report is capped so its repos frame always fits LinkReadLimit, whatever the
// peer's version: at most MaxReportRepos repos, and at most MaxReportBytes of them as
// JSON. The rest are counted in ReposTruncated.
const (
	MaxReportRepos = 500
	MaxReportBytes = 48 << 10
)

// LinkRepo is one repo a worker has: its origin, normalised so the SSH and HTTPS forms
// of one repo are equal (host/path, lowercase), and the worker's own name for it.
// Fetched is when the worker last fetched it (its FETCH_HEAD), to the second, zero when
// unknown: of the workers holding one repo, the freshest is chosen when the tenant names
// no primary worker for it.
type LinkRepo struct {
	Origin  string    `json:"origin"`
	Name    string    `json:"name"`
	Fetched time.Time `json:"fetched,omitzero"`
}

// Link frame types.
const (
	FrameHello  = "hello"
	FrameStatus = "status"
	FrameRepos  = "repos"
	// FrameCall and FrameReply are a call down the link and its answer.
	FrameCall  = "call"
	FrameReply = "reply"
	// FrameEvents carries a worker's new feed items up the link, and FrameWaiting its
	// open decisions, requests and lanes.
	FrameEvents  = "events"
	FrameWaiting = "waiting"
)

// Link capabilities, named in a hello.
const (
	// CapStatus is the status frame's counts.
	CapStatus = "status"
	// CapRepos says a worker reports its repos and agents, in repos frames.
	CapRepos = "repos"
	// CapRead says a worker serves calls that read its lanes, runs, decisions and
	// requests (the paths it lists for it). A worker without it is never sent a call.
	CapRead = "read"
	// CapAct says a worker takes actions through the link: open, close and ship a lane,
	// start, continue and stop a run, answer a decision or a question, close a request.
	CapAct = "act"
	// CapEvents says a worker sends events and waiting frames, and, on a controller's
	// hello, that the controller files them (with FeedAfter).
	CapEvents = "events"
)

// Actors an action names.
const (
	ActorPerson = "person"
	ActorDesk   = "desk"
)

// WorkerRoute is GET /v1/cluster/route: the worker that serves a repo for the caller,
// and why it was chosen.
type WorkerRoute struct {
	Worker string `json:"worker"`
	Why    string `json:"why"`
	// Others are the other online workers in the tenant that could serve it.
	Others []string `json:"others,omitempty"`
	// Origin is the repo's normalised origin, and Repo the chosen worker's own name for
	// it, which its commands take as --repo.
	Origin string `json:"origin,omitempty"`
	Repo   string `json:"repo,omitempty"`
	// For a read (for=read): when the chosen worker last fetched the repo, and every
	// online worker in the tenant that holds it, the chosen one first, so a page can say
	// where the content came from and offer the others.
	Fetched    time.Time       `json:"fetched,omitzero"`
	Candidates []ReadCandidate `json:"candidates,omitempty"`
}

// ReadCandidate is an online worker holding a repo a read could go to.
type ReadCandidate struct {
	Worker  string    `json:"worker"`
	Repo    string    `json:"repo"`
	Fetched time.Time `json:"fetched,omitzero"`
	Primary bool      `json:"primary,omitempty"`
}

// WorkerRead is a read through a worker's link, and the answer to an action through it
// (POST /v1/cluster/workers/{name}/act/{path}, which is never stale): GET
// /v1/cluster/workers/{name}/read/{path}. Body is the worker's own answer to GET
// /v1/{path}, as it gave it, and Status its code, which the controller answers with.
//
// While the worker is offline, the controller answers with the last answer it had to the
// same read, Stale and AgeSeconds old, and Note says since when the worker is offline; with
// none it answers 503, "offline since". A worker whose version serves no reads is
// Unsupported, with a Note, and no Body: that is not an error.
type WorkerRead struct {
	Worker string `json:"worker"`
	Online bool   `json:"online"`
	// Status is the worker's code for the read; 0 when nothing was read.
	Status int             `json:"status,omitempty"`
	Body   json.RawMessage `json:"body,omitempty"`
	// AsOf is when the worker gave Body.
	AsOf       *time.Time `json:"as_of,omitempty"`
	Stale      bool       `json:"stale,omitempty"`
	AgeSeconds int64      `json:"age_seconds"`
	// OfflineSince is when an offline worker was last seen.
	OfflineSince *time.Time `json:"offline_since,omitempty"`
	Unsupported  bool       `json:"unsupported,omitempty"`
	Note         string     `json:"note,omitempty"`
	// Error is the worker's error text, when Status is one, so a client that reads only
	// "error" still sees why.
	Error string `json:"error,omitempty"`
}
