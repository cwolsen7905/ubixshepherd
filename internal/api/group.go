package api

import (
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/store"
)

// PathGroups lists the groups (GET), and names each group's routes.
const PathGroups = "/v1/groups"

// PathLegacyProjects is the old name of PathGroups: every route under it answers as
// under PathGroups, with a Deprecation header, for one release. Deprecated: use
// PathGroups.
const PathLegacyProjects = "/v1/projects"

// PathGroupBrief reads a group's brief (GET): the approved text with its age, and
// the open draft.
func PathGroupBrief(group string) string {
	return fmt.Sprintf("%s/%s/brief", PathGroups, url.PathEscape(group))
}

// PathGroupBriefDraft records a draft brief (POST).
func PathGroupBriefDraft(group string) string { return PathGroupBrief(group) + "/draft" }

// PathGroupBriefApprove approves the open draft (POST). It is the person's alone.
func PathGroupBriefApprove(group string) string { return PathGroupBrief(group) + "/approve" }

// DraftBrief is the body of POST /v1/groups/{name}/brief/draft. The text is redacted
// before it is stored.
type DraftBrief struct {
	Text string `json:"text"`
}

// ApproveBrief is the body of POST /v1/groups/{name}/brief/approve. Words are the
// person's own: their approval, typed by them. The daemon refuses an approval from an
// agent's token, and from the front desk outside a turn the person started, as it does
// an answer to a decision.
type ApproveBrief struct {
	// ID is the draft being approved; it must still be the group's open draft.
	ID    int64  `json:"id"`
	Words string `json:"words"`
}

// BriefView is a group's brief as the person and the front desk see it. Only
// Approved is ever given to an agent; Pending never is.
type BriefView struct {
	Group string `json:"group"`
	// Approved is the brief agents are given; nil when none has been approved.
	Approved *store.GroupBrief `json:"approved,omitempty"`
	// Source is where Approved came from: "file" when read from the group's
	// brief_source, "store" otherwise. Commit and Ref name the file's commit and ref.
	Source string `json:"source,omitempty"`
	Commit string `json:"commit,omitempty"`
	Ref    string `json:"ref,omitempty"`
	// AgentsGet is the source of the brief agents are given: "store". While it is not
	// Source, the view's approved brief does not yet govern the agents.
	AgentsGet string `json:"agents_get,omitempty"`
	// Warning says why the approved brief may not be a person's: the source repo lets
	// agents merge (autonomy.merge: agent). Empty when there is nothing to say.
	Warning string `json:"warning,omitempty"`
	// Age is the time since approval, in nanoseconds as a Go duration; AgeText is the
	// same as agents read it ("approved 41 days ago").
	Age     time.Duration `json:"age,omitempty"`
	AgeText string        `json:"age_text,omitempty"`
	// Stale is set when the approved brief is older than MaxAge (brief_max_age).
	Stale  bool          `json:"stale,omitempty"`
	MaxAge time.Duration `json:"max_age"`
	// Pending is the open draft waiting for the person; nil when none.
	Pending *store.GroupBrief `json:"pending,omitempty"`
	// Caches are what agents in the group are told about its build caches.
	Caches []BriefCache `json:"caches,omitempty"`
}

// MarshalJSON adds project, the old name of group, kept for one release. Deprecated:
// read group.
func (v BriefView) MarshalJSON() ([]byte, error) {
	type plain BriefView
	return json.Marshal(struct {
		plain
		Project string `json:"project"`
	}{plain(v), v.Group})
}

// BriefCache is a declared build cache as agents are told of it.
type BriefCache struct {
	Path   string `json:"path"`
	Repo   string `json:"repo"`
	Recipe string `json:"recipe"`
	Note   string `json:"note,omitempty"`
}

// PathUnassigned is GET /v1/unassigned: the same view as a group's, for the
// repos that are in no group. It is not under PathGroups so that no group name can
// clash with it.
const PathUnassigned = "/v1/unassigned"

// PathGroup reads one group (GET): its summary, repos, open lanes, recent runs,
// pending decisions and requests, and brief.
func PathGroup(group string) string {
	return fmt.Sprintf("%s/%s", PathGroups, url.PathEscape(group))
}

// GroupBudgetView is a group's spend limit and what its period has spent. A group
// with no budget of its own shows the daemon's, as the dispatcher applies it.
type GroupBudgetView struct {
	// Amount is dollars per period; 0 is no cap.
	Amount float64 `json:"amount"`
	// Cap is soft or hard.
	Cap string `json:"cap"`
	// Period is day or month; Since is its first day, a local day.
	Period string `json:"period"`
	Since  string `json:"since"`
	// Spent is dollars this period, credits priced at credit_usd.
	Spent float64 `json:"spent"`
}

// GroupSummary is what the group list and the board's groups show. A repo is in at
// most one group: Ungrouped (Unassigned set) is the group of the repos that are in none.
type GroupSummary struct {
	// Name is the group's name; empty on Ungrouped.
	Name       string `json:"name"`
	Unassigned bool   `json:"unassigned,omitempty"`
	// Repos are the members' names, as in the configuration. Unassigned lists the repos
	// of the workspace that no group names.
	Repos []string `json:"repos"`
	// Lanes counts the open lanes; Running those with a run going.
	Lanes   int `json:"lanes"`
	Running int `json:"running"`
	// Decisions counts the open decisions of the group's lanes, and Requests the
	// requests of its lanes, or addressed to it, that are still unanswered.
	Decisions int `json:"decisions"`
	Requests  int `json:"requests"`
	// Waiting is what needs the person: open decisions and requests that need routing.
	Waiting int `json:"waiting"`
	// SpendToday is today's dollars, credits priced at credit_usd.
	SpendToday float64 `json:"spend_today"`
	// Budget is the group's own limit and period; nil on Unassigned, which has none.
	Budget *GroupBudgetView `json:"budget,omitempty"`
	// WorkerRepos and WorkerLanes are, on a controller, the repos its online workers hold
	// and the open lanes it has stored for its workers, in the caller's tenant, that are in
	// the group: matched by normalised origin, never by a checkout of the controller's.
	// Unassigned has those in no group. Lanes, Running and the other counts are the
	// controller's own.
	WorkerRepos []GroupWorkerRepo `json:"worker_repos,omitempty"`
	WorkerLanes []GroupWorkerLane `json:"worker_lanes,omitempty"`
}

// GroupWorkerRepo is a repo a worker holds: the worker, its own name for the repo, and
// the repo's normalised origin (host/path, lowercase).
type GroupWorkerRepo struct {
	Worker string `json:"worker"`
	Name   string `json:"name"`
	Origin string `json:"origin"`
}

// GroupWorkerLane is an open lane the controller has stored for a worker: its id and
// name there, its repo's normalised origin, the worker's name for that repo while the
// worker is online ("" otherwise), and whether the worker is online.
type GroupWorkerLane struct {
	Worker string `json:"worker"`
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Origin string `json:"origin"`
	Repo   string `json:"repo,omitempty"`
	Online bool   `json:"online"`
}

// GroupList answers GET /v1/groups: the configured groups by name, then
// Ungrouped when some repo is in none.
type GroupList struct {
	Groups []GroupSummary `json:"groups"`
}

// MarshalJSON adds projects, the old name of groups, kept for one release so a client
// that reads it still works. Deprecated: read groups.
func (l GroupList) MarshalJSON() ([]byte, error) {
	type plain GroupList
	return json.Marshal(struct {
		plain
		Projects []GroupSummary `json:"projects"`
	}{plain(l), l.Groups})
}

// UnmarshalJSON reads projects when groups is not there, as a daemon one release old
// answers.
func (l *GroupList) UnmarshalJSON(b []byte) error {
	var v struct {
		Groups   *[]GroupSummary `json:"groups"`
		Projects []GroupSummary  `json:"projects"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	if v.Groups != nil {
		l.Groups = *v.Groups
	} else {
		l.Groups = v.Projects
	}
	return nil
}

// GroupDetail answers GET /v1/groups/{name} and GET /v1/unassigned.
type GroupDetail struct {
	GroupSummary
	// OpenLanes are the group's open lanes with their merge request and pipeline.
	OpenLanes []LaneView `json:"open_lanes"`
	// Runs are the group's most recent runs, newest first.
	Runs []RunView `json:"runs"`
	// PendingDecisions and PendingRequests are those of the lanes above, oldest first.
	PendingDecisions []DecisionView `json:"pending_decisions"`
	PendingRequests  []RequestView  `json:"pending_requests"`
	// Brief is nil on Unassigned, which has none.
	Brief *BriefView `json:"brief,omitempty"`
}
